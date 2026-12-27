package nilda

import (
	"context"
	"strings"
	"testing"
)

func TestAPostPurchaseMandateSaysHowLongItStands(t *testing.T) {
	ok := PaymentMandate{Purpose: MandatePostPurchase, Text: "Keep my card for 15 minutes.", AmountRule: "the offer's price",
		MaxAmountMinor: 2000, Currency: "EUR", WindowMinutes: 15}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if kind := OffSessionOf(ok, ""); kind != "" {
		t.Errorf("a charge the payer starts is said to be %q", kind)
	}
	for name, change := range map[string]func(*PaymentMandate){
		"no window":                    func(m *PaymentMandate) { m.WindowMinutes = 0 },
		"a window past the most":       func(m *PaymentMandate) { m.WindowMinutes = MaxMandateWindow + 1 },
		"a window that ran backwards":  func(m *PaymentMandate) { m.WindowMinutes = -1 },
		"no most a charge may be":      func(m *PaymentMandate) { m.MaxAmountMinor = 0 },
		"a rhythm":                     func(m *PaymentMandate) { m.Interval, m.IntervalCount = IntervalDay, 1 },
		"a method it replaces":         func(m *PaymentMandate) { m.Replaces = "pm_1" },
		"a pre-order ending in 15 min": func(m *PaymentMandate) { m.Purpose = MandatePreOrder },
	} {
		m := ok
		change(&m)
		if m.Validate() == nil {
			t.Errorf("%s: accepted %+v", name, m)
		}
	}
}

type presentLister struct{ gatewayOnly }

func (presentLister) DescribePayments(context.Context) ([]PaymentMethod, error) {
	return []PaymentMethod{{Key: "card", Label: "Card", Supports: []string{SupportPresentCharge}}}, nil
}

// A gateway that lists the flag must be one that can charge what it keeps.
func TestAPresentChargeNeedsAGatewayThatChargesKeptMethods(t *testing.T) {
	_, _, err := DispatchPaymentGatewayHook(context.Background(), nil, presentLister{}, HookPaymentDescribe, []byte("{}"))
	if err == nil || !strings.Contains(err.Error(), "SavedMethodPayer") {
		t.Errorf("listed by a gateway that keeps nothing: %v", err)
	}
}

// A trial's one charge has a pre-order's rules, under a name of its own.
func TestATrialMandateIsOneChargeTheConsumerStarts(t *testing.T) {
	ok := PaymentMandate{Purpose: MandateTrial, Text: "€80 on 3 March for the shoes I keep.", AmountMinor: 8000, Currency: "EUR"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if kind := OffSessionOf(ok, ""); kind != OffSessionUnscheduled {
		t.Errorf("a trial's charge is said to be %q", kind)
	}
	if kind := OffSessionOf(PaymentMandate{Purpose: MandateUpdate}, OffSessionOf(ok, "")); kind != OffSessionUnscheduled {
		t.Errorf("a replaced card's charge of a trial is said to be %q", kind)
	}
	for name, change := range map[string]func(*PaymentMandate){
		"a rhythm":             func(m *PaymentMandate) { m.Interval, m.IntervalCount = IntervalMonth, 1 },
		"a count alone":        func(m *PaymentMandate) { m.IntervalCount = 1 },
		"a window":             func(m *PaymentMandate) { m.WindowMinutes = 15 },
		"no amount":            func(m *PaymentMandate) { m.AmountMinor = 0 },
		"a method it replaces": func(m *PaymentMandate) { m.Replaces = "pm_1" },
	} {
		m := ok
		change(&m)
		if m.Validate() == nil {
			t.Errorf("%s: accepted %+v", name, m)
		}
	}
}
