package nildatest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// ONE CHARGE THE PAYER STARTS (MandatePostPurchase), held to Core's rules in the kit.

func postPurchase() *nilda.PaymentMandate {
	return &nilda.PaymentMandate{Purpose: nilda.MandatePostPurchase, Text: "Keep my card for 15 minutes for one offer, at most €20.",
		AmountRule: "the offer's price when I press the button", MaxAmountMinor: 2000, Currency: "EUR", WindowMinutes: 15}
}

// keepUnder keeps a method under m, paid with token.
func keepUnder(t *testing.T, w world, key, token string, m *nilda.PaymentMandate) string {
	t.Helper()
	p := params()
	p.Save = m
	s, err := w.shopAPI.CreateSession(context.Background(), key, p)
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.gwAPI.Resolve(context.Background(), s.ID, nilda.PaymentResolution{AmountMinor: 1234, Currency: "EUR",
		Saved: &nilda.PaymentSaved{Token: token, Label: "Visa •••• 4242"}})
	if err != nil || r.SavedMethod == "" {
		t.Fatalf("kept: %+v, %v", r, err)
	}
	return r.SavedMethod
}

func presentWorld(t *testing.T) world {
	w := newWorld(t)
	w.gw.Methods = []nilda.PaymentMethod{{Key: "card", Label: "Card", Test: true,
		Supports: []string{nilda.SupportSaveForLater, nilda.SupportPresentCharge}}}
	return w
}

func offer(method string, amount int64) nilda.PaymentChargeParams {
	return nilda.PaymentChargeParams{SavedMethod: method, Reference: "offer", AmountMinor: amount, Currency: "EUR"}
}

func TestAPostPurchaseMethodIsChargedOnceByThePayer(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.gw.Methods = []nilda.PaymentMethod{{Key: "card", Label: "Card", Test: true, Supports: []string{nilda.SupportSaveForLater}}}
	p := params()
	p.Save = postPurchase()
	if _, err := w.shopAPI.CreateSession(ctx, "k-none", p); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("a method that lists save_for_later alone was asked to keep one for the payer's press: %v", err)
	}

	w = presentWorld(t)
	at := time.Now()
	w.pay.Now = func() time.Time { return at }
	id := keepUnder(t, w, "k", "cus_1/pm_1", postPurchase())
	kept, err := w.shopAPI.GetSavedMethod(ctx, id)
	if err != nil || kept.ChargeableUntil == nil || !kept.ChargeableUntil.Equal(at.UTC().Add(15*time.Minute)) {
		t.Fatalf("the window ends at %v (%v), want 15 minutes after it was kept", kept.ChargeableUntil, err)
	}
	if _, err := w.shopAPI.ChargeSaved(ctx, "more", offer(id, 2001)); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("a charge above what was agreed: %v", err)
	}
	at = at.Add(14 * time.Minute)
	c, err := w.shopAPI.ChargeSaved(ctx, "press", offer(id, 1500))
	if err != nil || c.Status != nilda.PaymentResolved || !c.PayerPresent || c.OffSession != "" {
		t.Fatalf("the press: %+v, %v", c, err)
	}
	if told := w.gw.SavedSessions[len(w.gw.SavedSessions)-1]; !told.PayerPresent || told.OffSession != "" {
		t.Errorf("the gateway was not told the payer is there: %+v", told)
	}
	if again, err := w.shopAPI.ChargeSaved(ctx, "press", offer(id, 1500)); err != nil || again.ID != c.ID || len(w.gw.SavedCharged) != 1 {
		t.Fatalf("the same press again: %+v, %v", again, err)
	}
	if _, err := w.shopAPI.ChargeSaved(ctx, "press-2", offer(id, 100)); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("a second charge: %v", err)
	}
}

func TestTwoPressesAtOnceAreOneCharge(t *testing.T) {
	w := presentWorld(t)
	id := keepUnder(t, w, "k", "cus_1/pm_1", postPurchase())
	var wg sync.WaitGroup
	for _, key := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = w.shopAPI.ChargeSaved(context.Background(), key, offer(id, 1500))
		}()
	}
	wg.Wait()
	if n := len(w.gw.SavedCharged); n != 1 {
		t.Fatalf("%d charges reached the gateway, want 1", n)
	}
}

func TestAPostPurchaseWindowEndsAndTheMethodIsForgotten(t *testing.T) {
	ctx := context.Background()
	w := presentWorld(t)
	at := time.Now()
	w.pay.Now = func() time.Time { return at }
	id := keepUnder(t, w, "k", "cus_1/pm_1", postPurchase())
	w.gw.SavedStart = nilda.PaymentStartResult{Status: nilda.PaymentRejected, FailureCode: nilda.PaymentFailAuthenticationRequired}
	if c, err := w.shopAPI.ChargeSaved(ctx, "challenged", offer(id, 1500)); err != nil || c.Status != nilda.PaymentRejected || c.RedirectURL != "" {
		t.Fatalf("a charge the bank wants the payer for: %+v, %v", c, err)
	}
	if err := w.pay.EndWindows(ctx); err != nil || len(w.gw.Forgotten) != 0 {
		t.Fatalf("forgotten inside its window: %v, %v", w.gw.Forgotten, err)
	}
	at = at.Add(15 * time.Minute)
	if _, err := w.shopAPI.ChargeSaved(ctx, "late", offer(id, 1500)); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("a press after the window: %v", err)
	}
	if err := w.pay.EndWindows(ctx); err != nil || len(w.gw.Forgotten) != 1 || w.pay.SavedToken(id) != "" {
		t.Fatalf("after its window: released %v, %v", w.gw.Forgotten, err)
	}
}

// The method is forgotten in time also while its charge is deciding, which the processor's own report still ends.
func TestAChargeStillDecidingDoesNotHoldTheMethod(t *testing.T) {
	ctx := context.Background()
	w := presentWorld(t)
	at := time.Now()
	w.pay.Now = func() time.Time { return at }
	id := keepUnder(t, w, "k", "cus_1/pm_1", postPurchase())
	w.gw.SavedStart = nilda.PaymentStartResult{Status: nilda.PaymentPending, ProviderRef: "pi_1"}
	c, err := w.shopAPI.ChargeSaved(ctx, "press", offer(id, 1500))
	if err != nil || c.Status != nilda.PaymentPending {
		t.Fatalf("%+v, %v", c, err)
	}
	at = at.Add(time.Hour)
	if err := w.pay.EndWindows(ctx); err != nil || len(w.gw.Forgotten) != 1 {
		t.Fatalf("kept past its window: %v, %v", w.gw.Forgotten, err)
	}
	if s, err := w.gwAPI.Resolve(ctx, c.ID, nilda.PaymentResolution{AmountMinor: 1500, Currency: "EUR"}); err != nil || s.Status != nilda.PaymentResolved {
		t.Fatalf("the processor's own report: %+v, %v", s, err)
	}
}

// A press nobody answered is asked again only while its window stands. After it the gateway is asked to look it up, and to charge
// nothing, whether or not the method is forgotten yet.
func TestAPressNobodyAnsweredIsLookedUpAfterItsWindow(t *testing.T) {
	ctx := context.Background()
	for name, forgotten := range map[string]bool{"the method still kept": false, "the method forgotten": true} {
		t.Run(name, func(t *testing.T) {
			w := presentWorld(t)
			at := time.Now()
			w.pay.Now = func() time.Time { return at }
			id := keepUnder(t, w, "k", "cus_1/pm_1", postPurchase())
			w.gw.SavedStart = nilda.PaymentStartResult{Status: nilda.PaymentPending}
			c, err := w.shopAPI.ChargeSaved(ctx, "press", offer(id, 1500))
			if err != nil || c.Status != nilda.PaymentPending {
				t.Fatalf("%+v, %v", c, err)
			}
			if err := w.pay.Sync(ctx, c.ID); err != nil || len(w.gw.SavedCharged) != 2 {
				t.Fatalf("inside its window: asked %d times, %v; want again", len(w.gw.SavedCharged), err)
			}
			at = at.Add(17 * time.Minute)
			if forgotten {
				if err := w.pay.EndWindows(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.pay.Sync(ctx, c.ID); !errors.Is(err, ErrNotSubscribed) || len(w.gw.SavedCharged) != 2 {
				t.Fatalf("after its window, a gateway that does not look up: %v, asked %d times", err, len(w.gw.SavedCharged))
			}
		})
	}
}

// A replaced card shares its trial's or its pre-order's one charge, whichever is charged first; a refused charge is not it; an offer's method is not replaced at all.
func TestAReplacedCardGivesNoSecondCharge(t *testing.T) {
	ctx := context.Background()
	update := func(id string) *nilda.PaymentMandate {
		return &nilda.PaymentMandate{Purpose: nilda.MandateUpdate, Text: "Charge this card instead.", AmountMinor: 1500, Currency: "EUR", Replaces: id}
	}
	for _, purpose := range []string{nilda.MandateTrial, nilda.MandatePreOrder} {
		for _, newFirst := range []bool{true, false} {
			w := presentWorld(t)
			old := keepUnder(t, w, "k", "t_0", &nilda.PaymentMandate{Purpose: purpose, Text: "One charge of €15.", AmountMinor: 1500, Currency: "EUR"})
			card := keepUnder(t, w, "k-card", "t_1", update(keepUnder(t, w, "k-between", "t_2", update(old))))
			first, second := old, card
			if newFirst {
				first, second = card, old
			}
			w.gw.SavedStart = nilda.PaymentStartResult{Status: nilda.PaymentRejected, FailureCode: nilda.PaymentFailDeclined}
			if c, err := w.shopAPI.ChargeSaved(ctx, "declined", offer(second, 1500)); err != nil || c.Status != nilda.PaymentRejected {
				t.Fatalf("%s: a decline: %+v, %v", purpose, c, err)
			}
			w.gw.SavedStart = nilda.PaymentStartResult{}
			if c, err := w.shopAPI.ChargeSaved(ctx, "first", offer(first, 1500)); err != nil || c.Status != nilda.PaymentResolved || c.OffSession != nilda.OffSessionUnscheduled {
				t.Fatalf("%s: its charge: %+v, %v", purpose, c, err)
			}
			if _, err := w.shopAPI.ChargeSaved(ctx, "second", offer(second, 1500)); err == nil || httpStatus(t, err) != 422 {
				t.Fatalf("%s: charged on both its cards: %v", purpose, err)
			}
		}
	}
	w := presentWorld(t)
	p := params()
	p.Save = update(keepUnder(t, w, "k", "t_0", postPurchase()))
	if _, err := w.shopAPI.CreateSession(ctx, "k-update", p); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("an update of an offer's method: %v", err)
	}
}

// A processor may keep one account once and give two kept methods the same token: the one whose window ends must not take
// a subscription's away.
func TestForgettingLeavesATokenAnotherMethodHolds(t *testing.T) {
	ctx := context.Background()
	w := presentWorld(t)
	sub := keepUnder(t, w, "k-sub", "vault_1", mandate())
	once := keepUnder(t, w, "k-once", "vault_1", postPurchase())
	if m, err := w.shopAPI.ForgetSavedMethod(ctx, once); err != nil || m.ForgottenAt == nil || len(w.gw.Forgotten) != 0 {
		t.Fatalf("%+v, %v; released %v", m, err, w.gw.Forgotten)
	}
	if w.pay.SavedToken(once) != "" || w.pay.SavedToken(sub) != "vault_1" {
		t.Errorf("tokens kept: %q and %q", w.pay.SavedToken(once), w.pay.SavedToken(sub))
	}
	if _, err := w.shopAPI.ForgetSavedMethod(ctx, sub); err != nil || len(w.gw.Forgotten) != 1 {
		t.Fatalf("the last one forgotten did not let go: %v, %v", w.gw.Forgotten, err)
	}
}

// A TRIAL (MandateTrial): kept at a checkout that took nothing, charged once by the consumer weeks later, the payer absent; a
// refused charge is not the one, and nothing forgets the method meanwhile.
func TestATrialIsChargedOnceWeeksLater(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.gw.Methods = []nilda.PaymentMethod{{Key: "card", Label: "Card", Test: true, Supports: []string{nilda.SupportSaveForLater}}}
	at := time.Now()
	w.pay.Now = func() time.Time { return at }
	id := keepUnder(t, w, "k", "cus_1/pm_1", &nilda.PaymentMandate{Purpose: nilda.MandateTrial, Text: "€15 on 3 March for what I keep.",
		AmountMinor: 1500, Currency: "EUR"})
	at = at.Add(45 * 24 * time.Hour)
	if err := w.pay.EndWindows(ctx); err != nil || len(w.gw.Forgotten) != 0 {
		t.Fatalf("a trial's method was forgotten by itself: %v, %v", w.gw.Forgotten, err)
	}
	if _, err := w.shopAPI.ChargeSaved(ctx, "more", offer(id, 1501)); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("more than agreed: %v", err)
	}
	w.gw.SavedStart = nilda.PaymentStartResult{Status: nilda.PaymentRejected, FailureCode: nilda.PaymentFailDeclined}
	if c, err := w.shopAPI.ChargeSaved(ctx, "declined", offer(id, 1500)); err != nil || c.Status != nilda.PaymentRejected {
		t.Fatalf("a decline: %+v, %v", c, err)
	}
	w.gw.SavedStart = nilda.PaymentStartResult{}
	c, err := w.shopAPI.ChargeSaved(ctx, "kept", offer(id, 1500))
	if err != nil || c.Status != nilda.PaymentResolved || c.OffSession != nilda.OffSessionUnscheduled || c.PayerPresent {
		t.Fatalf("the trial's charge: %+v, %v", c, err)
	}
	if _, err := w.shopAPI.ChargeSaved(ctx, "again", offer(id, 1500)); err == nil || httpStatus(t, err) != 422 {
		t.Fatalf("a trial charged twice: %v", err)
	}
}
