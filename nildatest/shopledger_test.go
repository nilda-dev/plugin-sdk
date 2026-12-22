package nildatest

import (
	"context"
	"slices"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// The fake shop keeps movements, pages them after a sequence and by period, and sums them, through the service desk.
func TestTheFakeShopTellsItsMoneyMovements(t *testing.T) {
	ctx := context.Background()
	shop := NewShopLedger()
	shop.Page = 2
	november := time.Date(2026, 11, 30, 22, 30, 0, 0, time.UTC) // half past eleven at night in the shop's calendar
	for _, f := range []nilda.ShopLedgerFact{
		{Kind: nilda.LedgerPayment, MovedAt: november, AmountMinor: 2000, OrderID: "o1", Gateway: "stripe"},
		{Kind: nilda.LedgerPayment, MovedAt: november.Add(time.Hour), AmountMinor: 3000, OrderID: "o2", Gateway: "stripe"},
		{Kind: nilda.LedgerRefund, MovedAt: november.Add(2 * time.Hour), AmountMinor: 500, OrderID: "o1", Gateway: "stripe"},
		{Kind: nilda.LedgerVoucherIssued, MovedAt: november.Add(3 * time.Hour), AmountMinor: 700, VoucherID: "v1"},
	} {
		if _, err := shop.Move(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := shop.Move(nilda.ShopLedgerFact{Kind: "payout", MovedAt: november, OrderID: "o1"}); err == nil {
		t.Fatal("a movement the contract does not know was kept")
	}
	desk := NewServices()
	desk.Provider("ecommerce", shop)
	ask := func(method string, req, out any) {
		t.Helper()
		res, err := desk.Ask(ctx, nilda.ContractShopLedger, method, req, nilda.ServiceCallOptions{})
		if err != nil || len(res.Answers) != 1 {
			t.Fatalf("%s: %+v %v", method, res, err)
		}
		if err := res.Answers[0].Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	var all []nilda.ShopLedgerFact
	for after, more := int64(0), true; more; {
		var page nilda.ShopLedgerFacts
		ask(nilda.ShopLedgerRead, nilda.ShopLedgerReadRequest{AfterSequence: after}, &page)
		all, more, after = append(all, page.Facts...), page.More, page.Facts[len(page.Facts)-1].Sequence
	}
	if len(all) != 4 || all[0].Day != "2026-11-30" || all[1].Day != "2026-12-01" || all[3].Sequence != 4 {
		t.Fatalf("the pages held %+v", all)
	}
	shop.Numbering = true
	var december nilda.ShopLedgerFacts
	ask(nilda.ShopLedgerList, nilda.ShopLedgerListRequest{From: "2026-12-01", To: "2026-12-31"}, &december)
	if len(december.Facts) != 2 || !december.More || december.Complete {
		t.Fatalf("december %+v", december)
	}
	var sums nilda.ShopLedgerTotalsAnswer
	ask(nilda.ShopLedgerTotals, nilda.ShopLedgerTotalsRequest{From: "2026-12-01", To: "2026-12-31"}, &sums)
	if !slices.Equal(sums.Totals, nilda.SumShopLedger(all[1:])) || sums.Complete {
		t.Fatalf("sums %+v", sums)
	}
	shop.Settle(3, "INV-1", "CN-1", "")
	var again nilda.ShopLedgerFacts
	ask(nilda.ShopLedgerRead, nilda.ShopLedgerReadRequest{AfterSequence: 2, Limit: 1}, &again)
	if again.Facts[0].CreditNoteNumber != "CN-1" {
		t.Fatalf("the credit note issued later is not named: %+v", again.Facts[0])
	}
}
