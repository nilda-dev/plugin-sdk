package nildatest

import (
	"context"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// StubTax is a tax service in memory, for a shop's tests (TAX_PROVIDER.md): one flat rate a state, a record made once per
// key, and a reversal never of more than its record has left. Install it on a desk:
//
//	desk := nildatest.NewServices()
//	tax := nildatest.NewStubTax(map[string]string{"WA": "10.25", "OR": "0"})
//	desk.Provider("stubtax", tax)
//
// A rate of several authorities is written "6.5+3.75" and answered as as many parts. A state it has no rate for is one the
// merchant is not registered in (NotCollecting). Set Down to make it answer
// "unavailable", LoseAnswers to make it record and then lose the answer, as a dropped connection does.
type StubTax struct {
	Name string
	// Latency delays every call: past nilda.TaxQuoteBudget a quote is "unavailable".
	Latency time.Duration
	// Down answers every quote and record "unavailable", having done nothing.
	Down bool
	// LoseAnswers is how many of the next commits and reversals are made and then answered "unavailable".
	LoseAnswers int
	// NotReady, when set, is why it cannot answer (nilda.TaxNotConnected, …).
	NotReady string
	// BadAddress is a postal code it cannot place.
	BadAddress string
	// DeliveryFee is a state's flat fee for each delivery, on top, by region: a tax on a delivery that may cost nothing. Where
	// prices include tax it cannot be in the price, and the quote is "unsupported".
	DeliveryFee map[string]int64

	mu      sync.Mutex
	rates   map[string]string
	quotes  map[string]stubQuote
	records map[string]*StubTaxRecord // by key
	order   []string
	asked   []nilda.TaxQuoteRequest
}

type stubQuote struct {
	req nilda.TaxQuoteRequest
	res nilda.TaxQuoteResult
}

// StubTaxRecord is a sale or a reversal the stub holds.
type StubTaxRecord struct {
	ID, Key, Reference string
	// Of is the sale a reversal is of, "" for a sale.
	Of string
	// AmountMinor and TaxMinor are positive for a sale and negative for a reversal.
	AmountMinor, TaxMinor int64
	quote                 string
	left                  map[string][2]int64 // by item: amount and tax not reversed yet
}

// NewStubTax is a service with a rate, as a decimal percent or several joined by "+", for each state the merchant is
// registered in.
func NewStubTax(rates map[string]string) *StubTax {
	return &StubTax{Name: "Stub Tax", rates: rates, quotes: map[string]stubQuote{}, records: map[string]*StubTaxRecord{}}
}

// SetRate changes a state's rate from now on, as a legislature does.
func (s *StubTax) SetRate(region, percent string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rates[region] = percent
}

// ServiceMethods makes it a provider of tax.provider/v1.
func (s *StubTax) ServiceMethods() []nilda.ServiceMethod { return nilda.TaxProviderMethods(s) }

// Asked is every quote it was asked, oldest first.
func (s *StubTax) Asked() []nilda.TaxQuoteRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// Records is every sale and reversal it holds, oldest first: one per key, however often it was asked.
func (s *StubTax) Records() []StubTaxRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]StubTaxRecord, 0, len(s.order))
	for _, k := range s.order {
		out = append(out, *s.records[k])
	}
	return out
}

// Held is the amount and the tax the service holds in all: what the merchant would file.
func (s *StubTax) Held() (amountMinor, taxMinor int64) {
	for _, r := range s.Records() {
		amountMinor, taxMinor = amountMinor+r.AmountMinor, taxMinor+r.TaxMinor
	}
	return amountMinor, taxMinor
}

func (s *StubTax) wait(ctx context.Context) error {
	if s.Latency == 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.Latency):
		return nil
	}
}

// DescribeTax says it answers for the whole United States.
func (s *StubTax) DescribeTax(ctx context.Context) (nilda.TaxProviderDescription, error) {
	return nilda.TaxProviderDescription{Name: s.Name, Places: []nilda.TaxPlace{{Country: "US"}}, Ready: s.NotReady == "", NotReady: s.NotReady, Test: true}, nil
}

// QuoteTax taxes every line, the delivery and every fee at the state's one rate.
func (s *StubTax) QuoteTax(ctx context.Context, req nilda.TaxQuoteRequest) (nilda.TaxQuoteResult, error) {
	s.mu.Lock()
	s.asked = append(s.asked, req)
	s.mu.Unlock()
	if err := s.wait(ctx); err != nil {
		return nilda.TaxQuoteResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.Down || s.NotReady != "":
		return nilda.TaxQuoteResult{Status: nilda.TaxUnavailable, Message: "down"}, nil
	case req.To.Region == "" || (s.BadAddress != "" && req.To.PostalCode == s.BadAddress): // it reads no state from a ZIP code
		return nilda.TaxQuoteResult{Status: nilda.TaxAddressInvalid}, nil
	}
	rate, registered := s.rates[req.To.Region]
	out := nilda.TaxQuoteResult{Status: nilda.TaxQuoted, QuoteID: "quote-" + strconv.Itoa(len(s.quotes)+1), NotCollecting: !registered}
	tax := func(key string, amount int64, free bool) nilda.TaxedItem {
		item := nilda.TaxedItem{Key: key}
		if !registered || free || (req.BuyerExempt && !req.PricesIncludeTax) {
			return item
		}
		item.TaxMinor, item.Parts = stubTaxOn(req.To.Region, amount, rate, req.PricesIncludeTax)
		out.TaxMinor += item.TaxMinor
		return item
	}
	for _, l := range req.Lines {
		out.Lines = append(out.Lines, tax(l.Key, l.AmountMinor, l.NotTaxed))
	}
	if req.Shipping != nil {
		item := tax("", *req.Shipping, false)
		if fee := s.DeliveryFee[req.To.Region]; fee > 0 && registered && !req.BuyerExempt {
			if req.PricesIncludeTax {
				return nilda.TaxQuoteResult{Status: nilda.TaxUnsupported, Message: "a flat delivery fee is not in the price"}, nil
			}
			item.Parts = append(item.Parts, nilda.TaxPart{Name: req.To.Region + " retail delivery fee", RatePercent: "0", AmountMinor: fee})
			item.TaxMinor, out.TaxMinor = item.TaxMinor+fee, out.TaxMinor+fee
		}
		out.Shipping = &item
	}
	for _, f := range req.Fees {
		out.Fees = append(out.Fees, tax(f.Key, f.AmountMinor, false))
	}
	s.quotes[out.QuoteID] = stubQuote{req, out}
	return out, nil
}

// stubTaxOn is the tax of a rate on an amount, or inside it, rounded half up once and shared by its parts, the last taking
// the rest.
func stubTaxOn(region string, amount int64, rate string, inclusive bool) (int64, []nilda.TaxPart) {
	each := strings.Split(rate, "+")
	hundred, all := big.NewRat(100, 1), new(big.Rat)
	shares := make([]*big.Rat, len(each))
	for i, percent := range each {
		r, ok := new(big.Rat).SetString(percent)
		if !ok {
			return 0, nil
		}
		shares[i] = r.Quo(r, hundred)
		all.Add(all, r)
	}
	of := func(share *big.Rat) int64 {
		tax := new(big.Rat).Mul(new(big.Rat).SetInt64(amount), share)
		if inclusive {
			tax.Quo(tax, new(big.Rat).Add(big.NewRat(1, 1), all))
		}
		tax.Add(tax, big.NewRat(1, 2))
		return new(big.Int).Quo(tax.Num(), tax.Denom()).Int64()
	}
	total := of(all)
	if total == 0 {
		return 0, nil
	}
	left := total
	var parts []nilda.TaxPart
	for i, share := range shares {
		part := min(of(share), left)
		if i == len(shares)-1 {
			part = left
		}
		left -= part
		parts = append(parts, nilda.TaxPart{Name: region + [...]string{" sales tax", " local sales tax"}[min(i, 1)], RatePercent: each[i], AmountMinor: part})
	}
	return total, parts
}

const (
	stubShipping = "\x00shipping"
	stubFee      = "\x00fee:"
)

// CommitTax records a quoted sale once per key.
func (s *StubTax) CommitTax(ctx context.Context, req nilda.TaxCommitRequest) (nilda.TaxRecordResult, error) {
	if err := s.wait(ctx); err != nil {
		return nilda.TaxRecordResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Down {
		return nilda.TaxRecordResult{Status: nilda.TaxNotNow}, nil
	}
	if r, made := s.records[req.Key]; made {
		return again(r, "")
	}
	q, known := s.quotes[req.QuoteID]
	switch {
	case !known:
		return nilda.TaxRecordResult{Status: nilda.TaxRecordRefused, Code: nilda.TaxCodeQuoteGone}, nil
	case q.res.TaxMinor != req.TaxMinor || q.req.Currency != req.Currency:
		return nilda.TaxRecordResult{Status: nilda.TaxRecordRefused, Code: nilda.TaxCodeAmounts}, nil
	}
	for _, r := range s.records {
		if r.quote == req.QuoteID {
			return stubRefuses(nilda.TaxCodeQuoteGone, "the quote is recorded under another key")
		}
	}
	r := &StubTaxRecord{Key: req.Key, Reference: req.Reference, quote: req.QuoteID, left: map[string][2]int64{}}
	hold := func(key string, amount, tax int64) {
		if q.req.BuyerExempt { // an exempt sale of what is left once its tax is taken off
			amount, tax = amount-tax, 0
		}
		r.left[key] = [2]int64{amount, tax}
		r.AmountMinor, r.TaxMinor = r.AmountMinor+amount, r.TaxMinor+tax
	}
	for i, l := range q.req.Lines {
		hold(l.Key, l.AmountMinor, q.res.Lines[i].TaxMinor)
	}
	if q.req.Shipping != nil {
		hold(stubShipping, *q.req.Shipping, q.res.Shipping.TaxMinor)
	}
	for i, f := range q.req.Fees {
		hold(stubFee+f.Key, f.AmountMinor, q.res.Fees[i].TaxMinor)
	}
	return s.keep(r), nil
}

// ReverseTax takes a refund off a sale once per key, never more than is left of it.
func (s *StubTax) ReverseTax(ctx context.Context, req nilda.TaxReverseRequest) (nilda.TaxRecordResult, error) {
	if err := s.wait(ctx); err != nil {
		return nilda.TaxRecordResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Down {
		return nilda.TaxRecordResult{Status: nilda.TaxNotNow}, nil
	}
	if r, made := s.records[req.Key]; made {
		return again(r, req.RecordID)
	}
	var sale *StubTaxRecord
	for _, r := range s.records {
		if r.ID == req.RecordID && r.Of == "" {
			sale = r
		}
	}
	if sale == nil {
		return nilda.TaxRecordResult{Status: nilda.TaxRecordRefused, Code: nilda.TaxCodeUnknownRecord}, nil
	}
	if q := s.quotes[sale.quote]; q.req.Currency != req.Currency {
		return stubRefuses(nilda.TaxCodeAmounts, "the sale is in "+q.req.Currency)
	}
	take := map[string][2]int64{}
	if req.All {
		for _, r := range s.records {
			if r.Of == sale.ID {
				return stubRefuses(nilda.TaxCodeAmounts, "part of the sale was reversed before")
			}
		}
		for k, v := range sale.left {
			take[k] = v
		}
	}
	for _, l := range req.Lines {
		take[l.Key] = [2]int64{l.AmountMinor, l.TaxMinor}
	}
	if req.Shipping != nil {
		take[stubShipping] = [2]int64{req.Shipping.AmountMinor, req.Shipping.TaxMinor}
	}
	for _, f := range req.Fees {
		take[stubFee+f.Key] = [2]int64{f.AmountMinor, f.TaxMinor}
	}
	r := &StubTaxRecord{Key: req.Key, Reference: req.Reference, Of: sale.ID}
	for k, v := range take {
		left, held := sale.left[k]
		if !held || v[0] > left[0] || v[1] > left[1] {
			return nilda.TaxRecordResult{Status: nilda.TaxRecordRefused, Code: nilda.TaxCodeAmounts, Message: "more than is left of " + k}, nil
		}
	}
	for k, v := range take {
		left := sale.left[k]
		sale.left[k] = [2]int64{left[0] - v[0], left[1] - v[1]}
		r.AmountMinor, r.TaxMinor = r.AmountMinor-v[0], r.TaxMinor-v[1]
	}
	return s.keep(r), nil
}

func stubRefuses(code, why string) (nilda.TaxRecordResult, error) {
	return nilda.TaxRecordResult{Status: nilda.TaxRecordRefused, Code: code, Message: why}, nil
}

// again answers a key asked for before: the same record, when it is one of the same kind.
func again(r *StubTaxRecord, of string) (nilda.TaxRecordResult, error) {
	if r.Of != of {
		return stubRefuses(nilda.TaxCodeOther, "the key is another record's")
	}
	return nilda.TaxRecordResult{Status: nilda.TaxRecorded, RecordID: r.ID}, nil
}

// keep holds a record and answers it, or loses the answer.
func (s *StubTax) keep(r *StubTaxRecord) nilda.TaxRecordResult {
	r.ID = "record-" + strconv.Itoa(len(s.order)+1)
	s.records[r.Key] = r
	s.order = append(s.order, r.Key)
	if s.LoseAnswers > 0 {
		s.LoseAnswers--
		return nilda.TaxRecordResult{Status: nilda.TaxNotNow, Message: "the answer was lost"}
	}
	return nilda.TaxRecordResult{Status: nilda.TaxRecorded, RecordID: r.ID}
}

// ShopTax is a shop's sales by region, for a tax plugin's tests: it answers the sums it is given that fall in the period.
type ShopTax struct {
	TimeZone string
	Sales    []nilda.RegionSales
}

// ServiceMethods makes it a provider of shop.tax/v1.
func (s *ShopTax) ServiceMethods() []nilda.ServiceMethod { return nilda.ShopTaxMethods(s) }

// SalesByRegion answers the sums of the months asked about.
func (s *ShopTax) SalesByRegion(_ context.Context, req nilda.RegionSalesRequest) (nilda.RegionSalesAnswer, error) {
	out := nilda.RegionSalesAnswer{TimeZone: s.TimeZone}
	if out.TimeZone == "" {
		out.TimeZone = "UTC"
	}
	for _, r := range s.Sales {
		if r.Month >= req.From && r.Month <= req.To {
			out.Sales = append(out.Sales, r)
		}
	}
	return out, nil
}
