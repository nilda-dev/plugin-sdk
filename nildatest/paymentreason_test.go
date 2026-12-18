package nildatest

import (
	"context"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// The reason a gateway reports reaches the consumer on its session, as Core keeps it: from a refused start and from a
// rejection reported later. Core's own verdicts carry none, and a bad reason is refused like a bad code.
func TestTheFakeCarriesAFailureReasonToTheConsumer(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.gw.Start = nilda.PaymentStartResult{Status: nilda.PaymentRejected, FailureCode: nilda.PaymentFailDeclined,
		FailureReason: nilda.PaymentReasonInsufficientFunds, FailureMessage: "Your card has insufficient funds."}
	s, err := w.shopAPI.CreateSession(ctx, "k1", params())
	if err != nil || s.Status != nilda.PaymentRejected || s.FailureReason != nilda.PaymentReasonInsufficientFunds {
		t.Fatalf("a start refused with a reason: %+v %v", s, err)
	}

	// A start answer with a reason no gateway reports is no answer Core can act on: provider_unavailable, no reason.
	w.gw.Start = nilda.PaymentStartResult{Status: nilda.PaymentRejected, FailureCode: nilda.PaymentFailDeclined,
		FailureReason: "stolen_card"}
	s, err = w.shopAPI.CreateSession(ctx, "k2", params())
	if err != nil || s.FailureCode != nilda.PaymentFailProviderUnavailable || s.FailureReason != "" {
		t.Fatalf("a start with an unknown reason: %+v %v", s, err)
	}

	// Redirected, then reported declined with a reason later.
	w.gw.Start = nilda.PaymentStartResult{Status: nilda.PaymentRedirected, RedirectURL: "https://processor.test/pay"}
	s, err = w.shopAPI.CreateSession(ctx, "k3", params())
	if err != nil || s.Status != nilda.PaymentRedirected {
		t.Fatalf("sanity: %+v %v", s, err)
	}
	// The SDK refuses a reason beside another code on the gateway's side, before it is sent.
	if _, err := w.gwAPI.Reject(ctx, s.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailCancelled,
		FailureReason: nilda.PaymentReasonCardExpired}); err == nil {
		t.Fatal("a reason beside cancelled was sent")
	}
	got, err := w.gwAPI.Reject(ctx, s.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailDeclined,
		FailureReason: nilda.PaymentReasonCardExpired})
	if err != nil || got.FailureReason != nilda.PaymentReasonCardExpired {
		t.Fatalf("a declined report with a reason: %+v %v", got, err)
	}
	if read, err := w.shopAPI.GetSession(ctx, s.ID); err != nil || read.FailureReason != nilda.PaymentReasonCardExpired {
		t.Fatalf("the consumer reads %+v %v", read, err)
	}
}

// What the fake keeps from a report it is sent, as Core: a reason only beside declined and only from the SDK's set —
// a later SDK's reason, sent by a gateway past this kit, is dropped and the decline kept.
func TestTheFakeKeepsOnlyAReasonCoreKeeps(t *testing.T) {
	for _, r := range nilda.PaymentFailureReasons() {
		if got := keptFailureReason(nilda.PaymentFailDeclined, r); got != r {
			t.Errorf("declined with %q keeps %q", r, got)
		}
		if got := keptFailureReason(nilda.PaymentFailExpired, r); got != "" {
			t.Errorf("expired keeps reason %q", got)
		}
	}
	if got := keptFailureReason(nilda.PaymentFailDeclined, "a_reason_from_a_later_sdk"); got != "" {
		t.Errorf("an unknown reason is kept: %q", got)
	}
}
