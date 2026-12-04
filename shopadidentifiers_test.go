package nilda

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Each network's own rule, in one place, so the shop that hashes and the plugin that sends agree: trimmed and lower
// case for every network; for Google, a gmail.com or googlemail.com name also loses its dots and its +tag (Google Ads
// API, enhanced conversions for web: "Normalize and hash user-provided data").
func TestAnEmailIsHashedByItsNetworksRule(t *testing.T) {
	cases := []struct{ email, scheme, want string }{
		{" Jane.Doe+shop@GMail.com ", AdEmailGoogle, sha("janedoe@gmail.com")},
		{"Jane.Doe+shop@googlemail.com", AdEmailGoogle, sha("janedoe@googlemail.com")},
		{"Jane.Doe+shop@Example.com", AdEmailGoogle, sha("jane.doe+shop@example.com")},
		{" Jane.Doe+shop@GMail.com ", AdEmailSHA256, sha("jane.doe+shop@gmail.com")},
	}
	for _, c := range cases {
		got, err := HashEmailForAds(c.email, c.scheme)
		if err != nil || got != c.want {
			t.Errorf("%q by %s = %q %v, want %q", c.email, c.scheme, got, err, c.want)
		}
	}
	for _, bad := range [][2]string{{"", AdEmailGoogle}, {"no-at-sign", AdEmailGoogle}, {"a@b.c", "md5"}} {
		if _, err := HashEmailForAds(bad[0], bad[1]); err == nil {
			t.Errorf("%q by %q was hashed", bad[0], bad[1])
		}
	}
}

// The answer carries a hash only when it says allowed, and only a hash: a plain address, or a hash beside a "no", is
// refused before it leaves the shop.
func TestAnAdIdentifiersAnswerCarriesAHashOnlyWhenAllowed(t *testing.T) {
	ok := AdIdentifiersAnswer{Found: true, Allowed: true, HashedEmail: sha("a@b.c")}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a hash with consent was refused: %v", err)
	}
	for name, a := range map[string]AdIdentifiersAnswer{
		"a hash without consent": {Found: true, HashedEmail: sha("a@b.c")},
		"the address itself":     {Found: true, Allowed: true, HashedEmail: "a@b.c"},
		"upper-case hex":         {Found: true, Allowed: true, HashedEmail: strings.ToUpper(sha("a@b.c"))},
		"allowed for no order":   {Allowed: true, HashedEmail: sha("a@b.c")},
		"allowed with no hash":   {Found: true, Allowed: true},
	} {
		if a.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, r := range []AdIdentifiersRequest{{Scheme: AdEmailGoogle}, {OrderID: "o1", Scheme: "md5"}, {OrderID: "o1"}} {
		if r.Validate() == nil {
			t.Errorf("%+v accepted", r)
		}
	}
}

type fakeAdShop struct{ answer AdIdentifiersAnswer }

func (f fakeAdShop) ShopEvents(context.Context, ShopEventsRequest) (ShopEventsAnswer, error) {
	return ShopEventsAnswer{}, nil
}
func (f fakeAdShop) AdIdentifiers(context.Context, AdIdentifiersRequest) (AdIdentifiersAnswer, error) {
	return f.answer, nil
}

// The shop answers the method through AdIdentifiersMethods, every request and answer checked; Serve finds a shop that
// implements it by itself, beside the events read.
func TestTheShopAnswersAdIdentifiersThroughTheSDK(t *testing.T) {
	m := AdIdentifiersMethods(fakeAdShop{AdIdentifiersAnswer{Found: true, Allowed: true, HashedEmail: sha("a@b.c")}})
	if len(m) != 1 || m[0].Contract != ContractShopEvents || m[0].Method != ShopAdIdentifiersGet {
		t.Fatalf("methods %+v", m)
	}
	out, err := m[0].Handle(context.Background(), json.RawMessage(`{"order_id":"o1","scheme":"google"}`))
	if err != nil || !out.(AdIdentifiersAnswer).Allowed {
		t.Fatalf("answered %+v %v", out, err)
	}
	if _, err := m[0].Handle(context.Background(), json.RawMessage(`{"order_id":"o1","scheme":"md5"}`)); err == nil {
		t.Error("a request the contract refuses reached the shop")
	}
	leaky := AdIdentifiersMethods(fakeAdShop{AdIdentifiersAnswer{Found: true, HashedEmail: sha("a@b.c")}})
	if _, err := leaky[0].Handle(context.Background(), json.RawMessage(`{"order_id":"o1","scheme":"google"}`)); err == nil {
		t.Error("a hash without consent left the shop")
	}
	sp := serviceProviderOf(fakeAdShopHandler{fakeAdShop{}})
	if sp == nil {
		t.Fatal("Serve does not find a shop that answers ad identifiers")
	}
	found := map[string]bool{}
	for _, sm := range sp.ServiceMethods() {
		found[sm.Method] = true
	}
	if !found[ShopEventsRead] || !found[ShopAdIdentifiersGet] {
		t.Fatalf("Serve answers %v", found)
	}
}

type fakeAdShopHandler struct{ fakeAdShop }

func (fakeAdShopHandler) Init(context.Context, *Core) (InitResult, error) { return InitResult{}, nil }
func (fakeAdShopHandler) HandleHook(context.Context, string, []byte) ([]byte, error) {
	return nil, nil
}
func (fakeAdShopHandler) HandleEvent(context.Context, string, []byte) error { return nil }

// The method is part of door D1's contract, a read with no assistant door, and the shop's source answers it — held to
// the shop beside plugin-sdk (skipped when it is not there).
func TestTheAdIdentifiersMethodIsDoorD1s(t *testing.T) {
	c, ok := ContractNamed(ContractShopEvents)
	if !ok {
		t.Fatal("shop.events/v1 is not published")
	}
	var m *ContractMethod
	for i := range c.Methods {
		if c.Methods[i].Name == ShopAdIdentifiersGet {
			m = &c.Methods[i]
		}
	}
	if m == nil || m.Agent != "none" || m.Write != nil || m.Fallback != "block" {
		t.Fatalf("the method is %+v", m)
	}
	src := siblingSource(t, "commerce", "shopadidentifiers.go")
	for _, want := range []string{"AdIdentifiers(ctx context.Context, req nilda.AdIdentifiersRequest) (nilda.AdIdentifiersAnswer, error)",
		"AdUserDataGranted()", "nilda.HashEmailForAds("} {
		if !strings.Contains(src, want) {
			t.Errorf("the shop's shopadidentifiers.go no longer says %s", want)
		}
	}
}
