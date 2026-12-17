package nildatest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// OptionsShop is the shop's side of shop.options/v1 (docs/SHOP_OPTIONS.md, door D3), in memory, holding the rules the
// shop holds — so an options plugin tests against the shop it will meet:
//
//   - options.set replaces the CALLER's groups on one product (named by its own or a variant's SKU) and leaves every
//     other plugin's alone; a key is required and answers its first write for as long as the record lives; the caller
//     is Core's word; a refusal is the answer (no_product, no_variant, wrong_currency, not_for_kind);
//
//   - options.undo brings back the groups a set replaced, by its writer only, once, never past a later set of the
//     same product (replaced);
//
//   - a line is priced by ProductOptions.Pick — the browser's choices, never a price — at the variant's price plus the
//     picks, or at the buyer's amount for an item whose amount is the buyer's (ChosenAmount.Check);
//
//   - an order line keeps a copy of the picks as they were (PlaceLine), whatever the plugin writes afterwards.
//
//     desk := nildatest.NewServices()
//     shop := nildatest.NewOptionsShop(desk, "EUR")
//     defer shop.Close()
//     shop.AddProduct("PIZZA", 900, "PIZZA-S", "PIZZA-L")
//     core, _, srv := desk.Core("pizza", nilda.ContractShopOptions)
//     answer, err := core.API().Services().SetProductOptions(ctx, "options-PIZZA-1", nilda.OptionsSetRequest{…})
type OptionsShop struct {
	mu       sync.Mutex
	srv      interface{ Close() }
	currency string
	// net: the shop's prices are entered without VAT (SetPricesIncludeTax(false)); the default includes it.
	net      bool
	products map[string]*optProduct // by product SKU, upper case
	owner    map[string]string      // variant SKU (upper) → product SKU (upper)
	writes   map[string]nilda.OptionsWriteAnswer
	records  map[string]*optRecord
	nRecords int
	events   []ShopEvent
}

type optProduct struct {
	sku      string
	variants []string
	price    map[string]int64 // variant SKU (upper) → its price
	kind     string           // "" or "gift_card"
	amount   map[string]nilda.ChosenAmount
	groups   map[string][]nilda.OptionGroup // plugin → its groups, in its order
	order    []string                       // plugins in the order they first wrote
	standing map[string]string              // plugin → the record that set its groups as they stand
}

type optRecord struct {
	caller, product string
	prev            []nilda.OptionGroup // what the write replaced
	prevRecord      string
	undone          bool
}

// NewOptionsShop installs the shop on desk as the provider of shop.options/v1, selling in currency.
func NewOptionsShop(desk *Services, currency string) *OptionsShop {
	_, _, srv := desk.Core(AttributeShopKey)
	s := &OptionsShop{srv: srv, currency: currency, products: map[string]*optProduct{}, owner: map[string]string{},
		writes: map[string]nilda.OptionsWriteAnswer{}, records: map[string]*optRecord{}}
	desk.Provider(AttributeShopKey, s)
	return s
}

// SetPricesIncludeTax says how the shop's prices are entered, as options.get answers it (default: with VAT in them).
func (s *OptionsShop) SetPricesIncludeTax(include bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.net = !include
}

// Close stops the shop's connection to the desk.
func (s *OptionsShop) Close() { s.srv.Close() }

// AddProduct puts a product on sale at priceMinor, with its variants (none: the product's own SKU is its one variant).
func (s *OptionsShop) AddProduct(sku string, priceMinor int64, variants ...string) {
	s.add(sku, "", priceMinor, variants)
}

// AddGiftCard puts a gift card on sale: it takes no options.
func (s *OptionsShop) AddGiftCard(sku string, priceMinor int64) {
	s.add(sku, "gift_card", priceMinor, nil)
}

func (s *OptionsShop) add(sku, kind string, price int64, variants []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(variants) == 0 {
		variants = []string{sku}
	}
	p := &optProduct{sku: sku, variants: variants, price: map[string]int64{}, kind: kind, amount: map[string]nilda.ChosenAmount{},
		groups: map[string][]nilda.OptionGroup{}, standing: map[string]string{}}
	s.products[strings.ToUpper(sku)] = p
	s.owner[strings.ToUpper(sku)] = strings.ToUpper(sku)
	for _, v := range variants {
		p.price[strings.ToUpper(v)] = price
		s.owner[strings.ToUpper(v)] = strings.ToUpper(sku)
	}
}

// SetChosenAmount makes the variant's amount the buyer's (the owner's product form, in the real shop).
func (s *OptionsShop) SetChosenAmount(variant string, a nilda.ChosenAmount) error {
	if err := a.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.products[s.owner[strings.ToUpper(variant)]]
	if p == nil {
		return fmt.Errorf("nildatest: no variant %s", variant)
	}
	p.amount[strings.ToUpper(variant)] = a
	return nil
}

// Events returns every event the shop emitted, oldest first.
func (s *OptionsShop) Events() []ShopEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ShopEvent(nil), s.events...)
}

// ServiceMethods answers shop.options/v1, each request checked by the SDK first.
func (s *OptionsShop) ServiceMethods() []nilda.ServiceMethod { return nilda.OptionsMethods(s) }

// productOf is the product a product's or a variant's SKU names.
func (s *OptionsShop) productOf(sku string) *optProduct {
	return s.products[s.owner[strings.ToUpper(sku)]]
}

// optionsOf is every group on p as the shop keeps it, plugin by plugin in the order they first wrote.
func (p *optProduct) optionsOf() nilda.ProductOptions {
	var out nilda.ProductOptions
	for _, plugin := range p.order {
		for _, g := range p.groups[plugin] {
			out = append(out, nilda.ProductOptionGroup{Plugin: plugin, OptionGroup: g})
		}
	}
	return out
}

func refuseOptions(code, problem string) (nilda.OptionsWriteAnswer, error) {
	return nilda.OptionsWriteAnswer{Refused: code, Problem: problem}, nil
}

// SetOptions answers options.set.
func (s *OptionsShop) SetOptions(ctx context.Context, req nilda.OptionsSetRequest) (nilda.OptionsWriteAnswer, error) {
	who, key, err := caller(ctx)
	if err != nil {
		return nilda.OptionsWriteAnswer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := who + "|" + nilda.OptionsSet + "|" + key
	if a, ok := s.writes[slot]; ok {
		a.Already = true
		return a, nil
	}
	p := s.productOf(req.SKU)
	switch {
	case p == nil:
		return refuseOptions(nilda.OptionsNoProduct, "")
	case !strings.EqualFold(req.Currency, s.currency):
		return refuseOptions(nilda.OptionsWrongCurrency, "the shop sells in "+s.currency)
	case p.kind == "gift_card" && len(req.Groups) > 0:
		// [] is never refused for the product's kind: a plugin winding down takes its groups off whatever it became.
		return refuseOptions(nilda.OptionsNotForKind, "a gift card is sold as money")
	}
	for _, g := range req.Groups {
		for _, v := range g.SKUs {
			if !slices.ContainsFunc(p.variants, func(x string) bool { return strings.EqualFold(x, v) }) {
				return refuseOptions(nilda.OptionsNoVariant, v+" is not a variant of "+p.sku)
			}
		}
	}
	s.nRecords++
	id := fmt.Sprintf("opt_%d", s.nRecords)
	s.records[id] = &optRecord{caller: who, product: strings.ToUpper(p.sku), prev: p.groups[who], prevRecord: p.standing[who]}
	if _, wrote := p.groups[who]; !wrote {
		p.order = append(p.order, who)
	}
	p.groups[who] = slices.Clone(req.Groups)
	p.standing[who] = id
	a := nilda.OptionsWriteAnswer{WriteAnswer: nilda.WriteAnswer{RecordID: id}, ProductSKU: p.sku}
	s.writes[slot] = a
	s.events = append(s.events, ShopEvent{Type: nilda.EventProductOptionsSet, Data: map[string]any{"record_id": id,
		"plugin": who, "product_sku": p.sku, "groups": len(req.Groups)}})
	return a, nil
}

// UndoOptions answers options.undo.
func (s *OptionsShop) UndoOptions(ctx context.Context, req nilda.UndoInput) (nilda.OptionsWriteAnswer, error) {
	who, key, err := caller(ctx)
	if err != nil {
		return nilda.OptionsWriteAnswer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := who + "|" + nilda.OptionsUndo + "|" + key
	if a, ok := s.writes[slot]; ok {
		a.Already = true
		return a, nil
	}
	r := s.records[req.RecordID]
	switch {
	case r == nil || r.caller != who:
		return refuseOptions(nilda.OptionsUnknownWrite, "")
	case r.undone:
		return refuseOptions(nilda.OptionsUndoneAlready, "")
	}
	p := s.products[r.product]
	if p.standing[who] != req.RecordID {
		return refuseOptions(nilda.OptionsReplaced, "a later options.set of this product stands: take that one back first")
	}
	r.undone = true
	p.groups[who] = r.prev
	p.standing[who] = r.prevRecord
	a := nilda.OptionsWriteAnswer{WriteAnswer: nilda.WriteAnswer{RecordID: req.RecordID}, ProductSKU: p.sku}
	s.writes[slot] = a
	s.events = append(s.events, ShopEvent{Type: nilda.EventProductOptionsUndone, Data: map[string]any{"record_id": req.RecordID,
		"plugin": who, "product_sku": p.sku}})
	return a, nil
}

// ProductOptionsOf answers options.get: the caller's own groups.
func (s *OptionsShop) ProductOptionsOf(ctx context.Context, req nilda.OptionsGetRequest) (nilda.OptionsGetAnswer, error) {
	who := nilda.CallOf(ctx).Caller
	if who == "" {
		return nilda.OptionsGetAnswer{}, ErrAttributeNotThroughCore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.productOf(req.SKU)
	if p == nil {
		return nilda.OptionsGetAnswer{Groups: []nilda.OptionGroup{}}, nil
	}
	groups := slices.Clone(p.groups[who])
	if groups == nil {
		groups = []nilda.OptionGroup{}
	}
	return nilda.OptionsGetAnswer{Found: true, ProductSKU: p.sku, Currency: s.currency, PricesIncludeTax: !s.net, Groups: groups,
		RecordID: p.standing[who]}, nil
}

// OptionsLine is one basket line as the shop priced it: its variant, what was picked, and its unit price.
type OptionsLine struct {
	SKU          string
	Picked       nilda.PickedOptions
	ChosenAmount bool
	// UnitMinor is the line's unit price: the variant's price (or the buyer's amount) plus the picks.
	UnitMinor int64
}

// ErrChoicesNeeded: the item needs a choice (a required group, or the buyer's amount) and none was sent.
var ErrChoicesNeeded = errors.New("nildatest: the item needs a choice — " + nilda.CommerceChoicesNeededCode)

// PriceLine prices one line of variant sku with what the buyer chose, as the shop prices it every time it prices the
// basket: a pick refused is an *nilda.OptionPickError, an amount refused a *nilda.ChosenAmountError.
func (s *OptionsShop) PriceLine(sku string, choices nilda.BasketChoices) (OptionsLine, error) {
	if err := choices.Validate(); err != nil {
		return OptionsLine{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.productOf(sku)
	if p == nil {
		return OptionsLine{}, fmt.Errorf("nildatest: no item %s", sku)
	}
	v := strings.ToUpper(sku)
	if _, isVariant := p.price[v]; !isVariant {
		return OptionsLine{}, fmt.Errorf("nildatest: %s names a product with several variants: choose one", sku)
	}
	picked, err := p.optionsOf().Pick(sku, choices.Options)
	if err != nil {
		if pe := (*nilda.OptionPickError)(nil); errors.As(err, &pe) && pe.Code == nilda.OptionPickRequired && len(choices.Options) == 0 {
			return OptionsLine{}, ErrChoicesNeeded
		}
		return OptionsLine{}, err
	}
	line := OptionsLine{SKU: sku, Picked: picked, UnitMinor: p.price[v] + picked.UnitMinor}
	if a, ok := p.amount[v]; ok && a.On {
		if choices.AmountMinor == nil {
			return OptionsLine{}, ErrChoicesNeeded
		}
		if err := a.Check(*choices.AmountMinor); err != nil {
			return OptionsLine{}, err
		}
		line.ChosenAmount, line.UnitMinor = true, *choices.AmountMinor+picked.UnitMinor
	} else if choices.AmountMinor != nil {
		return OptionsLine{}, &nilda.ChosenAmountError{Code: nilda.ChosenAmountNotOn}
	}
	return line, nil
}

// OptionsShopUnderTest is a shop held to shop.options/v1 by OptionsConformance: its provider and a catalogue the cases
// use. A real shop (plugin-commerce) passes its own provider and prices a line through its own basket.
type OptionsShopUnderTest struct {
	Provider nilda.OptionsProvider
	Currency string
	// Product is a product's SKU with the two variants Variants, each at BasePriceMinor.
	Product        string
	Variants       [2]string
	BasePriceMinor int64
	// Other is a variant of another product; GiftCard a gift card's SKU ("" skips that case).
	Other, GiftCard string
	// PriceLine prices one basket line of variant sku with what the buyer chose, as the shop prices it: a refused pick or
	// amount is an error.
	PriceLine func(ctx context.Context, sku string, choices nilda.BasketChoices) (int64, error)
}

// OptionsConformance holds a shop to shop.options/v1: every write command's rule (WRITE_COMMANDS.md) and the pricing of
// the picks (SHOP_OPTIONS.md). The plugin key "pizza" and "other" are the callers.
func OptionsConformance(t *testing.T, shop OptionsShopUnderTest) {
	t.Helper()
	methods := map[string]nilda.ServiceMethod{}
	for _, m := range nilda.OptionsMethods(shop.Provider) {
		methods[m.Method] = m
	}
	call := func(plugin, key, method string, req any) (nilda.OptionsWriteAnswer, error) {
		ctx := nilda.WithCallInfo(context.Background(), nilda.CallInfo{Caller: plugin, IdempotencyKey: key, Contract: nilda.ContractShopOptions})
		raw, err := json.Marshal(req)
		if err != nil {
			return nilda.OptionsWriteAnswer{}, err
		}
		out, err := methods[method].Handle(ctx, raw)
		if err != nil {
			return nilda.OptionsWriteAnswer{}, err
		}
		a, _ := out.(nilda.OptionsWriteAnswer)
		return a, nil
	}
	get := func(plugin, sku string) nilda.OptionsGetAnswer {
		t.Helper()
		ctx := nilda.WithCallInfo(context.Background(), nilda.CallInfo{Caller: plugin, Contract: nilda.ContractShopOptions})
		raw, _ := json.Marshal(nilda.OptionsGetRequest{SKU: sku})
		out, err := methods[nilda.OptionsGet].Handle(ctx, raw)
		if err != nil {
			t.Fatalf("options.get %s: %v", sku, err)
		}
		return out.(nilda.OptionsGetAnswer)
	}
	cheese := nilda.OptionGroup{Key: "toppings", Kind: nilda.OptionKindChoice, Label: map[string]string{"en": "Toppings"}, Max: 2,
		Choices: []nilda.OptionChoice{{Value: "cheese", Label: map[string]string{"en": "Extra cheese"}, PriceMinor: 200},
			{Value: "olives", Label: map[string]string{"en": "Olives"}, PriceMinor: 150}}}
	crust := nilda.OptionGroup{Key: "crust", Kind: nilda.OptionKindChoice, Label: map[string]string{"en": "Crust"}, Min: 1, Max: 1,
		Choices: []nilda.OptionChoice{{Value: "thin", Label: map[string]string{"en": "Thin"}}, {Value: "thick", Label: map[string]string{"en": "Thick"}, PriceMinor: 100}},
		SKUs:    []string{shop.Variants[1]}}
	set := nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency, Groups: []nilda.OptionGroup{cheese}}

	// A write without a key, or not through Core, is an error, never a write.
	if _, err := call("pizza", "", nilda.OptionsSet, set); err == nil {
		t.Error("an options.set without an idempotency key was answered")
	}
	if _, err := call("", "k", nilda.OptionsSet, set); err == nil {
		t.Error("an options.set with no caller was answered")
	}
	// Refusals are answers, and keep nothing under their key.
	for name, c := range map[string]struct {
		req  nilda.OptionsSetRequest
		code string
	}{
		"unknown product": {nilda.OptionsSetRequest{SKU: "NO-SUCH-ITEM", Currency: shop.Currency, Groups: []nilda.OptionGroup{cheese}}, nilda.OptionsNoProduct},
		"another currency": {nilda.OptionsSetRequest{SKU: shop.Product, Currency: otherCurrency(shop.Currency),
			Groups: []nilda.OptionGroup{cheese}}, nilda.OptionsWrongCurrency},
		"another product's variant": {nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency,
			Groups: []nilda.OptionGroup{withSKUs(cheese, shop.Other)}}, nilda.OptionsNoVariant},
	} {
		a, err := call("pizza", "refused-"+name, nilda.OptionsSet, c.req)
		if err != nil || a.Refused != c.code || a.RecordID != "" {
			t.Errorf("%s: %+v %v, want refused %s", name, a, err, c.code)
		}
	}
	if shop.GiftCard != "" {
		if a, err := call("pizza", "gift", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.GiftCard, Currency: shop.Currency,
			Groups: []nilda.OptionGroup{cheese}}); err != nil || a.Refused != nilda.OptionsNotForKind {
			t.Errorf("options on a gift card: %+v %v", a, err)
		}
		// [] is never refused for the kind: a plugin winding down takes its groups off whatever the product became.
		if a, err := call("pizza", "gift-off", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.GiftCard, Currency: shop.Currency,
			Groups: []nilda.OptionGroup{}}); err != nil || a.Refused != "" {
			t.Errorf("taking groups off a gift card: %+v %v, want no refusal", a, err)
		}
	}
	// One write per key, for as long as the record lives.
	first, err := call("pizza", "options-1", nilda.OptionsSet, set)
	if err != nil || first.RecordID == "" || first.Already || first.Refused != "" {
		t.Fatalf("the first set: %+v %v", first, err)
	}
	again, err := call("pizza", "options-1", nilda.OptionsSet, set)
	if err != nil || again.RecordID != first.RecordID || !again.Already {
		t.Errorf("the same key again: %+v %v, want the first record with already", again, err)
	}
	if g := get("pizza", shop.Variants[0]); !g.Found || len(g.Groups) != 1 || g.Groups[0].Key != "toppings" || g.RecordID != first.RecordID ||
		!strings.EqualFold(g.ProductSKU, shop.Product) {
		t.Errorf("options.get by a variant: %+v", g)
	}
	// Another plugin's groups are its own: a set of one never moves the other's, and options.get shows each its own.
	sauce := nilda.OptionGroup{Key: "sauce", Kind: nilda.OptionKindText, Label: map[string]string{"en": "Note"}, Max: 1, MaxLength: 40, PriceMinor: 50}
	if a, err := call("other", "other-1", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency,
		Groups: []nilda.OptionGroup{sauce}}); err != nil || a.RecordID == "" {
		t.Fatalf("another plugin's set: %+v %v", a, err)
	}
	if g := get("other", shop.Product); len(g.Groups) != 1 || g.Groups[0].Key != "sauce" {
		t.Errorf("the other plugin reads %+v, want only its own group", g.Groups)
	}
	// Priced by the shop from what was chosen: the variant's price plus the picks, and nothing the browser could say.
	if shop.PriceLine != nil {
		ctx := context.Background()
		unit, err := shop.PriceLine(ctx, shop.Variants[0], nilda.BasketChoices{Options: map[string]json.RawMessage{
			"pizza.toppings": json.RawMessage(`["cheese","olives"]`), "other.sauce": json.RawMessage(`"no onions"`)}})
		if err != nil || unit != shop.BasePriceMinor+200+150+50 {
			t.Errorf("a pizza with cheese, olives and a note: %d %v, want %d", unit, err, shop.BasePriceMinor+400)
		}
		if unit, err := shop.PriceLine(ctx, shop.Variants[0], nilda.BasketChoices{}); err != nil || unit != shop.BasePriceMinor {
			t.Errorf("a pizza with nothing chosen: %d %v, want its price", unit, err)
		}
		for name, opts := range map[string]map[string]json.RawMessage{
			"not a choice":  {"pizza.toppings": json.RawMessage(`["gold"]`)},
			"too many":      {"pizza.toppings": json.RawMessage(`["cheese","olives","cheese"]`)},
			"unknown group": {"pizza.extras": json.RawMessage(`["cheese"]`)},
		} {
			if _, err := shop.PriceLine(ctx, shop.Variants[0], nilda.BasketChoices{Options: opts}); err == nil {
				t.Errorf("%s was priced", name)
			}
		}
	}
	// A choice picked twice is two units: each counts toward the group's max and adds its price; past its max_qty it is
	// refused, and two units are another line than one.
	if shop.PriceLine != nil {
		ctx := context.Background()
		eggs := nilda.OptionGroup{Key: "extras", Kind: nilda.OptionKindChoice, Label: map[string]string{"en": "Extras"}, Max: 3,
			Choices: []nilda.OptionChoice{{Value: "egg", Label: map[string]string{"en": "Egg"}, PriceMinor: 120, MaxQty: 2},
				{Value: "ham", Label: map[string]string{"en": "Ham"}, PriceMinor: 300}}}
		if a, err := call("dough", "eggs-1", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency,
			Groups: []nilda.OptionGroup{eggs}}); err != nil || a.RecordID == "" {
			t.Fatalf("a group with a choice of two units: %+v %v", a, err)
		}
		twice := nilda.BasketChoices{Options: map[string]json.RawMessage{"dough.extras": json.RawMessage(`["egg","ham","egg"]`)}}
		if unit, err := shop.PriceLine(ctx, shop.Variants[0], twice); err != nil || unit != shop.BasePriceMinor+2*120+300 {
			t.Errorf("two eggs and ham: %d %v, want %d", unit, err, shop.BasePriceMinor+540)
		}
		for name, raw := range map[string]string{"three eggs (max_qty 2)": `["egg","egg","egg"]`, "four units (max 3)": `["egg","egg","ham","ham"]`} {
			if _, err := shop.PriceLine(ctx, shop.Variants[0], nilda.BasketChoices{Options: map[string]json.RawMessage{"dough.extras": json.RawMessage(raw)}}); err == nil {
				t.Errorf("%s was priced", name)
			}
		}
		if a, err := call("dough", "eggs-off", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency,
			Groups: []nilda.OptionGroup{}}); err != nil || a.RecordID == "" {
			t.Fatalf("taking the extras off: %+v %v", a, err)
		}
	}
	// A later set replaces the caller's groups; its undo brings them back, once; the earlier one cannot jump the queue.
	second, err := call("pizza", "options-2", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency,
		Groups: []nilda.OptionGroup{cheese, crust}})
	if err != nil || second.RecordID == "" || second.RecordID == first.RecordID {
		t.Fatalf("the second set: %+v %v", second, err)
	}
	if shop.PriceLine != nil {
		ctx := context.Background()
		if _, err := shop.PriceLine(ctx, shop.Variants[1], nilda.BasketChoices{}); err == nil {
			t.Error("a variant with a required group was priced with nothing chosen")
		}
		if unit, err := shop.PriceLine(ctx, shop.Variants[1], nilda.BasketChoices{Options: map[string]json.RawMessage{"pizza.crust": json.RawMessage(`"thick"`)}}); err != nil ||
			unit != shop.BasePriceMinor+100 {
			t.Errorf("the thick crust: %d %v", unit, err)
		}
		if _, err := shop.PriceLine(ctx, shop.Variants[0], nilda.BasketChoices{Options: map[string]json.RawMessage{"pizza.crust": json.RawMessage(`"thick"`)}}); err == nil {
			t.Error("a group limited to another variant was priced")
		}
	}
	if a, err := call("pizza", "undo-first", nilda.OptionsUndo, nilda.UndoInput{RecordID: first.RecordID}); err != nil || a.Refused != nilda.OptionsReplaced {
		t.Errorf("undo past a later set: %+v %v, want replaced", a, err)
	}
	if a, err := call("other", "undo-theirs", nilda.OptionsUndo, nilda.UndoInput{RecordID: second.RecordID}); err != nil || a.Refused != nilda.OptionsUnknownWrite {
		t.Errorf("another plugin's undo: %+v %v, want unknown_write", a, err)
	}
	if a, err := call("pizza", "undo-second", nilda.OptionsUndo, nilda.UndoInput{RecordID: second.RecordID}); err != nil || a.RecordID != second.RecordID || a.Refused != "" {
		t.Fatalf("the undo: %+v %v", a, err)
	}
	if g := get("pizza", shop.Product); len(g.Groups) != 1 || g.Groups[0].Key != "toppings" || g.RecordID != first.RecordID {
		t.Errorf("after the undo the groups are %+v (record %s), want the first set's", g.Groups, g.RecordID)
	}
	if a, err := call("pizza", "undo-second-again", nilda.OptionsUndo, nilda.UndoInput{RecordID: second.RecordID}); err != nil || a.Refused != nilda.OptionsUndoneAlready {
		t.Errorf("a second undo: %+v %v, want undone_already", a, err)
	}
	// [] takes the caller's groups off, and only the caller's.
	if a, err := call("pizza", "options-off", nilda.OptionsSet, nilda.OptionsSetRequest{SKU: shop.Product, Currency: shop.Currency,
		Groups: []nilda.OptionGroup{}}); err != nil || a.RecordID == "" {
		t.Fatalf("taking the groups off: %+v %v", a, err)
	}
	if g := get("pizza", shop.Product); len(g.Groups) != 0 {
		t.Errorf("after [] the groups are %+v", g.Groups)
	}
	if g := get("other", shop.Product); len(g.Groups) != 1 {
		t.Errorf("the other plugin's group went with the caller's: %+v", g.Groups)
	}
}

func withSKUs(g nilda.OptionGroup, skus ...string) nilda.OptionGroup {
	g.SKUs = skus
	return g
}

func otherCurrency(c string) string {
	if strings.EqualFold(c, "EUR") {
		return "USD"
	}
	return "EUR"
}
