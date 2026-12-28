package nildatest_test

import (
	"context"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
	"github.com/nilda-dev/plugin-sdk/nildatest"
)

func channelDesk(t *testing.T) (*nildatest.ChannelShop, *nilda.Services) {
	t.Helper()
	shop := nildatest.NewChannelShop("EUR")
	shop.AddItem("TEE", 3)
	shop.AddUnsupportedItem("EBOOK")
	desk := nildatest.NewServices()
	desk.Provider("ecommerce", shop)
	core, _, srv := desk.Core("marketplaces", nilda.ContractShopChannels)
	t.Cleanup(srv.Close)
	return shop, core.API().Services()
}

func sale(ref string, qty int64) nilda.ChannelOrder {
	return nilda.ChannelOrder{Channel: "amazon", ExternalID: ref, PlacedAt: time.Now(), Currency: "EUR",
		ShipTo:        nilda.ShipAddress{Name: "A Buyer", Line1: "Street 1", City: "Berlin", PostalCode: "10115", Country: "DE"},
		Lines:         []nilda.ChannelLine{{ExternalLineID: "1", SKU: "TEE", Quantity: qty, UnitPriceMinor: 1000}},
		ShippingMinor: 500, TotalMinor: 1000*qty + 500, TaxCollectedBy: nilda.ChannelTaxBySeller}
}

func TestAChannelOrderIsRecordedOnceAndTakesStock(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	first, err := s.RecordChannelOrder(ctx, sale("111-1", 2))
	if err != nil || first.Refused != "" || first.OrderRef == "" {
		t.Fatalf("record: %+v, %v", first, err)
	}
	again, err := s.RecordChannelOrder(ctx, sale("111-1", 2))
	if err != nil || !again.Already || again.RecordID != first.RecordID {
		t.Fatalf("again: %+v, %v", again, err)
	}
	if len(shop.Orders()) != 1 || shop.Available("TEE") != 1 {
		t.Fatalf("orders %d, left %d", len(shop.Orders()), shop.Available("TEE"))
	}
	// Sold past the shelf: the marketplace sold it, so it is kept, and no more is offered.
	if _, err := s.RecordChannelOrder(ctx, sale("111-2", 2)); err != nil {
		t.Fatal(err)
	}
	stock, err := s.ChannelStock(ctx, []string{"TEE", "EBOOK", "NONE"})
	if err != nil || shop.Available("TEE") != -1 || stock.Stock[0].Quantity != 0 || !stock.Stock[0].Known ||
		stock.Stock[1].Known || stock.Stock[2].Known {
		t.Fatalf("stock %+v, left %d, %v", stock, shop.Available("TEE"), err)
	}
}

func TestAChannelOrderRefusesAnItemTheShopHasNot(t *testing.T) {
	_, s := channelDesk(t)
	o := sale("111-3", 1)
	o.Lines[0].SKU = "NONE"
	a, err := s.RecordChannelOrder(context.Background(), o)
	if err != nil || a.Refused != nilda.ChannelUnknownItem || len(a.UnknownSKUs) != 1 {
		t.Fatalf("%+v, %v", a, err)
	}
}

func TestAChannelOrderWithABuyersEmailOrAWrongTotalIsNotSent(t *testing.T) {
	_, s := channelDesk(t)
	o := sale("111-4", 1)
	o.ShipTo.Email = "x@marketplace.example"
	if _, err := s.RecordChannelOrder(context.Background(), o); err == nil {
		t.Fatal("a buyer's email went into the shop")
	}
	o = sale("111-4", 1)
	o.TotalMinor++
	if _, err := s.RecordChannelOrder(context.Background(), o); err == nil {
		t.Fatal("a total that does not add up went into the shop")
	}
}

func TestASecondHoldOfAnOrderReplacesTheFirst(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	for _, n := range []int64{2, 1} {
		if _, err := s.HoldChannelStock(ctx, nilda.ChannelHoldRequest{Channel: "amazon", ExternalID: "222-9",
			Lines: []nilda.ChannelQuantity{{SKU: "TEE", Quantity: n}}, ExpiresAt: time.Now().Add(time.Duration(n) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if shop.Available("TEE") != 2 {
		t.Fatalf("left %d of 3 with 1 held", shop.Available("TEE"))
	}
}

// A hold taken back and asked again in the same words is a new hold, and can be taken back again.
func TestAHoldAskedAgainAfterItsReleaseHoldsAgain(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	ask := nilda.ChannelHoldRequest{Channel: "amazon", ExternalID: "222-8",
		Lines: []nilda.ChannelQuantity{{SKU: "TEE", Quantity: 2}}, ExpiresAt: time.Now().Add(time.Hour)}
	for range 2 {
		h, err := s.HoldChannelStock(ctx, ask)
		if err != nil || h.Already || shop.Available("TEE") != 1 {
			t.Fatalf("hold: %+v, %v, left %d", h, err, shop.Available("TEE"))
		}
		r, err := s.ReleaseChannelStock(ctx, h.RecordID)
		if err != nil || r.Refused != "" || r.Already || shop.Available("TEE") != 3 {
			t.Fatalf("release: %+v, %v, left %d", r, err, shop.Available("TEE"))
		}
	}
}

// A cancellation says where its money is told: with it, or nothing (0) and a refund of its own.
func TestAChannelCancellationMayCarryNoMoney(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	a, err := s.RecordChannelOrder(ctx, sale("333-2", 2))
	if err != nil {
		t.Fatal(err)
	}
	none := int64(0)
	c, err := s.CancelChannelOrder(ctx, nilda.ChannelCancellation{OrderID: a.RecordID, CancelRef: "c", AmountMinor: &none})
	if err != nil || c.Refused != "" || shop.Available("TEE") != 3 {
		t.Fatalf("%+v, %v, left %d", c, err, shop.Available("TEE"))
	}
	st, err := s.ChannelOrderState(ctx, nilda.ChannelOrderGetRequest{OrderID: a.RecordID})
	if err != nil || !st.Order.Cancelled || st.Order.RefundedMinor != 0 {
		t.Fatalf("%+v, %v", st.Order, err)
	}
	r, err := s.RefundChannelOrder(ctx, nilda.ChannelRefund{OrderID: a.RecordID, RefundRef: "r", AmountMinor: 2500})
	if err != nil || r.Refused != "" {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestAHoldIsGivenBackByTheOrderOrARelease(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	h, err := s.HoldChannelStock(ctx, nilda.ChannelHoldRequest{Channel: "amazon", ExternalID: "222-1",
		Lines: []nilda.ChannelQuantity{{SKU: "TEE", Quantity: 5}}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || len(h.Short) != 1 || h.Short[0].Quantity != 2 || shop.Available("TEE") != 0 {
		t.Fatalf("%+v, %v, left %d", h, err, shop.Available("TEE"))
	}
	if _, err := s.RecordChannelOrder(ctx, sale("222-1", 1)); err != nil || shop.Available("TEE") != 2 {
		t.Fatalf("recording gives the hold back: left %d, %v", shop.Available("TEE"), err)
	}
	r, err := s.ReleaseChannelStock(ctx, h.RecordID)
	if err != nil || r.Refused != nilda.ChannelUndoneAlready {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestAChannelOrderIsShippedCancelledAndRefunded(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	a, err := s.RecordChannelOrder(ctx, sale("333-1", 3))
	if err != nil {
		t.Fatal(err)
	}
	id := a.RecordID
	c, err := s.CancelChannelOrder(ctx, nilda.ChannelCancellation{OrderID: id, CancelRef: "c1",
		Lines: []nilda.ChannelParcelLine{{ExternalLineID: "1", Quantity: 1}}})
	if err != nil || c.Refused != "" || shop.Available("TEE") != 1 {
		t.Fatalf("%+v, %v, left %d", c, err, shop.Available("TEE"))
	}
	if _, err := shop.Ship(id, "DHL", "JD1"); err != nil {
		t.Fatal(err)
	}
	st, err := s.ChannelOrderState(ctx, nilda.ChannelOrderGetRequest{Channel: "amazon", ExternalID: "333-1"})
	if err != nil || !st.Found || st.Order.Lines[0].Shipped != 2 || st.Order.Lines[0].Cancelled != 1 || len(st.Order.Parcels) != 1 ||
		st.Order.RefundedMinor != 1000 {
		t.Fatalf("%+v, %v", st.Order, err)
	}
	c, err = s.CancelChannelOrder(ctx, nilda.ChannelCancellation{OrderID: id, CancelRef: "c2"})
	if err != nil || c.Refused != nilda.ChannelShipped {
		t.Fatalf("a shipped order cancelled: %+v, %v", c, err)
	}
	refund := nilda.ChannelRefund{OrderID: id, RefundRef: "r1", AmountMinor: 1500,
		Lines: []nilda.ChannelRefundLine{{ExternalLineID: "1", Quantity: 1, AmountMinor: 1000}}, ShippingMinor: 500}
	for i := range 2 {
		r, err := s.RefundChannelOrder(ctx, refund)
		if err != nil || r.Refused != "" || r.Already != (i == 1) {
			t.Fatalf("refund %d: %+v, %v", i, r, err)
		}
	}
	r, err := s.RefundChannelOrder(ctx, nilda.ChannelRefund{OrderID: id, RefundRef: "r2", AmountMinor: 9000})
	if err != nil || r.Refused != nilda.ChannelTooMuch {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestAChannelsBuyersAreForgottenOnceSent(t *testing.T) {
	ctx := context.Background()
	shop, s := channelDesk(t)
	first, err := s.RecordChannelOrder(ctx, sale("555-1", 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordChannelOrder(ctx, sale("555-2", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := shop.Ship(first.RecordID, "DHL", "JD"); err != nil {
		t.Fatal(err)
	}
	// One order named: only it.
	one, err := s.ForgetChannelBuyers(ctx, nilda.ChannelForgetRequest{Channel: "amazon", Ref: "deletion-1", ExternalIDs: []string{"555-2"}})
	if err != nil || one.Forgotten != 0 || one.Kept != 1 {
		t.Fatalf("%+v, %v", one, err)
	}
	a, err := s.ForgetChannelBuyers(ctx, nilda.ChannelForgetRequest{Channel: "amazon", Ref: "disconnect-1"})
	if err != nil || a.Forgotten != 1 || a.Kept != 1 {
		t.Fatalf("%+v, %v", a, err)
	}
	if o, _ := shop.Order(first.RecordID); o.Sent.ShipTo.Name != "" || o.Sent.ShipTo.Country != "DE" {
		t.Fatalf("%+v", o.Sent.ShipTo)
	}
}

func TestAnotherPluginsChannelOrderReadsAsNone(t *testing.T) {
	ctx := context.Background()
	shop := nildatest.NewChannelShop("EUR")
	shop.AddItem("TEE", 3)
	desk := nildatest.NewServices()
	desk.Provider("ecommerce", shop)
	one, _, srv1 := desk.Core("marketplaces", nilda.ContractShopChannels)
	t.Cleanup(srv1.Close)
	other, _, srv2 := desk.Core("other", nilda.ContractShopChannels)
	t.Cleanup(srv2.Close)
	a, err := one.API().Services().RecordChannelOrder(ctx, sale("444-1", 1))
	if err != nil {
		t.Fatal(err)
	}
	st, err := other.API().Services().ChannelOrderState(ctx, nilda.ChannelOrderGetRequest{OrderID: a.RecordID})
	if err != nil || st.Found {
		t.Fatalf("%+v, %v", st, err)
	}
	c, err := other.API().Services().CancelChannelOrder(ctx, nilda.ChannelCancellation{OrderID: a.RecordID, CancelRef: "x"})
	if err != nil || c.Refused != nilda.ChannelUnknownOrder {
		t.Fatalf("%+v, %v", c, err)
	}
}
