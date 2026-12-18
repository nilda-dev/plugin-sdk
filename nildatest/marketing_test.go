package nildatest

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

	// Ann is subscribed; Ben's tick waits for its click and Cat withdrew before this plugin ever had her: neither is
	// handed over, and the cursor moves past both.
	page, err := svc.MarketingContacts(ctx, nilda.MarketingContactsRequest{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Contacts) != 1 || page.More || page.Contacts[0].Email != "ann@example.com" || page.Next != "4" {
		t.Fatalf("first page: %+v", page)
	}
	if rest, err := svc.MarketingContacts(ctx, nilda.MarketingContactsRequest{After: page.Next}); err != nil || len(rest.Contacts) != 0 {
		t.Fatalf("nothing changed since: %+v %v", rest, err)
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

	// A plugin's complaint stops marketing only: it is kept as an unsubscribe; an unsubscribe never weakens a bounce.
	if r, err := core.SuppressMarketing(ctx, "ann@example.com", nilda.SuppressionComplaint, time.Time{}); err != nil || !r.Suppressed ||
		r.Reason != nilda.SuppressionUnsubscribe {
		t.Fatalf("a plugin's complaint: %+v %v", r, err)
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

	// THE LATER ACT WINS (the review of 2026-12-17): 10:00 an unsubscribe, 10:10 a consent, 10:20 a second unsubscribe —
	// a lift with the 10:10 consent arriving late lifts nothing, because the latest withdrawal is newer.
	consent := time.Now().Add(-time.Minute)
	list.Unsubscribe("dan@example.com", consent.Add(-10*time.Minute))
	list.Unsubscribe("dan@example.com", consent.Add(10*time.Second))
	if r, err := core.LiftMarketingSuppression(ctx, "dan@example.com", consent); err != nil || r.Lifted {
		t.Fatalf("an older consent lifted a newer withdrawal: %+v %v", r, err)
	}
	// A consent later than Core's clock is refused.
	if _, err := core.LiftMarketingSuppression(ctx, "cat@example.com", time.Now().Add(time.Hour)); err == nil {
		t.Fatal("a consent from the future was taken")
	}
	// A complaint is never lifted.
	list.Report("eve@example.com", nilda.SuppressionComplaint, time.Now().Add(-time.Hour))
	if r, err := core.LiftMarketingSuppression(ctx, "eve@example.com", time.Now()); err != nil || r.Lifted {
		t.Fatalf("a complaint was lifted: %+v %v", r, err)
	}
	// A consent strictly after the withdrawal lifts it; the entry stays, marked lifted, as a change every reader sees.
	before, _ := core.MarketingSuppressions(ctx, "", nilda.MaxSuppressionsRead)
	time.Sleep(2 * time.Millisecond)
	if r, err := core.LiftMarketingSuppression(ctx, "cat@example.com", time.Now()); err != nil || !r.Lifted {
		t.Fatalf("a later consent did not lift: %+v %v", r, err)
	}
	if list.Reason("cat@example.com") != "" || list.LiftedBy("cat@example.com") != "plugin:ecommerce" || len(list.Lifts()) != 1 {
		t.Fatalf("the lift was not made or not kept: %q %q %v", list.Reason("cat@example.com"), list.LiftedBy("cat@example.com"), list.Lifts())
	}
	after, _ := core.MarketingSuppressions(ctx, before.Next, 0)
	if len(after.Suppressions) != 1 || !after.Suppressions[0].Lifted || after.Suppressions[0].Email != "cat@example.com" {
		t.Fatalf("the lift is not a change in the list: %+v", after)
	}
	// A retry of the lift (its answer lost) or another plugin's lift of it answers lifted, and changes nothing.
	changes := len(list.Events())
	if r, err := core.LiftMarketingSuppression(ctx, "cat@example.com", time.Now()); err != nil || !r.Lifted || len(list.Events()) != changes ||
		len(list.Lifts()) != 1 {
		t.Fatalf("a retried lift: %+v %v, %d events, %v", r, err, len(list.Events())-changes, list.Lifts())
	}
	// Another plugin reads the lift with the lifting plugin's key hidden.
	other, _, otherSrv := list.Core("brevo", nilda.CapMarketingSuppressions)
	defer otherSrv.Close()
	seen, _ := other.MarketingSuppressions(ctx, before.Next, 0)
	if len(seen.Suppressions) != 1 || seen.Suppressions[0].Source != nilda.SuppressedByPlugin {
		t.Fatalf("another plugin's key was shown: %+v", seen)
	}
	// The next withdrawal un-lifts it.
	list.Unsubscribe("cat@example.com", time.Now())
	if list.Reason("cat@example.com") != nilda.SuppressionUnsubscribe || list.LiftedBy("cat@example.com") != "" {
		t.Fatal("a withdrawal after a lift did not withdraw again")
	}
	for _, e := range list.Events() {
		if e.Cursor == "" || e.Reason == "" || e.Source == "" {
			t.Fatalf("an event without its cursor, reason or source: %+v", e)
		}
		// Core announces a change to every plugin alike: no plugin's key, the changing plugin's own included.
		if strings.HasPrefix(e.Source, nilda.SuppressedByPluginPrefix) {
			t.Fatalf("an event named a plugin's key: %+v", e)
		}
	}

	// A plugin lifts at most MaxLiftsPerDay in any 24 hours; past it Core refuses 429 lift_limit and lifts nothing.
	capped := NewSuppressions()
	withdrawn := time.Now().Add(-time.Hour)
	for i := 0; i <= nilda.MaxLiftsPerDay; i++ {
		capped.Unsubscribe(fmt.Sprintf("p%d@example.com", i), withdrawn)
	}
	lifter, _, srv3 := capped.Core("mailer", nilda.CapMarketingSuppressions)
	defer srv3.Close()
	for i := 0; i < nilda.MaxLiftsPerDay; i++ {
		if r, err := lifter.LiftMarketingSuppression(ctx, fmt.Sprintf("p%d@example.com", i), time.Now()); err != nil || !r.Lifted {
			t.Fatalf("lift %d within the allowance: %+v %v", i, r, err)
		}
	}
	last := fmt.Sprintf("p%d@example.com", nilda.MaxLiftsPerDay)
	_, err = lifter.LiftMarketingSuppression(ctx, last, time.Now())
	var limited *nilda.APIError
	if !errors.As(err, &limited) || limited.Status != 429 || limited.Code != nilda.SuppressionLiftLimitCode {
		t.Fatalf("a lift past the allowance: %v", err)
	}
	if capped.LiftedBy(last) != "" {
		t.Fatal("a refused lift lifted")
	}

	// Without the grant Core refuses.
	ungranted, _, srv2 := list.Core("mailer")
	defer srv2.Close()
	_, err = ungranted.MarketingSuppressions(ctx, "", 0)
	var apiErr *nilda.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 403 {
		t.Fatalf("a plugin without marketing_suppressions read the list: %v", err)
	}
}
