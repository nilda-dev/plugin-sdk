package nilda

import "testing"

// A renewal's bound is optional and never negative, and its refusal is one the contract knows.
func TestARenewalsMaximumTotal(t *testing.T) {
	r := SubscriptionRenewalRequest{AgreementID: "a", Cycle: 2, MaxTotalMinor: 1200}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	r.MaxTotalMinor = -1
	if r.Validate() == nil {
		t.Fatal("a negative bound passed")
	}
	a := SubscriptionRenewalAnswer{Refused: SubscriptionOverMaximum, TotalMinor: 1300, Currency: "EUR"}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
}
