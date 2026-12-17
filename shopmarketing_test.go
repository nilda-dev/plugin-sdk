package nilda

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The shipped contract parses, is experimental, keeps every method from the assistant with a reason, and its one write
// is FINAL: a withdrawal of consent has no undo.
func TestTheMarketingContractIsShippedAndItsWithdrawalIsFinal(t *testing.T) {
	c, ok := ContractNamed(ContractShopMarketing)
	if !ok {
		t.Fatal("shop.marketing/v1 is not shipped")
	}
	if !c.Experimental() {
		t.Fatal("a new door ships experimental (WRITE_COMMANDS.md §5)")
	}
	for _, name := range []string{MarketingContactsList, MarketingContactResolve, MarketingConsentWithdraw, MarketingOrderContact} {
		m, ok := c.Method(name)
		if !ok || m.Agent != "none" || m.AgentReason == "" {
			t.Fatalf("%s: %+v", name, m)
		}
	}
	w, _ := c.Method(MarketingConsentWithdraw)
	if w.Write == nil || w.Write.Final == "" || w.Write.Undo != "" || w.Write.Record != MarketingConsentRecord ||
		w.Write.Emits != EventMarketingConsentChanged {
		t.Fatalf("consent.withdraw's write: %+v", w.Write)
	}
	for _, name := range []string{MarketingContactsList, MarketingContactResolve, MarketingOrderContact} {
		if m, _ := c.Method(name); m.Write != nil {
			t.Fatalf("%s is a read and writes nothing", name)
		}
	}
}

// A write names an undo or says in final why it has none — never both, never neither.
func TestAWriteIsTakenBackOrFinalNeverBoth(t *testing.T) {
	base := func(write string) string {
		return `{"name":"test.final/v1","description":"x","methods":[{"name":"thing.set","answered_by":"provider","description":"x",
"retry_class":"answer","fallback":"block","idempotent":true,"agent":"none","agent_reason":"x",
"input":{"type":"object"},"output":{"type":"object","required":["record_id","already"]},"write":` + write + `}]}`
	}
	if _, err := ParseContract([]byte(base(`{"record":"thing","final":"the person's own act","emits":"x.thing_set"}`))); err != nil {
		t.Fatalf("a final write was refused: %v", err)
	}
	if _, err := ParseContract([]byte(base(`{"record":"thing","emits":"x.thing_set"}`))); err == nil ||
		!strings.Contains(err.Error(), "final") {
		t.Fatalf("a write with neither undo nor final passed: %v", err)
	}
	if _, err := ParseContract([]byte(base(`{"record":"thing","final":"x","undo":"thing.set","emits":"x.thing_set"}`))); err == nil {
		t.Fatal("a write both final and taken back passed")
	}
	if _, err := ParseContract([]byte(base(`{"record":"thing","final":" two\nlines","emits":"x.thing_set"}`))); err == nil {
		t.Fatal("a final that is not one line passed")
	}
}

// Each shape refuses what the contract does not allow.
func TestTheMarketingShapesAreHeldToTheirRules(t *testing.T) {
	now := time.Now().UTC()
	sub := MarketingContact{Email: "a@example.com", State: MarketingSubscribed, ChangedAt: now, Sequence: 1, ConsentedAt: &now,
		Source: "checkout"}
	if err := sub.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]MarketingContact{
		"subscribed without its moment": {Email: "a@example.com", State: MarketingSubscribed, ChangedAt: now, Sequence: 1, Source: "x"},
		"no sequence":                   {Email: "a@example.com", State: MarketingPending, ChangedAt: now, Source: "x"},
		"not an address":                {Email: "a example.com", State: MarketingPending, ChangedAt: now, Sequence: 1, Source: "x"},
		"unknown state":                 {Email: "a@example.com", State: "maybe", ChangedAt: now, Sequence: 1, Source: "x"},
		"withdrawn yet subscribed": {Email: "a@example.com", State: MarketingSubscribed, ChangedAt: now, Sequence: 1,
			ConsentedAt: &now, WithdrawnAt: &now, Source: "x"},
		"no source": {Email: "a@example.com", State: MarketingPending, ChangedAt: now, Sequence: 1},
	} {
		if bad.Validate() == nil {
			t.Errorf("%s passed", name)
		}
	}
	out := MarketingContactsAnswer{Contacts: []MarketingContact{sub, sub}}
	if out.Validate() == nil {
		t.Error("a page with one change twice passed")
	}
	for name, a := range map[string]MarketingWithdrawAnswer{
		"neither":               {},
		"refused and written":   {WriteAnswer: WriteAnswer{RecordID: "r"}, Refused: MarketingUnknownContact},
		"unknown refusal":       {Refused: "nope"},
		"changed to subscribed": {WriteAnswer: WriteAnswer{RecordID: "r"}, Changed: true, State: MarketingSubscribed},
	} {
		if a.Validate() == nil {
			t.Errorf("withdraw answer %s passed", name)
		}
	}
	if (MarketingOrderContactAnswer{Email: "a@example.com", Refused: MarketingNoConsent}).Validate() == nil {
		t.Error("a refused order.contact carried an address")
	}
	future := now.Add(time.Hour)
	if (MarketingWithdrawRequest{Email: "a@example.com", Reason: WithdrawProviderUnsubscribe, Provider: "brevo", At: &future}).Validate() == nil {
		t.Error("a withdrawal in the future passed")
	}
	if (MarketingWithdrawRequest{Email: "a@example.com", Reason: "bored", Provider: "brevo"}).Validate() == nil {
		t.Error("an unknown reason passed")
	}
	if _, err := DecodeMarketingConsentChanged([]byte(`{"contact":"abc","state":"subscribed","source":"checkout","sequence":3}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeMarketingConsentChanged([]byte(`{"contact":"","state":"subscribed"}`)); err == nil {
		t.Error("an event with no contact decoded")
	}
}

// The browser fields ride only an allowed answer, unhashed and in their own shapes.
func TestTheBrowserRidesOnlyAnAllowedAnswer(t *testing.T) {
	hash, _ := HashEmailForAds("a@example.com", AdEmailSHA256)
	ok := AdIdentifiersAnswer{Found: true, Allowed: true, HashedEmail: hash, ClientUserAgent: "Mozilla/5.0 (X11; Linux x86_64)",
		ClientIPAddress: "2001:db8::1", EventSourceURL: "https://shop.example/shop/checkout", FBP: "fb.1.1700000000000.123456789",
		FBC: "fb.1.1700000000000.IwAR2_x-y", TTP: "abc_DEF-1", TTClid: "E.C.P.v2", Epik: "dj0yJnU9"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	late := AdIdentifiersAnswer{Found: true, Allowed: true, HashExpired: true, ClientUserAgent: "Mozilla/5.0"}
	if err := late.Validate(); err != nil {
		t.Fatalf("past the hash's window the browser still rides an allowed answer: %v", err)
	}
	for name, bad := range map[string]AdIdentifiersAnswer{
		"expired with a hash":     {Found: true, Allowed: true, HashedEmail: hash, HashExpired: true},
		"allowed with neither":    {Found: true, Allowed: true},
		"expired without consent": {Found: true, HashExpired: true},
	} {
		if bad.Validate() == nil {
			t.Errorf("%s passed", name)
		}
	}
	raw, _ := json.Marshal(AdIdentifiersAnswer{Found: true})
	if strings.Contains(string(raw), "client_") {
		t.Fatalf("an empty browser field was sent: %s", raw)
	}
	for name, mutate := range map[string]func(*AdIdentifiersAnswer){
		"without consent":     func(a *AdIdentifiersAnswer) { a.Allowed, a.HashedEmail = false, "" },
		"a query":             func(a *AdIdentifiersAnswer) { a.EventSourceURL += "?email=a@example.com" },
		"a fragment":          func(a *AdIdentifiersAnswer) { a.EventSourceURL += "#x" },
		"credentials":         func(a *AdIdentifiersAnswer) { a.EventSourceURL = "https://u:p@shop.example/x" },
		"a relative page":     func(a *AdIdentifiersAnswer) { a.EventSourceURL = "/shop/checkout" },
		"not an IP":           func(a *AdIdentifiersAnswer) { a.ClientIPAddress = "10.0.0.1, 10.0.0.2" },
		"a non-canonical IP":  func(a *AdIdentifiersAnswer) { a.ClientIPAddress = "2001:DB8::1" },
		"a two-line agent":    func(a *AdIdentifiersAnswer) { a.ClientUserAgent = "a\nb" },
		"a cookie with a ';'": func(a *AdIdentifiersAnswer) { a.FBP = "fb.1;x=y" },
	} {
		a := ok
		mutate(&a)
		if a.Validate() == nil {
			t.Errorf("%s passed", name)
		}
	}
}

// marketingSince is the release that brings shop.marketing/v1 and the browser fields (CHANGELOG).
const marketingSince = "v0.90.0"

// THE SHOP IS HELD TO THE DOOR when it is checked out beside the SDK: it declares the contract, answers all four methods
// through its MarketingProvider, emits the consent event with its sequence, captures the browser fields only with the
// consent, and declares what it keeps in its processing. Skipped, saying so, while the shop pins an older SDK and has no
// file of the door yet.
func TestTheShopProvidesTheMarketingDoor(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "commerce", "shopmarketing.go")); err != nil {
		if pin := sdkPinOf(t, siblingSource(t, "commerce", "go.mod")); olderThan(pin, marketingSince) {
			t.Skipf("the shop pins plugin-sdk %s, older than %s, which brings shop.marketing/v1", pin, marketingSince)
		}
	}
	src := siblingSource(t, "commerce", "shopmarketing.go")
	for _, want := range []string{
		"MarketingContacts(ctx context.Context, req nilda.MarketingContactsRequest) (nilda.MarketingContactsAnswer, error)",
		"ResolveMarketingContact(ctx context.Context, req nilda.MarketingResolveRequest) (nilda.MarketingResolveAnswer, error)",
		"WithdrawMarketingConsent(ctx context.Context, req nilda.MarketingWithdrawRequest) (nilda.MarketingWithdrawAnswer, error)",
		"MarketingOrderContact(ctx context.Context, req nilda.MarketingOrderContactRequest) (nilda.MarketingOrderContactAnswer, error)",
		"SuppressMarketing(", "MarketingSuppressions(",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the shop's shopmarketing.go no longer says %s", want)
		}
	}
	manifest := siblingSource(t, "commerce", "plugin.json")
	for _, want := range []string{`"` + ContractShopMarketing + `"`, `"` + CapMarketingSuppressions + `"`} {
		if !strings.Contains(manifest, want) {
			t.Errorf("the shop's plugin.json does not name %s", want)
		}
	}
	if !strings.Contains(siblingSource(t, "commerce", "plugin.go"), "nilda.EventEmailSuppressed") {
		t.Error("the shop does not subscribe to Core's email.suppressed: an unsubscribe by Core's link would wait for its schedule")
	}
	browser := siblingSource(t, "commerce", "adbrowser.go")
	for _, want := range []string{"AdUserDataGranted()", "AdStorageGranted()", "nilda.ValidateAdBrowser(", "nilda.AdBrowserKept"} {
		if !strings.Contains(browser, want) {
			t.Errorf("the shop's adbrowser.go no longer says %s", want)
		}
	}
}
