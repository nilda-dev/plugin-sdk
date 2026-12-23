package nildatest

import (
	"context"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

func fulfilmentDesk(t *testing.T, shop *FulfilmentShop) (mine, theirs *nilda.Services) {
	t.Helper()
	desk := NewServices()
	desk.Provider("ecommerce", shop)
	a, _, sa := desk.Core("printer", nilda.ContractShopFulfilment)
	b, _, sb := desk.Core("warehouse", nilda.ContractShopFulfilment)
	t.Cleanup(sa.Close)
	t.Cleanup(sb.Close)
	return a.API().Services(), b.API().Services()
}

// must fails the test on a call that failed, and answers what it answered.
func must[A any](t *testing.T) func(A, error) A {
	return func(a A, err error) A {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
}

var ada = nilda.ShipAddress{Name: "Ada", Line1: "Ring 1", City: "Wien", PostalCode: "1010", Country: "AT"}

func teeLine(q int64) nilda.FulfilmentLine {
	return nilda.FulfilmentLine{LineID: "a", SKU: "TEE", Title: "Tee", ItemRef: "501", Quantity: q, UnitValueMinor: 1999}
}

// A hand-over from the list to its last parcel, through the desk as in production.
func TestAHandoverIsDoneOnceAndByItsOwnPlugin(t *testing.T) {
	ctx, shop := context.Background(), NewFulfilmentShop("EUR")
	mine, theirs := fulfilmentDesk(t, shop)
	list, get, write := must[nilda.FulfilmentList](t), must[nilda.FulfilmentGetAnswer](t), must[nilda.FulfilmentWriteAnswer](t)
	id := shop.HandOver("printer", ada, teeLine(2))

	if l := list(mine.FulfilmentHandovers(ctx, nilda.FulfilmentListRequest{})); len(l.Handovers) != 1 || l.Handovers[0] != (nilda.FulfilmentTask{ID: id, Wants: "submit"}) {
		t.Fatalf("%+v", l)
	}
	if l := list(theirs.FulfilmentHandovers(ctx, nilda.FulfilmentListRequest{})); len(l.Handovers) != 0 {
		t.Fatalf("another plugin was listed it: %+v", l)
	}
	if a := get(theirs.FulfilmentHandover(ctx, id)); a.Found {
		t.Fatal("another plugin read it, address and all")
	}
	if a := write(theirs.ReportFulfilment(ctx, "k", nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentAccepted, At: time.Now()})); a.Refused != nilda.FulfilmentUnknownHandover {
		t.Fatalf("another plugin reported on it: %+v", a)
	}
	if a := get(mine.FulfilmentHandover(ctx, id)); !a.Found || a.Handover.To == nil || a.Handover.To.Name != "Ada" {
		t.Fatalf("%+v", a)
	}

	now := time.Now().Add(-time.Hour)
	report := nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentAccepted, At: now, ProviderRef: "13"}
	first := write(mine.ReportFulfilment(ctx, "accepted", report))
	if again := write(mine.ReportFulfilment(ctx, "accepted", report)); !again.Already || again.RecordID != first.RecordID {
		t.Fatalf("one key wrote twice: %+v %+v", first, again)
	}
	write(mine.ReportFulfilment(ctx, "late", nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentWaiting, At: now.Add(-time.Minute)}))
	if k, _ := shop.Kept(id); k.State != nilda.FulfilmentAccepted || len(k.Reports) != 2 {
		t.Fatalf("an older report changed the state: %+v", k)
	}
	if a := get(mine.FulfilmentHandover(ctx, id)); a.Handover.To != nil {
		t.Fatal("the address is still shown once the lines are under way")
	}

	parcel := nilda.FulfilmentParcel{ID: id, ParcelRef: "p1", Lines: []nilda.FulfilmentParcelLine{{LineID: "a", Quantity: 1}}}
	one := write(mine.AddFulfilmentParcel(ctx, "p1", parcel))
	if same := write(mine.AddFulfilmentParcel(ctx, "another key", parcel)); same.RecordID != one.RecordID {
		t.Fatalf("one parcel was added twice: %+v", same)
	}
	parcel.ParcelRef, parcel.Lines[0].Quantity = "p2", 2
	if a := write(mine.AddFulfilmentParcel(ctx, "p2", parcel)); a.Refused != nilda.FulfilmentTooMany {
		t.Fatalf("three of two were sent: %+v", a)
	}
	parcel.Reshipment = true
	if a := write(mine.AddFulfilmentParcel(ctx, "p2", parcel)); a.Refused != "" {
		t.Fatalf("a reshipment was counted as sent again: %+v", a)
	}
	write(mine.VoidFulfilmentParcel(ctx, "void p1", one.RecordID))
	if a := write(mine.VoidFulfilmentParcel(ctx, "void p1 again", one.RecordID)); a.Refused != nilda.FulfilmentUndoneAlready {
		t.Fatalf("%+v", a)
	}
}

func TestAHeldOrACancelledOrderIsNotSubmitted(t *testing.T) {
	ctx, shop := context.Background(), NewFulfilmentShop("EUR")
	mine, _ := fulfilmentDesk(t, shop)
	list, write := must[nilda.FulfilmentList](t), must[nilda.FulfilmentWriteAnswer](t)
	id := shop.HandOver("printer", ada, teeLine(1))
	shop.Hold(id)
	if l := list(mine.FulfilmentHandovers(ctx, nilda.FulfilmentListRequest{})); len(l.Handovers) != 0 {
		t.Fatalf("a held order was listed: %+v", l)
	}
	shop.Unhold(id)
	write(mine.ReportFulfilment(ctx, "1", nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentWaiting, At: time.Now().Add(-time.Minute)}))
	shop.CancelOrder(id)
	// A report that does not answer the cancellation leaves it asked for.
	write(mine.ReportFulfilment(ctx, "2", nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentAccepted, At: time.Now().Add(-30 * time.Second)}))
	if l := list(mine.FulfilmentHandovers(ctx, nilda.FulfilmentListRequest{})); len(l.Handovers) != 1 || l.Handovers[0].Wants != nilda.FulfilmentWantsCancel {
		t.Fatalf("%+v", l)
	}
	write(mine.ReportFulfilment(ctx, "3", nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentCancelled, At: time.Now()}))
	if a := write(mine.ReportFulfilment(ctx, "4", nilda.FulfilmentReportRequest{ID: id, State: nilda.FulfilmentAccepted, At: time.Now()})); a.Refused != nilda.FulfilmentClosed {
		t.Fatalf("a hand-over that is over took a report: %+v", a)
	}
}

func TestAPluginsProductIsADraftItsOwnerTakesOver(t *testing.T) {
	ctx, shop := context.Background(), NewFulfilmentShop("EUR", "MUG", "TAKEN")
	mine, theirs := fulfilmentDesk(t, shop)
	put, write := must[nilda.FulfilmentProductAnswer](t), must[nilda.FulfilmentWriteAnswer](t)
	p := nilda.FulfilmentProduct{Ref: "13", Title: "Fox tee", Axes: []string{"Size"}, Variants: []nilda.FulfilmentVariant{
		{ItemRef: "10", SKU: "FOX-S", Values: []string{"S"}, Cost: &nilda.FulfilmentMoney{Currency: "EUR", AmountMinor: 985}, Available: true},
		{ItemRef: "11", SKU: "TAKEN", Values: []string{"M"}, Cost: &nilda.FulfilmentMoney{Currency: "USD", AmountMinor: 985}, Available: true}}}
	first := put(mine.PutFulfilmentProduct(ctx, "v1", p))
	if len(first.Items) != 2 || first.Items[0].SKU != "FOX-S" || !first.Items[0].CostKept || first.Items[1].SKU == "TAKEN" || first.Items[1].CostKept {
		t.Fatalf("%+v", first)
	}
	if plugin, ref := shop.FulfilledBy("FOX-S"); plugin != "printer" || ref != "10" {
		t.Fatalf("%s %s", plugin, ref)
	}
	p.Title = "Fox tee, new"
	if second := put(mine.PutFulfilmentProduct(ctx, "v2", p)); second.RecordID != first.RecordID || second.Items[1].SKU != first.Items[1].SKU {
		t.Fatalf("the same product became another: %+v", second)
	}
	shop.OwnerActs("printer", "13", true, false)
	p.Title, p.Variants[0].Available = "Not this", false
	if a := put(mine.PutFulfilmentProduct(ctx, "v3", p)); a.Refused != nilda.FulfilmentOnSale {
		t.Fatalf("%+v", a)
	}
	if k, _ := shop.ProductKept("printer", "13"); k.Product.Title != "Fox tee, new" || k.Product.Variants[0].Available {
		t.Fatalf("on sale: only cost and availability follow the provider: %+v", k.Product)
	}
	if a := write(mine.RemoveFulfilmentProduct(ctx, "rm", first.RecordID)); a.Refused != nilda.FulfilmentOnSale {
		t.Fatalf("%+v", a)
	}

	a := write(mine.AssignFulfilmentItem(ctx, "mug", nilda.FulfilmentAssignRequest{SKU: "MUG", ItemRef: "77"}))
	if b := write(theirs.AssignFulfilmentItem(ctx, "mug", nilda.FulfilmentAssignRequest{SKU: "MUG", ItemRef: "1"})); b.Refused != nilda.FulfilmentTaken {
		t.Fatalf("%+v", b)
	}
	if b := write(mine.AssignFulfilmentItem(ctx, "none", nilda.FulfilmentAssignRequest{SKU: "NONE", ItemRef: "1"})); b.Refused != nilda.FulfilmentUnknownItem {
		t.Fatalf("%+v", b)
	}
	write(mine.UnassignFulfilmentItem(ctx, "mug off", a.RecordID))
	if plugin, _ := shop.FulfilledBy("MUG"); plugin != "" {
		t.Fatal("still assigned")
	}
	if _, err := mine.AssignFulfilmentItem(ctx, "", nilda.FulfilmentAssignRequest{SKU: "MUG", ItemRef: "1"}); err == nil {
		t.Fatal("a write without a key was sent")
	}
}

// An order the provider has and does not make yet can still be held: the plugin learns of it before it releases it.
func TestAWaitingHandoverIsWantedUntilItIsMade(t *testing.T) {
	ctx, shop := context.Background(), NewFulfilmentShop("EUR")
	mine, _ := fulfilmentDesk(t, shop)
	get, write := must[nilda.FulfilmentGetAnswer](t), must[nilda.FulfilmentWriteAnswer](t)
	id := shop.HandOverTo("printer", "north", ada, teeLine(1))
	if a := get(mine.FulfilmentHandover(ctx, id)); a.Handover.Service != "north" {
		t.Fatalf("service %q", a.Handover.Service)
	}
	at := time.Now().Add(-time.Hour)
	wants := func(want string) {
		t.Helper()
		if a := get(mine.FulfilmentHandover(ctx, id)); a.Handover.Wants != want || (a.Handover.To != nil) != (want == nilda.FulfilmentWantsSubmit) {
			t.Fatalf("wants %s, not %s", a.Handover.Wants, want)
		}
	}
	report := func(state, code string) {
		t.Helper()
		at = at.Add(time.Minute)
		write(mine.ReportFulfilment(ctx, state+at.String(), nilda.FulfilmentReportRequest{ID: id, State: state, Code: code, At: at}))
	}
	report(nilda.FulfilmentWaiting, "")
	wants(nilda.FulfilmentWantsSubmit)
	shop.Hold(id)
	wants(nilda.FulfilmentWantsNothing)
	shop.Unhold(id)
	report(nilda.FulfilmentAttention, nilda.FulfilmentCodePayment)
	wants(nilda.FulfilmentWantsSubmit)
	report(nilda.FulfilmentAccepted, "")
	wants(nilda.FulfilmentWantsNothing)
	shop.Hold(id)
	shop.Unhold(id)
	wants(nilda.FulfilmentWantsNothing)
}

// What was said once is said for good: neither wish comes back, and an order that was not made after all may still end.
func TestAWishThatWasAnsweredDoesNotComeBack(t *testing.T) {
	ctx, shop := context.Background(), NewFulfilmentShop("EUR")
	mine, _ := fulfilmentDesk(t, shop)
	get, write := must[nilda.FulfilmentGetAnswer](t), must[nilda.FulfilmentWriteAnswer](t)
	start := time.Now().Add(-time.Hour)
	n := 0
	report := func(id, state, code string, at time.Time) nilda.FulfilmentWriteAnswer {
		t.Helper()
		n++
		return write(mine.ReportFulfilment(ctx, "report"+string(rune('a'+n)), nilda.FulfilmentReportRequest{ID: id, State: state, Code: code, At: at}))
	}
	wants := func(id, want string) {
		t.Helper()
		if a := get(mine.FulfilmentHandover(ctx, id)); a.Handover.Wants != want {
			t.Fatalf("wants %s, not %s", a.Handover.Wants, want)
		}
	}
	id := shop.HandOver("printer", ada, teeLine(1))
	report(id, nilda.FulfilmentAttention, nilda.FulfilmentCodePayment, start.Add(2*time.Minute))
	report(id, nilda.FulfilmentAccepted, "", start) // older news, and it is made all the same
	wants(id, nilda.FulfilmentWantsNothing)
	report(id, nilda.FulfilmentAttention, nilda.FulfilmentCodeOther, start.Add(3*time.Minute))
	shop.Hold(id)
	shop.Unhold(id)
	wants(id, nilda.FulfilmentWantsNothing)
	shop.CancelOrder(id)
	wants(id, nilda.FulfilmentWantsCancel)
	report(id, nilda.FulfilmentNotCancelled, "", start.Add(4*time.Minute))
	shop.CancelOrder(id)
	wants(id, nilda.FulfilmentWantsNothing)
	if a := report(id, nilda.FulfilmentCancelled, "", start.Add(5*time.Minute)); a.Refused != "" {
		t.Fatalf("cancelled after not_cancelled: %s", a.Refused)
	}
	if h, _ := shop.Kept(id); h.State != nilda.FulfilmentCancelled {
		t.Fatalf("%s", h.State)
	}
}
