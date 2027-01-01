package nilda

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// THE SHOP'S MONEY MOVEMENTS (SHOP_LEDGER.md). EXPERIMENTAL.
//
// shop.invoices/v1 says what was sold. This contract says what the money did: what came in, what went back, what a bank
// took and gave back, and what the shop owes on vouchers that belong to no order. A plugin that keeps books needs both.
//
//	shop.ledger/v1  the shop PROVIDES: facts.read, facts.list, facts.totals.
//
// A FACT IS A THING THAT HAPPENED, NOT A ROW AS IT STANDS. A refund that a bank sent back is two facts, each on its own day:
// refund, then refund_returned. Told once, a fact never changes and never disappears; what undoes it is another fact.
//
// SEQUENCES ARE GIVEN AFTER THE COMMIT, by one writer, and never change. Keep the last one you handled and ask for what
// came after it (facts.read). There is no event: ask as often as you need to be up to date.

// ContractShopLedger is the shop's money movements.
const ContractShopLedger = "shop.ledger/v1"

// Its methods.
const (
	ShopLedgerRead   = "facts.read"
	ShopLedgerList   = "facts.list"
	ShopLedgerTotals = "facts.totals"
)

// What a fact is (ShopLedgerFact.Kind). The list is closed: a plugin that books money must stop at a movement it has no
// word for, so another kind means another version of the contract.
const (
	LedgerPayment         = "payment"
	LedgerPaymentReturned = "payment_returned" // a payment that had succeeded and did not stand
	LedgerRefund          = "refund"
	LedgerRefundReturned  = "refund_returned" // the bank sent a refund back
	// LedgerDisputeWithdrawn: the bank took disputed money out; LedgerDisputeReturned: it gave it back.
	LedgerDisputeWithdrawn = "dispute_withdrawn"
	LedgerDisputeReturned  = "dispute_returned"
	// A gift card or store credit that belongs to no order's invoice: LedgerVoucherIssued, one the owner gave;
	// LedgerVoucherAdjusted, its balance changed by something other than a purchase; LedgerVoucherExpired, it ran out with
	// money on it.
	LedgerVoucherIssued   = "voucher_issued"
	LedgerVoucherAdjusted = "voucher_adjusted"
	LedgerVoucherExpired  = "voucher_expired"
)

// Which way a fact goes (ShopLedgerFact.Direction).
const (
	LedgerIn  = "in"  // the shop has more, or owes less
	LedgerOut = "out" // the shop has less, or owes more
)

// ledgerDirection is each kind's direction; "" is a kind that goes either way.
var ledgerDirection = map[string]string{LedgerPayment: LedgerIn, LedgerPaymentReturned: LedgerOut, LedgerRefund: LedgerOut,
	LedgerRefundReturned: LedgerIn, LedgerDisputeWithdrawn: LedgerOut, LedgerDisputeReturned: LedgerIn,
	LedgerVoucherIssued: LedgerOut, LedgerVoucherAdjusted: "", LedgerVoucherExpired: LedgerIn}

// LedgerDirectionOf is the way every fact of a kind goes; "" for one that goes either way, and for a kind there is not.
func LedgerDirectionOf(kind string) string { return ledgerDirection[kind] }

func ledgerOfVoucher(kind string) bool {
	return kind == LedgerVoucherIssued || kind == LedgerVoucherAdjusted || kind == LedgerVoucherExpired
}

// Why no invoice of the shop's will ever settle an order's money (ShopLedgerFact.NoInvoice).
const (
	// NoInvoiceMarketplaceInvoices: a marketplace issues this order's invoices for the merchant. The sale's figures are the
	// shop's entries (shop.invoices/v1 with_marketplace_entries), named in BooksNumber.
	NoInvoiceMarketplaceInvoices = "marketplace_invoices"
	// NoInvoiceMarketplaceCollectedTax: the marketplace collected and owes the tax of this sale. The fact's amount is
	// without that tax, and the shop owes none on it.
	NoInvoiceMarketplaceCollectedTax = "marketplace_collected_tax"
)

// ShopLedgerFact is one movement of money, or of what the shop owes on a voucher.
type ShopLedgerFact struct {
	// FactID is the same on every read; Sequence is its place in the order the shop learned of them.
	FactID   string `json:"fact_id"`
	Sequence int64  `json:"sequence"`
	Kind     string `json:"kind"`
	// MovedAt is when the shop learned that it happened, or found it (a card's last day that passed): a processor's own
	// booking can be days apart. Estimated: the shop rewrote the row before it kept such moments, and this is the nearest it still knows.
	MovedAt   time.Time `json:"moved_at"`
	Estimated bool      `json:"moved_at_estimated,omitempty"`
	// Day is MovedAt's day in the calendar the shop numbers its documents by (ShopInvoice.IssueDate). Use it as it is.
	Day string `json:"day"`
	// AmountMinor is never negative; Direction says which way.
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Direction   string `json:"direction"`
	OrderID     string `json:"order_id,omitempty"` // "" for a voucher's
	OrderRef    string `json:"order_ref,omitempty"`
	// The document this money settles: a refund's CreditNoteNumber, or the CorrectionNumber of the corrected invoice whose
	// difference it is, or the order's InvoiceNumber. "" is a document that is not issued YET, and a later read of the same
	// fact may name it: these numbers are looked up when you ask, they are not part of what never changes. NoCreditNote is
	// the shop's code for why a refund has no credit note and gets none.
	InvoiceNumber    string `json:"invoice_number,omitempty"`
	CreditNoteNumber string `json:"credit_note_number,omitempty"`
	CorrectionNumber string `json:"correction_number,omitempty"`
	NoCreditNote     string `json:"no_credit_note,omitempty"`
	// NoInvoice says that NO invoice of the shop's will ever settle this order's money, and why (NoInvoice…; a code this
	// SDK does not know may come later: book nothing on a guess). The three numbers above are then "" for good.
	// BooksNumber is the shop's entry this money settles (marketplace_invoices: ShopInvoice.Number of an entry), "" while
	// it is not written yet. MarketplaceOrderID is the marketplace's own number of the order.
	NoInvoice          string `json:"no_invoice,omitempty"`
	BooksNumber        string `json:"books_number,omitempty"`
	MarketplaceOrderID string `json:"marketplace_order_id,omitempty"`
	// Gateway is who moved the money: a payment plugin's key, or gift_card, store_credit, or the way it was paid by hand. A
	// refund's is its payment's. Instrument is what was paid with, where the shop knows it. GatewayReference is the
	// processor's own id, a card's when a card paid, a dispute's of a dispute; "" for money recorded by hand.
	Gateway          string `json:"gateway,omitempty"`
	Instrument       string `json:"instrument,omitempty"`
	GatewayReference string `json:"gateway_reference,omitempty"`
	// ParentID is the shop's own id of the payment a refund is of.
	ParentID string `json:"parent_id,omitempty"`
	// CarriedBy, on a dispute_returned: the processor showed one withdrawal as two disputes, and that other dispute carries
	// the money. NOTHING CAME BACK: this fact takes back the withdrawal that was told twice.
	CarriedBy string `json:"carried_by,omitempty"`
	// VoucherID is the card or credit a voucher fact is of, never its code, or the order line when that sold several;
	// RefundID the refund or chargeback that ended the order that bought it.
	VoucherID string `json:"voucher_id,omitempty"`
	RefundID  string `json:"refund_id,omitempty"`
	// What the processor kept, and the payout the money came in. NIL OR EMPTY IS NOT KNOWN, never none: no processor tells
	// the shop today.
	FeeMinor    *int64     `json:"fee_minor,omitempty"`
	FeeCurrency string     `json:"fee_currency,omitempty"`
	PayoutID    string     `json:"payout_id,omitempty"`
	PayoutAt    *time.Time `json:"payout_at,omitempty"`
}

// Validate refuses a fact no book could hold.
func (f ShopLedgerFact) Validate() error {
	way, known := ledgerDirection[f.Kind]
	switch {
	case !known:
		return fmt.Errorf("nilda: %q is not a kind of money movement %s knows", f.Kind, ContractShopLedger)
	case f.Sequence < 1:
		return errors.New("nilda: a money movement has a sequence of 1 or more")
	case f.AmountMinor < 0:
		return fmt.Errorf("nilda: movement %d has a negative amount: the direction says which way", f.Sequence)
	case f.Direction != LedgerIn && f.Direction != LedgerOut, way != "" && f.Direction != way:
		return fmt.Errorf("nilda: movement %d is a %s going %q", f.Sequence, f.Kind, f.Direction)
	case ledgerOfVoucher(f.Kind) != (f.VoucherID != ""), ledgerOfVoucher(f.Kind) == (f.OrderID != ""):
		return fmt.Errorf("nilda: movement %d is an order's or a voucher's, by its kind", f.Sequence)
	case f.CarriedBy != "" && f.Kind != LedgerDisputeReturned:
		return fmt.Errorf("nilda: movement %d is a %s that another dispute carries", f.Sequence, f.Kind)
	case (f.CreditNoteNumber != "" || f.NoCreditNote != "") && f.Kind != LedgerRefund && f.Kind != LedgerRefundReturned:
		return fmt.Errorf("nilda: movement %d is a %s with a credit note", f.Sequence, f.Kind)
	case f.NoInvoice != "" && (f.OrderID == "" || f.InvoiceNumber != "" || f.CreditNoteNumber != "" || f.CorrectionNumber != ""):
		return fmt.Errorf("nilda: movement %d has no invoice to come and names a document, or no order", f.Sequence)
	case f.BooksNumber != "" && f.NoInvoice != NoInvoiceMarketplaceInvoices, f.MarketplaceOrderID != "" && f.NoInvoice == "":
		return fmt.Errorf("nilda: movement %d names a marketplace's entry or order without saying the marketplace's sale", f.Sequence)
	case f.MovedAt.IsZero():
		return fmt.Errorf("nilda: movement %d says no moment", f.Sequence)
	case (f.FeeMinor == nil) != (f.FeeCurrency == ""):
		return fmt.Errorf("nilda: movement %d has a fee without its currency, or a currency without a fee", f.Sequence)
	}
	if f.FeeCurrency != "" {
		if err := validCurrency("the fee's currency", f.FeeCurrency); err != nil {
			return err
		}
	}
	if err := invoiceDay("the movement's day", f.Day, true); err != nil {
		return err
	}
	if day, _ := time.Parse(time.DateOnly, f.Day); f.MovedAt.Sub(day) < -24*time.Hour || f.MovedAt.Sub(day) > 48*time.Hour {
		return fmt.Errorf("nilda: movement %d moved at %s and says its day is %s", f.Sequence, f.MovedAt.Format(time.RFC3339), f.Day)
	}
	if err := attributeText("fact_id", f.FactID, 64, true); err != nil {
		return err
	}
	for _, t := range []struct{ what, v string }{{"order_id", f.OrderID}, {"order_ref", f.OrderRef}, {"invoice_number", f.InvoiceNumber},
		{"credit_note_number", f.CreditNoteNumber}, {"correction_number", f.CorrectionNumber}, {"no_credit_note", f.NoCreditNote},
		{"no_invoice", f.NoInvoice}, {"books_number", f.BooksNumber}, {"marketplace_order_id", f.MarketplaceOrderID},
		{"gateway", f.Gateway}, {"instrument", f.Instrument}, {"gateway_reference", f.GatewayReference}, {"parent_id", f.ParentID},
		{"carried_by", f.CarriedBy}, {"voucher_id", f.VoucherID}, {"refund_id", f.RefundID}, {"payout_id", f.PayoutID}} {
		if err := attributeText(t.what, t.v, MaxShopLedgerText, false); err != nil {
			return err
		}
	}
	return validCurrency("the movement's currency", f.Currency)
}

// ---- the reads -----------------------------------------------------------------------------------------------

// The contract's bounds.
const (
	MaxShopLedgerPage     = 100 // facts a page may ask for, and the page a request naming none gets
	MaxShopLedgerText     = 255 // bytes of any one word of a fact
	maxShopLedgerTotals   = 1000
	shopLedgerReadPast    = "nilda: %s answered movements out of order, or more than asked for"
	shopLedgerMoreOfNone  = "nilda: %s says more follow after none"
	shopLedgerOutOfPeriod = "nilda: %s answered movement %d of %s, which was not asked for"
)

func ledgerLimit(n int) int {
	if n == 0 {
		return MaxShopLedgerPage
	}
	return n
}

func checkLedgerPage(after int64, limit int) error {
	if after < 0 || limit < 0 || limit > MaxShopLedgerPage {
		return fmt.Errorf("nilda: a page of money movements starts at a sequence of 0 or more and asks for at most %d", MaxShopLedgerPage)
	}
	return nil
}

func checkLedgerPeriod(from, to string) error {
	if err := invoiceDay("from", from, true); err != nil {
		return err
	}
	if err := invoiceDay("to", to, true); err != nil {
		return err
	}
	if to < from {
		return errors.New("nilda: a period of money movements ends before it begins")
	}
	return nil
}

// ShopLedgerReadRequest asks for the facts after a sequence (0: from the first).
type ShopLedgerReadRequest struct {
	AfterSequence int64 `json:"after_sequence"`
	Limit         int   `json:"limit,omitempty"`
}

// Validate refuses a request outside the bounds.
func (r ShopLedgerReadRequest) Validate() error { return checkLedgerPage(r.AfterSequence, r.Limit) }

// ShopLedgerListRequest asks for the facts whose day is in a period, both days included, after a sequence.
type ShopLedgerListRequest struct {
	From          string `json:"from"`
	To            string `json:"to"`
	AfterSequence int64  `json:"after_sequence,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// Validate refuses a request outside the bounds.
func (r ShopLedgerListRequest) Validate() error {
	if err := checkLedgerPeriod(r.From, r.To); err != nil {
		return err
	}
	return checkLedgerPage(r.AfterSequence, r.Limit)
}

// ShopLedgerFacts is one page, in rising sequence. More: go on after the last fact's Sequence.
//
// Complete is whether every movement the shop knows had its sequence when this page was read. FALSE MEANS SOME ARE NOT HERE
// YET: a shop that has just been updated is still numbering its past, or a payment was made a moment ago. A plugin that
// closes a period does not close it on a page that is not complete.
// Of a period (ShopLedgerPeriod, ShopLedgerSums) it is about that period's movements only.
type ShopLedgerFacts struct {
	Facts    []ShopLedgerFact `json:"facts"`
	More     bool             `json:"more"`
	Complete bool             `json:"complete"`
}

func (a ShopLedgerFacts) validate(method string, after int64, limit int, from, to string) error {
	if len(a.Facts) > ledgerLimit(limit) {
		return fmt.Errorf(shopLedgerReadPast, method)
	}
	if a.More && len(a.Facts) == 0 {
		return fmt.Errorf(shopLedgerMoreOfNone, method)
	}
	for _, f := range a.Facts {
		if f.Sequence <= after {
			return fmt.Errorf(shopLedgerReadPast, method)
		}
		after = f.Sequence
		if from != "" && (f.Day < from || f.Day > to) {
			return fmt.Errorf(shopLedgerOutOfPeriod, method, f.Sequence, f.Day)
		}
		if err := f.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ValidateForRead checks a page of facts.read against its request.
func (a ShopLedgerFacts) ValidateForRead(r ShopLedgerReadRequest) error {
	return a.validate(ShopLedgerRead, r.AfterSequence, r.Limit, "", "")
}

// ValidateForList checks a page of facts.list against its request.
func (a ShopLedgerFacts) ValidateForList(r ShopLedgerListRequest) error {
	return a.validate(ShopLedgerList, r.AfterSequence, r.Limit, r.From, r.To)
}

// ShopLedgerTotalsRequest asks for a period's sums.
type ShopLedgerTotalsRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Validate refuses a period that is none.
func (r ShopLedgerTotalsRequest) Validate() error { return checkLedgerPeriod(r.From, r.To) }

// ShopLedgerTotal is one currency's, kind's and gateway's facts of a period.
type ShopLedgerTotal struct {
	Currency string `json:"currency"`
	Kind     string `json:"kind"`
	Gateway  string `json:"gateway,omitempty"`
	Count    int    `json:"count"`
	InMinor  int64  `json:"in_minor"`
	OutMinor int64  `json:"out_minor"`
}

// ShopLedgerTotalsAnswer is a period's sums, worked out in the shop's database apart from the pages, so a reader can prove
// it holds every fact. Complete is ShopLedgerFacts.Complete.
type ShopLedgerTotalsAnswer struct {
	Totals   []ShopLedgerTotal `json:"totals"`
	Complete bool              `json:"complete"`
}

// Validate refuses sums that are not sums.
func (a ShopLedgerTotalsAnswer) Validate() error {
	if len(a.Totals) > maxShopLedgerTotals {
		return fmt.Errorf("nilda: %s answered more than %d sums", ShopLedgerTotals, maxShopLedgerTotals)
	}
	for _, t := range a.Totals {
		way, known := ledgerDirection[t.Kind]
		if !known || t.Count < 1 || t.InMinor < 0 || t.OutMinor < 0 || (way == LedgerIn && t.OutMinor != 0) || (way == LedgerOut && t.InMinor != 0) {
			return fmt.Errorf("nilda: %s answered a sum of %q that is none", ShopLedgerTotals, t.Kind)
		}
		if err := validCurrency("the sum's currency", t.Currency); err != nil {
			return err
		}
	}
	return nil
}

// SumShopLedger is the sums of facts, as facts.totals answers them, for a reader to compare with.
func SumShopLedger(facts []ShopLedgerFact) []ShopLedgerTotal {
	type key struct{ currency, kind, gateway string }
	at, out := map[key]int{}, []ShopLedgerTotal{}
	for _, f := range facts {
		k := key{f.Currency, f.Kind, f.Gateway}
		i, seen := at[k]
		if !seen {
			i = len(out)
			at[k], out = i, append(out, ShopLedgerTotal{Currency: f.Currency, Kind: f.Kind, Gateway: f.Gateway})
		}
		out[i].Count++
		if f.Direction == LedgerIn {
			out[i].InMinor += f.AmountMinor
		} else {
			out[i].OutMinor += f.AmountMinor
		}
	}
	SortShopLedgerTotals(out)
	return out
}

// SortShopLedgerTotals puts sums in the one order both sides use: currency, kind, gateway.
func SortShopLedgerTotals(t []ShopLedgerTotal) {
	slices.SortFunc(t, func(a, b ShopLedgerTotal) int {
		for _, p := range [][2]string{{a.Currency, b.Currency}, {a.Kind, b.Kind}, {a.Gateway, b.Gateway}} {
			if p[0] != p[1] {
				if p[0] < p[1] {
					return -1
				}
				return 1
			}
		}
		return 0
	})
}

// ---- the shop's side ----------------------------------------------------------------------------------------

// ShopLedgerProvider is the shop. Declare "provides": ["shop.ledger/v1"] with service_provider.
type ShopLedgerProvider interface {
	ShopLedger(ctx context.Context, req ShopLedgerReadRequest) (ShopLedgerFacts, error)
	ShopLedgerPeriod(ctx context.Context, req ShopLedgerListRequest) (ShopLedgerFacts, error)
	ShopLedgerSums(ctx context.Context, req ShopLedgerTotalsRequest) (ShopLedgerTotalsAnswer, error)
}

// ShopLedgerMethods are the shop's methods, checking each request before the shop sees it and each answer before it leaves.
func ShopLedgerMethods(p ShopLedgerProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractShopLedger, ShopLedgerRead, func(ctx context.Context, req ShopLedgerReadRequest) (ShopLedgerFacts, error) {
			if err := req.Validate(); err != nil {
				return ShopLedgerFacts{}, err
			}
			a, err := p.ShopLedger(ctx, req)
			if err != nil {
				return ShopLedgerFacts{}, err
			}
			if a.Facts == nil {
				a.Facts = []ShopLedgerFact{} // none is an empty list on the wire, never null
			}
			return a, a.ValidateForRead(req)
		}),
		Serves(ContractShopLedger, ShopLedgerList, func(ctx context.Context, req ShopLedgerListRequest) (ShopLedgerFacts, error) {
			if err := req.Validate(); err != nil {
				return ShopLedgerFacts{}, err
			}
			a, err := p.ShopLedgerPeriod(ctx, req)
			if err != nil {
				return ShopLedgerFacts{}, err
			}
			if a.Facts == nil {
				a.Facts = []ShopLedgerFact{}
			}
			return a, a.ValidateForList(req)
		}),
		Serves(ContractShopLedger, ShopLedgerTotals, func(ctx context.Context, req ShopLedgerTotalsRequest) (ShopLedgerTotalsAnswer, error) {
			if err := req.Validate(); err != nil {
				return ShopLedgerTotalsAnswer{}, err
			}
			a, err := p.ShopLedgerSums(ctx, req)
			if err != nil {
				return ShopLedgerTotalsAnswer{}, err
			}
			if a.Totals == nil {
				a.Totals = []ShopLedgerTotal{}
			}
			return a, a.Validate()
		}),
	}
}

// ---- a plugin's side ----------------------------------------------------------------------------------------

func ledgerCall(ctx context.Context, s *Services, method string, req, out any) error {
	res, err := s.Call(ctx, ContractShopLedger, method, req, ServiceCallOptions{})
	if err != nil {
		return err
	}
	if len(res.Answers) == 0 {
		return fmt.Errorf("nilda: no shop answered %s %s", ContractShopLedger, method)
	}
	return res.Answers[0].Decode(out)
}

// ShopLedger reads the money movements after a sequence.
func (s *Services) ShopLedger(ctx context.Context, req ShopLedgerReadRequest) (ShopLedgerFacts, error) {
	if err := req.Validate(); err != nil {
		return ShopLedgerFacts{}, err
	}
	var a ShopLedgerFacts
	if err := ledgerCall(ctx, s, ShopLedgerRead, req, &a); err != nil {
		return ShopLedgerFacts{}, err
	}
	return a, a.ValidateForRead(req)
}

// ShopLedgerPeriod reads a page of the money movements of a period.
func (s *Services) ShopLedgerPeriod(ctx context.Context, req ShopLedgerListRequest) (ShopLedgerFacts, error) {
	if err := req.Validate(); err != nil {
		return ShopLedgerFacts{}, err
	}
	var a ShopLedgerFacts
	if err := ledgerCall(ctx, s, ShopLedgerList, req, &a); err != nil {
		return ShopLedgerFacts{}, err
	}
	return a, a.ValidateForList(req)
}

// ShopLedgerSums reads a period's sums, to compare with SumShopLedger of the facts read.
func (s *Services) ShopLedgerSums(ctx context.Context, req ShopLedgerTotalsRequest) (ShopLedgerTotalsAnswer, error) {
	if err := req.Validate(); err != nil {
		return ShopLedgerTotalsAnswer{}, err
	}
	var a ShopLedgerTotalsAnswer
	if err := ledgerCall(ctx, s, ShopLedgerTotals, req, &a); err != nil {
		return ShopLedgerTotalsAnswer{}, err
	}
	return a, a.Validate()
}
