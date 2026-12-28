package nilda

import (
	"context"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// TAKING MONEY: CORE OWNS THE CONTRACT, AND EVERY GATEWAY IS ITS OWN PLUGIN (Nilda's D-84, 2026-09-23).
//
// Three parties, and none of them talks to another directly:
//
//	CONSUMER  capability payment_session — whatever is being paid for: a shop's order, a booking's deposit,
//	          a donation. It asks Core for a payment and is told how it ended.
//	CORE      owns every payment SESSION and REFUND, sends each to the gateway the payer chose, holds the
//	          one state machine below, and tells the consumer the outcome until the consumer has heard it.
//	GATEWAY   capability payment_gateway — one processor: Stripe, PayPal, a bank. It starts a payment at the
//	          processor and reports what the processor says. It never learns what was bought, and it never
//	          talks to the consumer.
//
// STARTING IS SHORT AND THE OUTCOME COMES LATER, as it does at every processor (Stripe Checkout, PayPal
// Orders, Mollie) and every platform built on them (Shopify's payments apps, Saleor, Medusa). Core asks the
// gateway to start (HookPaymentStart) and the gateway answers with the processor's page to send the payer
// to. The verdict arrives afterwards — from the processor's webhook to the gateway's own route, and from the
// gateway to Core (Payments.Resolve, Reject, MarkPending). Core then tells the consumer
// (PaymentConsumer.PaymentUpdated), again and again until it answers, because "the customer paid" is the one
// message a shop may never miss.
//
// Amounts are MINOR UNITS of an ISO 4217 currency (currency.go): an int64, never a float or a formatted
// string. docs/PAYMENTS.md is the whole contract, for both sides.

// The hooks Core sends. The first three go to a GATEWAY, the last three to a CONSUMER. Serve subscribes and
// answers them for a plugin implementing PaymentGateway or PaymentConsumer — nothing to list, nothing to route.
const (
	// HookPaymentDescribe asks a gateway which methods it offers. Answer: PaymentDescribeResponse.
	HookPaymentDescribe = "payment.describe"
	// HookPaymentStart asks a gateway to begin one session at its processor: PaymentStartRequest in,
	// PaymentStartResult out.
	HookPaymentStart = "payment.start"
	// HookPaymentRefund asks a gateway to give money back: PaymentRefundRequest in, PaymentRefundResult out.
	HookPaymentRefund = "payment.refund"
	// HookPaymentConfirm asks a CONSUMER whether a payment may still go through, the last check before a
	// gateway takes the money (Payments.Confirm): PaymentConfirmRequest in, PaymentConfirmResult out.
	HookPaymentConfirm = "payment.session.confirm"
	// HookPaymentSessionUpdated tells a consumer that a session it created changed: PaymentSessionUpdate.
	HookPaymentSessionUpdated = "payment.session.updated"
	// HookPaymentRefundUpdated tells a consumer that a refund it asked for changed: PaymentRefundUpdate.
	HookPaymentRefundUpdated = "payment.refund.updated"
	// HookPaymentSync asks a GATEWAY that implements PaymentSyncer to look one session up at its processor and
	// report what it finds: PaymentSyncRequest in, {} out.
	HookPaymentSync = "payment.sync"
	// HookPaymentDisputeUpdated tells a CONSUMER that implements PaymentDisputeConsumer that a dispute on one of
	// its payments changed: PaymentDisputeUpdate.
	HookPaymentDisputeUpdated = "payment.dispute.updated"
)

// A session's status, a closed set. A consumer branches on it, and a status nobody listed would land in
// whatever its default branch happens to do.
const (
	// PaymentCreated — Core holds the session and the gateway has not answered yet.
	PaymentCreated = "created"
	// PaymentRedirected — the payer was sent to the processor's page and nothing is decided.
	PaymentRedirected = "redirected"
	// PaymentPending — the processor has it and has not decided: a bank transfer on its way, a payment its
	// risk team is reviewing. Also a session Core holds for a PERSON (FailureCode amount_mismatch). Not a
	// failure: cancelling the order behind a pending payment cancels a live payment.
	PaymentPending = "pending"
	// PaymentAuthorized — the processor HOLDS the money and has not taken it (v0.58.0, paymentcapture.go): a session
	// asked with Capture "manual". The consumer takes it (Payments.Capture) or lets it go (Payments.Void); a hold
	// nobody captured by AuthorizationExpiresAt ends rejected, FailureCode expired. Not paid: ship against it, never
	// book it as money.
	PaymentAuthorized = "authorized"
	// PaymentResolved — the money is there.
	PaymentResolved = "resolved"
	// PaymentRejected — it ended without money; FailureCode says how.
	PaymentRejected = "rejected"
	// PaymentExpired — nothing decided it before ExpiresAt, and Core closed it. It can still become PENDING
	// or RESOLVED: a processor reporting a payment after the expiry is heard, because money that moved is
	// never thrown away. The consumer is told, and decides what a late payment means for its order.
	PaymentExpired = "expired"
)

// A refund's status.
const (
	RefundRequested = "requested" // Core holds it and the gateway has not answered yet
	RefundPending   = "pending"   // the processor has it and has not decided
	RefundResolved  = "resolved"  // the money went back
	RefundRejected  = "rejected"  // it did not; FailureCode says why
)

// Why a session or a refund ended without money — the FailureCode, a closed set. The first five — and
// PaymentFailAuthenticationRequired, beside the kept methods it is about (paymentsaved.go) — are a GATEWAY's to
// report; the last two — and PaymentFailVoided, beside the holds it is about (paymentcapture.go) — are Core's, and a
// gateway reporting one is refused.
const (
	// PaymentFailDeclined — the processor said no: a card declined, a bank refused.
	PaymentFailDeclined = "declined"
	// PaymentFailCancelled — the payer walked away. Not a problem to investigate.
	PaymentFailCancelled = "cancelled"
	// PaymentFailProviderUnavailable — the processor could not be reached, and nothing was charged. Answer
	// this rather than failing the hook: an error counts against the PLUGIN, and enough of them switch it off,
	// so a processor's bad afternoon would become a site with no checkout until somebody switches it back on.
	PaymentFailProviderUnavailable = "provider_unavailable"
	// PaymentFailInvalidRequest — the processor cannot take this payment: a currency the account does not
	// take, an amount under its minimum.
	PaymentFailInvalidRequest = "invalid_request"
	// PaymentFailExpired — the processor's page expired before the payer paid. (Core's own expiry sets the
	// status PaymentExpired instead.)
	PaymentFailExpired = "expired"
	// PaymentFailAmountMismatch — Core's: the processor reported a different amount or currency from the
	// session's. Core holds the session PENDING for a person rather than resolving it or throwing it away.
	PaymentFailAmountMismatch = "amount_mismatch"
	// PaymentFailConsumerRefused — Core's: the consumer's confirm step said no (sold out, price changed).
	PaymentFailConsumerRefused = "consumer_refused"
)

// gatewayFailureCodes are the codes a gateway may report; the other three are Core's own verdicts.
var gatewayFailureCodes = []string{PaymentFailDeclined, PaymentFailCancelled, PaymentFailProviderUnavailable,
	PaymentFailInvalidRequest, PaymentFailExpired, PaymentFailAuthenticationRequired}

// THE STATE MACHINE, one table. Core holds its own copy, and two tests hold the two equal — Core's
// TestTheMachineIsTheSDKs against this module, and TestCoresPaymentMachineIsTheSDKs here (payments_truth_test.go,
// which reads Core's machine.go) — so the fake an author tests against (nildatest.Payments) cannot move a
// session in a way Core would refuse.
//
// Moving to the status a session already has is not in the table: Core answers an identical report as a
// no-op — a processor delivers the same webhook twice as a matter of course — and a report that cannot move
// the session is refused with 409 Conflict.
var (
	paymentMoves = map[string][]string{
		PaymentCreated:    {PaymentRedirected, PaymentPending, PaymentAuthorized, PaymentResolved, PaymentRejected, PaymentExpired},
		PaymentRedirected: {PaymentPending, PaymentAuthorized, PaymentResolved, PaymentRejected, PaymentExpired},
		// Not to expired: the processor has a pending payment, so the processor decides it — or a person does.
		PaymentPending: {PaymentAuthorized, PaymentResolved, PaymentRejected},
		// A hold is captured (resolved), captured slowly (pending), or let go or lapsed (rejected: voided, expired).
		// Never to expired: its deadline is the processor's, and Core asks the gateway before it closes one.
		PaymentAuthorized: {PaymentPending, PaymentResolved, PaymentRejected},
		// A late payment is still money: heard, never dropped — and so is a late hold.
		PaymentExpired: {PaymentPending, PaymentAuthorized, PaymentResolved},
	}
	refundMoves = map[string][]string{
		RefundRequested: {RefundPending, RefundResolved, RefundRejected},
		RefundPending:   {RefundResolved, RefundRejected},
	}
)

// PaymentCanMove reports whether a session may go from one status to another.
func PaymentCanMove(from, to string) bool { return canMove(paymentMoves, from, to) }

// RefundCanMove reports whether a refund may go from one status to another.
func RefundCanMove(from, to string) bool { return canMove(refundMoves, from, to) }

func canMove(moves map[string][]string, from, to string) bool {
	for _, s := range moves[from] {
		if s == to {
			return true
		}
	}
	return false
}

// PaymentMethod is one way a gateway can be paid, as the gateway describes it.
type PaymentMethod struct {
	// Key names the method within its gateway: "card", "ideal", "paypal".
	Key string `json:"key"`
	// Label is what a payer reads, Description the line under it.
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	// Currencies it takes, as ISO 4217 codes. Empty means any: the honest answer for an account whose
	// currencies the gateway cannot list.
	Currencies []string `json:"currencies,omitempty"`
	// Refunds is whether money paid this way can be given back through Core. Core refuses a refund for a
	// method that says no, before any gateway is asked.
	Refunds bool `json:"refunds,omitempty"`
	// Test is true while the gateway holds its processor's TEST credentials: no real money moves. Core shows
	// it to the site owner and stamps it on every session, so a test order is never shipped as a paid one.
	Test bool `json:"test,omitempty"`
	// TestHint is how a payer pays in test mode with this method — the processor's test card, its test login —
	// by language (en, fa, ar, de, es, fr; "en" is the one to fall back on), for a consumer to show beside the
	// method while Test is true: "Use card 4242 4242 4242 4242, any future date, any CVC." Empty under live
	// credentials. Core passes it to consumers on PaymentOption unchanged.
	TestHint map[string]string `json:"test_hint,omitempty"`
	// Supports is what this method can do (SupportRefund, SupportPartialRefund, SupportDisputes, SupportSync).
	// Empty means what Refunds says: SupportsOf. Core copies it onto every session paid this way.
	Supports []string `json:"supports,omitempty"`
	// CredentialTypes are the delegated payment credentials this method charges on the spot (CredentialStripeSPT):
	// an AI agent paying for its buyer. Empty: none — the payer always goes to the processor's page.
	CredentialTypes []string `json:"credential_types,omitempty"`
	// Readers are the card readers a method that lists SupportCardPresent drives (v0.58.0, EXPERIMENTAL,
	// paymentinperson.go): the ones its owner registered, read from the gateway's settings. Such a method lists at least
	// one; any other lists none.
	Readers []PaymentReader `json:"readers,omitempty"`
	// Express is how this method's express wallet buttons are drawn (v0.58.0, EXPERIMENTAL, paymentexpress.go): the kind,
	// the gateway's script, the processor's origins and the PUBLIC configuration its script reads. Nil: no buttons.
	Express *PaymentExpress `json:"express,omitempty"`
	// Marks are the acceptance marks this method shows (v0.58.0, paymentmarks.go): each one of PaymentMarks, none twice —
	// a card method the networks it takes ("visa", "mastercard"), a wallet its own ("apple-pay"). Empty: the method shows
	// none. Core passes them to consumers on PaymentOption.
	Marks []string `json:"marks,omitempty"`
	// CurrencyDigits is how many decimal places of each currency the processor takes in a payment, where the gateway
	// states it (paymentdigits.go): ISO 4217 code to digits, from 0 to the currency's ISO 4217 minor unit. A currency
	// absent is taken at its ISO 4217 minor unit. Core passes the asked currency's entry on PaymentOption.
	CurrencyDigits map[string]int `json:"currency_digits,omitempty"`
}

// PaymentOption is one method a payer can choose, as a CONSUMER sees it (Payments.Methods): the gateway's
// method, with the gateway it belongs to. Gateway and Method are what PaymentSessionParams names.
type PaymentOption struct {
	Gateway     string `json:"gateway"`
	Method      string `json:"method"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Refunds     bool   `json:"refunds,omitempty"`
	Test        bool   `json:"test,omitempty"`
	// TestHint is the method's PaymentMethod.TestHint: what a payer is told while Test is true (TestHintFor).
	TestHint map[string]string `json:"test_hint,omitempty"`
	// Supports is the method's capabilities, as SupportsOf reads them.
	Supports []string `json:"supports,omitempty"`
	// CredentialTypes are the delegated credentials the method accepts (PaymentMethod.CredentialTypes).
	CredentialTypes []string `json:"credential_types,omitempty"`
	// Readers are the method's card readers (PaymentMethod.Readers), for a till to name one (EXPERIMENTAL).
	Readers []PaymentReader `json:"readers,omitempty"`
	// Express is the method's express buttons (PaymentMethod.Express, EXPERIMENTAL): a consumer offers an express
	// checkout only through a method that has them, and creates its sessions as the kind says.
	Express *PaymentExpress `json:"express,omitempty"`
	// Marks are the method's acceptance marks (PaymentMethod.Marks): what a shop names on CommerceEndpoints.PaymentMarks
	// for each option its checkout offers.
	Marks []string `json:"marks,omitempty"`
	// CurrencyDigits is the method's PaymentMethod.CurrencyDigits for the currency the options were asked for, when the
	// gateway states it. Read it with DigitsFor; an older Core sends none, and DigitsFor then answers ISO 4217's.
	CurrencyDigits map[string]int `json:"currency_digits,omitempty"`
}

// PaymentSession is one payment, as Core holds it. Core fills every field; the gateway and the consumer read.
type PaymentSession struct {
	ID       string `json:"id"`
	Consumer string `json:"consumer"` // the consumer plugin's key
	Gateway  string `json:"gateway"`  // the gateway plugin's key
	Method   string `json:"method"`
	// Reference is the CONSUMER'S id for what is being paid for — an order, a booking. Opaque to Core and to
	// the gateway; it is how the consumer knows what an outcome is about.
	Reference   string `json:"reference"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
	// Test is copied from the method at creation: this session moves no real money.
	Test bool `json:"test,omitempty"`
	// Description is what the payer sees on the processor's page and, where the processor allows, on their
	// statement.
	Description string `json:"description,omitempty"`
	// ReturnURL and CancelURL are where the payer comes back to: absolute, on this site. Core fills CancelURL
	// with ReturnURL when the consumer gave none, so a gateway always has both.
	ReturnURL string `json:"return_url"`
	CancelURL string `json:"cancel_url"`
	// RedirectURL is the processor's page, once the gateway has started the session.
	RedirectURL string `json:"redirect_url,omitempty"`
	// ClientAction is what the gateway's own script in the payer's browser needs to go on, for a session that answered
	// redirected without a page or beside one (v0.58.0, EXPERIMENTAL, paymentexpress.go): hand it to that browser only.
	// Core keeps it only while the session is redirected.
	ClientAction ClientAction `json:"client_action,omitempty"`
	// ProviderRef is the processor's own id for this payment — what a person searches for at the processor.
	ProviderRef string `json:"provider_ref,omitempty"`
	// FailureCode is set on a rejected session, and on a pending one Core is holding for a person.
	FailureCode string `json:"failure_code,omitempty"`
	// FailureReason is why the processor declined, when it said and the payer may be told (paymentreason.go, v0.91.0):
	// only beside FailureCode declined. Word it for the payer from your own translation files; "" says nothing more.
	FailureReason string `json:"failure_reason,omitempty"`
	// FailureMessage is the processor's own words: a diagnostic for the site's owner. Word the payer's sentence from
	// FailureCode and FailureReason. (A kept method's charge declined after the expiry it was kept with carries Core's
	// note to the payer first, in their language.)
	FailureMessage string `json:"failure_message,omitempty"`
	// Email and Locale are the payer's, when the consumer knows them: most processors send their receipt to
	// the first and draw their page in the second.
	Email  string `json:"email,omitempty"`
	Locale string `json:"locale,omitempty"`
	// Supports is what the method could do when this session was created (SupportsOf), copied by Core: a refund
	// is decided by it, never by asking the gateway again.
	Supports []string `json:"supports,omitempty"`
	// Fulfilment, BillingAddress and ShippingAddress are the payer's, when the consumer gave them: for the
	// processor's fraud checks and seller protection, never for Core.
	Fulfilment      string          `json:"fulfilment,omitempty"`
	BillingAddress  *PaymentAddress `json:"billing_address,omitempty"`
	ShippingAddress *PaymentAddress `json:"shipping_address,omitempty"`
	// Reader is the card reader an in-person session was sent to (PaymentSessionParams.Reader, v0.58.0, EXPERIMENTAL);
	// "" for a session paid online or with the payer absent.
	Reader string `json:"reader,omitempty"`
	// ExpiresAt is when Core closes a session nothing decided: what the gateway reported at start, or Core's
	// own default.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Save is the mandate when this session keeps the payer's method (PaymentSessionParams.Save); SavedMethod is the
	// id Core gave the kept method once the session resolved; ChargedSaved is the kept method this session charged,
	// with the payer absent unless PayerPresent says otherwise (Payments.ChargeSaved). v0.30.0.
	Save         *PaymentMandate `json:"save,omitempty"`
	SavedMethod  string          `json:"saved_method,omitempty"`
	ChargedSaved string          `json:"charged_saved,omitempty"`
	// OffSession is the kind of merchant-initiated charge a ChargedSaved session is — OffSessionRecurring or
	// OffSessionUnscheduled, from the mandate (OffSessionOf) — set by Core, never by a consumer; "" when the payer is
	// present (v0.58.0, door D5). A gateway tells its processor (Stripe: off_session "recurring" or "one_off").
	OffSession string `json:"off_session,omitempty"`
	// PayerPresent is true on a ChargedSaved session the payer started themselves (MandatePostPurchase,
	// EXPERIMENTAL), set by Core from the mandate: a customer-initiated charge of a kept method. OffSession is "" there.
	PayerPresent bool `json:"payer_present,omitempty"`
	// Agreement and Cycle are the renewal the session pays: a ChargedSaved session's (PaymentChargeParams.Agreement,
	// door D5, EXPERIMENTAL), or one the payer paid on-session (PaymentSessionParams.Agreement, v0.69.0); "" and 0 for
	// every other session.
	Agreement string `json:"agreement,omitempty"`
	Cycle     int    `json:"cycle,omitempty"`
	// DuplicateOf is set when this charge's money arrived after ANOTHER charge had taken its cycle — a late answer after a
	// retry (door D5, EXPERIMENTAL): the session holding the cycle. The payer paid twice; this session holds the second
	// payment, resolved because the processor has the money, and you refund it — once the charge it names has resolved.
	// If that charge ends without money instead, Core clears DuplicateOf and you are told again: "" then means this is
	// the period's own payment — do not refund it as a duplicate; a refund you ask after that is an ordinary refund of the
	// period, and the cycle stays paid. A duplicate you refunded, or whose money a chargeback took back, is never made the
	// period's payment. You are told again whenever the charge it names resolves or ends; while that charge has ended
	// and nothing is settled yet, wait — Core settles it and tells you. "" for every other session.
	DuplicateOf string `json:"duplicate_of,omitempty"`
	// Instrument is what the payer paid with (the Instrument constants), as the gateway reported it with the
	// resolution; "" until resolved or when the gateway did not say. ResolvedAt is when the session first resolved —
	// set once, never moved by a repeated report. v0.39.0.
	Instrument string     `json:"instrument,omitempty"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	// Risk is the processor's risk verdict, as the gateway reported it with the hold or the resolution (v0.58.0,
	// EXPERIMENTAL, paymentrisk.go): the first one reported is kept, and a later report never moves or clears it. Nil
	// while the gateway has not said — which is not RiskNotAssessed, the processor saying it did not look.
	Risk *PaymentRisk `json:"risk,omitempty"`
	// Lines and Breakdown are what the consumer said the payer is buying (PaymentSessionParams.Lines), for the gateway
	// to show on the processor's page when it starts the session (v0.58.0, paymentlines.go). A re-price drops them:
	// they described the amount before it.
	Lines     []PaymentLine     `json:"lines,omitempty"`
	Breakdown *PaymentBreakdown `json:"breakdown,omitempty"`
	// Capture is when the session takes the money: CaptureAutomatic, or CaptureManual for one held first (v0.58.0,
	// paymentcapture.go). AuthorizedMinor is what the processor holds, once it does, and AuthorizationExpiresAt its
	// deadline to capture. CaptureRequestedMinor is the capture the consumer asked for; the session resolves at it —
	// AmountMinor becomes what was taken, so a refund is bounded by it. VoidRequested is set once the consumer let the
	// hold go and the gateway has not yet said it did.
	Capture                string     `json:"capture"`
	AuthorizedMinor        int64      `json:"authorized_minor,omitempty"`
	AuthorizationExpiresAt *time.Time `json:"authorization_expires_at,omitempty"`
	CaptureRequestedMinor  int64      `json:"capture_requested_minor,omitempty"`
	VoidRequested          bool       `json:"void_requested,omitempty"`
	// RefundedMinor is the sum of the session's RESOLVED refunds, less any reversed (ReversedAt set): a reversed
	// refund no longer counts, and the payment can be refunded again up to what was paid.
	RefundedMinor int64     `json:"refunded_minor"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// PaymentRefund is one refund, as Core holds it.
type PaymentRefund struct {
	ID             string `json:"id"`
	Session        string `json:"session"` // the session it gives money back from
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	Status         string `json:"status"`
	Reason         string `json:"reason,omitempty"`
	ProviderRef    string `json:"provider_ref,omitempty"`
	FailureCode    string `json:"failure_code,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
	// External is a refund made at the processor, outside Nilda, that its gateway reported
	// (Payments.ReportExternalRefund). It was never asked for by a consumer; it is already resolved.
	External bool `json:"external,omitempty"`
	// ReversedAt is set when a refund that had gone through was undone at the processor (a bank sent it back):
	// the refund stays resolved, and the money is with the merchant again. FailureCode and FailureMessage say why.
	ReversedAt *time.Time `json:"reversed_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// FailureUnmatched is the failure_code Core puts on a refund-shaped answer that is NOT a refund of the payment
// (PaymentRefund.Unmatched).
const FailureUnmatched = "unmatched"

// Unmatched reports whether Core kept this external refund as money no payment holds, rather than booking it as a
// refund of the payment: Payments.ReportExternalRefund may answer with a resolved refund whose FailureCode is
// FailureUnmatched. The processor gave back money Nilda holds on no payment — a payment after a refusal, a second
// payment of the order, more than was paid, or one beside refunds still pending at the bank. Nothing of the order
// changed and the consumer is not told; the owner settles it. Its ID can be read with GetRefund and reported
// reversed with ReverseRefund. A gateway answers its processor's webhook as handled either way.
func (r PaymentRefund) Unmatched() bool {
	return r.Status == RefundResolved && r.FailureCode == FailureUnmatched
}

// PaymentSessionParams is what a CONSUMER sends to begin a payment (Payments.CreateSession).
type PaymentSessionParams struct {
	// Gateway and Method are one PaymentOption the payer chose.
	Gateway string `json:"gateway"`
	Method  string `json:"method"`
	// Reference is your own id for what is being paid for: at most 200 characters, the bound Stripe puts on
	// its client_reference_id, so a gateway can hand it on unchanged.
	Reference   string `json:"reference"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	// Description, at most 500 characters: what the payer sees at the processor.
	Description string `json:"description,omitempty"`
	// ReturnURL is required, CancelURL optional (Core uses ReturnURL for both): absolute URLs on THIS site.
	// Core refuses one on another host, because a payment flow that returns the payer anywhere is an open
	// redirect with a bank's page in the middle of it. An in-person session (Reader) needs neither.
	ReturnURL string `json:"return_url"`
	CancelURL string `json:"cancel_url,omitempty"`
	// Email and Locale are the payer's, if you know them (an address, a BCP 47 tag like "de" or "pt-BR").
	Email  string `json:"email,omitempty"`
	Locale string `json:"locale,omitempty"`
	// Fulfilment (FulfilmentPhysical, FulfilmentDigital, FulfilmentNone) and the payer's addresses, if you know
	// them: a processor's fraud checks read them, and PayPal's seller protection needs the shipping address.
	Fulfilment      string          `json:"fulfilment,omitempty"`
	BillingAddress  *PaymentAddress `json:"billing_address,omitempty"`
	ShippingAddress *PaymentAddress `json:"shipping_address,omitempty"`
	// Reader makes this an IN-PERSON session (v0.58.0, EXPERIMENTAL, paymentinperson.go): the id of one of the method's
	// Readers, where the gateway sends the amount for the payer to tap or insert a card. The method must list
	// SupportCardPresent — and a method that does takes no session without a reader. No return address, no Save, no
	// Credential.
	Reader string `json:"reader,omitempty"`
	// Credential is a delegated payment token an AI agent carries for its buyer (v0.20.0): the method must list its
	// type in CredentialTypes, and the gateway charges it on the spot. Core hands it to the gateway once and keeps
	// nothing of it. Send it only for an agent the site's owner lets buy (AgentBuy).
	Credential *PaymentCredential `json:"credential,omitempty"`
	// Save asks the gateway to keep the payer's method for later charges, under this mandate — what the payer read
	// and accepted (v0.30.0, paymentsaved.go). The method must list SupportSaveForLater. With Save, AmountMinor may be
	// 0: the payer only sets the method up (a pre-order paid at shipment, a card replaced). The resolved session
	// carries SavedMethod.
	Save *PaymentMandate `json:"save,omitempty"`
	// Capture is CaptureManual to have the processor HOLD the money for a later Payments.Capture (v0.58.0); "" or
	// CaptureAutomatic takes it at once. Manual only on a method that lists SupportManualCapture — Core refuses it on
	// any other — and never for a session that only keeps a method.
	Capture string `json:"capture,omitempty"`
	// Lines are what the payer is buying, for the processor's page to show (v0.58.0, paymentlines.go); Breakdown is
	// required with them and only with them. Optional: without lines the processor shows the one amount, as before.
	Lines     []PaymentLine     `json:"lines,omitempty"`
	Breakdown *PaymentBreakdown `json:"breakdown,omitempty"`
	// Agreement and Cycle name the renewal this payment is for when the PAYER pays it, present (v0.69.0, door D5,
	// EXPERIMENTAL): a renewal whose off-session charge was refused, paid on the shop's own pay page. Core's cycle, as in
	// PaymentChargeParams — the same one paid-or-deciding payment per consumer, agreement and cycle holds, so the payer's
	// payment and a dunning retry never both take money for one cycle: whichever comes second is refused 409, naming
	// the session holding it. Never with Save, Credential or Reader. Both empty: no cycle is held.
	Agreement string `json:"agreement,omitempty"`
	Cycle     int    `json:"cycle,omitempty"`
}

// Validate refuses what Core refuses without asking anything: a missing gateway, method or reference, an
// amount that is not positive, a currency ISO 4217 gives no minor unit, a return address that is not an
// absolute http(s) URL, a malformed email or locale, a NUL character in any text, and anything past its bound. What only Core can know —
// that the gateway offers the method in that currency, that the URLs are on this site — Core checks.
func (p PaymentSessionParams) Validate() error {
	switch {
	case strings.TrimSpace(p.Gateway) == "" || strings.TrimSpace(p.Method) == "":
		return fmt.Errorf("nilda: a payment names the gateway and the method the payer chose — see Payments.Methods")
	case strings.TrimSpace(p.Reference) == "":
		return fmt.Errorf("nilda: a payment needs a reference — your own id for what is being paid for")
	case utf8.RuneCountInString(p.Reference) > maxPaymentReference:
		return fmt.Errorf("nilda: a payment reference is at most %d characters", maxPaymentReference)
	case utf8.RuneCountInString(p.Description) > maxPaymentText:
		return fmt.Errorf("nilda: a payment description is at most %d characters", maxPaymentText)
	case !noNUL(p.Gateway, p.Method, p.Reference, p.Description, p.Email):
		return errNUL()
	}
	if err := validSessionAmount(p.AmountMinor, p.Currency, p.Save != nil); err != nil {
		return err
	}
	if p.Save != nil {
		if err := p.Save.Validate(); err != nil {
			return err
		}
		if !noNUL(p.Save.Text) {
			return errNUL()
		}
		if !strings.EqualFold(strings.TrimSpace(p.Save.Currency), strings.TrimSpace(p.Currency)) {
			return fmt.Errorf("nilda: a mandate is in the session's currency")
		}
		if p.Credential != nil {
			return fmt.Errorf("nilda: a delegated credential is charged once; it is not a method to keep")
		}
	}
	if p.Reader != "" {
		if err := validInPerson(p); err != nil {
			return err
		}
	}
	if err := validPayerURL("return_url", p.ReturnURL, p.Reader == ""); err != nil {
		return err
	}
	if err := validPayerURL("cancel_url", p.CancelURL, false); err != nil {
		return err
	}
	if p.Email != "" {
		if a, err := mail.ParseAddress(p.Email); err != nil || a.Address != p.Email || len(p.Email) > maxEmail {
			return fmt.Errorf("nilda: %q is not a plain email address", p.Email)
		}
	}
	if p.Locale != "" && !validLocale(p.Locale) {
		return fmt.Errorf("nilda: %q is not a language tag (\"de\", \"pt-BR\")", p.Locale)
	}
	if err := validFulfilment(p.Fulfilment); err != nil {
		return err
	}
	if err := validCapture(p.Capture, p.AmountMinor); err != nil {
		return err
	}
	if err := validSessionCycle(p); err != nil {
		return err
	}
	if err := validLines(p.AmountMinor, p.Lines, p.Breakdown); err != nil {
		return err
	}
	if p.Credential != nil {
		if err := p.Credential.Validate(); err != nil {
			return err
		}
	}
	for _, a := range []*PaymentAddress{p.BillingAddress, p.ShippingAddress} {
		if a != nil {
			if err := a.Validate(); err != nil {
				return err
			}
		}
	}
	return nil
}

// PaymentRefundParams is what a CONSUMER sends to give money back (Payments.CreateRefund).
type PaymentRefundParams struct {
	// AmountMinor may be less than the session's: a partial refund. Core refuses a refund that would take the
	// session's refunds — resolved and still in flight — past what was paid.
	AmountMinor int64 `json:"amount_minor"`
	// Reason, at most 500 characters, is kept on the refund for the site owner. A refund given because the payment was
	// fraud says exactly RefundReasonFraudulent: a gateway that can tell its processor (Stripe's reason=fraudulent,
	// which feeds the merchant's Radar block lists) does; any other reason is the owner's words only.
	Reason string `json:"reason,omitempty"`
}

// RefundReasonFraudulent is the refund reason that marks a refund given because the payment was fraud.
const RefundReasonFraudulent = "fraudulent"

// Validate refuses a refund that is not positive or whose reason is past its bound or holds a NUL.
func (p PaymentRefundParams) Validate() error {
	if p.AmountMinor <= 0 {
		return fmt.Errorf("nilda: a refund's amount_minor must be positive, got %d", p.AmountMinor)
	}
	if utf8.RuneCountInString(p.Reason) > maxPaymentText {
		return fmt.Errorf("nilda: a refund reason is at most %d characters", maxPaymentText)
	}
	if !noNUL(p.Reason) {
		return errNUL()
	}
	return nil
}

// PaymentResolution is what a GATEWAY reports when the processor says the money is there (Payments.Resolve):
// the amount and currency the PROCESSOR says it took, not the session's copied back. Core compares them, and
// a difference holds the session pending for a person (PaymentFailAmountMismatch).
type PaymentResolution struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	ProviderRef string `json:"provider_ref,omitempty"`
	// Saved is the method the processor kept, for a session with Save (v0.30.0): Core keeps its token and gives the
	// session its SavedMethod. A Save session resolved without it keeps nothing, and its consumer is told so.
	Saved *PaymentSaved `json:"saved,omitempty"`
	// Instrument is what the payer paid with, one of the five Instrument constants, or "" when the gateway does not
	// know (v0.39.0). A shop reads it for how long the money can still be claimed back: a bank debit for eight
	// weeks, a card for about four months.
	Instrument string `json:"instrument,omitempty"`
	// Risk is the processor's risk verdict on the payment (v0.58.0, EXPERIMENTAL, paymentrisk.go), or nil when the
	// gateway does not report one. Core keeps the first one reported on the session.
	Risk *PaymentRisk `json:"risk,omitempty"`
}

// The five instruments a gateway can name (PaymentResolution.Instrument).
const (
	InstrumentCard         = "card"
	InstrumentSEPADebit    = "sepa_debit"
	InstrumentBankTransfer = "bank_transfer"
	InstrumentWallet       = "wallet"
	InstrumentOther        = "other"
)

// validInstrument accepts "" and the five constants.
func validInstrument(v string) error {
	switch v {
	case "", InstrumentCard, InstrumentSEPADebit, InstrumentBankTransfer, InstrumentWallet, InstrumentOther:
		return nil
	}
	return fmt.Errorf("payment resolution: instrument %q is not one of card, sepa_debit, bank_transfer, wallet, other", v)
}

// Validate refuses a resolution with no currency ISO 4217 knows, or no positive amount — 0 only beside a kept method
// (a session that only set the method up).
func (r PaymentResolution) Validate() error {
	if err := validSessionAmount(r.AmountMinor, r.Currency, r.Saved != nil); err != nil {
		return err
	}
	if r.Saved != nil {
		if err := r.Saved.Validate(); err != nil {
			return err
		}
		if !noNUL(r.Saved.Label) {
			return errNUL()
		}
	}
	if err := validInstrument(r.Instrument); err != nil {
		return err
	}
	if err := validRisk(r.Risk); err != nil {
		return err
	}
	return validProviderRef(r.ProviderRef)
}

// PaymentRejection is what a GATEWAY reports when a session or a refund ended without money
// (Payments.Reject, Payments.RejectRefund).
type PaymentRejection struct {
	// FailureCode is one of the gateway's six: declined, cancelled, provider_unavailable, invalid_request,
	// expired, and authentication_required (a kept method's charge, v0.30.0).
	FailureCode string `json:"failure_code"`
	// FailureReason is why the processor declined (paymentreason.go, v0.91.0): one of PaymentFailureReasons, only
	// beside FailureCode declined, and none for a fraud verdict or a decline the processor did not explain. It counts on
	// a session only: a refund's rejection keeps none.
	FailureReason string `json:"failure_reason,omitempty"`
	// FailureMessage, at most 500 characters, is the processor's reason as a person can read it. It reaches
	// the site owner and the consumer; say "card declined", never a card number. It is a diagnostic for the owner:
	// what a payer reads comes from FailureCode and FailureReason, in their language.
	FailureMessage string `json:"failure_message,omitempty"`
	ProviderRef    string `json:"provider_ref,omitempty"`
}

// Validate refuses a code outside the gateway's six, a reason outside its set or beside any code but declined, and a
// message past its bound or holding a NUL.
func (r PaymentRejection) Validate() error {
	if err := validGatewayFailure(r.FailureCode); err != nil {
		return err
	}
	if err := validFailureReason(r.FailureCode, r.FailureReason); err != nil {
		return err
	}
	if utf8.RuneCountInString(r.FailureMessage) > maxPaymentText {
		return fmt.Errorf("nilda: a failure message is at most %d characters", maxPaymentText)
	}
	if !noNUL(r.FailureMessage) {
		return errNUL()
	}
	return validProviderRef(r.ProviderRef)
}

// PaymentDescribeResponse answers HookPaymentDescribe.
type PaymentDescribeResponse struct {
	Methods []PaymentMethod `json:"methods"`
}

// PaymentStartRequest is what HookPaymentStart carries. Core asks ONCE per session: an answer that does not
// arrive — a timeout, a crash — closes the session as rejected, provider_unavailable, and the consumer may offer
// the payer another try, which is a new session. Usually no money has moved (no payer has reached a processor's
// page), but a gateway that charges on the spot — a saved card — may have charged before its answer was lost:
// report that money anyway (Resolve). Core answers 409, since the session is closed, and records it for the
// owner to refund. Session.ID is still your idempotency key at the processor, so a retry inside your own
// StartPayment cannot open two checkouts for one session.
type PaymentStartRequest struct {
	Session PaymentSession `json:"session"`
	// Credential is the delegated payment token the consumer sent with the session (PaymentSessionParams.Credential),
	// of a type the method lists: charge it now and answer resolved, pending or rejected. It is here ONCE — Core keeps
	// nothing of it — so never store, log or echo it.
	Credential *PaymentCredential `json:"credential,omitempty"`
	// Saved is the token of the kept method to charge, the payer absent (Session.ChargedSaved): charge it now and
	// answer resolved, pending or rejected (SavedMethodPayer). Never store, log or echo it.
	Saved *PaymentSavedToken `json:"saved,omitempty"`
}

// PaymentStartResult is a gateway's answer to HookPaymentStart.
type PaymentStartResult struct {
	// Status is redirected (send the payer to RedirectURL, or hand ClientAction to your own script on the payer's
	// page), pending, resolved (settled on the spot) or rejected (with FailureCode).
	Status      string `json:"status"`
	RedirectURL string `json:"redirect_url,omitempty"`
	// ClientAction is what your own script on the payer's page needs to go on (v0.58.0, EXPERIMENTAL): a PaymentIntent's
	// client secret for stripe.handleNextAction, a PayPal order id for the buttons. Only with redirected; a redirected
	// answer carries it, a RedirectURL, or both.
	ClientAction ClientAction `json:"client_action,omitempty"`
	ProviderRef  string       `json:"provider_ref,omitempty"`
	// ExpiresAt is when the processor gives up on its page, if it says; Core closes the session then.
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	FailureCode string     `json:"failure_code,omitempty"`
	// FailureReason is why the processor declined (paymentreason.go, v0.91.0): only with rejected and FailureCode
	// declined.
	FailureReason  string `json:"failure_reason,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
}

// PaymentRefundRequest is what HookPaymentRefund carries. Refund.ID is your idempotency key at the processor.
type PaymentRefundRequest struct {
	Refund  PaymentRefund  `json:"refund"`
	Session PaymentSession `json:"session"`
}

// PaymentRefundResult is a gateway's answer to HookPaymentRefund: resolved, rejected (with FailureCode), or
// pending — the processor will say later, and you report it with Payments.ResolveRefund or RejectRefund.
type PaymentRefundResult struct {
	Status         string `json:"status"`
	ProviderRef    string `json:"provider_ref,omitempty"`
	FailureCode    string `json:"failure_code,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
}

// PaymentConfirmRequest is what HookPaymentConfirm carries to a consumer.
type PaymentConfirmRequest struct {
	Session PaymentSession `json:"session"`
}

// PaymentConfirmResult is a consumer's answer to HookPaymentConfirm, and what Payments.Confirm returns to the
// gateway. Reason, when Proceed is false, is shown to the PAYER.
type PaymentConfirmResult struct {
	Proceed bool   `json:"proceed"`
	Reason  string `json:"reason,omitempty"`
}

// PaymentSessionUpdate is what HookPaymentSessionUpdated carries.
type PaymentSessionUpdate struct {
	Session PaymentSession `json:"session"`
}

// PaymentRefundUpdate is what HookPaymentRefundUpdated carries.
type PaymentRefundUpdate struct {
	Refund  PaymentRefund  `json:"refund"`
	Session PaymentSession `json:"session"`
}

// PaymentGateway is what a gateway implements. Three short calls: nothing here waits for a payer.
type PaymentGateway interface {
	// DescribePayments lists the methods this gateway offers, as it is configured right now. A gateway with
	// no keys yet offers none, rather than methods that fail.
	DescribePayments(ctx context.Context) ([]PaymentMethod, error)
	// StartPayment begins one session at the processor and answers fast: create the processor's session,
	// return its page. A processor you cannot reach is a result — rejected, PaymentFailProviderUnavailable —
	// not an error (see that constant for why).
	StartPayment(ctx context.Context, s PaymentSession) (PaymentStartResult, error)
	// RefundPayment asks the processor to give money back.
	RefundPayment(ctx context.Context, r PaymentRefund, s PaymentSession) (PaymentRefundResult, error)
}

// CredentialPayer is a gateway that charges a DELEGATED payment credential on the spot (v0.20.0): an AI agent paying
// for its buyer with a token the buyer's wallet granted it (CredentialStripeSPT). List the types on the method
// (PaymentMethod.CredentialTypes); Core hands the credential over once, here. Answer resolved when the processor took
// the money, pending when it is still deciding, rejected (declined, expired, invalid_request) when it will not — there
// is no page to redirect to. An answer you did not get is PENDING too, never "nothing was charged": the charge may have been
// made. Core does not hand the credential over again: a PaymentSyncer is asked what became of the session. Never store, log
// or echo the token.
type CredentialPayer interface {
	StartPaymentWithCredential(ctx context.Context, s PaymentSession, c PaymentCredential) (PaymentStartResult, error)
}

// PaymentGatewayPlugin is a whole gateway plugin: a Handler — whose Init keeps the *Core, reads the
// processor's keys and starts the route its webhook arrives on — that is also a PaymentGateway.
type PaymentGatewayPlugin interface {
	Handler
	PaymentGateway
}

// ServePaymentGateway is Serve for a gateway. Serve would do the same work; what this adds is the COMPILER'S
// check that g is a PaymentGateway — a method whose signature is one character off (a *PaymentSession where a
// PaymentSession belongs) leaves a plugin Serve cannot recognise as a gateway, so it is never asked.
func ServePaymentGateway(g PaymentGatewayPlugin) { Serve(g) }

// PaymentConsumer is what a plugin that takes payments implements.
type PaymentConsumer interface {
	// ConfirmPayment is the last check before a gateway that asks (Payments.Confirm) takes the money: is the
	// stock still there, is the price still the price. Answer from your own state, fast. Proceed false
	// rejects the session with your Reason; an error means you could not decide, and the gateway asks again.
	ConfirmPayment(ctx context.Context, s PaymentSession) (PaymentConfirmResult, error)
	// PaymentUpdated is told every change of a session you created. Core repeats it until you return nil,
	// so it must be safe to receive twice: key what you do by (s.ID, s.Status), never by arrival.
	PaymentUpdated(ctx context.Context, s PaymentSession) error
	// RefundUpdated is told every change of a refund you asked for — the same promise, the same rule.
	RefundUpdated(ctx context.Context, r PaymentRefund, s PaymentSession) error
}

// DispatchPaymentGatewayHook answers one gateway hook with g, and reports whether it was one. Serve calls it
// for any Handler that is a PaymentGateway; nildatest.Payments calls it to drive yours exactly as Core does.
//
// It CHECKS both directions, once, so every gateway has the same guarantee: a session with no id, no positive
// amount or no currency the standard knows is refused before a processor sees it, and an answer Core could not
// act on — a redirect with nowhere to go, a rejection without one of the five codes, a method with no key or
// two with one — is an error here rather than a session stuck in a state nobody can read.
func DispatchPaymentGatewayHook(ctx context.Context, _ *Core, g PaymentGateway, hook string, payload []byte) (out []byte, handled bool, err error) {
	switch hook {
	case HookPaymentDescribe:
		methods, err := g.DescribePayments(ctx)
		if err != nil {
			return nil, true, err
		}
		if methods == nil {
			methods = []PaymentMethod{} // a list, never null
		}
		if err := validMethods(methods); err != nil {
			return nil, true, err
		}
		// A method that says it holds money belongs to a gateway that can be asked to capture it: listed by any other,
		// every manual session through it would be a hold nobody can take.
		if _, capturer := g.(PaymentCapturer); !capturer {
			for _, m := range methods {
				if Supports(m.Supports, SupportManualCapture) {
					return nil, true, fmt.Errorf("nilda: payment.describe: method %q supports %s, and this gateway "+
						"does not implement PaymentCapturer — nothing could take what it holds", m.Key, SupportManualCapture)
				}
				if Supports(m.Supports, SupportEndSession) {
					return nil, true, fmt.Errorf("nilda: payment.describe: method %q supports %s, and this gateway "+
						"does not implement PaymentCapturer — nothing could end its page", m.Key, SupportEndSession)
				}
				// The till's cancel is a void: a payment left waiting at a reader must be one the gateway can call off.
				if Supports(m.Supports, SupportCardPresent) {
					return nil, true, fmt.Errorf("nilda: payment.describe: method %q supports %s, and this gateway "+
						"does not implement PaymentCapturer — nothing could call off a payment waiting at a reader", m.Key,
						SupportCardPresent)
				}
			}
		}
		// A method that charges a kept method for a payer who is there belongs to a gateway that charges kept methods.
		if _, payer := g.(SavedMethodPayer); !payer {
			for _, m := range methods {
				if Supports(m.Supports, SupportPresentCharge) {
					return nil, true, fmt.Errorf("nilda: payment.describe: method %q supports %s, and this gateway "+
						"does not implement SavedMethodPayer — nothing could charge what it keeps", m.Key, SupportPresentCharge)
				}
			}
		}
		// A method whose open sessions can be re-priced belongs to a gateway that can be asked to re-price one.
		if _, repricer := g.(PaymentRepricer); !repricer {
			for _, m := range methods {
				if Supports(m.Supports, SupportReprice) {
					return nil, true, fmt.Errorf("nilda: payment.describe: method %q supports %s, and this gateway "+
						"does not implement PaymentRepricer — nothing could change its order's amount", m.Key, SupportReprice)
				}
			}
		}
		b, err := json.Marshal(PaymentDescribeResponse{Methods: methods})
		return b, true, err

	case HookPaymentStart:
		var in PaymentStartRequest
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.start payload: %w", err)
		}
		if err := validSession(in.Session); err != nil {
			return nil, true, err
		}
		var res PaymentStartResult
		var err error
		if in.Saved != nil {
			// A kept method goes to a gateway that charges one (SavedMethodPayer); Core sends one only to the gateway
			// that kept it, so any other is a gateway that changed under it, and the charge is refused, not guessed.
			sp, ok := g.(SavedMethodPayer)
			if !ok {
				res = PaymentStartResult{Status: PaymentRejected, FailureCode: PaymentFailInvalidRequest,
					FailureMessage: "this gateway does not charge a kept payment method"}
			} else if strings.TrimSpace(in.Saved.Token) == "" {
				return nil, true, fmt.Errorf("nilda: payment.start carried a kept method with no token")
			} else {
				res, err = sp.StartPaymentWithSaved(ctx, in.Session, in.Saved.Token)
			}
		} else if in.Credential != nil {
			// A delegated credential goes to a gateway that charges one (CredentialPayer); any other answers the
			// session rejected, as a method that does not take it would be refused by Core before it got here.
			cp, ok := g.(CredentialPayer)
			if !ok {
				res = PaymentStartResult{Status: PaymentRejected, FailureCode: PaymentFailInvalidRequest,
					FailureMessage: "this gateway does not charge a delegated payment credential"}
			} else if err = in.Credential.Validate(); err == nil {
				res, err = cp.StartPaymentWithCredential(ctx, in.Session, *in.Credential)
			}
		} else {
			res, err = g.StartPayment(ctx, in.Session)
		}
		if err != nil {
			return nil, true, err
		}
		if err := validStart(res); err != nil {
			return nil, true, err
		}
		b, err := json.Marshal(res)
		return b, true, err

	case HookPaymentForget:
		var in PaymentForgetRequest
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.saved.forget payload: %w", err)
		}
		sp, ok := g.(SavedMethodPayer)
		if !ok {
			return nil, true, fmt.Errorf("nilda: this gateway keeps no payment methods")
		}
		if strings.TrimSpace(in.Token) == "" {
			return nil, true, fmt.Errorf("nilda: payment.saved.forget carried no token")
		}
		if err := sp.ForgetSaved(ctx, in.Token); err != nil {
			return nil, true, err
		}
		return []byte("{}"), true, nil

	case HookPaymentRefund:
		var in PaymentRefundRequest
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.refund payload: %w", err)
		}
		if in.Refund.ID == "" || in.Refund.AmountMinor <= 0 {
			return nil, true, fmt.Errorf("nilda: payment.refund: a refund needs an id and a positive amount")
		}
		if err := validSession(in.Session); err != nil {
			return nil, true, err
		}
		res, err := g.RefundPayment(ctx, in.Refund, in.Session)
		if err != nil {
			return nil, true, err
		}
		if err := validRefundResult(res); err != nil {
			return nil, true, err
		}
		b, err := json.Marshal(res)
		return b, true, err

	case HookPaymentSync:
		syncer, is := g.(PaymentSyncer)
		if !is {
			return nil, false, nil // not a syncer: Serve never subscribed it, and Core never sends it
		}
		var in PaymentSyncRequest
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.sync payload: %w", err)
		}
		if err := validSession(in.Session); err != nil {
			return nil, true, err
		}
		if err := syncer.SyncPayment(ctx, in.Session); err != nil {
			return nil, true, err
		}
		return []byte(`{}`), true, nil

	case HookPaymentCapture, HookPaymentVoid:
		return dispatchCaptureHook(ctx, g, hook, payload)

	case HookPaymentReprice:
		return dispatchRepriceHook(ctx, g, payload)
	}
	return nil, false, nil
}

// DispatchPaymentConsumerHook answers one consumer hook with c, and reports whether it was one. Serve calls it
// for any Handler that is a PaymentConsumer.
func DispatchPaymentConsumerHook(ctx context.Context, _ *Core, c PaymentConsumer, hook string, payload []byte) (out []byte, handled bool, err error) {
	switch hook {
	case HookPaymentConfirm:
		var in PaymentConfirmRequest
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.session.confirm payload: %w", err)
		}
		res, err := c.ConfirmPayment(ctx, in.Session)
		if err != nil {
			return nil, true, err
		}
		b, err := json.Marshal(res)
		return b, true, err

	case HookPaymentSessionUpdated:
		var in PaymentSessionUpdate
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.session.updated payload: %w", err)
		}
		if err := c.PaymentUpdated(ctx, in.Session); err != nil {
			return nil, true, err
		}
		return []byte(`{}`), true, nil

	case HookPaymentRefundUpdated:
		var in PaymentRefundUpdate
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.refund.updated payload: %w", err)
		}
		if err := c.RefundUpdated(ctx, in.Refund, in.Session); err != nil {
			return nil, true, err
		}
		return []byte(`{}`), true, nil

	case HookPaymentDisputeUpdated:
		dc, is := c.(PaymentDisputeConsumer)
		if !is {
			return nil, false, nil // does not take dispute news: Serve never subscribed it
		}
		var in PaymentDisputeUpdate
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.dispute.updated payload: %w", err)
		}
		if err := dc.DisputeUpdated(ctx, in.Dispute, in.Session); err != nil {
			return nil, true, err
		}
		return []byte(`{}`), true, nil

	case HookPaymentSavedUpdated:
		w, is := c.(SavedMethodWatcher)
		if !is {
			return nil, false, nil // does not watch its kept methods: Serve never subscribed it
		}
		var in PaymentSavedUpdate
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: payment.saved.updated payload: %w", err)
		}
		if strings.TrimSpace(in.Method.ID) == "" {
			return nil, true, fmt.Errorf("nilda: payment.saved.updated names the kept method")
		}
		if err := w.SavedMethodUpdated(ctx, in); err != nil {
			return nil, true, err
		}
		return []byte(`{}`), true, nil
	}
	return nil, false, nil
}

// The bounds on what a plugin sends. The reference's is Stripe's own bound on client_reference_id; the email
// and locale bounds are the standards' (RFC 5321's 254-octet address, RFC 5646's 35-character tag); the rest
// are Nilda's choice. Core holds the same numbers.
const (
	maxPaymentReference = 200
	maxPaymentText      = 500
	maxProviderRef      = 255
	maxPayerURL         = 2048
	maxEmail            = 254
	maxLocale           = 35
)

// validSessionAmount is validAmount, but 0 is allowed where only a method is kept (setupOnly).
func validSessionAmount(minor int64, currency string, setupOnly bool) error {
	if minor == 0 && setupOnly {
		if _, ok := MinorUnits(currency); !ok {
			return fmt.Errorf("nilda: %q is not a currency ISO 4217 gives a minor unit to", currency)
		}
		return nil
	}
	return validAmount(minor, currency)
}

func validAmount(minor int64, currency string) error {
	if minor <= 0 {
		return fmt.Errorf("nilda: a payment's amount_minor must be positive, got %d", minor)
	}
	if _, ok := MinorUnits(currency); !ok {
		return fmt.Errorf("nilda: %q is not a currency ISO 4217 gives a minor unit to", currency)
	}
	return nil
}

func validPayerURL(field, raw string, required bool) error {
	if raw == "" && !required {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(raw) > maxPayerURL {
		return fmt.Errorf("nilda: %s must be an absolute http(s) URL, got %q", field, raw)
	}
	return nil
}

func validLocale(tag string) bool {
	if len(tag) > maxLocale {
		return false
	}
	for _, part := range strings.Split(tag, "-") {
		if part == "" || len(part) > 8 {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				return false
			}
		}
	}
	return true
}

func validProviderRef(ref string) error {
	if len(ref) > maxProviderRef {
		return fmt.Errorf("nilda: a provider_ref is at most %d bytes", maxProviderRef)
	}
	if !noNUL(ref) {
		return errNUL()
	}
	return nil
}

// noNUL reports whether none of vals holds a NUL character — Core's rule for every payment text (its validate.go):
// Postgres keeps one in neither text nor jsonb, so a value that passed every bound would reach the database and come
// back as a 500.
func noNUL(vals ...string) bool {
	for _, v := range vals {
		if strings.IndexByte(v, 0) >= 0 {
			return false
		}
	}
	return true
}

// errNUL is Core's refusal of a NUL, in Core's words.
func errNUL() error {
	return fmt.Errorf("nilda: text in a payment may not hold a NUL character")
}

func validGatewayFailure(code string) error {
	for _, c := range gatewayFailureCodes {
		if c == code {
			return nil
		}
	}
	return fmt.Errorf("nilda: failure code %q is not one a gateway reports: %s", code,
		strings.Join(gatewayFailureCodes, ", "))
}

// validMethods refuses a describe answer a payer could not choose from: a method with no key or no label, two
// with one key (a session names its method by key), a currency ISO 4217 does not price, and a NUL in any of its
// text — its key, label, description, test hints, capabilities and credential types (Core's validMethods).
func validMethods(methods []PaymentMethod) error {
	seen := map[string]bool{}
	for _, m := range methods {
		switch {
		case strings.TrimSpace(m.Key) == "" || strings.TrimSpace(m.Label) == "":
			return fmt.Errorf("nilda: payment.describe answered a method with no key or no label: %+v", m)
		case seen[m.Key]:
			return fmt.Errorf("nilda: payment.describe answered two methods keyed %q; a session names one by its key", m.Key)
		case !noNUL(m.Key, m.Label, m.Description):
			return fmt.Errorf("nilda: payment.describe: method %q: %w", m.Key, errNUL())
		}
		seen[m.Key] = true
		for _, hint := range m.TestHint {
			if !noNUL(hint) {
				return fmt.Errorf("nilda: payment.describe: method %q's test hint: %w", m.Key, errNUL())
			}
		}
		for _, ct := range m.CredentialTypes {
			if !noNUL(ct) {
				return fmt.Errorf("nilda: payment.describe: method %q's credential type: %w", m.Key, errNUL())
			}
		}
		for _, sup := range m.Supports {
			if sup == "" || len(sup) > 64 || strings.ContainsAny(sup, " \t\n,\x00") {
				return fmt.Errorf("nilda: payment.describe: method %q supports %q, which is not a capability token", m.Key, sup)
			}
		}
		for _, c := range m.Currencies {
			if _, ok := MinorUnits(c); !ok {
				return fmt.Errorf("nilda: payment.describe: method %q takes %q, which is not a currency ISO 4217 prices", m.Key, c)
			}
		}
		if err := validReaders(m); err != nil {
			return err
		}
		if err := validExpress(m); err != nil {
			return err
		}
		if err := validMarks(m.Marks); err != nil {
			return fmt.Errorf("nilda: payment.describe: method %q: %w", m.Key, err)
		}
		if err := validCurrencyDigits(m.CurrencyDigits); err != nil {
			return fmt.Errorf("nilda: payment.describe: method %q: %w", m.Key, err)
		}
	}
	return nil
}

func validSession(s PaymentSession) error {
	if s.ID == "" {
		return fmt.Errorf("nilda: a payment session with no id cannot be matched to its outcome")
	}
	return validSessionAmount(s.AmountMinor, s.Currency, s.Save != nil)
}

func validStart(r PaymentStartResult) error {
	switch r.Status {
	case PaymentRedirected:
		// Somewhere to go on: the processor's page, or what the gateway's own script on the payer's page needs.
		if r.RedirectURL == "" && r.ClientAction == "" {
			return fmt.Errorf("nilda: payment.start answered redirected with neither a redirect_url for the payer nor " +
				"a client_action for the gateway's own script — the payer would have nowhere to go")
		}
		if err := validPayerURL("redirect_url", r.RedirectURL, false); err != nil {
			return fmt.Errorf("nilda: payment.start answered redirected, and %w", err)
		}
	case PaymentPending, PaymentResolved:
	case PaymentRejected:
		if err := validGatewayFailure(r.FailureCode); err != nil {
			return fmt.Errorf("nilda: payment.start answered rejected: %w", err)
		}
	default:
		return fmt.Errorf("nilda: payment.start answered status %q; it answers redirected, pending, resolved or rejected", r.Status)
	}
	if r.FailureReason != "" && r.Status != PaymentRejected {
		return fmt.Errorf("nilda: payment.start answered %s with a failure reason; only a rejected payment has one", r.Status)
	}
	if err := validFailureReason(r.FailureCode, r.FailureReason); err != nil {
		return fmt.Errorf("nilda: payment.start answered rejected: %w", err)
	}
	if r.ClientAction != "" && r.Status != PaymentRedirected {
		return fmt.Errorf("nilda: payment.start answered %s with a client_action; only a redirected payment waits on the "+
			"payer's page", r.Status)
	}
	if err := validClientAction(r.ClientAction); err != nil {
		return err
	}
	if utf8.RuneCountInString(r.FailureMessage) > maxPaymentText {
		return fmt.Errorf("nilda: a failure message is at most %d characters", maxPaymentText)
	}
	if !noNUL(r.FailureMessage) {
		return errNUL()
	}
	return validProviderRef(r.ProviderRef)
}

func validRefundResult(r PaymentRefundResult) error {
	switch r.Status {
	case RefundPending, RefundResolved:
	case RefundRejected:
		if err := validGatewayFailure(r.FailureCode); err != nil {
			return fmt.Errorf("nilda: payment.refund answered rejected: %w", err)
		}
	default:
		return fmt.Errorf("nilda: payment.refund answered status %q; it answers pending, resolved or rejected", r.Status)
	}
	if utf8.RuneCountInString(r.FailureMessage) > maxPaymentText {
		return fmt.Errorf("nilda: a failure message is at most %d characters", maxPaymentText)
	}
	if !noNUL(r.FailureMessage) {
		return errNUL()
	}
	return validProviderRef(r.ProviderRef)
}

// TestHintFor is a test hint in lang, or in English when it has none in lang; "" when there is no hint at all.
func TestHintFor(hint map[string]string, lang string) string {
	if h := hint[lang]; h != "" {
		return h
	}
	return hint["en"]
}
