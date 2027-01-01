package nilda_test

import (
	"context"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
	"github.com/nilda-dev/plugin-sdk/nildatest"
)

// AN ENTRY OF A MARKETPLACE'S DOCUMENT GOES ONLY TO WHO ASKS: a plugin written before it reads the shop's own documents
// alone, totals included, and an e-invoice can never be sent of one.
func TestAMarketplaceEntryGoesOnlyToWhoAsks(t *testing.T) {
	ctx := context.Background()
	shop := nildatest.NewShopInvoices()
	at := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	doc := func(number, by string) nilda.ShopInvoice {
		d := nilda.ShopInvoice{Kind: nilda.InvoiceKindInvoice, Number: number, OrderID: "o-" + number, IssuedAt: at, Currency: "EUR",
			IssuedBy: by, Lines: []nilda.ShopInvoiceLine{{Kind: nilda.InvoiceLineGoods, Quantity: 1, Description: "Mug", RateBps: 1900, TaxCategory: nilda.TaxCategoryStandard, TaxReason: nilda.TaxReasonCharged, NetMinor: 1000, TaxMinor: 190, GrossMinor: 1190}}}
		if by != "" {
			d.MarketplaceOrderID = "302-1"
		}
		return d
	}
	var entry nilda.ShopInvoice
	for _, d := range []nilda.ShopInvoice{doc("INV-1", ""), doc("MP-INV-1", "amazon")} {
		kept, err := shop.Issue(d, "")
		if err != nil {
			t.Fatal(err)
		}
		entry = kept
	}
	for _, ask := range []bool{false, true} {
		want := 1
		if ask {
			want = 2
		}
		a, err := shop.ShopInvoicesIssued(ctx, nilda.ShopIssuedRequest{WithMarketplaceEntries: ask})
		if err != nil || len(a.Invoices) != want || a.MarketplaceEntries != ask {
			t.Fatalf("%v: %+v %v", ask, a, err)
		}
		totals, err := shop.ShopInvoicesTotals(ctx, nilda.ShopInvoicesTotalsRequest{IssuedFrom: "2027-01-01", IssuedTo: "2027-01-31", WithMarketplaceEntries: ask})
		if err != nil || len(totals.Totals) != 1 || totals.Totals[0].TotalMinor != int64(want)*1190 {
			t.Fatalf("%v: %+v %v", ask, totals, err)
		}
		got, err := shop.ShopInvoice(ctx, nilda.ShopInvoiceRequest{Number: entry.Number, WithMarketplaceEntries: ask})
		if err != nil || got.Found != ask {
			t.Fatalf("%v: %+v %v", ask, got, err)
		}
	}
	status, err := shop.SetEInvoiceStatus(ctx, nilda.EInvoiceStatusRequest{InvoiceID: entry.InvoiceID})
	if err != nil || status.Refused != nilda.EInvoiceNoDocument {
		t.Fatalf("%+v %v", status, err)
	}
	bad := doc("INV-2", "")
	bad.MarketplaceOrderID = "302-2"
	if _, err := shop.Issue(bad, ""); err == nil {
		t.Error("a document of the shop's named a marketplace's order")
	}
}

// A MOVEMENT WITH NO INVOICE TO COME names no document of the shop's, and only a marketplace's sale names an entry.
func TestAMovementWithNoInvoiceToCome(t *testing.T) {
	at := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	fact := nilda.ShopLedgerFact{FactID: "f1", Sequence: 1, Kind: nilda.LedgerPayment, MovedAt: at, Day: "2027-01-05", AmountMinor: 1190,
		Currency: "EUR", Direction: nilda.LedgerIn, OrderID: "o1", NoInvoice: nilda.NoInvoiceMarketplaceInvoices, BooksNumber: "MP-INV-1",
		MarketplaceOrderID: "302-1"}
	if err := fact.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*nilda.ShopLedgerFact){
		"an invoice too":        func(f *nilda.ShopLedgerFact) { f.InvoiceNumber = "INV-1" },
		"an entry of its own":   func(f *nilda.ShopLedgerFact) { f.NoInvoice = "" },
		"an entry of collected": func(f *nilda.ShopLedgerFact) { f.NoInvoice = nilda.NoInvoiceMarketplaceCollectedTax },
		"no order":              func(f *nilda.ShopLedgerFact) { f.OrderID = "" },
	} {
		bad := fact
		change(&bad)
		if bad.Validate() == nil {
			t.Error(name)
		}
	}
	// A reason this SDK does not know yet is carried, not refused: a newer shop's page is not lost.
	later := fact
	later.NoInvoice, later.BooksNumber = "something_new", ""
	if err := later.Validate(); err != nil {
		t.Error(err)
	}
}

// AN ENTRY NOBODY ASKED FOR IS REFUSED ON THE WAY, whatever the shop's query did: the one check that also protects a
// plugin written before entries, which would send one as an invoice.
func TestAnUnaskedEntryIsRefused(t *testing.T) {
	ctx := context.Background()
	shop := nildatest.NewShopInvoices()
	at := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	entry, err := shop.Issue(nilda.ShopInvoice{Kind: nilda.InvoiceKindInvoice, Number: "MP-INV-1", OrderID: "o1", IssuedAt: at,
		Currency: "EUR", IssuedBy: "amazon", Lines: []nilda.ShopInvoiceLine{{Kind: nilda.InvoiceLineGoods, Quantity: 1, Description: "Mug",
			RateBps: 1900, TaxCategory: nilda.TaxCategoryStandard, TaxReason: nilda.TaxReasonCharged, NetMinor: 1000, TaxMinor: 190, GrossMinor: 1190}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := shop.ShopInvoicesIssued(ctx, nilda.ShopIssuedRequest{WithMarketplaceEntries: true})
	if err != nil || len(a.Invoices) != 1 {
		t.Fatal(a, err)
	}
	if a.ValidateFor(nilda.ShopIssuedRequest{}) == nil {
		t.Error("issued.read answered an entry nobody asked for")
	}
	notSaid := a
	notSaid.MarketplaceEntries = false
	if notSaid.ValidateFor(nilda.ShopIssuedRequest{WithMarketplaceEntries: true}) == nil {
		t.Error("issued.read answered an entry without saying it understood")
	}
	if err := a.ValidateFor(nilda.ShopIssuedRequest{WithMarketplaceEntries: true}); err != nil {
		t.Error(err)
	}
	one := nilda.ShopInvoiceAnswer{Found: true, Invoice: &entry}
	if one.ValidateFor(nilda.ShopInvoiceRequest{Number: entry.Number}) == nil {
		t.Error("invoice.get answered an entry nobody asked for")
	}
	if err := one.ValidateFor(nilda.ShopInvoiceRequest{Number: entry.Number, WithMarketplaceEntries: true}); err != nil {
		t.Error(err)
	}
	list := nilda.ShopInvoicesAnswer{Invoices: []nilda.ShopInvoice{entry}}
	if list.ValidateFor(nilda.ShopInvoicesRequest{IssuedFrom: "2027-01-01", IssuedTo: "2027-01-31"}) == nil {
		t.Error("invoices.list answered an entry")
	}
}
