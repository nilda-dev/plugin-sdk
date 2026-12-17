package nilda

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// PRICED OPTIONS AND BUYER-CHOSEN AMOUNTS, PRICED BY THE SHOP (door D3 of the shop's plan 2026-11-05, "pricing-pipeline
// inputs: option price"; docs/SHOP_OPTIONS.md). EXPERIMENTAL.
//
// A restaurant's "extra cheese +2.00", a modifier group with a least and a most number of picks, an engraving that costs
// 5.00: an options plugin keeps its own screens and WRITES the groups onto a product in the shop (shop.options/v1, write
// commands per WRITE_COMMANDS.md). From then on the shop draws, checks and prices them without asking the plugin:
//
//   - the browser never sends a price — only what the buyer chose (BasketChoices), checked by the one rule both sides run
//     (ProductOptions.Pick);
//   - the options' price is part of the line's unit price, so the shop's one pipeline (its tax class, a code, the order's
//     total) sees it like any other money on the line;
//   - the order line keeps a copy of every pick and its price (door D11's snapshot rule);
//   - a different set of choices makes a line of its own.
//
// A line whose amount the buyer chooses (pay what you want, a donation, a tip) is a setting of the shop's variant
// (ChosenAmount), checked by ChosenAmount.Check; the browser sends the amount and nothing else.
//
//	shop.options/v1  the shop PROVIDES, an options plugin USES: options.set / options.undo / options.get.

// ContractShopOptions is the shop's door for the option groups a plugin writes onto its products.
const ContractShopOptions = "shop.options/v1"

// Its methods.
const (
	OptionsSet  = "options.set"
	OptionsUndo = "options.undo"
	OptionsGet  = "options.get"
)

// The record the write commands make, and the events the shop emits once each is committed (ecommerce.*, the shop's
// namespace).
const (
	ProductOptionsRecord      = "product_options"
	EventProductOptionsSet    = "ecommerce.product_options.set"
	EventProductOptionsUndone = "ecommerce.product_options.undone"
)

// The kinds of option group.
const (
	OptionKindChoice = "choice" // pick among Choices, between Min and Max of them
	OptionKindText   = "text"   // the buyer types: an engraving, a name on a cake
)

// The contract's bounds.
const (
	MaxOptionGroups  = 20   // groups one plugin puts on one product
	MaxOptionChoices = 50   // choices of one group
	MaxOptionText    = 2000 // characters a text group holds (a gift message; Long draws it as a textarea)
	// MaxOptionChoiceQty is the most units of one choice a buyer may pick ("double cheese" is 2) (OptionChoice.MaxQty).
	MaxOptionChoiceQty = 10
	MaxOptionSKUs      = 100 // variants a group is limited to
	MaxOptionLabel     = 100 // characters of a label
	MaxOptionHelp      = 300 // characters of a help text
	MaxOptionProblem   = 300 // characters of a refusal's problem, for the plugin's log
	maxOptionKey       = 40
	maxOptionValue     = 40
	maxOptionProducts  = 64 // bytes of a SKU here, as a product's
	// MaxOptionPriceMinor bounds one choice's price, in minor units whatever the currency (1,000,000.00 in a two-decimal
	// one): a price past it is a typing error, never a modifier.
	MaxOptionPriceMinor = 1_000_000_00
	// MaxBasketChoiceEntries bounds what one line's choices name.
	MaxBasketChoiceEntries = 60
	maxBasketChoiceBytes   = 10240 // one group's chosen value, as JSON (a 2000-character text in any script)
)

var (
	optionKeyRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	optionValueRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	// optionNameRe is a group's name on the wire: <plugin key>.<group key>.
	optionNameRe = regexp.MustCompile(`^[a-z0-9_]{1,64}\.[a-z][a-z0-9_]{0,39}$`)
)

// OptionChoice is one choice of a choice group.
type OptionChoice struct {
	// Value names it on the wire and in the order: ^[a-z0-9][a-z0-9_-]{0,39}$, unique in the group.
	Value string            `json:"value"`
	Label map[string]string `json:"label"`
	// PriceMinor is what choosing it adds to ONE UNIT of the line, in the shop's currency, entered the way the shop's own
	// prices are entered (with tax when they include it). 0 is free.
	PriceMinor int64 `json:"price_minor"`
	// Default: drawn ticked. A widget sends what it drew as ticked; the shop never assumes a default the request left out.
	Default bool `json:"default,omitempty"`
	// MaxQty is how many units of this choice one line may take, 1 to MaxOptionChoiceQty; 0 is 1. Two "extra cheese" are
	// the value sent twice; each unit counts toward the group's min and max and adds its price (v0.89.0).
	MaxQty int `json:"max_qty,omitempty"`
}

// maxQty is the choice's MaxQty, 0 read as 1.
func (c OptionChoice) maxQty() int { return max(c.MaxQty, 1) }

// OptionGroup is one group of options on a product, as a plugin writes it.
type OptionGroup struct {
	// Key is ^[a-z][a-z0-9_]{0,39}$, unique among the writing plugin's groups on the product; the shop keeps
	// <plugin key>.<key>.
	Key   string            `json:"key"`
	Kind  string            `json:"kind"`
	Label map[string]string `json:"label"`
	Help  map[string]string `json:"help,omitempty"`
	// Min and Max bound a choice group's picked UNITS (a choice picked twice counts two): 0 ≤ Min ≤ Max ≤ the sum of its
	// choices' MaxQty, Max ≥ 1. Max 1 is one-of (a radio); Min ≥ 1 makes the group required. A text group: Min 0
	// (optional) or 1 (required), Max 1.
	Min int `json:"min"`
	Max int `json:"max"`
	// Choices are a choice group's, 1 to MaxOptionChoices.
	Choices []OptionChoice `json:"choices,omitempty"`
	// PriceMinor is a text group's: what typing something adds to one unit (0: free). A choice group prices its choices.
	PriceMinor int64 `json:"price_minor,omitempty"`
	// MinLength and MaxLength bound a text group's characters: 0 ≤ MinLength ≤ MaxLength ≤ MaxOptionText, MaxLength ≥ 1.
	MinLength int `json:"min_length,omitempty"`
	MaxLength int `json:"max_length,omitempty"`
	// Long draws a text group as several lines (a gift message); the words are still one plain text without line breaks.
	Long bool `json:"long,omitempty"`
	// SKUs limits the group to these variants of the product; empty is every variant.
	SKUs []string `json:"skus,omitempty"`
}

// Validate refuses a group the shop could not draw, check or price.
func (g OptionGroup) Validate() error {
	if !optionKeyRe.MatchString(g.Key) {
		return fmt.Errorf("nilda: an option group's key is lower-case letters, digits and _, at most %d, starting with a letter; got %q",
			maxOptionKey, g.Key)
	}
	wrap := func(err error) error { return fmt.Errorf("nilda: option group %s: %w", g.Key, err) }
	if err := attributeWords("label", g.Label, MaxOptionLabel, true); err != nil {
		return wrap(err)
	}
	if err := attributeWords("help", g.Help, MaxOptionHelp, false); err != nil {
		return wrap(err)
	}
	switch g.Kind {
	case OptionKindChoice:
		if len(g.Choices) == 0 || len(g.Choices) > MaxOptionChoices {
			return wrap(fmt.Errorf("a choice group lists 1 to %d choices", MaxOptionChoices))
		}
		units := 0
		for _, c := range g.Choices {
			if c.MaxQty < 0 || c.MaxQty > MaxOptionChoiceQty {
				return wrap(fmt.Errorf("a choice's max_qty is 1 to %d (0 is 1); got %d for %q", MaxOptionChoiceQty, c.MaxQty, c.Value))
			}
			units += c.maxQty()
		}
		if g.Max < 1 || g.Min < 0 || g.Min > g.Max || g.Max > units {
			return wrap(fmt.Errorf("min and max are 0 ≤ min ≤ max ≤ %d units, max at least 1; got %d and %d", units, g.Min, g.Max))
		}
		if g.PriceMinor != 0 || g.MinLength != 0 || g.MaxLength != 0 || g.Long {
			return wrap(errors.New("price_minor, min_length, max_length and long are a text group's; a choice group prices its choices"))
		}
		seen, defaults := map[string]bool{}, 0
		for _, c := range g.Choices {
			if !optionValueRe.MatchString(c.Value) {
				return wrap(fmt.Errorf("a choice's value is lower-case letters, digits, _ and -, at most %d; got %q", maxOptionValue, c.Value))
			}
			if seen[c.Value] {
				return wrap(fmt.Errorf("the choice %q is listed twice", c.Value))
			}
			seen[c.Value] = true
			if err := attributeWords("choice label", c.Label, MaxOptionLabel, true); err != nil {
				return wrap(err)
			}
			if err := optionPrice(c.PriceMinor); err != nil {
				return wrap(err)
			}
			if c.Default {
				defaults++
			}
		}
		if defaults > g.Max {
			return wrap(fmt.Errorf("%d choices are ticked by default and at most %d may be picked", defaults, g.Max))
		}
	case OptionKindText:
		if len(g.Choices) > 0 {
			return wrap(errors.New("choices are a choice group's"))
		}
		if (g.Min != 0 && g.Min != 1) || g.Max != 1 {
			return wrap(errors.New("a text group's min is 0 (optional) or 1 (required) and its max is 1"))
		}
		if g.MaxLength < 1 || g.MaxLength > MaxOptionText || g.MinLength < 0 || g.MinLength > g.MaxLength {
			return wrap(fmt.Errorf("a text group's length is 0 ≤ min_length ≤ max_length ≤ %d, max_length at least 1", MaxOptionText))
		}
		if err := optionPrice(g.PriceMinor); err != nil {
			return wrap(err)
		}
	default:
		return wrap(fmt.Errorf("kind %q is not %s or %s", g.Kind, OptionKindChoice, OptionKindText))
	}
	if len(g.SKUs) > MaxOptionSKUs {
		return wrap(fmt.Errorf("skus lists at most %d", MaxOptionSKUs))
	}
	for _, s := range g.SKUs {
		if strings.TrimSpace(s) == "" || strings.TrimSpace(s) != s || len(s) > maxOptionProducts || !plainLine(s) {
			return wrap(fmt.Errorf("skus holds an SKU that is empty, padded or past %d bytes", maxOptionProducts))
		}
	}
	return nil
}

func optionPrice(p int64) error {
	if p < 0 || p > MaxOptionPriceMinor {
		return fmt.Errorf("a price is 0 to %d minor units, never negative (a cheaper version is a variant); got %d", MaxOptionPriceMinor, p)
	}
	return nil
}

// Required reports whether the buyer must choose in the group.
func (g OptionGroup) Required() bool { return g.Min >= 1 }

// ForSKU reports whether the group applies to the variant sku.
func (g OptionGroup) ForSKU(sku string) bool {
	return len(g.SKUs) == 0 || slices.ContainsFunc(g.SKUs, func(s string) bool { return strings.EqualFold(s, sku) })
}

// OptionsSetRequest is options.set: the calling plugin's groups on one product, replacing the ones it set before.
type OptionsSetRequest struct {
	// SKU names the product: its own SKU or any of its variants'.
	SKU string `json:"sku"`
	// Currency is the shop's (the prices' currency): a shop of another currency refuses wrong_currency.
	Currency string `json:"currency"`
	// Groups replace the caller's groups on the product, in the order the buyer reads them; [] takes them all off.
	Groups []OptionGroup `json:"groups"`
}

// Validate refuses a request no shop could keep; what the shop refuses by its own rules is the answer's Refused.
func (r OptionsSetRequest) Validate() error {
	if err := attributeText("the product's sku", r.SKU, maxOptionProducts, true); err != nil {
		return err
	}
	if err := validCurrency("the options' currency", r.Currency); err != nil {
		return err
	}
	if r.Groups == nil {
		return errors.New("nilda: groups is a list — [] takes the plugin's groups off the product")
	}
	if len(r.Groups) > MaxOptionGroups {
		return fmt.Errorf("nilda: a plugin puts at most %d option groups on a product, got %d", MaxOptionGroups, len(r.Groups))
	}
	seen := map[string]bool{}
	for _, g := range r.Groups {
		if err := g.Validate(); err != nil {
			return err
		}
		if seen[g.Key] {
			return fmt.Errorf("nilda: the option group %q is written twice", g.Key)
		}
		seen[g.Key] = true
	}
	return nil
}

// OptionsGetRequest is options.get: the caller's groups on one product.
type OptionsGetRequest struct {
	SKU string `json:"sku"`
}

// OptionsGetAnswer is options.get's answer: Found false when no product has the SKU.
type OptionsGetAnswer struct {
	Found bool `json:"found"`
	// ProductSKU is the product's own SKU; Currency the shop's.
	ProductSKU string `json:"product_sku,omitempty"`
	Currency   string `json:"currency,omitempty"`
	// PricesIncludeTax says how the shop's prices — and so the choices' prices a plugin writes — are entered: with VAT
	// in them (the EU default) or without. Answered whenever Found, groups or not (v0.89.0).
	PricesIncludeTax bool          `json:"prices_include_tax"`
	Groups           []OptionGroup `json:"groups"`
	// RecordID is the write that set the groups as they stand, "" when the caller never set any.
	RecordID string `json:"record_id,omitempty"`
}

// Validate refuses an answer that found nothing and carries groups.
func (a OptionsGetAnswer) Validate() error {
	if !a.Found && (len(a.Groups) > 0 || a.ProductSKU != "") {
		return errors.New("nilda: options.get carries a product only when it found one")
	}
	if a.Groups == nil {
		return errors.New("nilda: options.get's groups is a list, [] for none")
	}
	for _, g := range a.Groups {
		if err := g.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// The codes an options write may be refused with (OptionsWriteAnswer.Refused). A refusal is the ANSWER, never an error
// (WRITE_COMMANDS.md §7): nothing was written, nothing is kept under the key.
const (
	OptionsNoProduct     = "no_product"     // no product or variant has the SKU
	OptionsNoVariant     = "no_variant"     // a group's skus names a variant that is not the product's
	OptionsWrongCurrency = "wrong_currency" // currency is not the shop's
	// OptionsNotForKind: the product is a gift card (sold as money: nothing may be added to its price), a bundle (priced by
	// its pieces) or a pre-order, or one of its variants is sold on a subscription plan — none takes options in v1.
	OptionsNotForKind    = "not_for_kind"
	OptionsUnknownWrite  = AttributeUnknownWrite
	OptionsUndoneAlready = AttributeUndoneAlready
	OptionsReplaced      = AttributeReplaced
)

var optionsRefusals = []string{OptionsNoProduct, OptionsNoVariant, OptionsWrongCurrency, OptionsNotForKind,
	OptionsUnknownWrite, OptionsUndoneAlready, OptionsReplaced}

// OptionsRefusals returns every code an options write may be refused with, sorted.
func OptionsRefusals() []string {
	out := slices.Clone(optionsRefusals)
	slices.Sort(out)
	return out
}

// OptionsWriteAnswer is every options write's answer: the record, or the refusal.
type OptionsWriteAnswer struct {
	WriteAnswer
	Refused string `json:"refused,omitempty"`
	// Problem says, for the plugin's log, which rule a refusal broke (never shown to a buyer).
	Problem string `json:"problem,omitempty"`
	// ProductSKU is the product the groups are on, its own SKU.
	ProductSKU string `json:"product_sku,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a OptionsWriteAnswer) Validate() error {
	switch {
	case a.Refused == "" && a.RecordID == "":
		return errors.New("nilda: a write's answer names its record, or refused says why nothing was written")
	case a.Refused != "" && (a.RecordID != "" || a.Already):
		return errors.New("nilda: a refused write names no record")
	case a.Refused != "" && !slices.Contains(optionsRefusals, a.Refused):
		return fmt.Errorf("nilda: refused %q is not a code %s knows (%s)", a.Refused, ContractShopOptions, strings.Join(optionsRefusals, ", "))
	case utf8.RuneCountInString(a.Problem) > MaxOptionProblem || !plainLine(a.Problem):
		return fmt.Errorf("nilda: a refusal's problem is one plain line of at most %d characters", MaxOptionProblem)
	}
	return attributeText("record_id", a.RecordID, maxAttributeID, false)
}

// ---- the buyer's choices -------------------------------------------------------------------------------------

// BasketChoices is what a buyer CHOSE for one basket line — the same object at every door: the AddToCart JSON a widget
// posts, the shop's own forms, a visitor's agent's basket line, a draft order's line. It never carries a price.
type BasketChoices struct {
	// Options are the picks by group name (<plugin>.<group>): a choice group's values as a JSON array (a one-of group's
	// one value may be sent as a string), a text group's words as a JSON string. A group the buyer left alone is left out.
	Options map[string]json.RawMessage `json:"options,omitempty"`
	// AmountMinor is the amount picked for a line whose amount is the buyer's (ChosenAmount), in minor units of the
	// shop's currency; nil for any other line.
	AmountMinor *int64 `json:"amount_minor,omitempty"`
}

// Empty reports whether nothing was chosen.
func (c BasketChoices) Empty() bool { return len(c.Options) == 0 && c.AmountMinor == nil }

// Validate refuses choices no shop could read: too many entries, a name that is no group's name, a value that is not
// JSON or past its size, a negative amount. Whether each pick is right is ProductOptions.Pick's, and the amount's
// bounds ChosenAmount.Check's.
func (c BasketChoices) Validate() error {
	if len(c.Options) > MaxBasketChoiceEntries {
		return fmt.Errorf("nilda: a line's choices name at most %d groups", MaxBasketChoiceEntries)
	}
	for name, raw := range c.Options {
		if !optionNameRe.MatchString(name) {
			return fmt.Errorf("nilda: %q is not an option group's name (<plugin>.<group>)", name)
		}
		if len(raw) > maxBasketChoiceBytes || !json.Valid(raw) {
			return fmt.Errorf("nilda: the choice for %s is not JSON of at most %d bytes", name, maxBasketChoiceBytes)
		}
	}
	if c.AmountMinor != nil && *c.AmountMinor < 0 {
		return errors.New("nilda: a chosen amount is never negative")
	}
	return nil
}

// ProductOptionGroup is one group as the shop keeps it on a product: the group and the plugin that wrote it.
type ProductOptionGroup struct {
	Plugin string `json:"plugin"`
	OptionGroup
}

// Name is the group's name on the wire and in the order: <plugin>.<key>.
func (g ProductOptionGroup) Name() string { return g.Plugin + "." + g.Key }

// ProductOptions is every group on one product, in the order the buyer reads them.
type ProductOptions []ProductOptionGroup

// The codes a pick may be refused with (OptionPickError.Code). The shop writes the sentence in the buyer's language;
// the SDK holds no human words.
const (
	OptionPickRequired  = "required"     // a required group (min ≥ 1) has no pick
	OptionPickTooFew    = "too_few"      // fewer picks than the group's min
	OptionPickTooMany   = "too_many"     // more units than the group's max, or one choice more times than its max_qty
	OptionPickNotChoice = "not_a_choice" // a value that is not one of the group's choices
	OptionPickNotOffer  = "not_offered"  // a group the product does not have, or one limited to other variants
	OptionPickTooShort  = "too_short"    // a text below min_length
	OptionPickTooLong   = "too_long"     // a text past max_length
	OptionPickType      = "type"         // not a list of values for a choice group, not a string for a text group
)

// OptionPickError is one pick refused: the group (its name, <plugin>.<key>) and why.
type OptionPickError struct {
	Group string
	Code  string
}

func (e *OptionPickError) Error() string { return fmt.Sprintf("nilda: option %s: %s", e.Group, e.Code) }

// PickedChoice is one choice the buyer picked, as the order keeps it: PriceMinor is ONE unit's, Qty how many units.
type PickedChoice struct {
	Value      string            `json:"value"`
	Label      map[string]string `json:"label"`
	PriceMinor int64             `json:"price_minor"`
	Qty        int               `json:"qty"`
}

// PickedOption is one group the buyer chose in: its name and words, the choices picked or the words typed, and what
// the group adds to one unit.
type PickedOption struct {
	Group   string            `json:"group"` // <plugin>.<key>
	Kind    string            `json:"kind"`
	Label   map[string]string `json:"label"`
	Choices []PickedChoice    `json:"choices,omitempty"`
	Text    string            `json:"text,omitempty"`
	// PriceMinor is what this group adds to one unit of the line: each choice's price times its Qty, or a text group's price.
	PriceMinor int64 `json:"price_minor"`
}

// PickedOptions is what Pick found: each group chosen in, in the product's order, and what they add to one unit.
type PickedOptions struct {
	Groups    []PickedOption `json:"groups"`
	UnitMinor int64          `json:"unit_minor"`
}

// Key is a short, stable name for what was picked — the same for the same picks however they were sent (the order of
// the groups and of a group's values does not matter), different for any other: two basket lines of one variant are
// one line exactly when their keys and their chosen amounts are equal. "" for no pick.
func (p PickedOptions) Key() string {
	if len(p.Groups) == 0 {
		return ""
	}
	type part struct {
		G string   `json:"g"`
		V []string `json:"v,omitempty"`
		T string   `json:"t,omitempty"`
	}
	parts := make([]part, 0, len(p.Groups))
	for _, g := range p.Groups {
		pt := part{G: g.Group, T: g.Text}
		for _, c := range g.Choices {
			for range max(c.Qty, 1) {
				pt.V = append(pt.V, c.Value)
			}
		}
		sort.Strings(pt.V)
		parts = append(parts, pt)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].G < parts[j].G })
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// Choices is the BasketChoices options that pick exactly this again: what the shop keeps on an order line so "buy
// again" and a restored basket choose the same.
func (p PickedOptions) Choices() map[string]json.RawMessage {
	if len(p.Groups) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(p.Groups))
	for _, g := range p.Groups {
		var raw []byte
		if g.Kind == OptionKindText {
			raw, _ = json.Marshal(g.Text)
		} else {
			vals := make([]string, 0, len(g.Choices))
			for _, c := range g.Choices {
				for range max(c.Qty, 1) {
					vals = append(vals, c.Value)
				}
			}
			raw, _ = json.Marshal(vals)
		}
		out[g.Group] = raw
	}
	return out
}

// Pick is THE ONE RULE for a buyer's options on one line of the variant sku — the shop runs it at every door that adds a
// line and again whenever it prices the basket, a kit runs the same: each chosen group must be one the product has for
// that variant; a choice group's picks are values of its choices, each at most its max_qty times, between the group's min
// and max units; a text
// group's words are one plain line within its lengths ("" is no pick); every required group of the variant is chosen.
// It answers the picks in the product's order with their prices and labels, or the first *OptionPickError.
func (po ProductOptions) Pick(sku string, chosen map[string]json.RawMessage) (PickedOptions, error) {
	byName := make(map[string]ProductOptionGroup, len(po))
	for _, g := range po {
		byName[g.Name()] = g
	}
	for name := range chosen {
		g, ok := byName[name]
		if !ok || !g.ForSKU(sku) {
			return PickedOptions{}, &OptionPickError{Group: name, Code: OptionPickNotOffer}
		}
	}
	out := PickedOptions{Groups: []PickedOption{}}
	for _, g := range po {
		if !g.ForSKU(sku) {
			continue
		}
		raw, given := chosen[g.Name()]
		picked, chose, err := g.pick(raw, given)
		if err != nil {
			return PickedOptions{}, err
		}
		if !chose {
			if g.Required() {
				return PickedOptions{}, &OptionPickError{Group: g.Name(), Code: OptionPickRequired}
			}
			continue
		}
		out.Groups = append(out.Groups, picked)
		out.UnitMinor += picked.PriceMinor
	}
	return out, nil
}

// pick reads one group's choice; any is false for "nothing chosen".
func (g ProductOptionGroup) pick(raw json.RawMessage, given bool) (PickedOption, bool, error) {
	refuse := func(code string) (PickedOption, bool, error) {
		return PickedOption{}, false, &OptionPickError{Group: g.Name(), Code: code}
	}
	raw = bytes.TrimSpace(raw)
	if !given || len(raw) == 0 || string(raw) == "null" {
		return PickedOption{}, false, nil
	}
	p := PickedOption{Group: g.Name(), Kind: g.Kind, Label: g.Label}
	if g.Kind == OptionKindText {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return refuse(OptionPickType)
		}
		// A long group is typed in a textarea: its line breaks are kept as spaces, the words one plain text.
		if g.Long {
			text = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(text)
		}
		if !plainLine(text) {
			return refuse(OptionPickType)
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return PickedOption{}, false, nil
		}
		switch n := utf8.RuneCountInString(text); {
		case n < g.MinLength:
			return refuse(OptionPickTooShort)
		case n > g.MaxLength:
			return refuse(OptionPickTooLong)
		}
		p.Text, p.PriceMinor = text, g.PriceMinor
		return p, true, nil
	}
	var values []string
	if raw[0] == '"' {
		var one string
		if err := json.Unmarshal(raw, &one); err != nil {
			return refuse(OptionPickType)
		}
		values = []string{one}
	} else if err := json.Unmarshal(raw, &values); err != nil {
		return refuse(OptionPickType)
	}
	if len(values) == 0 {
		return PickedOption{}, false, nil
	}
	// A value sent n times is n units of that choice (the units count toward min and max).
	seen := map[string]int{}
	for _, v := range values {
		seen[v]++
	}
	switch {
	case len(values) > g.Max:
		return refuse(OptionPickTooMany)
	case len(values) < g.Min:
		return refuse(OptionPickTooFew)
	}
	// In the group's own order, so the order line reads as the plugin wrote the group.
	for _, c := range g.Choices {
		n, ok := seen[c.Value]
		if !ok {
			continue
		}
		if n > c.maxQty() {
			return refuse(OptionPickTooMany)
		}
		p.Choices = append(p.Choices, PickedChoice{Value: c.Value, Label: c.Label, PriceMinor: c.PriceMinor, Qty: n})
		p.PriceMinor += c.PriceMinor * int64(n)
		delete(seen, c.Value)
	}
	if len(seen) > 0 {
		return refuse(OptionPickNotChoice)
	}
	return p, true, nil
}

// ---- the buyer-chosen amount ---------------------------------------------------------------------------------

// The buyer-chosen amount's bounds.
const (
	// MaxChosenAmountMinor is the most any buyer-chosen amount may be, in minor units whatever the currency
	// (1,000,000.00 in a two-decimal one).
	MaxChosenAmountMinor = 1_000_000_00
	// MaxChosenAmountPresets is how many preset amounts a picker shows.
	MaxChosenAmountPresets = 6
)

// ChosenAmount is a variant's buyer-chosen amount, a setting of the shop: pay what you want, a donation, a tip. The
// variant's price is not charged; the amount the buyer picks is the line's unit price, read the way the shop's prices
// are read (with tax when they include it) and taxed at the variant's tax class. No discount takes money off it.
type ChosenAmount struct {
	On bool `json:"on"`
	// MinMinor and MaxMinor are the least and the most a buyer may pay for one unit: 1 ≤ min ≤ max ≤ MaxChosenAmountMinor.
	MinMinor int64 `json:"min_minor"`
	MaxMinor int64 `json:"max_minor"`
	// SuggestedMinor is the amount drawn filled in, within the bounds and on the step; 0 is none.
	SuggestedMinor int64 `json:"suggested_minor,omitempty"`
	// PresetsMinor are at most MaxChosenAmountPresets buttons, each within the bounds and on the step, rising.
	PresetsMinor []int64 `json:"presets_minor,omitempty"`
	// StepMinor: the amount is a whole multiple of it (100: whole euros); MinMinor and MaxMinor are too. ≥ 1.
	StepMinor int64 `json:"step_minor"`
	// Label is the heading the buyer reads, per language ("Name your price", "Your donation", "Add a tip"); empty, the
	// shop's own words.
	Label map[string]string `json:"label,omitempty"`
}

// DefaultChosenAmount is the setting before the owner changes anything: off, 1.00 to 1,000.00 (in a two-decimal
// currency), any cent, no suggestion and no presets.
func DefaultChosenAmount() ChosenAmount {
	return ChosenAmount{MinMinor: 100, MaxMinor: 100_000, StepMinor: 1}
}

// Percent is pct % of base (the basket's goods, in minor units) as an amount this setting takes: half-up to the minor
// unit, then half-up to the nearest whole step; ok is false when it falls outside the bounds (a picker does not draw it).
// The one rule a shop and a plugin's tests share for a tip's percentage presets (AttributeLineOffer.PresetsPercent).
func (a ChosenAmount) Percent(baseMinor int64, pct int) (int64, bool) {
	if baseMinor <= 0 || pct < 1 || pct > 100 || baseMinor > MaxChosenAmountMinor*100 {
		return 0, false
	}
	raw := (baseMinor*int64(pct) + 50) / 100
	step := max(a.StepMinor, 1)
	amount := (raw + step/2) / step * step
	return amount, amount >= 1 && amount >= a.MinMinor && amount <= a.MaxMinor
}

// Validate refuses a setting no picker could honour.
func (a ChosenAmount) Validate() error {
	switch {
	case a.StepMinor < 1:
		return errors.New("nilda: a chosen amount's step is at least 1 minor unit")
	case a.MinMinor < 1 || a.MaxMinor < a.MinMinor || a.MaxMinor > MaxChosenAmountMinor:
		return fmt.Errorf("nilda: a chosen amount's bounds are 1 ≤ min ≤ max ≤ %d minor units; got %d and %d", MaxChosenAmountMinor,
			a.MinMinor, a.MaxMinor)
	case a.MinMinor%a.StepMinor != 0 || a.MaxMinor%a.StepMinor != 0:
		return errors.New("nilda: a chosen amount's min and max are whole multiples of its step")
	case a.SuggestedMinor != 0 && a.Check(a.SuggestedMinor) != nil:
		return errors.New("nilda: a chosen amount's suggestion is within its bounds and on its step")
	case len(a.PresetsMinor) > MaxChosenAmountPresets:
		return fmt.Errorf("nilda: a chosen amount has at most %d presets", MaxChosenAmountPresets)
	}
	for i, p := range a.PresetsMinor {
		if a.Check(p) != nil {
			return errors.New("nilda: each preset is within the bounds and on the step")
		}
		if i > 0 && p <= a.PresetsMinor[i-1] {
			return errors.New("nilda: the presets rise, none twice")
		}
	}
	return attributeWords("label", a.Label, MaxOptionLabel, false)
}

// The codes an amount may be refused with (ChosenAmountError.Code).
const (
	ChosenAmountTooSmall  = "too_small" // below min
	ChosenAmountTooLarge  = "too_large" // above max
	ChosenAmountOffStep   = "off_step"  // not a whole multiple of the step
	ChosenAmountNotOn     = "not_on"    // an amount for an item whose amount is not the buyer's
	ChosenAmountMissing   = "missing"   // no amount for an item whose amount is the buyer's
	ChosenAmountMalformed = "malformed" // typed text that is no amount, or with more decimals than the currency has
)

// ChosenAmountError is one amount refused, and why.
type ChosenAmountError struct{ Code string }

func (e *ChosenAmountError) Error() string { return "nilda: the chosen amount is refused: " + e.Code }

// Check is THE ONE RULE for an amount the buyer picked: within the bounds and on the step. The shop runs it at every door
// that adds such a line and again whenever it prices the basket.
func (a ChosenAmount) Check(amountMinor int64) error {
	switch {
	case amountMinor < a.MinMinor:
		return &ChosenAmountError{Code: ChosenAmountTooSmall}
	case amountMinor > a.MaxMinor:
		return &ChosenAmountError{Code: ChosenAmountTooLarge}
	case a.StepMinor > 0 && amountMinor%a.StepMinor != 0:
		return &ChosenAmountError{Code: ChosenAmountOffStep}
	}
	return nil
}

// ParseBuyerAmount reads an amount a buyer typed into minor units of currency: "12.50", "12,50", "12". It REFUSES
// rather than rounds — more decimals than the currency has, a sign, a thousands separator, two separators — with a
// *ChosenAmountError of code malformed: what the buyer pays is what they typed, or nothing.
func ParseBuyerAmount(text, currency string) (int64, error) {
	s := strings.TrimSpace(text)
	if strings.Count(s, ",")+strings.Count(s, ".") > 1 {
		return 0, &ChosenAmountError{Code: ChosenAmountMalformed}
	}
	n, err := ParseMinor(strings.Replace(s, ",", ".", 1), currency)
	if err != nil {
		return 0, &ChosenAmountError{Code: ChosenAmountMalformed}
	}
	return n, nil
}

// ---- drawing the choices: CommerceEndpoints.ItemOptions -------------------------------------------------------------

// ShownOptionChoice is one choice as a widget draws it: the price as THIS viewer pays it.
type ShownOptionChoice struct {
	Value           string `json:"value"`
	Label           string `json:"label"`
	ShownPriceMinor int64  `json:"shown_price_minor"`
	Default         bool   `json:"default,omitempty"`
	// MaxQty is how many units of it one line takes (OptionChoice.MaxQty, ≥ 1): a widget draws a stepper above 1.
	MaxQty int `json:"max_qty,omitempty"`
}

// ShownOptionGroup is one group as a widget draws it, in the visitor's language.
type ShownOptionGroup struct {
	Group     string              `json:"group"` // <plugin>.<key>, the name the pick is posted under
	Kind      string              `json:"kind"`
	Label     string              `json:"label"`
	Help      string              `json:"help,omitempty"`
	Min       int                 `json:"min"`
	Max       int                 `json:"max"`
	Choices   []ShownOptionChoice `json:"choices,omitempty"`
	MinLength int                 `json:"min_length,omitempty"`
	MaxLength int                 `json:"max_length,omitempty"`
	// Long draws a text group as several lines (OptionGroup.Long).
	Long bool `json:"long,omitempty"`
	// ShownPriceMinor is a text group's price as this viewer pays it.
	ShownPriceMinor int64 `json:"shown_price_minor,omitempty"`
}

// ShownChosenAmount is a buyer-chosen amount's picker, in the visitor's language.
type ShownChosenAmount struct {
	MinMinor       int64   `json:"min_minor"`
	MaxMinor       int64   `json:"max_minor"`
	SuggestedMinor int64   `json:"suggested_minor,omitempty"`
	PresetsMinor   []int64 `json:"presets_minor,omitempty"`
	StepMinor      int64   `json:"step_minor"`
	Label          string  `json:"label"`
}

// ItemOptionsAnswer is CommerceEndpoints.ItemOptions' 200 answer for one SKU: what a widget draws for the item — its option
// groups with each price as this viewer pays it, and the item's buyer-chosen amount when it has one. Groups is [] for
// an item with none.
type ItemOptionsAnswer struct {
	SKU      string             `json:"sku"`
	Currency string             `json:"currency"`
	Groups   []ShownOptionGroup `json:"groups"`
	Amount   *ShownChosenAmount `json:"amount,omitempty"`
}

// MaxItemOptionsBody bounds an item options answer in bytes.
const MaxItemOptionsBody = 256 << 10

// Validate refuses an answer a widget could not draw truthfully.
func (a ItemOptionsAnswer) Validate() error {
	if err := attributeText("the item's sku", a.SKU, maxOptionProducts, true); err != nil {
		return err
	}
	if err := validCurrency("the answer's currency", a.Currency); err != nil {
		return err
	}
	if a.Groups == nil {
		return errors.New(`nilda: an item options answer's "groups" is a list, [] for none`)
	}
	for _, g := range a.Groups {
		if !optionNameRe.MatchString(g.Group) || (g.Kind != OptionKindChoice && g.Kind != OptionKindText) {
			return fmt.Errorf("nilda: a shown group is named <plugin>.<key> and is a choice or a text group; got %q, %q", g.Group, g.Kind)
		}
		if strings.TrimSpace(g.Label) == "" || !plainLine(g.Label) || !plainLine(g.Help) {
			return fmt.Errorf("nilda: the shown group %s has a one-line label", g.Group)
		}
		for _, c := range g.Choices {
			if c.ShownPriceMinor < 0 || !plainLine(c.Label) || !optionValueRe.MatchString(c.Value) {
				return fmt.Errorf("nilda: a choice of %s has a value, a one-line label and a price of at least 0", g.Group)
			}
		}
		if g.ShownPriceMinor < 0 {
			return fmt.Errorf("nilda: the shown group %s has a price of at least 0", g.Group)
		}
	}
	if a.Amount != nil {
		set := ChosenAmount{On: true, MinMinor: a.Amount.MinMinor, MaxMinor: a.Amount.MaxMinor, SuggestedMinor: a.Amount.SuggestedMinor,
			PresetsMinor: a.Amount.PresetsMinor, StepMinor: a.Amount.StepMinor}
		if err := set.Validate(); err != nil {
			return err
		}
		if !plainLine(a.Amount.Label) {
			return errors.New("nilda: a chosen amount's label is one plain line")
		}
	}
	return nil
}

// DecodeItemOptionsAnswer reads a ItemOptions endpoint's 200 body — at most MaxItemOptionsBody bytes, one JSON object — and
// validates it.
func DecodeItemOptionsAnswer(body io.Reader) (ItemOptionsAnswer, error) {
	raw, err := io.ReadAll(io.LimitReader(body, MaxItemOptionsBody+1))
	if err != nil {
		return ItemOptionsAnswer{}, err
	}
	if len(raw) > MaxItemOptionsBody {
		return ItemOptionsAnswer{}, fmt.Errorf("nilda: an item options answer is at most %d bytes", MaxItemOptionsBody)
	}
	var a ItemOptionsAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return ItemOptionsAnswer{}, fmt.Errorf("nilda: an item options answer is one JSON object: %w", err)
	}
	return a, a.Validate()
}

// ---- the contract's two sides ---------------------------------------------------------------------------------

// OptionsProvider is the shop. Each write is answered through the shop's one write-command helper (WRITE_COMMANDS.md §3).
type OptionsProvider interface {
	SetOptions(ctx context.Context, req OptionsSetRequest) (OptionsWriteAnswer, error)
	UndoOptions(ctx context.Context, req UndoInput) (OptionsWriteAnswer, error)
	ProductOptionsOf(ctx context.Context, req OptionsGetRequest) (OptionsGetAnswer, error)
}

// OptionsMethods are the shop's options methods, each checking the request before the shop sees it and the answer
// before it leaves.
func OptionsMethods(p OptionsProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractShopOptions, OptionsSet, func(ctx context.Context, req OptionsSetRequest) (OptionsWriteAnswer, error) {
			if err := req.Validate(); err != nil {
				return OptionsWriteAnswer{}, err
			}
			return checkedOptions(p.SetOptions(ctx, req))
		}),
		Serves(ContractShopOptions, OptionsUndo, func(ctx context.Context, req UndoInput) (OptionsWriteAnswer, error) {
			if err := attributeText("record_id", req.RecordID, maxAttributeID, true); err != nil {
				return OptionsWriteAnswer{}, err
			}
			return checkedOptions(p.UndoOptions(ctx, req))
		}),
		Serves(ContractShopOptions, OptionsGet, func(ctx context.Context, req OptionsGetRequest) (OptionsGetAnswer, error) {
			if err := attributeText("the product's sku", req.SKU, maxOptionProducts, true); err != nil {
				return OptionsGetAnswer{}, err
			}
			a, err := p.ProductOptionsOf(ctx, req)
			if err != nil {
				return a, err
			}
			return a, a.Validate()
		}),
	}
}

func checkedOptions(a OptionsWriteAnswer, err error) (OptionsWriteAnswer, error) {
	if err != nil {
		return a, err
	}
	return a, a.Validate()
}

// ---- an options plugin's side ---------------------------------------------------------------------------------

// SetProductOptions asks the shop to put the caller's groups on one product, replacing the ones it set before. key is
// derived from what the write is FOR ("options-<product sku>-<the plugin's own revision>"), never random: a retry with it
// is answered with the first write.
func (s *Services) SetProductOptions(ctx context.Context, key string, req OptionsSetRequest) (OptionsWriteAnswer, error) {
	if err := req.Validate(); err != nil {
		return OptionsWriteAnswer{}, err
	}
	return optionsCall(ctx, s, OptionsSet, key, req)
}

// UndoProductOptions takes back one options.set this plugin made: the groups it replaced return.
func (s *Services) UndoProductOptions(ctx context.Context, key, recordID string) (OptionsWriteAnswer, error) {
	return optionsCall(ctx, s, OptionsUndo, key, UndoInput{RecordID: recordID})
}

// ProductOptionsOf reads the caller's groups on one product as the shop keeps them.
func (s *Services) ProductOptionsOf(ctx context.Context, sku string) (OptionsGetAnswer, error) {
	res, err := s.Call(ctx, ContractShopOptions, OptionsGet, OptionsGetRequest{SKU: sku}, ServiceCallOptions{})
	if err != nil {
		return OptionsGetAnswer{}, err
	}
	if len(res.Answers) == 0 {
		return OptionsGetAnswer{}, fmt.Errorf("nilda: no shop answered %s %s", ContractShopOptions, OptionsGet)
	}
	var a OptionsGetAnswer
	if err := res.Answers[0].Decode(&a); err != nil {
		return OptionsGetAnswer{}, err
	}
	return a, a.Validate()
}

func optionsCall(ctx context.Context, s *Services, method, key string, req any) (OptionsWriteAnswer, error) {
	if strings.TrimSpace(key) == "" {
		return OptionsWriteAnswer{}, errors.New("nilda: a write into the shop needs an idempotency key — derive it from what the write is for")
	}
	res, err := s.Call(ctx, ContractShopOptions, method, req, ServiceCallOptions{IdempotencyKey: key})
	if err != nil {
		return OptionsWriteAnswer{}, err
	}
	if len(res.Answers) == 0 {
		return OptionsWriteAnswer{}, fmt.Errorf("nilda: no shop answered %s %s", ContractShopOptions, method)
	}
	var a OptionsWriteAnswer
	if err := res.Answers[0].Decode(&a); err != nil {
		return OptionsWriteAnswer{}, err
	}
	return a, a.Validate()
}
