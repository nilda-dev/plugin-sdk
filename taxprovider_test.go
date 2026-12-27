package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const taxProviderAgentReason = "a quote is asked by the shop's own checkout and a record is made of a sale that stands; the owner and " +
	"their assistant read and switch the tax through the shop's abilities and the tax plugin's own"

func taxProviderRow(name, desc string) ContractMethod {
	return ContractMethod{Name: name, AnsweredBy: "provider", RetryClass: "failure", Fallback: "skip", Idempotent: true, Agent: "none",
		AgentReason: taxProviderAgentReason, Description: "EXPERIMENTAL. " + desc}
}

// taxProviderV1 is door D4 (TAX_PROVIDER.md): a tax service on the merchant's own account works out an order's sales tax.
var taxProviderV1 = contractDef{
	name:   ContractTaxProvider,
	status: ContractExperimental,
	description: "Working out an order's sales tax: a plugin that connects a tax service on the merchant's own account quotes the tax on a basket " +
		"sent to an address, records the sale once it stands and takes a refund off that record (TAX_PROVIDER.md). It answers for places in " +
		"the United States only. A provider that does not answer is never a zero: the shop refuses the address.",
	methods: []methodDef{
		{taxProviderRow(TaxProviderDescribe, "The tax service's name, the places it answers for, and whether it can answer now — with why not."),
			ordinary{}, TaxProviderDescription{}},
		{taxProviderRow(TaxProviderQuote, "The tax on a basket's lines, delivery and fees for one address, each split by the authority that takes it, or why there is none: address_invalid, unsupported, unavailable. It has four seconds. The request names nobody: an address and what is bought by tax class."),
			TaxQuoteRequest{}, TaxQuoteResult{}},
		{taxProviderRow(TaxProviderCommit, "Record a sale at exactly the tax it was quoted and charged. The same key is the same record, however late it is asked again: recorded, unavailable (ask again) or refused with a code."),
			TaxCommitRequest{}, TaxRecordResult{}},
		{taxProviderRow(TaxProviderReverse, "Take what was refunded off a sale's record: the whole of it, or amounts by line, delivery and fee. The same key is the same reversal: recorded, unavailable (ask again) or refused with a code."),
			TaxReverseRequest{}, TaxRecordResult{}},
	},
}

func quoteRequest() TaxQuoteRequest {
	post := int64(500)
	return TaxQuoteRequest{Currency: "USD", To: TaxAddress{Country: "US", Region: "WA", City: "Seattle", PostalCode: "98104", Line1: "920 5th Ave"},
		Lines:    []TaxQuoteLine{{Key: "MUG", Quantity: 2, AmountMinor: 3000, Delivered: true}, {Key: "BOOK", Quantity: 1, AmountMinor: 1000, NotTaxed: true}},
		Shipping: &post, Fees: []TaxQuoteFee{{Key: "wrap", AmountMinor: 200}}}
}

func quoteAnswer() TaxQuoteResult {
	return TaxQuoteResult{Status: TaxQuoted, QuoteID: "q1", TaxMinor: 380,
		Lines:    []TaxedItem{{Key: "MUG", TaxMinor: 308, Parts: []TaxPart{{"Washington sales tax", "6.5", 195}, {"Seattle sales tax", "3.75", 113}}}, {Key: "BOOK"}},
		Shipping: &TaxedItem{TaxMinor: 51, Parts: []TaxPart{{"Washington sales tax", "10.25", 51}}},
		Fees:     []TaxedItem{{Key: "wrap", TaxMinor: 21, Parts: []TaxPart{{"Washington sales tax", "10.25", 21}}}}}
}

func TestATaxQuoteIsOneTheShopCanChargeBy(t *testing.T) {
	if err := quoteRequest().Validate(); err != nil {
		t.Fatal(err)
	}
	if err := quoteAnswer().ValidateFor(quoteRequest()); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*TaxQuoteRequest, *TaxQuoteResult){
		"a line left out":                     func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines = a.Lines[:1] },
		"a line answered twice":               func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[1] = a.Lines[0] },
		"a line nobody asked about":           func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[1].Key = "HAT" },
		"no word on the delivery":             func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Shipping = nil },
		"a delivery nobody asked about":       func(r *TaxQuoteRequest, _ *TaxQuoteResult) { r.Shipping = nil },
		"no word on the fee":                  func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Fees = nil },
		"parts that do not add up":            func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].AmountMinor = 194 },
		"a total that does not":               func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.TaxMinor = 381 },
		"a tax with no part":                  func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts = nil },
		"a negative tax":                      func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].AmountMinor = -1 },
		"a rate that is no number":            func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].RatePercent = "six" },
		"a rate past everything":              func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].RatePercent = "100.5" },
		"no quote to record":                  func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.QuoteID = "" },
		"collecting nothing, and taxing":      func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.NotCollecting = true },
		"an exempt buyer taxed on top":        func(r *TaxQuoteRequest, _ *TaxQuoteResult) { r.BuyerExempt = true },
		"no quote and yet a tax":              func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Status = TaxUnavailable },
		"a status nobody declared":            func(_ *TaxQuoteRequest, a *TaxQuoteResult) { *a = TaxQuoteResult{Status: "maybe"} },
		"a tax larger than the price it's in": func(r *TaxQuoteRequest, _ *TaxQuoteResult) { r.PricesIncludeTax, r.Lines[0].AmountMinor = true, 300 },
		"a tax on what is sold without": func(_ *TaxQuoteRequest, a *TaxQuoteResult) {
			a.Lines[1].TaxMinor, a.Lines[1].Parts, a.TaxMinor = 1, []TaxPart{{"x", "1", 1}}, 381
		},
	} {
		r, a := quoteRequest(), quoteAnswer()
		spoil(&r, &a)
		if a.ValidateFor(r) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// A state's flat delivery fee is a tax on a delivery that costs nothing.
	free, r, a := int64(0), quoteRequest(), quoteAnswer()
	r.Shipping, a.Shipping, a.TaxMinor = &free, &TaxedItem{TaxMinor: 31, Parts: []TaxPart{{"Colorado retail delivery fee", "0", 31}}}, 360
	if err := a.ValidateFor(r); err != nil {
		t.Errorf("a flat delivery fee: %v", err)
	}
	for _, s := range []string{TaxAddressInvalid, TaxUnsupported, TaxUnavailable} {
		if err := (TaxQuoteResult{Status: s, Message: "why"}).ValidateFor(quoteRequest()); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestATaxQuoteIsAskedWhole(t *testing.T) {
	for name, spoil := range map[string]func(*TaxQuoteRequest){
		"no country":           func(r *TaxQuoteRequest) { r.To.Country = "" },
		"no currency":          func(r *TaxQuoteRequest) { r.Currency = "usd" },
		"no lines":             func(r *TaxQuoteRequest) { r.Lines = nil },
		"a line twice":         func(r *TaxQuoteRequest) { r.Lines[1].Key = "MUG" },
		"a line of nothing":    func(r *TaxQuoteRequest) { r.Lines[0].Quantity = 0 },
		"a price below 0":      func(r *TaxQuoteRequest) { r.Lines[0].AmountMinor = -1 },
		"a delivery below 0":   func(r *TaxQuoteRequest) { v := int64(-1); r.Shipping = &v },
		"a fee twice":          func(r *TaxQuoteRequest) { r.Fees = append(r.Fees, r.Fees[0]) },
		"a street of two rows": func(r *TaxQuoteRequest) { r.To.Line1 = "a\nb" },
		"an origin nowhere":    func(r *TaxQuoteRequest) { r.From = &TaxAddress{Region: "TX"} },
	} {
		r := quoteRequest()
		spoil(&r)
		if r.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// THE REQUEST NAMES NOBODY: the address a tax needs has no field for a person.
	raw, _ := json.Marshal(quoteRequest())
	for _, field := range []string{"name", "email", "phone", "company", "customer"} {
		if strings.Contains(string(raw), `"`+field) {
			t.Errorf("a tax quote carries %s", field)
		}
	}
}

// VAT is the shop's: no provider may take a country that charges it.
func TestATaxProviderAnswersForTheUnitedStatesOnly(t *testing.T) {
	good := TaxProviderDescription{Name: "Stub Tax", Places: []TaxPlace{{Country: "US"}}, Ready: true}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	if !good.Covers("us", "WA") || good.Covers("AT", "") {
		t.Fatal("a provider for the United States covers its states and nothing else")
	}
	one := TaxProviderDescription{Name: "Stub Tax", Places: []TaxPlace{{Country: "US", Region: "WA"}}, Ready: true}
	if !one.Covers("US", "wa") || one.Covers("US", "OR") || one.Covers("US", "") {
		t.Fatal("a provider for one state covers that one")
	}
	for name, spoil := range map[string]func(*TaxProviderDescription){
		"an EU member state":       func(d *TaxProviderDescription) { d.Places = append(d.Places, TaxPlace{Country: "AT"}) },
		"nowhere":                  func(d *TaxProviderDescription) { d.Places = nil },
		"not ready without why":    func(d *TaxProviderDescription) { d.Ready = false },
		"ready, and why not":       func(d *TaxProviderDescription) { d.NotReady = TaxNotConnected },
		"not ready, a made-up why": func(d *TaxProviderDescription) { d.Ready, d.NotReady = false, "moon" },
		"no name":                  func(d *TaxProviderDescription) { d.Name = "" },
	} {
		d := good
		d.Places = append([]TaxPlace(nil), good.Places...)
		spoil(&d)
		if d.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestATaxReversalIsOfTheWholeOrOfItsParts(t *testing.T) {
	good := TaxReverseRequest{Key: "r1", RecordID: "tx", Reference: "NLD-1", ReversedAt: time.Now(), Currency: "USD",
		Lines: []TaxReversedItem{{Key: "MUG", Quantity: 1, AmountMinor: 1500, TaxMinor: 154}}, Shipping: &TaxReversedItem{AmountMinor: 500, TaxMinor: 51}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	all := good
	all.All, all.Lines, all.Shipping = true, nil, nil
	if err := all.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*TaxReverseRequest){
		"the whole and a part": func(r *TaxReverseRequest) { r.All = true },
		"nothing":              func(r *TaxReverseRequest) { r.Lines, r.Shipping = nil, nil },
		"no key":               func(r *TaxReverseRequest) { r.Key = "" },
		"no record":            func(r *TaxReverseRequest) { r.RecordID = "" },
		"no moment":            func(r *TaxReverseRequest) { r.ReversedAt = time.Time{} },
		"a part below 0":       func(r *TaxReverseRequest) { r.Lines = []TaxReversedItem{{Key: "MUG", AmountMinor: -5}} },
		"a part of no money":   func(r *TaxReverseRequest) { r.Lines = []TaxReversedItem{{Key: "MUG", Quantity: 1}} },
		"a part twice":         func(r *TaxReverseRequest) { r.Lines = append(r.Lines[:1:1], r.Lines[0]) },
		"a line with no key":   func(r *TaxReverseRequest) { r.Lines = []TaxReversedItem{{AmountMinor: 5}} },
	} {
		r := good
		spoil(&r)
		if r.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for name, c := range map[string]struct {
		r  TaxRecordResult
		ok bool
	}{
		"recorded":                {TaxRecordResult{Status: TaxRecorded, RecordID: "tx"}, true},
		"recorded without its id": {TaxRecordResult{Status: TaxRecorded}, false},
		"recorded with a code":    {TaxRecordResult{Status: TaxRecorded, RecordID: "tx", Code: TaxCodeOther}, false},
		"not now":                 {TaxRecordResult{Status: TaxNotNow, Message: "down"}, true},
		"not now, with a record":  {TaxRecordResult{Status: TaxNotNow, RecordID: "tx"}, false},
		"refused":                 {TaxRecordResult{Status: TaxRecordRefused, Code: TaxCodeQuoteGone}, true},
		"refused without why":     {TaxRecordResult{Status: TaxRecordRefused}, false},
		"nothing":                 {TaxRecordResult{}, false},
	} {
		if err := c.r.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// slowTax never answers a quote in its time, or fails.
type slowTax struct {
	TaxProvider
	err error
}

func (s slowTax) QuoteTax(ctx context.Context, _ TaxQuoteRequest) (TaxQuoteResult, error) {
	if s.err != nil {
		return TaxQuoteResult{}, s.err
	}
	<-ctx.Done()
	return TaxQuoteResult{}, ctx.Err()
}

// A SLOW SERVICE IS "NOT NOW", NEVER A ZERO; a plugin that fails is an error, which Core counts against it.
func TestASlowTaxServiceIsUnavailable(t *testing.T) {
	was := taxQuoteBudget
	taxQuoteBudget = 20 * time.Millisecond
	defer func() { taxQuoteBudget = was }()
	ask := func(p TaxProvider) (TaxQuoteResult, error) {
		raw, _ := json.Marshal(quoteRequest())
		for _, m := range TaxProviderMethods(p) {
			if m.Method == TaxProviderQuote {
				out, err := m.Handle(context.Background(), raw)
				if err != nil {
					return TaxQuoteResult{}, err
				}
				return out.(TaxQuoteResult), nil
			}
		}
		return TaxQuoteResult{}, errors.New("no quote method")
	}
	if got, err := ask(slowTax{}); err != nil || got.Status != TaxUnavailable {
		t.Fatalf("a slow service answered %+v %v", got, err)
	}
	if _, err := ask(slowTax{err: errors.New("broken")}); err == nil {
		t.Fatal("a plugin that failed was read as an answer")
	}
}
