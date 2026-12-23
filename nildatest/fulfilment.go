package nildatest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// FulfilmentShop is a shop that hands lines over, in memory (shop.fulfilment/v1, SHOP_FULFILMENT.md): it holds the door's
// rules as the shop does — a plugin meets only its own hand-overs, a write is made once per key, a parcel once per
// ParcelRef and never of more than was handed over, a product that is on sale or that its owner changed is left alone.
//
//	shop := nildatest.NewFulfilmentShop("EUR")
//	id := shop.HandOver("my_plugin", address, nilda.FulfilmentLine{LineID: "a", ItemRef: "501", SKU: "TEE", Title: "Tee", Quantity: 1})
//	desk := nildatest.NewServices(); desk.Provider("ecommerce", shop)
type FulfilmentShop struct {
	mu       sync.Mutex
	currency string
	seq      int
	items    map[string]bool // the shop's SKUs
	assigned map[string]*fulfilmentAssignment
	products map[string]*FulfilmentShopProduct
	hands    []*FulfilmentShopHandover
	keys     map[string]any
	undone   map[string]bool
}

type fulfilmentAssignment struct{ record, plugin, sku, ref string }

// FulfilmentShopProduct is a product the shop holds from product.put. OnSale and Changed are the owner's acts.
type FulfilmentShopProduct struct {
	Record, Plugin, SKU string
	Product             nilda.FulfilmentProduct
	OnSale, Changed     bool
	Removed             bool
}

// FulfilmentShopHandover is a hand-over as the shop keeps it.
type FulfilmentShopHandover struct {
	Plugin   string
	Handover nilda.FulfilmentHandover
	address  nilda.ShipAddress
	// Reports are in the order they arrived; State is the newest one's by its own moment.
	Reports []nilda.FulfilmentReportRequest
	State   string
	stateAt time.Time
	// made and tooLate: "accepted", and "not_cancelled", was said once. Neither wish comes back after it.
	made, tooLate bool
	Parcels       []FulfilmentShopParcel
}

// FulfilmentShopParcel is a parcel the shop keeps.
type FulfilmentShopParcel struct {
	Record    string
	Parcel    nilda.FulfilmentParcel
	Voided    bool
	Delivered bool
}

// NewFulfilmentShop is a shop that sells in currency, holding the items named.
func NewFulfilmentShop(currency string, skus ...string) *FulfilmentShop {
	s := &FulfilmentShop{currency: currency, items: map[string]bool{}, assigned: map[string]*fulfilmentAssignment{},
		products: map[string]*FulfilmentShopProduct{}, keys: map[string]any{}, undone: map[string]bool{}}
	for _, k := range skus {
		s.items[k] = true
	}
	return s
}

func (s *FulfilmentShop) next(kind string) string {
	s.seq++
	return fmt.Sprintf("%s-%d", kind, s.seq)
}

// HandOver gives lines of a paid order to a plugin and returns the hand-over's id.
func (s *FulfilmentShop) HandOver(plugin string, to nilda.ShipAddress, lines ...nilda.FulfilmentLine) string {
	return s.HandOverTo(plugin, "", to, lines...)
}

// HandOverTo is HandOver for one of the plugin's services.
func (s *FulfilmentShop) HandOverTo(plugin, service string, to nilda.ShipAddress, lines ...nilda.FulfilmentLine) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.next("handover")
	h := &FulfilmentShopHandover{Plugin: plugin, address: to, Handover: nilda.FulfilmentHandover{ID: id, Service: service, Key: fmt.Sprintf("%032x", s.seq),
		OrderID: "order-" + id, OrderRef: "NLD-" + fmt.Sprint(1000+s.seq), Wants: nilda.FulfilmentWantsSubmit, Currency: s.currency, Lines: lines}}
	s.hands = append(s.hands, h)
	return id
}

// CancelOrder is the owner calling the order off: a hand-over not over yet wants cancel.
func (s *FulfilmentShop) CancelOrder(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.hand(id); h != nil && !h.over() && !h.tooLate {
		h.Handover.Wants = nilda.FulfilmentWantsCancel
	}
}

// Hold is the shop holding the order (a dispute, a risk): what it wanted submitted is no longer listed. Unhold lets go.
func (s *FulfilmentShop) Hold(id string) {
	s.wants(id, nilda.FulfilmentWantsSubmit, nilda.FulfilmentWantsNothing)
}

// Unhold lets a held hand-over go.
func (s *FulfilmentShop) Unhold(id string) {
	s.wants(id, nilda.FulfilmentWantsNothing, nilda.FulfilmentWantsSubmit)
}

func (s *FulfilmentShop) wants(id, from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.hand(id); h != nil && h.Handover.Wants == from && !h.made && !h.tooLate && !h.over() {
		h.Handover.Wants = to
	}
}

// Kept is a hand-over as the shop keeps it now; ok false when there is none.
func (s *FulfilmentShop) Kept(id string) (h FulfilmentShopHandover, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.hand(id)
	if p == nil {
		return FulfilmentShopHandover{}, false
	}
	c := *p
	c.Reports, c.Parcels = slices.Clone(p.Reports), slices.Clone(p.Parcels)
	return c, true
}

// ProductKept is the product a plugin put under ref; ok false when there is none.
func (s *FulfilmentShop) ProductKept(plugin, ref string) (FulfilmentShopProduct, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.products[plugin+"\x00"+ref]
	if !ok {
		return FulfilmentShopProduct{}, false
	}
	return *p, true
}

// OwnerActs is the owner putting a product on sale, or changing its draft.
func (s *FulfilmentShop) OwnerActs(plugin, ref string, onSale, changed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.products[plugin+"\x00"+ref]; ok {
		p.OnSale, p.Changed = p.OnSale || onSale, p.Changed || changed
	}
}

// FulfilledBy is the plugin that fulfils an item and what it calls it; "" for the shop itself.
func (s *FulfilmentShop) FulfilledBy(sku string) (plugin, itemRef string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.assigned[sku]; a != nil {
		return a.plugin, a.ref
	}
	return "", ""
}

func (s *FulfilmentShop) hand(id string) *FulfilmentShopHandover {
	for _, h := range s.hands {
		if h.Handover.ID == id {
			return h
		}
	}
	return nil
}

func (h *FulfilmentShopHandover) over() bool {
	return h.State == nilda.FulfilmentRefused || h.State == nilda.FulfilmentCancelled
}

// fulfilmentOnce answers a write once per caller, method and key; a refusal is not kept.
func fulfilmentOnce[A any](ctx context.Context, s *FulfilmentShop, method string, again func(*A), fn func(caller string) (A, bool)) (A, error) {
	call := nilda.CallOf(ctx)
	var none A
	if call.Caller == "" || call.IdempotencyKey == "" {
		return none, errors.New("nildatest: a write needs its caller and an idempotency key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.Join([]string{call.Caller, method, call.IdempotencyKey}, "\x00")
	if prior, ok := s.keys[key].(A); ok {
		again(&prior)
		return prior, nil
	}
	a, wrote := fn(call.Caller)
	if wrote {
		s.keys[key] = a
	}
	return a, nil
}

func (s *FulfilmentShop) write(ctx context.Context, method string, fn func(caller string) (record, refused string)) (nilda.FulfilmentWriteAnswer, error) {
	return fulfilmentOnce(ctx, s, method, func(a *nilda.FulfilmentWriteAnswer) { a.Already = true },
		func(caller string) (nilda.FulfilmentWriteAnswer, bool) {
			record, refused := fn(caller)
			if refused != "" {
				return nilda.FulfilmentWriteAnswer{Refused: refused}, false
			}
			return nilda.FulfilmentWriteAnswer{WriteAnswer: nilda.WriteAnswer{RecordID: record}}, true
		})
}

// AssignFulfilmentItem answers item.assign.
func (s *FulfilmentShop) AssignFulfilmentItem(ctx context.Context, req nilda.FulfilmentAssignRequest) (nilda.FulfilmentWriteAnswer, error) {
	return s.write(ctx, nilda.FulfilmentItemAssign, func(caller string) (string, string) {
		if !s.items[req.SKU] {
			return "", nilda.FulfilmentUnknownItem
		}
		if a := s.assigned[req.SKU]; a != nil && a.plugin != caller {
			return "", nilda.FulfilmentTaken
		}
		a := &fulfilmentAssignment{s.next("item"), caller, req.SKU, req.ItemRef}
		s.assigned[req.SKU] = a
		return a.record, ""
	})
}

// UnassignFulfilmentItem answers item.unassign.
func (s *FulfilmentShop) UnassignFulfilmentItem(ctx context.Context, req nilda.UndoInput) (nilda.FulfilmentWriteAnswer, error) {
	return s.write(ctx, nilda.FulfilmentItemUnassign, func(caller string) (string, string) {
		for sku, a := range s.assigned {
			if a.record == req.RecordID && a.plugin == caller {
				delete(s.assigned, sku)
				s.undone[req.RecordID] = true
				return req.RecordID, ""
			}
		}
		return "", s.unknownOrUndone(req.RecordID)
	})
}

func (s *FulfilmentShop) unknownOrUndone(record string) string {
	if s.undone[record] {
		return nilda.FulfilmentUndoneAlready
	}
	return nilda.FulfilmentUnknownWrite
}

// PutFulfilmentProduct answers product.put.
func (s *FulfilmentShop) PutFulfilmentProduct(ctx context.Context, req nilda.FulfilmentProduct) (nilda.FulfilmentProductAnswer, error) {
	return fulfilmentOnce(ctx, s, nilda.FulfilmentProductPut, func(a *nilda.FulfilmentProductAnswer) { a.Already = true },
		func(caller string) (nilda.FulfilmentProductAnswer, bool) {
			at := caller + "\x00" + req.Ref
			p := s.products[at]
			if p == nil || p.Removed {
				p = &FulfilmentShopProduct{Record: s.next("product"), Plugin: caller}
				p.SKU = strings.ToUpper(p.Record)
				s.products[at] = p
			}
			if p.OnSale || p.Changed {
				for i, kept := range p.Product.Variants {
					for _, v := range req.Variants {
						if v.ItemRef == kept.ItemRef {
							p.Product.Variants[i].Cost, p.Product.Variants[i].Available = v.Cost, v.Available
						}
					}
				}
				refused := nilda.FulfilmentOnSale
				if !p.OnSale {
					refused = nilda.FulfilmentChanged
				}
				return nilda.FulfilmentProductAnswer{Items: s.itemsOf(p), Refused: refused}, false
			}
			before := p.Product
			p.Product = req
			p.Product.Variants = slices.Clone(req.Variants)
			for i := range p.Product.Variants {
				v := &p.Product.Variants[i]
				for _, old := range before.Variants {
					if old.ItemRef == v.ItemRef {
						v.SKU = old.SKU // a code once given stays
					}
				}
				if a := s.assigned[v.SKU]; v.SKU == "" || (s.items[v.SKU] && (a == nil || a.plugin != caller || a.ref != v.ItemRef)) {
					v.SKU = fmt.Sprintf("%s-%d", p.SKU, i+1)
				}
				s.items[v.SKU] = true
				s.assigned[v.SKU] = &fulfilmentAssignment{s.next("item"), caller, v.SKU, v.ItemRef}
			}
			return nilda.FulfilmentProductAnswer{WriteAnswer: nilda.WriteAnswer{RecordID: p.Record}, SKU: p.SKU, Items: s.itemsOf(p)}, true
		})
}

func (s *FulfilmentShop) itemsOf(p *FulfilmentShopProduct) []nilda.FulfilmentProductItem {
	var out []nilda.FulfilmentProductItem
	for _, v := range p.Product.Variants {
		out = append(out, nilda.FulfilmentProductItem{ItemRef: v.ItemRef, SKU: v.SKU, CostKept: v.Cost != nil && v.Cost.Currency == s.currency})
	}
	return out
}

// RemoveFulfilmentProduct answers product.remove.
func (s *FulfilmentShop) RemoveFulfilmentProduct(ctx context.Context, req nilda.UndoInput) (nilda.FulfilmentWriteAnswer, error) {
	return s.write(ctx, nilda.FulfilmentProductRemove, func(caller string) (string, string) {
		for _, p := range s.products {
			if p.Record != req.RecordID || p.Plugin != caller || p.Removed {
				continue
			}
			switch {
			case p.OnSale:
				return "", nilda.FulfilmentOnSale
			case p.Changed:
				return "", nilda.FulfilmentChanged
			}
			p.Removed, s.undone[req.RecordID] = true, true
			for _, v := range p.Product.Variants {
				delete(s.assigned, v.SKU)
				delete(s.items, v.SKU)
			}
			return req.RecordID, ""
		}
		return "", s.unknownOrUndone(req.RecordID)
	})
}

// FulfilmentHandovers answers handovers.list.
func (s *FulfilmentShop) FulfilmentHandovers(ctx context.Context, req nilda.FulfilmentListRequest) (nilda.FulfilmentList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit, past := req.Limit, req.Cursor == ""
	if limit == 0 {
		limit = nilda.DefaultFulfilmentHandovers
	}
	var l nilda.FulfilmentList
	for _, h := range s.hands {
		if !past {
			past = h.Handover.ID == req.Cursor
			continue
		}
		if h.Plugin != nilda.CallOf(ctx).Caller || h.Handover.Wants == nilda.FulfilmentWantsNothing {
			continue
		}
		if len(l.Handovers) == limit {
			l.Cursor = l.Handovers[limit-1].ID
			break
		}
		l.Handovers = append(l.Handovers, nilda.FulfilmentTask{ID: h.Handover.ID, Wants: h.Handover.Wants})
	}
	return l, nil
}

// FulfilmentHandover answers handover.get.
func (s *FulfilmentShop) FulfilmentHandover(ctx context.Context, req nilda.FulfilmentGetRequest) (nilda.FulfilmentGetAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.hand(req.ID)
	if h == nil || h.Plugin != nilda.CallOf(ctx).Caller {
		return nilda.FulfilmentGetAnswer{}, nil
	}
	c := h.Handover
	c.Lines = slices.Clone(c.Lines)
	if c.Wants == nilda.FulfilmentWantsSubmit {
		to := h.address
		c.To = &to
	}
	return nilda.FulfilmentGetAnswer{Found: true, Handover: &c}, nil
}

// ReportFulfilment answers handover.report.
func (s *FulfilmentShop) ReportFulfilment(ctx context.Context, req nilda.FulfilmentReportRequest) (nilda.FulfilmentWriteAnswer, error) {
	return s.write(ctx, nilda.FulfilmentHandoverReport, func(caller string) (string, string) {
		h := s.hand(req.ID)
		switch {
		case h == nil || h.Plugin != caller:
			return "", nilda.FulfilmentUnknownHandover
		case h.over():
			return "", nilda.FulfilmentClosed
		}
		h.Reports = append(h.Reports, req)
		// Said once is said for good, also by a report that arrives late.
		h.made = h.made || req.State == nilda.FulfilmentAccepted
		h.tooLate = h.tooLate || req.State == nilda.FulfilmentNotCancelled
		if (h.made && h.Handover.Wants == nilda.FulfilmentWantsSubmit) || (h.tooLate && h.Handover.Wants == nilda.FulfilmentWantsCancel) {
			h.Handover.Wants = nilda.FulfilmentWantsNothing
		}
		if !req.At.Before(h.stateAt) {
			h.State, h.stateAt = req.State, req.At
			// A cancellation asked for goes on being asked for until the report answers it.
			answers := req.State == nilda.FulfilmentRefused || req.State == nilda.FulfilmentCancelled || req.State == nilda.FulfilmentNotCancelled
			// The lines are wanted made until the provider makes them: "waiting" is not yet made.
			begun := req.State != nilda.FulfilmentWaiting && req.State != nilda.FulfilmentAttention
			if (h.Handover.Wants == nilda.FulfilmentWantsSubmit && begun) || answers {
				h.Handover.Wants = nilda.FulfilmentWantsNothing
			}
		}
		return s.next("report"), ""
	})
}

// AddFulfilmentParcel answers parcel.add.
func (s *FulfilmentShop) AddFulfilmentParcel(ctx context.Context, req nilda.FulfilmentParcel) (nilda.FulfilmentWriteAnswer, error) {
	return s.write(ctx, nilda.FulfilmentParcelAdd, func(caller string) (string, string) {
		h := s.hand(req.ID)
		if h == nil || h.Plugin != caller {
			return "", nilda.FulfilmentUnknownHandover
		}
		left := map[string]int64{}
		for _, l := range h.Handover.Lines {
			left[l.LineID] = l.Quantity
		}
		for _, p := range h.Parcels {
			if p.Parcel.ParcelRef == req.ParcelRef && !p.Voided {
				return p.Record, ""
			}
			if !p.Voided && !p.Parcel.Reshipment && !req.Reshipment {
				for _, l := range p.Parcel.Lines {
					left[l.LineID] -= l.Quantity
				}
			}
		}
		for _, l := range req.Lines {
			if l.Quantity > left[l.LineID] {
				return "", nilda.FulfilmentTooMany
			}
		}
		p := FulfilmentShopParcel{Record: s.next("parcel"), Parcel: req}
		h.Parcels = append(h.Parcels, p)
		return p.Record, ""
	})
}

// VoidFulfilmentParcel answers parcel.void.
func (s *FulfilmentShop) VoidFulfilmentParcel(ctx context.Context, req nilda.UndoInput) (nilda.FulfilmentWriteAnswer, error) {
	return s.write(ctx, nilda.FulfilmentParcelVoid, func(caller string) (string, string) {
		for _, h := range s.hands {
			for i := range h.Parcels {
				p := &h.Parcels[i]
				if h.Plugin != caller || p.Record != req.RecordID || p.Voided {
					continue
				}
				if p.Delivered {
					return "", nilda.FulfilmentDelivered
				}
				p.Voided, s.undone[req.RecordID] = true, true
				return req.RecordID, ""
			}
		}
		return "", s.unknownOrUndone(req.RecordID)
	})
}

// Deliver is the carrier delivering a parcel.
func (s *FulfilmentShop) Deliver(record string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.hands {
		for i := range h.Parcels {
			if h.Parcels[i].Record == record {
				h.Parcels[i].Delivered = true
			}
		}
	}
}

// ServiceMethods makes the fake a provider on a Services desk.
func (s *FulfilmentShop) ServiceMethods() []nilda.ServiceMethod { return nilda.FulfilmentMethods(s) }
