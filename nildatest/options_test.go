package nildatest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// The kit's shop keeps the contract it hands plugins: the same cases plugin-commerce's provider is held to.
func TestTheKitsShopKeepsTheOptionsDoor(t *testing.T) {
	desk := NewServices()
	shop := NewOptionsShop(desk, "EUR")
	defer shop.Close()
	shop.AddProduct("PIZZA", 900, "PIZZA-S", "PIZZA-L")
	shop.AddProduct("MUG", 1200)
	shop.AddGiftCard("CARD", 5000)
	OptionsConformance(t, OptionsShopUnderTest{Provider: shop, Currency: "EUR", Product: "PIZZA",
		Variants: [2]string{"PIZZA-S", "PIZZA-L"}, BasePriceMinor: 900, Other: "MUG", GiftCard: "CARD",
		PriceLine: func(_ context.Context, sku string, c nilda.BasketChoices) (int64, error) {
			l, err := shop.PriceLine(sku, c)
			return l.UnitMinor, err
		}})
}

// A plugin writes through Core's desk with the SDK's own client, and the shop prices what a buyer then picks.
func TestAnOptionsPluginWritesThroughTheDesk(t *testing.T) {
	ctx := context.Background()
	desk := NewServices()
	shop := NewOptionsShop(desk, "EUR")
	defer shop.Close()
	shop.AddProduct("PIZZA", 900, "PIZZA-S", "PIZZA-L")
	core, _, srv := desk.Core("pizza", nilda.ContractShopOptions)
	defer srv.Close()
	api := core.API().Services()
	req := nilda.OptionsSetRequest{SKU: "PIZZA", Currency: "EUR", Groups: []nilda.OptionGroup{{Key: "toppings",
		Kind: nilda.OptionKindChoice, Label: map[string]string{"en": "Toppings"}, Max: 1, Choices: []nilda.OptionChoice{
			{Value: "cheese", Label: map[string]string{"en": "Extra cheese"}, PriceMinor: 200}}}}}
	if _, err := api.SetProductOptions(ctx, "", req); err == nil {
		t.Fatal("a write with no key left the plugin")
	}
	a, err := api.SetProductOptions(ctx, "options-PIZZA-1", req)
	if err != nil || a.RecordID == "" {
		t.Fatalf("%+v %v", a, err)
	}
	got, err := api.ProductOptionsOf(ctx, "PIZZA-L")
	if err != nil || len(got.Groups) != 1 || got.RecordID != a.RecordID {
		t.Fatalf("%+v %v", got, err)
	}
	line, err := shop.PriceLine("PIZZA-L", nilda.BasketChoices{Options: map[string]json.RawMessage{"pizza.toppings": json.RawMessage(`["cheese"]`)}})
	if err != nil || line.UnitMinor != 1100 || line.Picked.Groups[0].Choices[0].Label["en"] != "Extra cheese" {
		t.Errorf("%+v %v", line, err)
	}
	if ev := shop.Events(); len(ev) != 1 || ev[0].Type != nilda.EventProductOptionsSet {
		t.Errorf("events %+v", ev)
	}
	if u, err := api.UndoProductOptions(ctx, "undo-1", a.RecordID); err != nil || u.RecordID != a.RecordID {
		t.Errorf("%+v %v", u, err)
	}
}

// The buyer's amount: checked against the owner's bounds, never below or off the step, never for another item.
func TestTheKitsShopPricesTheBuyersAmount(t *testing.T) {
	desk := NewServices()
	shop := NewOptionsShop(desk, "EUR")
	defer shop.Close()
	shop.AddProduct("TIP", 0)
	shop.AddProduct("MUG", 1200)
	if err := shop.SetChosenAmount("TIP", nilda.ChosenAmount{On: true, MinMinor: 100, MaxMinor: 5000, StepMinor: 50}); err != nil {
		t.Fatal(err)
	}
	amount := func(n int64) nilda.BasketChoices { return nilda.BasketChoices{AmountMinor: &n} }
	if l, err := shop.PriceLine("TIP", amount(250)); err != nil || l.UnitMinor != 250 || !l.ChosenAmount {
		t.Errorf("%+v %v", l, err)
	}
	if _, err := shop.PriceLine("TIP", nilda.BasketChoices{}); !errors.Is(err, ErrChoicesNeeded) {
		t.Errorf("no amount: %v", err)
	}
	for n, code := range map[int64]string{50: nilda.ChosenAmountTooSmall, 5050: nilda.ChosenAmountTooLarge, 275: nilda.ChosenAmountOffStep} {
		var ce *nilda.ChosenAmountError
		if _, err := shop.PriceLine("TIP", amount(n)); !errors.As(err, &ce) || ce.Code != code {
			t.Errorf("%d: %v, want %s", n, err, code)
		}
	}
	var ce *nilda.ChosenAmountError
	if _, err := shop.PriceLine("MUG", amount(100)); !errors.As(err, &ce) || ce.Code != nilda.ChosenAmountNotOn {
		t.Errorf("an amount for an item of a fixed price: %v", err)
	}
}
