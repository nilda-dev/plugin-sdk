package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// THE SITE'S ONE RECYCLE BIN, for your own records (`trash`; Core's D-108, the shop's DR-22).
//
// Everything the site's assistant can delete must go to a bin it cannot empty — the owner's rule. Core keeps ONE bin:
// pages, media, popups, menu rows… and, through this file, the records of every plugin. You keep your row (mark it
// deleted in your own tables, hide it from your own lists) and tell Core you moved it to the bin with Trash. Core
// lists it beside its own items, with the name you gave, for the earlier of the stay you asked (TrashItem.ExpiresAfter)
// and the site's own bin period — the person's setting, which may keep entries indefinitely (Nilda's D-120: by default
// nothing leaves the bin until a person empties it).
//
//   - Somebody puts it back (the bin's "Put back", or the assistant's trash_restore): Core calls your
//     TrashRestoreHook with its kind and id. Re-run your own checks — a discount code somebody has re-used since, a
//     slot that is taken now — and either bring the row back (return nil) or refuse in a sentence the person can act
//     on (return an error; its text reaches them, as an admin action's does). Core keeps the entry when you refuse.
//   - A person deletes it for good (only a person, on the bin's screen — no ability, no assistant tool, no MCP tool
//     reaches it), or its stay ends: Core calls your TrashPurgeHook. Delete the row for good then.
//
// Core never calls these hooks for another plugin's items, and you cannot report, restore or purge anybody else's: your
// key comes from your token, never from the request. While your plugin is uninstalled its items stay in the bin and
// wait — nothing is deleted for good until you are back to do it, or the owner deletes your kept data.
//
// Subscribe both hooks and route them with DispatchTrash:
//
//	return nilda.InitResult{Hooks: []string{nilda.TrashRestoreHook, nilda.TrashPurgeHook}}, nil
//
//	func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
//		if out, handled, err := nilda.DispatchTrash(ctx, hook, payload, p.restore, p.purge); handled {
//			return out, err
//		}
//		// … your own hooks
//	}
//
// What the law requires deleted at once is not binned: a privacy erasure (`personal_data`), a back-in-stock request
// withdrawn. If a record you binned is erased that way, or your own screen brings it back, tell Core with Untrash so
// the bin does not keep offering a record that is not there to restore.

// The two hooks Core calls about an item in the bin. Admitted by the `trash` grant, never by `hooks`.
const (
	TrashRestoreHook = "trash.restore"
	TrashPurgeHook   = "trash.purge"
)

// TrashRetention is the longest stay you may ask for an item (TrashItem.ExpiresAfter): 30 days. It is not how long the
// bin keeps one: that is the site's bin period, the person's setting (D-120), which may be indefinite — an item stays
// for the earlier of your stay and that period, and an item you ask no stay for stays the site's period.
const TrashRetention = 30 * 24 * time.Hour

// MinTrashRetention is the shortest stay you may ask for. Shorter than an hour is a delete with extra steps.
const MinTrashRetention = time.Hour

// The shapes Core accepts. A kind is your own short name for a sort of record ("discount", "gift_card"); an id is
// that record's own identity in your tables; a name is what a person reads in the bin ("SUMMER10").
const (
	MaxTrashKind = 40
	MaxTrashID   = 128
	MaxTrashName = 200
)

var (
	trashKindRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	trashIDRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
)

// TrashItem is one of your records you have just moved to the bin.
type TrashItem struct {
	// Kind is your name for the sort of record: lowercase letters, digits and underscores, starting with a letter, at
	// most 40. Core shows it beside your plugin's name, so "discount" reads as "Shop · discount".
	Kind string
	// ID is the record's own id in your tables — what Core hands back to your hooks. 1–128 letters, digits and
	// . _ : - (a UUID, a code).
	ID string
	// Name is what a person reads in the bin: the code, the title. 1–200 characters. Say which one, not what sort —
	// the kind already says that.
	Name string
	// ExpiresAfter is the longest Core keeps it before TrashPurgeHook — between an hour and 30 days (TrashRetention),
	// or zero for no stay of your own. The item stays for the earlier of this and the site's bin period, the person's
	// setting, which may keep entries indefinitely: zero leaves it to that period alone.
	ExpiresAfter time.Duration
	// RestoreEffect is what putting it back does in the world, in the same words an ability's Effect says what a call
	// does (v0.91.0; the owner's G15, Rule 0: one list): EffectMoney for a record that prices something — a discount or
	// its code, a product or a variant with its price, a fee, a tax rate, a shipping rate, a price group — or that a
	// price depends on (a collection a discount is limited to, the box a carrier's rate is quoted for);
	// EffectRedirect for one that says where money, mail or data goes (a webhook); EffectPublish for one the public
	// sees again (a store policy); EffectCatalogue for one buyers see or can buy again that prices nothing (a translation,
	// a download rule, a product field — v0.92.0); the effect of the ability that made it, in general. The assistant's
	// trash_restore then asks as that effect does — money, redirect, role, mail, policy, bulk, uninstall and catalogue
	// before every restore, publish as a publish call (refused above the connection's level, never a build's step). Empty (or EffectNone)
	// for any other record: the restore asks at the connection's level, as a write. TrashRestoreEffects lists what it
	// may be: not a person's own act (a credential, a sign-in, a delete for good), not a card's, not a build's (spend,
	// outward). A person's own "Put back" on the bin is theirs and is never asked again. Trash always sends it ("none" for none): Core reads an entry
	// that does not say — one a plugin built on an older SDK reports — as money. A Core older than the one that reads
	// it treats every entry as EffectNone.
	RestoreEffect Effect
}

// trashRestoreEffects are the effects a bin entry may declare for its restore: none, publish, and every effect that asks
// before every call and that the assistant itself carries out (TestTheRestoreEffectsAreTheAssistantsToAsk).
var trashRestoreEffects = []Effect{EffectNone, EffectPublish, EffectMoney, EffectRedirect, EffectRole, EffectOutboundMail,
	EffectPolicy, EffectBulk, EffectUninstall, EffectCatalogue}

// TrashRestoreEffects are the effects TrashItem.RestoreEffect may name, besides empty: a fresh slice each call.
func TrashRestoreEffects() []Effect { return append([]Effect(nil), trashRestoreEffects...) }

// TrashRef names one of your items in the bin — what your two hooks receive.
type TrashRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// trashPut is the body of Core's PUT /plugin-trash/{kind}/{id}. RequestID is the call you are handling (CallOf), so
// Core can record who deleted it and whether the assistant asked — Core trusts it only for a call it is making to you
// at that moment.
type trashPut struct {
	Name                string `json:"name"`
	ExpiresAfterSeconds int64  `json:"expires_after_seconds,omitempty"`
	RequestID           string `json:"request_id,omitempty"`
	// RestoreEffect is TrashItem.RestoreEffect, "none" when it is empty: always sent, because Core reads a body without
	// it — a plugin built on an older SDK — as one that cannot say, and asks as money.
	RestoreEffect Effect `json:"restore_effect"`
}

// Validate reports the first thing Core would refuse about the item.
func (it TrashItem) Validate() error {
	if err := validTrashRef(it.Kind, it.ID); err != nil {
		return err
	}
	name := strings.TrimSpace(it.Name)
	if name == "" || utf8.RuneCountInString(name) > MaxTrashName {
		return fmt.Errorf("nilda: a bin item's name is 1-%d characters, got %d", MaxTrashName, utf8.RuneCountInString(name))
	}
	if it.ExpiresAfter != 0 && (it.ExpiresAfter < MinTrashRetention || it.ExpiresAfter > TrashRetention) {
		return fmt.Errorf("nilda: a bin item's own stay is between an hour and 30 days (zero for none), got %s", it.ExpiresAfter)
	}
	if it.RestoreEffect != "" && !slices.Contains(trashRestoreEffects, it.RestoreEffect) {
		return fmt.Errorf("nilda: a bin item's restore effect is one of %v (or empty), got %q", trashRestoreEffects, it.RestoreEffect)
	}
	return nil
}

func validTrashRef(kind, id string) error {
	if len(kind) == 0 || len(kind) > MaxTrashKind || !trashKindRe.MatchString(kind) {
		return fmt.Errorf("nilda: a bin item's kind is 1-%d lowercase letters, digits or underscores, starting with a letter, got %q",
			MaxTrashKind, kind)
	}
	if len(id) == 0 || len(id) > MaxTrashID || !trashIDRe.MatchString(id) {
		return fmt.Errorf("nilda: a bin item's id is 1-%d letters, digits or . _ : -, got %q", MaxTrashID, id)
	}
	return nil
}

func trashPath(kind, id string) string {
	return "/plugin-trash/" + kind + "/" + url.PathEscape(id)
}

// Trash tells Core you moved one of your records to the site's recycle bin (requires `trash`). Call it AFTER your own
// write marked the row deleted: the bin then offers something you can really bring back.
//
// IF IT RETURNS AN ERROR, UNDO YOUR MARK. A row your lists hide and the bin does not list is a row nobody can bring
// back — Core restarting, your token's hourly allowance spent, a refusal. Mark the row deleted, call Trash, and on an
// error clear the mark (or keep it and call Trash again before you answer: reporting the same kind and id twice is one
// entry). Never answer "deleted" on a Trash that failed.
//
// Reporting the same kind and id again refreshes its entry — its name, its stay, its restore effect — rather than
// listing it twice.
// A refusal is an *APIError: 403 for a manifest that does not declare `trash`, 422 for an item Validate refuses.
func (c *Core) Trash(ctx context.Context, item TrashItem) error {
	if err := item.Validate(); err != nil {
		return err
	}
	body := trashPut{Name: strings.TrimSpace(item.Name), RequestID: CallOf(ctx).RequestID}
	if item.ExpiresAfter > 0 {
		body.ExpiresAfterSeconds = int64(item.ExpiresAfter / time.Second)
	}
	body.RestoreEffect = item.RestoreEffect
	if body.RestoreEffect == "" {
		body.RestoreEffect = EffectNone
	}
	return c.API().JSON(ctx, http.MethodPut, trashPath(item.Kind, item.ID), body, nil)
}

// Untrash takes your item out of the bin's list WITHOUT asking you to restore or purge it — for a record that left the
// bin by your own act: your own screen put it back, or the law made you erase it (a privacy erasure). It never deletes
// anything; deleting for good is the purge hook's, and only a person or the end of its stay start it. An item that is not in
// the bin is not an error.
func (c *Core) Untrash(ctx context.Context, kind, id string) error {
	if err := validTrashRef(kind, id); err != nil {
		return err
	}
	err := c.API().JSON(ctx, http.MethodDelete, trashPath(kind, id), nil, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.NotFound() {
		return nil
	}
	return err
}

// DispatchTrash routes Core's two bin hooks to your handlers, and shapes the reply Core expects. handled is false for
// any other hook, so a plugin with hooks of its own passes it on.
//
// An error your restore returns reaches the person who pressed "Put back" (or the assistant that asked) as the reason
// it did not come back — its first 300 characters — so make it a sentence they can act on ("The code SUMMER10 is in
// use by another discount now"). It is your answer, not a failure: it never counts toward switching the plugin off.
// An error your purge returns keeps the entry in the bin, and Core asks again on the next sweep; delete idempotently,
// so a record already gone answers nil.
func DispatchTrash(ctx context.Context, hook string, payload []byte,
	restore, purge func(context.Context, TrashRef) error) (out []byte, handled bool, err error) {
	var fn func(context.Context, TrashRef) error
	switch hook {
	case TrashRestoreHook:
		fn = restore
	case TrashPurgeHook:
		fn = purge
	default:
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: Core called %s and this plugin registered no handler for it", hook)
	}
	var ref TrashRef
	if err := json.Unmarshal(payload, &ref); err != nil {
		return nil, true, fmt.Errorf("nilda: %s payload: %w", hook, err)
	}
	if err := fn(ctx, ref); err != nil {
		return nil, true, err
	}
	return []byte("{}"), true, nil
}
