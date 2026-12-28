package nilda

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// A PAYMENT METHOD KEPT FOR LATER (v0.30.0): a subscription's next charge, a pre-order charged when it ships, a card
// the payer updates. The market's way (Shopify's customer payment methods, WooCommerce's tokens, Stripe's
// setup_future_usage=off_session, PayPal's vault): the PAYER is present once — at a session that carries Save, the
// MANDATE they accepted, and where their bank asks for strong customer authentication — and every later charge is
// merchant-initiated, with nobody at the processor's page.
//
// Three parties, as for every payment, and the token never reaches the consumer:
//
//	CONSUMER  sends a session with Save (PaymentSessionParams.Save); hears the session resolved with SavedMethod, the
//	          id Core gave the method; later charges it (Payments.ChargeSaved) and forgets it (ForgetSavedMethod).
//	CORE      keeps the gateway's token for the method, encrypted, with the mandate and the session it came from;
//	          hands the token to the gateway for each charge; forgets it when asked or when the payer is erased.
//	GATEWAY   at a Save session, asks its processor to keep the method; reports it with the resolution
//	          (PaymentResolution.Saved); charges it when Core hands it over (SavedMethodPayer); lets go of it at
//	          the processor when Core forgets it.
//
// A method offers this only when it lists SupportSaveForLater: a consumer offers a subscription, or a pre-order
// paid at shipment, only through such a method — never a promise its gateway cannot keep.

// SupportSaveForLater: the method can keep the payer's method for charges the payer is not present for.
const SupportSaveForLater = "save_for_later"

// SupportPresentCharge: the method can keep the payer's method for one charge THE PAYER STARTS (MandatePostPurchase,
// EXPERIMENTAL): they agreed at the checkout, and press a button on the consumer's page minutes later. Core
// refuses a session that would keep a method under such a mandate, and the charge, where the method does not list it; a
// consumer never offers the box there. It says nothing of SupportSaveForLater, and SupportSaveForLater nothing of it: a
// customer-initiated charge of a stored credential is another kind to a processor than a merchant-initiated one.
const SupportPresentCharge = "present_charge"

// PaymentFailAuthenticationRequired — a gateway's code for a charge of a saved method that the payer's bank will take
// only with the payer present (strong customer authentication). Not a decline: the consumer sends the payer a link
// to pay on-session, and keeps the method.
const PaymentFailAuthenticationRequired = "authentication_required"

// HookPaymentForget asks a GATEWAY that implements SavedMethodPayer to let go of a kept method at its processor:
// PaymentForgetRequest in, {} out.
const HookPaymentForget = "payment.saved.forget"

// What a mandate is for: PaymentMandate.Purpose.
const (
	MandateSubscription = "subscription" // charges every Interval
	MandatePreOrder     = "pre_order"    // one charge, when the goods ship
	MandateUpdate       = "update"       // the payer replaces the method a mandate already covers
	// MandatePostPurchase (EXPERIMENTAL) — one charge the payer starts themselves, present, within
	// PaymentMandate.WindowMinutes of the payment the method was kept at: an offer taken on the page after the order. It
	// is customer-initiated (PaymentSession.PayerPresent, never OffSession), and Core forgets the method when the window
	// ends; no update replaces it.
	MandatePostPurchase = "post_purchase"
	// MandateTrial (EXPERIMENTAL) — one charge, after the payer kept goods sent to them on trial (try before you buy). The
	// consumer starts it with the payer absent, on a day the agreement's text names or once the trial is over: a pre-order's
	// rules (one charge, no interval, OffSessionUnscheduled, SupportSaveForLater), for an agreement that is not "when the
	// goods ship". Nothing ends it but its consumer or the payer: a trial may take weeks. A replaced card (MandateUpdate)
	// shares the one charge.
	MandateTrial = "trial"
)

// MaxMandateWindow is the longest PaymentMandate.WindowMinutes: an offer on the page after an order, not a card on file.
const MaxMandateWindow = 60

// WHICH KIND OF MERCHANT-INITIATED CHARGE a kept method's charge is (PaymentSession.OffSession, v0.58.0; commerce's
// door D5). The card schemes' stored-credential rules name two kinds a merchant starts with the payer absent, and each
// processor asks which one it is: Stripe's off_session takes "recurring" or "one_off" (docs.stripe.com/api/
// payment_intents/create, read 2026-11-05), PayPal's card stored_credential.payment_type RECURRING or UNSCHEDULED (Orders
// v2 schema 2.36, read 2026-11-05: payment_type exists only on a card's stored credential — a PayPal wallet's has
// payment_initiator, usage and usage_pattern, which must match its setup token, so a wallet's kind is not sent yet,
// plugin-paypal's open item P-13), Adyen's recurringProcessingModel Subscription or UnscheduledCardOnFile. Both are out of strong customer authentication's
// scope when they stay inside the mandate the payer authenticated (PSD2; EBA Q&A 2018_4031): the processor flags them
// so, and the payer's bank may still ask for the payer (PaymentFailAuthenticationRequired).
const (
	// OffSessionRecurring — on a schedule the payer agreed to: a subscription's renewal. Stripe: off_session=recurring.
	OffSessionRecurring = "recurring"
	// OffSessionUnscheduled — at a moment the agreement names an event for, not a date: a pre-order charged when it
	// ships. Stripe: off_session=one_off.
	OffSessionUnscheduled = "unscheduled"
)

// OffSessionOf is the kind of every charge under m, from what the agreement is FOR — never from an interval the
// consumer chose to write (review 2026-11-05): a subscription's charges are recurring, a pre-order's and a trial's unscheduled, and an
// update's are the kind of the agreement it replaces — a post-purchase charge is none ("": the payer starts it,
// PaymentSession.PayerPresent) — replaced, which Core reads from the kept method m.Replaces
// names. An update kept before it named one (replaced "") is read by its interval, the rhythm Core holds its charges
// to. Core stamps it on each charge's session from the mandate it keeps; no consumer sets it.
func OffSessionOf(m PaymentMandate, replaced string) string {
	if m.Purpose == MandatePostPurchase {
		return "" // not merchant-initiated at all: the payer pressed the button (PaymentSession.PayerPresent)
	}
	if m.Purpose == MandateTrial {
		return OffSessionUnscheduled // once the goods sent on trial were kept
	}
	switch m.Purpose {
	case MandateSubscription:
		return OffSessionRecurring
	case MandatePreOrder:
		return OffSessionUnscheduled
	}
	if replaced == OffSessionRecurring || replaced == OffSessionUnscheduled {
		return replaced
	}
	if m.Interval != "" {
		return OffSessionRecurring
	}
	return OffSessionUnscheduled
}

// Mandate intervals: PaymentMandate.Interval.
const (
	IntervalDay   = "day"
	IntervalWeek  = "week"
	IntervalMonth = "month"
	IntervalYear  = "year"
)

const (
	maxMandateText  = 4000 // the agreement as the payer read it
	maxSavedToken   = 1024 // a processor's token for a kept method
	maxSavedLabel   = 100  // "Visa •••• 4242, 12/28"
	maxIntervalStep = 365  // every 1 to 365 intervals
)

// PaymentMandate is what the payer agreed to when their method was kept — the record the card schemes and PSD2 ask a
// merchant to keep (consent to later charges, their amount or how it is set, the currency, the timing and frequency).
// Core stores it with the method, unchanged, for the method's life.
type PaymentMandate struct {
	// Purpose is MandateSubscription, MandatePreOrder, MandateUpdate, MandatePostPurchase or MandateTrial.
	Purpose string `json:"purpose"`
	// Text is the agreement exactly as the payer read it before they accepted: at most 4000 characters.
	Text string `json:"text"`
	// AmountMinor is each later charge, in Currency; 0 when it varies — then AmountRule says how it is set and
	// MaxAmountMinor is the most one charge may be. Core refuses a charge above the one or the other: the payer agreed
	// to this much and no more.
	AmountMinor    int64  `json:"amount_minor,omitempty"`
	AmountRule     string `json:"amount_rule,omitempty"`
	MaxAmountMinor int64  `json:"max_amount_minor,omitempty"`
	Currency       string `json:"currency"`
	// Interval and IntervalCount are a subscription's rhythm (every IntervalCount Intervals); never on a pre-order's
	// one later charge (v0.58.0). An update names one exactly when the agreement it replaces is a recurring one.
	Interval      string `json:"interval,omitempty"`
	IntervalCount int    `json:"interval_count,omitempty"`
	// Replaces is, on an update (and only there), the kept method — its PaymentSession.SavedMethod — whose agreement
	// this one replaces (v0.58.0): one of yours, which Core checks. The update's charges are of that agreement's kind
	// (OffSessionOf).
	Replaces string `json:"replaces,omitempty"`
	// WindowMinutes is, on a post-purchase mandate (and only there), how long after the method was kept its one charge may
	// be made: 1 to MaxMandateWindow, the time the agreement's text names (EXPERIMENTAL). It runs from the moment
	// the payment brought the method, not from the session's creation: a payer may take a while on the processor's page.
	WindowMinutes int `json:"window_minutes,omitempty"`
}

// Validate refuses a mandate that does not record what the payer agreed to.
func (m PaymentMandate) Validate() error {
	switch m.Purpose {
	case MandateSubscription, MandatePreOrder, MandateUpdate, MandatePostPurchase, MandateTrial:
	default:
		return fmt.Errorf("nilda: a mandate's purpose is %s, %s, %s, %s or %s", MandateSubscription, MandatePreOrder, MandateUpdate, MandatePostPurchase, MandateTrial)
	}
	if strings.TrimSpace(m.Text) == "" || utf8.RuneCountInString(m.Text) > maxMandateText {
		return fmt.Errorf("nilda: a mandate carries the agreement the payer read, 1 to %d characters", maxMandateText)
	}
	if _, ok := MinorUnits(m.Currency); !ok {
		return fmt.Errorf("nilda: %q is not a currency ISO 4217 gives a minor unit to", m.Currency)
	}
	if m.AmountMinor < 0 || m.MaxAmountMinor < 0 {
		return fmt.Errorf("nilda: a mandate's amount cannot be negative")
	}
	if m.AmountMinor == 0 && (strings.TrimSpace(m.AmountRule) == "" || m.MaxAmountMinor == 0) {
		return fmt.Errorf("nilda: a mandate names each charge's amount, or the rule that sets it and the most one charge may be")
	}
	if utf8.RuneCountInString(m.AmountRule) > maxPaymentText {
		return fmt.Errorf("nilda: a mandate's amount rule is at most %d characters", maxPaymentText)
	}
	// What decides the charges' kind (OffSessionOf) is the purpose, so a new mandate's other fields cannot say otherwise
	// (v0.58.0, review 2026-11-05). A mandate Core kept before this rule is read as it was kept, never refused.
	switch {
	case m.Purpose == MandatePreOrder && (m.Interval != "" || m.IntervalCount != 0):
		return fmt.Errorf("nilda: a pre-order's agreement is one charge when it ships; it names no interval")
	case m.Purpose == MandateTrial && (m.Interval != "" || m.IntervalCount != 0):
		return fmt.Errorf("nilda: a trial's agreement is one charge once the goods are kept; it names no interval")
	case m.Purpose == MandatePostPurchase && (m.Interval != "" || m.IntervalCount != 0):
		return fmt.Errorf("nilda: a post-purchase agreement is one charge the payer starts; it names no interval")
	case m.Purpose == MandatePostPurchase && (m.WindowMinutes < 1 || m.WindowMinutes > MaxMandateWindow):
		return fmt.Errorf("nilda: a post-purchase agreement says how long it stands, 1 to %d minutes", MaxMandateWindow)
	case m.Purpose != MandatePostPurchase && m.WindowMinutes != 0:
		return fmt.Errorf("nilda: only a post-purchase agreement ends after some minutes")
	case m.Purpose == MandateUpdate && strings.TrimSpace(m.Replaces) == "":
		return fmt.Errorf("nilda: an update names the kept payment method whose agreement it replaces")
	case m.Purpose != MandateUpdate && m.Replaces != "":
		return fmt.Errorf("nilda: only an update replaces a kept payment method's agreement")
	case len(m.Replaces) > maxProviderRef || !noNUL(m.Replaces):
		return fmt.Errorf("nilda: a kept payment method's id is at most %d bytes, with no NUL", maxProviderRef)
	}
	switch m.Interval {
	case "":
		if m.Purpose == MandateSubscription {
			return fmt.Errorf("nilda: a subscription's mandate names its interval")
		}
		if m.IntervalCount != 0 {
			return fmt.Errorf("nilda: a mandate with no interval has no interval count")
		}
	case IntervalDay, IntervalWeek, IntervalMonth, IntervalYear:
		if m.IntervalCount < 1 || m.IntervalCount > maxIntervalStep {
			return fmt.Errorf("nilda: a mandate's interval count is 1 to %d", maxIntervalStep)
		}
	default:
		return fmt.Errorf("nilda: a mandate's interval is %s, %s, %s or %s", IntervalDay, IntervalWeek, IntervalMonth, IntervalYear)
	}
	return nil
}

// PaymentSaved is what a GATEWAY reports, with the resolution of a Save session, about the method its processor
// kept (PaymentResolution.Saved).
type PaymentSaved struct {
	// Token is what the gateway needs to charge the method again — its processor's ids ("cus_…/pm_…", a vault id).
	// Core keeps it encrypted, hands it back only to this gateway, and never shows it to anyone.
	Token string `json:"token"`
	// Label is how a person recognises the method: "Visa •••• 4242, 12/28", "PayPal (a…@example.com)". Never a full
	// card number.
	Label string `json:"label"`
	// ExpiresAt is when the method stops working, if the processor says (a card's expiry).
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Validate refuses a kept method with no token or past its bounds.
func (s PaymentSaved) Validate() error {
	if strings.TrimSpace(s.Token) == "" || len(s.Token) > maxSavedToken {
		return fmt.Errorf("nilda: a kept method carries its processor's token, 1 to %d bytes", maxSavedToken)
	}
	if strings.TrimSpace(s.Label) == "" || utf8.RuneCountInString(s.Label) > maxSavedLabel {
		return fmt.Errorf("nilda: a kept method has a label a person recognises, 1 to %d characters", maxSavedLabel)
	}
	return nil
}

// String never shows the token.
func (s PaymentSaved) String() string { return s.Label + " [token redacted]" }

// GoString likewise, for %#v.
func (s PaymentSaved) GoString() string { return s.String() }

// SavedPaymentMethod is a kept method, as Core holds it and a CONSUMER reads it (Payments.GetSavedMethod). The token
// is never part of it.
type SavedPaymentMethod struct {
	ID       string `json:"id"`
	Consumer string `json:"consumer"`
	Gateway  string `json:"gateway"`
	Method   string `json:"method"`
	// Label is the gateway's PaymentSaved.Label.
	Label string `json:"label"`
	// Email is the payer's, from the session the method was kept at.
	Email string `json:"email,omitempty"`
	// Mandate is what the payer agreed to; Session the session it was kept at.
	Mandate PaymentMandate `json:"mandate"`
	Session string         `json:"session"`
	// Test is true for a method kept under the processor's test credentials.
	Test      bool       `json:"test,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	// ForgottenAt is set once the method was forgotten: it charges nothing again.
	ForgottenAt *time.Time `json:"forgotten_at,omitempty"`
	// UpdatedAt is when its processor last changed the method's details by itself — a card network's account updater
	// gave the card a new expiry or number (v0.69.0, PaymentMethodUpdate); nil when it never did.
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	// ChargeableUntil is when a post-purchase method's window ends (PaymentMandate.WindowMinutes, EXPERIMENTAL):
	// no charge is taken after it, and Core forgets the method then. nil for every other mandate.
	ChargeableUntil *time.Time `json:"chargeable_until,omitempty"`
}

// MaxPaymentAgreement is the longest agreement name a charge carries (PaymentChargeParams.Agreement, door D5,
// EXPERIMENTAL); MaxPaymentCycle the highest cycle.
const (
	MaxPaymentAgreement = 128
	MaxPaymentCycle     = 1_000_000
)

func validAgreement(a string) error {
	if a == "" || len(a) > MaxPaymentAgreement || !agreementRe.MatchString(a) {
		return fmt.Errorf("nilda: an agreement is 1-%d letters, digits and . _ : -, starting with a letter or digit; got %q",
			MaxPaymentAgreement, a)
	}
	return nil
}

var agreementRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// validSessionCycle refuses an on-session payment of a renewal's cycle (PaymentSessionParams.Agreement, v0.69.0) that
// Core would: the agreement and its cycle together, and never on a session that keeps a method, charges an agent's
// credential or waits at a card reader — the cycle is paid by the payer, present, through a page.
func validSessionCycle(p PaymentSessionParams) error {
	switch {
	case p.Agreement == "" && p.Cycle == 0:
		return nil
	case p.Agreement == "":
		return fmt.Errorf("nilda: a payment's cycle belongs to an agreement; name the agreement")
	case p.Cycle < 1 || p.Cycle > MaxPaymentCycle:
		return fmt.Errorf("nilda: a payment for an agreement names its cycle, 1-%d", MaxPaymentCycle)
	case p.Save != nil || p.Credential != nil || p.Reader != "":
		return fmt.Errorf("nilda: a renewal's cycle is paid by the payer on a page; it keeps no method, charges no credential and waits at no reader")
	}
	return validAgreement(p.Agreement)
}

// PaymentChargeParams is what a CONSUMER sends to charge a kept method (Payments.ChargeSaved): the payer is not
// there, so there are no return addresses and no page. A post-purchase charge has none either: a bank that wants the
// payer ends it rejected, and the consumer sends them to its checkout.
type PaymentChargeParams struct {
	// SavedMethod is the id Core gave the method (PaymentSession.SavedMethod).
	SavedMethod string `json:"saved_method"`
	// Reference, AmountMinor, Currency and Description as for any session.
	Reference   string `json:"reference"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Description string `json:"description,omitempty"`
	// Fulfilment and ShippingAddress, if you know them, for the processor's fraud checks.
	Fulfilment      string          `json:"fulfilment,omitempty"`
	ShippingAddress *PaymentAddress `json:"shipping_address,omitempty"`
	// Agreement and Cycle name the renewal this charge is for (door D5, EXPERIMENTAL): your id for the subscription
	// and its billing cycle, 1 for the first charge after sign-up. Core keeps at most ONE charge per consumer (you),
	// agreement and cycle that is paid or still deciding — whichever kept method it is on, so a replaced card still pays a
	// cycle once: another is refused (409 CONFLICT, naming the session) while that one stands, and a cycle whose charge
	// was refused or expired may be charged again — your retry after a decline, with a new idempotency key. If the
	// refused or expired charge's money arrives after all, Core books it — resolved, with PaymentSession.DuplicateOf
	// naming the charge holding the cycle — and you refund it once that charge has resolved; if it ends without money,
	// Core clears DuplicateOf and tells you, and the late one is the cycle's payment. A late "pending" with no money is
	// refused. A kept charge left unanswered ten minutes is asked again, never expired. Both empty: no cycle is held.
	Agreement string `json:"agreement,omitempty"`
	Cycle     int    `json:"cycle,omitempty"`
}

// Validate refuses a charge Core would refuse without looking anything up.
func (p PaymentChargeParams) Validate() error {
	switch {
	case strings.TrimSpace(p.SavedMethod) == "":
		return fmt.Errorf("nilda: a charge names the kept method (PaymentSession.SavedMethod)")
	case strings.TrimSpace(p.Reference) == "":
		return fmt.Errorf("nilda: a payment needs a reference — your own id for what is being paid for")
	case utf8.RuneCountInString(p.Reference) > maxPaymentReference:
		return fmt.Errorf("nilda: a payment reference is at most %d characters", maxPaymentReference)
	case utf8.RuneCountInString(p.Description) > maxPaymentText:
		return fmt.Errorf("nilda: a payment description is at most %d characters", maxPaymentText)
	}
	if err := validAmount(p.AmountMinor, p.Currency); err != nil {
		return err
	}
	if err := validFulfilment(p.Fulfilment); err != nil {
		return err
	}
	if p.ShippingAddress != nil {
		if err := p.ShippingAddress.Validate(); err != nil {
			return err
		}
	}
	if !noNUL(p.Reference, p.Description) {
		return errNUL()
	}
	switch {
	case p.Agreement == "" && p.Cycle != 0:
		return fmt.Errorf("nilda: a charge's cycle belongs to an agreement; name the agreement")
	case p.Agreement != "" && (p.Cycle < 1 || p.Cycle > MaxPaymentCycle):
		return fmt.Errorf("nilda: a charge for an agreement names its cycle, 1-%d", MaxPaymentCycle)
	case p.Agreement != "":
		return validAgreement(p.Agreement)
	}
	return nil
}

// SavedMethodPayer is a gateway that keeps methods for later (its methods list SupportSaveForLater). At a session
// with Save it asks the processor to keep the method — the payer is there, and their bank authenticates them — and
// reports it with the resolution (PaymentResolution.Saved). Then:
//
//   - StartPaymentWithSaved charges a kept method with the payer absent: a merchant-initiated charge, of the kind
//     s.OffSession names (OffSessionRecurring or OffSessionUnscheduled) — tell the processor so (Stripe: off_session
//     "recurring" or "one_off"), which is how it flags the charge out of SCA's scope. Answer resolved
//     when the processor took the money, pending when it is deciding, rejected when it will not —
//     PaymentFailAuthenticationRequired when the bank wants the payer present, declined for a card that is refused.
//     There is no page to redirect to. Never store, log or echo the token. A charge whose answer you did not get may
//     have been made: answer PENDING with no ProviderRef, never "nothing was charged". Core holds a charge it got no
//     answer to pending the same way, and asks you again — the same start, the same session — for up to 20 hours: make
//     the charge idempotent by the session's id, so the processor answers the repeat with the first charge if there
//     was one. A post-purchase charge is asked again only until a minute after its window, as a repeat could be the first
//     real charge; from then on payment.sync asks you to look it up (PaymentSyncer; PayerPresent, no ProviderRef): find it
//     by the session's id, and Resolve it, or Reject it once the processor can no longer have received it. Once you
//     answer with a ProviderRef, payment.sync looks it up as for any payment.
//   - The same StartPaymentWithSaved charges a method kept for a post-purchase offer (SupportPresentCharge,
//     EXPERIMENTAL): s.PayerPresent is true and s.OffSession "". Tell the processor the CUSTOMER started it (Stripe: no
//     off_session; PayPal: payment_initiator CUSTOMER). There is still no page: a charge the bank wants the payer for is
//     PaymentFailAuthenticationRequired, and leave nothing at the processor that could still be paid.
//   - ForgetSaved lets go of the method at the processor (Stripe: detach; PayPal: delete the vault token). A token
//     the processor no longer knows is forgotten already: answer nil.
type SavedMethodPayer interface {
	StartPaymentWithSaved(ctx context.Context, s PaymentSession, token string) (PaymentStartResult, error)
	ForgetSaved(ctx context.Context, token string) error
}

// PaymentSavedToken carries a kept method's token to its gateway, inside PaymentStartRequest, for one charge.
type PaymentSavedToken struct {
	Token string `json:"token"`
}

// String never shows the token.
func (t PaymentSavedToken) String() string { return "[token redacted]" }

// GoString likewise, for %#v.
func (t PaymentSavedToken) GoString() string { return t.String() }

// PaymentForgetRequest is what HookPaymentForget carries.
type PaymentForgetRequest struct {
	Token string `json:"token"`
}

// String never shows the token.
func (r PaymentForgetRequest) String() string { return "[token redacted]" }

// GoString likewise, for %#v.
func (r PaymentForgetRequest) GoString() string { return r.String() }

// ---- the consumer's calls -------------------------------------------------------------------------------------

// ChargeSaved charges a kept method with the payer absent. Core checks the method is this consumer's, not forgotten,
// and that the charge is inside the mandate — its currency; at most its amount (or its MaxAmountMinor); a pre-order's
// one charge, once; a subscription's charge no sooner than its interval after the last; a post-purchase method's one
// charge, once and inside its window — creates a session and hands
// the token to its gateway; the answer is the session as
// the gateway left it — resolved, pending or rejected (PaymentFailAuthenticationRequired: send the payer a link to
// pay on-session). The outcome reaches PaymentUpdated as for any session.
//
// idempotencyKey names THIS CHARGE — "renewal-<contract>-<cycle>" — so a retry after a dropped connection charges
// once. A retry after a decline is a new attempt with a new key.
//
// A post-purchase method (MandatePostPurchase) is charged only inside the payer's own request, the press of the button:
// never from a job, never as a retry of your own.
func (p *Payments) ChargeSaved(ctx context.Context, idempotencyKey string, params PaymentChargeParams) (PaymentSession, error) {
	if err := validIdempotencyKey(idempotencyKey); err != nil {
		return PaymentSession{}, err
	}
	if err := params.Validate(); err != nil {
		return PaymentSession{}, err
	}
	params.Currency = strings.ToUpper(strings.TrimSpace(params.Currency))
	var out struct {
		Data PaymentSession `json:"data"`
	}
	err := p.api.WithIdempotencyKey(idempotencyKey).Post(ctx, "/payments/charges", params, &out)
	return out.Data, err
}

// GetSavedMethod reads a kept method — only the consumer whose session kept it.
func (p *Payments) GetSavedMethod(ctx context.Context, id string) (SavedPaymentMethod, error) {
	path, err := paymentPath("/payments/saved-methods/", id, "")
	if err != nil {
		return SavedPaymentMethod{}, err
	}
	var out struct {
		Data SavedPaymentMethod `json:"data"`
	}
	err = p.api.Get(ctx, path, nil, &out)
	return out.Data, err
}

// ForgetSavedMethod forgets a kept method: Core asks its gateway to let go of it at the processor, and drops the
// token — which stays at the processor while another kept method, not forgotten, holds the same one. It charges nothing again; forgetting it twice is no error. Forget a method when its last subscription ends
// and its pre-order is paid — keeping a payer's card longer than needed is keeping personal data without a reason.
func (p *Payments) ForgetSavedMethod(ctx context.Context, id string) (SavedPaymentMethod, error) {
	path, err := paymentPath("/payments/saved-methods/", id, "/forget")
	if err != nil {
		return SavedPaymentMethod{}, err
	}
	var out struct {
		Data SavedPaymentMethod `json:"data"`
	}
	err = p.api.Post(ctx, path, struct{}{}, &out)
	return out.Data, err
}

// ---- a kept method its processor updated (v0.69.0, EXPERIMENTAL) -------------------------------------------------

// THE CARD UPDATER. A card network replaces a kept card's details on its own — a new expiry, a new number for a card
// reissued — and tells the processor (Visa Account Updater, Mastercard Automatic Billing Updater; network tokens), which
// tells its merchant: Stripe's payment_method.automatically_updated, "Occurs whenever a payment method's details are
// automatically updated by the network" (docs.stripe.com/api/events/types, read 2026-11-17). The kept method's token
// stays the same; only what a person recognises it by changes. Three parties again, and the token still never reaches
// the consumer:
//
//	GATEWAY   hears it from its processor and reports it (Payments.ReportMethodUpdated): the token it kept the
//	          method under, the new label and expiry.
//	CORE      finds the kept methods this gateway keeps under that token, records the new label and expiry, keeps a
//	          record of the change for the owner, and tells each method's consumer (HookPaymentSavedUpdated) — durably,
//	          as it tells a session's news, until the consumer answers.
//	CONSUMER  hears it (SavedMethodWatcher) and shows it: a subscription's method says the new card.

// HookPaymentSavedUpdated tells a CONSUMER that implements SavedMethodWatcher that one of its kept methods changed at
// its processor: PaymentSavedUpdate in, {} out. Repeated until you return nil.
const HookPaymentSavedUpdated = "payment.saved.updated"

// Why a kept method's details changed (PaymentMethodUpdate.Source).
const (
	// MethodUpdatedByNetwork — the card network's account updater replaced the card's expiry or number.
	MethodUpdatedByNetwork = "network"
)

// PaymentMethodUpdate is what a GATEWAY reports when its processor changed a method it keeps (Payments.ReportMethodUpdated).
type PaymentMethodUpdate struct {
	// Token is the token the method was kept under (PaymentSaved.Token), exactly — Core finds the method by it and
	// never stores it a second time.
	Token string `json:"token"`
	// Label and ExpiresAt are the method's new ones, as PaymentSaved's.
	Label     string     `json:"label"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Source is why: MethodUpdatedByNetwork.
	Source string `json:"source"`
	// EventID is the processor's own id for the news ("evt_…"), so a redelivered event is recorded once.
	EventID string `json:"event_id"`
}

// Validate refuses an update with no token, no label, an unknown source or no event id.
func (u PaymentMethodUpdate) Validate() error {
	if err := (PaymentSaved{Token: u.Token, Label: u.Label}).Validate(); err != nil {
		return err
	}
	if u.Source != MethodUpdatedByNetwork {
		return fmt.Errorf("nilda: a kept method's update says why: %s", MethodUpdatedByNetwork)
	}
	if strings.TrimSpace(u.EventID) == "" || len(u.EventID) > maxProviderRef || !noNUL(u.EventID, u.Label) {
		return fmt.Errorf("nilda: a kept method's update names the processor's event, 1 to %d bytes with no NUL", maxProviderRef)
	}
	return nil
}

// String never shows the token.
func (u PaymentMethodUpdate) String() string { return u.Label + " [token redacted]" }

// GoString likewise, for %#v.
func (u PaymentMethodUpdate) GoString() string { return u.String() }

// PaymentMethodUpdateResult is Core's answer: how many kept methods carry the token (Matched) — 0 for a method kept
// outside Nilda, which is no error — and how many of them changed (Changed; 0 when the event was heard before).
type PaymentMethodUpdateResult struct {
	Matched int `json:"matched"`
	Changed int `json:"changed"`
}

// ReportMethodUpdated tells Core the processor changed a method this GATEWAY keeps. A token Core does not know is
// answered Matched 0: the processor's merchant account may keep methods other software made.
func (p *Payments) ReportMethodUpdated(ctx context.Context, u PaymentMethodUpdate) (PaymentMethodUpdateResult, error) {
	if err := u.Validate(); err != nil {
		return PaymentMethodUpdateResult{}, err
	}
	var out struct {
		Data PaymentMethodUpdateResult `json:"data"`
	}
	err := p.api.Post(ctx, "/payments/saved-methods/updates", u, &out)
	return out.Data, err
}

// PaymentSavedUpdate is what HookPaymentSavedUpdated carries to a consumer: the method as it is now, and what it was.
type PaymentSavedUpdate struct {
	Method            SavedPaymentMethod `json:"method"`
	PreviousLabel     string             `json:"previous_label"`
	PreviousExpiresAt *time.Time         `json:"previous_expires_at,omitempty"`
	Source            string             `json:"source"`
}

// SavedMethodWatcher is what a CONSUMER implements to hear that its processor changed one of its kept methods.
// OPTIONAL: a consumer that does not implement it is never sent the hook, and still reads the new label with
// GetSavedMethod. Repeated until you return nil: key what you do by (Method.ID, Method.UpdatedAt), never by arrival.
type SavedMethodWatcher interface {
	SavedMethodUpdated(ctx context.Context, u PaymentSavedUpdate) error
}
