package nilda

import (
	"fmt"
	"strings"
)

// WHY A PROCESSOR DECLINED A PAYMENT, FINER THAN "DECLINED" (v0.91.0).
//
// PaymentFailDeclined says the processor said no. A payer can act on more than that — top the account up, use a card
// that has not expired, type the security code again — and the processor usually says which. FailureReason carries it
// beside the code, as a closed set like the code itself, so a consumer can word it in the payer's language from its own
// translation files. FailureMessage stays what it was: the processor's own words, a diagnostic for the site's owner —
// what the payer reads comes from the code and the reason. (One older exception: when a kept method's charge is
// declined after the expiry it was kept with, Core puts its own note to the payer before the processor's words, and
// sets the reason card_expired when the gateway gave none.)
//
// A gateway sends a reason only with PaymentFailDeclined, and only one of the reasons below; it sends none when the
// processor did not say, or said something the payer must not be told. A processor's fraud verdicts (a card reported
// lost or stolen, a suspected fraud, a merchant block) are deliberately NOT reasons: telling the person holding the
// card which check failed helps the wrong person, which is why processors ask merchants to show a generic decline for
// them. Report those as declined with no reason.
//
// A Core that pins a plugin-sdk before v0.91.0 ignores the field — it decodes leniently — and a Core that keeps it drops
// a reason it does not know and keeps the decline, never refusing the report: so a gateway sends it unconditionally,
// and a reason a later SDK adds is safe beside an older Core. A consumer reads it as optional, and words the code alone
// when it is empty. The SDK itself is strict: PaymentRejection.Validate and a start answer refuse a reason outside the
// set or beside another code, so an author's mistake fails in their own tests. A reason counts on a session only: a
// refund's rejection (RejectRefund, ReverseRefund) keeps none.

// The FailureReason: why the processor declined, when it said and the payer may be told. Closed; a gateway reporting
// any other is refused.
const (
	// PaymentReasonInsufficientFunds — the account or card does not hold enough for this payment.
	PaymentReasonInsufficientFunds = "insufficient_funds"
	// PaymentReasonCardExpired — the card has expired. An expiry date typed wrong is incorrect_details.
	PaymentReasonCardExpired = "card_expired"
	// PaymentReasonIncorrectDetails — a detail the payer typed is wrong: the card number, the security code, the
	// postcode, the PIN.
	PaymentReasonIncorrectDetails = "incorrect_details"
	// PaymentReasonLimitExceeded — the payment is over a limit of the card or account (an amount, a number of payments,
	// PIN tries).
	PaymentReasonLimitExceeded = "limit_exceeded"
	// PaymentReasonNotSupported — this card or account cannot pay this payment: its kind, its currency, an online or
	// cross-border payment its bank does not allow.
	PaymentReasonNotSupported = "not_supported"
	// PaymentReasonAuthenticationFailed — the bank's confirmation (3-D Secure, the bank's app) failed or was not done.
	PaymentReasonAuthenticationFailed = "authentication_failed"
	// PaymentReasonContactBank — the bank declined and asks the payer to contact it; the same card will be declined
	// again until they do.
	PaymentReasonContactBank = "contact_bank"
	// PaymentReasonTryAgainLater — the bank or its network had a passing problem; the same payment may go through in a
	// few minutes.
	PaymentReasonTryAgainLater = "try_again_later"
)

// paymentFailureReasons is the closed set, in the order PAYMENTS.md lists it.
var paymentFailureReasons = []string{PaymentReasonInsufficientFunds, PaymentReasonCardExpired, PaymentReasonIncorrectDetails,
	PaymentReasonLimitExceeded, PaymentReasonNotSupported, PaymentReasonAuthenticationFailed, PaymentReasonContactBank,
	PaymentReasonTryAgainLater}

// PaymentFailureReasons is every FailureReason a gateway may report, for a consumer's translation files and its test
// that each has words (v0.91.0). A fresh slice each call.
func PaymentFailureReasons() []string {
	return append([]string(nil), paymentFailureReasons...)
}

// validFailureReason refuses a reason outside the closed set, and one beside any code but declined: a reason says WHY
// the processor said no, and only declined is the processor saying no. "" is always valid: no reason given.
func validFailureReason(code, reason string) error {
	if reason == "" {
		return nil
	}
	known := false
	for _, r := range paymentFailureReasons {
		if r == reason {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("nilda: failure reason %q is not one a gateway reports: %s", reason,
			strings.Join(paymentFailureReasons, ", "))
	}
	if code != PaymentFailDeclined {
		return fmt.Errorf("nilda: failure reason %q goes only with failure code %q, not %q", reason, PaymentFailDeclined, code)
	}
	return nil
}
