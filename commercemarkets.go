package nilda

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A SHOP THAT SELLS IN MORE THAN ONE MARKET (v0.98.0, EXPERIMENTAL): a market is a group of countries with prices, a
// currency and an assortment of its own. The shop names its markets on CommerceEndpoints.Markets; a visitor chooses one, in
// Core's market widget or on the shop's own pages, and Core then draws every page for it (CommerceQuery.Market). Nobody is
// put in a market they did not choose: Regulation (EU) 2018/302 lets no shop send a visitor to another version without
// their consent, so the shop may suggest one (CommerceMarketAnswer.Suggested) and no more.

// CommerceMarketCookie is the cookie that says which market a visitor chose: its CommerceMarket.Key, or CommerceMarketMain
// for the main prices, and nothing else. Your CommerceEndpoints.Market sets it, with Path=/, SameSite=Lax and HttpOnly, only
// when the visitor chooses. Core reads it, and takes a key you do not name for no choice.
const CommerceMarketCookie = "nilda_market"

// CommerceMarketMain is the cookie of a visitor who chose the main prices: they are offered no other market. No market has it
// for its key.
const CommerceMarketMain = "main"

const (
	// MaxCommerceMarkets bounds CommerceEndpoints.Markets: there are fewer than 250 countries, and one is in one market.
	MaxCommerceMarkets = 250
	// MaxCommerceMarketKey bounds a market's key: it becomes part of Core's cache keys.
	MaxCommerceMarketKey = 64
	// MaxCommerceMarketName bounds a market's name, in characters.
	MaxCommerceMarketName = 80
)

// CommerceMarket is one market a visitor may choose.
type CommerceMarket struct {
	// Key is yours and stable: 1 to MaxCommerceMarketKey lowercase letters, digits and hyphens, never CommerceMarketMain.
	Key string `json:"key"`
	// Name is what the visitor reads ("Sweden"), one plain line.
	Name string `json:"name"`
	// Currency is the ISO 4217 code its prices are in, shown beside the name.
	Currency string `json:"currency"`
}

// CommerceMarketAnswer is what CommerceEndpoints.Market answers to a GET, for the one visitor who asks.
type CommerceMarketAnswer struct {
	// Current is the key of the market the visitor chose, "" for the main prices.
	Current string `json:"current"`
	// Suggested is the market of the country the visitor seems to be in (VisitorCountry), when they chose none and there is
	// one; "" otherwise. It is offered beside the page, never chosen for them.
	Suggested string `json:"suggested,omitempty"`
}

// ValidCommerceMarketKey says whether a market's key is one Core keeps; CommerceMarketMain is none.
func ValidCommerceMarketKey(k string) bool {
	return k != "" && k != CommerceMarketMain && len(k) <= MaxCommerceMarketKey && strings.Trim(k, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// Validate refuses a market Core could not draw or keep apart.
func (m CommerceMarket) Validate() error {
	switch {
	case !ValidCommerceMarketKey(m.Key):
		return fmt.Errorf("market key %q is not 1 to %d lowercase letters, digits and hyphens, or is %q", m.Key, MaxCommerceMarketKey, CommerceMarketMain)
	case strings.TrimSpace(m.Name) == "" || utf8.RuneCountInString(m.Name) > MaxCommerceMarketName || strings.ContainsFunc(m.Name, unicode.IsControl):
		return fmt.Errorf("market %s: its name is not one line of 1 to %d characters", m.Key, MaxCommerceMarketName)
	case !currencyCode(m.Currency):
		return fmt.Errorf("market %s: %q is not a currency code", m.Key, m.Currency)
	}
	return nil
}

// currencyCode is an ISO 4217 code of a currency there is, in capitals.
func currencyCode(c string) bool {
	_, known := MinorUnits(c)
	return known && c == strings.ToUpper(strings.TrimSpace(c))
}

// ValidateMarkets refuses endpoints whose markets Core would not use: two of one key, more than MaxCommerceMarkets, or
// markets with no endpoint to choose one at or no currency to go back to.
func (e CommerceEndpoints) ValidateMarkets() error {
	if len(e.Markets) == 0 {
		return nil
	}
	if len(e.Markets) > MaxCommerceMarkets {
		return fmt.Errorf("%d markets; at most %d", len(e.Markets), MaxCommerceMarkets)
	}
	if e.Market == "" {
		return fmt.Errorf("markets are named and Market, where a visitor chooses one, is not")
	}
	if !currencyCode(e.MainCurrency) {
		return fmt.Errorf("markets are named and main_currency %q is not a currency code", e.MainCurrency)
	}
	seen := map[string]bool{}
	for _, m := range e.Markets {
		if err := m.Validate(); err != nil {
			return err
		}
		if seen[m.Key] {
			return fmt.Errorf("market %s is named twice", m.Key)
		}
		seen[m.Key] = true
	}
	return nil
}

// commerceMarketKey carries the page's market to Product and ProductForContent, as commerceViewerKey carries the viewer.
type commerceMarketKey struct{}

// CommerceMarketOf is the key of the market the page this commerce hook is drawn for is in (CommerceQuery.Market), or false
// for the main prices.
func CommerceMarketOf(ctx context.Context) (string, bool) {
	k, ok := ctx.Value(commerceMarketKey{}).(string)
	return k, ok
}

// withCommerceMarket puts a payload's market in the context; one with no valid key is none.
func withCommerceMarket(ctx context.Context, k string) context.Context {
	if !ValidCommerceMarketKey(k) {
		return ctx
	}
	return context.WithValue(ctx, commerceMarketKey{}, k)
}
