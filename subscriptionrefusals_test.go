package nilda

import (
	"slices"
	"testing"
)

// The three codes that hold a renewal are answers both reads of a renewal accept.
func TestTheCodesThatHoldARenewalAreAnswers(t *testing.T) {
	for _, code := range []string{SubscriptionTaxUnavailable, SubscriptionSalesClosed, SubscriptionAgeRestricted} {
		if err := (SubscriptionRenewalAnswer{Refused: code}).Validate(); err != nil {
			t.Errorf("renewal.place %s: %v", code, err)
		}
		if err := (SubscriptionQuoteAnswer{Refused: code}).Validate(); err != nil {
			t.Errorf("renewal.quote %s: %v", code, err)
		}
		if !slices.Contains(SubscriptionRefusals(), code) {
			t.Errorf("%s is not listed", code)
		}
	}
}
