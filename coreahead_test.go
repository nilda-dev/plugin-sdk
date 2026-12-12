package nilda

import (
	"strings"
	"testing"
)

// SURFACE THIS SDK PUBLISHES BEFORE CORE SERVES IT. The truth tests hold the SDK to Core's working source (../core), so
// a contract change made SDK-first — the plan's order: the SDK step, then Core's — would fail them until Core lands it.
// Rather than weaken a guard, each guard skips exactly the items listed here, and the list says what Core must add and
// in which step. TestTheSurfaceAheadOfCoreIsStillAhead fails the moment Core has an item, so the entry is removed in
// the change that lands it: an SDK-first step adds an entry, Core's step takes it out, and the list is empty once Core
// has caught up.
//
// Each item is the guard's own word for it ("hook payment.reprice", "route POST /payments/sessions/:id/reprice",
// "session client_action", "bridge shown_total"), with the source Core will have when it has it. The list may be empty:
// then every guard holds the whole surface, and this test checks nothing because nothing is ahead.
var aheadOfCore = map[string]struct {
	step  string   // the plan's step that lands it in Core
	file  []string // where in Core it will be
	probe string   // what that file says once it is there
}{
	// Core landed X2b (the reprice hook and route, the session's client_action) in core #178 and the bridge's
	// shown_total, shipping_option and press in the same PR (core ba8a428bf).

	// Core landed the session's risk (plan 10.3 F1) in core #181.

	// Core landed the session's item lines and breakdown (plan 10.15) in core #223.

	// Core landed the widget limits, widget.check, the look quote and the widget's shop (v0.73.0, v0.74.0) in core
	// #608-#616.

	// The basket door (v0.75.0): Core keeps the shop's Basket beside its other doors (CommerceEndpointSet, kept by
	// sameOriginOnly under the shop's route), so a widget finds it on WidgetRenderRequest.Shop.
	"commerce endpoint basket": {"Core keeps CommerceEndpoints.Basket (v0.75.0)",
		[]string{"internal", "plugin", "commerce.go"}, `json:"basket`},

	// A gateway supersedes its own dispute by the one that carries its money (v0.85.0; PayPal's P-33): the route, and
	// the dispute's superseded_by.
	"route POST /payments/disputes/:id/supersede": {"Core serves a gateway's supersede of its own dispute (v0.85.0)",
		[]string{"internal", "payments", "rest.go"}, `"/disputes/:id/supersede"`},

	// Core asks a plugin which of some media it shows (v0.86.0, mediausage.go): media.usage, admitted by `media.read`.
	// Core's filterHooks has no case for it yet, so it falls to `hooks`; its own case is the first to grant by
	// CapMediaRead.
	"hook media.usage": {"Core admits media.usage by `media.read` in filterHooks (v0.86.0)",
		[]string{"internal", "plugin", "renderassets.go"}, `contains(grants, CapMediaRead)`},
}

// coreLacks reports whether item is SDK surface Core does not serve yet (aheadOfCore).
func coreLacks(item string) bool {
	_, ok := aheadOfCore[item]
	return ok
}

func TestTheSurfaceAheadOfCoreIsStillAhead(t *testing.T) {
	for item, a := range aheadOfCore {
		if strings.Contains(coreSource(t, a.file...), a.probe) {
			t.Errorf("core now has %s (%s says %s): remove it from aheadOfCore so every guard holds it again", item,
				strings.Join(a.file, "/"), a.probe)
		}
	}
}
