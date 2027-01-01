package nildatest

import (
	"context"
	"strconv"
	"sync"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// ShopLedger is a fake shop for a plugin that uses shop.ledger/v1 (SHOP_LEDGER.md): it keeps the movements it is given as
// the shop would — each the next sequence, checked by the SDK, never changed after — and answers the three reads. Register
// it on a Services desk: desk.Provider("ecommerce", shop). For a plugin that reads the documents too, register ShopInvoices
// beside it under a key of its own.
type ShopLedger struct {
	mu    sync.Mutex
	facts []nilda.ShopLedgerFact
	// Numbering, while true, is a shop that has not numbered its whole past: every answer says complete false.
	Numbering bool
	// Page, when set, is the most facts a page holds, whatever was asked for.
	Page int
}

// NewShopLedger is a shop no money moved in yet.
func NewShopLedger() *ShopLedger { return &ShopLedger{} }

// centralEurope is the calendar the shop counts days in. Without the time zone's data it is an hour ahead of UTC.
var centralEurope = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Brussels"); err == nil {
		return l
	}
	return time.FixedZone("CET", 3600)
}()

// Move keeps one movement: its sequence is the next, its id, its day and its currency (EUR) are filled when they are empty,
// and its direction is its kind's. A movement the contract refuses is refused here.
func (s *ShopLedger) Move(f nilda.ShopLedgerFact) (nilda.ShopLedgerFact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f.Sequence = int64(len(s.facts)) + 1
	if f.FactID == "" {
		f.FactID = "fact-" + strconv.FormatInt(f.Sequence, 10)
	}
	if f.Day == "" {
		f.Day = f.MovedAt.In(centralEurope).Format(time.DateOnly)
	}
	if f.Currency == "" {
		f.Currency = "EUR"
	}
	if f.Direction == "" {
		f.Direction = nilda.LedgerDirectionOf(f.Kind)
	}
	if err := f.Validate(); err != nil {
		return nilda.ShopLedgerFact{}, err
	}
	s.facts = append(s.facts, f)
	return f, nil
}

// Settle names the document a movement settles, as the shop does when it is issued after the money moved: the one thing of a
// movement a later read may answer otherwise.
func (s *ShopLedger) Settle(sequence int64, invoice, creditNote, correction string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := &s.facts[sequence-1]
	f.InvoiceNumber, f.CreditNoteNumber, f.CorrectionNumber = invoice, creditNote, correction
}

// SettleBooks names the shop's entry a movement of a marketplace-invoiced order settles, once it is written.
func (s *ShopLedger) SettleBooks(sequence int64, number string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.facts[sequence-1].BooksNumber = number
}

func (s *ShopLedger) page(after int64, limit int, in func(nilda.ShopLedgerFact) bool) nilda.ShopLedgerFacts {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit == 0 {
		limit = nilda.MaxShopLedgerPage
	}
	if s.Page > 0 {
		limit = min(limit, s.Page)
	}
	a := nilda.ShopLedgerFacts{Facts: []nilda.ShopLedgerFact{}, Complete: !s.Numbering}
	for _, f := range s.facts {
		if f.Sequence <= after || !in(f) {
			continue
		}
		if len(a.Facts) == limit {
			a.More = true
			break
		}
		a.Facts = append(a.Facts, f)
	}
	return a
}

// ShopLedger answers facts.read.
func (s *ShopLedger) ShopLedger(_ context.Context, req nilda.ShopLedgerReadRequest) (nilda.ShopLedgerFacts, error) {
	return s.page(req.AfterSequence, req.Limit, func(nilda.ShopLedgerFact) bool { return true }), nil
}

// ShopLedgerPeriod answers facts.list.
func (s *ShopLedger) ShopLedgerPeriod(_ context.Context, req nilda.ShopLedgerListRequest) (nilda.ShopLedgerFacts, error) {
	return s.page(req.AfterSequence, req.Limit, func(f nilda.ShopLedgerFact) bool { return f.Day >= req.From && f.Day <= req.To }), nil
}

// ShopLedgerSums answers facts.totals.
func (s *ShopLedger) ShopLedgerSums(_ context.Context, req nilda.ShopLedgerTotalsRequest) (nilda.ShopLedgerTotalsAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var in []nilda.ShopLedgerFact
	for _, f := range s.facts {
		if f.Day >= req.From && f.Day <= req.To {
			in = append(in, f)
		}
	}
	return nilda.ShopLedgerTotalsAnswer{Totals: nilda.SumShopLedger(in), Complete: !s.Numbering}, nil
}

// ServiceMethods answers shop.ledger/v1, each request and answer checked by the SDK.
func (s *ShopLedger) ServiceMethods() []nilda.ServiceMethod { return nilda.ShopLedgerMethods(s) }
