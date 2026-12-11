package nildatest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// disputeShop is a consumer that also takes dispute news.
type disputeShop struct {
	shopConsumer
	disputes []nilda.PaymentDispute
}

func (s *disputeShop) DisputeUpdated(_ context.Context, d nilda.PaymentDispute, _ nilda.PaymentSession) error {
	s.disputes = append(s.disputes, d)
	return nil
}

func paidWorld(t *testing.T) (world, nilda.PaymentSession) {
	t.Helper()
	w := newWorld(t)
	ctx := context.Background()
	s, err := w.shopAPI.CreateSession(ctx, "k1", params())
	if err != nil {
		t.Fatal(err)
	}
	if s, err = w.gwAPI.Resolve(ctx, s.ID, nilda.PaymentResolution{AmountMinor: 1234, Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	return w, s
}

func report(status, stage string, held bool) nilda.PaymentDisputeReport {
	return nilda.PaymentDisputeReport{ProviderRef: "dp_1", Stage: stage, Status: status, Reason: "fraudulent",
		AmountMinor: 1234, Currency: "EUR", FundsHeld: held}
}

func TestADisputeIsASnapshotThatNeverTakesAVerdictBack(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	d, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeNeedsResponse, nilda.DisputeChargeback, true))
	if err != nil || d.Status != nilda.DisputeNeedsResponse || d.Session != s.ID {
		t.Fatalf("first report = %+v %v", d, err)
	}
	again, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeNeedsResponse, nilda.DisputeChargeback, true))
	if err != nil || again.ID != d.ID || !again.UpdatedAt.Equal(d.UpdatedAt) {
		t.Fatalf("the same snapshot again changed something: %+v %v", again, err)
	}
	won, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeWon, nilda.DisputeChargeback, true))
	if err != nil || won.ClosedAt == nil {
		t.Fatalf("won = %+v %v; want closed_at set", won, err)
	}
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeUnderReview, nilda.DisputeChargeback, true)); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a verdict taken back answered %v, want 409", err)
	}
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeWon, nilda.DisputeInquiry, true)); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a chargeback made an inquiry again answered %v, want 409", err)
	}
	// The money came back after the verdict: a fact, still updatable.
	back, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeWon, nilda.DisputeChargeback, false))
	if err != nil || back.FundsHeld {
		t.Fatalf("funds reinstated after won = %+v %v", back, err)
	}
	if got, _ := w.pay.GetSession(s.ID); got.Status != nilda.PaymentResolved {
		t.Fatalf("a dispute moved the session to %s; it must never touch it", got.Status)
	}
	list, err := w.shopAPI.ListDisputes(ctx, s.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("the consumer reads %v %v", list, err)
	}
	if _, err := w.shopAPI.GetDispute(ctx, d.ID); err != nil {
		t.Fatalf("the consumer cannot read its dispute: %v", err)
	}
}

func TestDisputeNewsReachesOnlyAConsumerThatTakesIt(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	w.pay.Deliver(ctx)
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeNeedsResponse, nilda.DisputeChargeback, true)); err != nil {
		t.Fatal(err)
	}
	if owed := w.pay.Deliver(ctx); owed != 0 {
		t.Fatalf("%d deliveries still owed; one a consumer cannot take is not owed again", owed)
	}
	last := w.pay.Deliveries()[len(w.pay.Deliveries())-1]
	if last.Hook != nilda.HookPaymentDisputeUpdated || !errors.Is(last.Err, ErrNotSubscribed) {
		t.Fatalf("last delivery = %+v; want the dispute, refused as not subscribed", last)
	}

	shop := &disputeShop{shopConsumer: shopConsumer{confirm: nilda.PaymentConfirmResult{Proceed: true}}}
	w.pay.Consumer("shop", shop)
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeUnderReview, nilda.DisputeChargeback, true)); err != nil {
		t.Fatal(err)
	}
	w.pay.Deliver(ctx)
	if len(shop.disputes) != 1 || shop.disputes[0].Status != nilda.DisputeUnderReview {
		t.Fatalf("the dispute consumer heard %+v", shop.disputes)
	}
}

func TestAReversedRefundStaysResolvedAndIsToldAgain(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	rf, err := w.shopAPI.CreateRefund(ctx, "r1", s.ID, nilda.PaymentRefundParams{AmountMinor: 234})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gwAPI.ReverseRefund(ctx, rf.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailDeclined}); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("reversing a refund still requested answered %v, want 409", err)
	}
	if _, err := w.gwAPI.ResolveRefund(ctx, rf.ID, "re_1"); err != nil {
		t.Fatal(err)
	}
	w.pay.Deliver(ctx)
	before := len(w.pay.Deliveries())
	rev, err := w.gwAPI.ReverseRefund(ctx, rf.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailDeclined, FailureMessage: "the card was closed"})
	if err != nil || rev.Status != nilda.RefundResolved || rev.ReversedAt == nil || rev.FailureMessage != "the card was closed" {
		t.Fatalf("reversed = %+v %v", rev, err)
	}
	w.pay.Deliver(ctx)
	if len(w.pay.Deliveries()) != before+1 || w.pay.Deliveries()[before].Refund.ReversedAt == nil {
		t.Fatal("the consumer was not told the refund was reversed")
	}
	if got, _ := w.pay.GetSession(s.ID); got.RefundedMinor != 0 {
		t.Fatalf("refunded total = %d; a reversed refund no longer counts", got.RefundedMinor)
	}
	// The payment can be refunded again up to what was paid.
	if _, err := w.shopAPI.CreateRefund(ctx, "r2", s.ID, nilda.PaymentRefundParams{AmountMinor: s.AmountMinor}); err != nil {
		t.Fatalf("refunding the whole payment again after a reversal: %v", err)
	}
}

func TestARefundMadeAtTheProcessorIsBookedOnce(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	ext := nilda.PaymentExternalRefund{AmountMinor: 500, Currency: "eur", ProviderRef: "re_dash"}
	rf, err := w.gwAPI.ReportExternalRefund(ctx, s.ID, ext)
	if err != nil || !rf.External || rf.Status != nilda.RefundResolved {
		t.Fatalf("external refund = %+v %v", rf, err)
	}
	again, err := w.gwAPI.ReportExternalRefund(ctx, s.ID, ext)
	if err != nil || again.ID != rf.ID {
		t.Fatalf("the same processor refund twice made %+v %v", again, err)
	}
	if got, _ := w.pay.GetSession(s.ID); got.RefundedMinor != 500 {
		t.Fatalf("refunded total = %d, want 500 once", got.RefundedMinor)
	}
	// Past what was paid: money no payment holds, kept for the owner — never booked against the order.
	w.pay.Deliver(ctx)
	before := len(w.pay.Deliveries())
	loose, err := w.gwAPI.ReportExternalRefund(ctx, s.ID, nilda.PaymentExternalRefund{AmountMinor: 800, Currency: "EUR", ProviderRef: "re_2"})
	if err != nil || !loose.Unmatched() || loose.FailureCode != nilda.FailureUnmatched {
		t.Fatalf("an external refund past what was paid answered %+v %v, want an unmatched refund", loose, err)
	}
	w.pay.Deliver(ctx)
	if got, _ := w.pay.GetSession(s.ID); got.RefundedMinor != 500 || len(w.pay.Deliveries()) != before {
		t.Fatalf("an unmatched refund changed the order: refunded %d, %d deliveries (want 500, %d)",
			got.RefundedMinor, len(w.pay.Deliveries()), before)
	}
	if again, err := w.gwAPI.ReportExternalRefund(ctx, s.ID, nilda.PaymentExternalRefund{AmountMinor: 800, Currency: "EUR", ProviderRef: "re_2"}); err != nil || again.ID != loose.ID {
		t.Fatalf("the same unmatched refund twice answered %+v %v", again, err)
	}
	if read, err := w.gwAPI.GetRefund(ctx, loose.ID); err != nil || !read.Unmatched() {
		t.Fatalf("GetRefund of an unmatched refund = %+v %v", read, err)
	}
	if rev, err := w.gwAPI.ReverseRefund(ctx, loose.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailDeclined}); err != nil || rev.ReversedAt == nil || !rev.Unmatched() {
		t.Fatalf("ReverseRefund of an unmatched refund = %+v %v", rev, err)
	}
	if got, _ := w.pay.GetSession(s.ID); got.RefundedMinor != 500 {
		t.Fatalf("reversing an unmatched refund changed the order: refunded %d", got.RefundedMinor)
	}
	// What Nilda may still refund counts what was refunded elsewhere.
	if _, err := w.shopAPI.CreateRefund(ctx, "r-over", s.ID, nilda.PaymentRefundParams{AmountMinor: 800}); httpStatus(t, err) != http.StatusUnprocessableEntity {
		t.Fatalf("a refund past what is left after the external one answered %v, want 422", err)
	}
}

func TestAnExternalRefundBesideOneNildaIsStillAskingIsAskedAgain(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	// Nilda's own refund is requested and its gateway not asked yet: with it, the processor's refund passes the cap.
	if _, err := w.shopAPI.CreateRefund(ctx, "r1", s.ID, nilda.PaymentRefundParams{AmountMinor: 1000}); err != nil {
		t.Fatal(err)
	}
	ext := nilda.PaymentExternalRefund{AmountMinor: 500, Currency: "EUR", ProviderRef: "re_dash"}
	_, err := w.gwAPI.ReportExternalRefund(ctx, s.ID, ext)
	if httpStatus(t, err) != http.StatusServiceUnavailable {
		t.Fatalf("an external refund past the cap only because of a refund still being asked answered %v, want 503", err)
	}
	if got, _ := w.pay.GetSession(s.ID); got.RefundedMinor != 0 {
		t.Fatalf("a 503 booked %d", got.RefundedMinor)
	}
}

func TestARefundOnARefusedPaymentIsKeptUnmatched(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s, err := w.shopAPI.CreateSession(ctx, "k1", params())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gwAPI.Reject(ctx, s.ID, nilda.PaymentRejection{FailureCode: nilda.PaymentFailDeclined}); err != nil {
		t.Fatal(err)
	}
	rf, err := w.gwAPI.ReportExternalRefund(ctx, s.ID, nilda.PaymentExternalRefund{AmountMinor: 1234, Currency: "EUR", ProviderRef: "re_late"})
	if err != nil || !rf.Unmatched() {
		t.Fatalf("a refund of money taken after a refusal answered %+v %v, want an unmatched refund", rf, err)
	}
	if _, err := w.shopAPI.GetRefund(ctx, rf.ID); httpStatus(t, err) != http.StatusNotFound {
		t.Fatalf("the consumer read an unmatched refund: %v", err)
	}
}

func TestARefundIsDecidedByWhatTheMethodCouldDoWhenPaid(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.gw.Methods = []nilda.PaymentMethod{{Key: "card", Label: "Card", Supports: []string{nilda.SupportRefund}}}
	s, err := w.shopAPI.CreateSession(ctx, "k1", params())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := w.pay.GetSession(s.ID); !nilda.Supports(got.Supports, nilda.SupportRefund) {
		t.Fatalf("the session carries %v; want the method's list copied", got.Supports)
	}
	_, _ = w.gwAPI.Resolve(ctx, s.ID, nilda.PaymentResolution{AmountMinor: 1234, Currency: "EUR"})
	if _, err := w.shopAPI.CreateRefund(ctx, "part", s.ID, nilda.PaymentRefundParams{AmountMinor: 100}); httpStatus(t, err) != http.StatusUnprocessableEntity {
		t.Fatalf("a partial refund through a method that refunds only in full answered %v, want 422", err)
	}
	// The gateway stops offering the method; the old payment can still be refunded in full.
	w.gw.Methods = []nilda.PaymentMethod{}
	if rf, err := w.shopAPI.CreateRefund(ctx, "full", s.ID, nilda.PaymentRefundParams{AmountMinor: 1234}); err != nil || rf.Status != nilda.RefundRequested {
		t.Fatalf("a full refund of an old payment after the method went away = %+v %v", rf, err)
	}
}

func TestTheAddressesTravelToTheGateway(t *testing.T) {
	w := newWorld(t)
	p := params()
	p.Fulfilment = nilda.FulfilmentPhysical
	p.ShippingAddress = &nilda.PaymentAddress{Name: "Ana", Line1: "Ring 1", City: "Wien", PostalCode: "1010", Country: "AT"}
	s, err := w.shopAPI.CreateSession(context.Background(), "k1", p)
	if err != nil || s.Fulfilment != nilda.FulfilmentPhysical || s.ShippingAddress == nil || s.ShippingAddress.Country != "AT" {
		t.Fatalf("session = %+v %v", s, err)
	}
	bad := p
	bad.ShippingAddress = &nilda.PaymentAddress{Country: "Austria"}
	if _, err := w.shopAPI.CreateSession(context.Background(), "k2", bad); err == nil {
		t.Fatal("an address with a country name instead of a code was accepted")
	}
}

func TestAGatewaysSecretIsKeptForItAlone(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, found, err := w.gwAPI.GetSecret(ctx, "webhook_secret"); err != nil || found {
		t.Fatalf("before any: %v %v", found, err)
	}
	if err := w.gwAPI.SetSecret(ctx, "webhook_secret", "whsec_1"); err != nil {
		t.Fatal(err)
	}
	if v, found, err := w.gwAPI.GetSecret(ctx, "webhook_secret"); err != nil || !found || v != "whsec_1" {
		t.Fatalf("read back %q %v %v", v, found, err)
	}
	if err := w.shopAPI.SetSecret(ctx, "webhook_secret", "x"); httpStatus(t, err) != http.StatusForbidden {
		t.Fatalf("a consumer setting a gateway secret answered %v, want 403", err)
	}
}

type syncStub struct {
	StubGateway
	asked []string
}

func (g *syncStub) SyncPayment(_ context.Context, s nilda.PaymentSession) error {
	g.asked = append(g.asked, s.ID)
	return nil
}

func TestSyncAsksOnlyAGatewayThatSyncs(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s, _ := w.shopAPI.CreateSession(ctx, "k1", params())
	if err := w.pay.Sync(ctx, s.ID); !errors.Is(err, ErrNotSubscribed) {
		t.Fatalf("a gateway that does not sync: %v, want ErrNotSubscribed", err)
	}
	g := &syncStub{}
	w.pay.Gateway("testpay", g)
	if err := w.pay.Sync(ctx, s.ID); err != nil || len(g.asked) != 1 || g.asked[0] != s.ID {
		t.Fatalf("a syncing gateway: %v asked %v", err, g.asked)
	}
}

func TestTheSiteAddressReachesThePlugin(t *testing.T) {
	pay := NewPayments()
	pay.SiteURL = "https://shop.example/"
	core, _, srv := pay.Core("gw", "payment_gateway")
	defer srv.Close()
	if core.SiteURL != "https://shop.example" {
		t.Fatalf("SiteURL = %q", core.SiteURL)
	}
}

// As Core (v0.40.0): no refund while the payer's bank is taking the money back, and a lost chargeback's amount counts as
// already given back — a refund beside either pays twice.
func TestTheFakeRefusesARefundThatWouldPayTwice(t *testing.T) {
	w, s := paidWorld(t) // 12.34 EUR
	ctx := context.Background()
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, report(nilda.DisputeNeedsResponse, nilda.DisputeChargeback, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.shopAPI.CreateRefund(ctx, "r1", s.ID, nilda.PaymentRefundParams{AmountMinor: 100}); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a refund beside an open chargeback: %v, want 409", err)
	}
	lost := report(nilda.DisputeLost, nilda.DisputeChargeback, false)
	lost.AmountMinor = 400
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, lost); err != nil {
		t.Fatal(err)
	}
	if _, err := w.shopAPI.CreateRefund(ctx, "r2", s.ID, nilda.PaymentRefundParams{AmountMinor: 835}); httpStatus(t, err) != http.StatusUnprocessableEntity {
		t.Fatalf("a refund past what the lost chargeback left: %v, want 422", err)
	}
	if _, err := w.shopAPI.CreateRefund(ctx, "r3", s.ID, nilda.PaymentRefundParams{AmountMinor: 834}); err != nil {
		t.Fatalf("the 8.34 left: %v", err)
	}
}

// chargeback is a chargeback report of ref for amount minor units of EUR.
func chargeback(ref, status string, amount int64) nilda.PaymentDisputeReport {
	return nilda.PaymentDisputeReport{ProviderRef: ref, Stage: nilda.DisputeChargeback, Status: status, AmountMinor: amount,
		Currency: "EUR", FundsHeld: status != nilda.DisputeWon && status != nilda.DisputeClosed}
}

// As Core (v0.85.0): one money movement a processor shows twice — a reversal reported as its own chargeback, booked
// lost, and the claim that turns out to be its case — is counted once. The gateway supersedes the reversal by the claim:
// it is closed even after its verdict, holds no funds, names the claim, the consumer hears it, and the refund room
// counts only the claim. A retry answers the same; a superseded dispute takes no report that would change it.
func TestAGatewaySupersedesItsOwnDisputeByTheOneThatCarriesItsMoney(t *testing.T) {
	w, s := paidWorld(t) // 12.34 EUR
	ctx := context.Background()
	shop := &disputeShop{shopConsumer: shopConsumer{confirm: nilda.PaymentConfirmResult{Proceed: true}}}
	w.pay.Consumer("shop", shop)
	reversal, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("reversal-1", nilda.DisputeLost, 300))
	if err != nil {
		t.Fatal(err)
	}
	claim, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("PP-D-1", nilda.DisputeLost, 300))
	if err != nil {
		t.Fatal(err)
	}
	// Both lost: 6.00 counted as already given back, so 6.35 is past what is left.
	if _, err := w.shopAPI.CreateRefund(ctx, "r1", s.ID, nilda.PaymentRefundParams{AmountMinor: 635}); httpStatus(t, err) != http.StatusUnprocessableEntity {
		t.Fatalf("a refund past two lost chargebacks: %v, want 422", err)
	}
	w.pay.Deliver(ctx)
	heard := len(shop.disputes)

	got, err := w.gwAPI.SupersedeDispute(ctx, reversal.ID, claim.ID)
	if err != nil {
		t.Fatalf("superseding the reversal by its claim: %v", err)
	}
	if got.Status != nilda.DisputeClosed || got.FundsHeld || got.Refundable || got.SupersededBy != claim.ID ||
		got.AmountMinor != 300 || got.ClosedAt == nil {
		t.Fatalf("superseded = %+v; want closed, no funds held, superseded by the claim, its amount kept", got)
	}
	w.pay.Deliver(ctx)
	if len(shop.disputes) != heard+1 || shop.disputes[heard].SupersededBy != claim.ID ||
		shop.disputes[heard].Status != nilda.DisputeClosed {
		t.Fatalf("the consumer heard %+v after the supersede; want the reversal closed, naming the claim", shop.disputes[heard:])
	}
	again, err := w.gwAPI.SupersedeDispute(ctx, reversal.ID, claim.ID)
	if err != nil || again.SupersededBy != claim.ID || !again.UpdatedAt.Equal(got.UpdatedAt) {
		t.Fatalf("a retry = %+v %v; want the dispute as it is", again, err)
	}
	if w.pay.Deliver(ctx); len(shop.disputes) != heard+1 {
		t.Fatalf("a retry told the consumer again: %+v", shop.disputes[heard:])
	}
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("reversal-1", nilda.DisputeLost, 300)); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a report taking the supersede back: %v, want 409", err)
	}
	closed := chargeback("reversal-1", nilda.DisputeClosed, 300)
	closed.FundsHeld = true
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, closed); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a report changing a superseded dispute's money: %v, want 409", err)
	}
	// Only the claim counts now: 9.34 left.
	if _, err := w.shopAPI.CreateRefund(ctx, "r2", s.ID, nilda.PaymentRefundParams{AmountMinor: 935}); httpStatus(t, err) != http.StatusUnprocessableEntity {
		t.Fatalf("a refund past the claim alone: %v, want 422", err)
	}
	if _, err := w.shopAPI.CreateRefund(ctx, "r3", s.ID, nilda.PaymentRefundParams{AmountMinor: 934}); err != nil {
		t.Fatalf("the 9.34 the claim leaves: %v", err)
	}
	if got, _ := w.pay.GetSession(s.ID); got.Status != nilda.PaymentResolved {
		t.Fatalf("a supersede moved the session to %s", got.Status)
	}
}

// What a supersede may not do, as Core refuses it: make money vanish (a dispute carrying none, or less, or in another
// currency; one already superseded; an inquiry or a won dispute superseded), cross payments, or touch another
// gateway's disputes — those are not found.
func TestASupersedeNeverMakesMoneyVanishNorCrossesAGateway(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	rep := func(sid string, r nilda.PaymentDisputeReport) nilda.PaymentDispute {
		t.Helper()
		d, err := w.gwAPI.ReportDispute(ctx, sid, r)
		if err != nil {
			t.Fatalf("report %s: %v", r.ProviderRef, err)
		}
		return d
	}
	r1 := rep(s.ID, chargeback("reversal-1", nilda.DisputeLost, 200))
	r2 := rep(s.ID, chargeback("reversal-2", nilda.DisputeUnderReview, 200))
	claim := rep(s.ID, chargeback("claim", nilda.DisputeNeedsResponse, 300))
	won := rep(s.ID, chargeback("won", nilda.DisputeWon, 500))
	inquiry := rep(s.ID, nilda.PaymentDisputeReport{ProviderRef: "inq", Stage: nilda.DisputeInquiry,
		Status: nilda.DisputeNeedsResponse, AmountMinor: 100, Currency: "EUR"})
	usd := rep(s.ID, nilda.PaymentDisputeReport{ProviderRef: "usd", Stage: nilda.DisputeChargeback,
		Status: nilda.DisputeLost, AmountMinor: 100, Currency: "USD"})

	conflict := func(name, id, by string) {
		t.Helper()
		if _, err := w.gwAPI.SupersedeDispute(ctx, id, by); httpStatus(t, err) != http.StatusConflict {
			t.Errorf("%s: %v, want 409", name, err)
		}
	}
	conflict("by a dispute the seller won", r1.ID, won.ID)
	conflict("by an inquiry", r1.ID, inquiry.ID)
	conflict("by one in another currency", usd.ID, claim.ID)
	conflict("an inquiry", inquiry.ID, claim.ID)
	conflict("a won dispute", won.ID, claim.ID)
	big := rep(s.ID, chargeback("big", nilda.DisputeLost, 400))
	conflict("by one carrying less than it", big.ID, claim.ID)

	if _, err := w.gwAPI.SupersedeDispute(ctx, r1.ID, claim.ID); err != nil {
		t.Fatalf("the first reversal by the claim: %v", err)
	}
	conflict("a second reversal past what the claim carries", r2.ID, claim.ID)
	conflict("by a superseded one", r2.ID, r1.ID)
	conflict("again, by another", r1.ID, big.ID)

	// Another payment of the same gateway: its dispute cannot carry this one's money.
	s2, err := w.shopAPI.CreateSession(ctx, "k2", params())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gwAPI.Resolve(ctx, s2.ID, nilda.PaymentResolution{AmountMinor: 1234, Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	elsewhere := rep(s2.ID, chargeback("elsewhere", nilda.DisputeLost, 1000))
	conflict("by one on another payment", r2.ID, elsewhere.ID)

	// Another gateway: neither its disputes nor ours are each other's to supersede.
	w.pay.Gateway("othergw", &StubGateway{})
	otherCore, _, srv := w.pay.Core("othergw", "payment_gateway")
	t.Cleanup(srv.Close)
	other := otherCore.API().Payments()
	op := params()
	op.Gateway = "othergw"
	s3, err := w.shopAPI.CreateSession(ctx, "k3", op)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Resolve(ctx, s3.ID, nilda.PaymentResolution{AmountMinor: 1234, Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	theirs, err := other.ReportDispute(ctx, s3.ID, chargeback("theirs", nilda.DisputeLost, 1000))
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"theirs by ours": func() error { _, err := w.gwAPI.SupersedeDispute(ctx, theirs.ID, claim.ID); return err },
		"ours by theirs": func() error { _, err := w.gwAPI.SupersedeDispute(ctx, r2.ID, theirs.ID); return err },
		"ours, asked by them": func() error {
			_, err := other.SupersedeDispute(ctx, r2.ID, claim.ID)
			return err
		},
		"by a dispute nobody has": func() error { _, err := w.gwAPI.SupersedeDispute(ctx, r2.ID, "no-such-dispute"); return err },
	} {
		if httpStatus(t, call()) != http.StatusNotFound {
			t.Errorf("%s: want 404", name)
		}
	}
	if _, err := w.shopAPI.SupersedeDispute(ctx, r2.ID, claim.ID); httpStatus(t, err) != http.StatusForbidden {
		t.Errorf("a consumer superseding a dispute: %v, want 403", err)
	}
	if d, _ := w.pay.GetDispute(r2.ID); d.Status != nilda.DisputeUnderReview || d.SupersededBy != "" {
		t.Fatalf("a refused supersede changed the dispute: %+v", d)
	}
	if _, err := w.gwAPI.SupersedeDispute(ctx, r2.ID, r2.ID); err == nil {
		t.Error("a dispute superseding itself was sent")
	}
	if _, err := w.gwAPI.SupersedeDispute(ctx, r2.ID, " "); err == nil {
		t.Error("a supersede by nothing was sent")
	}
}

// As Core (money review of the supersede, rounds 1 and 2): a dispute that carried another's money is kept at no less
// than that while it still holds money — the report is TAKEN, its verdict with it, so a claim the processor lowered and
// then decided does not stay open for good; another currency is refused; won, the money came back and it is taken as
// reported. And a dispute with no amount, which counts as the whole payment, is superseded by none.
func TestACarrierKeepsCarryingAndNoAmountIsTheWholePayment(t *testing.T) {
	w, s := paidWorld(t) // 12.34 EUR
	ctx := context.Background()
	rev, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("reversal-1", nilda.DisputeLost, 300))
	if err != nil {
		t.Fatal(err)
	}
	claim, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("claim", nilda.DisputeNeedsResponse, 300))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gwAPI.SupersedeDispute(ctx, rev.ID, claim.ID); err != nil {
		t.Fatal(err)
	}
	usd := chargeback("claim", nilda.DisputeLost, 300)
	usd.Currency = "USD"
	if _, err := w.gwAPI.ReportDispute(ctx, s.ID, usd); httpStatus(t, err) != http.StatusConflict {
		t.Errorf("the carrier reported in another currency: %v, want 409", err)
	}
	open := chargeback("claim", nilda.DisputeUnderReview, 299)
	if got, err := w.gwAPI.ReportDispute(ctx, s.ID, open); err != nil || got.Status != nilda.DisputeUnderReview ||
		got.AmountMinor != 300 {
		t.Fatalf("the carrier reported open with 2.99: %+v, %v; want it taken at the 3.00 it carries", got, err)
	}
	if _, err := w.shopAPI.CreateRefund(ctx, "r1", s.ID, nilda.PaymentRefundParams{AmountMinor: 1}); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("a refund beside the open claim: %v, want 409", err)
	}
	lost := chargeback("claim", nilda.DisputeLost, 100)
	if got, err := w.gwAPI.ReportDispute(ctx, s.ID, lost); err != nil || got.Status != nilda.DisputeLost || got.AmountMinor != 300 {
		t.Fatalf("the carrier reported lost with 1.00: %+v, %v; want it taken at the 3.00 it carries", got, err)
	}
	if _, err := w.shopAPI.CreateRefund(ctx, "r2", s.ID, nilda.PaymentRefundParams{AmountMinor: 935}); err == nil {
		t.Fatal("a refund past the 9.34 the bank left was taken")
	}

	zero, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("reversal-0", nilda.DisputeLost, 0))
	if err != nil {
		t.Fatal(err)
	}
	some, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("claim-2", nilda.DisputeLost, 100))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gwAPI.SupersedeDispute(ctx, zero.ID, some.ID); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("no amount superseded by 1.00: %v, want 409", err)
	}
	none, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("claim-3", nilda.DisputeNeedsResponse, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.gwAPI.SupersedeDispute(ctx, zero.ID, none.ID); httpStatus(t, err) != http.StatusConflict {
		t.Fatalf("no amount superseded by another with none: %v, want 409", err)
	}
}

// As Core: a supersede is answered in Core's order — an id that is no id is 404 before the body is weighed (422).
func TestASupersedeAnswersInCoresOrder(t *testing.T) {
	w, s := paidWorld(t)
	ctx := context.Background()
	d, err := w.gwAPI.ReportDispute(ctx, s.ID, chargeback("reversal-1", nilda.DisputeLost, 100))
	if err != nil {
		t.Fatal(err)
	}
	h := w.pay.routes("testpay")
	for _, tc := range []struct {
		id, body string
		want     int
	}{
		{"not-an-id", `{"by":""}`, http.StatusNotFound},
		{d.ID, `{"by":""}`, http.StatusUnprocessableEntity},
		{d.ID, `{"by":"not-an-id"}`, http.StatusNotFound},
		{d.ID, `{"by":"` + d.ID + `"}`, http.StatusUnprocessableEntity},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/payments/disputes/"+tc.id+"/supersede",
			strings.NewReader(tc.body)))
		if rec.Code != tc.want {
			t.Errorf("POST %s with %s: %d %s; want %d", tc.id, tc.body, rec.Code, rec.Body, tc.want)
		}
	}
}
