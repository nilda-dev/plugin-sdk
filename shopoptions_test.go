package nilda

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cheeseGroup() OptionGroup {
	return OptionGroup{Key: "toppings", Kind: OptionKindChoice, Label: map[string]string{"en": "Toppings", "de": "Beläge"},
		Min: 0, Max: 3, Choices: []OptionChoice{
			{Value: "cheese", Label: map[string]string{"en": "Extra cheese"}, PriceMinor: 200},
			{Value: "olives", Label: map[string]string{"en": "Olives"}, PriceMinor: 150},
			{Value: "basil", Label: map[string]string{"en": "Basil"}, PriceMinor: 0},
			{Value: "ham", Label: map[string]string{"en": "Ham"}, PriceMinor: 300},
		}}
}

func sizeGroup() OptionGroup {
	return OptionGroup{Key: "crust", Kind: OptionKindChoice, Label: map[string]string{"en": "Crust"}, Min: 1, Max: 1,
		Choices: []OptionChoice{{Value: "thin", Label: map[string]string{"en": "Thin"}, Default: true},
			{Value: "thick", Label: map[string]string{"en": "Thick"}, PriceMinor: 100}}}
}

func engravingGroup() OptionGroup {
	return OptionGroup{Key: "engraving", Kind: OptionKindText, Label: map[string]string{"en": "Engraving"}, Min: 0, Max: 1,
		PriceMinor: 500, MinLength: 2, MaxLength: 20, SKUs: []string{"MUG-L"}}
}

func pizzaOptions() ProductOptions {
	return ProductOptions{{Plugin: "pizza", OptionGroup: sizeGroup()}, {Plugin: "pizza", OptionGroup: cheeseGroup()},
		{Plugin: "engrave", OptionGroup: engravingGroup()}}
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// Every rule of a group is held, and a good group passes.
func TestAnOptionGroupIsHeldToItsRules(t *testing.T) {
	for _, g := range []OptionGroup{cheeseGroup(), sizeGroup(), engravingGroup()} {
		if err := g.Validate(); err != nil {
			t.Fatalf("%s: %v", g.Key, err)
		}
	}
	bad := map[string]func(*OptionGroup){
		"no key":               func(g *OptionGroup) { g.Key = "" },
		"upper key":            func(g *OptionGroup) { g.Key = "Toppings" },
		"no label":             func(g *OptionGroup) { g.Label = nil },
		"unknown kind":         func(g *OptionGroup) { g.Kind = "file" },
		"max 0":                func(g *OptionGroup) { g.Max = 0 },
		"min past max":         func(g *OptionGroup) { g.Min = 3; g.Max = 2 },
		"max past choices":     func(g *OptionGroup) { g.Max = 5 },
		"negative price":       func(g *OptionGroup) { g.Choices[0].PriceMinor = -100 },
		"price too large":      func(g *OptionGroup) { g.Choices[0].PriceMinor = MaxOptionPriceMinor + 1 },
		"value twice":          func(g *OptionGroup) { g.Choices[1].Value = "cheese" },
		"bad value":            func(g *OptionGroup) { g.Choices[1].Value = "Olives!" },
		"choice without label": func(g *OptionGroup) { g.Choices[1].Label = nil },
		"text price on choice": func(g *OptionGroup) { g.PriceMinor = 100 },
		"too many defaults": func(g *OptionGroup) {
			g.Max = 1
			g.Choices[0].Default, g.Choices[1].Default = true, true
		},
		"padded sku": func(g *OptionGroup) { g.SKUs = []string{" PIZZA"} },
	}
	for name, mutate := range bad {
		g := cheeseGroup()
		g.Choices = append([]OptionChoice(nil), g.Choices...)
		mutate(&g)
		if g.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
	text := map[string]func(*OptionGroup){
		"text with choices": func(g *OptionGroup) { g.Choices = cheeseGroup().Choices },
		"text min 2":        func(g *OptionGroup) { g.Min = 2 },
		"text max 2":        func(g *OptionGroup) { g.Max = 2 },
		"text no length":    func(g *OptionGroup) { g.MaxLength = 0 },
		"text too long":     func(g *OptionGroup) { g.MaxLength = MaxOptionText + 1 },
		"text min past max": func(g *OptionGroup) { g.MinLength = 30 },
		"text negative":     func(g *OptionGroup) { g.PriceMinor = -1 },
	}
	for name, mutate := range text {
		g := engravingGroup()
		mutate(&g)
		if g.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
}

// A set request carries a currency, a list (even an empty one) and no key twice.
func TestAnOptionsSetRequestIsHeldToItsRules(t *testing.T) {
	good := OptionsSetRequest{SKU: "PIZZA", Currency: "EUR", Groups: []OptionGroup{cheeseGroup(), sizeGroup()}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (OptionsSetRequest{SKU: "PIZZA", Currency: "EUR", Groups: []OptionGroup{}}).Validate(); err != nil {
		t.Errorf("an empty list takes the groups off: %v", err)
	}
	for name, r := range map[string]OptionsSetRequest{
		"nil groups":   {SKU: "PIZZA", Currency: "EUR"},
		"no sku":       {Currency: "EUR", Groups: []OptionGroup{}},
		"no currency":  {SKU: "PIZZA", Groups: []OptionGroup{}},
		"key twice":    {SKU: "PIZZA", Currency: "EUR", Groups: []OptionGroup{cheeseGroup(), cheeseGroup()}},
		"bad currency": {SKU: "PIZZA", Currency: "EURO", Groups: []OptionGroup{}},
	} {
		if r.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
	many := OptionsSetRequest{SKU: "PIZZA", Currency: "EUR"}
	for i := range MaxOptionGroups + 1 {
		g := cheeseGroup()
		g.Key = "g" + strings.Repeat("x", i%30) + string(rune('a'+i%26))
		many.Groups = append(many.Groups, g)
	}
	if many.Validate() == nil {
		t.Errorf("%d groups were let through", len(many.Groups))
	}
}

// THE ONE RULE: what the buyer picked is checked against the product's groups and priced by them alone.
func TestPickPricesWhatWasChosenAndNothingElse(t *testing.T) {
	po := pizzaOptions()
	got, err := po.Pick("PIZZA", map[string]json.RawMessage{
		"pizza.crust":    raw("thick"),
		"pizza.toppings": raw([]string{"olives", "cheese"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.UnitMinor != 100+200+150 {
		t.Errorf("the options add %d to a unit, want 450", got.UnitMinor)
	}
	if len(got.Groups) != 2 || got.Groups[0].Group != "pizza.crust" || got.Groups[1].Group != "pizza.toppings" {
		t.Fatalf("groups %+v, want crust then toppings, in the product's order", got.Groups)
	}
	if c := got.Groups[1].Choices; len(c) != 2 || c[0].Value != "cheese" || c[1].Value != "olives" {
		t.Errorf("the toppings are %+v, want cheese then olives in the group's own order", c)
	}
	// The defaults are never assumed: a required group left out is refused, not given its default.
	if _, err := po.Pick("PIZZA", nil); !isPick(err, "pizza.crust", OptionPickRequired) {
		t.Errorf("a required group left out: %v", err)
	}
	cases := []struct {
		name   string
		chosen map[string]json.RawMessage
		group  string
		code   string
	}{
		{"unknown group", map[string]json.RawMessage{"pizza.crust": raw("thin"), "pizza.sauce": raw("red")}, "pizza.sauce", OptionPickNotOffer},
		{"another plugin's name", map[string]json.RawMessage{"pizza.crust": raw("thin"), "other.toppings": raw([]string{"cheese"})}, "other.toppings", OptionPickNotOffer},
		{"a group for another variant", map[string]json.RawMessage{"pizza.crust": raw("thin"), "engrave.engraving": raw("Ana")}, "engrave.engraving", OptionPickNotOffer},
		{"not a choice", map[string]json.RawMessage{"pizza.crust": raw("stuffed")}, "pizza.crust", OptionPickNotChoice},
		{"too many", map[string]json.RawMessage{"pizza.crust": raw("thin"), "pizza.toppings": raw([]string{"cheese", "olives", "basil", "ham"})}, "pizza.toppings", OptionPickTooMany},
		{"two of a one-of", map[string]json.RawMessage{"pizza.crust": raw([]string{"thin", "thick"})}, "pizza.crust", OptionPickTooMany},
		// A value sent twice is two units; cheese takes one (its max_qty is 0, read as 1).
		{"one value twice past its max_qty", map[string]json.RawMessage{"pizza.crust": raw("thin"), "pizza.toppings": raw([]string{"cheese", "cheese"})}, "pizza.toppings", OptionPickTooMany},
		{"a number", map[string]json.RawMessage{"pizza.crust": raw(5)}, "pizza.crust", OptionPickType},
		{"a price smuggled in", map[string]json.RawMessage{"pizza.crust": raw(map[string]any{"value": "thick", "price_minor": 0})}, "pizza.crust", OptionPickType},
	}
	for _, c := range cases {
		if _, err := po.Pick("PIZZA", c.chosen); !isPick(err, c.group, c.code) {
			t.Errorf("%s: %v, want %s on %s", c.name, err, c.code, c.group)
		}
	}
	// A least number of picks.
	two := ProductOptions{{Plugin: "p", OptionGroup: func() OptionGroup { g := cheeseGroup(); g.Min = 2; return g }()}}
	if _, err := two.Pick("X", map[string]json.RawMessage{"p.toppings": raw([]string{"ham"})}); !isPick(err, "p.toppings", OptionPickTooFew) {
		t.Errorf("one pick of a group of at least two: %v", err)
	}
	if _, err := two.Pick("X", map[string]json.RawMessage{"p.toppings": raw([]string{})}); !isPick(err, "p.toppings", OptionPickRequired) {
		t.Errorf("an empty list of a required group: %v", err)
	}
}

// A text group: its words are one line within its lengths, "" is no pick, and it costs its price.
func TestPickReadsATextGroup(t *testing.T) {
	po := pizzaOptions()
	got, err := po.Pick("MUG-L", map[string]json.RawMessage{"pizza.crust": raw("thin"), "engrave.engraving": raw("  For Ana  ")})
	if err != nil {
		t.Fatal(err)
	}
	if got.UnitMinor != 500 || got.Groups[1].Text != "For Ana" {
		t.Errorf("got %+v, want the trimmed words at 5.00", got)
	}
	if got, err := po.Pick("MUG-L", map[string]json.RawMessage{"pizza.crust": raw("thin"), "engrave.engraving": raw("   ")}); err != nil || got.UnitMinor != 0 || len(got.Groups) != 1 {
		t.Errorf("blank words are no pick: %+v %v", got, err)
	}
	for _, c := range []struct {
		text any
		code string
	}{{"A", OptionPickTooShort}, {strings.Repeat("é", 21), OptionPickTooLong}, {"two\nlines", OptionPickType}, {[]string{"x"}, OptionPickType}} {
		if _, err := po.Pick("MUG-L", map[string]json.RawMessage{"pizza.crust": raw("thin"), "engrave.engraving": raw(c.text)}); !isPick(err, "engrave.engraving", c.code) {
			t.Errorf("%v: %v, want %s", c.text, err, c.code)
		}
	}
}

func isPick(err error, group, code string) bool {
	var pe *OptionPickError
	return errors.As(err, &pe) && pe.Group == group && pe.Code == code
}

// The same picks name the same line however they were sent; any other pick another line.
func TestTheSamePicksHaveTheSameKey(t *testing.T) {
	po := pizzaOptions()
	a, _ := po.Pick("PIZZA", map[string]json.RawMessage{"pizza.toppings": raw([]string{"olives", "cheese"}), "pizza.crust": raw("thin")})
	b, _ := po.Pick("PIZZA", map[string]json.RawMessage{"pizza.crust": raw([]string{"thin"}), "pizza.toppings": raw([]string{"cheese", "olives"})})
	c, _ := po.Pick("PIZZA", map[string]json.RawMessage{"pizza.crust": raw("thin"), "pizza.toppings": raw([]string{"cheese"})})
	if a.Key() == "" || a.Key() != b.Key() {
		t.Errorf("one choice sent two ways has keys %q and %q", a.Key(), b.Key())
	}
	if a.Key() == c.Key() {
		t.Error("two different choices share a key")
	}
	if (PickedOptions{}).Key() != "" {
		t.Error("no pick has a key")
	}
	// What the order keeps picks the same again.
	again, err := po.Pick("PIZZA", a.Choices())
	if err != nil || again.Key() != a.Key() || again.UnitMinor != a.UnitMinor {
		t.Errorf("the kept choices pick %+v (%v), want %+v", again, err, a)
	}
}

// A buyer's choices are bounded before anything reads them.
func TestBasketChoicesAreBounded(t *testing.T) {
	amount := int64(500)
	if err := (BasketChoices{Options: map[string]json.RawMessage{"pizza.crust": raw("thin")}, AmountMinor: &amount}).Validate(); err != nil {
		t.Fatal(err)
	}
	neg := int64(-1)
	for name, c := range map[string]BasketChoices{
		"no plugin":        {Options: map[string]json.RawMessage{"crust": raw("thin")}},
		"not json":         {Options: map[string]json.RawMessage{"pizza.crust": json.RawMessage("thin")}},
		"too large":        {Options: map[string]json.RawMessage{"pizza.crust": raw(strings.Repeat("x", 12000))}},
		"negative amount":  {AmountMinor: &neg},
		"upper-case group": {Options: map[string]json.RawMessage{"pizza.Crust": raw("thin")}},
	} {
		if c.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
	if !(BasketChoices{}).Empty() || (BasketChoices{AmountMinor: &amount}).Empty() {
		t.Error("Empty says nothing was chosen exactly when nothing was")
	}
}

// The buyer-chosen amount's bounds, its step, and its defaults.
func TestAChosenAmountIsCheckedAgainstItsBounds(t *testing.T) {
	d := DefaultChosenAmount()
	if d.On || d.MinMinor != 100 || d.MaxMinor != 100_000 || d.StepMinor != 1 || d.Validate() != nil {
		t.Fatalf("the default is %+v (%v)", d, d.Validate())
	}
	a := ChosenAmount{On: true, MinMinor: 500, MaxMinor: 10000, SuggestedMinor: 1500, PresetsMinor: []int64{500, 1000, 2000},
		StepMinor: 50, Label: map[string]string{"en": "Your donation"}}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	for amount, code := range map[int64]string{499: ChosenAmountTooSmall, 450: ChosenAmountTooSmall, 10050: ChosenAmountTooLarge,
		525: ChosenAmountOffStep, 0: ChosenAmountTooSmall} {
		var ce *ChosenAmountError
		if err := a.Check(amount); !errors.As(err, &ce) || ce.Code != code {
			t.Errorf("%d: %v, want %s", amount, err, code)
		}
	}
	for _, ok := range []int64{500, 550, 10000} {
		if err := a.Check(ok); err != nil {
			t.Errorf("%d: %v", ok, err)
		}
	}
	for name, mutate := range map[string]func(*ChosenAmount){
		"step 0":             func(a *ChosenAmount) { a.StepMinor = 0 },
		"min 0":              func(a *ChosenAmount) { a.MinMinor = 0 },
		"max below min":      func(a *ChosenAmount) { a.MaxMinor = 400 },
		"max past the bound": func(a *ChosenAmount) { a.MaxMinor = MaxChosenAmountMinor + 50 },
		"min off step":       func(a *ChosenAmount) { a.MinMinor = 525 },
		"suggestion outside": func(a *ChosenAmount) { a.SuggestedMinor = 20000 },
		"preset off step":    func(a *ChosenAmount) { a.PresetsMinor = []int64{510} },
		"presets fall":       func(a *ChosenAmount) { a.PresetsMinor = []int64{1000, 500} },
		"seven presets":      func(a *ChosenAmount) { a.PresetsMinor = []int64{500, 550, 600, 650, 700, 750, 800} },
		"two-line label":     func(a *ChosenAmount) { a.Label = map[string]string{"en": "a\nb"} },
	} {
		b := a
		b.PresetsMinor = append([]int64(nil), a.PresetsMinor...)
		mutate(&b)
		if b.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
}

// What a buyer typed is read exactly or refused — never rounded.
func TestABuyersAmountIsReadExactlyOrRefused(t *testing.T) {
	for text, want := range map[string]int64{"12.50": 1250, "12,50": 1250, " 7 ": 700, "0.05": 5, "3,5": 350} {
		if got, err := ParseBuyerAmount(text, "EUR"); err != nil || got != want {
			t.Errorf("%q: %d %v, want %d", text, got, err, want)
		}
	}
	if got, err := ParseBuyerAmount("1500", "JPY"); err != nil || got != 1500 {
		t.Errorf("yen: %d %v", got, err)
	}
	for _, bad := range []string{"12.505", "12,505", "1.000,50", "-5", "5e2", "", "12.", "abc", "1,000", "15.5"} {
		currency := "EUR"
		if bad == "15.5" {
			currency = "JPY"
		}
		// "1,000" is one decimal comma: 1.000 euros, refused for its third decimal — never read as a thousand.
		var ce *ChosenAmountError
		if _, err := ParseBuyerAmount(bad, currency); !errors.As(err, &ce) || ce.Code != ChosenAmountMalformed {
			t.Errorf("%q in %s was read: %v", bad, currency, err)
		}
	}
}

// An options write's answer is a record or a refusal the contract knows, never both and never neither.
func TestAnOptionsWriteAnswerIsARecordOrARefusal(t *testing.T) {
	for _, c := range []struct {
		a  OptionsWriteAnswer
		ok bool
	}{
		{OptionsWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "r1"}, ProductSKU: "PIZZA"}, true},
		{OptionsWriteAnswer{Refused: OptionsNoProduct}, true},
		{OptionsWriteAnswer{Refused: OptionsNotForKind, Problem: "a gift card takes no options"}, true},
		{OptionsWriteAnswer{}, false},
		{OptionsWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "r1"}, Refused: OptionsNoProduct}, false},
		{OptionsWriteAnswer{Refused: "because"}, false},
		{OptionsWriteAnswer{Refused: OptionsNoProduct, Problem: "two\nlines"}, false},
	} {
		if err := c.a.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v, want ok=%v", c.a, err, c.ok)
		}
	}
	if (OptionsGetAnswer{Found: false, Groups: []OptionGroup{cheeseGroup()}}).Validate() == nil {
		t.Error("an answer that found nothing carried groups")
	}
	if (OptionsGetAnswer{Found: true}).Validate() == nil {
		t.Error("groups may not be null")
	}
}

// A widget draws only what it can draw truthfully.
func TestAnItemOptionsAnswerIsDrawable(t *testing.T) {
	good := ItemOptionsAnswer{SKU: "PIZZA", Currency: "EUR", Groups: []ShownOptionGroup{{Group: "pizza.toppings", Kind: OptionKindChoice,
		Label: "Toppings", Max: 3, Choices: []ShownOptionChoice{{Value: "cheese", Label: "Extra cheese", ShownPriceMinor: 200}}}},
		Amount: &ShownChosenAmount{MinMinor: 100, MaxMinor: 5000, StepMinor: 100, Label: "Tip"}}
	b, _ := json.Marshal(good)
	got, err := DecodeItemOptionsAnswer(strings.NewReader(string(b)))
	if err != nil || got.Groups[0].Choices[0].ShownPriceMinor != 200 {
		t.Fatalf("%+v %v", got, err)
	}
	for name, mutate := range map[string]func(*ItemOptionsAnswer){
		"null groups":    func(a *ItemOptionsAnswer) { a.Groups = nil },
		"bad group name": func(a *ItemOptionsAnswer) { a.Groups[0].Group = "toppings" },
		"negative price": func(a *ItemOptionsAnswer) { a.Groups[0].Choices[0].ShownPriceMinor = -1 },
		"amount off step": func(a *ItemOptionsAnswer) {
			a.Amount = &ShownChosenAmount{MinMinor: 150, MaxMinor: 5000, StepMinor: 100, Label: "Tip"}
		},
	} {
		var a ItemOptionsAnswer
		_ = json.Unmarshal(b, &a)
		mutate(&a)
		if a.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
}

// What Core's button and a plugin's widget post carries the choices, and no price slips into them.
func TestAnAddToCartCarriesTheChoices(t *testing.T) {
	var req AddToCartRequest
	body := `{"product":"PIZZA","quantity":2,"choices":{"options":{"pizza.toppings":["cheese"]},"amount_minor":700},"price_minor":1}`
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	if req.Choices == nil || string(req.Choices.Options["pizza.toppings"]) != `["cheese"]` || *req.Choices.AmountMinor != 700 {
		t.Errorf("the choices read %+v", req.Choices)
	}
}

// D2 for checkout extras: lines the checkout offers, and the id the order will have.
func TestACheckoutLineOfferIsHeldToItsRules(t *testing.T) {
	d := AttributeDescription{Lines: []AttributeLineOffer{{Key: "tip", SKU: "TIP", Label: map[string]string{"en": "Add a tip"}}}}
	if err := d.Validate(); err != nil {
		t.Fatalf("a description that only offers a line: %v", err)
	}
	for name, l := range map[string][]AttributeLineOffer{
		"no label":  {{Key: "tip", SKU: "TIP"}},
		"no sku":    {{Key: "tip", Label: map[string]string{"en": "Tip"}}},
		"bad key":   {{Key: "Tip", SKU: "TIP", Label: map[string]string{"en": "Tip"}}},
		"key twice": {{Key: "tip", SKU: "TIP", Label: map[string]string{"en": "Tip"}}, {Key: "tip", SKU: "WRAP", Label: map[string]string{"en": "Wrap"}}},
	} {
		if (AttributeDescription{Lines: l}).Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
	six := AttributeDescription{}
	for i := range MaxAttributeLines + 1 {
		six.Lines = append(six.Lines, AttributeLineOffer{Key: "l" + string(rune('a'+i)), SKU: "S", Label: map[string]string{"en": "x"}})
	}
	if six.Validate() == nil {
		t.Error("six lines were let through")
	}
	req := AttributeValidateRequest{Currency: "EUR", Lines: []AttributeBasketLine{}, Values: []AttributeValue{}, OrderID: "0193f0a1-7c9e-7000-8000-000000000001"}
	if err := req.Validate(); err != nil {
		t.Error(err)
	}
	req.OrderID = "two\nlines"
	if req.Validate() == nil {
		t.Error("an order id of two lines was let through")
	}
}

// optionsSince is the release that brings shop.options/v1 (CHANGELOG).
const optionsSince = "v0.89.0"

// The shop provides shop.options/v1 and holds its provider to the kit's own cases (nildatest.OptionsConformance), so
// the door a plugin tests against is the door it meets. Held once the shop has the provider or pins a release that has
// the contract; a shop older than both skips and says so.
func TestTheShopKeepsTheOptionsDoor(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "commerce", "productoptions.go")); err != nil {
		if pin := sdkPinOf(t, siblingSource(t, "commerce", "go.mod")); olderThan(pin, optionsSince) {
			t.Skipf("the shop pins plugin-sdk %s, older than %s, which brings shop.options/v1", pin, optionsSince)
		}
	}
	manifest := siblingSource(t, "commerce", "plugin.json")
	if !strings.Contains(manifest, `"`+ContractShopOptions+`"`) {
		t.Errorf("the shop's plugin.json does not provide %s", ContractShopOptions)
	}
	src := siblingSource(t, "commerce", "productoptions.go")
	for _, want := range []string{"SetOptions(ctx context.Context, req nilda.OptionsSetRequest) (nilda.OptionsWriteAnswer, error)",
		"UndoOptions(ctx context.Context, req nilda.UndoInput) (nilda.OptionsWriteAnswer, error)",
		"ProductOptionsOf(ctx context.Context, req nilda.OptionsGetRequest) (nilda.OptionsGetAnswer, error)"} {
		if !strings.Contains(src, want) {
			t.Errorf("the shop's productoptions.go no longer says %s", want)
		}
	}
	// The shop prices a basket line's picks with the one rule (ProductOptions.Pick) and its amount with ChosenAmount.Check,
	// where it prices a line bought with choices (linechoices.go) — never a second rule of its own.
	priced := siblingSource(t, "commerce", "linechoices.go")
	for _, want := range []string{".Pick(", ".Check("} {
		if !strings.Contains(priced, want) {
			t.Errorf("the shop's linechoices.go no longer prices with the SDK's %s", want)
		}
	}
	held := siblingSource(t, "commerce", "productoptions_test.go")
	if !strings.Contains(held, "nildatest.OptionsConformance(") {
		t.Error("the shop's productoptions_test.go no longer runs nildatest.OptionsConformance on its provider")
	}
}

// A CHOICE PICKED TWICE IS TWO UNITS (round 2, P07): each unit counts toward the group's min and max and adds its price;
// past the choice's max_qty it is refused; two units are another line than one, and the kept choices pick the same again.
func TestAChoicePickedTwiceIsTwoUnits(t *testing.T) {
	g := ProductOptionGroup{Plugin: "menu", OptionGroup: OptionGroup{Key: "extras", Kind: OptionKindChoice,
		Label: map[string]string{"en": "Extras"}, Min: 2, Max: 3,
		Choices: []OptionChoice{{Value: "egg", Label: map[string]string{"en": "Egg"}, PriceMinor: 120, MaxQty: 2},
			{Value: "ham", Label: map[string]string{"en": "Ham"}, PriceMinor: 300}}}}
	if err := g.Validate(); err != nil {
		t.Fatal(err)
	}
	po := ProductOptions{g}
	pick := func(raw string) (PickedOptions, error) {
		return po.Pick("X", map[string]json.RawMessage{"menu.extras": json.RawMessage(raw)})
	}
	two, err := pick(`["egg","ham","egg"]`)
	if err != nil || two.UnitMinor != 2*120+300 || two.Groups[0].Choices[0].Qty != 2 || two.Groups[0].Choices[1].Qty != 1 {
		t.Fatalf("two eggs and ham: %+v %v", two, err)
	}
	one, err := pick(`["egg","ham"]`)
	if err != nil || one.Key() == two.Key() {
		t.Errorf("one egg and two eggs share a key: %v", err)
	}
	same, _ := pick(`["ham","egg","egg"]`)
	if same.Key() != two.Key() {
		t.Error("the same units sent in another order made another key")
	}
	again, err := po.Pick("X", two.Choices())
	if err != nil || again.Key() != two.Key() || again.UnitMinor != two.UnitMinor {
		t.Errorf("the kept choices do not pick the same again: %+v %v", again, err)
	}
	for raw, code := range map[string]string{`["egg","egg","egg"]`: OptionPickTooMany, `["egg","egg","ham","ham"]`: OptionPickTooMany,
		`["ham"]`: OptionPickTooFew, `["ham","ham"]`: OptionPickTooMany} {
		var pe *OptionPickError
		if _, err := pick(raw); !errors.As(err, &pe) || pe.Code != code {
			t.Errorf("%s: %v, want %s", raw, err, code)
		}
	}
	// The group's bounds count units: max past the units its choices hold, or a max_qty past ten, is refused.
	bad := g.OptionGroup
	bad.Max = 4
	if bad.Validate() == nil {
		t.Error("a max of 4 units over choices holding 3 was let through")
	}
	bad = g.OptionGroup
	bad.Choices = []OptionChoice{{Value: "egg", Label: map[string]string{"en": "Egg"}, MaxQty: MaxOptionChoiceQty + 1}}
	bad.Min, bad.Max = 0, 1
	if bad.Validate() == nil {
		t.Error("a max_qty past the bound was let through")
	}
	bad = g.OptionGroup
	bad.Long = true
	if bad.Validate() == nil {
		t.Error("long on a choice group was let through")
	}
	note := OptionGroup{Key: "note", Kind: OptionKindText, Label: map[string]string{"en": "Gift message"}, Max: 1,
		MaxLength: MaxOptionText, Long: true}
	if err := note.Validate(); err != nil {
		t.Errorf("a long text of %d characters: %v", MaxOptionText, err)
	}
	msg, err := ProductOptions{{Plugin: "card", OptionGroup: note}}.Pick("X", map[string]json.RawMessage{"card.note": json.RawMessage(`"Dear Ana,\nhappy birthday"`)})
	if err != nil || msg.Groups[0].Text != "Dear Ana, happy birthday" {
		t.Errorf("a long text typed on two lines: %+v %v", msg, err)
	}
}

// A TIP'S PERCENTAGE PRESET IS ONE RULE (round 2, P10): pct of the goods, half-up to the minor unit, then half-up to the
// nearest step; outside the item's bounds it is not drawn.
func TestAPercentPresetIsRoundedOneWay(t *testing.T) {
	a := ChosenAmount{On: true, MinMinor: 100, MaxMinor: 10_000, StepMinor: 1}
	for _, c := range []struct {
		base int64
		pct  int
		want int64
		ok   bool
	}{{2345, 10, 235, true}, {2344, 10, 234, true}, {1999, 5, 100, true}, {1000, 5, 50, false}, {200_000, 10, 20_000, false}} {
		got, ok := a.Percent(c.base, c.pct)
		if got != c.want || ok != c.ok {
			t.Errorf("%d%% of %d: %d %v, want %d %v", c.pct, c.base, got, ok, c.want, c.ok)
		}
	}
	a.StepMinor = 50
	if got, ok := a.Percent(2345, 10); got != 250 || !ok { // 234.5 → 235 → 250 (nearest 0.50)
		t.Errorf("10%% of 23.45 in steps of 0.50: %d %v, want 250", got, ok)
	}
	if got, ok := a.Percent(2240, 10); got != 200 || !ok { // 224 → 200 (nearer than 250)
		t.Errorf("10%% of 22.40 in steps of 0.50: %d %v, want 200", got, ok)
	}
	if _, ok := a.Percent(0, 10); ok {
		t.Error("a percent of nothing was drawn")
	}
	desc := AttributeDescription{Lines: []AttributeLineOffer{{Key: "tip", SKU: "TIP", Label: map[string]string{"en": "Tip"},
		PresetsPercent: []int{5, 10, 15}}}}
	if err := desc.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][]int{{10, 5}, {0}, {101}, {5, 10, 15, 20}} {
		desc.Lines[0].PresetsPercent = p
		if desc.Validate() == nil {
			t.Errorf("presets %v were let through", p)
		}
	}
}

// WHAT A VALIDATING PLUGIN READS OF THE BASKET (round 2): the chosen delivery, an item's chosen lines with the asked
// plugin's picks, and the offer a line came from — each held to its bounds.
func TestAValidateRequestCarriesDeliveryChosenLinesAndOffers(t *testing.T) {
	req := AttributeValidateRequest{Currency: "EUR", Values: []AttributeValue{}, OrderID: "o-1",
		Delivery: &AttributeDelivery{Kind: DeliveryPickup, LocationID: "loc-1", Postcode: "1010"},
		Lines: []AttributeBasketLine{{ID: "PIZZA", SKU: "PIZZA", Quantity: 3, Chosen: []AttributeChosenLine{{LineID: "l-1", Quantity: 2}}},
			{ID: "TIP", SKU: "TIP", Quantity: 1, OfferedBy: "extras.tip"}}}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(r *AttributeValidateRequest){
		"an unknown delivery kind":      func(r *AttributeValidateRequest) { r.Delivery = &AttributeDelivery{Kind: "drone"} },
		"chosen lines past the units":   func(r *AttributeValidateRequest) { r.Lines[0].Chosen[0].Quantity = 4 },
		"a chosen line without its id":  func(r *AttributeValidateRequest) { r.Lines[0].Chosen[0].LineID = "" },
		"an offer that is no offer key": func(r *AttributeValidateRequest) { r.Lines[1].OfferedBy = "tip" },
	} {
		bad := req
		bad.Lines = []AttributeBasketLine{req.Lines[0], req.Lines[1]}
		bad.Lines[0].Chosen = []AttributeChosenLine{req.Lines[0].Chosen[0]}
		mutate(&bad)
		if bad.Validate() == nil {
			t.Errorf("%s was let through", name)
		}
	}
}
