package nilda

import (
	"context"
	"fmt"
)

// THE MERCHANT'S OWN MONEY AT THE GATEWAY (PAYMENTS_ACCOUNT.md, commerce CM-24). EXPERIMENTAL.
//
// A payment plugin PROVIDES payments.account/v1; only the site's shop asks it. It reads the gateway's balance and its latest
// payouts. No method moves money or changes a payout schedule, and none may be added. A figure the gateway did not say is
// ABSENT, never zero.

// ContractPaymentsAccount is the contract's name.
const ContractPaymentsAccount = "payments.account/v1"

// PaymentsAccountRead is the contract's one method.
const PaymentsAccountRead = "read"

// What came of reading one part (PaymentsAccountBalance.State, PaymentsAccountPayouts.State).
const (
	AccountRead              = "read"
	AccountPermissionMissing = "permission_missing"
	AccountKeyRejected       = "key_rejected"
	AccountRefused           = "refused"
	AccountUnavailable       = "unavailable"
	AccountNotConnected      = "not_connected"
)

// A payout's state (PaymentsPayout.Status). One the gateway names and this list does not is PayoutUnknown.
const (
	PayoutPending   = "pending"
	PayoutInTransit = "in_transit"
	PayoutPaid      = "paid"
	PayoutFailed    = "failed"
	PayoutCanceled  = "canceled"
	PayoutReversed  = "reversed"
	PayoutUnknown   = "unknown"
)

// PaymentsAccountRequest asks for the account as it is now. It carries nothing.
type PaymentsAccountRequest struct{}

// PaymentsAccountReport is one gateway's answer.
type PaymentsAccountReport struct {
	// Connected is whether the plugin holds a key it can ask with.
	Connected bool `json:"connected"`
	// TestMode says the figures are of a test account; absent when the plugin cannot tell.
	TestMode *bool `json:"test_mode,omitempty"`
	// ReadAt is when the plugin asked the gateway.
	ReadAt  string                 `json:"read_at" contract:"pattern=time"`
	Balance PaymentsAccountBalance `json:"balance"`
	Payouts PaymentsAccountPayouts `json:"payouts"`
	// Schedule is how often the gateway pays the merchant's bank on its own. Absent when the gateway did not say, and
	// then whoever draws the figures says nothing about it.
	Schedule *PaymentsPayoutSchedule `json:"schedule,omitempty"`
	// Note is the plugin's own sentence about the figures, such as how old they can be.
	Note string `json:"note,omitempty" contract:"len=0-300"`
}

// PaymentsAccountBalance is what the gateway holds for the merchant.
type PaymentsAccountBalance struct {
	State string `json:"state" contract:"enum=read|permission_missing|key_rejected|refused|unavailable|not_connected"`
	// Why is the plugin's own sentence saying what to do, when State is not read.
	Why      string                `json:"why,omitempty" contract:"len=0-300"`
	Balances []PaymentsBalanceLine `json:"balances,omitempty" contract:"items=0-64"`
	// ReservesReported says HeldMinor comes from the gateway's own report of money it holds back. False: money held in
	// reserve may be missing from these figures, and whoever draws them says so.
	ReservesReported bool `json:"reserves_reported"`
}

// PaymentsBalanceLine is one currency, in its ISO minor units. An amount the gateway did not say is absent; any may be
// negative.
type PaymentsBalanceLine struct {
	Currency       string `json:"currency" contract:"pattern=currency"`
	AvailableMinor *int64 `json:"available_minor,omitempty"`
	PendingMinor   *int64 `json:"pending_minor,omitempty"`
	// HeldMinor is money the gateway holds back from the merchant.
	HeldMinor  *int64 `json:"held_minor,omitempty"`
	TotalMinor *int64 `json:"total_minor,omitempty"`
	// SetAsideMinor and SetAsidePendingMinor are money kept in a balance of its own for refunds and disputes, available
	// there and not yet; CardsMinor money kept for payment cards the gateway issued. A gateway that does not say how they
	// relate to the other amounts leaves whoever draws them to show each on its own and add none up.
	SetAsideMinor        *int64 `json:"set_aside_minor,omitempty"`
	SetAsidePendingMinor *int64 `json:"set_aside_pending_minor,omitempty"`
	CardsMinor           *int64 `json:"cards_minor,omitempty"`
}

// PaymentsAccountPayouts is the latest payouts to the merchant's bank, newest first.
type PaymentsAccountPayouts struct {
	State string           `json:"state" contract:"enum=read|permission_missing|key_rejected|refused|unavailable|not_connected"`
	Why   string           `json:"why,omitempty" contract:"len=0-300"`
	List  []PaymentsPayout `json:"list,omitempty" contract:"items=0-50"`
	// More says the gateway holds payouts that are not listed.
	More bool `json:"more,omitempty"`
	// SinceDays is set when the list reaches back only that many days.
	SinceDays int `json:"since_days,omitempty" contract:"min=0,max=3660"`
}

// PaymentsPayout is one payout to the merchant's bank.
type PaymentsPayout struct {
	Currency string `json:"currency" contract:"pattern=currency_or_none"`
	// AmountMinor is what reached or is to reach the bank; absent when the gateway did not say it exactly. Positive goes
	// towards the merchant's bank, negative was taken from it: a gateway that reports the other way round turns it over.
	AmountMinor *int64 `json:"amount_minor,omitempty"`
	Status      string `json:"status" contract:"enum=pending|in_transit|paid|failed|canceled|reversed|unknown"`
	CreatedOn   string `json:"created_on,omitempty" contract:"pattern=date_or_none"`
	ExpectedOn  string `json:"expected_on,omitempty" contract:"pattern=date_or_none"`
	// Automatic is absent when the gateway does not say who started it.
	Automatic *bool `json:"automatic,omitempty"`
	// BankName and BankLast4 are the bank as the gateway masks it. There is no field for more of it.
	BankName       string `json:"bank_name,omitempty" contract:"len=0-80,pattern=line"`
	BankLast4      string `json:"bank_last4,omitempty" contract:"pattern=last4_or_none"`
	FailureMessage string `json:"failure_message,omitempty" contract:"len=0-300,pattern=line"`
}

// How often a gateway pays out on its own (PaymentsPayoutSchedule.Interval).
const (
	// ScheduleManual: nothing is paid out until somebody asks the gateway for it.
	ScheduleManual  = "manual"
	ScheduleDaily   = "daily"
	ScheduleWeekly  = "weekly"
	ScheduleMonthly = "monthly"
)

// PaymentsPayoutSchedule is the gateway's payout schedule, as the gateway states it. It is read, never set.
// NOT PROVEN for Stripe: its documentation describes the read for connected accounts only, and nobody has tried it for a
// merchant's own account. Where the gateway refuses, a plugin says no schedule.
type PaymentsPayoutSchedule struct {
	Interval string `json:"interval" contract:"enum=manual|daily|weekly|monthly"`
	// Weekdays are the days of a weekly schedule, in English and lower case; empty when the gateway did not say.
	Weekdays []string `json:"weekdays,omitempty" contract:"items=0-7,enum=monday|tuesday|wednesday|thursday|friday|saturday|sunday"`
	// MonthDays are the days of the month of a monthly schedule; empty when the gateway did not say.
	MonthDays []int `json:"month_days,omitempty" contract:"items=0-31,min=1,max=31"`
}

// Validate holds the rules no schema says: a part that was not read holds no figure, a schedule's days are of its own
// interval, and a bank's name carries no run of digits long enough to be an account's.
func (r PaymentsAccountReport) Validate() error {
	if r.ReadAt == "" {
		return fmt.Errorf("nilda: %s: read_at is empty", ContractPaymentsAccount)
	}
	if r.Balance.State != AccountRead && (len(r.Balance.Balances) > 0 || r.Balance.ReservesReported) {
		return fmt.Errorf("nilda: %s: a balance that is %q carries figures", ContractPaymentsAccount, r.Balance.State)
	}
	if r.Payouts.State != AccountRead && (len(r.Payouts.List) > 0 || r.Payouts.More) {
		return fmt.Errorf("nilda: %s: payouts that are %q carry a list", ContractPaymentsAccount, r.Payouts.State)
	}
	if sc := r.Schedule; sc != nil {
		if (len(sc.Weekdays) > 0 && sc.Interval != ScheduleWeekly) || (len(sc.MonthDays) > 0 && sc.Interval != ScheduleMonthly) {
			return fmt.Errorf("nilda: %s: a %q schedule carries the days of another interval", ContractPaymentsAccount, sc.Interval)
		}
	}
	for _, p := range r.Payouts.List {
		digits := 0
		for _, c := range p.BankName {
			switch {
			case c >= '0' && c <= '9':
				digits++
			case c == ' ' || c == '-':
			default:
				digits = 0
			}
			if digits > 4 {
				return fmt.Errorf("nilda: %s: a bank_name carries an account number; send its last four as bank_last4", ContractPaymentsAccount)
			}
		}
	}
	return nil
}

// ---- the gateway's side --------------------------------------------------------------------------------------

// PaymentsAccountProvider is a payment plugin that says what the merchant's account holds. Serve answers it through
// PaymentsAccountMethods; declare "provides": ["payments.account/v1"] with service_provider.
type PaymentsAccountProvider interface {
	ReadPaymentsAccount(ctx context.Context) (PaymentsAccountReport, error)
}

// PaymentsAccountMethods is the contract's method, the answer checked before it leaves.
func PaymentsAccountMethods(p PaymentsAccountProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractPaymentsAccount, PaymentsAccountRead, func(ctx context.Context, _ PaymentsAccountRequest) (PaymentsAccountReport, error) {
			return checked(p.ReadPaymentsAccount(ctx))
		}),
	}
}

// ---- the shop's side -----------------------------------------------------------------------------------------

// GatewayAccount is one gateway's answer, with the plugin that gave it.
type GatewayAccount struct {
	Provider string
	Report   PaymentsAccountReport
}

// PaymentsAccounts asks every gateway that provides the contract, for the site's shop. A gateway that gave no usable answer
// is in missed: it is shown as not answering, never as holding nothing.
func (s *Services) PaymentsAccounts(ctx context.Context) (accounts []GatewayAccount, missed []ServiceMiss, err error) {
	res, err := s.Call(ctx, ContractPaymentsAccount, PaymentsAccountRead, PaymentsAccountRequest{}, ServiceCallOptions{})
	if err != nil {
		return nil, nil, err
	}
	missed = res.Missed
	for _, a := range res.Answers {
		var r PaymentsAccountReport
		if a.Decode(&r) != nil || r.Validate() != nil {
			missed = append(missed, ServiceMiss{Provider: a.Provider, Reason: "invalid_answer"})
			continue
		}
		accounts = append(accounts, GatewayAccount{Provider: a.Provider, Report: r})
	}
	return accounts, missed, nil
}
