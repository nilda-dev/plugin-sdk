package nilda

import (
	"testing"
	"time"
)

// A subscription line says whose period it pays for and until when, or the order is refused.
func TestASubscriptionLineSaysWhatItPaysFor(t *testing.T) {
	end := time.Date(2027, 1, 22, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		sub *OrderLineSubscription
		ok  bool
	}{
		"no subscription": {nil, true},
		"whole":           {&OrderLineSubscription{AgreementID: "a1", Cycle: 1, PeriodEnd: end}, true},
		"no agreement":    {&OrderLineSubscription{Cycle: 1, PeriodEnd: end}, false},
		"no cycle":        {&OrderLineSubscription{AgreementID: "a1", PeriodEnd: end}, false},
		"no end":          {&OrderLineSubscription{AgreementID: "a1", Cycle: 2}, false},
	} {
		o := ShopOrder{ID: "o1", Ref: "NLD-1", Status: OrderStatusCompleted, Paid: true, Currency: "EUR",
			Lines: []ShopOrderLine{{SKU: "club", Quantity: 1, Subscription: c.sub}}}
		if err := o.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
