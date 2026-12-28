package nilda

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/metadata"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// Core is the plugin's typed door into Nilda: plain-Go wrappers over HostService. Only the granted
// capabilities are usable — Core (the server side) enforces deny-by-default on EVERY call; an
// undeclared capability fails with a PermissionDenied gRPC error, never silently.
type Core struct {
	PluginKey    string
	NildaVersion string
	Granted      []string // the granted capability keys
	DatastoreDSN string   // scoped least-privilege DSN (own schema only); empty unless `datastore`
	// RoutePrefix is the URL prefix Core proxies to this plugin, from your manifest ("/sso"). Empty unless
	// `route` was granted.
	//
	// Use it when you register your handlers: the proxy forwards the FULL path, so a mux entry for
	// "/backchannel-logout" never matches. `core.Route("/backchannel-logout")` builds the right one.
	RoutePrefix string
	// SiteURL is the site's PUBLIC address, no trailing slash ("https://shop.example"): the owner's Settings →
	// General address, or the program's own while none is set. Empty only on a Core older than v0.10.4's.
	//
	// What a processor calls back is SiteURL + Route("/webhook"). Core RESTARTS a plugin that has a route when the
	// address changes, so a running plugin always holds the current one and can re-register what it registered
	// on the old one.
	SiteURL     string
	KVNamespace string // informational; KV ops go through the host

	// PreviousVersion is the version this plugin last COMPLETED an Init at, or "" on a fresh install.
	// Read it with IsFirstRun / UpgradedFrom rather than comparing strings by hand.
	PreviousVersion string

	// logger is this plugin's own, named after its key so a line in the operator's log says which plugin
	// wrote it. Built at Init; Log() falls back to the unnamed process logger before that. See log.go.
	logger *slog.Logger

	host contract.HostServiceClient
	// settings are the values the site owner typed on this plugin's declared admin pages (adminpage.go).
	// Read them with Setting/SettingBool/SettingNumber/HasSetting — never by reaching in here, so a nil
	// Core stays safe.
	settings map[string]any
	// reads notes how the settings are read while Init runs (warnMisreadSettings); nil on a Core Serve did not make. A
	// pointer: Core is passed by value where it prints itself (redactprint.go).
	reads *settingReads

	// api is how the plugin READS AND WRITES real data — Core's own /api/rest/v1, with a scoped token
	// (api.go). nil when no granted capability implies API access. See HasAPI/API.
	api *API
}

// HasCapability reports whether a capability was granted (a convenience mirror of the server-side
// enforcement — the server is the authority).
func (c *Core) HasCapability(key string) bool { return slices.Contains(c.Granted, key) }

// Reading and writing Nilda's data is Core.API() — see api.go.
//
// This file used to carry typed wrappers over five gRPC read methods: Site, PageBySlug, ContentList,
// UserByID, MediaByID. They are gone, and their removal is the point of contract v2. Between them they
// could fetch one page by slug and page through one content type, and they could not write at all — so a
// plugin author who needed anything else (filter by a field, create a product, upload an image, delete a
// row) had nowhere to go, and no application-class plugin could exist.
//
// A plugin now calls Core's own API with a scoped token, which is the same surface every first-party
// feature and external integration uses. What replaced each of them:
//
//	Site()          -> api.Get(ctx, "/site", nil, &out) (title, description, base_url, locale, timezone)
//	PageBySlug(s)   -> api.Get(ctx, "/pages/"+url.PathEscape(s), nil, &out)
//	ContentList(t)  -> api.Get(ctx, "/content/"+t, url.Values{"page": {"1"}}, &out)
//	UserByID(id)    -> api.Get(ctx, "/users/"+id, nil, &out)
//	MediaByID(id)   -> api.Get(ctx, "/media/"+id, nil, &out)
//
// and, newly possible: api.Post(ctx, "/content/"+t, item, &created), api.Patch, api.Delete, api.UploadMedia,
// bulk import, GraphQL. A plugin holding `datastore` can also query Core's published data in SQL through
// the read-only views, joining it against its own tables in one statement.

// ---- email (requires `email`) ----

// SendEmail sends mail through Core's mailer. Core fixes the sender identity, so a plugin cannot forge the
// site's address — and a booking plugin sends its own confirmations without needing SMTP credentials of its
// own, or the owner configuring mail a second time.
//
// Bounded per plugin, because the site's own password resets travel on the same sending reputation: 60 may
// leave at once, and the allowance refills at one a second — 60 a minute sustained. Past it the call answers
// codes.ResourceExhausted at once, with a google.rpc.RetryInfo detail saying when there is room again; slow
// down and retry.
func (c *Core) SendEmail(ctx context.Context, to, subject, body string) error {
	_, err := c.host.SendEmail(ctx, &contract.SendEmailRequest{To: to, Subject: subject, Body: body})
	return err
}

// SendLocalizedEmail is SendEmail with an explicit language, so the message carries the right `dir`/`lang`
// instead of rendering as direction-less HTML — the exact KNOWN_ISSUES E-5 fix Core's own account mail
// already has (internal/email/direction.go), now reachable from here too. Pass the recipient's actual
// language if you know it ("fa", "ar", "en", ...); an empty string is identical to calling SendEmail.
//
//	core.SendLocalizedEmail(ctx, order.CustomerEmail, subject, body, "fa")
func (c *Core) SendLocalizedEmail(ctx context.Context, to, subject, body, lang string) error {
	_, err := c.host.SendEmail(ctx, &contract.SendEmailRequest{To: to, Subject: subject, Body: body, Lang: lang})
	return err
}

// SendTransactionalEmail sends a message the recipient needs because of something they did — an order
// confirmation, a payment receipt, a download link, a return — rather than marketing. Core sends it on its urgent
// lane, with no unsubscribe footer, and to a recipient who unsubscribed from marketing too: a buyer who once left a
// newsletter must still get the receipt for what they bought. Only a hard bounce or a spam complaint stops it.
//
// text is the plain-text part. html, when not empty, is the HTML part: Core keeps an allow-list of tags
// (paragraphs, headings, lists, links, images, emphasis) and drops everything else, so you may show a picture but
// never run anything. Leave html empty and the HTML part is text, escaped. lang works as in SendLocalizedEmail.
//
// Do not use it for a newsletter, a basket reminder or anything a recipient could reasonably not want: those are
// SendLocalizedEmail, which carries the unsubscribe link the law asks for.
//
// nil means the provider accepted it. A refusal is never nil: MailAddressBlocked says the address does not take mail,
// MailDeferred that Core did not send it now (the site's email paused, its daily allowance spent, or too many sent too
// fast) and when to ask again — act on those, never assume it went.
//
//	core.SendTransactionalEmail(ctx, order.CustomerEmail, subject, text, htmlPart, "de")
func (c *Core) SendTransactionalEmail(ctx context.Context, to, subject, text, html, lang string) error {
	_, err := c.host.SendEmail(ctx, &contract.SendEmailRequest{To: to, Subject: subject, Body: text, Html: html,
		Lang: lang, Transactional: true})
	return err
}

// ---- auth (requires `auth_provider`) ----

// RevokeIdentity ends every session of the person linked to one identity of yours.
//
// You cannot sign anybody IN through this door — that is the whole shape of a sign-in plugin, where you
// return an assertion and Core decides what it means. You can sign somebody OUT, and the asymmetry is
// deliberate: creating authority has to be Core's, destroying it is safe to delegate, because the worst a
// hostile plugin does with it is log people out.
//
// It is what makes deprovisioning real. Somebody leaves the company, the directory disables them, and your
// back-channel logout endpoint hears about it — this is how you make their session here end in the same
// second rather than at whatever hour it happened to expire.
//
//	// on your own route, after validating the provider's logout token
//	n, err := core.RevokeIdentity(ctx, "sso", claims.Subject, "back-channel logout from "+claims.Issuer)
//
// `provider` is your LOCAL key. Core will only revoke identities recorded under a provider you own, so
// naming somebody else's is refused rather than obeyed. Returns how many sessions ended; zero is not an
// error — the person may simply not have been signed in.
func (c *Core) RevokeIdentity(ctx context.Context, provider, subject, reason string) (int, error) {
	res, err := c.host.RevokeIdentity(ctx, &contract.RevokeIdentityRequest{
		Provider: provider, Subject: subject, Reason: reason,
	})
	if err != nil {
		return 0, err
	}
	return int(res.SessionsEnded), nil
}

// ---- kv (scoped Dragonfly namespace) ----
//
// At most 500 calls a second per plugin (bursts of 1,000), all four methods together — the store is shared
// with the site's sessions and cache. Past that a call answers codes.ResourceExhausted at once, with a
// google.rpc.RetryInfo detail saying when there is room again. A write to a FULL namespace answers
// ResourceExhausted too, with no RetryInfo: waiting alone makes room there only as your keys with a TTL expire —
// delete keys, or give them one.

func (c *Core) KVGet(ctx context.Context, key string) (string, bool, error) {
	res, err := c.host.KVGet(ctx, &contract.KVGetRequest{Key: key})
	if err != nil {
		return "", false, err
	}
	return res.Value, res.Found, nil
}

// KVSet stores value under key. A ttl of zero (or less) keeps it until it is deleted; a positive ttl is kept
// in whole seconds, ROUNDED UP — the wire carries seconds, and 0 there means "never expire", so a 500ms TTL
// used to be truncated into a value that lived forever (the 2026-09-23 plugin hunt's M11).
func (c *Core) KVSet(ctx context.Context, key, value string, ttl time.Duration) error {
	_, err := c.host.KVSet(ctx, &contract.KVSetRequest{Key: key, Value: value, TtlSeconds: ttlSeconds(ttl)})
	return err
}

// ttlSeconds is a TTL on the wire: 0 for none, otherwise whole seconds rounded up so it never reaches 0.
func ttlSeconds(ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}
	return int64((ttl + time.Second - 1) / time.Second)
}

func (c *Core) KVDel(ctx context.Context, key string) error {
	_, err := c.host.KVDel(ctx, &contract.KVDelRequest{Key: key})
	return err
}

func (c *Core) KVIncr(ctx context.Context, key string) (int64, error) {
	res, err := c.host.KVIncr(ctx, &contract.KVIncrRequest{Key: key})
	if err != nil {
		return 0, err
	}
	return res.Value, nil
}

// ---- events ----

// Emit publishes a plugin-originated event into Core's event pipeline (requires `events`).
//
// Name it under your own key — `shop` emits `shop.order_paid`, which c.PluginKey + ".order_paid" builds — or
// under a namespace a capability you hold owns (`commerce.*` and `ecommerce.*` are the site's shop's). A name
// with no namespace — no dot, or nothing on one side of it — answers InvalidArgument; any other name that is
// not yours PermissionDenied,
// and so do Core's own namespaces (`content.*`, `form.*`, …) to every plugin: a subscriber has nothing but the
// name to tell it who sent an event, so a name anyone could use is a forgery.
//
// At most 20 a second per plugin (bursts of 100) — each is a fan-out to every subscriber. Past that the call
// answers codes.ResourceExhausted at once, with a google.rpc.RetryInfo detail saying when there is room
// again. Emit returns once Core has STORED the event for every subscriber, before any of them has run, so an
// Emit inside one of your hooks does not spend that hook's time; an error means it was not stored (its data is
// not JSON, or Core could not write it). Core then delivers it to each subscriber on its own, retrying one that
// cannot take it for about three days, with the same id every time (EventOf). And events are not ordered: a
// retried event can arrive after one emitted later, so two you emit a moment apart can reach a subscriber the
// other way round.
func (c *Core) Emit(ctx context.Context, eventType string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// An HTTP header cannot mark an event, which travels over gRPC: the call it is emitted for rides the call's
	// metadata instead, under CallHeader's name (gRPC lowercases it: x-nilda-call).
	if id := CallOf(ctx).RequestID; id != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, CallHeader, id)
	}
	_, err = c.host.EmitEvent(ctx, &contract.EmitEventRequest{Type: eventType, DataJson: raw})
	return err
}

// NewCoreForTest builds a Core over an existing HostService client — the plumbing behind the nildatest
// package, NOT the way to write a plugin test.
//
// Prefer nildatest, which supplies a working fake host: passing nil here means any host call — KVGet,
// Emit, SendEmail — dereferences a nil client and panics, and the panic names gRPC internals rather than
// the missing dependency. That is a trap for exactly the author this helper exists for.
//
// ONE constructor, taking the API arguments. There were two, and the shorter one was the trap twice over:
// it had no API client at all, so a Core built with it could not exercise core.API() — the half of a
// plugin most worth testing. An author who found the short name first got the useless Core, which is what
// a name being available does. baseURL/token empty means no API client, which is what the plugin-side
// half of nildatest wants; newAPI already reads it that way.
//
// It cannot live in nildatest: the fields it sets — the host client and the API client — are unexported,
// and a second package cannot set them.
// That is also why it stays exported, and why the compatibility policy in README.md scopes it out of the
// stable surface along with contract/.
func NewCoreForTest(pluginKey string, granted []string, host contract.HostServiceClient,
	baseURL, token string, scopes []string) *Core {
	return &Core{PluginKey: pluginKey, Granted: granted, host: host, api: newAPI(baseURL, token, scopes)}
}

// Route is the full path one of your handlers should be registered at.
//
//	mux.HandleFunc(core.Route("/backchannel-logout"), p.logout)   // -> "/sso/backchannel-logout"
//
// Core proxies your declared prefix and forwards the whole path, so a handler registered at the bare name
// is never reached. This exists so the prefix is written once, in your manifest, rather than twice.
func (c *Core) Route(path string) string {
	if c == nil || c.RoutePrefix == "" {
		return path
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return strings.TrimRight(c.RoutePrefix, "/") + path
}

// SetSettingsForTest fills in the values an owner would have typed on this plugin's admin pages.
//
// Exported for nildatest.SetSettings, which is what an author should call. Here rather than there because
// `settings` is unexported and giving it a setter of its own would be a second way to write it.
func SetSettingsForTest(c *Core, values map[string]any) {
	if c == nil {
		return
	}
	c.settings = values
}

// NewCoreForTestWithAPI was folded into NewCoreForTest, which now takes the API arguments. Two spellings
// of one constructor meant the shorter name built the Core that could not reach core.API() — and the
// shorter name is the one an author finds first.
