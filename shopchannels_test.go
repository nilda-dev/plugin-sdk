package nilda

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nilda-dev/plugin-sdk/contract"
)

const channelAgentReason = "the owner and their assistant work on an order through the shop's own abilities and through the " +
	"marketplace plugin's; a call made here would be under no plugin's name"

func channelRow(name, desc string, w *ContractWrite) ContractMethod {
	m := ContractMethod{Name: name, AnsweredBy: "provider", RetryClass: "failure", Fallback: "block", Idempotent: true, Agent: "none",
		AgentReason: channelAgentReason, Description: "EXPERIMENTAL. " + desc, Write: w}
	if w != nil {
		m.RetryClass = "answer"
	}
	return m
}

// shopChannelsV1 is door D7 (SHOP_CHANNELS.md): sales made on somebody else's site.
var shopChannelsV1 = contractDef{
	name:   ContractShopChannels,
	status: ContractExperimental,
	description: "The shop's door for a plugin that sells the shop's goods on a marketplace (SHOP_CHANNELS.md): the stock to offer " +
		"there, the marketplace's paid orders recorded as orders to ship, their parcels, and the cancellations and refunds the " +
		"marketplace made.",
	methods: []methodDef{
		{channelRow(ChannelStockGet, "How many of these items the shop can sell now, as absolute figures to offer elsewhere. known false: no item a marketplace can sell has the SKU. counted false: the shop keeps no count of it.", nil),
			ChannelStockRequest{}, ChannelStockAnswer{}},
		{channelRow(ChannelStockHold, "Set aside units a marketplace has sold and not been paid for yet, until the order is recorded, released, or expires_at. What is no longer there is answered as short. Refused: unknown_item, already_recorded.",
			&ContractWrite{Record: ChannelHoldRecord, Undo: ChannelStockRelease, Emits: EventChannelStockHeld}),
			ChannelHoldRequest{}, ChannelHoldAnswer{}},
		{channelRow(ChannelStockRelease, "Give a hold's units back. Refused: unknown_write, undone_already.",
			&ContractWrite{Record: ChannelHoldRecord, Emits: EventChannelStockReleased}),
			UndoInput{}, ChannelWriteAnswer{}},
		{channelRow(ChannelOrderRecord, "Record a PAID marketplace order as an ordinary order to ship: its money taken by the marketplace, its units from stock even past what is there, no email and no mail to the buyer. The same channel and external_id is the same order. Refused: unknown_item, unsupported_item.",
			&ContractWrite{Record: ChannelSaleRecord, Emits: EventChannelOrderRecorded,
				Final: "a sale a marketplace made is a fact: it is cancelled or refunded, never taken back"}),
			ChannelOrder{}, ChannelOrderAnswer{}},
		{channelRow(ChannelOrderGet, "One marketplace order of the calling plugin's as the shop has it now: what is left to ship, what was cancelled and refunded, and its parcels with their tracking. found is false for another plugin's.", nil),
			ChannelOrderGetRequest{}, ChannelOrderGetAnswer{}},
		{channelRow(ChannelOrderShip, "Record a parcel the marketplace says left, with its lines (none: all that is left). One parcel_ref is one parcel. Refused: unknown_order, more_than_ordered.",
			&ContractWrite{Record: ChannelParcelRecord, Emits: EventChannelOrderShipped,
				Final: "a parcel a marketplace says left is a fact; the owner corrects a wrong one in the shop"}),
			ChannelShipment{}, ChannelWriteAnswer{}},
		{channelRow(ChannelOrderCancel, "Record units the marketplace cancelled before they left (none named: all that is left) and the money it gave back for them: they go back on sale. Refused: unknown_order, shipped, more_than_ordered, more_than_paid.",
			&ContractWrite{Record: ChannelCancelRecord, Emits: EventChannelOrderCancelled,
				Final: "a cancellation a marketplace made is a fact: the buyer has been told and paid back there"}),
			ChannelCancellation{}, ChannelWriteAnswer{}},
		{channelRow(ChannelOrderRefund, "Record money the marketplace gave the buyer back for goods that left, or as goodwill. No stock moves: goods that come back are received as any return. Refused: unknown_order, more_than_ordered, more_than_paid.",
			&ContractWrite{Record: ChannelRefundRecord, Emits: EventChannelOrderRefunded,
				Final: "money a marketplace gave back is gone: nothing here can take it back"}),
			ChannelRefund{}, ChannelWriteAnswer{}},
		{channelRow(ChannelOrderNotice, "Put something the merchant must see on the order and raise an alert: the buyer asked to cancel, the request was withdrawn, or the plugin could not do something. Refused: unknown_order.",
			&ContractWrite{Record: ChannelNoticeRecord, Emits: EventChannelOrderNoticed,
				Final: "what a marketplace said at a moment is a fact: a later notice follows it"}),
			ChannelNotice{}, ChannelWriteAnswer{}},
		{channelRow(ChannelBuyersForget, "Remove this channel's buyers (name, street, phone) from every order of it that is sent or cancelled, because the plugin was disconnected or is being removed. kept counts the orders that still hold their buyer: still to be sent, or removed by the shop's next run.",
			&ContractWrite{Record: ChannelForgetRecord, Emits: EventChannelBuyersForgotten,
				Final: "a buyer's data removed cannot be brought back"}),
			ChannelForgetRequest{}, ChannelForgetAnswer{}},
	},
}

func TestAChannelOrderIsOneTheShopCanKeep(t *testing.T) {
	good := func() ChannelOrder {
		return ChannelOrder{Channel: "amazon", ExternalID: "305-1", PlacedAt: time.Now(), Currency: "EUR",
			ShipTo:        ShipAddress{Name: "Ada", Line1: "Ring 1", Country: "AT"},
			Lines:         []ChannelLine{{ExternalLineID: "1", SKU: "TEE", Quantity: 2, UnitPriceMinor: 1000, DiscountMinor: 100}},
			ShippingMinor: 500, FeeMinor: 200, TotalMinor: 2600, TaxCollectedBy: ChannelTaxBySeller}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*ChannelOrder){
		"a buyer's email":          func(o *ChannelOrder) { o.ShipTo.Email = "a@example.com" },
		"no street":                func(o *ChannelOrder) { o.ShipTo.Line1 = " " },
		"a total that is off":      func(o *ChannelOrder) { o.TotalMinor-- },
		"a channel with a space":   func(o *ChannelOrder) { o.Channel = "Amazon DE" },
		"no tax side":              func(o *ChannelOrder) { o.TaxCollectedBy = "" },
		"a line twice":             func(o *ChannelOrder) { o.Lines = append(o.Lines, o.Lines[0]) },
		"a discount past the line": func(o *ChannelOrder) { o.Lines[0].DiscountMinor = 2001 },
		"a price past all sales":   func(o *ChannelOrder) { o.Lines[0].UnitPriceMinor = maxChannelAmount },
		"kept for ever and a day":  func(o *ChannelOrder) { o.PersonalDataDays = MaxChannelPersonalDataDays + 1 },
		"no day it was placed":     func(o *ChannelOrder) { o.PlacedAt = time.Time{} },
		"a NUL in the name":        func(o *ChannelOrder) { o.ShipTo.Name = "a\x00" },
	} {
		o := good()
		spoil(&o)
		if o.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAChannelRefundsPartsAddUp(t *testing.T) {
	r := ChannelRefund{OrderID: "o", RefundRef: "r", AmountMinor: 1500, ShippingMinor: 500,
		Lines: []ChannelRefundLine{{ExternalLineID: "1", Quantity: 1, AmountMinor: 1000}}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	r.AmountMinor = 1400
	if r.Validate() == nil {
		t.Fatal("parts that do not add up were accepted")
	}
	if err := (ChannelRefund{OrderID: "o", RefundRef: "r", AmountMinor: 1400}).Validate(); err != nil {
		t.Fatalf("money by amount alone: %v", err)
	}
	if err := (ChannelRefund{OrderID: "o", RefundRef: "r", AmountMinor: 200, FeeMinor: 200}).Validate(); err != nil {
		t.Fatalf("other charges alone: %v", err)
	}
}

func TestAChannelHoldEndsAndATrackingLinkIsSecure(t *testing.T) {
	hold := ChannelHoldRequest{Channel: "amazon", ExternalID: "1", Lines: []ChannelQuantity{{SKU: "TEE", Quantity: 1}}}
	for _, ends := range []time.Duration{-time.Hour, MaxChannelHold + time.Hour} {
		hold.ExpiresAt = time.Now().Add(ends)
		if hold.Validate() == nil {
			t.Fatalf("a hold ending in %v was accepted", ends)
		}
	}
	hold.ExpiresAt = time.Now().Add(MaxChannelHold)
	if err := hold.Validate(); err != nil {
		t.Fatal(err)
	}
	parcel := ChannelShipment{OrderID: "o", ParcelRef: "p", ShippedAt: time.Now()}
	for u, good := range map[string]bool{"": true, "https://t.example/1": true, "HTTPS://t.example/1": true,
		"http://t.example/1": false, "javascript:alert(1)": false} {
		parcel.TrackingURL = u
		if (parcel.Validate() == nil) != good {
			t.Fatalf("tracking_url %q: %v", u, parcel.Validate())
		}
	}
}

func TestAChannelWritesKeyNamesWhatItIsFor(t *testing.T) {
	if k := channelKey("order", "amazon", "305-1"); k != "order:amazon:305-1" {
		t.Fatal(k)
	}
	long := channelKey("refund", strings.Repeat("o", 200), strings.Repeat("r", 100))
	if len(long) > 255 || !strings.HasPrefix(long, "refund:") || long == channelKey("refund", strings.Repeat("o", 200), strings.Repeat("s", 100)) {
		t.Fatal(long)
	}
}

// Serve answers a plugin that is a ChannelShop and wrote no ServiceMethods: every method of the contract, or the door is
// shut on a real site while every test of the shop's own methods passes.
func TestServeFindsAChannelShopByItself(t *testing.T) {
	contract, found := ContractNamed(ContractShopChannels)
	sp := serviceProviderOf(struct {
		Handler
		ChannelShop
	}{})
	if !found || sp == nil {
		t.Fatal("a ChannelShop is answered by nothing")
	}
	answered := map[string]bool{}
	for _, m := range sp.ServiceMethods() {
		answered[m.Method] = m.Contract == ContractShopChannels
	}
	for _, m := range contract.Methods {
		if !answered[m.Name] {
			t.Errorf("%s is not answered", m.Name)
		}
	}
}

// And the same of every provider interface the SDK has methods for: each XMethods(p X) has its X in serviceProviderOf.
func TestServeFindsEveryProvider(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	declares := regexp.MustCompile(`(?m)^func \w+Methods\(p (\w+)\) \[\]ServiceMethod`)
	discovery, err := os.ReadFile("services.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range declares.FindAllStringSubmatch(string(src), -1) {
			found++
			if !strings.Contains(string(discovery), "h.("+m[1]+")") {
				t.Errorf("%s: Serve does not find a %s by itself", f, m[1])
			}
		}
	}
	if found < 10 {
		t.Fatalf("only %d provider interfaces found", found)
	}
}

// channelShopPlugin is a shop as Serve sees one: a Handler that echoes a hook it does not filter, and a ChannelShop.
type channelShopPlugin struct {
	ChannelShop
}

func (channelShopPlugin) Init(context.Context, *Core) (InitResult, error)   { return InitResult{}, nil }
func (channelShopPlugin) HandleEvent(context.Context, string, []byte) error { return nil }
func (channelShopPlugin) HandleHook(_ context.Context, _ string, payload []byte) ([]byte, error) {
	return payload, nil
}
func (channelShopPlugin) ChannelStockOf(_ context.Context, req ChannelStockRequest) (ChannelStockAnswer, error) {
	return ChannelStockAnswer{Stock: []ChannelStock{{SKU: req.SKUs[0], Known: true, Counted: true, Quantity: 4}}}, nil
}

// The door through Serve's own dispatch, as Core calls it: the shop answers, and the request does not come back as its
// own answer, which is what a shop Serve did not find did.
func TestAChannelDoorAnswersThroughServe(t *testing.T) {
	s := &pluginServer{handler: channelShopPlugin{}}
	res, err := s.HandleHook(context.Background(), &contract.HookRequest{
		Hook: ServiceHook(ContractShopChannels, ChannelStockGet), Payload: []byte(`{"skus":["TEE"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	var got ChannelStockAnswer
	if err := json.Unmarshal(res.Payload, &got); err != nil || len(got.Stock) != 1 || got.Stock[0].Quantity != 4 {
		t.Fatalf("answered %s: %v", res.Payload, err)
	}
}
