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

// ChannelShop is a shop that takes marketplace orders, in memory (shop.channels/v1, SHOP_CHANNELS.md): it holds the
// door's rules a plugin depends on — one order per marketplace order, stock that goes down when an order is recorded and
// comes back when one is cancelled or a hold released, parcels, cancellations, refunds and their refusals. It moves no
// real money, and it does not check tax.
//
//	shop := nildatest.NewChannelShop("EUR")
//	shop.AddItem("TEE", 5)
//	desk := nildatest.NewServices()
//	desk.Provider("ecommerce", shop)
//	core, _, srv := desk.Core("my_plugin", nilda.ContractShopChannels)
//	...
//	shop.Ship(orderID, "DHL", "JD014") // the owner sends what is left
type ChannelShop struct {
	mu       sync.Mutex
	currency string
	items    map[string]*channelItem
	orders   []*ChannelShopOrder
	holds    map[string]*channelHold
	keys     map[string]any
	undone   map[string]bool
	seq      int

	alwaysInvoices bool
}

type channelItem struct {
	available int64
	counted   bool
	sellable  bool
}

type channelHold struct {
	plugin, channel, external string
	lines                     []nilda.ChannelQuantity
	expires                   time.Time
}

// ChannelShopOrder is a marketplace order as the fake keeps it. Sent is the request that made it.
type ChannelShopOrder struct {
	Plugin string
	Sent   nilda.ChannelOrder
	State  nilda.ChannelOrderState
	// Notices are what order.notice put on it, in order.
	Notices []nilda.ChannelNotice
	// Forgotten: its buyer was removed (buyers.forget).
	Forgotten bool
	refs      map[string]string // "cancel:<ref>", "refund:<ref>", "parcel:<ref>" -> record id
}

// NewChannelShop is a shop that sells in currency and holds no item yet.
func NewChannelShop(currency string) *ChannelShop {
	return &ChannelShop{currency: currency, items: map[string]*channelItem{}, holds: map[string]*channelHold{},
		keys: map[string]any{}, undone: map[string]bool{}}
}

// AlwaysInvoices makes it a shop from before ChannelOrder.InvoicedByChannel: it does not say it leaves invoices to the
// channel, and issues its own whatever the order says.
func (s *ChannelShop) AlwaysInvoices() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alwaysInvoices = true
}

// AddItem puts an item in the shop that it counts, with that many on the shelf.
func (s *ChannelShop) AddItem(sku string, quantity int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[sku] = &channelItem{available: quantity, counted: true, sellable: true}
}

// AddUncountedItem puts an item in the shop that it sells without a count.
func (s *ChannelShop) AddUncountedItem(sku string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[sku] = &channelItem{sellable: true}
}

// AddUnsupportedItem puts an item in the shop that no marketplace can sell (a download, a gift card).
func (s *ChannelShop) AddUnsupportedItem(sku string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[sku] = &channelItem{}
}

// SetStock is the shop's shelf changing (a sale on the site, a delivery).
func (s *ChannelShop) SetStock(sku string, quantity int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.items[sku]; i != nil {
		i.available = quantity
	}
}

// Available is what the shelf holds of an item now; below 0 when a marketplace sold past it.
func (s *ChannelShop) Available(sku string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.items[sku]; i != nil {
		return i.available
	}
	return 0
}

// Orders is every marketplace order the shop holds, oldest first.
func (s *ChannelShop) Orders() []ChannelShopOrder {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ChannelShopOrder, 0, len(s.orders))
	for _, o := range s.orders {
		out = append(out, o.copy())
	}
	return out
}

// Order is one marketplace order by the shop's id; ok false when there is none.
func (s *ChannelShop) Order(id string) (ChannelShopOrder, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.order(id)
	if o == nil {
		return ChannelShopOrder{}, false
	}
	return o.copy(), true
}

// Ship is the owner sending what is left of an order in one parcel.
func (s *ChannelShop) Ship(orderID, carrier, tracking string) (parcelID string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.order(orderID)
	if o == nil {
		return "", errors.New("nildatest: no such order")
	}
	lines := o.left()
	if len(lines) == 0 {
		return "", errors.New("nildatest: nothing is left to send")
	}
	return s.parcel(o, nilda.ChannelParcel{Carrier: carrier, TrackingNumber: tracking, ShippedAt: time.Now().UTC()}, lines), nil
}

// Expire releases the holds whose time passed.
func (s *ChannelShop) Expire(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, h := range s.holds {
		if !h.expires.After(now) {
			s.release(id)
		}
	}
}

// ServiceMethods makes the fake a provider on a Services desk.
func (s *ChannelShop) ServiceMethods() []nilda.ServiceMethod { return nilda.ChannelMethods(s) }

var _ nilda.ChannelShop = (*ChannelShop)(nil)

// ---- the door ----------------------------------------------------------------------------------------------------

// ChannelStockOf answers stock.get.
func (s *ChannelShop) ChannelStockOf(_ context.Context, req nilda.ChannelStockRequest) (nilda.ChannelStockAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := nilda.ChannelStockAnswer{LeavesInvoicesToChannel: !s.alwaysInvoices}
	for _, sku := range req.SKUs {
		st := nilda.ChannelStock{SKU: sku}
		if i := s.items[sku]; i != nil && i.sellable {
			st.Known, st.Counted, st.Quantity = true, i.counted, max(i.available, 0)
		}
		out.Stock = append(out.Stock, st)
	}
	return out, nil
}

// HoldChannelStock answers stock.hold.
func (s *ChannelShop) HoldChannelStock(ctx context.Context, req nilda.ChannelHoldRequest) (nilda.ChannelHoldAnswer, error) {
	return channelOnce(ctx, s, nilda.ChannelStockHold, func(a *nilda.ChannelHoldAnswer) { a.Already = true },
		func(caller string) (nilda.ChannelHoldAnswer, bool) {
			var a nilda.ChannelHoldAnswer
			if s.bySale(caller, req.Channel, req.ExternalID) != nil {
				a.Refused = nilda.ChannelAlreadyRecorded
				return a, false
			}
			for _, l := range req.Lines {
				if i := s.items[l.SKU]; i == nil || !i.sellable {
					a.UnknownSKUs = append(a.UnknownSKUs, l.SKU)
				}
			}
			if len(a.UnknownSKUs) > 0 {
				a.Refused = nilda.ChannelUnknownItem
				return a, false
			}
			// A new hold of the same order replaces the earlier one.
			for id, h := range s.holds {
				if h.plugin == caller && h.channel == req.Channel && h.external == req.ExternalID {
					for _, l := range h.lines {
						s.items[l.SKU].available += l.Quantity
					}
					delete(s.holds, id)
				}
			}
			h := &channelHold{plugin: caller, channel: req.Channel, external: req.ExternalID, expires: req.ExpiresAt}
			for _, l := range req.Lines {
				i := s.items[l.SKU]
				if !i.counted {
					continue
				}
				n := min(l.Quantity, max(i.available, 0))
				i.available -= n
				if n > 0 {
					h.lines = append(h.lines, nilda.ChannelQuantity{SKU: l.SKU, Quantity: n})
				}
				if n < l.Quantity {
					a.Short = append(a.Short, nilda.ChannelQuantity{SKU: l.SKU, Quantity: l.Quantity - n})
				}
			}
			a.RecordID = s.next("hold")
			s.holds[a.RecordID] = h
			return a, true
		})
}

// ReleaseChannelStock answers stock.release.
func (s *ChannelShop) ReleaseChannelStock(ctx context.Context, req nilda.UndoInput) (nilda.ChannelWriteAnswer, error) {
	return channelOnce(ctx, s, nilda.ChannelStockRelease, func(a *nilda.ChannelWriteAnswer) { a.Already = true },
		func(caller string) (nilda.ChannelWriteAnswer, bool) {
			var a nilda.ChannelWriteAnswer
			h := s.holds[req.RecordID]
			switch {
			case s.undone[req.RecordID]:
				a.Refused = nilda.ChannelUndoneAlready
				return a, false
			case h == nil || h.plugin != caller:
				a.Refused = nilda.ChannelUnknownWrite
				return a, false
			}
			s.release(req.RecordID)
			a.RecordID = req.RecordID
			return a, true
		})
}

// RecordChannelOrder answers order.record.
func (s *ChannelShop) RecordChannelOrder(ctx context.Context, req nilda.ChannelOrder) (nilda.ChannelOrderAnswer, error) {
	return channelOnce(ctx, s, nilda.ChannelOrderRecord, func(a *nilda.ChannelOrderAnswer) { a.Already = true },
		func(caller string) (nilda.ChannelOrderAnswer, bool) {
			var a nilda.ChannelOrderAnswer
			if o := s.bySale(caller, req.Channel, req.ExternalID); o != nil {
				a.RecordID, a.OrderRef, a.Already = o.State.OrderID, o.State.OrderRef, true
				return a, true
			}
			for _, l := range req.Lines {
				switch i := s.items[l.SKU]; {
				case i == nil:
					a.UnknownSKUs, a.Refused = append(a.UnknownSKUs, l.SKU), nilda.ChannelUnknownItem
				case !i.sellable:
					a.UnknownSKUs = append(a.UnknownSKUs, l.SKU)
					if a.Refused == "" {
						a.Refused = nilda.ChannelUnsupportedItem
					}
				}
			}
			if a.Refused != "" {
				return a, false
			}
			for id, h := range s.holds {
				if h.plugin == caller && h.channel == req.Channel && h.external == req.ExternalID {
					s.release(id)
				}
			}
			id := s.next("order")
			o := &ChannelShopOrder{Plugin: caller, Sent: req, refs: map[string]string{},
				State: nilda.ChannelOrderState{OrderID: id, OrderRef: fmt.Sprintf("NLD-%d", 1000+s.seq), Channel: req.Channel,
					ExternalID: req.ExternalID, Currency: req.Currency, TotalMinor: req.TotalMinor}}
			for _, l := range req.Lines {
				if i := s.items[l.SKU]; i.counted {
					i.available -= l.Quantity
				}
				o.State.Lines = append(o.State.Lines, nilda.ChannelOrderLine{ExternalLineID: l.ExternalLineID, SKU: l.SKU, Quantity: l.Quantity})
			}
			s.orders = append(s.orders, o)
			a.RecordID, a.OrderRef = id, o.State.OrderRef
			return a, true
		})
}

// ChannelOrderByID answers order.get.
func (s *ChannelShop) ChannelOrderByID(ctx context.Context, req nilda.ChannelOrderGetRequest) (nilda.ChannelOrderGetAnswer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	caller := nilda.CallOf(ctx).Caller
	var o *ChannelShopOrder
	if req.OrderID != "" {
		if x := s.order(req.OrderID); x != nil && x.Plugin == caller {
			o = x
		}
	} else {
		o = s.bySale(caller, req.Channel, req.ExternalID)
	}
	if o == nil {
		return nilda.ChannelOrderGetAnswer{}, nil
	}
	st := o.copy().State
	return nilda.ChannelOrderGetAnswer{Found: true, Order: &st}, nil
}

// ShipChannelOrder answers order.ship.
func (s *ChannelShop) ShipChannelOrder(ctx context.Context, req nilda.ChannelShipment) (nilda.ChannelWriteAnswer, error) {
	return s.onOrder(ctx, nilda.ChannelOrderShip, req.OrderID, "parcel:"+req.ParcelRef, func(o *ChannelShopOrder) (string, string) {
		lines := req.Lines
		if len(lines) == 0 {
			lines = o.left()
		}
		if len(lines) == 0 || !o.fits(lines) {
			return "", nilda.ChannelTooMany
		}
		return s.parcel(o, nilda.ChannelParcel{Carrier: req.Carrier, TrackingNumber: req.TrackingNumber, TrackingURL: req.TrackingURL,
			ShippedAt: req.ShippedAt, ParcelRef: req.ParcelRef}, lines), ""
	})
}

// CancelChannelOrder answers order.cancel.
func (s *ChannelShop) CancelChannelOrder(ctx context.Context, req nilda.ChannelCancellation) (nilda.ChannelWriteAnswer, error) {
	return s.onOrder(ctx, nilda.ChannelOrderCancel, req.OrderID, "cancel:"+req.CancelRef, func(o *ChannelShopOrder) (string, string) {
		lines := req.Lines
		if len(lines) == 0 {
			lines = o.left()
		}
		if len(lines) == 0 {
			return "", nilda.ChannelShipped
		}
		if !o.fits(lines) {
			for _, l := range lines {
				if x := o.line(l.ExternalLineID); x != nil && x.Shipped > 0 && l.Quantity > x.Quantity-x.Shipped-x.Cancelled {
					return "", nilda.ChannelShipped
				}
			}
			return "", nilda.ChannelTooMany
		}
		var amount int64
		switch {
		case req.AmountMinor != nil:
			amount = *req.AmountMinor
		case o.shippedNone() && o.takesAll(lines):
			amount = o.State.TotalMinor - o.State.RefundedMinor // the whole order: its delivery too
		default:
			amount = o.worth(lines)
		}
		if amount > o.State.TotalMinor-o.State.RefundedMinor {
			return "", nilda.ChannelTooMuch
		}
		for _, l := range lines {
			x := o.line(l.ExternalLineID)
			x.Cancelled += l.Quantity
			if i := s.items[x.SKU]; i != nil && i.counted {
				i.available += l.Quantity
			}
		}
		o.State.RefundedMinor += amount
		o.State.Cancelled = o.shippedNone() && len(o.left()) == 0
		return s.next("cancel"), ""
	})
}

// RefundChannelOrder answers order.refund.
func (s *ChannelShop) RefundChannelOrder(ctx context.Context, req nilda.ChannelRefund) (nilda.ChannelWriteAnswer, error) {
	return s.onOrder(ctx, nilda.ChannelOrderRefund, req.OrderID, "refund:"+req.RefundRef, func(o *ChannelShopOrder) (string, string) {
		if req.AmountMinor > o.State.TotalMinor-o.State.RefundedMinor {
			return "", nilda.ChannelTooMuch
		}
		for _, l := range req.Lines {
			x := o.line(l.ExternalLineID)
			if x == nil || l.Quantity > x.Shipped-x.Refunded {
				return "", nilda.ChannelTooMany
			}
		}
		for _, l := range req.Lines {
			o.line(l.ExternalLineID).Refunded += l.Quantity
		}
		o.State.RefundedMinor += req.AmountMinor
		return s.next("refund"), ""
	})
}

// NoteChannelOrder answers order.notice.
func (s *ChannelShop) NoteChannelOrder(ctx context.Context, req nilda.ChannelNotice) (nilda.ChannelWriteAnswer, error) {
	return s.onOrder(ctx, nilda.ChannelOrderNotice, req.OrderID, "notice:"+req.NoticeRef, func(o *ChannelShopOrder) (string, string) {
		o.Notices = append(o.Notices, req)
		return s.next("notice"), ""
	})
}

// ForgetChannelBuyers answers buyers.forget.
func (s *ChannelShop) ForgetChannelBuyers(ctx context.Context, req nilda.ChannelForgetRequest) (nilda.ChannelForgetAnswer, error) {
	return channelOnce(ctx, s, nilda.ChannelBuyersForget, func(a *nilda.ChannelForgetAnswer) { a.Already = true },
		func(caller string) (nilda.ChannelForgetAnswer, bool) {
			var a nilda.ChannelForgetAnswer
			for _, o := range s.orders {
				switch {
				case o.Plugin != caller || o.State.Channel != req.Channel || o.Forgotten ||
					len(req.ExternalIDs) > 0 && !slices.Contains(req.ExternalIDs, o.State.ExternalID):
				case len(o.left()) > 0:
					a.Kept++
				default:
					o.Sent.ShipTo, o.Forgotten = nilda.ShipAddress{Country: o.Sent.ShipTo.Country}, true
					a.Forgotten++
				}
			}
			a.RecordID = s.next("forget")
			return a, true
		})
}

// ---- inside ------------------------------------------------------------------------------------------------------

// onOrder is one write on a caller's order, once per its ref.
func (s *ChannelShop) onOrder(ctx context.Context, method, orderID, ref string,
	fn func(o *ChannelShopOrder) (record, refused string)) (nilda.ChannelWriteAnswer, error) {
	return channelOnce(ctx, s, method, func(a *nilda.ChannelWriteAnswer) { a.Already = true },
		func(caller string) (nilda.ChannelWriteAnswer, bool) {
			var a nilda.ChannelWriteAnswer
			o := s.order(orderID)
			if o == nil || o.Plugin != caller {
				a.Refused = nilda.ChannelUnknownOrder
				return a, false
			}
			if prior := o.refs[ref]; prior != "" {
				a.RecordID, a.Already = prior, true
				return a, true
			}
			record, refused := fn(o)
			if refused != "" {
				a.Refused = refused
				return a, false
			}
			o.refs[ref], a.RecordID = record, record
			return a, true
		})
}

// channelOnce answers a write once per caller, method and key; a refusal is not kept.
func channelOnce[A any](ctx context.Context, s *ChannelShop, method string, again func(*A), fn func(caller string) (A, bool)) (A, error) {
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

func (s *ChannelShop) next(kind string) string {
	s.seq++
	return fmt.Sprintf("%s-%d", kind, s.seq)
}

func (s *ChannelShop) release(id string) {
	h := s.holds[id]
	if h == nil {
		return
	}
	for _, l := range h.lines {
		if i := s.items[l.SKU]; i != nil {
			i.available += l.Quantity
		}
	}
	delete(s.holds, id)
	s.undone[id] = true
}

func (s *ChannelShop) order(id string) *ChannelShopOrder {
	for _, o := range s.orders {
		if o.State.OrderID == id {
			return o
		}
	}
	return nil
}

func (s *ChannelShop) bySale(plugin, channel, external string) *ChannelShopOrder {
	for _, o := range s.orders {
		if o.Plugin == plugin && o.State.Channel == channel && o.State.ExternalID == external {
			return o
		}
	}
	return nil
}

func (s *ChannelShop) parcel(o *ChannelShopOrder, p nilda.ChannelParcel, lines []nilda.ChannelParcelLine) string {
	p.ID = s.next("parcel")
	p.Lines = slices.Clone(lines)
	for _, l := range lines {
		o.line(l.ExternalLineID).Shipped += l.Quantity
	}
	o.State.Parcels = append(o.State.Parcels, p)
	return p.ID
}

func (o *ChannelShopOrder) copy() ChannelShopOrder {
	c := *o
	c.State.Lines, c.State.Parcels = slices.Clone(o.State.Lines), slices.Clone(o.State.Parcels)
	c.Notices = slices.Clone(o.Notices)
	return c
}

func (o *ChannelShopOrder) line(id string) *nilda.ChannelOrderLine {
	for i := range o.State.Lines {
		if o.State.Lines[i].ExternalLineID == id {
			return &o.State.Lines[i]
		}
	}
	return nil
}

// left is what is still to send.
func (o *ChannelShopOrder) left() []nilda.ChannelParcelLine {
	var out []nilda.ChannelParcelLine
	for _, l := range o.State.Lines {
		if n := l.Quantity - l.Shipped - l.Cancelled; n > 0 {
			out = append(out, nilda.ChannelParcelLine{ExternalLineID: l.ExternalLineID, Quantity: n})
		}
	}
	return out
}

func (o *ChannelShopOrder) fits(lines []nilda.ChannelParcelLine) bool {
	for _, l := range lines {
		x := o.line(l.ExternalLineID)
		if x == nil || l.Quantity > x.Quantity-x.Shipped-x.Cancelled {
			return false
		}
	}
	return true
}

// takesAll: calling these units off leaves nothing to send.
func (o *ChannelShopOrder) takesAll(lines []nilda.ChannelParcelLine) bool {
	left := o.left()
	for _, l := range left {
		n := l.Quantity
		for _, t := range lines {
			if t.ExternalLineID == l.ExternalLineID {
				n -= t.Quantity
			}
		}
		if n > 0 {
			return false
		}
	}
	return true
}

func (o *ChannelShopOrder) shippedNone() bool {
	return !slices.ContainsFunc(o.State.Lines, func(l nilda.ChannelOrderLine) bool { return l.Shipped > 0 })
}

// worth is what the named units cost as recorded.
func (o *ChannelShopOrder) worth(lines []nilda.ChannelParcelLine) int64 {
	var sum int64
	for _, l := range lines {
		for _, sent := range o.Sent.Lines {
			if sent.ExternalLineID == l.ExternalLineID {
				sum += (sent.UnitPriceMinor*sent.Quantity - sent.DiscountMinor) * l.Quantity / sent.Quantity
			}
		}
	}
	return sum
}
