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

// THE SHOP'S ISSUED DOCUMENTS (the second half of door D1; SHOP_INVOICES.md). EXPERIMENTAL.
//
// A shop issues three documents: an invoice, a credit note and a corrected invoice. Once issued none ever changes. Two
// kinds of plugin need them as DATA rather than as a PDF: one that sends them as electronic invoices (EN 16931), and one
// that books them (DATEV, BMD, Xero). Neither may work a figure out again, so this contract hands over what the document
// states, line by line, with the VAT category each line has and the reason for it, decided once, by the shop.
//
//	shop.invoices/v1  the shop PROVIDES: invoice.get, invoices.list, invoices.totals, issued.read,
//	                 einvoice_status.set.
//
//   - three events, one per kind, emitted once a document is committed. Their data is a ShopInvoiceEvent: what a
//     subscriber decides with, never a name, an address or a VAT number;
//   - invoice.get: one document whole. invoices.list: whole documents by the day they were issued, a page at a time.
//     issued.read: whole documents after a sequence, the catch-up read;
//   - einvoice_status.set: where the electronic copy of a document stands, kept beside the document as evidence.
//
// AMOUNTS ARE AS THE DOCUMENT STATES THEM: a credit note's are negative, a corrected invoice's are the DIFFERENCE it
// makes, so the sum of an order's documents is what the order was charged in the end.
//
// AN INVOICE FOR A DEPOSIT IS TOLD ONLY WHERE IT IS ASKED FOR (WithDeposits). In the EU the VAT on a payment on account is owed when the money
// comes, so a shop may issue a document then, and its order's invoice takes that off again. A plugin built before v0.98.0 refuses a page with a
// kind it does not know, and one that never asks is told the invoice whole, without what it takes off: right about what was charged, and
// silent about when the VAT of a deposit was owed.
//
// The events are a feed of their own, NOT part of shop.events/v1's events.read: a plugin built on an earlier SDK checks
// every event of that read against the five order events it knows, and a sixth would break its catch-up.

// ContractShopInvoices is the shop's issued documents.
const ContractShopInvoices = "shop.invoices/v1"

// Its methods.
const (
	ShopInvoiceGet        = "invoice.get"
	ShopInvoicesList      = "invoices.list"
	ShopInvoicesTotals    = "invoices.totals"
	ShopInvoicesIssued    = "issued.read"
	ShopInvoiceStatusSet  = "einvoice_status.set"
	EInvoiceStatusRecord  = "invoice.einvoice_status"
	EventEInvoiceStatus   = "ecommerce.invoice.einvoice_status"
	EventInvoiceIssued    = "ecommerce.invoice.issued"
	EventCreditNoteIssued = "ecommerce.credit_note.issued"
	EventInvoiceCorrected = "ecommerce.invoice.corrected"
	// The two events of a deposit's documents (v0.98.0): for a plugin that asks WithDeposits.
	EventDepositInvoiceIssued = "ecommerce.deposit_invoice.issued"
	EventDepositCreditIssued  = "ecommerce.deposit_credit.issued"
)

// ShopInvoiceEventTypes is every event of an order's own documents. A deposit's are ShopDepositEventTypes: apart, so that a plugin that
// subscribes to this list hears no kind it was not written for.
func ShopInvoiceEventTypes() []string {
	return []string{EventInvoiceIssued, EventCreditNoteIssued, EventInvoiceCorrected}
}

// ShopDepositEventTypes is every event of a deposit's documents (v0.98.0).
func ShopDepositEventTypes() []string {
	return []string{EventDepositInvoiceIssued, EventDepositCreditIssued}
}

// A document's kind (ShopInvoice.Kind).
const (
	InvoiceKindInvoice    = "invoice"
	InvoiceKindCreditNote = "credit_note"
	// InvoiceKindCorrection is a corrected invoice: what an edit after the invoice changed, naming the invoice. Its lines
	// and totals are the differences; Corrected holds the invoice as it now stands.
	InvoiceKindCorrection = "correction"
	// InvoiceKindDeposit is an invoice for a payment on account (v0.98.0; Directive 2006/112/EC Art. 65, 220(1)(4)): issued when the money
	// came, for what came, before the goods. The order's invoice takes it off (ShopInvoice.Deposits). Answered only WithDeposits.
	InvoiceKindDeposit = "deposit"
	// InvoiceKindDepositCredit is what went back of a deposit before the order's invoice (v0.98.0): negative, naming the deposit invoice.
	// Answered only WithDeposits.
	InvoiceKindDepositCredit = "deposit_credit"
)

var invoiceEventOfKind = map[string]string{InvoiceKindInvoice: EventInvoiceIssued,
	InvoiceKindCreditNote: EventCreditNoteIssued, InvoiceKindCorrection: EventInvoiceCorrected,
	InvoiceKindDeposit: EventDepositInvoiceIssued, InvoiceKindDepositCredit: EventDepositCreditIssued}

// ShopDepositKind says whether a kind of document is a deposit's: answered only WithDeposits (v0.98.0).
func ShopDepositKind(kind string) bool {
	return kind == InvoiceKindDeposit || kind == InvoiceKindDepositCredit
}

// ShopInvoiceEventOf is the event a document of a kind is announced by, "" for no kind of document.
func ShopInvoiceEventOf(kind string) string { return invoiceEventOfKind[kind] }

// What a line is, for the account it is booked to (ShopInvoiceLine.Kind).
const (
	InvoiceLineGoods    = "goods" // what the shop sells, a download included (Service tells the two apart)
	InvoiceLineShipping = "shipping"
	InvoiceLineFee      = "fee"
	// InvoiceLineGiftCard is a gift card SOLD: a multi-purpose voucher, money owed until it is spent, never turnover.
	InvoiceLineGiftCard = "gift_card"
	InvoiceLineTip      = "tip"
)

var invoiceLineKinds = []string{InvoiceLineGoods, InvoiceLineShipping, InvoiceLineFee, InvoiceLineGiftCard, InvoiceLineTip}

// A line's VAT category (ShopInvoiceLine.TaxCategory), in EN 16931's codes (UNTDID 5305).
const (
	TaxCategoryStandard       = "S"  // VAT is charged, at any rate above zero
	TaxCategoryZero           = "Z"  // VAT is charged at zero
	TaxCategoryExempt         = "E"  // exempt
	TaxCategoryReverseCharge  = "AE" // the buyer accounts for the VAT
	TaxCategoryIntraCommunity = "K"  // goods to a business in another member state (Directive 2006/112/EC Art. 138)
	TaxCategoryExport         = "G"  // goods leaving the EU (Art. 146)
	TaxCategoryOutsideScope   = "O"  // not subject to VAT here
)

// Why a line has its category (ShopInvoiceLine.TaxReason): what a bookkeeper's tax key is chosen by.
const (
	TaxReasonCharged            = "charged"             // S: the shop's own member state's VAT
	TaxReasonChargedDestination = "charged_destination" // S: the buyer's member state's (TaxedIn), the One-Stop Shop's
	TaxReasonZeroRate           = "zero_rate"           // Z
	TaxReasonBuyerExempt        = "buyer_exempt"        // E: the owner made this buyer exempt (Buyer.TaxExemptReason)
	TaxReasonSellerExempt       = "seller_exempt"       // E: the seller charges no VAT (ExemptionNote, a small business)
	TaxReasonIntraCommunity     = "intra_community"     // K
	TaxReasonReverseCharge      = "reverse_charge"      // AE: a service to a business in another member state (Art. 196)
	TaxReasonExport             = "export"              // G
	TaxReasonServiceOutsideEU   = "service_outside_eu"  // O: a service to a customer outside the EU
	TaxReasonMultiPurposeCard   = "multi_purpose_card"  // O: a gift card sold (Directive (EU) 2016/1065)
)

var categoryOfReason = map[string]string{TaxReasonCharged: TaxCategoryStandard, TaxReasonChargedDestination: TaxCategoryStandard,
	TaxReasonZeroRate: TaxCategoryZero, TaxReasonBuyerExempt: TaxCategoryExempt, TaxReasonSellerExempt: TaxCategoryExempt,
	TaxReasonIntraCommunity: TaxCategoryIntraCommunity, TaxReasonReverseCharge: TaxCategoryReverseCharge,
	TaxReasonExport: TaxCategoryExport, TaxReasonServiceOutsideEU: TaxCategoryOutsideScope,
	TaxReasonMultiPurposeCard: TaxCategoryOutsideScope}

// TaxCategoryOf is the category a reason belongs to, "" for no reason of this contract.
func TaxCategoryOf(reason string) string { return categoryOfReason[reason] }

// ShopInvoiceAddress is a party's postal address as the document prints it.
type ShopInvoiceAddress struct {
	Line1    string `json:"line1,omitempty"`
	Line2    string `json:"line2,omitempty"`
	Postcode string `json:"postcode,omitempty"`
	City     string `json:"city,omitempty"`
	State    string `json:"state,omitempty"`
	// Country is ISO 3166-1 alpha-2.
	Country string `json:"country,omitempty"`
}

// ShopInvoiceSeller is the seller as the site's imprint named them when the document was issued.
type ShopInvoiceSeller struct {
	Name          string             `json:"name"`
	LegalForm     string             `json:"legal_form,omitempty"`
	RegisterNo    string             `json:"register_number,omitempty"`
	RegisterCourt string             `json:"register_court,omitempty"`
	VATID         string             `json:"vat_id,omitempty"`
	Email         string             `json:"email,omitempty"`
	Phone         string             `json:"phone,omitempty"`
	Address       ShopInvoiceAddress `json:"address"`
	// PayTo is the account an invoice issued before it was paid asks the money into; nil on every other document.
	PayTo *ShopInvoicePayTo `json:"pay_to,omitempty"`
}

// ShopInvoicePayTo is a bank account and the reference to give.
type ShopInvoicePayTo struct {
	Holder    string `json:"holder"`
	IBAN      string `json:"iban"`
	BIC       string `json:"bic,omitempty"`
	Bank      string `json:"bank,omitempty"`
	Reference string `json:"reference,omitempty"`
}

// ShopInvoiceBuyer is the buyer as the document names them. PERSONAL DATA: a plugin that keeps any of it says so in its
// manifest's processing. After the shop's records period only the country is left.
type ShopInvoiceBuyer struct {
	Name    string             `json:"name,omitempty"`
	Company string             `json:"company,omitempty"`
	Address ShopInvoiceAddress `json:"address"`
	// DeliveryCountry is where the goods went (ISO; "XI" for Northern Ireland, the EU's VAT area for goods).
	DeliveryCountry string `json:"delivery_country,omitempty"`
	// VATID is the number PRINTED on the document: a reverse charge's, or one VIES confirmed.
	VATID string `json:"vat_id,omitempty"`
	// VATIDUnconfirmed is a number the buyer typed that the document does not print, as nothing confirmed it.
	VATIDUnconfirmed string `json:"vat_id_unconfirmed,omitempty"`
	// VATIDMissing: the law of the seller's country asks for the buyer's number on this document, and it does not print one.
	VATIDMissing bool `json:"vat_id_missing,omitempty"`
	// Business: the buyer bought as a business, as far as the shop can tell (a VAT number, a company, e-invoice routing,
	// wholesale terms).
	Business bool   `json:"business"`
	PeppolID string `json:"peppol_id,omitempty"`
	// BuyerReference is what the buyer asked their invoices to carry (EN 16931's BT-10: a German authority's Leitweg-ID).
	// With none of its own it repeats PurchaseOrder, for a plugin written before that field.
	BuyerReference string `json:"buyer_reference,omitempty"`
	// PurchaseOrder is the buyer's own number for this order (v0.98.0, EXPERIMENTAL; EN 16931's BT-13), "" when they gave
	// none, or a shop before it kept one.
	PurchaseOrder      string `json:"purchase_order,omitempty"`
	TaxExemptReason    string `json:"tax_exempt_reason,omitempty"`
	TaxExemptReference string `json:"tax_exempt_reference,omitempty"`
	// CustomerUserID is Core's account id, "" for a guest: a stable key for one customer's account in the books.
	CustomerUserID string `json:"customer_user_id,omitempty"`
	// Email is the order's address, which no document prints: answered by invoice.get and issued.read alone, and only
	// WithContact; "" once the order or the document has forgotten its buyer.
	Email string `json:"email,omitempty"`
}

// ShopInvoiceLine is one line of a document.
type ShopInvoiceLine struct {
	Position int    `json:"position"`
	Kind     string `json:"kind"`
	// Service: supplied as a service (a download, nothing posted) rather than goods. Delivery and fees follow the order.
	Service     bool   `json:"service"`
	Description string `json:"description"`
	SKU         string `json:"sku,omitempty"`
	OrderLineID string `json:"order_line_id,omitempty"`
	// Quantity is 0 on a credit note's line that credits part of a line's money and no whole unit.
	Quantity int64 `json:"quantity"`
	// UnitNetMinor is the unit price without VAT, ROUNDED; NetMinor is exact: never multiply the first to get the second.
	UnitNetMinor int64 `json:"unit_net_minor"`
	NetMinor     int64 `json:"net_minor"`
	TaxMinor     int64 `json:"tax_minor"`
	GrossMinor   int64 `json:"gross_minor"`
	// RateBps is the VAT rate in hundredths of a percent: 1900 is 19 %.
	RateBps     int    `json:"rate_bps"`
	TaxCategory string `json:"tax_category"`
	TaxReason   string `json:"tax_reason"`
	// WasQuantity to NowNetMinor: a correction's line as the invoice stood and as it is now. Zero on other documents.
	WasQuantity int64 `json:"was_quantity,omitempty"`
	WasNetMinor int64 `json:"was_net_minor,omitempty"`
	NowQuantity int64 `json:"now_quantity,omitempty"`
	NowNetMinor int64 `json:"now_net_minor,omitempty"`
}

// ShopInvoiceTax is a document's VAT of one category, reason and rate: the sum of its lines'.
type ShopInvoiceTax struct {
	TaxCategory string `json:"tax_category"`
	TaxReason   string `json:"tax_reason"`
	RateBps     int    `json:"rate_bps"`
	NetMinor    int64  `json:"net_minor"`
	TaxMinor    int64  `json:"tax_minor"`
}

// ShopInvoiceNationalVAT is a document's VAT in the seller's national currency (Art. 230), when its own is another.
type ShopInvoiceNationalVAT struct {
	Currency string `json:"currency"`
	// Rate is units of Currency per 1 of the document's currency, a decimal; RateDay its day; Source "ecb" or "own".
	Rate     string `json:"rate"`
	RateDay  string `json:"rate_day"`
	Source   string `json:"source"`
	TaxMinor int64  `json:"tax_minor"`
}

// ShopInvoiceAmends names the invoice a credit note or a correction is about.
type ShopInvoiceAmends struct {
	InvoiceID string `json:"invoice_id"`
	Number    string `json:"number"`
	IssueDate string `json:"issue_date"`
}

// ShopInvoiceDeposit is a deposit invoice as the order's invoice takes it off (v0.98.0): what was left of it then, its credit notes off
// already.
type ShopInvoiceDeposit struct {
	InvoiceID string `json:"invoice_id"`
	Number    string `json:"number"`
	IssueDate string `json:"issue_date"`
	// CreditNotes are the numbers of its credit notes (InvoiceKindDepositCredit).
	CreditNotes []string `json:"credit_notes,omitempty"`
	NetMinor    int64    `json:"net_minor"`
	TaxMinor    int64    `json:"tax_minor"`
	TotalMinor  int64    `json:"total_minor"`
	// TaxTotals is its VAT per category, reason and rate, as ShopInvoice.TaxTotals.
	TaxTotals []ShopInvoiceTax `json:"tax_totals"`
	// NationalTaxMinor is its VAT in the seller's national currency, at the rate of its own day, 0 where the invoice states none
	// (ShopInvoice.VATNational).
	NationalTaxMinor int64 `json:"national_tax_minor,omitempty"`
}

// ShopInvoiceCorrected is an invoice as it stands once its correction is issued.
type ShopInvoiceCorrected struct {
	NetMinor   int64             `json:"net_minor"`
	TaxMinor   int64             `json:"tax_minor"`
	TotalMinor int64             `json:"total_minor"`
	Lines      []ShopInvoiceLine `json:"lines"`
}

// A payment's kind (ShopInvoicePayment.Kind).
const (
	InvoicePaymentIn     = "payment"
	InvoicePaymentRefund = "refund"
)

// ShopInvoicePayment is money of the document's ORDER that moved, as the shop's ledger has it when it is asked — not
// part of the document. An order paid with a gift card and a card has two.
type ShopInvoicePayment struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Method is what the money moved through: a gateway ("stripe"), "gift_card", "store_credit", "bank_transfer", ….
	Method      string    `json:"method"`
	AmountMinor int64     `json:"amount_minor"` // never negative; Kind says which way
	Currency    string    `json:"currency"`
	At          time.Time `json:"at"`
	Reference   string    `json:"reference,omitempty"`
}

// Where a document's electronic copy stands (EInvoiceStatus.State).
const (
	EInvoicePending   = "pending"   // about to be sent: claimed by the plugin that sends it
	EInvoiceSent      = "sent"      // the access point took it
	EInvoiceDelivered = "delivered" // the receiver's side has it
	EInvoiceAccepted  = "accepted"  // the buyer accepted it
	EInvoiceRejected  = "rejected"  // the network or the buyer refused it
	EInvoiceFailed    = "failed"    // it did not leave
	EInvoiceExported  = "exported"  // handed out as a file: nobody can say it was delivered
	EInvoiceCancelled = "cancelled" // the plugin gave its claim up: nothing left
)

// einvoiceNext is every state that may follow a state; "" is a document nothing was said of.
var einvoiceNext = map[string][]string{
	"":                {EInvoicePending, EInvoiceExported, EInvoiceFailed},
	EInvoicePending:   {EInvoiceSent, EInvoiceDelivered, EInvoiceAccepted, EInvoiceRejected, EInvoiceFailed, EInvoiceCancelled},
	EInvoiceSent:      {EInvoiceDelivered, EInvoiceAccepted, EInvoiceRejected, EInvoiceFailed},
	EInvoiceDelivered: {EInvoiceAccepted, EInvoiceRejected},
	EInvoiceAccepted:  {},
	EInvoiceRejected:  {EInvoicePending, EInvoiceExported},
	EInvoiceFailed:    {EInvoicePending, EInvoiceExported},
	EInvoiceExported:  {EInvoicePending, EInvoiceExported},
	EInvoiceCancelled: {EInvoicePending, EInvoiceExported},
}

// EInvoiceStates returns every state.
func EInvoiceStates() []string {
	return []string{EInvoicePending, EInvoiceSent, EInvoiceDelivered, EInvoiceAccepted, EInvoiceRejected, EInvoiceFailed,
		EInvoiceExported, EInvoiceCancelled}
}

// EInvoiceMayFollow says whether state may follow the document's latest one ("" for none): what the shop holds a write
// to. A document sent, delivered or accepted never goes back to pending: it is sent ONCE.
func EInvoiceMayFollow(latest, state string) bool {
	return slices.Contains(einvoiceNext[latest], state)
}

// EInvoiceStatus is where a document's electronic copy stands.
type EInvoiceStatus struct {
	State string `json:"state"`
	// Network is what it went through ("peppol", "file"); Format what it is ("peppol_bis_3", "xrechnung_ubl").
	Network string `json:"network,omitempty"`
	Format  string `json:"format,omitempty"`
	// MessageID is the access point's id of the sending; NetworkID the network's own proof.
	MessageID string    `json:"message_id,omitempty"`
	NetworkID string    `json:"network_id,omitempty"`
	At        time.Time `json:"at"`
	// Reason is why it was rejected or failed, for the owner to read.
	Reason         string `json:"reason,omitempty"`
	DocumentSHA256 string `json:"document_sha256,omitempty"`
	// WrittenBy is the plugin that said so: the shop's word, never the writer's.
	WrittenBy string `json:"written_by,omitempty"`
}

// ShopInvoice is one issued document, as it was issued.
type ShopInvoice struct {
	// IssuedBy is set on the shop's ENTRY of a marketplace's document, which is no invoice of the shop's: the marketplace
	// ("amazon", "ebay") issues that sale's invoices for the merchant, and the shop keeps the sale's figures for the books
	// and the tax reports (SHOP_INVOICES.md §7). Only a request with with_marketplace_entries is answered one. NEVER SEND
	// IT TO ANYBODY AS AN INVOICE. MarketplaceOrderID is the marketplace's own number of that order, "" elsewhere.
	IssuedBy           string `json:"issued_by,omitempty"`
	MarketplaceOrderID string `json:"marketplace_order_id,omitempty"`
	// Sequence rises with every document the shop issues, in the order they were committed; it may skip a number.
	Sequence  int64  `json:"sequence"`
	InvoiceID string `json:"invoice_id"`
	Kind      string `json:"kind"`
	Number    string `json:"number"`
	// IssueDate is the day the document prints (YYYY-MM-DD, the shop's own day); IssuedAt the moment.
	IssueDate string    `json:"issue_date"`
	IssuedAt  time.Time `json:"issued_at"`
	// SupplyDate is when the sale was made or delivered (Art. 226(7)); DueDate when an unpaid invoice is due.
	// It is what the document said when it was issued and never changes, as Seller.PayTo is: AskedMinor says whether anything is asked for
	// now.
	SupplyDate string `json:"supply_date"`
	DueDate    string `json:"due_date,omitempty"`
	OrderID    string `json:"order_id"`
	OrderRef   string `json:"order_ref"`
	Currency   string `json:"currency"`
	NetMinor   int64  `json:"net_minor"`
	TaxMinor   int64  `json:"tax_minor"`
	TotalMinor int64  `json:"total_minor"`
	// PricesIncludeTax: the shop's prices held the VAT, so a line's net was worked out from its gross.
	PricesIncludeTax bool `json:"prices_include_tax"`
	ReverseCharged   bool `json:"reverse_charged"`
	// TaxedIn is the member state whose VAT was charged when it was the buyer's, "" for the shop's own.
	TaxedIn string `json:"taxed_in,omitempty"`
	// ExemptionNote is the seller's own words for why it charges no VAT.
	ExemptionNote string                  `json:"exemption_note,omitempty"`
	Seller        ShopInvoiceSeller       `json:"seller"`
	Buyer         ShopInvoiceBuyer        `json:"buyer"`
	Lines         []ShopInvoiceLine       `json:"lines"`
	TaxTotals     []ShopInvoiceTax        `json:"tax_totals"`
	VATNational   *ShopInvoiceNationalVAT `json:"vat_national,omitempty"`
	// Amends is the invoice a credit note or a correction is about; BasisNumber the correction before this one whose
	// figures it starts from, "" when that is the invoice itself.
	Amends      *ShopInvoiceAmends    `json:"amends,omitempty"`
	BasisNumber string                `json:"basis_number,omitempty"`
	Corrected   *ShopInvoiceCorrected `json:"corrected,omitempty"`
	// Deposits are the deposit invoices this invoice takes off (v0.98.0), answered only WithDeposits. Lines, TaxTotals and the totals are the
	// WHOLE sale's: the VAT this document makes owed is TaxDue, and what is left to pay is said by PrepaidMinor and AskedMinor as ever,
	// a deposit counted in the first. They may come to more than the document charges, where goods were called off and their deposit was not
	// given back yet: TaxDue is then below zero, and the credit is owed to the buyer.
	Deposits []ShopInvoiceDeposit `json:"deposits,omitempty"`
	// RefundID is the refund (ShopInvoicePayment.ID) a credit note records, a deposit's too, "" when it records none: a payment that is said
	// since never to have arrived has no refund.
	RefundID string `json:"refund_id,omitempty"`
	// PaymentID is the payment (ShopInvoicePayment.ID) a deposit's invoice is for, and its credit note's (v0.98.0); "" on every other document.
	PaymentID string `json:"payment_id,omitempty"`
	// PaymentMethod is the order's. PrepaidMinor is what of the total was settled when the document was issued, in the total's own sign:
	// on an invoice the money that was in and what a gift card or store credit was held for, on a credit note what had been given
	// back already, a released gift card included. TotalMinor less it is what the document asks for; PaidAtIssue says that is
	// nothing. What the shop waived is in it too: Payments is the money received, never this. A correction states a difference,
	// whose money moves apart: 0 and false.
	//
	// AskedMinor is what the shop asks the buyer for on this document NOW, when it is read: on an invoice at most TotalMinor less
	// PrepaidMinor, on a correction at most what it adds, 0 on one that takes off and on a credit note. 0 once it was paid, while the
	// payment service holds the money and the shop takes it itself, once its order is over, for goods that came back unpaid, and once all
	// its money went back with nothing at the buyer's. An invoice and its corrections together ask for what the buyer owes on the order,
	// and for less only where a payment PrepaidMinor counts is said since never to have arrived: PrepaidMinor does not change.
	PaymentMethod string               `json:"payment_method,omitempty"`
	PaidAtIssue   bool                 `json:"paid_at_issue"`
	PrepaidMinor  int64                `json:"prepaid_minor"`
	AskedMinor    int64                `json:"asked_minor"`
	Payments      []ShopInvoicePayment `json:"payments"`
	// KeepUntil is the last day the law asks the shop to keep the document (YYYY-MM-DD), as the owner's period says.
	KeepUntil string `json:"keep_until"`
	// EInvoice is where its electronic copy stands, nil when nothing was said of one.
	EInvoice *EInvoiceStatus `json:"einvoice,omitempty"`
}

var (
	invoiceDayRe    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	invoiceSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
	invoiceCodeRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	invoiceCountry  = regexp.MustCompile(`^[A-Z]{2}$`)
)

func invoiceDay(what, v string, required bool) error {
	if v == "" && !required {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, v); err != nil || !invoiceDayRe.MatchString(v) {
		return fmt.Errorf("nilda: %s is a day, YYYY-MM-DD, not %q", what, v)
	}
	return nil
}

// Validate refuses a document that does not add up: its lines, its VAT per rate and its totals are one set of figures.
func (d ShopInvoice) Validate() error {
	switch {
	case d.Sequence <= 0:
		return errors.New("nilda: an issued document has its sequence")
	case invoiceEventOfKind[d.Kind] == "":
		return fmt.Errorf("nilda: %q is not a kind of document", d.Kind)
	case strings.TrimSpace(d.InvoiceID) == "" || strings.TrimSpace(d.Number) == "" || strings.TrimSpace(d.OrderID) == "":
		return errors.New("nilda: an issued document has its id, its number and its order")
	case d.IssuedAt.IsZero():
		return fmt.Errorf("nilda: document %s says when it was issued", d.Number)
	case (d.Kind == InvoiceKindInvoice || d.Kind == InvoiceKindDeposit) != (d.Amends == nil):
		return fmt.Errorf("nilda: document %s: a credit note and a correction name the invoice they amend, an invoice none", d.Number)
	case d.PaymentID != "" && !ShopDepositKind(d.Kind):
		return fmt.Errorf("nilda: document %s: only a deposit's documents name the payment they are for", d.Number)
	case d.IssuedBy == "" && d.MarketplaceOrderID != "", d.IssuedBy != "" && ShopDepositKind(d.Kind):
		return fmt.Errorf("nilda: document %s: a marketplace's entry says who issues it and is no deposit's; only it names a marketplace's order", d.Number)
	case len(d.Deposits) > 0 && d.Kind != InvoiceKindInvoice:
		return fmt.Errorf("nilda: document %s: only an order's invoice takes a deposit off", d.Number)
	case d.Kind == InvoiceKindDeposit && d.TotalMinor <= 0 || d.Kind == InvoiceKindDepositCredit && d.TotalMinor >= 0:
		return fmt.Errorf("nilda: document %s: a deposit's invoice is of money that came, its credit note of money that went back", d.Number)
	case (d.Kind == InvoiceKindCorrection) != (d.Corrected != nil):
		return fmt.Errorf("nilda: document %s: a correction says how the invoice now stands, and only a correction", d.Number)
	}
	if err := validCurrency("the document's currency", d.Currency); err != nil {
		return err
	}
	for _, day := range []struct {
		what, v  string
		required bool
	}{{"issue_date", d.IssueDate, true}, {"supply_date", d.SupplyDate, true}, {"due_date", d.DueDate, false}, {"keep_until", d.KeepUntil, true}} {
		if err := invoiceDay(d.Number+"'s "+day.what, day.v, day.required); err != nil {
			return err
		}
	}
	settles := d.Kind != InvoiceKindCorrection
	if d.PrepaidMinor < min(0, d.TotalMinor) || d.PrepaidMinor > max(0, d.TotalMinor) || (!settles && d.PrepaidMinor != 0) ||
		d.PaidAtIssue != (settles && d.PrepaidMinor == d.TotalMinor) {
		return fmt.Errorf("nilda: document %s totals %d and says %d of it was settled when it was issued (paid_at_issue %v)", d.Number, d.TotalMinor, d.PrepaidMinor, d.PaidAtIssue)
	}
	if d.AskedMinor < 0 || (d.AskedMinor > 0 && (d.Kind == InvoiceKindCreditNote || d.AskedMinor > d.TotalMinor-d.PrepaidMinor)) {
		return fmt.Errorf("nilda: document %s asks for %d now, and %d of its %d was settled when it was issued", d.Number, d.AskedMinor, d.PrepaidMinor, d.TotalMinor)
	}
	if d.TotalMinor != d.NetMinor+d.TaxMinor {
		return fmt.Errorf("nilda: document %s totals %d where its net and VAT come to %d", d.Number, d.TotalMinor, d.NetMinor+d.TaxMinor)
	}
	if err := invoiceLinesAddUp(d.Number, d.Lines, d.NetMinor, d.TaxMinor); err != nil {
		return err
	}
	if !slices.Equal(SumInvoiceTax(d.Lines), d.TaxTotals) {
		return fmt.Errorf("nilda: document %s's tax_totals are not its lines' (SumInvoiceTax)", d.Number)
	}
	if c := d.Corrected; c != nil {
		if c.TotalMinor != c.NetMinor+c.TaxMinor {
			return fmt.Errorf("nilda: document %s's corrected totals do not add up", d.Number)
		}
		if err := invoiceLinesAddUp(d.Number+" (corrected)", c.Lines, c.NetMinor, c.TaxMinor); err != nil {
			return err
		}
	}
	for _, off := range d.Deposits { // together they may be more than it charges: units called off, and their deposit not given back yet
		if err := off.validate(d.Number); err != nil {
			return err
		}
	}
	for _, p := range d.Payments {
		if p.AmountMinor < 0 || (p.Kind != InvoicePaymentIn && p.Kind != InvoicePaymentRefund) {
			return fmt.Errorf("nilda: document %s has a payment that is neither money in nor a refund", d.Number)
		}
	}
	if d.EInvoice != nil {
		return d.EInvoice.Validate()
	}
	return nil
}

func (o ShopInvoiceDeposit) validate(of string) error {
	if strings.TrimSpace(o.InvoiceID) == "" || strings.TrimSpace(o.Number) == "" || o.TotalMinor <= 0 || o.TotalMinor != o.NetMinor+o.TaxMinor {
		return fmt.Errorf("nilda: document %s takes off a deposit invoice that is not named, or does not add up: %+v", of, o)
	}
	var net, tax int64
	for _, t := range o.TaxTotals {
		if categoryOfReason[t.TaxReason] == "" || categoryOfReason[t.TaxReason] != t.TaxCategory {
			return fmt.Errorf("nilda: document %s's deposit %s: tax reason %q is not one of category %q", of, o.Number, t.TaxReason, t.TaxCategory)
		}
		net, tax = net+t.NetMinor, tax+t.TaxMinor
	}
	if net != o.NetMinor || tax != o.TaxMinor {
		return fmt.Errorf("nilda: document %s's deposit %s says net %d and VAT %d, and its tax_totals %d and %d", of, o.Number, o.NetMinor, o.TaxMinor, net, tax)
	}
	return invoiceDay(of+"'s deposit's issue_date", o.IssueDate, true)
}

// TaxDue is what a document itself makes owed, per category, reason and rate (v0.98.0): its TaxTotals, less those of the deposit invoices it
// takes off; below zero where they come to more. Added up over every document read WithDeposits, each part of a sale is there once, in the period it was owed in.
func (d ShopInvoice) TaxDue() []ShopInvoiceTax {
	out := slices.Clone(d.TaxTotals)
	for _, off := range d.Deposits {
		for _, t := range off.TaxTotals {
			i := slices.IndexFunc(out, func(o ShopInvoiceTax) bool {
				return o.TaxCategory == t.TaxCategory && o.TaxReason == t.TaxReason && o.RateBps == t.RateBps
			})
			if i < 0 {
				out = append(out, ShopInvoiceTax{TaxCategory: t.TaxCategory, TaxReason: t.TaxReason, RateBps: t.RateBps})
				i = len(out) - 1
			}
			out[i].NetMinor -= t.NetMinor
			out[i].TaxMinor -= t.TaxMinor
		}
	}
	return out
}

// unaskedDeposit refuses a document that says something of a deposit to a reader that did not ask.
func (d ShopInvoice) unaskedDeposit(asked bool) error {
	if !asked && (ShopDepositKind(d.Kind) || len(d.Deposits) > 0) {
		return fmt.Errorf("nilda: document %s says something of a deposit, which is answered only when with_deposits asks for it", d.Number)
	}
	return nil
}

// unaskedEntry refuses the shop's entry of a marketplace's document to a reader that did not ask: one written before it
// would take it for an invoice of the shop's, and might send it to the buyer.
func (d ShopInvoice) unaskedEntry(asked bool) error {
	if !asked && d.IssuedBy != "" {
		return fmt.Errorf("nilda: document %s is the shop's entry of a marketplace's document, answered only when with_marketplace_entries asks for it", d.Number)
	}
	return nil
}

func invoiceLinesAddUp(number string, lines []ShopInvoiceLine, wantNet, wantTax int64) error {
	var net, tax int64
	for _, l := range lines {
		switch {
		case !slices.Contains(invoiceLineKinds, l.Kind):
			return fmt.Errorf("nilda: document %s line %d: %q is not a kind of line", number, l.Position, l.Kind)
		case categoryOfReason[l.TaxReason] == "" || categoryOfReason[l.TaxReason] != l.TaxCategory:
			return fmt.Errorf("nilda: document %s line %d: tax reason %q is not one of category %q", number, l.Position, l.TaxReason, l.TaxCategory)
		case l.GrossMinor != l.NetMinor+l.TaxMinor:
			return fmt.Errorf("nilda: document %s line %d: its gross is not its net and VAT", number, l.Position)
		case l.RateBps < 0, l.TaxCategory != TaxCategoryStandard && (l.TaxMinor != 0 || l.RateBps != 0):
			return fmt.Errorf("nilda: document %s line %d: a line of category %s carries no VAT", number, l.Position, l.TaxCategory)
		}
		net += l.NetMinor
		tax += l.TaxMinor
	}
	if net != wantNet || tax != wantTax {
		return fmt.Errorf("nilda: document %s says net %d and VAT %d, and its lines %d and %d", number, wantNet, wantTax, net, tax)
	}
	return nil
}

// SumInvoiceTax is lines' VAT per category, reason and rate, in the order the lines first name each: the one rule for
// ShopInvoice.TaxTotals.
func SumInvoiceTax(lines []ShopInvoiceLine) []ShopInvoiceTax {
	out := []ShopInvoiceTax{}
	for _, l := range lines {
		i := slices.IndexFunc(out, func(t ShopInvoiceTax) bool {
			return t.TaxCategory == l.TaxCategory && t.TaxReason == l.TaxReason && t.RateBps == l.RateBps
		})
		if i < 0 {
			out = append(out, ShopInvoiceTax{TaxCategory: l.TaxCategory, TaxReason: l.TaxReason, RateBps: l.RateBps})
			i = len(out) - 1
		}
		out[i].NetMinor += l.NetMinor
		out[i].TaxMinor += l.TaxMinor
	}
	return out
}

// Validate refuses a status that says nothing readable.
func (s EInvoiceStatus) Validate() error {
	if !slices.Contains(EInvoiceStates(), s.State) {
		return fmt.Errorf("nilda: an e-invoice's state is not %q", s.State)
	}
	for what, v := range map[string]string{"network": s.Network, "format": s.Format} {
		if v != "" && !invoiceCodeRe.MatchString(v) {
			return fmt.Errorf("nilda: an e-invoice's %s is a short code in lower case, not %q", what, v)
		}
	}
	if err := attributeText("message_id", s.MessageID, maxEInvoiceID, false); err != nil {
		return err
	}
	if err := attributeText("network_id", s.NetworkID, maxEInvoiceID, false); err != nil {
		return err
	}
	switch {
	case s.At.IsZero():
		return errors.New("nilda: an e-invoice's status says when")
	case utf8.RuneCountInString(s.Reason) > MaxEInvoiceReason || !plainLine(s.Reason):
		return fmt.Errorf("nilda: an e-invoice's reason is one plain line of at most %d characters", MaxEInvoiceReason)
	case (s.State == EInvoiceRejected || s.State == EInvoiceFailed) && strings.TrimSpace(s.Reason) == "":
		return fmt.Errorf("nilda: an e-invoice that %s says why", s.State)
	case s.DocumentSHA256 != "" && !invoiceSHA256Re.MatchString(s.DocumentSHA256):
		return errors.New("nilda: document_sha256 is 64 lower-case hexadecimal digits")
	}
	return nil
}

// ---- the events ----------------------------------------------------------------------------------------------

// ShopInvoiceEvent is the data of every document event: enough to decide whether to read the document, and nobody's name.
type ShopInvoiceEvent struct {
	EventID   string    `json:"event_id"`
	Sequence  int64     `json:"sequence"` // the document's (ShopInvoice.Sequence)
	Type      string    `json:"type"`
	InvoiceID string    `json:"invoice_id"`
	Kind      string    `json:"kind"`
	Number    string    `json:"number"`
	IssueDate string    `json:"issue_date"`
	IssuedAt  time.Time `json:"issued_at"`
	OrderID   string    `json:"order_id"`
	OrderRef  string    `json:"order_ref"`
	Currency  string    `json:"currency"`
	NetMinor  int64     `json:"net_minor"`
	TaxMinor  int64     `json:"tax_minor"`
	// TotalMinor is negative on a credit note, and may be on a correction.
	TotalMinor     int64  `json:"total_minor"`
	SellerCountry  string `json:"seller_country"`
	BuyerCountry   string `json:"buyer_country"`
	BuyerBusiness  bool   `json:"buyer_business"`
	ReverseCharged bool   `json:"reverse_charged"`
	// AmendsInvoiceID is the invoice a credit note or a correction is about.
	AmendsInvoiceID string `json:"amends_invoice_id,omitempty"`
}

// ShopInvoiceEventFor is a document's event, under the shop's id for it. NEVER OF A MARKETPLACE'S ENTRY (IssuedBy): an
// event cannot say it is one, and the shop announces none.
func ShopInvoiceEventFor(d ShopInvoice, eventID string) ShopInvoiceEvent {
	e := ShopInvoiceEvent{EventID: eventID, Sequence: d.Sequence, Type: ShopInvoiceEventOf(d.Kind), InvoiceID: d.InvoiceID,
		Kind: d.Kind, Number: d.Number, IssueDate: d.IssueDate, IssuedAt: d.IssuedAt, OrderID: d.OrderID, OrderRef: d.OrderRef,
		Currency: d.Currency, NetMinor: d.NetMinor, TaxMinor: d.TaxMinor, TotalMinor: d.TotalMinor,
		SellerCountry: d.Seller.Address.Country, BuyerCountry: d.Buyer.Address.Country, BuyerBusiness: d.Buyer.Business,
		ReverseCharged: d.ReverseCharged}
	if d.Amends != nil {
		e.AmendsInvoiceID = d.Amends.InvoiceID
	}
	return e
}

// Validate refuses an event that is not whole.
func (e ShopInvoiceEvent) Validate() error {
	switch {
	case strings.TrimSpace(e.EventID) == "" || len(e.EventID) > 64 || e.Sequence <= 0:
		return errors.New("nilda: a document event has its event_id and its sequence")
	case e.Type == "" || e.Type != ShopInvoiceEventOf(e.Kind):
		return fmt.Errorf("nilda: a document of kind %q is not announced by %q", e.Kind, e.Type)
	case strings.TrimSpace(e.InvoiceID) == "" || strings.TrimSpace(e.Number) == "" || strings.TrimSpace(e.OrderID) == "" || e.IssuedAt.IsZero():
		return errors.New("nilda: a document event names its document, its order and when it was issued")
	case e.TotalMinor != e.NetMinor+e.TaxMinor:
		return fmt.Errorf("nilda: document %s's event does not add up", e.Number)
	case (e.Kind == InvoiceKindInvoice || e.Kind == InvoiceKindDeposit) != (e.AmendsInvoiceID == ""):
		return fmt.Errorf("nilda: document %s's event: a credit note and a correction name their invoice, an invoice none", e.Number)
	}
	for _, c := range []string{e.SellerCountry, e.BuyerCountry} {
		if c != "" && !invoiceCountry.MatchString(c) {
			return fmt.Errorf("nilda: document %s's event: %q is not a country's code", e.Number, c)
		}
	}
	if err := invoiceDay("the document's issue_date", e.IssueDate, true); err != nil {
		return err
	}
	return validCurrency("the document's currency", e.Currency)
}

// DecodeShopInvoiceEvent is a subscriber's HandleEvent data as a document event, checked: refused when it is not one, or
// not the event it was delivered as.
func DecodeShopInvoiceEvent(eventType string, data []byte) (ShopInvoiceEvent, error) {
	var e ShopInvoiceEvent
	if err := json.Unmarshal(data, &e); err != nil {
		return ShopInvoiceEvent{}, fmt.Errorf("nilda: %s does not decode as a document event: %w", eventType, err)
	}
	if e.Type != eventType {
		return ShopInvoiceEvent{}, fmt.Errorf("nilda: an event delivered as %q says it is %q", eventType, e.Type)
	}
	return e, e.Validate()
}

// ---- the reads -----------------------------------------------------------------------------------------------

// The contract's bounds.
const (
	MaxShopInvoicesPage     = 50  // documents a page may ask for
	DefaultShopInvoicesPage = 25  // the page a request naming none gets
	MaxEInvoiceReason       = 500 // characters of a status's reason
	maxEInvoiceID           = 200
	maxInvoiceCursor        = 200
)

// ShopInvoiceRequest asks for one document, by its id or its number.
type ShopInvoiceRequest struct {
	InvoiceID string `json:"invoice_id,omitempty"`
	Number    string `json:"number,omitempty"`
	// WithContact asks for the buyer's email too (Buyer.Email). Ask only when it is needed to reach them.
	WithContact bool `json:"with_contact,omitempty"`
	// WithDeposits asks for a deposit's documents, and for what the invoice takes off for them (v0.98.0). A shop before it answers neither.
	WithDeposits bool `json:"with_deposits,omitempty"`
	// WithMarketplaceEntries asks for the shop's entries of marketplace documents too (ShopInvoice.IssuedBy).
	WithMarketplaceEntries bool `json:"with_marketplace_entries,omitempty"`
}

// Validate refuses a request that names no document, or names it twice.
func (r ShopInvoiceRequest) Validate() error {
	if (r.InvoiceID == "") == (r.Number == "") {
		return errors.New("nilda: invoice.get names a document by its invoice_id or by its number")
	}
	return attributeText("the document", r.InvoiceID+r.Number, 64, true)
}

// ShopInvoiceAnswer is the document; Found false for none.
type ShopInvoiceAnswer struct {
	Found   bool         `json:"found"`
	Invoice *ShopInvoice `json:"invoice,omitempty"`
}

// ValidateFor checks an answer against its request.
func (a ShopInvoiceAnswer) ValidateFor(r ShopInvoiceRequest) error {
	if a.Found != (a.Invoice != nil) {
		return errors.New("nilda: invoice.get carries the document exactly when it found one")
	}
	if a.Invoice == nil {
		return nil
	}
	if (r.InvoiceID != "" && a.Invoice.InvoiceID != r.InvoiceID) || (r.Number != "" && !strings.EqualFold(a.Invoice.Number, r.Number)) {
		return errors.New("nilda: invoice.get answered another document")
	}
	if a.Invoice.Buyer.Email != "" && !r.WithContact {
		return errors.New("nilda: invoice.get answers the buyer's email only when it is asked for")
	}
	if err := errors.Join(a.Invoice.unaskedDeposit(r.WithDeposits), a.Invoice.unaskedEntry(r.WithMarketplaceEntries)); err != nil {
		return err
	}
	return a.Invoice.Validate()
}

// ShopInvoicesRequest asks for the documents issued from one day to another, both included, in the order they were issued.
type ShopInvoicesRequest struct {
	IssuedFrom string `json:"issued_from"`
	IssuedTo   string `json:"issued_to"`
	// Kinds keeps only these kinds; none is every kind. OnlyBusiness keeps only business buyers'. A shop built before v0.98.0 REFUSES a request
	// that names a deposit's kind: leave Kinds empty and keep the ones you want, to ask any shop.
	Kinds        []string `json:"kinds,omitempty"`
	OnlyBusiness bool     `json:"only_business,omitempty"`
	// WithDeposits asks for the deposits' documents too, and for what the invoices take off for them (v0.98.0).
	WithDeposits bool `json:"with_deposits,omitempty"`
	// After is the last page's Next, "" for the first page.
	After string `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

func invoicesLimit(n int) int {
	if n == 0 {
		return DefaultShopInvoicesPage
	}
	return n
}

// Validate refuses a request outside the bounds.
func (r ShopInvoicesRequest) Validate() error {
	if err := invoiceDay("issued_from", r.IssuedFrom, true); err != nil {
		return err
	}
	if err := invoiceDay("issued_to", r.IssuedTo, true); err != nil {
		return err
	}
	for _, k := range r.Kinds {
		if invoiceEventOfKind[k] == "" {
			return fmt.Errorf("nilda: %q is not a kind of document", k)
		}
		if ShopDepositKind(k) && !r.WithDeposits {
			return fmt.Errorf("nilda: documents of kind %q are answered only when with_deposits asks for them", k)
		}
	}
	if r.IssuedTo < r.IssuedFrom || r.Limit < 0 || r.Limit > MaxShopInvoicesPage {
		return fmt.Errorf("nilda: invoices.list asks for days in order and at most %d documents a page", MaxShopInvoicesPage)
	}
	return attributeText("after", r.After, maxInvoiceCursor, false)
}

// ShopInvoicesAnswer is one page. A page may be shorter than its limit: go on until Next is "".
type ShopInvoicesAnswer struct {
	Invoices []ShopInvoice `json:"invoices"`
	Next     string        `json:"next,omitempty"`
}

// ValidateFor checks a page against its request.
func (a ShopInvoicesAnswer) ValidateFor(r ShopInvoicesRequest) error {
	if len(a.Invoices) > invoicesLimit(r.Limit) || (a.Next != "" && a.Next == r.After) {
		return errors.New("nilda: invoices.list answered more documents than asked for, or a page that does not move on")
	}
	for _, d := range a.Invoices {
		if d.IssueDate < r.IssuedFrom || d.IssueDate > r.IssuedTo || (len(r.Kinds) > 0 && !slices.Contains(r.Kinds, d.Kind)) ||
			(r.OnlyBusiness && !d.Buyer.Business) || d.Buyer.Email != "" {
			return fmt.Errorf("nilda: invoices.list answered %s, which was not asked for", d.Number)
		}
		if err := errors.Join(d.unaskedDeposit(r.WithDeposits), d.unaskedEntry(false)); err != nil { // invoices.list answers no entry
			return err
		}
		if err := d.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ShopInvoicesTotalsRequest asks what the documents issued from one day to another, both included, add up to.
type ShopInvoicesTotalsRequest struct {
	IssuedFrom string `json:"issued_from"`
	IssuedTo   string `json:"issued_to"`
	// WithDeposits asks for the rows of the deposits' documents too (v0.98.0).
	WithDeposits bool `json:"with_deposits,omitempty"`
	// WithMarketplaceEntries counts the shop's entries of marketplace documents too, as issued.read with it answers them.
	WithMarketplaceEntries bool `json:"with_marketplace_entries,omitempty"`
}

// Validate refuses a request outside the bounds.
func (r ShopInvoicesTotalsRequest) Validate() error {
	return ShopInvoicesRequest{IssuedFrom: r.IssuedFrom, IssuedTo: r.IssuedTo}.Validate()
}

// ShopInvoicesTotal is what the documents of one kind in one currency add up to: a credit note's and a correction's figures are
// negative or a difference, as on the document, so the kinds of a currency add up to its turnover. The deposits' two kinds are not part of
// that sum: the invoices are counted whole, and what they take off for deposits is on each of them (ShopInvoice.Deposits).
type ShopInvoicesTotal struct {
	Kind       string `json:"kind"`
	Currency   string `json:"currency"`
	Documents  int64  `json:"documents"`
	NetMinor   int64  `json:"net_minor"`
	TaxMinor   int64  `json:"tax_minor"`
	TotalMinor int64  `json:"total_minor"`
}

// ShopInvoicesTotalsAnswer is one row per kind and currency there is a document of, none for a period without documents. The shop
// adds them up from its own records apart from the reads, so an export that adds up to the same missed nothing (SumShopInvoices).
type ShopInvoicesTotalsAnswer struct {
	Totals []ShopInvoicesTotal `json:"totals"`
}

// ValidateFor checks an answer against its request.
func (a ShopInvoicesTotalsAnswer) ValidateFor(r ShopInvoicesTotalsRequest) error {
	seen := map[[2]string]bool{}
	for _, t := range a.Totals {
		key := [2]string{t.Kind, t.Currency}
		if ShopDepositKind(t.Kind) && !r.WithDeposits {
			return fmt.Errorf("nilda: invoices.totals answered deposits, which only with_deposits asks for")
		}
		if invoiceEventOfKind[t.Kind] == "" || !currencyCodeRe.MatchString(t.Currency) || seen[key] || t.Documents < 1 || t.TotalMinor != t.NetMinor+t.TaxMinor {
			return fmt.Errorf("nilda: invoices.totals answered a row that does not add up, twice, or of no document: %+v", t)
		}
		seen[key] = true
	}
	return nil
}

// SumShopInvoices adds documents up as invoices.totals does, by kind and then currency: what an export compares with it.
func SumShopInvoices(docs []ShopInvoice) []ShopInvoicesTotal {
	sums := map[[2]string]ShopInvoicesTotal{}
	for _, d := range docs {
		key := [2]string{d.Kind, d.Currency}
		t := sums[key]
		t.Kind, t.Currency = d.Kind, d.Currency
		t.Documents++
		t.NetMinor += d.NetMinor
		t.TaxMinor += d.TaxMinor
		t.TotalMinor += d.TotalMinor
		sums[key] = t
	}
	out := make([]ShopInvoicesTotal, 0, len(sums))
	for _, t := range sums {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b ShopInvoicesTotal) int { return strings.Compare(a.Kind+a.Currency, b.Kind+b.Currency) })
	return out
}

// ShopIssuedRequest asks for the documents issued after a sequence (0: from the first).
type ShopIssuedRequest struct {
	AfterSequence int64 `json:"after_sequence"`
	Limit         int   `json:"limit,omitempty"`
	// WithContact asks for each buyer's email too (Buyer.Email), as invoice.get's does. Ask only when it is needed: to reach
	// them, or to find one person's documents among those you hold.
	WithContact bool `json:"with_contact,omitempty"`
	// WithDeposits asks for the deposits' documents too, and for what the invoices take off for them (v0.98.0). A plugin that starts to ask has
	// read past the ones issued before: it reads once more from the first, or from the day it wants them (invoices.list).
	WithDeposits bool `json:"with_deposits,omitempty"`
	// WithMarketplaceEntries asks for the shop's entries of marketplace documents too (ShopInvoice.IssuedBy), for books
	// alone. A plugin that starts to ask reads once more from the first, as for with_deposits.
	WithMarketplaceEntries bool `json:"with_marketplace_entries,omitempty"`
}

// Validate refuses a request outside the bounds.
func (r ShopIssuedRequest) Validate() error {
	if r.AfterSequence < 0 || r.Limit < 0 || r.Limit > MaxShopInvoicesPage {
		return fmt.Errorf("nilda: issued.read starts at a sequence of 0 or more and asks for at most %d", MaxShopInvoicesPage)
	}
	return nil
}

// ShopIssuedAnswer is one page, in rising sequence. It may be shorter than its limit: More says whether to go on, after
// the last document's Sequence.
type ShopIssuedAnswer struct {
	Invoices []ShopInvoice `json:"invoices"`
	More     bool          `json:"more"`
	// MarketplaceEntries: the shop understood with_marketplace_entries. A shop before it answers false and no entry.
	MarketplaceEntries bool `json:"marketplace_entries,omitempty"`
}

// ValidateFor checks a page against its request.
func (a ShopIssuedAnswer) ValidateFor(r ShopIssuedRequest) error {
	if len(a.Invoices) > invoicesLimit(r.Limit) || (a.More && len(a.Invoices) == 0) {
		return errors.New("nilda: issued.read answered more documents than asked for, or more to come after none")
	}
	last := r.AfterSequence
	for _, d := range a.Invoices {
		if d.Sequence <= last {
			return errors.New("nilda: issued.read answered documents out of order")
		}
		if d.Buyer.Email != "" && !r.WithContact {
			return errors.New("nilda: issued.read answers the buyers' emails only when they are asked for")
		}
		if err := errors.Join(d.unaskedDeposit(r.WithDeposits), d.unaskedEntry(r.WithMarketplaceEntries && a.MarketplaceEntries)); err != nil {
			return err
		}
		last = d.Sequence
		if err := d.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ---- the status ---------------------------------------------------------------------------------------------

// EInvoiceStatusRequest is einvoice_status.set: the next thing known of a document's electronic copy.
type EInvoiceStatusRequest struct {
	InvoiceID string `json:"invoice_id"`
	EInvoiceStatus
}

// Validate refuses a request no shop could keep.
func (r EInvoiceStatusRequest) Validate() error {
	if err := attributeText("invoice_id", r.InvoiceID, 64, true); err != nil {
		return err
	}
	if r.WrittenBy != "" {
		return errors.New("nilda: written_by is the shop's word, never the writer's")
	}
	return r.EInvoiceStatus.Validate()
}

// The codes einvoice_status.set may be refused with (EInvoiceStatusAnswer.Refused): an answer, never an error
// (WRITE_COMMANDS.md §7).
const (
	EInvoiceNoDocument = "no_document" // no document has that id
	// EInvoiceNotNext: the state may not follow the document's latest one (EInvoiceMayFollow). A pending refused so means
	// DO NOT SEND: the document was sent already, or is being sent.
	EInvoiceNotNext = "not_next"
	// EInvoiceOtherPlugin: another plugin holds the document (its pending or sent stands).
	EInvoiceOtherPlugin = "other_plugin"
)

// EInvoiceStatusAnswer is the write's answer; Latest is the document's status after it, or the one it was refused for.
type EInvoiceStatusAnswer struct {
	WriteAnswer
	Refused string          `json:"refused,omitempty"`
	Latest  *EInvoiceStatus `json:"latest,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a EInvoiceStatusAnswer) Validate() error {
	switch {
	case a.Refused == "" && a.RecordID == "":
		return errors.New("nilda: a write's answer names its record, or refused says why nothing was written")
	case a.Refused != "" && (a.RecordID != "" || a.Already):
		return errors.New("nilda: a refused write names no record")
	case a.Refused != "" && !slices.Contains([]string{EInvoiceNoDocument, EInvoiceNotNext, EInvoiceOtherPlugin}, a.Refused):
		return fmt.Errorf("nilda: refused %q is not a code %s knows", a.Refused, ContractShopInvoices)
	}
	if a.Latest != nil {
		return a.Latest.Validate()
	}
	return nil
}

// ---- the shop's side ----------------------------------------------------------------------------------------

// ShopInvoicesProvider is the shop. Declare "provides": ["shop.invoices/v1"] with service_provider.
type ShopInvoicesProvider interface {
	ShopInvoice(ctx context.Context, req ShopInvoiceRequest) (ShopInvoiceAnswer, error)
	ShopInvoices(ctx context.Context, req ShopInvoicesRequest) (ShopInvoicesAnswer, error)
	ShopInvoicesTotals(ctx context.Context, req ShopInvoicesTotalsRequest) (ShopInvoicesTotalsAnswer, error)
	ShopInvoicesIssued(ctx context.Context, req ShopIssuedRequest) (ShopIssuedAnswer, error)
	SetEInvoiceStatus(ctx context.Context, req EInvoiceStatusRequest) (EInvoiceStatusAnswer, error)
}

// ShopInvoicesMethods are the shop's methods, checking each request before the shop sees it and each answer before it
// leaves.
func ShopInvoicesMethods(p ShopInvoicesProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractShopInvoices, ShopInvoiceGet, func(ctx context.Context, req ShopInvoiceRequest) (ShopInvoiceAnswer, error) {
			if err := req.Validate(); err != nil {
				return ShopInvoiceAnswer{}, err
			}
			a, err := p.ShopInvoice(ctx, req)
			if err != nil {
				return ShopInvoiceAnswer{}, err
			}
			return a, a.ValidateFor(req)
		}),
		Serves(ContractShopInvoices, ShopInvoicesList, func(ctx context.Context, req ShopInvoicesRequest) (ShopInvoicesAnswer, error) {
			if err := req.Validate(); err != nil {
				return ShopInvoicesAnswer{}, err
			}
			a, err := p.ShopInvoices(ctx, req)
			if err != nil {
				return ShopInvoicesAnswer{}, err
			}
			if a.Invoices == nil {
				a.Invoices = []ShopInvoice{} // none is an empty list on the wire, never null
			}
			return a, a.ValidateFor(req)
		}),
		Serves(ContractShopInvoices, ShopInvoicesTotals, func(ctx context.Context, req ShopInvoicesTotalsRequest) (ShopInvoicesTotalsAnswer, error) {
			if err := req.Validate(); err != nil {
				return ShopInvoicesTotalsAnswer{}, err
			}
			a, err := p.ShopInvoicesTotals(ctx, req)
			if err != nil {
				return ShopInvoicesTotalsAnswer{}, err
			}
			if a.Totals == nil {
				a.Totals = []ShopInvoicesTotal{}
			}
			return a, a.ValidateFor(req)
		}),
		Serves(ContractShopInvoices, ShopInvoicesIssued, func(ctx context.Context, req ShopIssuedRequest) (ShopIssuedAnswer, error) {
			if err := req.Validate(); err != nil {
				return ShopIssuedAnswer{}, err
			}
			a, err := p.ShopInvoicesIssued(ctx, req)
			if err != nil {
				return ShopIssuedAnswer{}, err
			}
			if a.Invoices == nil {
				a.Invoices = []ShopInvoice{}
			}
			return a, a.ValidateFor(req)
		}),
		Serves(ContractShopInvoices, ShopInvoiceStatusSet, func(ctx context.Context, req EInvoiceStatusRequest) (EInvoiceStatusAnswer, error) {
			if err := req.Validate(); err != nil {
				return EInvoiceStatusAnswer{}, err
			}
			a, err := p.SetEInvoiceStatus(ctx, req)
			if err != nil {
				return EInvoiceStatusAnswer{}, err
			}
			return a, a.Validate()
		}),
	}
}

// ---- a plugin's side ----------------------------------------------------------------------------------------

func invoicesCall(ctx context.Context, s *Services, method string, req any, opts ServiceCallOptions, out any) error {
	res, err := s.Call(ctx, ContractShopInvoices, method, req, opts)
	if err != nil {
		return err
	}
	if len(res.Answers) == 0 {
		return fmt.Errorf("nilda: no shop answered %s %s", ContractShopInvoices, method)
	}
	return res.Answers[0].Decode(out)
}

// ShopInvoice reads one issued document.
func (s *Services) ShopInvoice(ctx context.Context, req ShopInvoiceRequest) (ShopInvoiceAnswer, error) {
	if err := req.Validate(); err != nil {
		return ShopInvoiceAnswer{}, err
	}
	var a ShopInvoiceAnswer
	if err := invoicesCall(ctx, s, ShopInvoiceGet, req, ServiceCallOptions{}, &a); err != nil {
		return ShopInvoiceAnswer{}, err
	}
	return a, a.ValidateFor(req)
}

// ShopInvoices reads a page of the documents issued between two days.
func (s *Services) ShopInvoices(ctx context.Context, req ShopInvoicesRequest) (ShopInvoicesAnswer, error) {
	if err := req.Validate(); err != nil {
		return ShopInvoicesAnswer{}, err
	}
	var a ShopInvoicesAnswer
	if err := invoicesCall(ctx, s, ShopInvoicesList, req, ServiceCallOptions{}, &a); err != nil {
		return ShopInvoicesAnswer{}, err
	}
	return a, a.ValidateFor(req)
}

// ShopInvoicesTotals reads what the documents issued between two days add up to.
func (s *Services) ShopInvoicesTotals(ctx context.Context, req ShopInvoicesTotalsRequest) (ShopInvoicesTotalsAnswer, error) {
	if err := req.Validate(); err != nil {
		return ShopInvoicesTotalsAnswer{}, err
	}
	var a ShopInvoicesTotalsAnswer
	if err := invoicesCall(ctx, s, ShopInvoicesTotals, req, ServiceCallOptions{}, &a); err != nil {
		return ShopInvoicesTotalsAnswer{}, err
	}
	return a, a.ValidateFor(req)
}

// ShopInvoicesIssued reads the documents issued after a sequence: how a subscriber catches up.
func (s *Services) ShopInvoicesIssued(ctx context.Context, req ShopIssuedRequest) (ShopIssuedAnswer, error) {
	if err := req.Validate(); err != nil {
		return ShopIssuedAnswer{}, err
	}
	var a ShopIssuedAnswer
	if err := invoicesCall(ctx, s, ShopInvoicesIssued, req, ServiceCallOptions{}, &a); err != nil {
		return ShopIssuedAnswer{}, err
	}
	return a, a.ValidateFor(req)
}

// SetEInvoiceStatus tells the shop what is known of a document's electronic copy. key is derived from what the write is
// for (the document, the sending and the state), never random. BEFORE sending, write EInvoicePending and send only when
// the answer is not refused: that is what keeps a document from being sent twice.
func (s *Services) SetEInvoiceStatus(ctx context.Context, key string, req EInvoiceStatusRequest) (EInvoiceStatusAnswer, error) {
	if err := req.Validate(); err != nil {
		return EInvoiceStatusAnswer{}, err
	}
	if strings.TrimSpace(key) == "" {
		return EInvoiceStatusAnswer{}, errors.New("nilda: a write into the shop needs an idempotency key — derive it from what the write is for")
	}
	var a EInvoiceStatusAnswer
	if err := invoicesCall(ctx, s, ShopInvoiceStatusSet, req, ServiceCallOptions{IdempotencyKey: key}, &a); err != nil {
		return EInvoiceStatusAnswer{}, err
	}
	return a, a.Validate()
}
