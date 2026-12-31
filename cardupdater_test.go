package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAMethodUpdateIsRefusedWithoutWhatCoreNeeds(t *testing.T) {
	ok := PaymentMethodUpdate{Token: "cus_1/pm_1", Label: "Visa •••• 4242, 11/30", Source: MethodUpdatedByNetwork, EventID: "evt_1"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a whole update: %v", err)
	}
	for name, mutate := range map[string]func(*PaymentMethodUpdate){
		"no token":       func(u *PaymentMethodUpdate) { u.Token = "" },
		"no label":       func(u *PaymentMethodUpdate) { u.Label = " " },
		"unknown source": func(u *PaymentMethodUpdate) { u.Source = "buyer" },
		"no event":       func(u *PaymentMethodUpdate) { u.EventID = "" },
		"a NUL":          func(u *PaymentMethodUpdate) { u.EventID = "evt\x00" },
		"a long event":   func(u *PaymentMethodUpdate) { u.EventID = strings.Repeat("e", 256) },
	} {
		u := ok
		mutate(&u)
		if u.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if s := fmt.Sprintf("%v %#v %s", ok, ok, ok); strings.Contains(s, "cus_1") {
		t.Fatalf("an update printed its token: %s", s)
	}
}

func TestAnOnSessionPaymentOfACycleIsBoundedAsCoresIs(t *testing.T) {
	base := PaymentSessionParams{Gateway: "g", Method: "card", Reference: "o", AmountMinor: 100, Currency: "EUR",
		ReturnURL: "https://site.test/order"}
	good := base
	good.Agreement, good.Cycle = "agr-1", 3
	if err := good.Validate(); err != nil {
		t.Fatalf("a payment of a cycle: %v", err)
	}
	for name, mutate := range map[string]func(*PaymentSessionParams){
		"a cycle with no agreement": func(p *PaymentSessionParams) { p.Agreement = "" },
		"no cycle":                  func(p *PaymentSessionParams) { p.Cycle = 0 },
		"a cycle past the bound":    func(p *PaymentSessionParams) { p.Cycle = MaxPaymentCycle + 1 },
		"a bad agreement":           func(p *PaymentSessionParams) { p.Agreement = "-x" },
		"one that keeps a method": func(p *PaymentSessionParams) {
			p.Save = &PaymentMandate{Purpose: MandateSubscription, Text: "t", AmountMinor: 1, Currency: "EUR", Interval: IntervalMonth, IntervalCount: 1}
		},
		"one at a reader": func(p *PaymentSessionParams) { p.Reader = "tmr_1" },
	} {
		p := good
		mutate(&p)
		if p.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestABuyersLinkIsAnHTTPSURLThatExpiresOrAKnownRefusal(t *testing.T) {
	at := time.Now().Add(time.Hour)
	for name, c := range map[string]struct {
		a  SubscriptionLinkAnswer
		ok bool
	}{
		"a link":                 {SubscriptionLinkAnswer{URL: "https://shop.test/order/l/x", ExpiresAt: &at}, true},
		"a refusal":              {SubscriptionLinkAnswer{Refused: SubscriptionNoAccount}, true},
		"a link with no expiry":  {SubscriptionLinkAnswer{URL: "https://shop.test/x"}, false},
		"an http link":           {SubscriptionLinkAnswer{URL: "http://shop.test/x", ExpiresAt: &at}, false},
		"a relative link":        {SubscriptionLinkAnswer{URL: "/x", ExpiresAt: &at}, false},
		"a refusal with a link":  {SubscriptionLinkAnswer{Refused: SubscriptionCyclePaid, URL: "https://shop.test/x"}, false},
		"an unknown refusal":     {SubscriptionLinkAnswer{Refused: "nope"}, false},
		"neither link nor no":    {SubscriptionLinkAnswer{}, false},
		"a link of 3000 bytes":   {SubscriptionLinkAnswer{URL: "https://shop.test/" + strings.Repeat("a", 3000), ExpiresAt: &at}, false},
		"refused renewal_closed": {SubscriptionLinkAnswer{Refused: SubscriptionRenewalClosed}, true},
	} {
		if err := c.a.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: Validate = %v", name, err)
		}
	}
	if (SubscriptionPayLinkRequest{AgreementID: "a", Cycle: 1}).Validate() == nil {
		t.Error("a pay link for cycle 1, the order that started it, was accepted")
	}
	if (SubscriptionMethodLinkRequest{}).Validate() == nil {
		t.Error("a method link for no agreement was accepted")
	}
}

type linkShop struct{ shopForSubscriptions }

type shopForSubscriptions struct{ SubscriptionsProvider }

func (linkShop) RenewalPayLink(context.Context, SubscriptionPayLinkRequest) (SubscriptionLinkAnswer, error) {
	return SubscriptionLinkAnswer{Refused: SubscriptionCyclePaid}, nil
}

func (linkShop) MethodUpdateLink(context.Context, SubscriptionMethodLinkRequest) (SubscriptionLinkAnswer, error) {
	return SubscriptionLinkAnswer{URL: "http://not-https.test"}, nil
}

// A shop answers the two links only when it implements SubscriptionLinksProvider, and its answers are checked.
func TestTheLinkDoorsAreServedOnlyByAShopThatAnswersThem(t *testing.T) {
	names := func(ms []ServiceMethod) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Method)
		}
		return out
	}
	plain := names(SubscriptionsMethods(shopForSubscriptions{}))
	if slices.Contains(plain, SubscriptionRenewalPayLink) || slices.Contains(plain, SubscriptionMethodLink) {
		t.Fatalf("a shop without the links serves them: %v", plain)
	}
	var pay, method ServiceMethod
	for _, m := range SubscriptionsMethods(linkShop{}) {
		switch m.Method {
		case SubscriptionRenewalPayLink:
			pay = m
		case SubscriptionMethodLink:
			method = m
		}
	}
	if pay.Method == "" || method.Method == "" {
		t.Fatal("a shop with the links does not serve them")
	}
	ctx := context.Background()
	if _, err := pay.Handle(ctx, json.RawMessage(`{"agreement_id":"a","cycle":1}`)); err == nil {
		t.Error("a pay link for cycle 1 reached the shop")
	}
	if out, err := pay.Handle(ctx, json.RawMessage(`{"agreement_id":"a","cycle":2}`)); err != nil || !strings.Contains(string(mustJSON(t, out)), SubscriptionCyclePaid) {
		t.Errorf("the pay link's refusal: %s, %v", mustJSON(t, out), err)
	}
	if _, err := method.Handle(ctx, json.RawMessage(`{"agreement_id":"a"}`)); err == nil {
		t.Error("a shop's http link was passed on")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type plainConsumerBase struct{}

func (plainConsumerBase) Init(context.Context, *Core) (InitResult, error) { return InitResult{}, nil }
func (plainConsumerBase) HandleHook(_ context.Context, _ string, p []byte) ([]byte, error) {
	return p, nil
}
func (plainConsumerBase) HandleEvent(context.Context, string, []byte) error { return nil }
func (plainConsumerBase) ConfirmPayment(context.Context, PaymentSession) (PaymentConfirmResult, error) {
	return PaymentConfirmResult{Proceed: true}, nil
}
func (plainConsumerBase) PaymentUpdated(context.Context, PaymentSession) error { return nil }
func (plainConsumerBase) RefundUpdated(context.Context, PaymentRefund, PaymentSession) error {
	return nil
}

type plainConsumer struct{ plainConsumerBase }

type watcherConsumer struct {
	plainConsumerBase
	heard []PaymentSavedUpdate
}

func (w *watcherConsumer) SavedMethodUpdated(_ context.Context, u PaymentSavedUpdate) error {
	w.heard = append(w.heard, u)
	return nil
}

func TestTheSavedMethodHookReachesOnlyAWatcher(t *testing.T) {
	ctx := context.Background()
	w := &watcherConsumer{}
	raw := mustJSON(t, PaymentSavedUpdate{Method: SavedPaymentMethod{ID: "m1", Label: "Visa"}, PreviousLabel: "Visa old", Source: MethodUpdatedByNetwork})
	if out, handled, err := DispatchPaymentConsumerHook(ctx, nil, w, HookPaymentSavedUpdated, raw); err != nil || !handled || string(out) != `{}` ||
		len(w.heard) != 1 || w.heard[0].PreviousLabel != "Visa old" {
		t.Fatalf("a watcher: %s %v %v %+v", out, handled, err, w.heard)
	}
	if _, _, err := DispatchPaymentConsumerHook(ctx, nil, w, HookPaymentSavedUpdated, []byte(`{"method":{}}`)); err == nil {
		t.Error("an update naming no method was handed on")
	}
	if _, handled, _ := DispatchPaymentConsumerHook(ctx, nil, plainConsumer{}, HookPaymentSavedUpdated, raw); handled {
		t.Error("a consumer that does not watch was handed the update")
	}
	if got := withProvidedHooks(w, nil); !slices.Contains(got, HookPaymentSavedUpdated) {
		t.Errorf("a watcher is not subscribed to %s: %v", HookPaymentSavedUpdated, got)
	}
	if got := withProvidedHooks(plainConsumer{}, nil); slices.Contains(got, HookPaymentSavedUpdated) {
		t.Errorf("a consumer that does not watch is subscribed to %s: %v", HookPaymentSavedUpdated, got)
	}
}

// A Core older than v0.69.0 drops an on-session payment's cycle without a word: the client says so rather than hand
// back a session that holds nothing.
func TestAnOnSessionCycleACoreDidNotHoldIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"id":"s1","status":"redirected","redirect_url":"https://pay.test/s1"}}`)
	}))
	defer srv.Close()
	pay := newAPI(srv.URL, "tok", nil).Payments()
	p := PaymentSessionParams{Gateway: "g", Method: "card", Reference: "o", AmountMinor: 100, Currency: "EUR",
		ReturnURL: "https://site.test/order", Agreement: "agr-1", Cycle: 2}
	if _, err := pay.CreateSession(context.Background(), "k1", p); !errors.Is(err, ErrCycleNotHeld) {
		t.Fatalf("a cycle the Core did not hold: %v", err)
	}
	p.Agreement, p.Cycle = "", 0
	if _, err := pay.CreateSession(context.Background(), "k2", p); err != nil {
		t.Fatalf("an ordinary session: %v", err)
	}
}

func TestALinkThatHasStoppedWorkingIsNoLink(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	if (SubscriptionLinkAnswer{URL: "https://shop.test/x", ExpiresAt: &past}).Validate() == nil {
		t.Fatal("a link past its expiry was accepted")
	}
}

type addressShop struct{ shopForSubscriptions }

func (addressShop) AddressUpdateLink(context.Context, SubscriptionAddressLinkRequest) (SubscriptionLinkAnswer, error) {
	return SubscriptionLinkAnswer{Refused: SubscriptionNoAccount}, nil
}

// address.update_link is served only by a shop that answers it, whether or not it answers the other two; its request and its
// answer are checked. What a buyer agreed to is a total and a moment.
func TestTheAddressLinkIsServedOnlyByAShopThatAnswersIt(t *testing.T) {
	find := func(p SubscriptionsProvider) (found *ServiceMethod) {
		for _, m := range SubscriptionsMethods(p) {
			if m.Method == SubscriptionAddressLink {
				found = &m
			}
		}
		return found
	}
	if find(shopForSubscriptions{}) != nil || find(linkShop{}) != nil {
		t.Fatal("a shop without the address page serves its link")
	}
	m := find(addressShop{})
	if m == nil {
		t.Fatal("a shop with the address page does not serve its link")
	}
	if _, err := m.Handle(context.Background(), json.RawMessage(`{"agreement_id":""}`)); err == nil {
		t.Error("a request for no agreement reached the shop")
	}
	if out, err := m.Handle(context.Background(), json.RawMessage(`{"agreement_id":"a"}`)); err != nil || !strings.Contains(string(mustJSON(t, out)), SubscriptionNoAccount) {
		t.Errorf("the refusal: %s, %v", mustJSON(t, out), err)
	}
	quote := SubscriptionQuoteAnswer{AmountMinor: 100, Currency: "EUR"}
	if raw := string(mustJSON(t, quote)); strings.Contains(raw, "buyer_agreed") {
		t.Errorf("a quote nobody agreed to says %s", raw)
	}
	for _, c := range []struct {
		agreed SubscriptionBuyerAgreed
		ok     bool
	}{{SubscriptionBuyerAgreed{TotalMinor: 100, At: time.Now()}, true}, {SubscriptionBuyerAgreed{TotalMinor: 100}, false}, {SubscriptionBuyerAgreed{TotalMinor: -1, At: time.Now()}, false}} {
		quote.BuyerAgreed = &c.agreed
		if err := quote.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.agreed, err)
		}
	}
	// A refused quote's amount may be 0, which is above no total.
	quote.Refused, quote.BuyerAgreed = SubscriptionTaxUnavailable, &SubscriptionBuyerAgreed{TotalMinor: 100, At: time.Now()}
	if quote.Validate() == nil {
		t.Error("a refused quote says what the buyer agreed to")
	}
}
