package nilda

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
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
	// Held once the shop pins an SDK that has the method: the shop cannot answer it before it can build against it, and
	// it cannot pin a version before this one is tagged — so on a checkout where the shop is still older, this skips and
	// says so instead of failing for an order of merges nobody can change.
	// A shop that already has the file is held whatever its pin says (a branch pinned to this SDK's commit before the tag);
	// only a shop that has neither the file nor a pin at or past the release skips.
	if _, err := os.Stat(filepath.Join("..", "commerce", "shopadidentifiers.go")); err != nil {
		if pin := sdkPinOf(t, siblingSource(t, "commerce", "go.mod")); olderThan(pin, adIdentifiersSince) {
			t.Skipf("the shop pins plugin-sdk %s, older than %s, which brings ad_identifiers.get", pin, adIdentifiersSince)
		}
	}
	src := siblingSource(t, "commerce", "shopadidentifiers.go")
	for _, want := range []string{"AdIdentifiers(ctx context.Context, req nilda.AdIdentifiersRequest) (nilda.AdIdentifiersAnswer, error)",
		"AdUserDataGranted()", "nilda.HashEmailForAds("} {
		if !strings.Contains(src, want) {
			t.Errorf("the shop's shopadidentifiers.go no longer says %s", want)
		}
	}
}

// adIdentifiersSince is the release that brings ad_identifiers.get (CHANGELOG).
const adIdentifiersSince = "v0.83.0"

// sdkPinOf is the plugin-sdk version a go.mod requires.
func sdkPinOf(t *testing.T, gomod string) string {
	t.Helper()
	for _, line := range strings.Split(gomod, "\n") {
		if strings.Contains(line, "=>") {
			continue // a replace line names no requirement
		}
		if f := strings.Fields(line); len(f) >= 2 && (f[0] == "github.com/nilda-dev/plugin-sdk" || (len(f) >= 3 && f[1] == "github.com/nilda-dev/plugin-sdk")) {
			if f[0] == "require" {
				return f[2]
			}
			return f[1]
		}
	}
	t.Fatal("the go.mod requires no plugin-sdk")
	return ""
}

// olderThan says whether version a (a tag or a pseudo-version) comes before release b, both vX.Y.Z: a pseudo-version
// v0.82.1-0.… is made after v0.82.0 and before v0.82.1, so it is older than v0.83.0.
func olderThan(a, b string) bool {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(v, "v")
		v, _, _ = strings.Cut(v, "-")
		var out [3]int
		for i, p := range strings.SplitN(v, ".", 3) {
			if i < 3 {
				out[i], _ = strconv.Atoi(p)
			}
		}
		return out
	}
	pa, pb := parse(a), parse(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return strings.Contains(a, "-") // a pre-release of the same numbers comes before the release
}

func TestOlderThanReadsTagsAndPseudoVersions(t *testing.T) {
	for _, c := range []struct {
		a    string
		want bool
	}{{"v0.81.0", true}, {"v0.82.1-0.20261204003416-f88bf381d175", true}, {"v0.83.0", false}, {"v0.83.1", false}, {"v1.0.0", false},
		{"v0.83.0-rc.1", true}} {
		if got := olderThan(c.a, "v0.83.0"); got != c.want {
			t.Errorf("olderThan(%s, v0.83.0) = %v", c.a, got)
		}
	}
}
