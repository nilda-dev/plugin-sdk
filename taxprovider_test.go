package nilda

import (
	"cmp"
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

// taxRecordRow is a commit or a reversal: the time a tax service may need, and an error is "not now", never a reason to stop
// asking the plugin for quotes (Core keeps one circuit for the contract).
func taxRecordRow(name, desc string) ContractMethod {
	m := taxProviderRow(name, desc+" An error is \"not now\" too.")
	m.BudgetMS, m.RetryClass = 15000, "answer"
	return m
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
		{taxRecordRow(TaxProviderCommit, "Record a sale at exactly the tax it was quoted and charged. The same key is the same record, however late it is asked again: recorded, unavailable (ask again) or refused with a code."),
			TaxCommitRequest{}, TaxRecordResult{}},
		{taxRecordRow(TaxProviderReverse, "Take what was refunded off a sale's record: the whole of it, or amounts by line, delivery and fee. The same key is the same reversal: recorded, unavailable (ask again) or refused with a code."),
			TaxReverseRequest{}, TaxRecordResult{}},
	},
}

func quoteRequest() TaxQuoteRequest {
	post := int64(500)
	return TaxQuoteRequest{Currency: "USD", To: TaxAddress{Country: "US", Region: "WA", City: "Seattle", PostalCode: "98104", Line1: "920 5th Ave"},
		Lines:    []TaxQuoteLine{{Key: "MUG", Quantity: 2, AmountMinor: 3000, Goods: true}, {Key: "BOOK", Quantity: 1, AmountMinor: 1000, NotTaxed: true}},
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
		"a line left out":               func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines = a.Lines[:1] },
		"a line answered twice":         func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[1] = a.Lines[0] },
		"a line nobody asked about":     func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[1].Key = "HAT" },
		"no word on the delivery":       func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Shipping = nil },
		"a delivery nobody asked about": func(r *TaxQuoteRequest, _ *TaxQuoteResult) { r.Shipping = nil },
		"no word on the fee":            func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Fees = nil },
		"parts that do not add up":      func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].AmountMinor = 194 },
		"a total that does not":         func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.TaxMinor = 381 },
		"a tax with no part":            func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts = nil },
		"a negative tax":                func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].AmountMinor = -1 },
		"a rate that is no number":      func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].RatePercent = "six" },
		"a rate past everything":        func(_ *TaxQuoteRequest, a *TaxQuoteResult) { a.Lines[0].Parts[0].RatePercent = "100.5" },
		"a tax a hundred times too much": func(_ *TaxQuoteRequest, a *TaxQuoteResult) {
			a.Fees[0].TaxMinor, a.Fees[0].Parts[0].AmountMinor, a.TaxMinor = 2050, 2050, 380-21+2050
		},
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
		"a country with VAT":   func(r *TaxQuoteRequest) { r.To.Country = "AT" },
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

// oddTax answers whatever a test has it answer; without, it waits until its time is over.
type oddTax struct {
	TaxProvider
	quote  *TaxQuoteResult
	record *TaxRecordResult
	err    error
}

func (o oddTax) QuoteTax(ctx context.Context, _ TaxQuoteRequest) (TaxQuoteResult, error) {
	if o.err != nil || o.quote != nil {
		return *cmp.Or(o.quote, &TaxQuoteResult{}), o.err
	}
	<-ctx.Done()
	return TaxQuoteResult{}, ctx.Err()
}

func (o oddTax) CommitTax(ctx context.Context, _ TaxCommitRequest) (TaxRecordResult, error) {
	if o.err != nil || o.record != nil {
		return *cmp.Or(o.record, &TaxRecordResult{}), o.err
	}
	<-ctx.Done()
	return TaxRecordResult{}, ctx.Err()
}

func (o oddTax) ReverseTax(ctx context.Context, _ TaxReverseRequest) (TaxRecordResult, error) {
	return o.CommitTax(ctx, TaxCommitRequest{})
}

func askTax(p TaxProvider, method string, req any) (any, error) {
	raw, _ := json.Marshal(req)
	for _, m := range TaxProviderMethods(p) {
		if m.Method == method {
			return m.Handle(context.Background(), raw)
		}
	}
	return nil, errors.New("no such method")
}

func commitRequest() TaxCommitRequest {
	return TaxCommitRequest{Key: "o1", QuoteID: "q1", Reference: "NLD-1", SoldAt: time.Now(), Currency: "USD", TaxMinor: 380}
}

func reverseRequest() TaxReverseRequest {
	return TaxReverseRequest{Key: "r1", RecordID: "tx", Reference: "NLD-1", ReversedAt: time.Now(), Currency: "USD", All: true}
}

// A SLOW SERVICE IS "NOT NOW", NEVER A ZERO AND NEVER A FAILURE of the plugin; a plugin that fails is an error.
func TestASlowTaxServiceIsUnavailable(t *testing.T) {
	quote, record := taxQuoteBudget, taxRecordBudget
	taxQuoteBudget, taxRecordBudget = 20*time.Millisecond, 20*time.Millisecond
	defer func() { taxQuoteBudget, taxRecordBudget = quote, record }()
	for method, req := range map[string]any{TaxProviderQuote: quoteRequest(), TaxProviderCommit: commitRequest(), TaxProviderReverse: reverseRequest()} {
		got, err := askTax(oddTax{}, method, req)
		status := ""
		switch a := got.(type) {
		case TaxQuoteResult:
			status = a.Status
		case TaxRecordResult:
			status = a.Status
		}
		if err != nil || status != TaxNotNow { // the same word for both
			t.Errorf("a slow %s answered %+v %v", method, got, err)
		}
		if _, err := askTax(oddTax{err: errors.New("broken")}, method, req); err == nil {
			t.Errorf("a plugin that failed at %s was read as an answer", method)
		}
	}
}

// Core keeps one circuit for the contract: a record has the time a service needs, less than Core's, and its error is an
// answer, so no record that cannot be made keeps a buyer from being quoted.
func TestATaxRecordNeverCountsAgainstTheQuotes(t *testing.T) {
	c, ok := ContractNamed(ContractTaxProvider)
	if !ok {
		t.Fatal("no contract")
	}
	for _, name := range []string{TaxProviderCommit, TaxProviderReverse} {
		m, ok := c.Method(name)
		if !ok || m.RetryClass != "answer" || time.Duration(m.BudgetMS)*time.Millisecond < TaxRecordBudget+2*time.Second {
			t.Errorf("%s: %+v", name, m)
		}
	}
}

// THE SERVICE'S OWN WORDS never cost the answer they come with: one line, cut at its bound between two letters.
func TestATaxServicesWordsAreCutNotRefused(t *testing.T) {
	long := strings.Repeat("ü", 400)
	for said, want := range map[string]string{"": "", "gone": "gone", "a\nb\r\n\tc": "a b c", "\u202eleft\u202c": "left", "bad \xff byte": "bad byte",
		long: strings.Repeat("ü", 148) + "…"} {
		for _, method := range []string{TaxProviderCommit, TaxProviderReverse} {
			req := any(commitRequest())
			if method == TaxProviderReverse {
				req = reverseRequest()
			}
			got, err := askTax(oddTax{record: &TaxRecordResult{Status: TaxRecordRefused, Code: TaxCodeQuoteGone, Message: said}}, method, req)
			if a, _ := got.(TaxRecordResult); err != nil || a.Status != TaxRecordRefused || a.Code != TaxCodeQuoteGone || a.Message != want {
				t.Errorf("%s, %q: %+v %v", method, said, got, err)
			}
		}
		got, err := askTax(oddTax{quote: &TaxQuoteResult{Status: TaxUnsupported, Message: said}}, TaxProviderQuote, quoteRequest())
		if a, _ := got.(TaxQuoteResult); err != nil || a.Status != TaxUnsupported || a.Message != want {
			t.Errorf("a quote, %q: %+v %v", said, got, err)
		}
	}
}

func TestATaxCommitSaysWhatItRecords(t *testing.T) {
	if err := commitRequest().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*TaxCommitRequest){
		"no moment":     func(r *TaxCommitRequest) { r.SoldAt = time.Time{} },
		"no key":        func(r *TaxCommitRequest) { r.Key = "" },
		"no quote":      func(r *TaxCommitRequest) { r.QuoteID = "" },
		"no reference":  func(r *TaxCommitRequest) { r.Reference = "" },
		"a tax below 0": func(r *TaxCommitRequest) { r.TaxMinor = -1 },
	} {
		r := commitRequest()
		if spoil(&r); r.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
