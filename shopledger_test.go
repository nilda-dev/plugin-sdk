package nilda

import (
	"slices"
	"testing"
	"time"
)

func refundedFact() ShopLedgerFact {
	return ShopLedgerFact{FactID: "f1", Sequence: 4, Kind: LedgerRefund, MovedAt: time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC),
		Day: "2026-12-01", AmountMinor: 1190, Currency: "EUR", Direction: LedgerOut, OrderID: "o1", OrderRef: "NLD-1",
		InvoiceNumber: "INV-1", CreditNoteNumber: "CN-1", Gateway: "stripe", Instrument: "card", GatewayReference: "re_1", ParentID: "t1"}
}

// A movement is held to what a book needs before it leaves the shop and before a plugin books it.
func TestAMoneyMovementIsHeldToItsKind(t *testing.T) {
	if err := refundedFact().Validate(); err != nil {
		t.Fatalf("a well-formed movement was refused: %v", err)
	}
	fee := int64(25)
	for name, breakIt := range map[string]func(f *ShopLedgerFact){
		"an unknown kind":                     func(f *ShopLedgerFact) { f.Kind = "payout" },
		"no sequence":                         func(f *ShopLedgerFact) { f.Sequence = 0 },
		"a negative amount":                   func(f *ShopLedgerFact) { f.AmountMinor = -1 },
		"a refund coming in":                  func(f *ShopLedgerFact) { f.Direction = LedgerIn },
		"an adjustment going nowhere":         func(f *ShopLedgerFact) { f.Kind, f.Direction = LedgerVoucherAdjusted, "" },
		"no order":                            func(f *ShopLedgerFact) { f.OrderID = "" },
		"a refund of a voucher":               func(f *ShopLedgerFact) { f.VoucherID = "v1" },
		"a voucher of an order":               func(f *ShopLedgerFact) { *f = voucherFact(); f.OrderID = "o1" },
		"a refund another dispute carries":    func(f *ShopLedgerFact) { f.CarriedBy = "dp_2" },
		"a payment with a credit note":        func(f *ShopLedgerFact) { f.Kind, f.Direction = LedgerPayment, LedgerIn },
		"no moment":                           func(f *ShopLedgerFact) { f.MovedAt = time.Time{} },
		"a day that is not one":               func(f *ShopLedgerFact) { f.Day = "2026-02-30" },
		"a day of another month":              func(f *ShopLedgerFact) { f.Day = "2026-11-01" },
		"a currency that is not one":          func(f *ShopLedgerFact) { f.Currency = "euro" },
		"a fee in no currency":                func(f *ShopLedgerFact) { f.FeeMinor = &fee },
		"a currency of no fee":                func(f *ShopLedgerFact) { f.FeeCurrency = "EUR" },
		"a reference of more than one line":   func(f *ShopLedgerFact) { f.GatewayReference = "a\nb" },
		"a movement that cannot be named":     func(f *ShopLedgerFact) { f.FactID = "" },
		"a fee in a currency that is not one": func(f *ShopLedgerFact) { f.FeeMinor, f.FeeCurrency = &fee, "euro" },
	} {
		f := refundedFact()
		breakIt(&f)
		if f.Validate() == nil {
			t.Errorf("%s: the movement was accepted", name)
		}
	}
	for kind := range ledgerDirection {
		f := refundedFact()
		f.CreditNoteNumber = ""
		if ledgerOfVoucher(kind) {
			f = voucherFact()
		}
		if f.Kind, f.Direction = kind, LedgerDirectionOf(kind); f.Direction == "" {
			f.Direction = LedgerIn
		}
		if err := f.Validate(); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

func voucherFact() ShopLedgerFact {
	return ShopLedgerFact{FactID: "f2", Sequence: 5, Kind: LedgerVoucherIssued, MovedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		Day: "2026-12-01", AmountMinor: 5000, Currency: "EUR", Direction: LedgerOut, VoucherID: "v1"}
}

// A page is held to what was asked for: in order, after the sequence, no more than the limit, inside the period.
func TestAPageOfMoneyMovementsIsHeldToItsRequest(t *testing.T) {
	a, b := refundedFact(), voucherFact()
	read := func(after int64, limit int, more bool, facts ...ShopLedgerFact) error {
		return ShopLedgerFacts{Facts: facts, More: more}.ValidateForRead(ShopLedgerReadRequest{AfterSequence: after, Limit: limit})
	}
	if err := read(3, 2, true, a, b); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{"one already read": read(4, 0, false, a, b), "out of order": read(0, 0, false, b, a),
		"the same twice": read(0, 0, false, a, a), "more than asked for": read(0, 1, false, a, b), "more after none": read(0, 0, true),
		"another period's": ShopLedgerFacts{Facts: []ShopLedgerFact{a}}.ValidateForList(ShopLedgerListRequest{From: "2026-11-01", To: "2026-11-30"})} {
		if err == nil {
			t.Errorf("%s: the page was accepted", name)
		}
	}
	for name, err := range map[string]error{"a negative sequence": ShopLedgerReadRequest{AfterSequence: -1}.Validate(),
		"too long a page":   ShopLedgerReadRequest{Limit: MaxShopLedgerPage + 1}.Validate(),
		"a period reversed": ShopLedgerListRequest{From: "2026-12-02", To: "2026-12-01"}.Validate(),
		"no period":         ShopLedgerTotalsRequest{}.Validate()} {
		if err == nil {
			t.Errorf("%s: the request was accepted", name)
		}
	}
}

func TestSumShopLedgerKeepsCurrencyKindAndGatewayApart(t *testing.T) {
	up, down, other, dollars := voucherFact(), voucherFact(), refundedFact(), refundedFact()
	up.Kind, down.Kind, down.Direction = LedgerVoucherAdjusted, LedgerVoucherAdjusted, LedgerIn
	other.Gateway, dollars.Currency = "paypal", "USD"
	got := SumShopLedger([]ShopLedgerFact{dollars, up, down, refundedFact(), refundedFact(), other})
	want := []ShopLedgerTotal{{"EUR", LedgerRefund, "paypal", 1, 0, 1190}, {"EUR", LedgerRefund, "stripe", 2, 0, 2380},
		{"EUR", LedgerVoucherAdjusted, "", 2, 5000, 5000}, {"USD", LedgerRefund, "stripe", 1, 0, 1190}}
	if !slices.Equal(got, want) {
		t.Fatalf("sums %+v", got)
	}
	if err := (ShopLedgerTotalsAnswer{Totals: got}).Validate(); err != nil {
		t.Fatal(err)
	}
	got[0].InMinor = 1
	if (ShopLedgerTotalsAnswer{Totals: got}).Validate() == nil {
		t.Error("a sum of refunds that came in was accepted")
	}
}
