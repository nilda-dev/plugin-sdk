package nildatest

import (
	"context"
	"errors"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// A marketing plugin meets the shop's consent through the service desk exactly as it will in production: pending is
// never subscribed, every change is in order with its sequence, a withdrawal is kept once per key with the plugin that
// made it, the later act wins and a tie goes to the withdrawal, and an order's buyer is answered only while subscribed.
func TestAMarketingPluginMeetsTheShopsConsentThroughTheDesk(t *testing.T) {
	ctx := context.Background()
	shop := NewShopMarketing()
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	shop.Consent("ann@example.com", "checkout", t0)
	shop.Pending("ben@example.com", t0.Add(time.Minute))
	shop.Consent("cat@example.com", "account", t0.Add(2*time.Minute))
	shop.Withdraw("cat@example.com", "account", t0.Add(3*time.Minute))
	shop.Order("o-1", "ann@example.com")
	shop.Order("o-2", "ben@example.com")

	desk := NewServices()
	desk.Provider("ecommerce", shop)
	core, _, srv := desk.Core("brevo", nilda.ContractShopMarketing)
	defer srv.Close()
	svc := core.API().Services()

	page, err := svc.MarketingContacts(ctx, nilda.MarketingContactsRequest{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Contacts) != 2 || !page.More || page.Contacts[0].Email != "ann@example.com" ||
		page.Contacts[1].State != nilda.MarketingPending {
		t.Fatalf("first page: %+v", page)
	}
	rest, err := svc.MarketingContacts(ctx, nilda.MarketingContactsRequest{After: page.Next})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Contacts) != 1 || rest.More || rest.Contacts[0].Email != "cat@example.com" ||
		rest.Contacts[0].State != nilda.MarketingUnsubscribed || rest.Contacts[0].WithdrawnAt == nil {
		t.Fatalf("second page: %+v", rest)
	}
	if got := shop.Recipients("ann@example.com"); len(got) != 1 || got[0] != "brevo" {
		t.Fatalf("the shop did not note who it handed the address to: %v", got)
	}

	// The opaque contact a consent event names resolves to its address.
	ev := shop.Events()[0]
	who, err := svc.ResolveMarketingContact(ctx, ev.Contact)
	if err != nil || !who.Found || who.Email != "ann@example.com" {
		t.Fatalf("resolve: %+v %v", who, err)
	}
	if none, err := svc.ResolveMarketingContact(ctx, "c-nobody"); err != nil || none.Found {
		t.Fatalf("an unknown contact: %+v %v", none, err)
	}

	// order.contact: subscribed answers, pending does not.
	if a, err := svc.MarketingOrderContact(ctx, "o-1"); err != nil || a.Email != "ann@example.com" {
		t.Fatalf("o-1: %+v %v", a, err)
	}
	if a, err := svc.MarketingOrderContact(ctx, "o-2"); err != nil || a.Refused != nilda.MarketingNoConsent || a.Email != "" {
		t.Fatalf("a pending buyer reached the plugin: %+v %v", a, err)
	}
	if a, err := svc.MarketingOrderContact(ctx, "o-9"); err != nil || a.Refused != nilda.MarketingOrderNotFound {
		t.Fatalf("an unknown order: %+v %v", a, err)
	}

	// A withdrawal older than the consent changes nothing; a tie withdraws; the same key is the same withdrawal.
	before := t0.Add(-time.Minute)
	old, err := svc.WithdrawMarketingConsent(ctx, "brevo:unsub:1",
		nilda.MarketingWithdrawRequest{Email: "ann@example.com", Reason: nilda.WithdrawProviderUnsubscribe, Provider: "brevo", At: &before})
	if err != nil || old.Changed || old.State != nilda.MarketingSubscribed {
		t.Fatalf("an older withdrawal won over a later consent: %+v %v", old, err)
	}
	tie := t0
	w, err := svc.WithdrawMarketingConsent(ctx, "brevo:unsub:2",
		nilda.MarketingWithdrawRequest{Email: "ann@example.com", Reason: nilda.WithdrawProviderComplaint, Provider: "brevo", At: &tie})
	if err != nil || !w.Changed || w.State != nilda.MarketingUnsubscribed || w.RecordID == "" {
		t.Fatalf("a tie did not go to the withdrawal: %+v %v", w, err)
	}
	again, err := svc.WithdrawMarketingConsent(ctx, "brevo:unsub:2",
		nilda.MarketingWithdrawRequest{Email: "ann@example.com", Reason: nilda.WithdrawProviderComplaint, Provider: "brevo", At: &tie})
	if err != nil || !again.Already || again.RecordID != w.RecordID {
		t.Fatalf("the same key wrote twice: %+v %v", again, err)
	}
	if c, _ := shop.Contact("ann@example.com"); c.Source != "plugin:brevo" {
		t.Fatalf("the withdrawal is not kept with the plugin that made it: %+v", c)
	}
	nobody, err := svc.WithdrawMarketingConsent(ctx, "brevo:unsub:3",
		nilda.MarketingWithdrawRequest{Email: "zed@example.com", Reason: nilda.WithdrawSiteUnsubscribe, Provider: "site"})
	if err != nil || nobody.Refused != nilda.MarketingUnknownContact {
		t.Fatalf("an unknown address: %+v %v", nobody, err)
	}
	if _, err := svc.WithdrawMarketingConsent(ctx, "", nilda.MarketingWithdrawRequest{Email: "ann@example.com",
		Reason: nilda.WithdrawProviderUnsubscribe, Provider: "brevo"}); err == nil {
		t.Fatal("a withdrawal without a key was sent")
	}
	if a, err := svc.MarketingOrderContact(ctx, "o-1"); err != nil || a.Refused != nilda.MarketingNoConsent {
		t.Fatalf("a withdrawn buyer still reached the plugin: %+v %v", a, err)
	}
	// Every change was told in order, without the address.
	evs := shop.Events()
	for i, e := range evs {
		if e.Sequence != int64(i+1) || e.Contact == "ann@example.com" {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
}

// The fake list answers as Core does: oldest change first after a cursor, a reason that only gets stronger, a lift only
// of an unsubscribe strictly older than the consent, an event per change without the address, and 403 without the grant.
func TestTheSuppressionListAnswersAsCoreDoes(t *testing.T) {
	ctx := context.Background()
	list := NewSuppressions()
	t0 := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	list.Unsubscribe("ann@example.com", t0)
	list.Report("ben@example.com", nilda.SuppressionHardBounce, t0.Add(time.Minute))
	core, _, srv := list.Core("ecommerce", nilda.CapMarketingSuppressions)
	defer srv.Close()

	page, err := core.MarketingSuppressions(ctx, "", 1)
	if err != nil || len(page.Suppressions) != 1 || !page.More || page.Suppressions[0].Email != "ann@example.com" ||
		page.Suppressions[0].Source != nilda.SuppressedByLink {
		t.Fatalf("first page: %+v %v", page, err)
	}
	rest, err := core.MarketingSuppressions(ctx, page.Next, 0)
	if err != nil || len(rest.Suppressions) != 1 || rest.More || rest.Suppressions[0].Reason != nilda.SuppressionHardBounce {
		t.Fatalf("second page: %+v %v", rest, err)
	}

	// A complaint is stronger than an unsubscribe; an unsubscribe never weakens a bounce.
	if r, err := core.SuppressMarketing(ctx, "ann@example.com", nilda.SuppressionComplaint, time.Time{}); err != nil || !r.Suppressed ||
		r.Reason != nilda.SuppressionComplaint {
		t.Fatalf("upgrade: %+v %v", r, err)
	}
	if r, err := core.SuppressMarketing(ctx, "ben@example.com", nilda.SuppressionUnsubscribe, time.Time{}); err != nil || r.Suppressed ||
		r.Reason != nilda.SuppressionHardBounce {
		t.Fatalf("a bounce was weakened: %+v %v", r, err)
	}
	if _, err := core.SuppressMarketing(ctx, "cat@example.com", nilda.SuppressionHardBounce, time.Time{}); err == nil {
		t.Fatal("a plugin claimed a bounce")
	}
	if r, err := core.SuppressMarketing(ctx, " Cat@Example.com ", nilda.SuppressionUnsubscribe, time.Time{}); err != nil || !r.Suppressed {
		t.Fatalf("a plugin's withdrawal: %+v %v", r, err)
	}
	if got := list.Source("cat@example.com"); got != "plugin:ecommerce" {
		t.Fatalf("source %q", got)
	}

	// Lifts: a consent strictly after the unsubscribe lifts it; the same moment does not; a complaint never.
	catAt := list.entries["cat@example.com"].at
	if r, err := core.LiftMarketingSuppression(ctx, "cat@example.com", catAt); err != nil || r.Lifted || r.Reason != nilda.SuppressionUnsubscribe {
		t.Fatalf("a tie lifted an unsubscribe: %+v %v", r, err)
	}
	if r, err := core.LiftMarketingSuppression(ctx, "ann@example.com", time.Now()); err != nil || r.Lifted {
		t.Fatalf("a complaint was lifted: %+v %v", r, err)
	}
	if r, err := core.LiftMarketingSuppression(ctx, "cat@example.com", catAt.Add(2*time.Second)); err != nil || !r.Lifted {
		t.Fatalf("a later consent did not lift: %+v %v", r, err)
	}
	if list.Reason("cat@example.com") != "" || len(list.Lifts()) != 1 {
		t.Fatalf("the lift was not made or not kept: %q %v", list.Reason("cat@example.com"), list.Lifts())
	}
	for _, e := range list.Events() {
		if e.Cursor == "" || e.Reason == "" || e.Source == "" {
			t.Fatalf("an event without its cursor, reason or source: %+v", e)
		}
	}

	// Without the grant Core refuses.
	other, _, srv2 := list.Core("brevo")
	defer srv2.Close()
	_, err = other.MarketingSuppressions(ctx, "", 0)
	var apiErr *nilda.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 403 {
		t.Fatalf("a plugin without marketing_suppressions read the list: %v", err)
	}
}
