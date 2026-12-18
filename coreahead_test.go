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

	// Core landed the basket and item options doors (v0.75.0, v0.89.0: CommerceEndpointSet's Basket and ItemOptions, kept
	// by sameOriginOnly under the shop's route and handed to widgets on WidgetRenderRequest.Shop) in core #1295.

	// The catalogue effect (v0.92.0; the owner's 2026-12-18 rule, everything asks like Shopify): Core's vocabulary and its
	// rule table gain EffectCatalogue and Rule.AssistantOnly — the assistant's and a connection's call asked every time,
	// the person's own save and an approved run not.
	"effect catalogue": {"Core's effect.go has EffectCatalogue and Rule.AssistantOnly (v0.92.0)",
		[]string{"internal", "module", "effect.go"}, `EffectCatalogue`},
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
