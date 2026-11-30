package nilda

import (
	"fmt"
	"strings"
)

// A PROCESSOR'S OWN DECIMAL PLACES (v0.78.0). Amounts are ISO 4217 minor units (currency.go), and most processors take
// every one of them. Not all do, for every currency: PayPal takes HUF and TWD in whole units only ("Zero-digit currency",
// https://developer.paypal.com/reference/currency-codes/), though ISO 4217 gives both two decimal places; Stripe takes
// MGA in whole units (https://docs.stripe.com/currencies, "Zero-decimal currencies"). A deposit of 12.34 HUF is an amount
// such a processor refuses, or one a gateway would have to round, and a rounded payment is a wrong payment.
//
// A gateway states it on PaymentMethod.CurrencyDigits: for a currency, how many of ISO 4217's decimal places the
// processor takes, from 0 up to ISO's own. Core passes the asked currency's entry on PaymentOption.CurrencyDigits, and
// a consumer that computes an amount itself (a percentage deposit) rounds it to DigitsFor before it asks for a session.
// A digit count is the processor's rule in ISO terms, never its wire format: Stripe writes ISK as 500 for 5 krónur, and
// that translation stays inside the Stripe gateway.

// DigitsFor reports how many decimal places of currency the option's processor takes: what the gateway stated, or the
// currency's ISO 4217 minor unit when it stated none (a gateway or a Core older than v0.78.0 states none). false only
// for a code ISO 4217 does not give a minor unit to.
func (o PaymentOption) DigitsFor(currency string) (int, bool) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	iso, ok := MinorUnits(code)
	if !ok {
		return 0, false
	}
	if d, stated := o.CurrencyDigits[code]; stated && d >= 0 && d <= iso {
		return d, true
	}
	return iso, true
}

// validCurrencyDigits refuses what Core's validMethods refuses in a method's CurrencyDigits: a key that is not an ISO
// 4217 code with a minor unit, written in capitals with no space (Core looks it up by the canonical code), and a digit
// count below 0 or above the currency's ISO 4217 minor unit — an amount in minor units has no finer place to take.
func validCurrencyDigits(digits map[string]int) error {
	for code, d := range digits {
		iso, ok := MinorUnits(code)
		switch {
		case !ok || code != strings.ToUpper(strings.TrimSpace(code)):
			return fmt.Errorf("currency_digits names %q, which is not an ISO 4217 code in capitals", code)
		case d < 0 || d > iso:
			return fmt.Errorf("currency_digits gives %s %d decimal places; ISO 4217 gives it %d, and a processor takes 0 to %d",
				code, d, iso, iso)
		}
	}
	return nil
}
