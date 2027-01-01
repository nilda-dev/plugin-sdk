package nilda

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SALES MADE ON SOMEBODY ELSE'S SITE (door D7, shop.channels/v1, SHOP_CHANNELS.md). EXPERIMENTAL.
//
// A merchant sells the shop's goods on a marketplace (Amazon, eBay, …). The plugin that connects it records each paid
// marketplace order in the shop, where it is an ordinary order to ship, and keeps the marketplace's stock equal to what
// the shop can sell. The marketplace holds the money and talks to the buyer: the shop never charges, refunds or writes to
// such a buyer, and is told of every cancellation and refund the marketplace made.
//
//	shop.channels/v1  the shop PROVIDES, a marketplace plugin USES: stock.get, stock.hold, stock.release, order.record,
//	                  order.get, order.ship, order.cancel, order.refund, order.notice, buyers.forget.

// ContractShopChannels is the shop's door for a plugin that sells the shop's goods elsewhere.
const ContractShopChannels = "shop.channels/v1"

// Its methods.
const (
	ChannelStockGet     = "stock.get"
	ChannelStockHold    = "stock.hold"
	ChannelStockRelease = "stock.release"
	ChannelOrderRecord  = "order.record"
	ChannelOrderGet     = "order.get"
	ChannelOrderShip    = "order.ship"
	ChannelOrderCancel  = "order.cancel"
	ChannelOrderRefund  = "order.refund"
	ChannelOrderNotice  = "order.notice"
	ChannelBuyersForget = "buyers.forget"
)

// The records its writes keep, and the events they emit.
const (
	ChannelHoldRecord   = "channel.hold"
	ChannelSaleRecord   = "channel.order"
	ChannelParcelRecord = "channel.parcel"
	ChannelCancelRecord = "channel.cancellation"
	ChannelRefundRecord = "channel.refund"
	ChannelNoticeRecord = "channel.notice"
	ChannelForgetRecord = "channel.forget"

	EventChannelStockHeld       = "ecommerce.channel_stock_held"
	EventChannelStockReleased   = "ecommerce.channel_stock_released"
	EventChannelOrderRecorded   = "ecommerce.channel_order_recorded"
	EventChannelOrderShipped    = "ecommerce.channel_order_shipped"
	EventChannelOrderCancelled  = "ecommerce.channel_order_cancelled"
	EventChannelOrderRefunded   = "ecommerce.channel_order_refunded"
	EventChannelOrderNoticed    = "ecommerce.channel_order_noticed"
	EventChannelBuyersForgotten = "ecommerce.channel_buyers_forgotten"
)

// Who collected the sale's tax and pays it to the state.
const (
	// ChannelTaxByChannel: the marketplace did. Every amount of the order is then WITHOUT that tax, which is not the
	// merchant's money; the shop charges none of its own on it and issues no invoice for it.
	ChannelTaxByChannel = "channel"
	// ChannelTaxBySeller: the merchant does. Every amount of the order includes it, and the shop works it out with its own
	// tax table for the delivery address, as for a sale of its own.
	ChannelTaxBySeller = "seller"
)

// What a marketplace tells the merchant about an order, beside what it changes (order.notice).
const (
	// ChannelNoticeCancelRequested: the buyer asked the marketplace to cancel. Do not ship before answering it there.
	ChannelNoticeCancelRequested = "cancel_requested"
	// ChannelNoticeCancelWithdrawn: that request is gone.
	ChannelNoticeCancelWithdrawn = "cancel_withdrawn"
	// ChannelNoticeAttention: the plugin could not do something the order needs, and a person must look.
	ChannelNoticeAttention = "attention"
)

// The codes a write is refused with. A refusal is the ANSWER, never an error (WRITE_COMMANDS.md §7).
const (
	// ChannelUnknownItem: the shop has no item with a SKU the request names (UnknownSKUs).
	ChannelUnknownItem = "unknown_item"
	// ChannelUnsupportedItem: an item the shop cannot sell through a marketplace — nothing is posted for it, or it is a
	// gift card or a pre-order (UnknownSKUs names it).
	ChannelUnsupportedItem = "unsupported_item"
	// ChannelUnknownOrder: no marketplace order of this plugin has that id; another plugin's reads the same.
	ChannelUnknownOrder = "unknown_order"
	// ChannelAlreadyRecorded: a hold for an order the shop already has.
	ChannelAlreadyRecorded = "already_recorded"
	// ChannelShipped: a unit to be cancelled has already left.
	ChannelShipped = "shipped"
	// ChannelTooMany: more units of a line than are left to ship, cancel or refund, or a line the order does not have.
	ChannelTooMany = "more_than_ordered"
	// ChannelTooMuch: more money than the order still holds.
	ChannelTooMuch = "more_than_paid"

	ChannelUnknownWrite  = AttributeUnknownWrite
	ChannelUndoneAlready = AttributeUndoneAlready
)

var channelRefusals = []string{ChannelUnknownItem, ChannelUnsupportedItem, ChannelUnknownOrder, ChannelAlreadyRecorded,
	ChannelShipped, ChannelTooMany, ChannelTooMuch, ChannelUnknownWrite, ChannelUndoneAlready}

// ChannelRefusals is every code a write of this door may be refused with.
func ChannelRefusals() []string { return slices.Clone(channelRefusals) }

// The contract's bounds.
const (
	MaxChannelSKUs             = 500 // SKUs in one stock.get
	MaxChannelLines            = 200 // lines of an order, a hold, a parcel, a cancellation or a refund
	MaxChannelQuantity         = 100_000
	MaxChannelPersonalDataDays = 3650

	maxChannelSKU    = 200
	maxChannelRef    = 100 // a marketplace's own id of an order, a line, a parcel or a refund
	maxChannelTitle  = 500
	maxChannelText   = 500
	maxChannelRecord = 200
	maxChannelAmount = 1_000_000_000_000
)

var channelCode = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

// ---- stock -------------------------------------------------------------------------------------------------------

// ChannelStockRequest is stock.get: how many of these items the shop can sell now.
type ChannelStockRequest struct {
	SKUs []string `json:"skus"`
}

// Validate refuses a question outside the bound, or a SKU no item has.
func (r ChannelStockRequest) Validate() error {
	if len(r.SKUs) == 0 || len(r.SKUs) > MaxChannelSKUs {
		return fmt.Errorf("nilda: stock.get asks for 1 to %d SKUs", MaxChannelSKUs)
	}
	for _, s := range r.SKUs {
		if err := attributeText("sku", s, maxChannelSKU, true); err != nil {
			return err
		}
	}
	return nil
}

// ChannelStock is one item's stock. It is an absolute figure: send it to the marketplace as the quantity to offer.
type ChannelStock struct {
	SKU string `json:"sku"`
	// Known: the shop has an item with this SKU that a marketplace can sell. False is also a deleted one: offer none.
	Known bool `json:"known"`
	// Counted: the shop counts this item. False: it sells it without a count, and Quantity says nothing — the plugin
	// offers what its owner set for such items, and nothing when they set nothing.
	Counted bool `json:"counted"`
	// Quantity is how many can be sold now; never below 0, also for an item the shop takes backorders for.
	Quantity int64 `json:"quantity"`
}

// ChannelStockAnswer is stock.get's answer, one entry per asked SKU in the order asked.
type ChannelStockAnswer struct {
	Stock []ChannelStock `json:"stock"`
	// LeavesInvoicesToChannel: this shop honours ChannelOrder.InvoicedByChannel. A shop from before it answers false and
	// would issue its own invoice all the same, so a plugin asks this first and records no such order while it is false.
	LeavesInvoicesToChannel bool `json:"leaves_invoices_to_channel,omitempty"`
}

// Validate refuses a page larger than the bound or a figure below 0.
func (a ChannelStockAnswer) Validate() error {
	if len(a.Stock) > MaxChannelSKUs {
		return fmt.Errorf("nilda: a stock.get answer holds at most %d items", MaxChannelSKUs)
	}
	for _, s := range a.Stock {
		if err := attributeText("sku", s.SKU, maxChannelSKU, true); err != nil {
			return err
		}
		if s.Quantity < 0 {
			return fmt.Errorf("nilda: the stock of %s is not below 0", s.SKU)
		}
	}
	return nil
}

// ChannelQuantity is a quantity of one item.
type ChannelQuantity struct {
	SKU      string `json:"sku"`
	Quantity int64  `json:"quantity"`
}

// ChannelHoldRequest is stock.hold: units a marketplace has sold but not yet paid for (its pending order), set aside so
// no other channel sells them. order.record of the same order releases the hold by itself; stock.release does when the
// marketplace drops the order; the shop releases it after ExpiresAt in any case. A new hold of the same order replaces
// the earlier one.
type ChannelHoldRequest struct {
	Channel    string            `json:"channel"`
	ExternalID string            `json:"external_id"`
	Lines      []ChannelQuantity `json:"lines"`
	ExpiresAt  time.Time         `json:"expires_at"`
}

// MaxChannelHold is the longest a hold may last.
const MaxChannelHold = 30 * 24 * time.Hour

// Validate refuses a hold of nothing or for ever.
func (r ChannelHoldRequest) Validate() error {
	if err := errors.Join(channelName(r.Channel), attributeText("external_id", r.ExternalID, maxChannelRef, true)); err != nil {
		return err
	}
	if len(r.Lines) == 0 || len(r.Lines) > MaxChannelLines {
		return fmt.Errorf("nilda: a hold has 1 to %d lines", MaxChannelLines)
	}
	for _, l := range r.Lines {
		if err := attributeText("sku", l.SKU, maxChannelSKU, true); err != nil {
			return err
		}
		if l.Quantity < 1 || l.Quantity > MaxChannelQuantity {
			return fmt.Errorf("nilda: a hold of %s is of 1 to %d units", l.SKU, MaxChannelQuantity)
		}
	}
	// A hold ends, and not for ever: a minute's difference between two clocks is let pass.
	if now := time.Now(); !r.ExpiresAt.After(now.Add(-time.Minute)) || r.ExpiresAt.After(now.Add(MaxChannelHold+time.Minute)) {
		return fmt.Errorf("nilda: a hold says when it ends (expires_at), from now up to %d days", int(MaxChannelHold.Hours()/24))
	}
	return nil
}

// ChannelHoldAnswer is stock.hold's answer. Short names what could not be set aside because it is not there any more.
type ChannelHoldAnswer struct {
	WriteAnswer
	Refused     string            `json:"refused,omitempty"`
	UnknownSKUs []string          `json:"unknown_skus,omitempty"`
	Short       []ChannelQuantity `json:"short,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a ChannelHoldAnswer) Validate() error { return channelAnswer(a.WriteAnswer, a.Refused) }

// ---- an order ----------------------------------------------------------------------------------------------------

// ChannelLine is one line of a marketplace order.
type ChannelLine struct {
	// ExternalLineID is the marketplace's own id of the line: later parcels, cancellations and refunds name it.
	ExternalLineID string `json:"external_line_id"`
	// SKU is the shop's item. The plugin maps the marketplace's listing to it.
	SKU      string `json:"sku"`
	Title    string `json:"title,omitempty"`
	Quantity int64  `json:"quantity"`
	// UnitPriceMinor is what the buyer paid for one, before DiscountMinor. With tax by the seller it includes the tax; with
	// tax by the channel it does not (ChannelTaxByChannel).
	UnitPriceMinor int64 `json:"unit_price_minor"`
	// DiscountMinor is what was taken off the whole line.
	DiscountMinor int64 `json:"discount_minor,omitempty"`
}

// ChannelOrder is order.record: a PAID marketplace order, as the merchant has to fulfil it. The shop keeps it as an
// ordinary order paid by the marketplace, takes its units from stock (also past what is there: it was sold), mails the
// buyer nothing and keeps no email of theirs. The same Channel and ExternalID again is the same order (already true).
type ChannelOrder struct {
	// Channel is the marketplace's code: "amazon", "ebay", "kaufland".
	Channel string `json:"channel"`
	// Marketplace is the site of it the sale was made on, in the plugin's words: "DE", "amazon.de".
	Marketplace string `json:"marketplace,omitempty"`
	ExternalID  string `json:"external_id"`
	// PlacedAt is when the buyer ordered; ShipBy the marketplace's latest day to hand it to the carrier.
	PlacedAt time.Time  `json:"placed_at"`
	ShipBy   *time.Time `json:"ship_by,omitempty"`
	Currency string     `json:"currency"`
	// ShipTo is where the goods go. Its Email is always empty: a marketplace's buyer is the marketplace's.
	ShipTo ShipAddress   `json:"ship_to"`
	Lines  []ChannelLine `json:"lines"`
	// ShippingMinor is what the buyer paid to have it sent, after any discount on it; FeeMinor other charges, such as gift
	// wrapping. Taxed as the lines are.
	ShippingMinor int64 `json:"shipping_minor,omitempty"`
	FeeMinor      int64 `json:"fee_minor,omitempty"`
	// TotalMinor is what the order brought the merchant before the marketplace's fees: the lines less their discounts, plus
	// shipping and fees.
	TotalMinor     int64  `json:"total_minor"`
	TaxCollectedBy string `json:"tax_collected_by"`
	// ChannelTaxMinor is what the marketplace collected as tax beside TotalMinor, and TaxScheme under what ("IOSS",
	// "marketplace facilitator"): kept with the order for the merchant's books, never charged.
	ChannelTaxMinor int64  `json:"channel_tax_minor,omitempty"`
	TaxScheme       string `json:"tax_scheme,omitempty"`
	// InvoicedByChannel: the marketplace issues this sale's invoices and credit notes to the buyer for the merchant, so the
	// shop issues none. The sale is still the merchant's own: its tax is worked out and booked as TaxCollectedBy says, and
	// its refunds too. Send it only to a shop that says LeavesInvoicesToChannel. With ChannelTaxByChannel it changes
	// nothing: the shop issues no invoice for such a sale anyway.
	InvoicedByChannel bool `json:"invoiced_by_channel,omitempty"`
	// PersonalDataDays is how many days after the order was delivered (or, unknown, sent) or cancelled the shop removes the
	// buyer's name, street and phone from it: the marketplace's rule, which its merchant may set. 0: as any order.
	PersonalDataDays int `json:"personal_data_days,omitempty"`
	// Test: an order of the marketplace's test system. It is kept as a test order and counts in no money report.
	Test bool `json:"test,omitempty"`
}

// Validate refuses an order the shop could not keep as the marketplace has it: amounts that do not add up, a buyer's
// email, a line twice.
func (o ChannelOrder) Validate() error {
	if err := errors.Join(channelName(o.Channel), attributeText("marketplace", o.Marketplace, maxChannelRef, false),
		attributeText("external_id", o.ExternalID, maxChannelRef, true), attributeText("tax_scheme", o.TaxScheme, maxChannelRef, false),
		validCurrency("the order's currency", o.Currency)); err != nil {
		return err
	}
	switch {
	case o.PlacedAt.IsZero():
		return errors.New("nilda: a marketplace order says when it was placed")
	case o.TaxCollectedBy != ChannelTaxByChannel && o.TaxCollectedBy != ChannelTaxBySeller:
		return fmt.Errorf("nilda: tax_collected_by is %q or %q", ChannelTaxByChannel, ChannelTaxBySeller)
	case o.ShipTo.Email != "":
		return errors.New("nilda: a marketplace buyer's email never enters the shop — leave ship_to.email empty")
	case strings.TrimSpace(o.ShipTo.Name) == "" || strings.TrimSpace(o.ShipTo.Line1) == "" || !countryCode.MatchString(o.ShipTo.Country):
		return errors.New("nilda: a marketplace order says who receives it, their street and their country")
	case o.PersonalDataDays < 0 || o.PersonalDataDays > MaxChannelPersonalDataDays:
		return fmt.Errorf("nilda: personal_data_days is 0 to %d", MaxChannelPersonalDataDays)
	case len(o.Lines) == 0 || len(o.Lines) > MaxChannelLines:
		return fmt.Errorf("nilda: a marketplace order has 1 to %d lines", MaxChannelLines)
	}
	for _, v := range []string{o.ShipTo.Name, o.ShipTo.Company, o.ShipTo.Line1, o.ShipTo.Line2, o.ShipTo.City, o.ShipTo.Region,
		o.ShipTo.PostalCode, o.ShipTo.Phone} {
		if err := attributeText("an address line", v, maxChannelText, false); err != nil {
			return err
		}
	}
	for _, a := range []int64{o.ShippingMinor, o.FeeMinor, o.ChannelTaxMinor, o.TotalMinor} {
		if a < 0 || a > maxChannelAmount {
			return errors.New("nilda: an amount of a marketplace order is not below 0, and is one a sale could have")
		}
	}
	sum := o.ShippingMinor + o.FeeMinor
	seen := map[string]bool{}
	for _, l := range o.Lines {
		if err := errors.Join(attributeText("external_line_id", l.ExternalLineID, maxChannelRef, true),
			attributeText("sku", l.SKU, maxChannelSKU, true), attributeText("title", l.Title, maxChannelTitle, false)); err != nil {
			return err
		}
		if seen[l.ExternalLineID] {
			return fmt.Errorf("nilda: the line %s is there twice", l.ExternalLineID)
		}
		seen[l.ExternalLineID] = true
		if l.Quantity < 1 || l.Quantity > MaxChannelQuantity || l.UnitPriceMinor < 0 || l.UnitPriceMinor > maxChannelAmount/l.Quantity ||
			l.DiscountMinor < 0 || l.DiscountMinor > l.UnitPriceMinor*l.Quantity {
			return fmt.Errorf("nilda: the line %s has a quantity, a price or a discount none could have", l.ExternalLineID)
		}
		if sum += l.UnitPriceMinor*l.Quantity - l.DiscountMinor; sum > maxChannelAmount {
			return errors.New("nilda: a marketplace order this large is none")
		}
	}
	if sum != o.TotalMinor {
		return fmt.Errorf("nilda: total_minor is %d, but the lines less their discounts plus shipping and fees are %d", o.TotalMinor, sum)
	}
	return nil
}

// ChannelOrderAnswer is order.record's answer: RecordID is the shop's order id, OrderRef its number.
type ChannelOrderAnswer struct {
	WriteAnswer
	OrderRef    string   `json:"order_ref,omitempty"`
	Refused     string   `json:"refused,omitempty"`
	UnknownSKUs []string `json:"unknown_skus,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a ChannelOrderAnswer) Validate() error {
	if a.Refused == "" && a.OrderRef == "" {
		return errors.New("nilda: a recorded marketplace order answers its number")
	}
	return channelAnswer(a.WriteAnswer, a.Refused)
}

// ChannelOrderGetRequest is order.get: one marketplace order of the calling plugin's, by the shop's id or by the
// marketplace's.
type ChannelOrderGetRequest struct {
	OrderID    string `json:"order_id,omitempty"`
	Channel    string `json:"channel,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
}

// Validate refuses a request that names no order, or two ways.
func (r ChannelOrderGetRequest) Validate() error {
	if (r.OrderID == "") == (r.ExternalID == "") {
		return errors.New("nilda: order.get names an order by order_id, or by channel and external_id")
	}
	if r.ExternalID != "" {
		if err := channelName(r.Channel); err != nil {
			return err
		}
	}
	return errors.Join(attributeText("order_id", r.OrderID, maxChannelRecord, false), attributeText("external_id", r.ExternalID, maxChannelRef, false))
}

// ChannelOrderLine is what became of one line: Quantity ordered, of which Shipped left, Cancelled never will, and
// Refunded left and had their money back.
type ChannelOrderLine struct {
	ExternalLineID string `json:"external_line_id"`
	SKU            string `json:"sku"`
	Quantity       int64  `json:"quantity"`
	Shipped        int64  `json:"shipped"`
	Cancelled      int64  `json:"cancelled"`
	Refunded       int64  `json:"refunded"`
}

// ChannelParcel is a parcel of the order, as the shop recorded it: tell the marketplace of each one once.
type ChannelParcel struct {
	ID             string    `json:"id"`
	Carrier        string    `json:"carrier,omitempty"`
	TrackingNumber string    `json:"tracking_number,omitempty"`
	TrackingURL    string    `json:"tracking_url,omitempty"`
	ShippedAt      time.Time `json:"shipped_at"`
	// ParcelRef is order.ship's, for a parcel the marketplace itself reported: it is not to be told back.
	ParcelRef string              `json:"parcel_ref,omitempty"`
	Lines     []ChannelParcelLine `json:"lines"`
}

// ChannelParcelLine is units of a line in a parcel, or of a line to ship, cancel or refund.
type ChannelParcelLine struct {
	ExternalLineID string `json:"external_line_id"`
	Quantity       int64  `json:"quantity"`
}

// ChannelOrderState is a marketplace order as the shop has it now.
type ChannelOrderState struct {
	OrderID    string `json:"order_id"`
	OrderRef   string `json:"order_ref"`
	Channel    string `json:"channel"`
	ExternalID string `json:"external_id"`
	// Cancelled: nothing of it is to be sent any more and none was.
	Cancelled     bool               `json:"cancelled,omitempty"`
	Currency      string             `json:"currency"`
	TotalMinor    int64              `json:"total_minor"`
	RefundedMinor int64              `json:"refunded_minor"`
	Lines         []ChannelOrderLine `json:"lines"`
	Parcels       []ChannelParcel    `json:"parcels,omitempty"`
}

// ChannelOrderGetAnswer is order.get's answer, or Found false — also for another plugin's.
type ChannelOrderGetAnswer struct {
	Found bool               `json:"found"`
	Order *ChannelOrderState `json:"order,omitempty"`
}

// Validate refuses a found order that is not there, or one without lines.
func (a ChannelOrderGetAnswer) Validate() error {
	if a.Found != (a.Order != nil) {
		return errors.New("nilda: an order that was found is there, and only then")
	}
	if o := a.Order; o != nil {
		if err := errors.Join(attributeText("order_id", o.OrderID, maxChannelRecord, true), attributeText("order_ref", o.OrderRef, maxChannelRecord, true),
			channelName(o.Channel), attributeText("external_id", o.ExternalID, maxChannelRef, true)); err != nil {
			return err
		}
		if len(o.Lines) == 0 {
			return errors.New("nilda: a marketplace order has lines")
		}
		for _, p := range o.Parcels {
			if err := channelTrackingURL(p.TrackingURL); err != nil {
				return err
			}
		}
	}
	return nil
}

// channelTrackingURL: a tracking link is shown to people and passed on, so it is a secure web address or none.
func channelTrackingURL(u string) error {
	if u != "" && (len(u) < len("https://") || !strings.EqualFold(u[:len("https://")], "https://")) {
		return errors.New("nilda: a tracking_url is an https address")
	}
	return nil
}

// ---- what the marketplace did to an order ------------------------------------------------------------------------

// ChannelShipment is order.ship: a parcel the MARKETPLACE says left (a label bought there, say), recorded in the shop so
// its stock and order are right. ParcelRef is the marketplace's name of it; one ref is one parcel. Lines empty: all that
// is left to send.
type ChannelShipment struct {
	OrderID        string              `json:"order_id"`
	ParcelRef      string              `json:"parcel_ref"`
	Carrier        string              `json:"carrier,omitempty"`
	TrackingNumber string              `json:"tracking_number,omitempty"`
	TrackingURL    string              `json:"tracking_url,omitempty"`
	ShippedAt      time.Time           `json:"shipped_at"`
	Lines          []ChannelParcelLine `json:"lines,omitempty"`
}

// Validate refuses a parcel without its names or its day.
func (r ChannelShipment) Validate() error {
	if err := errors.Join(attributeText("order_id", r.OrderID, maxChannelRecord, true), attributeText("parcel_ref", r.ParcelRef, maxChannelRef, true),
		attributeText("carrier", r.Carrier, maxChannelRef, false), attributeText("tracking_number", r.TrackingNumber, maxChannelRecord, false),
		attributeText("tracking_url", r.TrackingURL, maxChannelText*4, false), channelTrackingURL(r.TrackingURL)); err != nil {
		return err
	}
	if r.ShippedAt.IsZero() {
		return errors.New("nilda: a parcel says when it left")
	}
	return channelLines(r.Lines, true)
}

// ChannelCancellation is order.cancel: the marketplace cancelled units that had not left, and gave their money back.
// Lines empty: everything not yet sent. A cancellation that leaves nothing to send, with nothing sent, is of the whole
// order: its delivery goes with it.
//
// SAY WHERE ITS MONEY IS TOLD, ONCE. A marketplace that reports a cancellation's money with it: AmountMinor is that
// figure, or nil for what those units cost as recorded (the whole order: all the order still holds). A marketplace that
// reports the money as a refund of its own: AmountMinor 0, and the refund comes by order.refund. Both would count it twice.
type ChannelCancellation struct {
	OrderID   string              `json:"order_id"`
	CancelRef string              `json:"cancel_ref"`
	Lines     []ChannelParcelLine `json:"lines,omitempty"`
	// AmountMinor is the money given back with it; nil: what the units cost as recorded; 0: none with this one.
	AmountMinor *int64 `json:"amount_minor,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// Validate refuses a cancellation the shop could not record once.
func (r ChannelCancellation) Validate() error {
	if err := errors.Join(attributeText("order_id", r.OrderID, maxChannelRecord, true), attributeText("cancel_ref", r.CancelRef, maxChannelRef, true),
		attributeText("reason", r.Reason, maxChannelText, false)); err != nil {
		return err
	}
	if r.AmountMinor != nil && (*r.AmountMinor < 0 || *r.AmountMinor > maxChannelAmount) {
		return errors.New("nilda: an amount given back is not below 0")
	}
	return channelLines(r.Lines, true)
}

// ChannelRefundLine is the money a refund gave back for a line, and how many of its units it was for (0: money only).
type ChannelRefundLine struct {
	ExternalLineID string `json:"external_line_id"`
	Quantity       int64  `json:"quantity,omitempty"`
	AmountMinor    int64  `json:"amount_minor"`
}

// ChannelRefund is order.refund: the marketplace gave the buyer AmountMinor back for goods that left, or as goodwill.
// Lines and ShippingMinor say what it was for when the marketplace says it, and then add up to AmountMinor; with neither,
// it is money by amount. Goods that come back are received in the shop as any return: a refund puts no stock back.
type ChannelRefund struct {
	OrderID       string              `json:"order_id"`
	RefundRef     string              `json:"refund_ref"`
	AmountMinor   int64               `json:"amount_minor"`
	Lines         []ChannelRefundLine `json:"lines,omitempty"`
	ShippingMinor int64               `json:"shipping_minor,omitempty"`
	// FeeMinor is the part that gives back other charges, such as gift wrapping.
	FeeMinor int64  `json:"fee_minor,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Validate refuses a refund of nothing, or parts that do not add up to it.
func (r ChannelRefund) Validate() error {
	if err := errors.Join(attributeText("order_id", r.OrderID, maxChannelRecord, true), attributeText("refund_ref", r.RefundRef, maxChannelRef, true),
		attributeText("reason", r.Reason, maxChannelText, false)); err != nil {
		return err
	}
	if r.AmountMinor <= 0 || r.AmountMinor > maxChannelAmount || r.ShippingMinor < 0 || r.FeeMinor < 0 || len(r.Lines) > MaxChannelLines {
		return errors.New("nilda: a refund gives back an amount above 0")
	}
	sum := r.ShippingMinor + r.FeeMinor
	seen := map[string]bool{}
	for _, l := range r.Lines {
		if err := attributeText("external_line_id", l.ExternalLineID, maxChannelRef, true); err != nil {
			return err
		}
		if seen[l.ExternalLineID] || l.Quantity < 0 || l.Quantity > MaxChannelQuantity || l.AmountMinor < 0 || l.AmountMinor > maxChannelAmount {
			return fmt.Errorf("nilda: the refund line %s is there twice, or its quantity or amount is none", l.ExternalLineID)
		}
		seen[l.ExternalLineID] = true
		sum += l.AmountMinor
	}
	if (len(r.Lines) > 0 || r.ShippingMinor > 0 || r.FeeMinor > 0) && sum != r.AmountMinor {
		return fmt.Errorf("nilda: the refund's lines, delivery and fees add up to %d, not its amount_minor %d", sum, r.AmountMinor)
	}
	return nil
}

// ChannelNotice is order.notice: something the merchant must see on the order. The shop keeps a private note and raises
// an alert; it changes nothing else. NoticeRef is the plugin's name for this notice: one ref is one notice.
type ChannelNotice struct {
	OrderID   string `json:"order_id"`
	NoticeRef string `json:"notice_ref"`
	Kind      string `json:"kind"`
	Note      string `json:"note,omitempty"`
}

// Validate refuses a notice of no kind.
func (r ChannelNotice) Validate() error {
	switch r.Kind {
	case ChannelNoticeCancelRequested, ChannelNoticeCancelWithdrawn:
	case ChannelNoticeAttention:
		if strings.TrimSpace(r.Note) == "" {
			return errors.New("nilda: an attention notice says what a person must look at")
		}
	default:
		return fmt.Errorf("nilda: a notice is %q, %q or %q", ChannelNoticeCancelRequested, ChannelNoticeCancelWithdrawn, ChannelNoticeAttention)
	}
	return errors.Join(attributeText("order_id", r.OrderID, maxChannelRecord, true), attributeText("notice_ref", r.NoticeRef, maxChannelRef, true),
		attributeText("note", r.Note, maxChannelText, false))
}

// ChannelForgetRequest is buyers.forget: the plugin no longer has the marketplace's permission to hold its buyers' data
// (its merchant disconnected it, or is removing it), so the shop removes them now from every order of that channel that is
// sent or cancelled. An order still to be sent keeps them, for it must be delivered; personal_data_days removes them
// after. Ref is the plugin's name for this write: one ref is one write.
//
// With ExternalIDs, only those orders: a marketplace asked for one buyer's data to be removed (eBay's account deletion
// notice). An order named that is still to be sent keeps its buyer until it is.
type ChannelForgetRequest struct {
	Channel string `json:"channel"`
	Ref     string `json:"ref"`
	// ExternalIDs are the marketplace's ids of the orders meant; none means every order of the channel.
	ExternalIDs []string `json:"external_ids,omitempty"`
}

// Validate refuses a request that names no channel or no ref, or too many orders.
func (r ChannelForgetRequest) Validate() error {
	if len(r.ExternalIDs) > MaxChannelSKUs {
		return fmt.Errorf("nilda: buyers.forget names at most %d orders", MaxChannelSKUs)
	}
	errs := []error{channelName(r.Channel), attributeText("ref", r.Ref, maxChannelRef, true)}
	for _, id := range r.ExternalIDs {
		errs = append(errs, attributeText("external_ids", id, maxChannelRef, true))
	}
	return errors.Join(errs...)
}

// ChannelForgetAnswer is buyers.forget's answer: how many orders' buyers were removed now (Forgotten), and how many of
// the orders meant still hold their buyer (Kept): still to be sent, or removed by the shop's next run.
type ChannelForgetAnswer struct {
	WriteAnswer
	Refused   string `json:"refused,omitempty"`
	Forgotten int64  `json:"forgotten"`
	Kept      int64  `json:"kept"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a ChannelForgetAnswer) Validate() error {
	if a.Forgotten < 0 || a.Kept < 0 {
		return errors.New("nilda: a count is not below 0")
	}
	return channelAnswer(a.WriteAnswer, a.Refused)
}

// ChannelWriteAnswer is the answer of order.ship, order.cancel, order.refund, order.notice and stock.release.
type ChannelWriteAnswer struct {
	WriteAnswer
	Refused string `json:"refused,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a ChannelWriteAnswer) Validate() error { return channelAnswer(a.WriteAnswer, a.Refused) }

func channelAnswer(a WriteAnswer, refused string) error {
	switch {
	case (refused == "") != (a.RecordID != ""):
		return errors.New("nilda: a write's answer names its record, or refused says why nothing was written, never both")
	case refused != "" && (a.Already || !slices.Contains(channelRefusals, refused)):
		return fmt.Errorf("nilda: refused %q is not one of %v, alone", refused, channelRefusals)
	}
	return attributeText("record_id", a.RecordID, maxChannelRecord, false)
}

func channelName(c string) error {
	if !channelCode.MatchString(c) {
		return fmt.Errorf("nilda: a channel is named by a short code such as \"amazon\", not %q", c)
	}
	return nil
}

func channelLines(lines []ChannelParcelLine, optional bool) error {
	if len(lines) > MaxChannelLines || (!optional && len(lines) == 0) {
		return fmt.Errorf("nilda: at most %d lines", MaxChannelLines)
	}
	seen := map[string]bool{}
	for _, l := range lines {
		if err := attributeText("external_line_id", l.ExternalLineID, maxChannelRef, true); err != nil {
			return err
		}
		if seen[l.ExternalLineID] || l.Quantity < 1 || l.Quantity > MaxChannelQuantity {
			return fmt.Errorf("nilda: the line %s is there twice, or its quantity is none", l.ExternalLineID)
		}
		seen[l.ExternalLineID] = true
	}
	return nil
}

// ---- the shop's side ---------------------------------------------------------------------------------------------

// ChannelShop is the shop. Every write is answered through the shop's one write-command helper (WRITE_COMMANDS.md §3),
// and every method acts only on what is the calling plugin's (CallOf(ctx).Caller).
type ChannelShop interface {
	ChannelStockOf(ctx context.Context, req ChannelStockRequest) (ChannelStockAnswer, error)
	HoldChannelStock(ctx context.Context, req ChannelHoldRequest) (ChannelHoldAnswer, error)
	ReleaseChannelStock(ctx context.Context, req UndoInput) (ChannelWriteAnswer, error)
	RecordChannelOrder(ctx context.Context, req ChannelOrder) (ChannelOrderAnswer, error)
	ChannelOrderByID(ctx context.Context, req ChannelOrderGetRequest) (ChannelOrderGetAnswer, error)
	ShipChannelOrder(ctx context.Context, req ChannelShipment) (ChannelWriteAnswer, error)
	CancelChannelOrder(ctx context.Context, req ChannelCancellation) (ChannelWriteAnswer, error)
	RefundChannelOrder(ctx context.Context, req ChannelRefund) (ChannelWriteAnswer, error)
	NoteChannelOrder(ctx context.Context, req ChannelNotice) (ChannelWriteAnswer, error)
	ForgetChannelBuyers(ctx context.Context, req ChannelForgetRequest) (ChannelForgetAnswer, error)
}

// ChannelMethods are the shop's channel methods, each checking the request before the shop sees it and the answer before
// it leaves. Serve finds a ChannelShop by itself.
func ChannelMethods(p ChannelShop) []ServiceMethod {
	return []ServiceMethod{
		channelMethod(ChannelStockGet, ChannelStockRequest.Validate, func(ctx context.Context, req ChannelStockRequest) (ChannelStockAnswer, error) {
			a, err := p.ChannelStockOf(ctx, req)
			if a.Stock == nil {
				a.Stock = []ChannelStock{} // none is an empty list on the wire, never null
			}
			return a, err
		}),
		channelMethod(ChannelStockHold, ChannelHoldRequest.Validate, p.HoldChannelStock),
		channelMethod(ChannelStockRelease, channelUndo, p.ReleaseChannelStock),
		channelMethod(ChannelOrderRecord, ChannelOrder.Validate, p.RecordChannelOrder),
		channelMethod(ChannelOrderGet, ChannelOrderGetRequest.Validate, p.ChannelOrderByID),
		channelMethod(ChannelOrderShip, ChannelShipment.Validate, p.ShipChannelOrder),
		channelMethod(ChannelOrderCancel, ChannelCancellation.Validate, p.CancelChannelOrder),
		channelMethod(ChannelOrderRefund, ChannelRefund.Validate, p.RefundChannelOrder),
		channelMethod(ChannelOrderNotice, ChannelNotice.Validate, p.NoteChannelOrder),
		channelMethod(ChannelBuyersForget, ChannelForgetRequest.Validate, p.ForgetChannelBuyers),
	}
}

func channelMethod[Req any, Ans validator](method string, valid func(Req) error, fn func(context.Context, Req) (Ans, error)) ServiceMethod {
	return Serves(ContractShopChannels, method, func(ctx context.Context, req Req) (Ans, error) {
		if err := valid(req); err != nil {
			var none Ans
			return none, err
		}
		return checked(fn(ctx, req))
	})
}

func channelUndo(r UndoInput) error {
	return attributeText("record_id", r.RecordID, maxChannelRecord, true)
}

// ---- a marketplace plugin's side ---------------------------------------------------------------------------------
//
// Every write's idempotency key is made here from what the write is for, so the same call again is the same write — and
// the shop also keeps one order per marketplace order, one cancellation and refund per ref, for as long as it keeps the
// order.

// ChannelStock asks what the shop can sell of these items now.
func (s *Services) ChannelStock(ctx context.Context, skus []string) (ChannelStockAnswer, error) {
	req := ChannelStockRequest{SKUs: skus}
	return channelCall[ChannelStockAnswer](ctx, s, ChannelStockGet, "", req, req.Validate())
}

// HoldChannelStock sets aside the units of a marketplace's order that is not paid yet.
func (s *Services) HoldChannelStock(ctx context.Context, req ChannelHoldRequest) (ChannelHoldAnswer, error) {
	// Its own key every call: a hold taken back and asked again is a new hold, and the same one asked twice replaces
	// itself. The retries inside this call share it.
	return channelCall[ChannelHoldAnswer](ctx, s, ChannelStockHold, channelKey("hold", req.Channel, req.ExternalID, channelNonce()), req, req.Validate())
}

// ReleaseChannelStock gives a hold's units back.
func (s *Services) ReleaseChannelStock(ctx context.Context, recordID string) (ChannelWriteAnswer, error) {
	req := UndoInput{RecordID: recordID}
	// Its own key every call too: a later hold of the same order has the same record to release.
	return channelCall[ChannelWriteAnswer](ctx, s, ChannelStockRelease, channelKey("release", recordID, channelNonce()), req, channelUndo(req))
}

// RecordChannelOrder records a paid marketplace order in the shop.
func (s *Services) RecordChannelOrder(ctx context.Context, req ChannelOrder) (ChannelOrderAnswer, error) {
	return channelCall[ChannelOrderAnswer](ctx, s, ChannelOrderRecord, channelAskKey("order", req.Channel, req.ExternalID, req), req, req.Validate())
}

// ChannelOrderState reads a marketplace order as the shop has it now.
func (s *Services) ChannelOrderState(ctx context.Context, req ChannelOrderGetRequest) (ChannelOrderGetAnswer, error) {
	return channelCall[ChannelOrderGetAnswer](ctx, s, ChannelOrderGet, "", req, req.Validate())
}

// ShipChannelOrder records a parcel the marketplace says left.
func (s *Services) ShipChannelOrder(ctx context.Context, req ChannelShipment) (ChannelWriteAnswer, error) {
	return channelCall[ChannelWriteAnswer](ctx, s, ChannelOrderShip, channelKey("ship", req.OrderID, req.ParcelRef), req, req.Validate())
}

// CancelChannelOrder records what the marketplace cancelled.
func (s *Services) CancelChannelOrder(ctx context.Context, req ChannelCancellation) (ChannelWriteAnswer, error) {
	return channelCall[ChannelWriteAnswer](ctx, s, ChannelOrderCancel, channelKey("cancel", req.OrderID, req.CancelRef), req, req.Validate())
}

// RefundChannelOrder records money the marketplace gave the buyer back.
func (s *Services) RefundChannelOrder(ctx context.Context, req ChannelRefund) (ChannelWriteAnswer, error) {
	return channelCall[ChannelWriteAnswer](ctx, s, ChannelOrderRefund, channelKey("refund", req.OrderID, req.RefundRef), req, req.Validate())
}

// NoteChannelOrder puts a notice on a marketplace order.
func (s *Services) NoteChannelOrder(ctx context.Context, req ChannelNotice) (ChannelWriteAnswer, error) {
	return channelCall[ChannelWriteAnswer](ctx, s, ChannelOrderNotice, channelKey("notice", req.OrderID, req.NoticeRef), req, req.Validate())
}

// ForgetChannelBuyers asks the shop to remove a channel's buyers from its sent and cancelled orders now.
func (s *Services) ForgetChannelBuyers(ctx context.Context, req ChannelForgetRequest) (ChannelForgetAnswer, error) {
	return channelCall[ChannelForgetAnswer](ctx, s, ChannelBuyersForget, channelKey("forget", req.Channel, req.Ref), req, req.Validate())
}

// channelNonce tells one call's key from another's.
func channelNonce() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// channelAskKey is the key of a write that may be refused now and accepted later (an item the shop does not have yet), or
// sent again with other words (a mapping the merchant changed). The shop writes an order once by the marketplace's own
// id, so the key only has to repeat for the same words: it names them, and the hour, since Core keeps a
// refusal under its key for a day.
func channelAskKey(what, channel, external string, req any) string {
	raw, err := json.Marshal(req)
	if err != nil {
		raw = []byte(err.Error())
	}
	sum := sha256.Sum256(raw)
	return channelKey(what, channel, external, hex.EncodeToString(sum[:8]), time.Now().UTC().Format("2006010215"))
}

// channelKey is a write's idempotency key: the parts, or their digest when they are past what a key holds.
func channelKey(parts ...string) string {
	k := strings.Join(parts, ":")
	if validIdempotencyKey(k) == nil {
		return k
	}
	sum := sha256.Sum256([]byte(k))
	return parts[0] + ":" + hex.EncodeToString(sum[:])
}

func channelCall[Ans validator](ctx context.Context, s *Services, method, key string, req any, invalid error) (Ans, error) {
	var none, a Ans
	if invalid != nil {
		return none, invalid
	}
	res, err := s.Call(ctx, ContractShopChannels, method, req, ServiceCallOptions{IdempotencyKey: key})
	if err != nil {
		return none, err
	}
	if len(res.Answers) == 0 {
		return none, fmt.Errorf("nilda: no shop answered %s %s", ContractShopChannels, method)
	}
	if err := res.Answers[0].Decode(&a); err != nil {
		return none, err
	}
	return checked(a, nil)
}
