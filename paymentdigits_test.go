package nilda

import (
	"strings"
	"testing"
)

// DigitsFor answers the gateway's digits where it stated them, and ISO 4217's where it did not — the answer a consumer
// gets from an older Core that passes nothing on.
func TestDigitsForFallsBackToISO4217(t *testing.T) {
	stated := PaymentOption{CurrencyDigits: map[string]int{"HUF": 0, "TWD": 0, "ISK": 0, "UGX": 0, "MGA": 0, "EUR": 2}}
	for _, c := range []struct {
		opt      PaymentOption
		currency string
		want     int
		ok       bool
	}{
		{stated, "HUF", 0, true},
		{stated, " twd ", 0, true},
		{stated, "ISK", 0, true},
		{stated, "UGX", 0, true},
		{stated, "MGA", 0, true},
		{stated, "EUR", 2, true},
		{stated, "KWD", 3, true}, // not stated: ISO's
		{PaymentOption{}, "HUF", 2, true},
		{PaymentOption{}, "TWD", 2, true},
		{PaymentOption{}, "ISK", 0, true},
		{PaymentOption{}, "UGX", 0, true},
		{PaymentOption{CurrencyDigits: map[string]int{"HUF": 5}}, "HUF", 2, true}, // out of range: never trusted
		{PaymentOption{CurrencyDigits: map[string]int{"HUF": -1}}, "HUF", 2, true},
		{stated, "XAU", 0, false},
		{stated, "", 0, false},
	} {
		if d, ok := c.opt.DigitsFor(c.currency); d != c.want || ok != c.ok {
			t.Errorf("%v.DigitsFor(%q) = %d, %v; want %d, %v", c.opt.CurrencyDigits, c.currency, d, ok, c.want, c.ok)
		}
	}
}

// A describe answer's digits are refused before they leave a Go gateway, as Core refuses them.
func TestValidMethodsRefusesDigitsISODoesNotAllow(t *testing.T) {
	ok := []PaymentMethod{{Key: "card", Label: "Card", CurrencyDigits: map[string]int{"HUF": 0, "TWD": 2, "JPY": 0, "KWD": 3}}}
	if err := validMethods(ok); err != nil {
		t.Fatalf("valid digits refused: %v", err)
	}
	for name, digits := range map[string]map[string]int{
		"more places than ISO gives":       {"HUF": 3},
		"a place for a currency with none": {"JPY": 1},
		"a negative count":                 {"EUR": -1},
		"a lower-case code":                {"huf": 0},
		"a code with a space":              {" HUF": 0},
		"a code ISO does not price":        {"XAU": 0},
	} {
		err := validMethods([]PaymentMethod{{Key: "card", Label: "Card", CurrencyDigits: digits}})
		if err == nil || !strings.Contains(err.Error(), "currency_digits") {
			t.Errorf("%s (%v): got %v, want a currency_digits refusal", name, digits, err)
		}
	}
}
