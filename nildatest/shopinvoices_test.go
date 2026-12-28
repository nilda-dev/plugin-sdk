package nildatest

import (
	"context"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

func soldGoods(kind, number string, net int64) nilda.ShopInvoice {
	tax := net * 19 / 100
	d := nilda.ShopInvoice{Kind: kind, Number: number, IssuedAt: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), OrderID: "o-" + number,
		OrderRef: "NLD-1", Currency: "EUR", Seller: nilda.ShopInvoiceSeller{Name: "Shop"},
		Lines: []nilda.ShopInvoiceLine{{Kind: nilda.InvoiceLineGoods, Description: "Mug", Quantity: 1, UnitNetMinor: net, NetMinor: net,
			RateBps: 1900, TaxMinor: tax, GrossMinor: net + tax, TaxCategory: nilda.TaxCategoryStandard, TaxReason: nilda.TaxReasonCharged}}}
	if kind != nilda.InvoiceKindInvoice && kind != nilda.InvoiceKindDeposit {
		d.Amends = &nilda.ShopInvoiceAmends{InvoiceID: "inv-1", Number: "INV-1", IssueDate: "2026-12-20"}
	}
	return d
}

type invoicesHeard struct{ got []nilda.ShopInvoiceEvent }

func (h *invoicesHeard) Init(context.Context, *nilda.Core) (nilda.InitResult, error) {
	return nilda.InitResult{}, nil
}
func (h *invoicesHeard) HandleHook(context.Context, string, []byte) ([]byte, error) { return nil, nil }
func (h *invoicesHeard) HandleEvent(_ context.Context, typ string, data []byte) error {
	e, err := nilda.DecodeShopInvoiceEvent(typ, data)
	h.got = append(h.got, e)
	return err
}

// The fake shop issues, pages and announces documents, and keeps a status by the shop's rule, through the service desk.
func TestTheFakeShopIssuesDocuments(t *testing.T) {
	ctx := context.Background()
	shop := NewShopInvoices()
	for _, d := range []nilda.ShopInvoice{soldGoods(nilda.InvoiceKindInvoice, "INV-1", 1000), soldGoods(nilda.InvoiceKindInvoice, "INV-2", 2000),
		soldGoods(nilda.InvoiceKindCreditNote, "CN-1", -1000)} {
		if _, err := shop.Issue(d, "buyer@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	bad := soldGoods(nilda.InvoiceKindInvoice, "INV-3", 100)
	bad.Lines[0].GrossMinor = 1
	if _, err := shop.Issue(bad, ""); err == nil {
		t.Fatal("a document that does not add up was issued")
	}
	desk := NewServices()
	desk.Provider("ecommerce", shop)
	ask := func(method string, req, out any, opts nilda.ServiceCallOptions) {
		t.Helper()
		res, err := desk.Ask(ctx, nilda.ContractShopInvoices, method, req, opts)
		if err != nil || len(res.Answers) != 1 {
			t.Fatalf("%s: %+v %v", method, res, err)
		}
		if err := res.Answers[0].Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	var page nilda.ShopInvoicesAnswer
	seen, after := 0, ""
	for {
		page = nilda.ShopInvoicesAnswer{}
		ask(nilda.ShopInvoicesList, nilda.ShopInvoicesRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31", Limit: 2, After: after}, &page, nilda.ServiceCallOptions{})
		seen += len(page.Invoices)
		if after = page.Next; after == "" {
			break
		}
	}
	if seen != 3 {
		t.Fatalf("paged %d documents of 3", seen)
	}
	var sums nilda.ShopInvoicesTotalsAnswer
	ask(nilda.ShopInvoicesTotals, nilda.ShopInvoicesTotalsRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31"}, &sums, nilda.ServiceCallOptions{})
	if len(sums.Totals) != 2 || sums.Totals[0].Kind != nilda.InvoiceKindCreditNote || sums.Totals[0].TotalMinor != -1190 || sums.Totals[1].Documents != 2 {
		t.Fatalf("totals %+v", sums)
	}
	ask(nilda.ShopInvoicesTotals, nilda.ShopInvoicesTotalsRequest{IssuedFrom: "2025-12-01", IssuedTo: "2025-12-31"}, &sums, nilda.ServiceCallOptions{})
	if len(sums.Totals) != 0 {
		t.Fatalf("a period without documents: %+v", sums)
	}
	var issued nilda.ShopIssuedAnswer
	ask(nilda.ShopInvoicesIssued, nilda.ShopIssuedRequest{AfterSequence: 1, Limit: 1}, &issued, nilda.ServiceCallOptions{})
	if len(issued.Invoices) != 1 || issued.Invoices[0].Number != "INV-2" || !issued.More {
		t.Fatalf("issued %+v", issued)
	}
	for _, asked := range []bool{false, true} {
		issued = nilda.ShopIssuedAnswer{}
		ask(nilda.ShopInvoicesIssued, nilda.ShopIssuedRequest{WithContact: asked}, &issued, nilda.ServiceCallOptions{})
		if len(issued.Invoices) != 3 {
			t.Fatalf("issued %+v", issued)
		}
		for _, d := range issued.Invoices {
			if (d.Buyer.Email != "") != asked {
				t.Fatalf("asked for the contact %t, %s answers %q", asked, d.Number, d.Buyer.Email)
			}
		}
	}
	due := nilda.ShopInvoice{Kind: nilda.InvoiceKindInvoice, Number: "INV-9", IssuedAt: page.Invoices[0].IssuedAt, OrderID: "o-9", Currency: "EUR", DueDate: "2027-01-20",
		Seller: page.Invoices[0].Seller, Buyer: page.Invoices[0].Buyer, Lines: []nilda.ShopInvoiceLine{{Kind: nilda.InvoiceLineGoods, Description: "Mug", Quantity: 1,
			UnitNetMinor: 1000, NetMinor: 1000, TaxMinor: 190, GrossMinor: 1190, RateBps: 1900, TaxCategory: nilda.TaxCategoryStandard, TaxReason: nilda.TaxReasonCharged}}}
	owed, err := shop.Issue(due, "")
	if err != nil || owed.AskedMinor != 1190 {
		t.Fatalf("an unpaid invoice asks for %d: %v", owed.AskedMinor, err)
	}
	if shop.AskFor(owed.InvoiceID, 1191) == nil || shop.AskFor("nope", 0) == nil {
		t.Error("asked for more than is open, or on no document")
	}
	if err := shop.AskFor(owed.InvoiceID, 0); err != nil {
		t.Fatal(err)
	}
	var paid nilda.ShopInvoiceAnswer
	ask(nilda.ShopInvoiceGet, nilda.ShopInvoiceRequest{Number: "INV-9"}, &paid, nilda.ServiceCallOptions{})
	if !paid.Found || paid.Invoice.AskedMinor != 0 || paid.Invoice.DueDate != "2027-01-20" {
		t.Fatalf("paid since: %+v", paid.Invoice)
	}
	h := &invoicesHeard{}
	if err := shop.Deliver(ctx, h, page.Invoices[0]); err != nil || len(h.got) != 1 || h.got[0].Type != nilda.EventCreditNoteIssued || h.got[0].TotalMinor != -1190 {
		t.Fatalf("delivery %+v %v", h.got, err)
	}
	var one nilda.ShopInvoiceAnswer
	ask(nilda.ShopInvoiceGet, nilda.ShopInvoiceRequest{Number: "inv-1", WithContact: true}, &one, nilda.ServiceCallOptions{})
	if !one.Found || one.Invoice.Buyer.Email != "buyer@example.com" {
		t.Fatalf("get %+v", one)
	}
	set := func(key, state string) nilda.EInvoiceStatusAnswer {
		t.Helper()
		var a nilda.EInvoiceStatusAnswer
		ask(nilda.ShopInvoiceStatusSet, nilda.EInvoiceStatusRequest{InvoiceID: one.Invoice.InvoiceID, EInvoiceStatus: nilda.EInvoiceStatus{
			State: state, Network: "peppol", At: time.Now()}}, &a, nilda.ServiceCallOptions{IdempotencyKey: key})
		return a
	}
	if a := set("claim", nilda.EInvoicePending); a.Refused != "" || a.Already {
		t.Fatalf("claim %+v", a)
	}
	if a := set("claim", nilda.EInvoicePending); !a.Already {
		t.Fatalf("the same key wrote twice: %+v", a)
	}
	if a := set("sent", nilda.EInvoiceSent); a.Refused != "" {
		t.Fatalf("sent %+v", a)
	}
	if a := set("again", nilda.EInvoicePending); a.Refused != nilda.EInvoiceNotNext || a.Latest.State != nilda.EInvoiceSent {
		t.Fatalf("a sent document was claimed again: %+v", a)
	}
	if got := shop.Statuses(one.Invoice.InvoiceID); len(got) != 2 {
		t.Fatalf("statuses %+v", got)
	}
}

// The fake shop tells of a deposit's documents, and of what an invoice takes off for one, only where they are asked for.
func TestTheFakeShopTellsOfDepositsWhereAsked(t *testing.T) {
	ctx := context.Background()
	shop := NewShopInvoices()
	deposit, err := shop.Issue(soldGoods(nilda.InvoiceKindDeposit, "DEP-1", 200), "")
	if err != nil {
		t.Fatal(err)
	}
	whole := soldGoods(nilda.InvoiceKindInvoice, "INV-1", 1000)
	whole.Deposits = []nilda.ShopInvoiceDeposit{{InvoiceID: deposit.InvoiceID, Number: deposit.Number, IssueDate: deposit.IssueDate, NetMinor: deposit.NetMinor,
		TaxMinor: deposit.TaxMinor, TotalMinor: deposit.TotalMinor, TaxTotals: deposit.TaxTotals}}
	if _, err := shop.Issue(whole, ""); err != nil {
		t.Fatal(err)
	}
	for _, asked := range []bool{false, true} {
		one, err1 := shop.ShopInvoice(ctx, nilda.ShopInvoiceRequest{Number: "DEP-1", WithDeposits: asked})
		days, err2 := shop.ShopInvoices(ctx, nilda.ShopInvoicesRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31", WithDeposits: asked})
		sums, err3 := shop.ShopInvoicesTotals(ctx, nilda.ShopInvoicesTotalsRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31", WithDeposits: asked})
		issued, err4 := shop.ShopInvoicesIssued(ctx, nilda.ShopIssuedRequest{WithDeposits: asked})
		for _, err := range []error{err1, err2, err3, err4} {
			if err != nil {
				t.Fatal(err)
			}
		}
		want := 1
		if asked {
			want = 2
		}
		last := issued.Invoices[len(issued.Invoices)-1]
		if one.Found != asked || len(days.Invoices) != want || len(sums.Totals) != want || len(issued.Invoices) != want || (len(last.Deposits) == 1) != asked {
			t.Errorf("asked %v: found %v, %d, %d, %d, %+v", asked, one.Found, len(days.Invoices), len(sums.Totals), len(issued.Invoices), last.Deposits)
		}
	}
}
