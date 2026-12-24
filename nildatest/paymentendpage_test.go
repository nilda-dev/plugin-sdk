package nildatest

import (
	"context"
	"errors"
	"net/http"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// THE PAYER LEFT THE PROCESSOR'S PAGE (SupportEndSession): the consumer ends it with Void before it calls its order off, so
// nobody pays there afterwards — and hears it when they had paid already.

// onThePage is a session whose payer is at the processor's page, through a method that can end it.
func onThePage(t *testing.T) (world, nilda.PaymentSession) {
	t.Helper()
	w := newWorld(t)
	w.gw.Methods = []nilda.PaymentMethod{{Key: "card", Label: "Card", Refunds: true,
		Supports: []string{nilda.SupportRefund, nilda.SupportPartialRefund, nilda.SupportEndSession}}}
	s, err := w.shopAPI.CreateSession(context.Background(), "k1", params())
	if err != nil || s.Status != nilda.PaymentRedirected {
		t.Fatalf("the payer at the page: %+v, %v", s, err)
	}
	return w, s
}

func TestAPageIsEndedAndNobodyPaysThereAfterwards(t *testing.T) {
	ctx := context.Background()
	w, s := onThePage(t)
	got, err := w.shopAPI.Void(ctx, "v1", s.ID)
	if err != nil || got.Status != nilda.PaymentRejected || got.FailureCode != nilda.PaymentFailVoided || got.VoidRequested {
		t.Fatalf("an ended page: %+v, %v", got, err)
	}
	if len(w.gw.Voided) != 1 || w.gw.Voided[0].Session.Status != nilda.PaymentRedirected ||
		w.gw.Voided[0].IdempotencyKey != nilda.VoidKeyPrefix+s.ID {
		t.Fatalf("the gateway was asked %+v", w.gw.Voided)
	}
	if again, err := w.shopAPI.Void(ctx, "v2", s.ID); err != nil || again.FailureCode != nilda.PaymentFailVoided || len(w.gw.Voided) != 1 {
		t.Fatalf("ended again: %+v, %v, asked %d times", again, err, len(w.gw.Voided))
	}
	if _, err := w.gwAPI.Confirm(ctx, s.ID); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a gateway may take the money of an ended page: %v", err)
	}
}

// What the processor says of the page decides: the payer had finished, or a page it cannot end. Money is the gateway's report
// to make, never the void's answer: resolved is no answer Core can act on.
func TestAnEndedPageAnswersWhatThePayerDid(t *testing.T) {
	ctx := context.Background()
	w, s := onThePage(t)
	w.gw.VoidResult = nilda.PaymentVoidResult{Status: nilda.PaymentResolved, AmountMinor: s.AmountMinor, ProviderRef: "pi_1"}
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); httpStatus(t, err) != http.StatusServiceUnavailable {
		t.Fatalf("a page's money said by its void: %v", err)
	}
	w, s = onThePage(t)
	w.gw.VoidResult = nilda.PaymentVoidResult{Status: nilda.PaymentPending, ProviderRef: "pi_2"}
	if got, err := w.shopAPI.Void(ctx, "v1", s.ID); err != nil || got.Status != nilda.PaymentPending || got.VoidRequested {
		t.Fatalf("a page whose payment is being decided: %+v, %v", got, err)
	}
	if got, err := w.gwAPI.Resolve(ctx, s.ID, nilda.PaymentResolution{AmountMinor: s.AmountMinor, Currency: s.Currency}); err != nil ||
		got.Status != nilda.PaymentResolved {
		t.Fatalf("and then paid: %+v, %v", got, err)
	}
	w, s = onThePage(t)
	w.gw.VoidResult = nilda.PaymentVoidResult{Status: nilda.PaymentRedirected}
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a page the processor cannot end: %v", err)
	}
	if got, err := w.shopAPI.GetSession(ctx, s.ID); err != nil || got.Status != nilda.PaymentRedirected || got.VoidRequested {
		t.Fatalf("it stays as it was: %+v, %v", got, err)
	}
	if got, err := w.gwAPI.Resolve(ctx, s.ID, nilda.PaymentResolution{AmountMinor: s.AmountMinor, Currency: s.Currency}); err != nil ||
		got.Status != nilda.PaymentResolved {
		t.Fatalf("and its money is heard: %+v, %v", got, err)
	}
}

// AN ENDED PAGE IS NEVER CAPTURED, in either order: once the void was asked the gateway's Confirm is refused, also when the
// gateway has not answered the void; once the payer's approval reached Core the void is refused.
func TestACallOffAndAConfirmNeverBothWin(t *testing.T) {
	ctx := context.Background()
	w, s := onThePage(t)
	w.gw.VoidErr = errors.New("the processor is out of reach")
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); httpStatus(t, err) != http.StatusServiceUnavailable {
		t.Fatalf("a void nobody answered: %v", err)
	}
	if _, err := w.gwAPI.Confirm(ctx, s.ID); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a confirm while the page is being ended: %v", err)
	}
	w.gw.VoidErr = nil
	w.pay.Deliver(ctx)
	if got, err := w.shopAPI.GetSession(ctx, s.ID); err != nil || got.FailureCode != nilda.PaymentFailVoided {
		t.Fatalf("asked again and answered: %+v, %v", got, err)
	}

	w, s = onThePage(t)
	if res, err := w.gwAPI.Confirm(ctx, s.ID); err != nil || !res.Proceed {
		t.Fatalf("the payer approved: %+v, %v", res, err)
	}
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); httpStatus(t, err) != http.StatusConflict || len(w.gw.Voided) != 0 {
		t.Fatalf("a void after the approval: %v, asked %d times", err, len(w.gw.Voided))
	}
}

// The processor's own word that the page ended, arriving before the void's answer, is that void.
func TestAProcessorsExpiryOfAPageBeingEndedIsTheVoid(t *testing.T) {
	ctx := context.Background()
	w, s := onThePage(t)
	w.gw.VoidErr = errors.New("the answer was lost")
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); httpStatus(t, err) != http.StatusServiceUnavailable {
		t.Fatal(err)
	}
	got, err := w.gwAPI.Reject(ctx, s.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailExpired})
	if err != nil || got.FailureCode != nilda.PaymentFailVoided || got.VoidRequested {
		t.Fatalf("the page expired while it was being ended: %+v, %v", got, err)
	}
}

// A hold placed while its page was being ended is taken, and the same void lets it go.
func TestAHoldPlacedWhileItsPageWasBeingEndedIsLetGo(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.gw.Methods = []nilda.PaymentMethod{{Key: "card", Label: "Card", Refunds: true,
		Supports: []string{nilda.SupportRefund, nilda.SupportManualCapture, nilda.SupportEndSession}}}
	p := params()
	p.Capture = nilda.CaptureManual
	s, err := w.shopAPI.CreateSession(ctx, "k1", p)
	if err != nil {
		t.Fatal(err)
	}
	w.gw.VoidErr = errors.New("the processor is out of reach")
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); httpStatus(t, err) != http.StatusServiceUnavailable {
		t.Fatal(err)
	}
	if got, err := w.gwAPI.Authorize(ctx, s.ID, nilda.PaymentAuthorization{AmountMinor: s.AmountMinor, Currency: s.Currency,
		ProviderRef: "pi_1"}); err != nil || got.Status != nilda.PaymentAuthorized || !got.VoidRequested {
		t.Fatalf("the hold: %+v, %v", got, err)
	}
	w.gw.VoidErr = nil
	w.pay.Deliver(ctx)
	if got, err := w.shopAPI.GetSession(ctx, s.ID); err != nil || got.FailureCode != nilda.PaymentFailVoided {
		t.Fatalf("let go: %+v, %v", got, err)
	}
}

// A void nobody ever answers is not asked for ever, and leaves the page as it was.
func TestAPageNobodyCanEndIsLeftOpen(t *testing.T) {
	ctx := context.Background()
	w, s := onThePage(t)
	w.gw.VoidErr = errors.New("the processor is out of reach")
	if _, err := w.shopAPI.Void(ctx, "v1", s.ID); err == nil {
		t.Fatal("answered")
	}
	for range 20 {
		w.pay.Deliver(ctx)
	}
	if got, err := w.shopAPI.GetSession(ctx, s.ID); err != nil || got.Status != nilda.PaymentRedirected || got.VoidRequested {
		t.Fatalf("after twenty tries: %+v, %v", got, err)
	}
}

// A page is ended only by a gateway that can: one with no VoidPayment may not list end_session, and only a redirected
// session's void may answer pending or redirected.
func TestEndSessionIsAGatewaysThatVoids(t *testing.T) {
	ctx := context.Background()
	cannot := &onlyStarts{methods: []nilda.PaymentMethod{{Key: "card", Label: "Card", Supports: []string{nilda.SupportEndSession}}}}
	if _, _, err := nilda.DispatchPaymentGatewayHook(ctx, nil, cannot, nilda.HookPaymentDescribe, []byte(`{}`)); err == nil {
		t.Error("a gateway that cannot void described a method whose page it ends")
	}
	w, s := holding(t)
	for _, status := range []string{nilda.PaymentPending, nilda.PaymentRedirected} {
		w.gw.VoidResult = nilda.PaymentVoidResult{Status: status}
		if _, err := w.shopAPI.Void(ctx, "v-"+status, s.ID); httpStatus(t, err) != http.StatusServiceUnavailable {
			t.Errorf("a hold's void answered %s: %v, want it asked again", status, err)
		}
	}
}
