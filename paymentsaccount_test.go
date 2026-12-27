package nilda

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type fakeGatewayAccount struct{ r PaymentsAccountReport }

func (f fakeGatewayAccount) ReadPaymentsAccount(context.Context) (PaymentsAccountReport, error) {
	return f.r, nil
}

func goodAccountReport() PaymentsAccountReport {
	minor := int64(1234)
	return PaymentsAccountReport{Connected: true, ReadAt: "2026-12-27T10:00:00Z",
		Balance: PaymentsAccountBalance{State: AccountRead, Balances: []PaymentsBalanceLine{{Currency: "EUR", AvailableMinor: &minor}}},
		Payouts: PaymentsAccountPayouts{State: AccountPermissionMissing, Why: "add the permission"}}
}

func accountAnswer(t *testing.T, r PaymentsAccountReport) (string, error) {
	t.Helper()
	m := PaymentsAccountMethods(fakeGatewayAccount{r})[0]
	out, err := m.Handle(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	cm, err := relayedMethodOf(ContractPaymentsAccount, PaymentsAccountRead)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), cm.ValidateOutput(raw)
}

// An amount the gateway did not say is absent, never zero.
func TestAPaymentsAccountAmountNotSaidIsAbsent(t *testing.T) {
	got, err := accountAnswer(t, goodAccountReport())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"available_minor":1234`) {
		t.Errorf("the amount the gateway said is missing: %s", got)
	}
	for _, absent := range []string{"pending_minor", "held_minor", "total_minor", "set_aside_minor", "set_aside_pending_minor", "cards_minor", `"list"`} {
		if strings.Contains(got, absent) {
			t.Errorf("%s is on the wire though nobody said it: %s", absent, got)
		}
	}
}

func TestAPaymentsAccountRefusesWhatWouldMislead(t *testing.T) {
	cases := map[string]func(*PaymentsAccountReport){
		"figures beside a balance that was not read": func(r *PaymentsAccountReport) { r.Balance.State = AccountUnavailable },
		"a list beside payouts that were not read": func(r *PaymentsAccountReport) {
			r.Payouts.List = []PaymentsPayout{{Currency: "EUR", Status: PayoutPaid}}
		},
		"an account number as the bank's name": func(r *PaymentsAccountReport) {
			r.Payouts = PaymentsAccountPayouts{State: AccountRead, List: []PaymentsPayout{{Currency: "EUR", Status: PayoutPaid, BankName: "DE89 3704 0044"}}}
		},
		"more than four of the account": func(r *PaymentsAccountReport) {
			r.Payouts = PaymentsAccountPayouts{State: AccountRead, List: []PaymentsPayout{{Currency: "EUR", Status: PayoutPaid, BankLast4: "123456"}}}
		},
		"a state nobody knows": func(r *PaymentsAccountReport) { r.Payouts.State = "fine" },
	}
	for name, break_ := range cases {
		r := goodAccountReport()
		break_(&r)
		if got, err := accountAnswer(t, r); err == nil {
			t.Errorf("%s was accepted: %s", name, got)
		}
	}
}
