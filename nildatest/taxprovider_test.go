package nildatest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// A SALE FROM QUOTE TO REFUND through the desk: recorded once whatever is lost on the way, reversed once, and nothing left.
func TestASaleIsRecordedOnceAndReversedOnce(t *testing.T) {
	ctx := context.Background()
	desk := NewServices()
	tax := NewStubTax(map[string]string{"WA": "10.25"})
	desk.Provider("stubtax", tax)
	core, _, srv := desk.Core("shop", nilda.ContractTaxProvider)
	defer srv.Close()
	svc := core.API().Services()

	who, missed, err := svc.TaxProviders(ctx, "")
	if err != nil || len(missed) != 0 || len(who) != 1 || who[0].Provider != "stubtax" || !who[0].Description.Covers("US", "WA") {
		t.Fatalf("%+v %v %v", who, missed, err)
	}
	post := int64(500)
	req := nilda.TaxQuoteRequest{Currency: "USD", To: nilda.TaxAddress{Country: "US", Region: "WA", PostalCode: "98104"},
		Lines: []nilda.TaxQuoteLine{{Key: "MUG", Quantity: 2, AmountMinor: 3000, Goods: true}}, Shipping: &post}
	q, err := svc.QuoteTax(ctx, "stubtax", req)
	if err != nil || q.Status != nilda.TaxQuoted || q.TaxMinor != 308+51 {
		t.Fatalf("%+v %v", q, err)
	}
	commit := nilda.TaxCommitRequest{Key: "o1", QuoteID: q.QuoteID, Reference: "NLD-1", SoldAt: time.Now(), Currency: "USD", TaxMinor: q.TaxMinor}
	tax.LoseAnswers = 1
	if r, err := svc.CommitTax(ctx, "stubtax", commit); err != nil || r.Status != nilda.TaxNotNow {
		t.Fatalf("a lost answer read %+v %v", r, err)
	}
	rec, err := svc.CommitTax(ctx, "stubtax", commit)
	if err != nil || rec.Status != nilda.TaxRecorded || len(tax.Records()) != 1 {
		t.Fatalf("asked again: %+v %v, %d records", rec, err, len(tax.Records()))
	}
	back := nilda.TaxReverseRequest{Key: "r1", RecordID: rec.RecordID, Reference: "NLD-1", ReversedAt: time.Now(), Currency: "USD",
		Lines: []nilda.TaxReversedItem{{Key: "MUG", Quantity: 1, AmountMinor: 1500, TaxMinor: 154}}}
	for range 2 {
		if r, err := svc.ReverseTax(ctx, "stubtax", back); err != nil || r.Status != nilda.TaxRecorded {
			t.Fatalf("%+v %v", r, err)
		}
	}
	back.Key, back.Lines[0].AmountMinor = "r2", 1501
	if r, _ := svc.ReverseTax(ctx, "stubtax", back); r.Code != nilda.TaxCodeAmounts {
		t.Fatalf("more than is left was taken: %+v", r)
	}
	if amount, held := tax.Held(); amount != 2000 || held != 205 {
		t.Fatalf("the service holds %d and %d of tax", amount, held)
	}
	wrong := commit
	wrong.Key, wrong.TaxMinor = "o2", q.TaxMinor+1
	if r, _ := svc.CommitTax(ctx, "stubtax", wrong); r.Code != nilda.TaxCodeAmounts {
		t.Fatalf("a commit changed what was quoted: %+v", r)
	}
}

// A rate of two authorities is two parts, and a state's flat fee is on the delivery, also a free one.
func TestTheStubSplitsARateAndAddsADeliveryFee(t *testing.T) {
	tax := NewStubTax(map[string]string{"CO": "2.9+5.91"})
	tax.DeliveryFee = map[string]int64{"CO": 31}
	free := int64(0)
	req := nilda.TaxQuoteRequest{Currency: "USD", To: nilda.TaxAddress{Country: "US", Region: "CO", PostalCode: "80202"},
		Lines: []nilda.TaxQuoteLine{{Key: "MUG", Quantity: 1, AmountMinor: 3333, Goods: true}}, Shipping: &free}
	for _, inclusive := range []bool{false, true} {
		req.PricesIncludeTax = inclusive
		q, err := tax.QuoteTax(context.Background(), req)
		if err != nil || q.ValidateFor(req) != nil {
			t.Fatalf("%+v %v %v", q, err, q.ValidateFor(req))
		}
		if inclusive {
			if q.Status != nilda.TaxUnsupported {
				t.Fatalf("a fee outside the price: %+v", q)
			}
			continue
		}
		if q.TaxMinor != 294+31 || len(q.Lines[0].Parts) != 2 || q.Lines[0].Parts[0].AmountMinor != 97 || q.Shipping.TaxMinor != 31 {
			t.Fatalf("%+v", q)
		}
	}
}

// NO ANSWER IS NEVER A ZERO: a service that is down, a plugin that is not there, a state with no registration.
func TestNoTaxAnswerIsNeverAZero(t *testing.T) {
	ctx := context.Background()
	desk := NewServices()
	tax := NewStubTax(map[string]string{"WA": "10"})
	desk.Provider("stubtax", tax)
	core, _, srv := desk.Core("shop", nilda.ContractTaxProvider)
	defer srv.Close()
	svc := core.API().Services()
	req := nilda.TaxQuoteRequest{Currency: "USD", To: nilda.TaxAddress{Country: "US", Region: "TX", PostalCode: "75001"},
		Lines: []nilda.TaxQuoteLine{{Key: "MUG", Quantity: 1, AmountMinor: 100}}}
	if q, err := svc.QuoteTax(ctx, "stubtax", req); err != nil || q.Status != nilda.TaxQuoted || !q.NotCollecting {
		t.Fatalf("a state with no registration: %+v %v", q, err)
	}
	tax.Down = true
	if q, err := svc.QuoteTax(ctx, "stubtax", req); err != nil || q.Status != nilda.TaxUnavailable {
		t.Fatalf("a service that is down: %+v %v", q, err)
	}
	if q, err := svc.QuoteTax(ctx, "gone", req); err == nil && q.Status != nilda.TaxUnavailable {
		t.Fatalf("a plugin that is not there: %+v", q)
	}
	if _, err := svc.QuoteTax(ctx, "", req); err == nil {
		t.Fatal("a quote was asked of nobody in particular")
	}
}

func TestSalesByRegionThroughTheDesk(t *testing.T) {
	desk := NewServices()
	desk.Provider("ecommerce", &ShopTax{Sales: []nilda.RegionSales{
		{Region: "CA", Month: "2026-11", Currency: "USD", Orders: 2, SalesMinor: 500}, {Region: "CA", Month: "2025-11", Currency: "USD", Orders: 1, SalesMinor: 9}}})
	core, _, srv := desk.Core("us_tax", nilda.ContractShopTax)
	defer srv.Close()
	a, err := core.API().Services().SalesByRegion(context.Background(), nilda.RegionSalesRequest{Country: "US", From: "2026-01", To: "2026-12"})
	if err != nil || len(a.Sales) != 1 || a.Sales[0].Orders != 2 {
		t.Fatalf("%+v %v", a, err)
	}
}

// WHAT THE STUB REFUSES, so that a shop's mistake is not hidden: the contract's own rules, one by one.
func TestTheStubHoldsTheShopToTheContract(t *testing.T) {
	ctx := context.Background()
	tax := NewStubTax(map[string]string{"WA": "10"})
	req := nilda.TaxQuoteRequest{Currency: "USD", To: nilda.TaxAddress{Country: "US", Region: "WA"}, Lines: []nilda.TaxQuoteLine{{Key: "MUG", Quantity: 2, AmountMinor: 2000}}}
	sale := func(key string) nilda.TaxRecordResult {
		t.Helper()
		q, err := tax.QuoteTax(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		c := nilda.TaxCommitRequest{Key: key, QuoteID: q.QuoteID, Reference: "NLD-1", SoldAt: time.Now(), Currency: "USD", TaxMinor: q.TaxMinor}
		r, err := tax.CommitTax(ctx, c)
		if err != nil || r.Status != nilda.TaxRecorded {
			t.Fatalf("%+v %v", r, err)
		}
		c.Key += "-again"
		if r, _ := tax.CommitTax(ctx, c); r.Code != nilda.TaxCodeQuoteGone {
			t.Fatalf("one quote made two sales: %+v", r)
		}
		return r
	}
	back := func(key, record, currency, code string, lines ...nilda.TaxReversedItem) {
		t.Helper()
		r, err := tax.ReverseTax(ctx, nilda.TaxReverseRequest{Key: key, RecordID: record, Reference: "NLD-1", ReversedAt: time.Now(), Currency: currency, All: len(lines) == 0, Lines: lines})
		if err != nil || r.Code != code || (code == "") != (r.Status == nilda.TaxRecorded) {
			t.Fatalf("%s: %+v %v, want %q", key, r, err, code)
		}
	}
	one := nilda.TaxReversedItem{Key: "MUG", Quantity: 1, AmountMinor: 1000, TaxMinor: 100}
	a, b := sale("a"), sale("b")
	back("a", a.RecordID, "USD", nilda.TaxCodeOther) // the sale's own key
	back("a1", a.RecordID, "EUR", nilda.TaxCodeAmounts, one)
	back("a1", a.RecordID, "USD", "", one)
	back("a1", b.RecordID, "USD", nilda.TaxCodeOther, one)
	back("a2", a.RecordID, "USD", nilda.TaxCodeAmounts) // the whole of what is not whole any more
	back("b1", b.RecordID, "USD", "")
	back("b1", b.RecordID, "USD", "")
	back("b2", b.RecordID, "USD", nilda.TaxCodeAmounts)
	if amount, held := tax.Held(); amount != 1000 || held != 100 {
		t.Fatalf("the service holds %d and %d of tax", amount, held)
	}
}

// AN EXEMPT BUYER ON PRICES THAT INCLUDE TAX: the quote says the tax the prices hold, the commit names it, and the record is an
// exempt sale of the rest, taken back as it is held.
func TestAnExemptSaleIsRecordedWithoutTax(t *testing.T) {
	ctx := context.Background()
	tax := NewStubTax(map[string]string{"WA": "10"})
	req := nilda.TaxQuoteRequest{Currency: "USD", PricesIncludeTax: true, BuyerExempt: true, To: nilda.TaxAddress{Country: "US", Region: "WA"},
		Lines: []nilda.TaxQuoteLine{{Key: "MUG", Quantity: 1, AmountMinor: 2000}}}
	q, err := tax.QuoteTax(ctx, req)
	if err != nil || q.TaxMinor != 182 {
		t.Fatalf("%+v %v", q, err)
	}
	c := nilda.TaxCommitRequest{Key: "o1", QuoteID: q.QuoteID, Reference: "NLD-1", SoldAt: time.Now(), Currency: "USD"}
	if r, _ := tax.CommitTax(ctx, c); r.Code != nilda.TaxCodeAmounts {
		t.Fatalf("a commit that names another tax than the quote: %+v", r)
	}
	c.TaxMinor = q.TaxMinor
	r, _ := tax.CommitTax(ctx, c)
	if amount, held := tax.Held(); amount != 1818 || held != 0 {
		t.Fatalf("recorded %d with %d of tax: %+v", amount, held, r)
	}
	if r, _ = tax.ReverseTax(ctx, nilda.TaxReverseRequest{Key: "r1", RecordID: r.RecordID, Reference: "NLD-1", ReversedAt: time.Now(), Currency: "USD",
		Lines: []nilda.TaxReversedItem{{Key: "MUG", Quantity: 1, AmountMinor: 1818}}}); r.Status != nilda.TaxRecorded {
		t.Fatalf("%+v", r)
	}
}

// rawTax is a provider that was not built with nilda.TaxProviderMethods, so nothing on its side checks what it says.
type rawTax map[string]func() (any, error)

func (r rawTax) ServiceMethods() []nilda.ServiceMethod {
	var out []nilda.ServiceMethod
	for name, answer := range r {
		out = append(out, nilda.Serves(nilda.ContractTaxProvider, name, func(context.Context, map[string]any) (any, error) { return answer() }))
	}
	return out
}

// THE SHOP'S SIDE CHECKS FOR ITSELF: an answer it could not charge by is no answer, a record that says nothing usable is "ask again",
// and so is a provider that failed: never "refused", which the shop would never ask about again.
func TestTheShopDoesNotTrustATaxPluginsAnswer(t *testing.T) {
	ctx := context.Background()
	req := nilda.TaxQuoteRequest{Currency: "USD", To: nilda.TaxAddress{Country: "US", Region: "WA"}, Lines: []nilda.TaxQuoteLine{{Key: "MUG", Quantity: 1, AmountMinor: 100}}}
	commit := nilda.TaxCommitRequest{Key: "o1", QuoteID: "q", Reference: "NLD-1", SoldAt: time.Now(), Currency: "USD"}
	back := nilda.TaxReverseRequest{Key: "r1", RecordID: "tx", Reference: "NLD-1", ReversedAt: time.Now(), Currency: "USD", All: true}
	for name, p := range map[string]rawTax{
		"nonsense": {
			nilda.TaxProviderQuote: func() (any, error) {
				return nilda.TaxQuoteResult{Status: nilda.TaxQuoted, QuoteID: "q", TaxMinor: 5}, nil
			},
			nilda.TaxProviderCommit:  func() (any, error) { return nilda.TaxRecordResult{Status: nilda.TaxRecorded}, nil },
			nilda.TaxProviderReverse: func() (any, error) { return nilda.TaxRecordResult{Status: nilda.TaxRecordRefused}, nil },
		},
		"failing": {
			nilda.TaxProviderQuote:   func() (any, error) { return nil, errors.New("broken") },
			nilda.TaxProviderCommit:  func() (any, error) { return nil, errors.New("broken") },
			nilda.TaxProviderReverse: func() (any, error) { return nil, errors.New("broken") },
		},
	} {
		desk := NewServices()
		desk.Provider("raw", p)
		core, _, srv := desk.Core("shop", nilda.ContractTaxProvider)
		svc := core.API().Services()
		if q, err := svc.QuoteTax(ctx, "raw", req); err != nil || q.Status != nilda.TaxUnavailable {
			t.Errorf("%s: quoted %+v %v", name, q, err)
		}
		if r, err := svc.CommitTax(ctx, "raw", commit); err != nil || r.Status != nilda.TaxNotNow {
			t.Errorf("%s: committed %+v %v", name, r, err)
		}
		if r, err := svc.ReverseTax(ctx, "raw", back); err != nil || r.Status != nilda.TaxNotNow {
			t.Errorf("%s: reversed %+v %v", name, r, err)
		}
		srv.Close()
	}
}

// None is an empty list on the wire: a plugin in another language reads null as something else.
func TestNoSalesAreAnEmptyList(t *testing.T) {
	for _, m := range (&ShopTax{}).ServiceMethods() {
		got, err := m.Handle(context.Background(), json.RawMessage(`{"country":"US","from":"2026-01","to":"2026-02"}`))
		raw, _ := json.Marshal(got)
		if err != nil || !strings.Contains(string(raw), `"sales":[]`) {
			t.Fatalf("%s %v", raw, err)
		}
	}
}
