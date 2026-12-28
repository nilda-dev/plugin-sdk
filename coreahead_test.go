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
	"commerce endpoint markets":       {"CM-64, markets (core's half)", []string{"internal", "plugin", "commerce.go"}, "json:\"markets,omitempty\""},
	"commerce endpoint market":        {"CM-64, markets (core's half)", []string{"internal", "plugin", "commerce.go"}, "json:\"market,omitempty\""},
	"commerce endpoint main_currency": {"CM-64, markets (core's half)", []string{"internal", "plugin", "commerce.go"}, "json:\"main_currency,omitempty\""},
	"commerce endpoint member_prices": {"BACKLOG 585, a member behind a CDN (core's half)", []string{"internal", "plugin", "commerce.go"}, "json:\"member_prices,omitempty\""},

	// Core landed X2b (the reprice hook and route, the session's client_action) in core #178 and the bridge's
	// shown_total, shipping_option and press in the same PR (core ba8a428bf).

	// Core landed the session's risk (plan 10.3 F1) in core #181.

	// Core landed the session's item lines and breakdown (plan 10.15) in core #223.

	// Core landed the widget limits, widget.check, the look quote and the widget's shop (v0.73.0, v0.74.0) in core
	// #608-#616.

	// Core landed the basket and item options doors (v0.75.0, v0.89.0: CommerceEndpointSet's Basket and ItemOptions, kept
	// by sameOriginOnly under the shop's route and handed to widgets on WidgetRenderRequest.Shop) in core #1295.

	// Core landed the run kind of a call (v0.94.0: HookRequest.run_kind, host.go's RunKind) in core #1349.

	// Core landed the catalogue effect (v0.92.0: EffectCatalogue, Rule.AssistantOnly) in core claude/effect-catalogue.

	// Core landed the private page a plugin may open to one visitor (v0.96.0: page_access, page.access) in core #1394.

	// Core landed the bot check a shop may name (v0.98.0: CommerceEndpoints.Challenge) in core #1460.

	// The two agreements a kept method may stand under (MandatePostPurchase, MandateTrial): core #1456. Until then a Core that
	// keeps its own list of agreements (core #1478) refuses both, whatever SDK it is built with.
	"session payer_present": {"core #1456", []string{"internal", "payments", "types.go"}, `json:"payer_present`},
	"mandate post_purchase": {"core #1456", []string{"internal", "payments", "ownrules.go"}, "mandatePostPurchase"},
	"mandate trial":         {"core #1456", []string{"internal", "payments", "ownrules.go"}, "mandateTrial"},
	// A consumer's session by its key (v0.99.0: Payments.SessionByKey).
	"route GET /payments/sessions": {"Core's step of the same change", []string{"internal", "payments", "rest.go"},
		`g.GET("/sessions", h.getSessionByKey)`},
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
