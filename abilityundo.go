package nilda

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// AN ABILITY'S WAY BACK (v0.66.0, EXPERIMENTAL until Core reads it — Core's agent-control unit B4b).
//
// Core keeps every change the site's assistant or a connected AI app made on its AI changes ledger ("What did the AI
// do?"), with the way to take it back in one press — for its own tools. A plugin's ability has had none: its line says
// "no recorded way back; undo it in the plugin". An ability may now say how its change is taken back, or why it cannot
// be, in two halves:
//
//   - THE DECLARATION, at Init and in plugin.json (Ability.Undo): WHICH ability of this plugin takes the change back
//     (UndoBy), optionally which read ability tells whether the target is still as the change left it (Check) — or that
//     there is no way back, with a reason Core translates and an ability that makes up for it (NoUndo).
//   - THE WAY BACK FROM ONE CALL, in that call's result (WayBack, the result's `undo` field): the inverse's ARGUMENTS,
//     the target the call changed and the version it left.
//
// The arguments ride in the result, not in a function the declaration carries, because they are known only once the
// change has run: a creation's inverse needs the id it created, a price change's inverse needs the price it replaced
// — which Run read to change it and which neither the call's input nor any later look can recover. A function of
// (input, result) would have to be handed the before-state through the result anyway, and could not cross to Core,
// which records the line; so Run, which already holds all three, writes the way back where Core reads it.
//
// Serve holds both halves to what Core can run: Init refuses a declaration Core could not take (checkAbilityUndo), and
// a call's way back that does not fit the declaration is taken off the answer before Core sees it — the change
// happened, so the call still succeeds, and Core records it as having no way back rather than one that would fail.
//
// An ability that declares nothing (the zero AbilityUndo) is every ability before: no recorded way back.

// AbilityUndo is an ability's declared way back on Core's AI changes ledger, or why it has none — and, from v0.85.0, a
// row action's or a bulk action's (actionundo.go). Build one with UndoBy or NoUndo, or write the struct to add a Check
// or to say the change went to the bin (Bin). The zero value declares nothing.
type AbilityUndo struct {
	// By is the inverse: an ability of this plugin — this one, for a change that is its own inverse (set a price back)
	// — that Core calls with the result's undo.args when a person presses Undo. It changes something (not read or
	// analyze), and its effect obliges at least what this ability's does (Core's Rule.Loses: a person's act, asked
	// every call, asked before a run, charged; no effect counts as outward) — stricter, never weaker.
	By string
	// Check is a read-class ability of this plugin that says whether the target is still as the change left it. Core
	// calls it with {"kind": …, "id": …} (the result's undo.target) — its InputSchema must be exactly that object, both
	// strings, both required — and compares its answer's "version", a JSON string, for equality with the result's
	// undo.version before running the inverse, so an Undo never overwrites a later edit. Empty: no check (as a creation
	// undone into the bin needs none). Only beside By.
	Check string
	// NoUndo is why there is no way back, as a key Core says in the reader's language (UndoReasons).
	NoUndo UndoReason
	// Compensation is an ability of this plugin that makes up for a change with no way back — a correction mail for
	// mail already sent. Empty when there is none. Only beside NoUndo.
	Compensation string
	// Bin (v0.85.0) says the change moved a record of this plugin to the site's recycle bin with Core.Trash, and Core
	// takes it back by restoring that bin entry (its trash_restore, which calls your TrashRestoreHook). Each call's
	// result names the entry by WayBack.Target alone — the TrashItem's kind and id, no Args and no Version — and Core
	// finds it by this plugin's key, that kind and that id; it never takes a bin entry's own id from a plugin. Not
	// with By, NoUndo, Check or Compensation.
	Bin bool `json:"bin,omitempty"`
}

// abilityUndoJSON is AbilityUndo as plugin.json writes it. AbilityUndo's first four fields carry no json tags, and
// the SDK's surface ledger promised them as they are (v0.66.0), so the keys are written here instead of by tags.
type abilityUndoJSON struct {
	By           string     `json:"by,omitempty"`
	Check        string     `json:"check,omitempty"`
	NoUndo       UndoReason `json:"no_undo,omitempty"`
	Compensation string     `json:"compensation,omitempty"`
	Bin          bool       `json:"bin,omitempty"`
}

// MarshalJSON writes the declaration as plugin.json declares it, under a row action's, a bulk action's or a form's
// "undo" (v0.85.0): {"by", "check", "no_undo", "compensation", "bin"}, each left out when empty.
func (u AbilityUndo) MarshalJSON() ([]byte, error) { return json.Marshal(abilityUndoJSON(u)) }

// UnmarshalJSON reads what MarshalJSON writes.
func (u *AbilityUndo) UnmarshalJSON(b []byte) error {
	var j abilityUndoJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*u = AbilityUndo(j)
	return nil
}

// UndoBy declares the ability of this plugin that takes this one's change back. Each call's result carries its
// arguments (WayBack).
func UndoBy(ability string) AbilityUndo { return AbilityUndo{By: ability} }

// NoUndo declares that this ability's change cannot be taken back, why, and — when there is one — the ability of this
// plugin that makes up for it ("" for none).
func NoUndo(reason UndoReason, compensation string) AbilityUndo {
	return AbilityUndo{NoUndo: reason, Compensation: compensation}
}

// declared reports whether u says anything.
func (u AbilityUndo) declared() bool { return u != AbilityUndo{} }

// carriesWayBack reports whether each call under u answers a way back (WayBack): an inverse's (By) or the bin's.
func (u AbilityUndo) carriesWayBack() bool { return u.By != "" || u.Bin }

// UndoReason is why a change has no way back, in a vocabulary Core translates into the reader's own words.
type UndoReason string

// The reasons.
const (
	// UndoReasonSent: something left the site — mail, a message, a webhook — and cannot be called back.
	UndoReasonSent UndoReason = "sent"
	// UndoReasonOutside: the change was made at a service outside the site (a carrier, a marketplace) that offers no
	// way to take it back.
	UndoReasonOutside UndoReason = "outside"
	// UndoReasonPermanent: removed for good; nothing brings it back.
	UndoReasonPermanent UndoReason = "permanent"
	// UndoReasonQueued: the work went to the plugin's background queue and runs apart from the command that asked for
	// it, so what it changes is not that command's to undo (Core's Compensation.Queued).
	UndoReasonQueued UndoReason = "queued"
	// UndoReasonInPlugin: take it back in the plugin's own screens, where it was made — what Core says today of every
	// plugin change.
	UndoReasonInPlugin UndoReason = "in_plugin"
)

var undoReasons = map[UndoReason]bool{
	UndoReasonSent: true, UndoReasonOutside: true, UndoReasonPermanent: true, UndoReasonQueued: true,
	UndoReasonInPlugin: true,
}

// Known reports whether r is in the vocabulary.
func (r UndoReason) Known() bool { return undoReasons[r] }

// UndoReasons lists the vocabulary, sorted.
func UndoReasons() []UndoReason {
	out := make([]UndoReason, 0, len(undoReasons))
	for r := range undoReasons {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// WayBack is the way back from ONE call of an ability declared with UndoBy: put it in the result as a field `undo`.
//
//	type created struct {
//		ID   string         `json:"id"`
//		Undo *nilda.WayBack `json:"undo,omitempty"`
//	}
//	return created{ID: id, Undo: &nilda.WayBack{
//		Args:   map[string]any{"id": id},
//		Target: nilda.UndoTarget{Kind: "product", ID: id},
//	}}, nil
//
// A result with no `undo` changed nothing that needs one, and Core records no way back for that call.
type WayBack struct {
	// Args are the inverse's arguments, a JSON object held to its InputSchema.
	Args any `json:"args"`
	// Target is what the call changed — the ledger's object, which also finds the later changes an Undo would overwrite.
	// Required, both its kind and its id: without it Core could not tell what a later change stands on.
	Target UndoTarget `json:"target,omitzero"`
	// Version is the target's version as the call left it, a string compared for equality with the "version" the
	// declared Check answers; the Undo runs only while they are equal. Required with a Check, refused without one.
	Version string `json:"version,omitempty"`
}

// UndoTarget names the thing one call changed: a kind of this plugin's own ("product") and its id.
type UndoTarget struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// The bounds of one call's way back, Core's (agent/abilityundo.go): the arguments are bounded as every entry of its AI
// changes ledger is (aichanges.MaxDetailBytes); the target and the version are names, not documents — each non-empty,
// within its bound, with no control character. A way back past one is taken off the answer before Core sees it.
const (
	// MaxWayBackArgsBytes bounds WayBack.Args, as JSON.
	MaxWayBackArgsBytes = 16 << 10
	// MaxUndoKindBytes bounds UndoTarget.Kind.
	MaxUndoKindBytes = 64
	// MaxUndoIDBytes bounds UndoTarget.ID.
	MaxUndoIDBytes = 256
	// MaxUndoVersionBytes bounds WayBack.Version.
	MaxUndoVersionBytes = 256
)

// undoContract is the declaration as the Init answer carries it; nil for none.
func undoContract(u AbilityUndo) *contract.AbilityUndo {
	if !u.declared() {
		return nil
	}
	return &contract.AbilityUndo{By: u.By, Check: u.Check, NoUndo: string(u.NoUndo), Compensation: u.Compensation,
		Bin: u.Bin}
}

// reachedByUndo reports whether both doors an Undo is pressed at reach a: the panel's (CallerKindAI) and a connected
// app's command undo (CallerKindMCP). Core runs an inverse through its agent pipeline, which refuses a kind an ability
// does not name; one only some doors reach is an Undo that works for one person and fails for another.
func reachedByUndo(a Ability) bool {
	return len(a.Callers) == 0 || (slices.Contains(a.Callers, CallerKindAI) && slices.Contains(a.Callers, CallerKindMCP))
}

// changesNothing reports whether an ability of class c changes nothing, so has nothing to take back.
func changesNothing(c Class) bool { return c == ClassRead || c == ClassAnalyze }

// checkAbilityUndo refuses a way back Core could not take: one that names an ability this plugin does not declare, a
// person's own act, a door an Undo is not pressed at, an inverse that changes nothing or obliges less than the change
// (a money change undone by something that is not money, among them), a check that is not a read or is called with
// more or less than the target, or a reason Core does not translate.
func checkAbilityUndo(list []Ability) error {
	other := undoAbilities(list)
	for _, a := range list {
		if !a.Undo.declared() {
			continue
		}
		if changesNothing(a.Class) {
			return fmt.Errorf("ability %q is of class %q and changes nothing to take back — declare no Undo", a.Name, a.Class)
		}
		if err := checkUndo(fmt.Sprintf("ability %q", a.Name), a.Effect, abilityRule(a), a.Undo, other); err != nil {
			return err
		}
	}
	return nil
}

// undoNamer finds, for the declaration subject reads as, the ability of this plugin a declaration names in a role
// (inverse, check, compensation) — refusing one this plugin does not declare, a person's own act, or one a door an
// Undo is pressed at does not reach.
type undoNamer func(subject, role, name string) (Ability, error)

// undoAbilities is the undoNamer over one plugin's abilities; the first declaration of a name wins, as for Run.
func undoAbilities(list []Ability) undoNamer {
	byName := map[string]Ability{}
	for _, a := range list {
		if _, seen := byName[a.Name]; !seen {
			byName[a.Name] = a
		}
	}
	return func(subject, role, name string) (Ability, error) {
		o, ok := byName[name]
		switch {
		case !ok:
			return o, fmt.Errorf("%s names %q as its %s, which this plugin does not declare", subject, name, role)
		case abilityRule(o).humanOnly:
			return o, fmt.Errorf("%s names %q as its %s, whose effect %q is a person's own act that no tool "+
				"performs", subject, name, role, o.Effect)
		case !reachedByUndo(o):
			return o, fmt.Errorf("%s names %q as its %s, which does not take calls from both doors an Undo is "+
				"pressed at — give it no Callers, or name CallerKindAI and CallerKindMCP", subject, name, role)
		}
		return o, nil
	}
}

// checkUndo holds ONE declared way back to what Core can run, for the change subject names ("ability \"x\"", "row
// action \"refund\" of page \"orders\""), whose effect is effect and whose rule is rule — the same rules for an ability
// and for a row action, a bulk action or a form (v0.85.0). The caller has already refused a change that changes
// nothing.
func checkUndo(subject string, effect Effect, rule effectRule, u AbilityUndo, other undoNamer) error {
	switch {
	case u.Bin && (u.By != "" || u.NoUndo != ""):
		return fmt.Errorf("%s says its change went to the bin (Bin) and names another way back (%s) — choose one",
			subject, describeUndo(AbilityUndo{By: u.By, NoUndo: u.NoUndo}))
	case u.Bin && u.Check != "":
		return fmt.Errorf("%s names a check (%q) beside the bin — a check guards an inverse (By); the bin's "+
			"restore needs none", subject, u.Check)
	case u.Bin && u.Compensation != "":
		return fmt.Errorf("%s names a compensation (%q) beside the bin, which takes the change back — a "+
			"compensation is only for a change with none (NoUndo)", subject, u.Compensation)
	case u.Bin:
		return nil
	case u.By != "" && u.NoUndo != "":
		return fmt.Errorf("%s declares both a way back (%q) and none (%q) — choose one", subject, u.By, u.NoUndo)
	case u.By != "":
		if u.Compensation != "" {
			return fmt.Errorf("%s has a way back, so it needs no compensation (%q)", subject, u.Compensation)
		}
		inv, err := other(subject, "inverse", u.By)
		if err != nil {
			return err
		}
		if changesNothing(inv.Class) {
			return fmt.Errorf("%s names %q as its inverse, which is of class %q and changes nothing — "+
				"name the ability that puts the change back", subject, u.By, inv.Class)
		}
		if effect == EffectMoney && inv.Effect != EffectMoney {
			return fmt.Errorf("%s moves money (effect money), and its inverse %q does not — taking a money "+
				"change back moves money too, so declare the inverse's effect money", subject, u.By)
		}
		// AN INVERSE MAY BE STRICTER, NEVER WEAKER (Core's module Rule.Loses): an Undo is a call of its own, and an
		// inverse that drops an obligation the change had — asked every call, asked before a run, charged — is a
		// door round it. A change with no effect is outward to Core, so its inverse must ask before a run too.
		if lost := rule.loses(abilityRule(inv)); len(lost) > 0 {
			return fmt.Errorf("%s is undone by %q, which drops what the change obliges: %s — declare an inverse "+
				"whose effect obliges at least as much", subject, u.By, strings.Join(lost, ", "))
		}
		if u.Check != "" {
			chk, err := other(subject, "check", u.Check)
			if err != nil {
				return err
			}
			if chk.Class != ClassRead {
				return fmt.Errorf("%s names %q as its check, which is of class %q — a check only reads, "+
					"so it must be of class read", subject, u.Check, chk.Class)
			}
			if err := checkSchemaIsTarget(chk.InputSchema); err != nil {
				return fmt.Errorf("%s names %q as its check, whose input schema %v — Core calls a check "+
					"with the target alone, {\"kind\": string, \"id\": string}, both required", subject, u.Check, err)
			}
		}
	case u.NoUndo != "":
		if !u.NoUndo.Known() {
			return fmt.Errorf("%s says it has no way back because %q, which Core does not translate — use "+
				"one of %v", subject, u.NoUndo, UndoReasons())
		}
		if u.Compensation != "" {
			if _, err := other(subject, "compensation", u.Compensation); err != nil {
				return err
			}
		}
	case u.Check != "":
		return fmt.Errorf("%s names a check (%q) and no inverse for it to guard — set By", subject, u.Check)
	default:
		return fmt.Errorf("%s names a compensation (%q) and no reason there is no way back — use NoUndo",
			subject, u.Compensation)
	}
	return nil
}

// checkSchemaIsTarget holds a check's input schema to what Core calls it with: an object of exactly "kind" and "id",
// both strings, both required. The error reads after "whose input schema".
func checkSchemaIsTarget(raw json.RawMessage) error {
	var schema struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &schema) != nil || schema.Type != "object" {
		return fmt.Errorf("is not an object of kind and id")
	}
	for name, p := range schema.Properties {
		if name != "kind" && name != "id" {
			return fmt.Errorf("takes %q as well", name)
		}
		if p.Type != "string" {
			return fmt.Errorf("takes %q as %q, not a string", name, p.Type)
		}
	}
	for _, name := range []string{"kind", "id"} {
		if _, ok := schema.Properties[name]; !ok {
			return fmt.Errorf("does not take %q", name)
		}
		if !slices.Contains(schema.Required, name) {
			return fmt.Errorf("does not mark %q required", name)
		}
	}
	return nil
}

// wayBacks are the declared inverses, by the hook of the ability that declares one.
type wayBacks map[string]AbilityUndo

// declaredWayBacks indexes the abilities declared with UndoBy or Bin — the two whose calls carry a way back (the first
// declaration of a name wins, as for Run).
func declaredWayBacks(list []Ability) wayBacks {
	out := wayBacks{}
	for _, a := range list {
		hook := AbilityHook(a.Name)
		if _, seen := out[hook]; !seen && a.Undo.carriesWayBack() {
			out[hook] = a.Undo
		}
	}
	return out
}

// keep holds one call's answer to its declared way back: the answer as it was when it carries none, or a sound one;
// without its `undo` field, and logged, when that way back could not run — the change happened, so the call still
// succeeds, and Core records it as having no way back. An ability with no declared inverse and no bin is never touched: an
// `undo` field of its own is its own business.
func (w wayBacks) keep(hook string, args argSchemas, out []byte) []byte {
	decl, ok := w[hook]
	if !ok {
		return out
	}
	return keepWayBack(hook, out, func(raw json.RawMessage) error { return checkWayBack(decl, args, raw) })
}

// keepWayBack is out as it is when its `undo` passes check (or it has none, or is not a JSON object); without the
// field, and logged, when it does not.
func keepWayBack(hook string, out []byte, check func(json.RawMessage) error) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(out, &fields) != nil {
		return out
	}
	raw, ok := fields["undo"]
	if !ok {
		return out
	}
	err := check(raw)
	if err == nil {
		return out
	}
	defaultLogger().Error("a way back was taken off an answer: Core records the change with none",
		"hook", hook, "error", err)
	delete(fields, "undo")
	b, merr := json.Marshal(fields)
	if merr != nil {
		return out
	}
	return b
}

// checkWayBack is one call's way back against its declaration, within Core's bounds. With an inverse (By): an object
// of arguments the inverse's schema accepts, a whole target (always), and a version exactly when there is a check to
// compare it with. With the bin (Bin): the target alone, naming a bin entry as Core.Trash takes one.
func checkWayBack(decl AbilityUndo, args argSchemas, raw json.RawMessage) error {
	var wb struct {
		Args    json.RawMessage `json:"args"`
		Target  UndoTarget      `json:"target"`
		Version string          `json:"version"`
	}
	if err := json.Unmarshal(raw, &wb); err != nil {
		return fmt.Errorf("undo is not a way back ({\"args\", \"target\", \"version\"}): %w", err)
	}
	var obj map[string]any
	if s := strings.TrimSpace(string(wb.Args)); s == "" || s == "null" {
		obj = map[string]any{}
	} else if err := json.Unmarshal(wb.Args, &obj); err != nil || obj == nil {
		return fmt.Errorf("undo.args is not a JSON object")
	}
	if decl.Bin {
		// The bin's restore takes nothing but the entry, and Core finds the entry by (this plugin, kind, id) alone.
		switch {
		case len(obj) > 0:
			return fmt.Errorf("undo.args is set and the change went to the bin, whose restore takes none — " +
				"name the bin entry in undo.target alone")
		case wb.Version != "":
			return fmt.Errorf("undo.version is set and the change went to the bin, which has no check to compare it")
		}
		if err := validTrashRef(wb.Target.Kind, wb.Target.ID); err != nil {
			return fmt.Errorf("undo.target does not name a bin entry as Core.Trash takes one: %w", err)
		}
		return nil
	}
	if len(wb.Args) > MaxWayBackArgsBytes {
		return fmt.Errorf("undo.args is %d bytes, over Core's %d (MaxWayBackArgsBytes)", len(wb.Args), MaxWayBackArgsBytes)
	}
	if r, ok := args[AbilityHook(decl.By)]; ok {
		if err := r.Validate(obj); err != nil {
			return fmt.Errorf("undo.args do not match the input schema of %q: %s", decl.By, schemaFailure(err))
		}
	}
	// The target, whole, always: Core finds the later changes an Undo would overwrite by it, and finds none without one.
	if wb.Target.Kind == "" || wb.Target.ID == "" {
		return fmt.Errorf("undo.target needs both its kind and its id — Core finds the later changes an Undo would " +
			"overwrite by them")
	}
	if err := undoName("undo.target.kind", wb.Target.Kind, MaxUndoKindBytes); err != nil {
		return err
	}
	if err := undoName("undo.target.id", wb.Target.ID, MaxUndoIDBytes); err != nil {
		return err
	}
	switch {
	case decl.Check != "" && wb.Version == "":
		return fmt.Errorf("the declared check %q has nothing to compare without undo.version", decl.Check)
	case decl.Check == "" && wb.Version != "":
		return fmt.Errorf("undo.version is set and no check is declared to compare it — declare AbilityUndo.Check")
	case wb.Version != "":
		return undoName("undo.version", wb.Version, MaxUndoVersionBytes)
	}
	return nil
}

// undoName is Core's rule for a way back's names (its undoName): within max bytes, with no control character.
func undoName(what, s string, max int) error {
	switch {
	case len(s) > max:
		return fmt.Errorf("%s is %d bytes, over Core's %d", what, len(s), max)
	case strings.IndexFunc(s, unicode.IsControl) >= 0:
		return fmt.Errorf("%s holds a control character", what)
	}
	return nil
}
