package nilda

import (
	"strings"
	"testing"
)

// A reason goes only beside declined, only from the closed set; none is always fine.
func TestAFailureReasonIsClosedAndOnlyBesideDeclined(t *testing.T) {
	for _, r := range PaymentFailureReasons() {
		if err := (PaymentRejection{FailureCode: PaymentFailDeclined, FailureReason: r}).Validate(); err != nil {
			t.Errorf("declined with %q refused: %v", r, err)
		}
		if err := validStart(PaymentStartResult{Status: PaymentRejected, FailureCode: PaymentFailDeclined, FailureReason: r}); err != nil {
			t.Errorf("a start rejected as declined with %q refused: %v", r, err)
		}
	}
	for _, code := range gatewayFailureCodes {
		if err := (PaymentRejection{FailureCode: code}).Validate(); err != nil {
			t.Errorf("%s with no reason refused: %v", code, err)
		}
		if code == PaymentFailDeclined {
			continue
		}
		if err := (PaymentRejection{FailureCode: code, FailureReason: PaymentReasonInsufficientFunds}).Validate(); err == nil {
			t.Errorf("%s took a reason; only declined has one", code)
		}
		if err := validStart(PaymentStartResult{Status: PaymentRejected, FailureCode: code,
			FailureReason: PaymentReasonInsufficientFunds}); err == nil {
			t.Errorf("a start rejected as %s took a reason", code)
		}
	}
	// A fraud verdict is no reason: a gateway reports it as declined with none.
	for _, r := range []string{"fraudulent", "stolen_card", "lost_card", "Insufficient_Funds", " insufficient_funds"} {
		err := (PaymentRejection{FailureCode: PaymentFailDeclined, FailureReason: r}).Validate()
		if err == nil || !strings.Contains(err.Error(), "not one a gateway reports") {
			t.Errorf("reason %q: %v", r, err)
		}
	}
	// Only a rejected start has a reason.
	for _, status := range []string{PaymentPending, PaymentResolved} {
		if err := validStart(PaymentStartResult{Status: status, FailureReason: PaymentReasonCardExpired}); err == nil {
			t.Errorf("a start answered %s with a reason was taken", status)
		}
	}
}

// The list a consumer words is the closed set, and a caller cannot change it.
func TestThePaymentFailureReasonsAreACopy(t *testing.T) {
	got := PaymentFailureReasons()
	if len(got) != 8 || got[0] != PaymentReasonInsufficientFunds {
		t.Fatalf("PaymentFailureReasons: %v", got)
	}
	got[0] = "changed"
	if PaymentFailureReasons()[0] != PaymentReasonInsufficientFunds {
		t.Error("a caller changed the closed set")
	}
	seen := map[string]bool{}
	for _, r := range PaymentFailureReasons() {
		if seen[r] || strings.Trim(r, "abcdefghijklmnopqrstuvwxyz_") != "" {
			t.Errorf("reason %q: twice, or not a lowercase word", r)
		}
		seen[r] = true
	}
}
