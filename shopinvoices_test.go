package nilda

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func issuedInvoice() ShopInvoice {
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	lines := []ShopInvoiceLine{
		{Position: 1, Kind: InvoiceLineGoods, Description: "Mug", SKU: "MUG", Quantity: 2, UnitNetMinor: 1000, NetMinor: 2000,
			RateBps: 1900, TaxMinor: 380, GrossMinor: 2380, TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged},
		{Position: 2, Kind: InvoiceLineGiftCard, Service: true, Description: "Gift card", Quantity: 1, UnitNetMinor: 5000, NetMinor: 5000,
			GrossMinor: 5000, TaxCategory: TaxCategoryOutsideScope, TaxReason: TaxReasonMultiPurposeCard},
		{Position: 3, Kind: InvoiceLineShipping, Description: "Delivery", Quantity: 1, UnitNetMinor: 500, NetMinor: 500,
			RateBps: 1900, TaxMinor: 95, GrossMinor: 595, TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged},
	}
	return ShopInvoice{Sequence: 3, InvoiceID: "i1", Kind: InvoiceKindInvoice, Number: "INV-2026-000003", IssueDate: "2026-12-21",
		IssuedAt: at, SupplyDate: "2026-12-20", OrderID: "o1", OrderRef: "NLD-1", Currency: "EUR", NetMinor: 7500, TaxMinor: 475,
		TotalMinor: 7975, Seller: ShopInvoiceSeller{Name: "Shop", VATID: "DE123456789", Address: ShopInvoiceAddress{Country: "DE"}},
		Buyer: ShopInvoiceBuyer{Name: "Buyer", Business: true, Address: ShopInvoiceAddress{Country: "DE"}}, Lines: lines,
		TaxTotals: SumInvoiceTax(lines), PaidAtIssue: true, PrepaidMinor: 7975, KeepUntil: "2036-12-31", Payments: []ShopInvoicePayment{
			{ID: "t1", Kind: InvoicePaymentIn, Method: "stripe", AmountMinor: 7975, Currency: "EUR", At: at}}}
}

func TestSumInvoiceTaxKeepsEachCategoryReasonAndRateApart(t *testing.T) {
	got := issuedInvoice().TaxTotals
	if len(got) != 2 || got[0].NetMinor != 2500 || got[0].TaxMinor != 475 || got[1].TaxCategory != TaxCategoryOutsideScope || got[1].NetMinor != 5000 {
		t.Fatalf("tax totals %+v", got)
	}
}

// A document is held to its figures before it leaves the shop and before a plugin books or sends it.
func TestAnIssuedDocumentIsHeldToItsFigures(t *testing.T) {
	if err := issuedInvoice().Validate(); err != nil {
		t.Fatalf("a well-formed document was refused: %v", err)
	}
	for name, breakIt := range map[string]func(d *ShopInvoice){
		"no sequence":                    func(d *ShopInvoice) { d.Sequence = 0 },
		"an unknown kind":                func(d *ShopInvoice) { d.Kind = "receipt" },
		"no number":                      func(d *ShopInvoice) { d.Number = "" },
		"a total that is not its parts":  func(d *ShopInvoice) { d.TotalMinor++ },
		"a net that is not its lines'":   func(d *ShopInvoice) { d.NetMinor++; d.TotalMinor++ },
		"a gross that is not net + VAT":  func(d *ShopInvoice) { d.Lines[0].GrossMinor++ },
		"VAT totals not its lines'":      func(d *ShopInvoice) { d.TaxTotals[0].TaxMinor++ },
		"VAT on a line outside the VAT":  func(d *ShopInvoice) { d.Lines[1].RateBps = 1900 },
		"a reason of another category":   func(d *ShopInvoice) { d.Lines[0].TaxReason = TaxReasonExport },
		"an unknown kind of line":        func(d *ShopInvoice) { d.Lines[0].Kind = "discount" },
		"an invoice that amends one":     func(d *ShopInvoice) { d.Amends = &ShopInvoiceAmends{InvoiceID: "i0"} },
		"a credit note that names none":  func(d *ShopInvoice) { d.Kind = InvoiceKindCreditNote },
		"a correction with no now":       func(d *ShopInvoice) { d.Kind = InvoiceKindCorrection; d.Amends = &ShopInvoiceAmends{} },
		"a day that is not one":          func(d *ShopInvoice) { d.IssueDate = "2026-02-30" },
		"no end of keeping":              func(d *ShopInvoice) { d.KeepUntil = "" },
		"a currency that is not one":     func(d *ShopInvoice) { d.Currency = "euro" },
		"a negative payment":             func(d *ShopInvoice) { d.Payments[0].AmountMinor = -1 },
		"an electronic copy with no day": func(d *ShopInvoice) { d.EInvoice = &EInvoiceStatus{State: EInvoiceSent} },
	} {
		d := issuedInvoice()
		breakIt(&d)
		if d.Validate() == nil {
			t.Errorf("%s: the document was accepted", name)
		}
	}
}

func TestEveryTaxReasonHasItsCategory(t *testing.T) {
	for reason, category := range categoryOfReason {
		if TaxCategoryOf(reason) != category || category == "" {
			t.Errorf("%s: %q", reason, TaxCategoryOf(reason))
		}
	}
	if TaxCategoryOf("nothing") != "" {
		t.Error("an unknown reason has a category")
	}
}

// A document sent never goes back to pending: that is what keeps it from being sent twice.
func TestADocumentIsSentOnce(t *testing.T) {
	for _, done := range []string{EInvoicePending, EInvoiceSent, EInvoiceDelivered, EInvoiceAccepted} {
		if EInvoiceMayFollow(done, EInvoicePending) {
			t.Errorf("a document that is %s may be claimed for sending again", done)
		}
	}
	for _, free := range []string{"", EInvoiceFailed, EInvoiceRejected, EInvoiceCancelled, EInvoiceExported} {
		if !EInvoiceMayFollow(free, EInvoicePending) {
			t.Errorf("a document that is %q cannot be sent", free)
		}
	}
	for _, s := range EInvoiceStates() {
		if _, known := einvoiceNext[s]; !known {
			t.Errorf("%s has no rule for what follows it", s)
		}
		for _, next := range einvoiceNext[s] {
			if _, known := einvoiceNext[next]; !known {
				t.Errorf("%s may be followed by %q, which is no state", s, next)
			}
		}
	}
}

func TestAStatusSaysWhyAndNeverWho(t *testing.T) {
	ok := EInvoiceStatusRequest{InvoiceID: "i1", EInvoiceStatus: EInvoiceStatus{State: EInvoiceFailed, Network: "peppol",
		Format: "peppol_bis_3", At: time.Now(), Reason: "the receiver is not on the network"}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, breakIt := range map[string]func(r *EInvoiceStatusRequest){
		"no document":        func(r *EInvoiceStatusRequest) { r.InvoiceID = "" },
		"an unknown state":   func(r *EInvoiceStatusRequest) { r.State = "lost" },
		"no moment":          func(r *EInvoiceStatusRequest) { r.At = time.Time{} },
		"a failure, no why":  func(r *EInvoiceStatusRequest) { r.Reason = " " },
		"a reason on lines":  func(r *EInvoiceStatusRequest) { r.Reason = "a\nb" },
		"a reason too long":  func(r *EInvoiceStatusRequest) { r.Reason = strings.Repeat("x", MaxEInvoiceReason+1) },
		"a digest that isnt": func(r *EInvoiceStatusRequest) { r.DocumentSHA256 = "abc" },
		"a network's name":   func(r *EInvoiceStatusRequest) { r.Network = "Peppol Network" },
		"its own writer":     func(r *EInvoiceStatusRequest) { r.WrittenBy = "me" },
	} {
		r := ok
		breakIt(&r)
		if r.Validate() == nil {
			t.Errorf("%s: the status was accepted", name)
		}
	}
}

// An event names nobody: whatever of the parties a document holds, its event carries a country and no more.
func TestADocumentEventNamesNobody(t *testing.T) {
	d := issuedInvoice()
	d.Buyer = ShopInvoiceBuyer{Name: "SECRET-NAME", Company: "SECRET-COMPANY", VATID: "SECRET-VAT", VATIDUnconfirmed: "SECRET-UNC",
		PeppolID: "SECRET-PEPPOL", BuyerReference: "SECRET-REF", PurchaseOrder: "SECRET-PO", CustomerUserID: "SECRET-USER", Email: "SECRET-MAIL",
		TaxExemptReason: "SECRET-WHY", Address: ShopInvoiceAddress{Line1: "SECRET-STREET", City: "SECRET-CITY", Country: "DE"}, Business: true}
	e := ShopInvoiceEventFor(d, "evt")
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("the event carries the buyer's data: %s", raw)
	}
	if _, err := DecodeShopInvoiceEvent(EventInvoiceIssued, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeShopInvoiceEvent(EventCreditNoteIssued, raw); err == nil {
		t.Fatal("an event delivered under another's name was accepted")
	}
}

func TestAPageIsWhatWasAskedFor(t *testing.T) {
	d := issuedInvoice()
	req := ShopInvoicesRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31"}
	if err := (ShopInvoicesAnswer{Invoices: []ShopInvoice{d}}).ValidateFor(req); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]ShopInvoicesRequest{
		"another month": {IssuedFrom: "2026-11-01", IssuedTo: "2026-11-30"},
		"another kind":  {IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31", Kinds: []string{InvoiceKindCreditNote}},
	} {
		if (ShopInvoicesAnswer{Invoices: []ShopInvoice{d}}).ValidateFor(r) == nil {
			t.Errorf("%s: a document not asked for was accepted", name)
		}
	}
	mail := d
	mail.Buyer.Email = "buyer@example.com"
	if (ShopInvoicesAnswer{Invoices: []ShopInvoice{mail}}).ValidateFor(req) == nil {
		t.Error("a page carried a buyer's email")
	}
	if (ShopInvoiceAnswer{Found: true, Invoice: &mail}).ValidateFor(ShopInvoiceRequest{InvoiceID: "i1"}) == nil {
		t.Error("invoice.get answered an email nobody asked for")
	}
	issuedMail := ShopIssuedAnswer{Invoices: []ShopInvoice{mail}}
	if issuedMail.ValidateFor(ShopIssuedRequest{}) == nil {
		t.Error("issued.read answered an email nobody asked for")
	}
	if err := issuedMail.ValidateFor(ShopIssuedRequest{WithContact: true}); err != nil {
		t.Errorf("issued.read may not answer the email it was asked for: %v", err)
	}
	if err := (ShopIssuedAnswer{Invoices: []ShopInvoice{d}}).ValidateFor(ShopIssuedRequest{WithContact: true}); err != nil {
		t.Errorf("a forgotten buyer has no email to answer: %v", err)
	}
	if (ShopIssuedAnswer{Invoices: []ShopInvoice{d}}).ValidateFor(ShopIssuedRequest{AfterSequence: 3}) == nil {
		t.Error("issued.read answered a document at its own sequence")
	}
	if (ShopIssuedAnswer{More: true}).ValidateFor(ShopIssuedRequest{}) == nil {
		t.Error("issued.read promised more after nothing")
	}
	for _, r := range []ShopInvoicesRequest{{}, {IssuedFrom: "2026-12-31", IssuedTo: "2026-12-01"},
		{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31", Limit: MaxShopInvoicesPage + 1},
		{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31", Kinds: []string{"x"}}} {
		if r.Validate() == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	if (ShopInvoiceRequest{}).Validate() == nil || (ShopInvoiceRequest{InvoiceID: "a", Number: "b"}).Validate() == nil {
		t.Error("invoice.get names one document, once")
	}
}

// depositSale is an order's four documents: a deposit of a fifth, a part of it given back, and the invoice that takes the rest of it off.
func depositSale(t *testing.T) (deposit, back, invoice ShopInvoice) {
	t.Helper()
	make := func(kind, number string, net int64) ShopInvoice {
		l := ShopInvoiceLine{Position: 1, Kind: InvoiceLineGoods, Description: "Lamp", Quantity: 1, UnitNetMinor: net, NetMinor: net, TaxMinor: net / 5, GrossMinor: net + net/5,
			RateBps: 2000, TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged}
		d := issuedInvoice()
		d.Kind, d.Number, d.InvoiceID, d.Lines = kind, number, "id-"+number, []ShopInvoiceLine{l}
		d.NetMinor, d.TaxMinor, d.TotalMinor, d.TaxTotals = net, net/5, net+net/5, SumInvoiceTax(d.Lines)
		d.PrepaidMinor = d.TotalMinor
		return d
	}
	deposit, back, invoice = make(InvoiceKindDeposit, "DEP-1", 2000), make(InvoiceKindDepositCredit, "DCN-1", -500), make(InvoiceKindInvoice, "INV-1", 10000)
	back.Amends = &ShopInvoiceAmends{InvoiceID: deposit.InvoiceID, Number: deposit.Number, IssueDate: deposit.IssueDate}
	invoice.Deposits = []ShopInvoiceDeposit{{InvoiceID: deposit.InvoiceID, Number: deposit.Number, IssueDate: deposit.IssueDate, CreditNotes: []string{back.Number},
		NetMinor: 1500, TaxMinor: 300, TotalMinor: 1800, TaxTotals: []ShopInvoiceTax{{TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged, RateBps: 2000, NetMinor: 1500, TaxMinor: 300}}}}
	return deposit, back, invoice
}

// EACH PART OF A SALE ON DEPOSIT IS OWED ONCE: what the documents make owed adds up to the sale, whatever the deposit was.
func TestADepositsVATIsOwedOnce(t *testing.T) {
	deposit, back, invoice := depositSale(t)
	var net, tax int64
	for _, d := range []ShopInvoice{deposit, back, invoice} {
		if err := d.Validate(); err != nil {
			t.Fatal(err)
		}
		if err := ShopInvoiceEventFor(d, "evt").Validate(); err != nil {
			t.Error(err)
		}
		for _, due := range d.TaxDue() {
			net, tax = net+due.NetMinor, tax+due.TaxMinor
		}
	}
	if net != invoice.NetMinor || tax != invoice.TaxMinor || invoice.TaxTotals[0].NetMinor != 10000 {
		t.Errorf("owed %d and %d of a sale of %d and %d", net, tax, invoice.NetMinor, invoice.TaxMinor)
	}
	other := invoice
	other.Deposits = []ShopInvoiceDeposit{invoice.Deposits[0]}
	other.Deposits[0].TaxTotals = []ShopInvoiceTax{{TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged, RateBps: 1000, NetMinor: 1500, TaxMinor: 300}}
	if due := other.TaxDue(); len(due) != 2 || due[1].NetMinor != -1500 { // a rate the invoice no longer has
		t.Errorf("%+v", due)
	}
	// Goods called off whose deposit was not given back yet: the invoice of the rest takes off more than it charges, and is told all the same.
	more := invoice
	more.Deposits = nil
	for range 7 {
		more.Deposits = append(more.Deposits, invoice.Deposits[0])
	}
	if err := more.Validate(); err != nil || more.TaxDue()[0].TaxMinor != 2000-7*300 {
		t.Errorf("takes off more than it charges: %v, %+v", err, more.TaxDue())
	}
	deposit.PaymentID = "t1"
	if err := deposit.Validate(); err != nil {
		t.Error(err)
	}
	for name, breakIt := range map[string]func() ShopInvoice{
		"a deposit that amends":       func() ShopInvoice { d := deposit; d.Amends = back.Amends; return d },
		"a deposit of money back":     func() ShopInvoice { d := back; d.Kind, d.Amends = InvoiceKindDeposit, nil; return d },
		"a credit that names none":    func() ShopInvoice { d := back; d.Amends = nil; return d },
		"a credit of money that came": func() ShopInvoice { d := deposit; d.Kind, d.Amends = InvoiceKindDepositCredit, back.Amends; return d },
		"a deposit taken off a deposit": func() ShopInvoice {
			d := deposit
			d.Deposits = invoice.Deposits
			return d
		},
		"an invoice for a payment": func() ShopInvoice { d := invoice; d.PaymentID = "t1"; return d },
		"a deduction that is not its VAT": func() ShopInvoice {
			d := invoice
			d.Deposits = []ShopInvoiceDeposit{invoice.Deposits[0]}
			d.Deposits[0].TaxMinor, d.Deposits[0].TotalMinor = 299, 1799
			return d
		},
	} {
		if breakIt().Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// NOTHING OF A DEPOSIT IS TOLD TO A READER THAT DID NOT ASK: one built before it refuses the whole page.
func TestADepositIsToldOnlyWhereItIsAskedFor(t *testing.T) {
	deposit, back, invoice := depositSale(t)
	for i, d := range []*ShopInvoice{&deposit, &back, &invoice} {
		d.Sequence = int64(i + 1)
	}
	plain := invoice
	plain.Deposits = nil
	days := ShopInvoicesRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31"}
	for _, asked := range []bool{false, true} {
		days.WithDeposits = asked
		for _, d := range []ShopInvoice{deposit, back, invoice, plain} {
			of := !asked && d.Deposits == nil && d.Kind == InvoiceKindInvoice || asked
			for read, err := range map[string]error{
				"invoice.get":   (ShopInvoiceAnswer{Found: true, Invoice: &d}).ValidateFor(ShopInvoiceRequest{InvoiceID: d.InvoiceID, WithDeposits: asked}),
				"invoices.list": (ShopInvoicesAnswer{Invoices: []ShopInvoice{d}}).ValidateFor(days),
				"issued.read":   (ShopIssuedAnswer{Invoices: []ShopInvoice{d}}).ValidateFor(ShopIssuedRequest{WithDeposits: asked}),
			} {
				if (err == nil) != of {
					t.Errorf("asked %v, %s of %s: %v", asked, read, d.Number, err)
				}
			}
		}
		days.Kinds = []string{InvoiceKindDeposit}
		if err := days.Validate(); (err == nil) != asked {
			t.Errorf("asked %v, the kind named: %v", asked, err)
		}
		days.Kinds = nil
		sums := ShopInvoicesTotalsAnswer{Totals: SumShopInvoices([]ShopInvoice{deposit})}
		if err := sums.ValidateFor(ShopInvoicesTotalsRequest{WithDeposits: asked}); (err == nil) != asked {
			t.Errorf("asked %v, invoices.totals: %v", asked, err)
		}
	}
	for _, e := range ShopInvoiceEventTypes() {
		for _, k := range []string{InvoiceKindDeposit, InvoiceKindDepositCredit} {
			if ShopInvoiceEventOf(k) == e || !ShopDepositKind(k) {
				t.Errorf("%s is announced to who subscribes to an order's documents", k)
			}
		}
	}
}

// What a period adds up to is refused when it cannot be: a row twice, of nothing, or whose net and VAT are not its total.
func TestTotalsThatDoNotAddUpAreRefused(t *testing.T) {
	ok := ShopInvoicesTotal{Kind: InvoiceKindInvoice, Currency: "EUR", Documents: 2, NetMinor: 100, TaxMinor: 20, TotalMinor: 120}
	req := ShopInvoicesTotalsRequest{IssuedFrom: "2026-12-01", IssuedTo: "2026-12-31"}
	change := func(f func(*ShopInvoicesTotal)) []ShopInvoicesTotal { c := ok; f(&c); return []ShopInvoicesTotal{c} }
	for name, c := range map[string]struct {
		rows []ShopInvoicesTotal
		good bool
	}{
		"right": {[]ShopInvoicesTotal{ok}, true}, "none": {nil, true}, "twice": {[]ShopInvoicesTotal{ok, ok}, false},
		"of nothing": {change(func(t *ShopInvoicesTotal) { t.Documents = 0 }), false}, "off by one": {change(func(t *ShopInvoicesTotal) { t.TotalMinor++ }), false},
		"no kind": {change(func(t *ShopInvoicesTotal) { t.Kind = "receipt" }), false}, "no currency": {change(func(t *ShopInvoicesTotal) { t.Currency = "eur" }), false},
	} {
		if err := (ShopInvoicesTotalsAnswer{Totals: c.rows}).ValidateFor(req); (err == nil) != c.good {
			t.Errorf("%s: %v", name, err)
		}
	}
	if (ShopInvoicesTotalsRequest{IssuedFrom: "2026-12-31", IssuedTo: "2026-12-01"}).Validate() == nil {
		t.Error("days out of order were taken")
	}
	docs := []ShopInvoice{{Kind: InvoiceKindInvoice, Currency: "EUR", NetMinor: 60, TaxMinor: 12, TotalMinor: 72}, {Kind: InvoiceKindInvoice, Currency: "EUR", NetMinor: 40, TaxMinor: 8, TotalMinor: 48},
		{Kind: InvoiceKindCreditNote, Currency: "EUR", NetMinor: -40, TaxMinor: -8, TotalMinor: -48}}
	if got := SumShopInvoices(docs); len(got) != 2 || got[1] != ok || got[0].TotalMinor != -48 {
		t.Errorf("%+v", got)
	}
}

// An invoice says what of it was paid when it was issued, and "paid" only when that was all of it.
func TestAPartPaidInvoiceIsNotPaid(t *testing.T) {
	line := ShopInvoiceLine{Position: 1, Kind: InvoiceLineGoods, Description: "Mug", Quantity: 1, UnitNetMinor: 100, NetMinor: 100, TaxMinor: 20, GrossMinor: 120, RateBps: 2000,
		TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged}
	for _, c := range []struct {
		prepaid int64
		paid    bool
		good    bool
	}{{120, true, true}, {50, false, true}, {0, false, true}, {50, true, false}, {120, false, false}, {121, false, false}, {-1, false, false}} {
		d := ShopInvoice{Sequence: 1, InvoiceID: "i", Kind: InvoiceKindInvoice, Number: "INV-1", IssueDate: "2026-12-21", IssuedAt: time.Now(), SupplyDate: "2026-12-21", OrderID: "o",
			Currency: "EUR", NetMinor: 100, TaxMinor: 20, TotalMinor: 120, Lines: []ShopInvoiceLine{line}, TaxTotals: SumInvoiceTax([]ShopInvoiceLine{line}), KeepUntil: "2036-12-31",
			PrepaidMinor: c.prepaid, PaidAtIssue: c.paid}
		if err := d.Validate(); (err == nil) != c.good {
			t.Errorf("%d of 120, paid %v: %v", c.prepaid, c.paid, err)
		}
	}
}

// A credit note says what of it was given back when it was issued, in its own sign; a correction settles nothing itself.
func TestACreditNoteSaysWhatWasGivenBackAlready(t *testing.T) {
	line := ShopInvoiceLine{Position: 1, Kind: InvoiceLineGoods, Description: "Mug", Quantity: -1, UnitNetMinor: 100, NetMinor: -100, TaxMinor: -20, GrossMinor: -120, RateBps: 2000,
		TaxCategory: TaxCategoryStandard, TaxReason: TaxReasonCharged}
	for _, c := range []struct {
		kind    string
		prepaid int64
		paid    bool
		good    bool
	}{{InvoiceKindCreditNote, -120, true, true}, {InvoiceKindCreditNote, -50, false, true}, {InvoiceKindCreditNote, 0, false, true}, {InvoiceKindCreditNote, -120, false, false},
		{InvoiceKindCreditNote, 50, false, false}, {InvoiceKindCreditNote, -121, false, false}, {InvoiceKindCorrection, 0, false, true}, {InvoiceKindCorrection, -50, false, false},
		{InvoiceKindCorrection, -120, true, false}} {
		d := ShopInvoice{Sequence: 1, InvoiceID: "i", Kind: c.kind, Number: "D-1", IssueDate: "2026-12-21", IssuedAt: time.Now(), SupplyDate: "2026-12-21", OrderID: "o",
			Currency: "EUR", NetMinor: -100, TaxMinor: -20, TotalMinor: -120, Lines: []ShopInvoiceLine{line}, TaxTotals: SumInvoiceTax([]ShopInvoiceLine{line}), KeepUntil: "2036-12-31",
			Amends: &ShopInvoiceAmends{InvoiceID: "j", Number: "INV-1", IssueDate: "2026-12-20"}, PrepaidMinor: c.prepaid, PaidAtIssue: c.paid}
		if c.kind == InvoiceKindCorrection {
			d.Corrected = &ShopInvoiceCorrected{Lines: []ShopInvoiceLine{}}
		}
		if err := d.Validate(); (err == nil) != c.good {
			t.Errorf("%s, %d of -120, paid %v: %v", c.kind, c.prepaid, c.paid, err)
		}
	}
}

// What is asked for now is a part of what the invoice had open, and nothing on any other kind.
func TestADocumentAsksForNoMoreThanItHasOpen(t *testing.T) {
	d := issuedInvoice()
	d.PaidAtIssue, d.PrepaidMinor, d.DueDate = false, d.TotalMinor-1000, "2027-01-20"
	for asked, ok := range map[int64]bool{0: true, 400: true, 1000: true, 1001: false, -1: false} {
		d.AskedMinor = asked
		if err := d.Validate(); (err == nil) != ok {
			t.Errorf("%d asked of 1000 open: %v", asked, err)
		}
	}
	credit := issuedInvoice()
	credit.Kind, credit.Amends = InvoiceKindCreditNote, &ShopInvoiceAmends{InvoiceID: "j", Number: "INV-1", IssueDate: "2026-12-20"}
	credit.PaidAtIssue, credit.PrepaidMinor = false, 0
	if err := credit.Validate(); err != nil {
		t.Fatal(err)
	}
	if credit.AskedMinor = 1; credit.Validate() == nil {
		t.Error("a credit note asks for money")
	}
	added := d
	added.Kind, added.Amends, added.DueDate, added.PrepaidMinor = InvoiceKindCorrection, credit.Amends, "", 0
	added.Corrected = &ShopInvoiceCorrected{Lines: d.Lines, NetMinor: d.NetMinor, TaxMinor: d.TaxMinor, TotalMinor: d.TotalMinor}
	for asked, ok := range map[int64]bool{0: true, d.TotalMinor: true, d.TotalMinor + 1: false} {
		added.AskedMinor = asked
		if err := added.Validate(); (err == nil) != ok {
			t.Errorf("a correction that adds %d asks for %d: %v", d.TotalMinor, asked, err)
		}
	}
}
