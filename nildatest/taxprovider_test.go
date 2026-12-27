package nildatest

import (
	"context"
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
