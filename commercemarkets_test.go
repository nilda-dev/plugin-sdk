package nilda

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// marketShop sells flour at €20.00, at kr 199.00 in Sweden, and does not sell yeast there.
type marketShop struct {
	catalogueOnly
	ep CommerceEndpoints
}

func (s marketShop) Endpoints(context.Context) CommerceEndpoints { return s.ep }

func (marketShop) Products(ctx context.Context, q CommerceQuery) ([]CommerceProduct, error) {
	if q.Market != "se" {
		return []CommerceProduct{{ID: "flour", Title: "Flour", Price: "€20.00"}, {ID: "yeast", Title: "Yeast", Price: "€2.00"}}, nil
	}
	if m, ok := CommerceMarketOf(ctx); !ok || m != "se" {
		return nil, fmt.Errorf("the query is for se and the context for %q", m)
	}
	return []CommerceProduct{{ID: "flour", Title: "Flour", Price: "kr 199.00"}}, nil
}

func (marketShop) price(ctx context.Context) string {
	if m, _ := CommerceMarketOf(ctx); m == "se" {
		return "kr 199.00"
	}
	return "€20.00"
}

func (s marketShop) Product(ctx context.Context, id string) (CommerceProduct, bool) {
	return CommerceProduct{ID: id, Title: "Flour", Price: s.price(ctx)}, true
}

func (s marketShop) ProductForContent(ctx context.Context, id string) (CommerceProduct, bool) {
	return s.Product(ctx, id)
}

func (marketShop) CountProducts(ctx context.Context, q CommerceQuery) (int, bool) {
	if m, _ := CommerceMarketOf(ctx); m == "se" && q.Market == "se" {
		return 1, true
	}
	return 2, true
}

func (s marketShop) Facets(ctx context.Context, _ CommerceQuery, _ []string) ([]CommerceFacet, error) {
	if s.price(ctx) == "kr 199.00" {
		return []CommerceFacet{{Key: "price", Kind: CommerceFacetPrice, Label: "Price", Min: 19900, Max: 19900}}, nil
	}
	return []CommerceFacet{{Key: "price", Kind: CommerceFacetPrice, Label: "Price", Min: 200, Max: 2000}}, nil
}

// EVERY HOOK THAT SHOWS A PRICE SAYS WHICH MARKET IT IS FOR, and one that says none is the main prices, as every hook was.
func TestAMarketReachesEveryCommerceHook(t *testing.T) {
	for _, c := range []struct{ hook, payload, main, sweden string }{
		{HookCommerceProducts, `{%s}`, "yeast", "kr 199.00"},
		{HookCommerceProduct, `{"id":"flour"%s}`, "€20.00", "kr 199.00"},
		{HookCommerceProductForContent, `{"content_id":"c1"%s}`, "€20.00", "kr 199.00"},
		{HookCommerceCount, `{%s}`, `{"total":2}`, `{"total":1}`},
		{HookCommerceFacets, `{"want":["price"]%s}`, `"max":2000`, `"max":19900`},
	} {
		in := func(market string) string {
			if market != "" && !strings.HasPrefix(c.payload, "{%s") {
				market = "," + market
			}
			return fmt.Sprintf(c.payload, market)
		}
		if got, err := dispatchShop(t, marketShop{}, c.hook, in(`"market":"se"`)); err != nil || !strings.Contains(got, c.sweden) || strings.Contains(got, "yeast") {
			t.Errorf("%s for Sweden: %s %v", c.hook, got, err)
		}
		// A key Core never sends is no market.
		for _, none := range []string{"", `"market":""`, `"market":"SE; drop"`} {
			if c.hook == HookCommerceProducts && none == `"market":"SE; drop"` {
				continue
			}
			if got, err := dispatchShop(t, marketShop{}, c.hook, in(none)); err != nil || !strings.Contains(got, c.main) {
				t.Errorf("%s with %q: %s %v", c.hook, none, got, err)
			}
		}
	}
	b, _ := json.Marshal(CommerceQuery{})
	if strings.Contains(string(b), "market") {
		t.Errorf("a query for the main prices names a market: %s", b)
	}
	if b, _ := json.Marshal(CommerceEndpoints{}); string(b) != "{}" {
		t.Errorf("a shop with no market says something new: %s", b)
	}
}

// Markets Core could not offer or keep apart are refused in the shop's own process, with the reason.
func TestAShopsMarketsAreChecked(t *testing.T) {
	good := func() CommerceEndpoints {
		return CommerceEndpoints{Market: "/shop/market", MainCurrency: "EUR", Markets: []CommerceMarket{
			{Key: "se", Name: "Sverige", Currency: "SEK"}, {Key: "ch-1", Name: "Schweiz", Currency: "CHF"},
		}}
	}
	if got, err := dispatchShop(t, marketShop{ep: good()}, HookCommerceEndpoints, `{}`); err != nil ||
		got != `{"markets":[{"key":"se","name":"Sverige","currency":"SEK"},{"key":"ch-1","name":"Schweiz","currency":"CHF"}],"main_currency":"EUR","market":"/shop/market"}` {
		t.Fatalf("two markets: %s %v", got, err)
	}
	for say, change := range map[string]func(*CommerceEndpoints){
		"not 1 to 64 lowercase":     func(e *CommerceEndpoints) { e.Markets[0].Key = "SE" },
		"named twice":               func(e *CommerceEndpoints) { e.Markets[1].Key = "se" },
		"its name is not one line":  func(e *CommerceEndpoints) { e.Markets[0].Name = "Sve\nrige" },
		`"kr" is not a currency`:    func(e *CommerceEndpoints) { e.Markets[0].Currency = "kr" },
		"Market, where a visitor":   func(e *CommerceEndpoints) { e.Market = "" },
		`main_currency "" is not a`: func(e *CommerceEndpoints) { e.MainCurrency = "" },
		"at most 250":               func(e *CommerceEndpoints) { e.Markets = make([]CommerceMarket, MaxCommerceMarkets+1) },
	} {
		ep := good()
		change(&ep)
		if _, err := dispatchShop(t, marketShop{ep: ep}, HookCommerceEndpoints, `{}`); err == nil || !strings.Contains(err.Error(), say) {
			t.Errorf("wanted a refusal saying %q, got %v", say, err)
		}
	}
	if ValidCommerceMarketKey("") || ValidCommerceMarketKey(CommerceMarketMain) || ValidCommerceMarketKey(strings.Repeat("a", MaxCommerceMarketKey+1)) || !ValidCommerceMarketKey(strings.Repeat("a", MaxCommerceMarketKey)) {
		t.Error("a key's length is not held")
	}
}

// Some buyers have their own prices: said when it is so, and nothing on the wire when it is not, so a shop that never heard of it
// answers what it did.
func TestAShopSaysThatSomeBuyersHaveTheirOwnPrices(t *testing.T) {
	for _, own := range []bool{false, true} {
		raw, err := json.Marshal(CommerceEndpoints{Cart: "/cart", MemberPrices: own})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(raw), `"member_prices":true`); got != own || strings.Contains(string(raw), "member_prices") != own {
			t.Errorf("MemberPrices %v: %s", own, raw)
		}
		if err := (CommerceEndpoints{MemberPrices: own}).ValidateMarkets(); err != nil {
			t.Errorf("a shop without markets, own prices %v: %v", own, err)
		}
	}
}
