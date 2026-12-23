package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// SOMEBODY ELSE MAKES AND SENDS SOME OF AN ORDER'S LINES (door D6, shop.fulfilment/v1, SHOP_FULFILMENT.md). EXPERIMENTAL.
//
// A supplier, a warehouse or a print-on-demand service fulfils some of what a shop sells. The plugin that connects it
// says which items those are; the shop hands their lines over once an order may ship, beside whatever the shop sends
// itself; the plugin has them made and says what became of them.
//
// The plugin comes for the work: it lists its hand-overs, reads one, does it, reports. The shop never calls it with one.
// A call between plugins may take 15 seconds and making an order at a provider ONCE takes several calls to it; a plugin
// that was down reads the list and missed nothing; and the buyer's address is read when it is about to be sent, so no
// plugin keeps one.
//
//	shop.fulfilment/v1  the shop PROVIDES, a fulfilling plugin USES: item.assign, item.unassign, product.put,
//	                    product.remove, handovers.list, handover.get, handover.report, parcel.add, parcel.void.

// ContractShopFulfilment is the shop's door for a plugin that fulfils some of its lines.
const ContractShopFulfilment = "shop.fulfilment/v1"

// Its methods.
const (
	FulfilmentItemAssign     = "item.assign"
	FulfilmentItemUnassign   = "item.unassign"
	FulfilmentProductPut     = "product.put"
	FulfilmentProductRemove  = "product.remove"
	FulfilmentHandoversList  = "handovers.list"
	FulfilmentHandoverGet    = "handover.get"
	FulfilmentHandoverReport = "handover.report"
	FulfilmentParcelAdd      = "parcel.add"
	FulfilmentParcelVoid     = "parcel.void"
)

// The records its writes keep, and the events they emit. EventFulfilmentRequested is the shop's own: a hand-over is new,
// or wants something else (FulfilmentRequested).
const (
	FulfilmentItemRecord    = "fulfilment.item"
	FulfilmentProductRecord = "fulfilment.product"
	FulfilmentReportRecord  = "fulfilment.report"
	FulfilmentParcelRecord  = "fulfilment.parcel"

	EventFulfilmentRequested      = "ecommerce.fulfilment_requested"
	EventFulfilmentItemAssigned   = "ecommerce.fulfilment_item_assigned"
	EventFulfilmentItemUnassigned = "ecommerce.fulfilment_item_unassigned"
	EventFulfilmentProductPut     = "ecommerce.fulfilment_product_put"
	EventFulfilmentProductRemoved = "ecommerce.fulfilment_product_removed"
	EventFulfilmentReported       = "ecommerce.fulfilment_reported"
	EventFulfilmentParcelAdded    = "ecommerce.fulfilment_parcel_added"
	EventFulfilmentParcelVoided   = "ecommerce.fulfilment_parcel_voided"
)

// What a hand-over wants of its plugin.
const (
	// FulfilmentWantsSubmit: have the lines made and sent. It stands until a report says accepted, so an order the provider
	// has and does not make yet (waiting, attention) still wants it — and stops wanting it while something holds the order:
	// read the hand-over again just before releasing one. "accepted" said once ends it for good.
	FulfilmentWantsSubmit = "submit"
	// FulfilmentWantsCancel: stop it, if that is still possible, and say whether it was.
	FulfilmentWantsCancel = "cancel"
	// FulfilmentWantsNothing: it is under way, or over. handovers.list never lists it.
	FulfilmentWantsNothing = "nothing"
)

// What a report says of a hand-over.
const (
	// FulfilmentWaiting: the provider has the order and has not begun: it waits for the merchant's release, or for the
	// provider's own check.
	FulfilmentWaiting = "waiting"
	// FulfilmentAccepted: the provider is making it.
	FulfilmentAccepted = "accepted"
	// FulfilmentRefused: nothing will be made. The lines are the owner's again.
	FulfilmentRefused = "refused"
	// FulfilmentCancelled: it was stopped. The lines are the owner's again.
	FulfilmentCancelled = "cancelled"
	// FulfilmentNotCancelled: a cancellation came too late; the goods will be sent. It is not asked for again. Should the
	// order not be made after all, FulfilmentCancelled may still follow.
	FulfilmentNotCancelled = "not_cancelled"
	// FulfilmentAttention: the provider stopped and a person must look.
	FulfilmentAttention = "attention"
)

// Why a hand-over was refused, or wants a person (FulfilmentReportRequest.Code).
const (
	FulfilmentCodeAddress      = "address"
	FulfilmentCodeUnavailable  = "unavailable_item"
	FulfilmentCodeDestination  = "unsupported_destination"
	FulfilmentCodePayment      = "payment"      // the provider could not charge the merchant
	FulfilmentCodeUnauthorized = "unauthorized" // the provider refuses the merchant's credentials
	FulfilmentCodeOther        = "other"
)

// The codes a write is refused with. A refusal is the ANSWER, never an error (WRITE_COMMANDS.md §7).
const (
	FulfilmentUnknownItem     = "unknown_item"          // no item of the shop has the SKU
	FulfilmentTaken           = "taken"                 // another plugin fulfils it, or the item or SKU is not this plugin's
	FulfilmentUnknownHandover = "unknown_handover"      // none of this plugin's: another's reads the same
	FulfilmentClosed          = "closed"                // the hand-over is over
	FulfilmentTooMany         = "more_than_handed_over" // a parcel with a line, or more of one, that was not handed over
	FulfilmentOnSale          = "on_sale"               // the product is on sale, or was: only its owner changes it
	FulfilmentChanged         = "changed_by_owner"      // the draft was changed in the shop since this plugin wrote it
	FulfilmentDelivered       = "delivered"             // a parcel that arrived is not taken back
	FulfilmentUnknownWrite    = AttributeUnknownWrite
	FulfilmentUndoneAlready   = AttributeUndoneAlready
)

var fulfilmentRefusals = []string{FulfilmentUnknownItem, FulfilmentTaken, FulfilmentUnknownHandover, FulfilmentClosed,
	FulfilmentTooMany, FulfilmentOnSale, FulfilmentChanged, FulfilmentDelivered, FulfilmentUnknownWrite, FulfilmentUndoneAlready}

// FulfilmentRefusals is every code a write of this door may be refused with.
func FulfilmentRefusals() []string { return slices.Clone(fulfilmentRefusals) }

// The contract's bounds.
const (
	MaxFulfilmentHandovers     = 100 // hand-overs in one page of handovers.list
	DefaultFulfilmentHandovers = 50
	MaxFulfilmentLines         = 500 // lines of a hand-over, or in a parcel
	MaxFulfilmentVariants      = 500 // variants of a product
	MaxFulfilmentAxes          = 3   // choices of a product ("Size", "Color")
	MaxFulfilmentImages        = 50
	MaxFulfilmentQuantity      = 100_000

	maxFulfilmentRef    = 200
	maxFulfilmentText   = 300
	maxFulfilmentTitle  = 500
	maxFulfilmentBody   = 65_536
	maxFulfilmentAmount = 1_000_000_000_000
)

var fulfilmentKey = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ---- which items a plugin fulfils --------------------------------------------------------------------------------

// FulfilmentAssignRequest is item.assign: the calling plugin fulfils this item of the shop. ItemRef is what the item is
// called at the provider, in the plugin's own words: every hand-over's line gives it back.
type FulfilmentAssignRequest struct {
	SKU     string `json:"sku"`
	ItemRef string `json:"item_ref"`
	// Service says which of the plugin's providers, accounts or warehouses makes it, in the plugin's own words; "" for a
	// plugin with one. A hand-over holds lines of one service, so one failing holds up nothing of another's.
	Service string `json:"service,omitempty"`
}

// Validate refuses an assignment that names no item.
func (r FulfilmentAssignRequest) Validate() error {
	return errors.Join(attributeText("sku", r.SKU, maxFulfilmentRef, true), attributeText("item_ref", r.ItemRef, maxFulfilmentRef, true),
		attributeText("service", r.Service, maxFulfilmentRef, false))
}

// FulfilmentWriteAnswer is the answer of item.assign, handover.report, parcel.add and the three undos: the record and
// whether an earlier call with the key made it, or why nothing was written.
type FulfilmentWriteAnswer struct {
	WriteAnswer
	Refused string `json:"refused,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a FulfilmentWriteAnswer) Validate() error { return fulfilmentAnswer(a.WriteAnswer, a.Refused) }

func fulfilmentAnswer(a WriteAnswer, refused string) error {
	switch {
	case (refused == "") != (a.RecordID != ""):
		return errors.New("nilda: a write's answer names its record, or refused says why nothing was written, never both")
	case refused != "" && (a.Already || !slices.Contains(fulfilmentRefusals, refused)):
		return fmt.Errorf("nilda: refused %q is not one of %v, alone", refused, fulfilmentRefusals)
	}
	return attributeText("record_id", a.RecordID, maxFulfilmentRef, false)
}

// ---- a product made at the provider ------------------------------------------------------------------------------

// FulfilmentMoney is an amount in a currency's minor unit.
type FulfilmentMoney struct {
	Currency    string `json:"currency"`
	AmountMinor int64  `json:"amount_minor"`
}

// Validate refuses an amount below 0 or a currency ISO 4217 does not price.
func (m FulfilmentMoney) Validate() error {
	if m.AmountMinor < 0 || m.AmountMinor > maxFulfilmentAmount {
		return errors.New("nilda: an amount is not below 0, and is one a shop could mean")
	}
	return validCurrency("an amount's currency", m.Currency)
}

// FulfilmentProduct is product.put: a product the provider makes, brought into the shop as a DRAFT and fulfilled by the
// calling plugin. Ref is the provider's name for it: the same Ref again updates the draft it made. The shop:
//
//   - never puts it on sale and never prices it: the merchant does both;
//   - never touches one that is or was on sale, nor one its owner changed — but for a variant's cost and Available, which
//     it keeps up to date on this plugin's own;
//   - keeps a Cost only in its own currency. One in another is shown and kept beside the item, never converted.
type FulfilmentProduct struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
	// Service makes every variant of it (FulfilmentAssignRequest.Service). Ref is the plugin's one name for the product,
	// whichever service makes it.
	Service string `json:"service,omitempty"`
	// Description is plain text.
	Description string `json:"description,omitempty"`
	// Axes are the choices' names, in order; every variant answers each one.
	Axes     []string            `json:"axes,omitempty"`
	Variants []FulfilmentVariant `json:"variants"`
	// Images are the site's own media ids, the main one first: the plugin uploads the pictures (API.UploadMedia), the
	// shop fetches no address.
	Images []string `json:"images,omitempty"`
}

// FulfilmentVariant is one purchasable choice of a FulfilmentProduct.
type FulfilmentVariant struct {
	ItemRef string `json:"item_ref"`
	// SKU is a wish: the shop answers the one it gave when it is empty or another item has it.
	SKU       string           `json:"sku,omitempty"`
	Values    []string         `json:"values,omitempty"`
	Cost      *FulfilmentMoney `json:"cost,omitempty"`
	Available bool             `json:"available"`
	Grams     int64            `json:"grams,omitempty"`
	Image     string           `json:"image,omitempty"`
}

// Validate refuses a product no shop could keep: a variant that does not answer every axis, or two that answer them
// alike.
func (p FulfilmentProduct) Validate() error {
	if err := errors.Join(attributeText("ref", p.Ref, maxFulfilmentRef, true), attributeText("title", p.Title, maxFulfilmentTitle, true),
		attributeText("service", p.Service, maxFulfilmentRef, false)); err != nil {
		return err
	}
	switch {
	case len(p.Description) > maxFulfilmentBody || !utf8.ValidString(p.Description):
		return fmt.Errorf("nilda: a description is at most %d bytes of text", maxFulfilmentBody)
	case len(p.Axes) > MaxFulfilmentAxes:
		return fmt.Errorf("nilda: a product has at most %d choices", MaxFulfilmentAxes)
	case len(p.Variants) == 0 || len(p.Variants) > MaxFulfilmentVariants:
		return fmt.Errorf("nilda: a product has 1 to %d variants", MaxFulfilmentVariants)
	case len(p.Axes) == 0 && len(p.Variants) > 1:
		return errors.New("nilda: a product with more than one variant names the choice between them")
	case len(p.Images) > MaxFulfilmentImages:
		return fmt.Errorf("nilda: a product has at most %d pictures", MaxFulfilmentImages)
	}
	for i, a := range p.Axes {
		if err := attributeText("an axis", a, maxFulfilmentRef, true); err != nil {
			return err
		}
		if slices.ContainsFunc(p.Axes[:i], func(b string) bool { return strings.EqualFold(a, b) }) {
			return fmt.Errorf("nilda: the choice %q is named twice", a)
		}
	}
	for _, m := range p.Images {
		if err := attributeText("a picture", m, maxFulfilmentRef, true); err != nil {
			return err
		}
	}
	refs, choices := map[string]bool{}, map[string]bool{}
	for _, v := range p.Variants {
		if err := errors.Join(attributeText("item_ref", v.ItemRef, maxFulfilmentRef, true), attributeText("sku", v.SKU, maxFulfilmentRef, false),
			attributeText("a picture", v.Image, maxFulfilmentRef, false)); err != nil {
			return err
		}
		if len(v.Values) != len(p.Axes) {
			return fmt.Errorf("nilda: the variant %s answers %d of the product's %d choices", v.ItemRef, len(v.Values), len(p.Axes))
		}
		for _, x := range v.Values {
			if err := attributeText("a value", x, maxFulfilmentRef, true); err != nil {
				return err
			}
		}
		choice := strings.ToLower(strings.Join(v.Values, "\x00"))
		if refs[v.ItemRef] || choices[choice] {
			return fmt.Errorf("nilda: the variant %s is there twice, by its name or by its choices", v.ItemRef)
		}
		refs[v.ItemRef], choices[choice] = true, true
		if v.Grams < 0 {
			return fmt.Errorf("nilda: the variant %s weighs less than nothing", v.ItemRef)
		}
		if v.Cost != nil {
			if err := v.Cost.Validate(); err != nil {
				return err
			}
		}
	}
	return nil
}

// FulfilmentProductItem is a variant as the shop keeps it.
type FulfilmentProductItem struct {
	ItemRef string `json:"item_ref"`
	SKU     string `json:"sku"`
	// CostKept: the variant's cost is in the shop's currency and was kept as the item's cost.
	CostKept bool `json:"cost_kept,omitempty"`
}

// FulfilmentProductAnswer is product.put's answer. With Refused on_sale or changed_by_owner, Items still names what the
// shop holds: their cost and availability were kept up to date, nothing else was written.
type FulfilmentProductAnswer struct {
	WriteAnswer
	// SKU is the product's, which its owner finds it by.
	SKU     string                  `json:"sku,omitempty"`
	Items   []FulfilmentProductItem `json:"items,omitempty"`
	Refused string                  `json:"refused,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a FulfilmentProductAnswer) Validate() error {
	if err := fulfilmentAnswer(a.WriteAnswer, a.Refused); err != nil {
		return err
	}
	if len(a.Items) > MaxFulfilmentVariants || (a.Refused == "" && (len(a.Items) == 0 || a.SKU == "")) {
		return errors.New("nilda: a product put into the shop answers its SKU and its items")
	}
	for _, i := range a.Items {
		if err := errors.Join(attributeText("item_ref", i.ItemRef, maxFulfilmentRef, true), attributeText("sku", i.SKU, maxFulfilmentRef, true)); err != nil {
			return err
		}
	}
	return nil
}

// ---- the hand-overs ----------------------------------------------------------------------------------------------

// FulfilmentListRequest is handovers.list: the calling plugin's hand-overs that want something, oldest first.
type FulfilmentListRequest struct {
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// Validate refuses a page outside the bound or a cursor no shop gave.
func (r FulfilmentListRequest) Validate() error {
	if r.Limit < 0 || r.Limit > MaxFulfilmentHandovers {
		return fmt.Errorf("nilda: a handovers.list page is 1 to %d (0 for %d)", MaxFulfilmentHandovers, DefaultFulfilmentHandovers)
	}
	return attributeText("cursor", r.Cursor, maxFulfilmentRef, false)
}

// FulfilmentTask is one hand-over and what it wants: submit or cancel.
type FulfilmentTask struct {
	ID    string `json:"id"`
	Wants string `json:"wants"`
}

// FulfilmentList is a page of handovers.list; Cursor asks the next, "" after the last.
type FulfilmentList struct {
	Handovers []FulfilmentTask `json:"handovers"`
	Cursor    string           `json:"cursor,omitempty"`
}

// Validate refuses a page larger than the bound, or a hand-over that wants nothing.
func (l FulfilmentList) Validate() error {
	if len(l.Handovers) > MaxFulfilmentHandovers {
		return fmt.Errorf("nilda: a handovers.list page carries at most %d", MaxFulfilmentHandovers)
	}
	for _, h := range l.Handovers {
		if err := attributeText("id", h.ID, maxFulfilmentRef, true); err != nil {
			return err
		}
		if h.Wants != FulfilmentWantsSubmit && h.Wants != FulfilmentWantsCancel {
			return fmt.Errorf("nilda: a listed hand-over wants submit or cancel, not %q", h.Wants)
		}
	}
	return attributeText("cursor", l.Cursor, maxFulfilmentRef, false)
}

// FulfilmentGetRequest is handover.get: one of the calling plugin's hand-overs.
type FulfilmentGetRequest struct {
	ID string `json:"id"`
}

// Validate refuses a request that names none.
func (r FulfilmentGetRequest) Validate() error {
	return attributeText("id", r.ID, maxFulfilmentRef, true)
}

// FulfilmentHandover is the lines of one order given to one plugin, for one of its services.
type FulfilmentHandover struct {
	ID string `json:"id"`
	// Service is the one its items were assigned with, "" for none.
	Service string `json:"service,omitempty"`
	// Key is made once, kept before any plugin could read it, and never changes: 32 lower-case hexadecimal characters.
	// Send it as the provider order's own reference and look for it before making one: that is what makes it once.
	Key string `json:"key"`
	// OrderID is the shop's; OrderRef what the owner and the buyer call the order.
	OrderID  string `json:"order_id"`
	OrderRef string `json:"order_ref"`
	Wants    string `json:"wants"`
	// Currency is the lines' UnitValueMinor's.
	Currency string           `json:"currency"`
	Lines    []FulfilmentLine `json:"lines"`
	// To is where the goods go, only while Wants is submit. Send it, never keep it. Email is there only when the owner
	// lets the buyer's address leave for this plugin.
	To *ShipAddress `json:"to,omitempty"`
}

// FulfilmentLine is one line, or the part of one, handed over.
type FulfilmentLine struct {
	LineID   string `json:"line_id"`
	SKU      string `json:"sku"`
	Title    string `json:"title"`
	ItemRef  string `json:"item_ref"`
	Quantity int64  `json:"quantity"`
	// UnitValueMinor is what the buyer paid for one, after discounts and without tax: a customs declaration's value.
	UnitValueMinor int64 `json:"unit_value_minor"`
}

// Validate refuses a hand-over a plugin could not act on, or one that shows an address nobody is to send to.
func (h FulfilmentHandover) Validate() error {
	if err := errors.Join(attributeText("id", h.ID, maxFulfilmentRef, true), attributeText("order_id", h.OrderID, maxFulfilmentRef, true),
		attributeText("order_ref", h.OrderRef, maxFulfilmentRef, true), attributeText("service", h.Service, maxFulfilmentRef, false), validCurrency("the hand-over's currency", h.Currency)); err != nil {
		return err
	}
	if !fulfilmentKey.MatchString(h.Key) {
		return errors.New("nilda: a hand-over's key is 32 lower-case hexadecimal characters")
	}
	switch h.Wants {
	case FulfilmentWantsSubmit:
		if h.To == nil || strings.TrimSpace(h.To.Name) == "" || strings.TrimSpace(h.To.Line1) == "" || !countryCode.MatchString(h.To.Country) {
			return errors.New("nilda: a hand-over to submit says who receives it, their street and their country")
		}
	case FulfilmentWantsCancel, FulfilmentWantsNothing:
		if h.To != nil {
			return errors.New("nilda: a hand-over carries an address only while it is to be submitted")
		}
	default:
		return fmt.Errorf("nilda: a hand-over wants submit, cancel or nothing, not %q", h.Wants)
	}
	if len(h.Lines) == 0 || len(h.Lines) > MaxFulfilmentLines {
		return fmt.Errorf("nilda: a hand-over has 1 to %d lines", MaxFulfilmentLines)
	}
	seen := map[string]bool{}
	for _, l := range h.Lines {
		if err := errors.Join(attributeText("line_id", l.LineID, maxFulfilmentRef, true), attributeText("item_ref", l.ItemRef, maxFulfilmentRef, true)); err != nil {
			return err
		}
		if seen[l.LineID] || l.Quantity < 1 || l.Quantity > MaxFulfilmentQuantity || l.UnitValueMinor < 0 {
			return fmt.Errorf("nilda: the line %s is there twice, or its quantity or value is none a line has", l.LineID)
		}
		seen[l.LineID] = true
	}
	return nil
}

// FulfilmentGetAnswer is one hand-over, or Found false — also for another plugin's.
type FulfilmentGetAnswer struct {
	Found    bool                `json:"found"`
	Handover *FulfilmentHandover `json:"handover,omitempty"`
}

// Validate checks the hand-over.
func (a FulfilmentGetAnswer) Validate() error {
	if a.Found != (a.Handover != nil) {
		return errors.New("nilda: a hand-over that was found is there, and only then")
	}
	if a.Handover != nil {
		return a.Handover.Validate()
	}
	return nil
}

// FulfilmentReportRequest is handover.report: what the provider said of a hand-over at a moment. A report older than one
// the shop has changes nothing.
type FulfilmentReportRequest struct {
	ID    string    `json:"id"`
	State string    `json:"state"`
	At    time.Time `json:"at"`
	// Code is required for refused and attention, and is empty for the others; Reason the provider's own words.
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// ProviderRef is the provider's own name for its order, for the owner to find it by.
	ProviderRef string `json:"provider_ref,omitempty"`
	// Cost is what the provider charges the merchant for the hand-over, in the provider's currency; nil while not known.
	Cost *FulfilmentMoney `json:"cost,omitempty"`
}

var fulfilmentStates = []string{FulfilmentWaiting, FulfilmentAccepted, FulfilmentRefused, FulfilmentCancelled, FulfilmentNotCancelled,
	FulfilmentAttention}

// FulfilmentStates is every state a report may say.
func FulfilmentStates() []string { return slices.Clone(fulfilmentStates) }

var fulfilmentCodes = []string{FulfilmentCodeAddress, FulfilmentCodeUnavailable, FulfilmentCodeDestination, FulfilmentCodePayment,
	FulfilmentCodeUnauthorized, FulfilmentCodeOther}

// FulfilmentCodes is every code a refused or an attention report may give.
func FulfilmentCodes() []string { return slices.Clone(fulfilmentCodes) }

// Validate refuses a report no shop could record.
func (r FulfilmentReportRequest) Validate() error {
	if err := errors.Join(attributeText("id", r.ID, maxFulfilmentRef, true), attributeText("reason", r.Reason, maxFulfilmentText, false),
		attributeText("provider_ref", r.ProviderRef, maxFulfilmentRef, false)); err != nil {
		return err
	}
	needsCode := r.State == FulfilmentRefused || r.State == FulfilmentAttention
	switch {
	case !slices.Contains(fulfilmentStates, r.State):
		return fmt.Errorf("nilda: a report's state is one of %v, not %q", fulfilmentStates, r.State)
	case needsCode != slices.Contains(fulfilmentCodes, r.Code) || (!needsCode && r.Code != ""):
		return fmt.Errorf("nilda: a refused or an attention report says why with one of %v, and no other report does", fulfilmentCodes)
	case r.At.IsZero() || r.At.After(time.Now().Add(5*time.Minute)):
		return errors.New("nilda: a report says when it was so, which is not in the future")
	case r.Cost != nil:
		return r.Cost.Validate()
	}
	return nil
}

// ---- the parcels -------------------------------------------------------------------------------------------------

// FulfilmentParcel is parcel.add: a parcel of a hand-over has left. The shop keeps it as it keeps its own shipments and
// tells the buyer as it does for those.
type FulfilmentParcel struct {
	ID string `json:"id"` // the hand-over's
	// ParcelRef is the provider's own name for the parcel: the same one is never added twice, whatever key it came under.
	ParcelRef      string     `json:"parcel_ref"`
	Carrier        string     `json:"carrier,omitempty"`
	TrackingNumber string     `json:"tracking_number,omitempty"`
	TrackingURL    string     `json:"tracking_url,omitempty"`
	ShippedAt      *time.Time `json:"shipped_at,omitempty"`
	// Reshipment: the provider sends again what it sent before (lost, damaged). It is kept and the buyer is told, and its
	// lines are not counted as sent a second time.
	Reshipment bool                   `json:"reshipment,omitempty"`
	Lines      []FulfilmentParcelLine `json:"lines"`
}

// FulfilmentParcelLine is how much of a line is in the parcel.
type FulfilmentParcelLine struct {
	LineID   string `json:"line_id"`
	Quantity int64  `json:"quantity"`
}

// Validate refuses a parcel of nothing, a line in it twice, and a tracking link that is not a web address: it goes into
// the buyer's mail.
func (p FulfilmentParcel) Validate() error {
	if err := errors.Join(attributeText("id", p.ID, maxFulfilmentRef, true), attributeText("parcel_ref", p.ParcelRef, maxFulfilmentRef, true),
		attributeText("carrier", p.Carrier, maxFulfilmentRef, false), attributeText("tracking_number", p.TrackingNumber, maxFulfilmentRef, false),
		validPayerURL("tracking_url", p.TrackingURL, false)); err != nil {
		return err
	}
	if len(p.Lines) == 0 || len(p.Lines) > MaxFulfilmentLines {
		return fmt.Errorf("nilda: a parcel holds 1 to %d lines", MaxFulfilmentLines)
	}
	seen := map[string]bool{}
	for _, l := range p.Lines {
		if err := attributeText("line_id", l.LineID, maxFulfilmentRef, true); err != nil {
			return err
		}
		if seen[l.LineID] || l.Quantity < 1 || l.Quantity > MaxFulfilmentQuantity {
			return fmt.Errorf("nilda: the line %s is in the parcel twice, or in no quantity a line has", l.LineID)
		}
		seen[l.LineID] = true
	}
	return nil
}

// ---- the event ---------------------------------------------------------------------------------------------------

// FulfilmentRequested is the data of EventFulfilmentRequested: a hand-over of Plugin's is new, or wants something else.
// It carries nothing of the buyer. Every plugin hears it and only Plugin acts; handovers.list says the same.
type FulfilmentRequested struct {
	Plugin     string `json:"plugin"`
	HandoverID string `json:"handover_id"`
	OrderID    string `json:"order_id"`
	Wants      string `json:"wants"`
}

// DecodeFulfilmentRequested decodes an EventFulfilmentRequested delivery, refusing one that is not whole.
func DecodeFulfilmentRequested(data []byte) (FulfilmentRequested, error) {
	var e FulfilmentRequested
	if err := json.Unmarshal(data, &e); err != nil {
		return e, fmt.Errorf("nilda: %s does not decode: %w", EventFulfilmentRequested, err)
	}
	if e.Plugin == "" || e.OrderID == "" || (FulfilmentList{Handovers: []FulfilmentTask{{ID: e.HandoverID, Wants: e.Wants}}}).Validate() != nil {
		return e, fmt.Errorf("nilda: %s names its plugin, its hand-over, its order and what is wanted", EventFulfilmentRequested)
	}
	return e, nil
}

// ---- the shop's side ---------------------------------------------------------------------------------------------

// FulfilmentProvider is the shop. Every write is answered through the shop's one write-command helper
// (WRITE_COMMANDS.md §3), and every method acts only on what is the calling plugin's (CallOf(ctx).Caller).
type FulfilmentProvider interface {
	AssignFulfilmentItem(ctx context.Context, req FulfilmentAssignRequest) (FulfilmentWriteAnswer, error)
	UnassignFulfilmentItem(ctx context.Context, req UndoInput) (FulfilmentWriteAnswer, error)
	PutFulfilmentProduct(ctx context.Context, req FulfilmentProduct) (FulfilmentProductAnswer, error)
	RemoveFulfilmentProduct(ctx context.Context, req UndoInput) (FulfilmentWriteAnswer, error)
	FulfilmentHandovers(ctx context.Context, req FulfilmentListRequest) (FulfilmentList, error)
	FulfilmentHandover(ctx context.Context, req FulfilmentGetRequest) (FulfilmentGetAnswer, error)
	ReportFulfilment(ctx context.Context, req FulfilmentReportRequest) (FulfilmentWriteAnswer, error)
	AddFulfilmentParcel(ctx context.Context, req FulfilmentParcel) (FulfilmentWriteAnswer, error)
	VoidFulfilmentParcel(ctx context.Context, req UndoInput) (FulfilmentWriteAnswer, error)
}

// FulfilmentMethods are the shop's fulfilment methods, each checking the request before the shop sees it and the answer
// before it leaves. Serve finds a FulfilmentProvider by itself.
func FulfilmentMethods(p FulfilmentProvider) []ServiceMethod {
	return []ServiceMethod{
		fulfilmentMethod(FulfilmentItemAssign, FulfilmentAssignRequest.Validate, p.AssignFulfilmentItem),
		fulfilmentMethod(FulfilmentItemUnassign, fulfilmentUndo, p.UnassignFulfilmentItem),
		fulfilmentMethod(FulfilmentProductPut, FulfilmentProduct.Validate, p.PutFulfilmentProduct),
		fulfilmentMethod(FulfilmentProductRemove, fulfilmentUndo, p.RemoveFulfilmentProduct),
		fulfilmentMethod(FulfilmentHandoversList, FulfilmentListRequest.Validate, func(ctx context.Context, req FulfilmentListRequest) (FulfilmentList, error) {
			l, err := p.FulfilmentHandovers(ctx, req)
			if l.Handovers == nil {
				l.Handovers = []FulfilmentTask{} // none is an empty list on the wire, never null
			}
			return l, err
		}),
		fulfilmentMethod(FulfilmentHandoverGet, FulfilmentGetRequest.Validate, p.FulfilmentHandover),
		fulfilmentMethod(FulfilmentHandoverReport, FulfilmentReportRequest.Validate, p.ReportFulfilment),
		fulfilmentMethod(FulfilmentParcelAdd, FulfilmentParcel.Validate, p.AddFulfilmentParcel),
		fulfilmentMethod(FulfilmentParcelVoid, fulfilmentUndo, p.VoidFulfilmentParcel),
	}
}

func fulfilmentMethod[Req any, Ans validator](method string, valid func(Req) error, fn func(context.Context, Req) (Ans, error)) ServiceMethod {
	return Serves(ContractShopFulfilment, method, func(ctx context.Context, req Req) (Ans, error) {
		if err := valid(req); err != nil {
			var none Ans
			return none, err
		}
		return checked(fn(ctx, req))
	})
}

func fulfilmentUndo(r UndoInput) error {
	return attributeText("record_id", r.RecordID, maxFulfilmentRef, true)
}

// ---- a fulfilling plugin's side ----------------------------------------------------------------------------------
//
// A write's key is derived from what the write is FOR ("assign:<item ref>", "parcel:<provider parcel id>"), never random:
// the same call again is answered with the first one's record.

// AssignFulfilmentItem tells the shop that this plugin fulfils an item.
func (s *Services) AssignFulfilmentItem(ctx context.Context, key string, req FulfilmentAssignRequest) (FulfilmentWriteAnswer, error) {
	return fulfilmentWrite[FulfilmentWriteAnswer](ctx, s, FulfilmentItemAssign, key, req, req.Validate())
}

// UnassignFulfilmentItem takes an assignment back.
func (s *Services) UnassignFulfilmentItem(ctx context.Context, key, recordID string) (FulfilmentWriteAnswer, error) {
	req := UndoInput{RecordID: recordID}
	return fulfilmentWrite[FulfilmentWriteAnswer](ctx, s, FulfilmentItemUnassign, key, req, fulfilmentUndo(req))
}

// PutFulfilmentProduct brings a product the provider makes into the shop as a draft, or updates that draft. The key names
// the product and what is sent of it, so a changed product is a new write.
func (s *Services) PutFulfilmentProduct(ctx context.Context, key string, req FulfilmentProduct) (FulfilmentProductAnswer, error) {
	return fulfilmentWrite[FulfilmentProductAnswer](ctx, s, FulfilmentProductPut, key, req, req.Validate())
}

// RemoveFulfilmentProduct takes a draft this plugin made back out of the shop, into the site's recycle bin.
func (s *Services) RemoveFulfilmentProduct(ctx context.Context, key, recordID string) (FulfilmentWriteAnswer, error) {
	req := UndoInput{RecordID: recordID}
	return fulfilmentWrite[FulfilmentWriteAnswer](ctx, s, FulfilmentProductRemove, key, req, fulfilmentUndo(req))
}

// FulfilmentHandovers reads what the shop wants of this plugin. Ask again with Cursor until it is "".
func (s *Services) FulfilmentHandovers(ctx context.Context, req FulfilmentListRequest) (FulfilmentList, error) {
	return fulfilmentCall[FulfilmentList](ctx, s, FulfilmentHandoversList, "", req, req.Validate())
}

// FulfilmentHandover reads one hand-over; read it when about to act on it.
func (s *Services) FulfilmentHandover(ctx context.Context, id string) (FulfilmentGetAnswer, error) {
	req := FulfilmentGetRequest{ID: id}
	return fulfilmentCall[FulfilmentGetAnswer](ctx, s, FulfilmentHandoverGet, "", req, req.Validate())
}

// ReportFulfilment tells the shop what the provider said of a hand-over.
func (s *Services) ReportFulfilment(ctx context.Context, key string, req FulfilmentReportRequest) (FulfilmentWriteAnswer, error) {
	return fulfilmentWrite[FulfilmentWriteAnswer](ctx, s, FulfilmentHandoverReport, key, req, req.Validate())
}

// AddFulfilmentParcel tells the shop that a parcel has left.
func (s *Services) AddFulfilmentParcel(ctx context.Context, key string, req FulfilmentParcel) (FulfilmentWriteAnswer, error) {
	return fulfilmentWrite[FulfilmentWriteAnswer](ctx, s, FulfilmentParcelAdd, key, req, req.Validate())
}

// VoidFulfilmentParcel takes back a parcel that was reported by mistake.
func (s *Services) VoidFulfilmentParcel(ctx context.Context, key, recordID string) (FulfilmentWriteAnswer, error) {
	req := UndoInput{RecordID: recordID}
	return fulfilmentWrite[FulfilmentWriteAnswer](ctx, s, FulfilmentParcelVoid, key, req, fulfilmentUndo(req))
}

func fulfilmentWrite[Ans validator](ctx context.Context, s *Services, method, key string, req any, invalid error) (Ans, error) {
	if strings.TrimSpace(key) == "" {
		var none Ans
		return none, fmt.Errorf("nilda: %s is a write and needs an idempotency key derived from what it is for", method)
	}
	return fulfilmentCall[Ans](ctx, s, method, key, req, invalid)
}

func fulfilmentCall[Ans validator](ctx context.Context, s *Services, method, key string, req any, invalid error) (Ans, error) {
	var none, a Ans
	if invalid != nil {
		return none, invalid
	}
	res, err := s.Call(ctx, ContractShopFulfilment, method, req, ServiceCallOptions{IdempotencyKey: key})
	if err != nil {
		return none, err
	}
	if len(res.Answers) == 0 {
		return none, fmt.Errorf("nilda: no shop answered %s %s", ContractShopFulfilment, method)
	}
	if err := res.Answers[0].Decode(&a); err != nil {
		return none, err
	}
	return checked(a, nil)
}
