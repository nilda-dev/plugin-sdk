package nilda

import (
	"context"
	"time"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// CallInfo is what Core said about the hook call being handled, beside its name and payload: which request led to
// it, and — for a call relayed by Core's service desk from another plugin — the contract, the asking plugin and the
// caller's idempotency key. Every field is empty from a Core that does not fill it, and Core's own hooks carry no
// Contract or Caller.
type CallInfo struct {
	// RequestID is the id of the request that led to this call, as Core's own log lines carry it — log it beside
	// yours and one search finds both halves of a failure.
	RequestID string
	// Contract is the service-desk contract the call belongs to, e.g. "shipping.carrier/v1".
	Contract string
	// Caller is the key of the plugin that asked, for a service-desk call.
	Caller string
	// IdempotencyKey is the caller's key for this operation: a call repeated with the same key must have the effect
	// of one — the second label purchase, the second refund, must not happen.
	IdempotencyKey string
	// ViaAssistant is true when the site's assistant — the panel's chat, the app's, or a connected AI app — asked for
	// this call rather than a person's own press (v0.41.0): hold the assistant to your own limits on every door it
	// can reach, an admin screen's button as much as an ability.
	ViaAssistant bool
	// CallerKind is which door Core took this call through (v0.53.0): CallerKindAI, CallerKindMCP,
	// CallerKindImporter, CallerKindOwnerUI or CallerKindSiteBuild (v0.84.1). Core's own code sets it on the wire, never from the payload, so a
	// model that writes an ability's arguments cannot write this; empty from a Core that does not say and on Core's
	// own hooks. Read it with CallerKind.
	CallerKind string
	// ActorUserID is the Core user id of the person the door acted for — who pressed a row action or saved a form, who
	// asked the site's assistant, who ran an import (v0.62.0). Core sets it from the session, never from the payload, so
	// a model cannot write it; "" on Core's own hooks, a service-desk call, a visitor's call and from an older Core. Keep
	// it on what the action changed ("refunded by"): a Core user id, never a name or an address.
	ActorUserID string
	// RunKind is whether this call stands on its own or is a step of a build or an automation rule (v0.94.0):
	// RunKindCall, RunKindBuild or RunKindAutomation. CallerKind cannot say it: a build's or a rule's step comes through
	// the same door as the assistant's own call. Core's own code sets it on the wire, never from the payload; empty when
	// Core does not say (RunKind lists when). Read it with RunKind.
	RunKind string
}

// CallHeader is the HTTP header on which the API client names the call it is serving (v0.56.0): inside a hook call
// whose request Core named (CallOf(ctx).RequestID), every request a plugin makes through core.API() with that ctx
// carries the id, and an event it emits with that ctx (Core.Emit) carries the same id in its gRPC metadata, under
// the key x-nilda-call. Core reads it to keep the callbacks a plugin makes while serving one of Core's own calls —
// an importer's — quiet: Core does not answer them as if somebody else had changed the site. It names a call only
// while that call is in flight; once the call returns, Core finds nothing under the id, and the request is treated
// as any other. A label, not a secret — like X-Nilda-Plugin, it says nothing a plugin's token does not.
const CallHeader = "X-Nilda-Call"

// The caller kinds Core sends (CallInfo.CallerKind, Ability.Callers). A kind names a door, never a person.
const (
	// CallerKindAI is the site's assistant: the panel's chat, the app's, or Core's admin tools pressing a button or
	// saving a form for it.
	CallerKindAI = "ai"
	// CallerKindMCP is a connected AI app over Remote MCP, or a connector's direct REST invoke.
	CallerKindMCP = "mcp"
	// CallerKindImporter is Core's own importer, which hands a plugin a document the owner uploaded and no model
	// has held.
	CallerKindImporter = "importer"
	// CallerKindOwnerUI is a person's own press in the panel or the app: a row action, a form save.
	CallerKindOwnerUI = "owner_ui"
	// CallerKindSiteBuild is Core's site build (v0.84.1): the build making a new site's starting content — the shop's
	// draft products, its sample products, its pages and shipping zones — from the owner's brief. Core's own code
	// decides what each call asks for; the words in it (a sample's name and sentence) a model wrote, so ViaAssistant
	// is true on such a call and its arguments are held to the ability's schema as the assistant's are. Before
	// v0.84.1 Core sent the build's calls as CallerKindAI, and a plugin could not tell the build from the assistant:
	// let the build do what the assistant may not only when the kind is this one, never on ViaAssistant alone. No
	// agent door — the panel's chat, a connected AI app — is ever this kind.
	CallerKindSiteBuild = "site_build"
)

// CallerKind returns which door Core took the call ctx belongs to, and false when Core did not say — an older Core,
// one of Core's own hooks, or outside a call. Never read the kind from your arguments: they are what a model wrote.
// A door that must not open to a model fails closed on false:
//
//	kind, ok := nilda.CallerKind(ctx)
//	if !ok || kind != nilda.CallerKindImporter {
//		return nil, errors.New("this action takes calls from Core's importer only")
//	}
//
// In a test, nilda.WithCallInfo(ctx, nilda.CallInfo{CallerKind: nilda.CallerKindImporter}) sets it.
func CallerKind(ctx context.Context) (string, bool) {
	kind := CallOf(ctx).CallerKind
	return kind, kind != ""
}

// knownCallerKind reports whether kind is one Core sends.
func knownCallerKind(kind string) bool {
	switch kind {
	case CallerKindAI, CallerKindMCP, CallerKindImporter, CallerKindOwnerUI, CallerKindSiteBuild:
		return true
	}
	return false
}

// The run kinds Core sends (CallInfo.RunKind, v0.94.0): whether the call stands on its own or is a step of a build or a
// rule, where CallerKind says through which door it came. Core's gate runs at every one of them.
const (
	// RunKindCall is a call that stands on its own: a person's own press or save, or a call of the site's assistant or a
	// connected AI app put through Core's gate now. It does not say a question was asked: Core asks by the effect, and a
	// connected app's level answers for an ordinary change. For an ability whose effect always asks (Effect.AlwaysAsks),
	// called by CallerKindAI or CallerKindMCP, it does: Core asked about this call, with these arguments, and was answered
	// yes. Over CallerKindMCP the connected app puts that question to the person, and Core takes its answer. A bulk action is asked once for all its rows, so its batches are calls of their own while the asked call works through
	// them, and while the person carries the run on in the panel.
	RunKindCall = "call"
	// RunKindBuild is a step of a build, or a call Core's own code makes for a new site: its site build making the
	// content, its setup checklist reading what is there. Nobody was asked at
	// this call. It does not say a person approved the plan: a plan none of whose steps asks starts with no question, and
	// a connected app's level can answer for the others — never for a step whose effect asks the assistant every time
	// (EffectCatalogue), which starts on a person's yes alone.
	RunKindBuild = "build"
	// RunKindAutomation is a step of an automation rule, fired by an event. Nobody was asked at this call, and nobody is
	// there.
	RunKindAutomation = "automation"
)

// RunKind returns whether the call ctx belongs to stands on its own or is a step of a build or an automation, and
// false when Core did not say: an older Core, one of Core's own hooks, a service-desk call, a visitor's call, Core's
// importer, the batches of a bulk run the assistant carries on after the call that was asked, a save the assistant's
// change across picked rows makes, or outside a call. A door that must know the
// person was asked at this very call fails closed on false:
//
//	// Inside an ability whose effect always asks, called by nilda.CallerKindAI or nilda.CallerKindMCP.
//	kind, ok := nilda.RunKind(ctx)
//	askedNow := ok && kind == nilda.RunKindCall
//
// Never read it from your arguments: they are what a model wrote. In a test, nilda.WithCallInfo sets it.
func RunKind(ctx context.Context) (string, bool) {
	kind := CallOf(ctx).RunKind
	return kind, kind != ""
}

// EventInfo is the CloudEvents 1.0 context of the event being handled (Core owner decision D13): the type and data
// are HandleEvent's own arguments. Empty from a Core that does not fill it.
type EventInfo struct {
	// ID is unique per event, and a redelivery of the same event keeps it: an event seen before is a repeat to drop.
	ID string
	// Source is who emitted it, set by Core and never by the emitter: "/core" or "/plugins/<key>".
	Source string
	// Time is when it happened; zero when Core did not say.
	Time time.Time
	// Subject is what the event is about within its source, e.g. an order id.
	Subject string
	// DataSchema is the URI of the data's schema, when one is published.
	DataSchema string
}

type callInfoKey struct{}
type eventInfoKey struct{}

// CallOf returns what Core said about the hook call ctx belongs to. Read it inside HandleHook, an ability's Run, or
// any provider method the SDK calls for a hook; anywhere else it is the zero value.
func CallOf(ctx context.Context) CallInfo {
	ci, _ := ctx.Value(callInfoKey{}).(CallInfo)
	return ci
}

// WithCallInfo returns ctx carrying ci, as Core's call would — for a test (nildatest's service desk uses it) that
// drives a provider method directly and needs CallOf to answer who asked. From v0.23.0.
func WithCallInfo(ctx context.Context, ci CallInfo) context.Context {
	return context.WithValue(ctx, callInfoKey{}, ci)
}

// EventOf returns the CloudEvents context of the event ctx belongs to. Read it inside HandleEvent; anywhere else it
// is the zero value.
func EventOf(ctx context.Context) EventInfo {
	ei, _ := ctx.Value(eventInfoKey{}).(EventInfo)
	return ei
}

// withCall puts a hook request's call context where CallOf finds it.
func withCall(ctx context.Context, req *contract.HookRequest) context.Context {
	ci := CallInfo{RequestID: req.GetRequestId(), Contract: req.GetContract(), Caller: req.GetCaller(),
		IdempotencyKey: req.GetIdempotencyKey(), ViaAssistant: req.GetViaAssistant(), CallerKind: req.GetCallerKind(),
		ActorUserID: req.GetActorUserId(), RunKind: req.GetRunKind()}
	if ci == (CallInfo{}) {
		return ctx
	}
	return context.WithValue(ctx, callInfoKey{}, ci)
}

// withEvent puts an event request's CloudEvents context where EventOf finds it. A time that is not RFC 3339 is left
// zero rather than failing the event: the event itself still happened.
func withEvent(ctx context.Context, req *contract.EventRequest) context.Context {
	ei := EventInfo{ID: req.GetId(), Source: req.GetSource(), Subject: req.GetSubject(), DataSchema: req.GetDataschema()}
	if t, err := time.Parse(time.RFC3339Nano, req.GetTime()); err == nil {
		ei.Time = t
	}
	if ei == (EventInfo{}) {
		return ctx
	}
	return context.WithValue(ctx, eventInfoKey{}, ei)
}
