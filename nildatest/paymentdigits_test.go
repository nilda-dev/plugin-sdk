package nildatest

import (
	"context"
	"maps"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// A METHOD'S DIGITS REACH THE CONSUMER as Core passes them on: the asked currency's entry only, none when the gateway
// stated none for it, and a describe stating digits ISO 4217 does not allow offers nothing.
func TestAMethodsCurrencyDigitsReachTheConsumer(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.gw.Methods = []nilda.PaymentMethod{{Key: "paypal", Label: "PayPal", CurrencyDigits: map[string]int{"HUF": 0, "TWD": 0}}}
	opts, err := w.shopAPI.Methods(ctx, "huf")
	if err != nil || len(opts) != 1 || !maps.Equal(opts[0].CurrencyDigits, map[string]int{"HUF": 0}) {
		t.Fatalf("the option's digits for HUF: %+v %v", opts, err)
	}
	if d, ok := opts[0].DigitsFor("HUF"); !ok || d != 0 {
		t.Errorf("DigitsFor(HUF) = %d, %v; want the stated 0", d, ok)
	}
	opts, err = w.shopAPI.Methods(ctx, "EUR")
	if err != nil || len(opts) != 1 || opts[0].CurrencyDigits != nil {
		t.Fatalf("a currency the gateway stated nothing for carried %+v (%v)", opts, err)
	}
	if d, ok := opts[0].DigitsFor("EUR"); !ok || d != 2 {
		t.Errorf("DigitsFor(EUR) with nothing stated = %d, %v; want ISO 4217's 2", d, ok)
	}
	w.gw.Methods[0].CurrencyDigits = map[string]int{"HUF": 3}
	if opts, err := w.shopAPI.Methods(ctx, "HUF"); err != nil || len(opts) != 0 {
		t.Errorf("a describe giving HUF more places than ISO 4217 offered %+v (%v)", opts, err)
	}
}
