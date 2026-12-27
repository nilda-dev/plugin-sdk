package nilda

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SOMEBODY ELSE WORKS OUT AN ORDER'S SALES TAX (door D4, tax.provider/v1, TAX_PROVIDER.md). EXPERIMENTAL.
//
// A US sales tax depends on the street, the product and the day, so a table of rates cannot hold it. A plugin that
// connects a tax service on the merchant's own account `provides` this contract; the shop `uses` it, for the places the
// plugin names and only where the owner chose it. The shop's own tax table answers everywhere else.
//
//	quote    before an order: the tax on these amounts, sent to this address
//	commit   once the sale stands: record exactly the tax that was quoted and charged
//	reverse  once money went back: take the refunded part off the record
//
// THE SHOP CHARGES WHAT IT SHOWED. A commit records and can change no amount, and an order placed never changes because a
// rate or a provider did. A provider that does not answer is not a zero: the shop refuses the address (`block`).

// ContractTaxProvider is the contract's name.
const ContractTaxProvider = "tax.provider/v1"

// Its methods.
const (
	TaxProviderDescribe = "describe"
	TaxProviderQuote    = "quote"
	TaxProviderCommit   = "commit"
	TaxProviderReverse  = "reverse"
)

// TaxProviderCountries are the countries a provider may answer for. VAT is the shop's own (its table, the buyer's own
// rates, the reverse charge), so a provider never answers for a country that charges it.
func TaxProviderCountries() []string { return []string{"US"} }

// What a quote is.
const (
	// TaxQuoted: the answer holds the tax, which may be zero.
	TaxQuoted = "ok"
	// TaxAddressInvalid: the service cannot place the address; the buyer is asked to check it.
	TaxAddressInvalid = "address_invalid"
	// TaxUnsupported: the service has no answer for this basket or place, now or later. Never a zero.
	TaxUnsupported = "unsupported"
	// TaxUnavailable: not now — the service did not answer, or refuses the merchant's credentials.
	TaxUnavailable = "unavailable"
)

// What a commit or a reversal came to.
const (
	// TaxRecorded: the service has it. RecordID names it.
	TaxRecorded = "recorded"
	// TaxNotNow: ask again with the same key. Nothing was recorded, or asking again finds what was.
	TaxNotNow = "unavailable"
	// TaxRecordRefused: it is not recorded and asking again changes nothing; Code says why and a person must look.
	TaxRecordRefused = "refused"
)

// Why a record was refused.
const (
	TaxCodeQuoteGone     = "quote_gone"     // the service no longer has the quote: it expired, or is another account's
	TaxCodeAmounts       = "amounts"        // what is asked is not what was quoted, or more than the record has left
	TaxCodeTooMany       = "too_many"       // the service takes no further reversal of this record
	TaxCodeUnknownRecord = "unknown_record" // the service has no such record
	// TaxCodeUncertain: the service may hold the record and will not say under which id. The one refusal that is not "no".
	TaxCodeUncertain = "uncertain"
	TaxCodeOther     = "other"
)

var taxRecordCodes = []string{TaxCodeQuoteGone, TaxCodeAmounts, TaxCodeTooMany, TaxCodeUnknownRecord, TaxCodeUncertain, TaxCodeOther}

// TaxRecordCodes is every code a refused record may carry.
func TaxRecordCodes() []string { return slices.Clone(taxRecordCodes) }

// Why a provider is not ready (TaxProviderDescription.NotReady).
const (
	TaxNotConnected       = "not_connected"       // the owner has not connected the service
	TaxCredentialsRefused = "credentials_refused" // the service refuses what they connected it with
	TaxSetupIncomplete    = "setup_incomplete"    // the service itself lacks something, its own settings say what
)

var taxNotReady = []string{TaxNotConnected, TaxCredentialsRefused, TaxSetupIncomplete}

// The contract's bounds.
const (
	// MaxTaxLines is the most lines in a quote.
	MaxTaxLines = 500
	// MaxTaxFees is the most fees in a quote.
	MaxTaxFees = 50
	// MaxTaxParts is the most taxes on one item: a state's, its county's, its city's and each district's.
	MaxTaxParts = 30
	// TaxQuoteBudget is how long a provider has for one quote. One that runs out of it answers TaxUnavailable.
	TaxQuoteBudget = 4 * time.Second
	// TaxRecordBudget is how long a provider has for one commit or reversal. One that runs out of it answers TaxNotNow.
	TaxRecordBudget = 12 * time.Second

	maxTaxText   = 300
	maxTaxRef    = 200
	maxTaxAmount = 1_000_000_000_000
)

// ---- describe ----------------------------------------------------------------------------------------------------

// TaxPlace is where a provider answers: a country, or one of its regions.
type TaxPlace struct {
	Country string `json:"country"`
	// Region is the region's own code without the country's ("CA"); "" is the whole country.
	Region string `json:"region,omitempty"`
}

// TaxProviderDescription is what a provider says of itself.
type TaxProviderDescription struct {
	// Name is the service's name, as the owner reads it: "Stripe Tax".
	Name   string     `json:"name"`
	Places []TaxPlace `json:"places"`
	// Ready: it can answer a quote now. NotReady says why it cannot.
	Ready    bool   `json:"ready"`
	NotReady string `json:"not_ready,omitempty"`
	// Test: connected with test credentials, so nothing it records is a real tax record.
	Test bool `json:"test,omitempty"`
}

// Validate refuses a description that names no place, or a place no provider may answer for.
func (d TaxProviderDescription) Validate() error {
	if err := attributeText("the tax service's name", d.Name, maxTaxRef, true); err != nil {
		return err
	}
	switch {
	case len(d.Places) == 0 || len(d.Places) > 100:
		return errors.New("nilda: a tax provider names 1 to 100 places it answers for")
	case d.Ready && d.NotReady != "":
		return errors.New("nilda: a tax provider that is ready does not say why it is not")
	case !d.Ready && !slices.Contains(taxNotReady, d.NotReady):
		return fmt.Errorf("nilda: a tax provider that is not ready says why: one of %v", taxNotReady)
	}
	for _, p := range d.Places {
		if !slices.Contains(TaxProviderCountries(), p.Country) {
			return fmt.Errorf("nilda: a tax provider answers only for %v; %q is the shop's own to work out", TaxProviderCountries(), p.Country)
		}
		if err := attributeText("a place's region", p.Region, 10, false); err != nil {
			return err
		}
	}
	return nil
}

// Covers is whether the provider answers for a country's region, by the region's code.
func (d TaxProviderDescription) Covers(country, region string) bool {
	return slices.ContainsFunc(d.Places, func(p TaxPlace) bool {
		return strings.EqualFold(p.Country, country) && (p.Region == "" || strings.EqualFold(p.Region, region))
	})
}

// ---- quote -------------------------------------------------------------------------------------------------------

// TaxAddress is where something is sent to or from. It holds nobody's name, email or phone: a tax needs none.
type TaxAddress struct {
	Country string `json:"country"`
	// Region is the state's code ("WA"); "" when the shop has none, and the postal code says it.
	Region     string `json:"region,omitempty"`
	City       string `json:"city,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	Line1      string `json:"line1,omitempty"`
}

func (a TaxAddress) validate(what string) error {
	if err := validCountry(what+"'s country", a.Country); err != nil {
		return err
	}
	return errors.Join(attributeText(what+"'s region", a.Region, maxTaxRef, false), attributeText(what+"'s city", a.City, maxTaxText, false),
		attributeText(what+"'s postal code", a.PostalCode, 20, false), attributeText(what+"'s street", a.Line1, maxTaxText, false))
}

// TaxQuoteLine is one line of a basket.
type TaxQuoteLine struct {
	// Key names the line in the answer and, later, in a reversal.
	Key      string `json:"key"`
	Quantity int64  `json:"quantity"`
	// AmountMinor is what the whole line costs after every discount, tax inside it when PricesIncludeTax.
	AmountMinor int64 `json:"amount_minor"`
	// TaxClass is the shop's own class of the item, "" for its standard one: the owner says in the provider what each is.
	TaxClass string `json:"tax_class,omitempty"`
	// Goods: a thing, sent or collected. False for a download or a service.
	Goods bool `json:"goods,omitempty"`
	// NotTaxed: the merchant sells the item without tax everywhere. Its tax is zero, and its sale is still recorded.
	NotTaxed bool `json:"not_taxed,omitempty"`
}

// TaxQuoteFee is a taxable fee of the order.
type TaxQuoteFee struct {
	Key         string `json:"key"`
	AmountMinor int64  `json:"amount_minor"`
	TaxClass    string `json:"tax_class,omitempty"`
}

// TaxQuoteRequest asks for the tax on a basket.
type TaxQuoteRequest struct {
	Currency string `json:"currency"`
	// PricesIncludeTax: every amount is what the buyer pays, tax inside it. False: the tax comes on top.
	PricesIncludeTax bool `json:"prices_include_tax,omitempty"`
	// BuyerExempt: the owner made the buyer exempt. With prices before tax every tax is zero. With prices that include it
	// the answer is the tax the prices hold, which the shop takes off them; what is recorded is an exempt sale of the rest.
	BuyerExempt bool       `json:"buyer_exempt,omitempty"`
	To          TaxAddress `json:"to"`
	// From is where the goods leave from, when the shop knows it; some states tax by it.
	From *TaxAddress `json:"from,omitempty"`
	// SoldAt is the day whose rules count, for a sale that was made before: an order being edited. Absent: now. A provider
	// that cannot look that far back answers TaxUnsupported, never today's rules.
	SoldAt *time.Time     `json:"sold_at,omitempty"`
	Lines  []TaxQuoteLine `json:"lines"`
	// Shipping is the delivery's price; present, also at zero, whenever something is delivered.
	Shipping *int64        `json:"shipping_minor,omitempty"`
	Fees     []TaxQuoteFee `json:"fees,omitempty"`
}

// Validate refuses a request no provider could answer.
func (r TaxQuoteRequest) Validate() error {
	if err := errors.Join(taxCurrency("the quote's currency", r.Currency), r.To.validate("the destination")); err != nil {
		return err
	}
	if !slices.Contains(TaxProviderCountries(), r.To.Country) {
		return fmt.Errorf("nilda: a tax quote is for %v; the tax in %q is the shop's own to work out", TaxProviderCountries(), r.To.Country)
	}
	if r.From != nil {
		if err := r.From.validate("the origin"); err != nil {
			return err
		}
	}
	if len(r.Lines) == 0 || len(r.Lines) > MaxTaxLines || len(r.Fees) > MaxTaxFees {
		return fmt.Errorf("nilda: a tax quote has 1 to %d lines and at most %d fees", MaxTaxLines, MaxTaxFees)
	}
	seen := map[string]bool{}
	for _, l := range r.Lines {
		if err := errors.Join(attributeText("a line's key", l.Key, maxTaxRef, true), attributeText("a line's tax class", l.TaxClass, maxTaxRef, false),
			taxAmount("a line", l.AmountMinor)); err != nil {
			return err
		}
		if l.Quantity < 1 || seen[l.Key] {
			return fmt.Errorf("nilda: the line %s is there once, with a quantity", l.Key)
		}
		seen[l.Key] = true
	}
	seen = map[string]bool{}
	for _, f := range r.Fees {
		if err := errors.Join(attributeText("a fee's key", f.Key, maxTaxRef, true), attributeText("a fee's tax class", f.TaxClass, maxTaxRef, false),
			taxAmount("a fee", f.AmountMinor)); err != nil {
			return err
		}
		if seen[f.Key] {
			return fmt.Errorf("nilda: the fee %s is there twice", f.Key)
		}
		seen[f.Key] = true
	}
	if r.Shipping != nil {
		return taxAmount("the delivery", *r.Shipping)
	}
	return nil
}

// taxCurrency holds a currency to its code in capitals: the shop and the provider compare them as written.
func taxCurrency(what, c string) error {
	if c != strings.ToUpper(c) {
		return fmt.Errorf("nilda: %s is an ISO 4217 code in capitals, got %q", what, c)
	}
	return validCurrency(what, c)
}

func taxAmount(what string, v int64) error {
	if v < 0 || v > maxTaxAmount {
		return fmt.Errorf("nilda: the amount of %s is not below 0, and is one a shop could mean", what)
	}
	return nil
}

// TaxPart is one authority's tax on an item.
type TaxPart struct {
	// Name is what the buyer reads: "Washington sales tax", "Seattle sales tax".
	Name string `json:"name"`
	// RatePercent is the rate as a decimal, "6.5"; "0" for a flat amount, such as a state's delivery fee.
	RatePercent string `json:"rate_percent"`
	AmountMinor int64  `json:"amount_minor"`
}

var taxRate = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,8})?$`)

// TaxedItem is the tax on one line, on the delivery or on a fee. Its parts add up to it.
type TaxedItem struct {
	// Key is the line's or the fee's; "" for the delivery.
	Key      string    `json:"key,omitempty"`
	TaxMinor int64     `json:"tax_minor"`
	Parts    []TaxPart `json:"parts,omitempty"`
}

func (t TaxedItem) validate(amount int64, inclusive bool) error {
	if len(t.Parts) > MaxTaxParts {
		return fmt.Errorf("nilda: an item has at most %d taxes", MaxTaxParts)
	}
	var sum int64
	for _, p := range t.Parts {
		if err := errors.Join(attributeText("a tax's name", p.Name, maxTaxRef, true), taxAmount("a tax", p.AmountMinor)); err != nil {
			return err
		}
		rate, ok := new(big.Rat).SetString(p.RatePercent)
		if !taxRate.MatchString(p.RatePercent) || !ok || rate.Cmp(big.NewRat(100, 1)) > 0 {
			return fmt.Errorf("nilda: the rate %q of %s is a decimal from 0 to 100", p.RatePercent, p.Name)
		}
		// Ten times what the rate makes of the price, and a hundred units over, is no rounding and no tax on another base: it is
		// a mistake of units, a hundredfold, that a buyer would be charged.
		most := new(big.Rat).Mul(rate, new(big.Rat).SetInt64(amount))
		if most.Quo(most, big.NewRat(10, 1)).Add(most, big.NewRat(100, 1)); rate.Sign() > 0 && new(big.Rat).SetInt64(p.AmountMinor).Cmp(most) > 0 {
			return fmt.Errorf("nilda: %d of tax is not %s percent of %d", p.AmountMinor, p.RatePercent, amount)
		}
		sum += p.AmountMinor
	}
	switch {
	case sum != t.TaxMinor:
		return fmt.Errorf("nilda: the taxes on %q add up to %d, not to its %d", t.Key, sum, t.TaxMinor)
	case inclusive && t.TaxMinor > amount:
		return fmt.Errorf("nilda: %q costs %d and cannot hold %d of tax", t.Key, amount, t.TaxMinor)
	}
	return nil
}

// TaxQuoteResult answers a quote.
type TaxQuoteResult struct {
	Status string `json:"status"`
	// Message says why there is no tax, for the owner; it names no buyer.
	Message string `json:"message,omitempty"`
	// QuoteID is what a commit names. RecordUntil is when the service forgets it.
	QuoteID     string     `json:"quote_id,omitempty"`
	RecordUntil *time.Time `json:"record_until,omitempty"`
	TaxMinor    int64      `json:"tax_minor,omitempty"`
	// Lines and Fees answer each of the request's, once; Shipping when the request has it.
	Lines    []TaxedItem `json:"lines,omitempty"`
	Shipping *TaxedItem  `json:"shipping,omitempty"`
	Fees     []TaxedItem `json:"fees,omitempty"`
	// NotCollecting: nothing is charged because the merchant told the service of no registration there. The shop sells, and
	// tells the owner how much it sold there.
	NotCollecting bool `json:"not_collecting,omitempty"`
}

// ValidateFor refuses an answer the shop could not charge by: an item left out or answered twice, parts that do not add
// up, a tax larger than the price it is inside of, a tax on what the merchant sells without one.
func (r TaxQuoteResult) ValidateFor(req TaxQuoteRequest) error {
	if err := attributeText("a quote's message", r.Message, maxTaxText, false); err != nil {
		return err
	}
	if r.Status != TaxQuoted {
		if !slices.Contains([]string{TaxAddressInvalid, TaxUnsupported, TaxUnavailable}, r.Status) {
			return fmt.Errorf("nilda: a tax quote's status is not %q", r.Status)
		}
		if r.QuoteID != "" || r.TaxMinor != 0 || len(r.Lines)+len(r.Fees) != 0 || r.Shipping != nil || r.NotCollecting {
			return errors.New("nilda: an answer without a quote carries no tax")
		}
		return nil
	}
	if err := attributeText("a quote's id", r.QuoteID, maxTaxRef, true); err != nil {
		return err
	}
	if len(r.Lines) != len(req.Lines) || len(r.Fees) != len(req.Fees) || (r.Shipping != nil) != (req.Shipping != nil) {
		return errors.New("nilda: a tax quote answers every line, every fee and the delivery, and nothing else")
	}
	var sum int64
	lines := map[string]TaxQuoteLine{}
	for _, l := range req.Lines {
		lines[l.Key] = l
	}
	for _, t := range r.Lines {
		l, asked := lines[t.Key]
		if !asked {
			return fmt.Errorf("nilda: the line %q was not asked about, or is answered twice", t.Key)
		}
		delete(lines, t.Key)
		if err := t.validate(l.AmountMinor, req.PricesIncludeTax); err != nil {
			return err
		}
		if l.NotTaxed && t.TaxMinor != 0 {
			return fmt.Errorf("nilda: the line %q is sold without tax", t.Key)
		}
		sum += t.TaxMinor
	}
	fees := map[string]int64{}
	for _, f := range req.Fees {
		fees[f.Key] = f.AmountMinor
	}
	for _, t := range r.Fees {
		amount, asked := fees[t.Key]
		if !asked {
			return fmt.Errorf("nilda: the fee %q was not asked about, or is answered twice", t.Key)
		}
		delete(fees, t.Key)
		if err := t.validate(amount, req.PricesIncludeTax); err != nil {
			return err
		}
		sum += t.TaxMinor
	}
	if r.Shipping != nil {
		if err := r.Shipping.validate(*req.Shipping, req.PricesIncludeTax); err != nil {
			return err
		}
		sum += r.Shipping.TaxMinor
	}
	switch {
	case sum != r.TaxMinor:
		return fmt.Errorf("nilda: the quote's taxes add up to %d, not to its %d", sum, r.TaxMinor)
	case r.NotCollecting && sum != 0:
		return errors.New("nilda: a quote that collects nothing carries no tax")
	case req.BuyerExempt && !req.PricesIncludeTax && sum != 0:
		return errors.New("nilda: an exempt buyer is charged no tax on prices before tax")
	}
	return nil
}

// ---- commit and reverse ------------------------------------------------------------------------------------------

// TaxCommitRequest records a sale at the tax it was quoted and charged.
type TaxCommitRequest struct {
	// Key makes the record one record: the same Key again finds the first one, however late.
	Key     string `json:"key"`
	QuoteID string `json:"quote_id"`
	// Reference is the order's own, which the merchant finds the record by in the service.
	Reference string    `json:"reference"`
	SoldAt    time.Time `json:"sold_at"`
	Currency  string    `json:"currency"`
	// TaxMinor is the tax the QUOTE answered: a provider whose quote says another refuses it (TaxCodeAmounts). The record holds
	// the same, but for an exempt buyer on prices that include tax: there it is an exempt sale of the rest, with no tax.
	TaxMinor int64 `json:"tax_minor"`
}

// Validate refuses a commit that names no quote or could be made twice.
func (r TaxCommitRequest) Validate() error {
	if r.SoldAt.IsZero() {
		return errors.New("nilda: a commit says when the sale was made")
	}
	return errors.Join(attributeText("a commit's key", r.Key, maxTaxRef, true), attributeText("a commit's quote", r.QuoteID, maxTaxRef, true),
		attributeText("a commit's reference", r.Reference, maxTaxRef, true), taxCurrency("a commit's currency", r.Currency), taxAmount("the tax", r.TaxMinor))
}

// TaxReversedItem is the part of one item that went back. Both amounts are positive.
type TaxReversedItem struct {
	// Key is the line's or the fee's in the quote; "" for the delivery.
	Key string `json:"key,omitempty"`
	// Quantity is how many units came back, 0 when money went back without any.
	Quantity int64 `json:"quantity,omitempty"`
	// Both are as the RECORD holds them: AmountMinor with the tax inside it when prices include tax, else without it; for an
	// exempt buyer what they paid, and no tax.
	AmountMinor int64 `json:"amount_minor"`
	TaxMinor    int64 `json:"tax_minor"`
}

// TaxReverseRequest takes the refunded part of a sale off its record.
type TaxReverseRequest struct {
	// Key makes it one reversal, as TaxCommitRequest.Key does.
	Key string `json:"key"`
	// RecordID is the sale's, from its commit.
	RecordID   string    `json:"record_id"`
	Reference  string    `json:"reference"`
	ReversedAt time.Time `json:"reversed_at"`
	Currency   string    `json:"currency"`
	// All: the whole sale, of which nothing was reversed before. Then no item is named.
	All      bool              `json:"all,omitempty"`
	Lines    []TaxReversedItem `json:"lines,omitempty"`
	Shipping *TaxReversedItem  `json:"shipping,omitempty"`
	Fees     []TaxReversedItem `json:"fees,omitempty"`
}

// Validate refuses a reversal of nothing, or one that names both the whole sale and parts of it.
func (r TaxReverseRequest) Validate() error {
	if err := errors.Join(attributeText("a reversal's key", r.Key, maxTaxRef, true), attributeText("a reversal's record", r.RecordID, maxTaxRef, true),
		attributeText("a reversal's reference", r.Reference, maxTaxRef, true), taxCurrency("a reversal's currency", r.Currency)); err != nil {
		return err
	}
	items := len(r.Lines) + len(r.Fees)
	if r.Shipping != nil {
		items++
	}
	switch {
	case r.ReversedAt.IsZero():
		return errors.New("nilda: a reversal says when the money went back")
	case r.All == (items > 0):
		return errors.New("nilda: a reversal is of the whole sale, or names the items that went back")
	case len(r.Lines) > MaxTaxLines || len(r.Fees) > MaxTaxFees:
		return fmt.Errorf("nilda: a reversal has at most %d lines and %d fees", MaxTaxLines, MaxTaxFees)
	}
	check := func(list []TaxReversedItem, named bool) error {
		seen := map[string]bool{}
		for _, i := range list {
			if err := errors.Join(attributeText("a reversed item's key", i.Key, maxTaxRef, named), taxAmount("a reversed item", i.AmountMinor),
				taxAmount("a reversed tax", i.TaxMinor)); err != nil {
				return err
			}
			if i.Quantity < 0 || i.AmountMinor+i.TaxMinor == 0 || seen[i.Key] {
				return fmt.Errorf("nilda: the reversed item %q is there once, with money that went back", i.Key)
			}
			seen[i.Key] = true
		}
		return nil
	}
	err := errors.Join(check(r.Lines, true), check(r.Fees, true))
	if r.Shipping != nil {
		err = errors.Join(err, check([]TaxReversedItem{*r.Shipping}, false))
	}
	return err
}

// TaxRecordResult answers a commit or a reversal.
type TaxRecordResult struct {
	Status string `json:"status"`
	// RecordID is the service's name for the record, when recorded.
	RecordID string `json:"record_id,omitempty"`
	// Code is why it was refused, Message the service's reason for the owner; neither names a buyer.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Validate refuses an answer that is not one of the three.
func (r TaxRecordResult) Validate() error {
	switch r.Status {
	case TaxRecorded:
		if r.Code != "" {
			return errors.New("nilda: a tax record that was made carries no code")
		}
	case TaxNotNow:
		if r.Code != "" || r.RecordID != "" {
			return errors.New("nilda: a tax record that could not be made now names none, and no code")
		}
	case TaxRecordRefused:
		if !slices.Contains(taxRecordCodes, r.Code) || r.RecordID != "" {
			return fmt.Errorf("nilda: a refused tax record names none and says why: one of %v", taxRecordCodes)
		}
	default:
		return fmt.Errorf("nilda: a tax record's status is not %q", r.Status)
	}
	return errors.Join(attributeText("a tax record's id", r.RecordID, maxTaxRef, r.Status == TaxRecorded),
		attributeText("a tax record's message", r.Message, maxTaxText, false))
}

// ---- the provider's side -----------------------------------------------------------------------------------------

// TaxProvider is the plugin that connects a tax service. Declare "provides": ["tax.provider/v1"] with service_provider;
// Serve finds it by itself.
//
// Everything the service says — no, not now, not there — is an answer. An error from DescribeTax or QuoteTax is the plugin
// failing. One from CommitTax or ReverseTax is "not now": Core keeps one circuit for the whole contract, and a record that
// cannot be made must never keep a buyer from being quoted a tax.
type TaxProvider interface {
	DescribeTax(ctx context.Context) (TaxProviderDescription, error)
	QuoteTax(ctx context.Context, req TaxQuoteRequest) (TaxQuoteResult, error)
	CommitTax(ctx context.Context, req TaxCommitRequest) (TaxRecordResult, error)
	ReverseTax(ctx context.Context, req TaxReverseRequest) (TaxRecordResult, error)
}

// taxQuoteBudget and taxRecordBudget are TaxQuoteBudget and TaxRecordBudget, shortened by a test that watches them run out.
var taxQuoteBudget, taxRecordBudget = TaxQuoteBudget, TaxRecordBudget

const taxLate = "the tax service did not answer in time"

// taxText is a service's own words as the contract carries them: one plain line, cut at its bound. A provider passes them on
// without knowing how long they are, and an answer is not thrown away for its wording.
func taxText(s string) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, " "), func(r rune) bool { return unicode.IsSpace(r) || !plainLine(string(r)) }), " ")
	if len(s) <= maxTaxText {
		return s
	}
	const more = "…"
	cut := maxTaxText - len(more)
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + more
}

// taxRecorded is one commit or reversal within its time, answered whatever came of it.
func taxRecorded[T any](ctx context.Context, record func(context.Context, T) (TaxRecordResult, error), req T) (TaxRecordResult, error) {
	rctx, cancel := context.WithTimeout(ctx, taxRecordBudget)
	defer cancel()
	res, err := record(rctx, req)
	if err != nil && rctx.Err() != nil && ctx.Err() == nil {
		return TaxRecordResult{Status: TaxNotNow, Message: taxLate}, nil
	}
	res.Message = taxText(res.Message)
	return checked(res, err)
}

// TaxProviderMethods are a provider's methods, each checking the request before the provider sees it and the answer
// before it leaves, a message as one line within its bound. A quote gets TaxQuoteBudget and a record TaxRecordBudget; a service
// that runs out of them answers TaxUnavailable and TaxNotNow.
func TaxProviderMethods(p TaxProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractTaxProvider, TaxProviderDescribe, func(ctx context.Context, _ struct{}) (TaxProviderDescription, error) {
			return checked(p.DescribeTax(ctx))
		}),
		Serves(ContractTaxProvider, TaxProviderQuote, func(ctx context.Context, req TaxQuoteRequest) (TaxQuoteResult, error) {
			if err := req.Validate(); err != nil {
				return TaxQuoteResult{}, err
			}
			qctx, cancel := context.WithTimeout(ctx, taxQuoteBudget)
			defer cancel()
			res, err := p.QuoteTax(qctx, req)
			if err != nil && qctx.Err() != nil && ctx.Err() == nil {
				return TaxQuoteResult{Status: TaxUnavailable, Message: taxLate}, nil
			}
			if res.Message = taxText(res.Message); err == nil {
				err = res.ValidateFor(req)
			}
			if err != nil {
				return TaxQuoteResult{}, err
			}
			return res, nil
		}),
		Serves(ContractTaxProvider, TaxProviderCommit, func(ctx context.Context, req TaxCommitRequest) (TaxRecordResult, error) {
			if err := req.Validate(); err != nil {
				return TaxRecordResult{}, err
			}
			return taxRecorded(ctx, p.CommitTax, req)
		}),
		Serves(ContractTaxProvider, TaxProviderReverse, func(ctx context.Context, req TaxReverseRequest) (TaxRecordResult, error) {
			if err := req.Validate(); err != nil {
				return TaxRecordResult{}, err
			}
			return taxRecorded(ctx, p.ReverseTax, req)
		}),
	}
}

// ---- the shop's side ---------------------------------------------------------------------------------------------

// TaxProviderAnswer is one plugin's description of itself.
type TaxProviderAnswer struct {
	Provider    string // the plugin's key
	Description TaxProviderDescription
}

// TaxProviders asks every active tax provider what it is, or the one named. One that did not answer is in the misses.
func (s *Services) TaxProviders(ctx context.Context, provider string) ([]TaxProviderAnswer, []ServiceMiss, error) {
	res, err := s.Call(ctx, ContractTaxProvider, TaxProviderDescribe, struct{}{}, ServiceCallOptions{Provider: provider})
	if err != nil {
		return nil, nil, err
	}
	missed := res.Missed
	out := make([]TaxProviderAnswer, 0, len(res.Answers))
	for _, a := range res.Answers {
		var d TaxProviderDescription
		if a.Decode(&d) != nil || d.Validate() != nil {
			missed = append(missed, ServiceMiss{Provider: a.Provider, Reason: "invalid_answer"})
			continue
		}
		out = append(out, TaxProviderAnswer{Provider: a.Provider, Description: d})
	}
	return out, missed, nil
}

// QuoteTax asks one provider for the tax on a basket. A provider that did not answer, or whose answer could not be charged
// by, is TaxUnavailable; an error is the desk itself failing, which the shop treats as the same. Never a zero.
func (s *Services) QuoteTax(ctx context.Context, provider string, req TaxQuoteRequest) (TaxQuoteResult, error) {
	if err := req.Validate(); err != nil {
		return TaxQuoteResult{}, err
	}
	var out TaxQuoteResult
	miss, err := s.taxCall(ctx, provider, TaxProviderQuote, req, &out)
	if err != nil {
		return TaxQuoteResult{}, err
	}
	if miss == "" && out.ValidateFor(req) != nil {
		miss = "invalid_answer"
	}
	if miss != "" {
		return TaxQuoteResult{Status: TaxUnavailable, Message: "the tax plugin gave no usable answer (" + miss + ")"}, nil
	}
	return out, nil
}

// CommitTax records a sale at its provider. A provider that did not answer is TaxNotNow: ask again with the same Key.
func (s *Services) CommitTax(ctx context.Context, provider string, req TaxCommitRequest) (TaxRecordResult, error) {
	if err := req.Validate(); err != nil {
		return TaxRecordResult{}, err
	}
	return s.taxRecord(ctx, provider, TaxProviderCommit, req)
}

// ReverseTax takes the refunded part of a sale off its record. A provider that did not answer is TaxNotNow.
func (s *Services) ReverseTax(ctx context.Context, provider string, req TaxReverseRequest) (TaxRecordResult, error) {
	if err := req.Validate(); err != nil {
		return TaxRecordResult{}, err
	}
	return s.taxRecord(ctx, provider, TaxProviderReverse, req)
}

// taxRecord sends no idempotency key to Core: the request's own Key is the provider's to keep for good, while Core would
// answer a repeat within a day from the first answer, "not now" included.
func (s *Services) taxRecord(ctx context.Context, provider, method string, req any) (TaxRecordResult, error) {
	var out TaxRecordResult
	miss, err := s.taxCall(ctx, provider, method, req, &out)
	if err != nil {
		return TaxRecordResult{}, err
	}
	if miss == "" && out.Validate() != nil {
		miss = "invalid_answer"
	}
	if miss != "" {
		return TaxRecordResult{Status: TaxNotNow, Message: "the tax plugin gave no usable answer (" + miss + ")"}, nil
	}
	return out, nil
}

// taxCall asks one provider one method; miss is why there is no answer to decode.
func (s *Services) taxCall(ctx context.Context, provider, method string, req, out any) (miss string, err error) {
	if provider == "" {
		return "", errors.New("nilda: name the tax plugin the shop works with")
	}
	res, err := s.Call(ctx, ContractTaxProvider, method, req, ServiceCallOptions{Provider: provider})
	if err != nil {
		return "", err
	}
	if len(res.Answers) == 0 {
		if len(res.Missed) > 0 {
			return res.Missed[0].Reason, nil
		}
		return "not_installed_or_off", nil
	}
	if res.Answers[0].Decode(out) != nil {
		return "invalid_answer", nil
	}
	return "", nil
}
