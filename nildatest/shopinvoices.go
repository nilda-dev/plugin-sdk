package nildatest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// ShopInvoices is a fake shop for a plugin that uses shop.invoices/v1 (SHOP_INVOICES.md): it issues documents as the
// shop would — each the next sequence, its totals worked out from its lines and checked by the SDK — answers the three
// reads (a deposit's documents only WithDeposits), and keeps the electronic copy's status by the shop's own rule (nilda.EInvoiceMayFollow, one plugin at a time,
// one write per key). Register it on a Services desk: desk.Provider("ecommerce", shop).
type ShopInvoices struct {
	mu     sync.Mutex
	docs   []nilda.ShopInvoice
	emails map[string]string
	status map[string][]nilda.EInvoiceStatus
	keys   map[string]nilda.EInvoiceStatusAnswer
	seq    int64
	// PageBytes, when set, ends a page before its documents pass this many bytes, as the shop does.
	PageBytes int
}

// NewShopInvoices is a shop that issued nothing yet.
func NewShopInvoices() *ShopInvoices {
	return &ShopInvoices{emails: map[string]string{}, status: map[string][]nilda.EInvoiceStatus{},
		keys: map[string]nilda.EInvoiceStatusAnswer{}}
}

// Issue keeps one document: its sequence, its totals and its tax_totals are worked out from its lines, prepaid_minor
// from paid_at_issue where that says all of it, asked_minor of an invoice with a due_date all that is open, its days from
// IssuedAt when they are empty. email is the order's address, which only a read asked WithContact answers ("" for one that
// was anonymised). A document the contract
// refuses is refused here, as the shop's own check would.
func (s *ShopInvoices) Issue(d nilda.ShopInvoice, email string) (nilda.ShopInvoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d.Sequence = s.seq + 1
	if d.InvoiceID == "" {
		d.InvoiceID = "inv-" + strconv.FormatInt(d.Sequence, 10)
	}
	if d.IssueDate == "" {
		d.IssueDate = d.IssuedAt.Format(time.DateOnly)
	}
	if d.SupplyDate == "" {
		d.SupplyDate = d.IssueDate
	}
	if d.KeepUntil == "" {
		d.KeepUntil = strconv.Itoa(d.IssuedAt.Year()+10) + "-12-31"
	}
	if d.Payments == nil {
		d.Payments = []nilda.ShopInvoicePayment{}
	}
	d.NetMinor, d.TaxMinor = 0, 0
	for i := range d.Lines {
		if d.Lines[i].Position == 0 {
			d.Lines[i].Position = i + 1
		}
		d.NetMinor += d.Lines[i].NetMinor
		d.TaxMinor += d.Lines[i].TaxMinor
	}
	d.TotalMinor, d.TaxTotals = d.NetMinor+d.TaxMinor, nilda.SumInvoiceTax(d.Lines)
	if d.PaidAtIssue {
		d.PrepaidMinor = d.TotalMinor
	}
	if d.Kind == nilda.InvoiceKindInvoice && d.DueDate != "" && d.AskedMinor == 0 {
		d.AskedMinor = d.TotalMinor - d.PrepaidMinor
	}
	if err := d.Validate(); err != nil {
		return nilda.ShopInvoice{}, err
	}
	s.seq = d.Sequence
	s.docs = append(s.docs, d)
	s.emails[d.InvoiceID] = email
	return d, nil
}

// toldTo is the documents as a reader hears them: without a deposit's, and without what an invoice takes off for one, unless it asked
// WithDeposits; without the entries of marketplace documents (IssuedBy) unless it asked WithMarketplaceEntries.
func toldTo(docs []nilda.ShopInvoice, deposits, entries bool) []nilda.ShopInvoice {
	var out []nilda.ShopInvoice
	for _, d := range docs {
		if d.IssuedBy != "" && !entries || !deposits && nilda.ShopDepositKind(d.Kind) {
			continue
		}
		if !deposits {
			d.Deposits = nil
		}
		out = append(out, d)
	}
	return out
}

// AskFor is the shop asking for minor of an issued invoice from now on (AskedMinor): 0 once it was paid, or while a hold stands.
func (s *ShopInvoices) AskFor(invoiceID string, minor int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.docs, func(d nilda.ShopInvoice) bool { return d.InvoiceID == invoiceID })
	if i < 0 {
		return fmt.Errorf("nildatest: no document %s was issued", invoiceID)
	}
	d := s.docs[i]
	d.AskedMinor = minor
	if err := d.Validate(); err != nil {
		return err
	}
	s.docs[i] = d
	return nil
}

// Deliver hands a document's event to a subscriber as Core delivers it. Deliver it twice to test that a repeat is dropped.
func (s *ShopInvoices) Deliver(ctx context.Context, h nilda.Handler, d nilda.ShopInvoice) error {
	raw, err := json.Marshal(nilda.ShopInvoiceEventFor(d, "evt-"+d.InvoiceID))
	if err != nil {
		return err
	}
	return h.HandleEvent(ctx, nilda.ShopInvoiceEventOf(d.Kind), raw)
}

// Statuses is everything said of a document's electronic copy, oldest first.
func (s *ShopInvoices) Statuses(invoiceID string) []nilda.EInvoiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.status[invoiceID])
}

// seen is a document as a read answers it now.
func (s *ShopInvoices) seen(d nilda.ShopInvoice, contact bool) nilda.ShopInvoice {
	if all := s.status[d.InvoiceID]; len(all) > 0 {
		latest := all[len(all)-1]
		d.EInvoice = &latest
	}
	if contact {
		d.Buyer.Email = s.emails[d.InvoiceID]
	}
	return d
}

// page answers docs up to limit and PageBytes, and whether more are left.
func (s *ShopInvoices) page(docs []nilda.ShopInvoice, limit int, contact bool) ([]nilda.ShopInvoice, bool) {
	if limit == 0 {
		limit = nilda.DefaultShopInvoicesPage
	}
	out, size := []nilda.ShopInvoice{}, 0
	for _, d := range docs {
		raw, _ := json.Marshal(d)
		size += len(raw)
		if len(out) == limit || (len(out) > 0 && s.PageBytes > 0 && size > s.PageBytes) {
			return out, true
		}
		out = append(out, s.seen(d, contact))
	}
	return out, false
}

// ShopInvoice answers invoice.get.
func (s *ShopInvoices) ShopInvoice(_ context.Context, req nilda.ShopInvoiceRequest) (nilda.ShopInvoiceAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range toldTo(s.docs, req.WithDeposits, req.WithMarketplaceEntries) {
		if d.InvoiceID == req.InvoiceID || (req.Number != "" && strings.EqualFold(d.Number, req.Number)) {
			found := s.seen(d, req.WithContact)
			return nilda.ShopInvoiceAnswer{Found: true, Invoice: &found}, nil
		}
	}
	return nilda.ShopInvoiceAnswer{}, nil
}

// ShopInvoices answers invoices.list.
func (s *ShopInvoices) ShopInvoices(_ context.Context, req nilda.ShopInvoicesRequest) (nilda.ShopInvoicesAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	after, _ := strconv.ParseInt(req.After, 10, 64)
	var docs []nilda.ShopInvoice
	for _, d := range toldTo(s.docs, req.WithDeposits, false) {
		if d.Sequence > after && d.IssueDate >= req.IssuedFrom && d.IssueDate <= req.IssuedTo &&
			(len(req.Kinds) == 0 || slices.Contains(req.Kinds, d.Kind)) && (!req.OnlyBusiness || d.Buyer.Business) {
			docs = append(docs, d)
		}
	}
	page, more := s.page(docs, req.Limit, false)
	a := nilda.ShopInvoicesAnswer{Invoices: page}
	if more {
		a.Next = strconv.FormatInt(page[len(page)-1].Sequence, 10)
	}
	return a, nil
}

// ShopInvoicesTotals answers invoices.totals.
func (s *ShopInvoices) ShopInvoicesTotals(_ context.Context, req nilda.ShopInvoicesTotalsRequest) (nilda.ShopInvoicesTotalsAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var docs []nilda.ShopInvoice
	for _, d := range toldTo(s.docs, req.WithDeposits, req.WithMarketplaceEntries) {
		if d.IssueDate >= req.IssuedFrom && d.IssueDate <= req.IssuedTo {
			docs = append(docs, d)
		}
	}
	return nilda.ShopInvoicesTotalsAnswer{Totals: nilda.SumShopInvoices(docs)}, nil
}

// ShopInvoicesIssued answers issued.read.
func (s *ShopInvoices) ShopInvoicesIssued(_ context.Context, req nilda.ShopIssuedRequest) (nilda.ShopIssuedAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var docs []nilda.ShopInvoice
	for _, d := range toldTo(s.docs, req.WithDeposits, req.WithMarketplaceEntries) {
		if d.Sequence > req.AfterSequence {
			docs = append(docs, d)
		}
	}
	page, more := s.page(docs, req.Limit, req.WithContact)
	return nilda.ShopIssuedAnswer{Invoices: page, More: more, MarketplaceEntries: req.WithMarketplaceEntries}, nil
}

// SetEInvoiceStatus answers einvoice_status.set.
func (s *ShopInvoices) SetEInvoiceStatus(ctx context.Context, req nilda.EInvoiceStatusRequest) (nilda.EInvoiceStatusAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := nilda.CallOf(ctx)
	key := call.Caller + "\x00" + call.IdempotencyKey
	if prior, ok := s.keys[key]; ok {
		prior.Already = true
		return prior, nil
	}
	if !slices.ContainsFunc(s.docs, func(d nilda.ShopInvoice) bool { return d.InvoiceID == req.InvoiceID && d.IssuedBy == "" }) {
		return nilda.EInvoiceStatusAnswer{Refused: nilda.EInvoiceNoDocument}, nil
	}
	all := s.status[req.InvoiceID]
	latest := ""
	var last *nilda.EInvoiceStatus
	if len(all) > 0 {
		l := all[len(all)-1]
		last, latest = &l, l.State
	}
	switch {
	case (latest == nilda.EInvoicePending || latest == nilda.EInvoiceSent || latest == nilda.EInvoiceDelivered) && last.WrittenBy != call.Caller:
		return nilda.EInvoiceStatusAnswer{Refused: nilda.EInvoiceOtherPlugin, Latest: last}, nil
	case !nilda.EInvoiceMayFollow(latest, req.State):
		return nilda.EInvoiceStatusAnswer{Refused: nilda.EInvoiceNotNext, Latest: last}, nil
	}
	st := req.EInvoiceStatus
	st.WrittenBy = call.Caller
	s.status[req.InvoiceID] = append(all, st)
	a := nilda.EInvoiceStatusAnswer{Latest: &st}
	a.RecordID = req.InvoiceID + "/" + strconv.Itoa(len(all)+1)
	s.keys[key] = a
	return a, nil
}

// ServiceMethods answers shop.invoices/v1, each request and answer checked by the SDK.
func (s *ShopInvoices) ServiceMethods() []nilda.ServiceMethod { return nilda.ShopInvoicesMethods(s) }
