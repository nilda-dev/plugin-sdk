package nilda

import (
	"strings"
	"testing"
	"time"
)

const fulfilmentAgentReason = "the owner and their assistant work on an order through the shop's own abilities and through the " +
	"fulfilling plugin's; a call made here would be under no plugin's name"

func fulfilmentRow(name, desc string, w *ContractWrite) ContractMethod {
	m := ContractMethod{Name: name, AnsweredBy: "provider", RetryClass: "failure", Fallback: "block", Idempotent: true, Agent: "none",
		AgentReason: fulfilmentAgentReason, Description: "EXPERIMENTAL. " + desc, Write: w}
	if w != nil {
		m.RetryClass = "answer"
	}
	return m
}

// shopFulfilmentV1 is door D6 (SHOP_FULFILMENT.md): some of an order's lines made and sent by somebody else.
var shopFulfilmentV1 = contractDef{
	name:   ContractShopFulfilment,
	status: ContractExperimental,
	description: "The shop's door for a plugin that has some of an order's lines made and sent by somebody else — a supplier, a warehouse, a " +
		"print-on-demand service (SHOP_FULFILMENT.md): which items it fulfils, the lines handed over to it once an order may ship, and what became of them.",
	methods: []methodDef{
		{fulfilmentRow(FulfilmentItemAssign, "The calling plugin fulfils one of the shop's items, called item_ref at its provider. Orders placed from now on hand the item's lines to it; an order placed before keeps what it had. Refused: unknown_item, taken.",
			&ContractWrite{Record: FulfilmentItemRecord, Undo: FulfilmentItemUnassign, Emits: EventFulfilmentItemAssigned}),
			FulfilmentAssignRequest{}, FulfilmentWriteAnswer{}},
		{fulfilmentRow(FulfilmentItemUnassign, "Take an assignment back: the shop fulfils the item itself on orders placed from now on. Refused: unknown_write, undone_already.",
			&ContractWrite{Record: FulfilmentItemRecord, Emits: EventFulfilmentItemUnassigned}),
			UndoInput{}, FulfilmentWriteAnswer{}},
		{fulfilmentRow(FulfilmentProductPut, "Bring a product the provider makes into the shop as a DRAFT without a price, fulfilled by the calling plugin; the same ref again updates the draft it made. One that is or was on sale, or that its owner changed, keeps everything but its cost and availability. Refused: on_sale, changed_by_owner.",
			&ContractWrite{Record: FulfilmentProductRecord, Undo: FulfilmentProductRemove, Emits: EventFulfilmentProductPut}),
			FulfilmentProduct{}, FulfilmentProductAnswer{}},
		{fulfilmentRow(FulfilmentProductRemove, "Take a draft the calling plugin made out of the shop, into the site's recycle bin. Refused: on_sale, changed_by_owner, unknown_write, undone_already.",
			&ContractWrite{Record: FulfilmentProductRecord, Emits: EventFulfilmentProductRemoved}),
			UndoInput{}, FulfilmentWriteAnswer{}},
		{fulfilmentRow(FulfilmentHandoversList, "The calling plugin's hand-overs that want something of it, oldest first: submit (have the lines made and sent) or cancel. An order is listed under submit only while the shop itself would ship it: its money is in, and nothing holds it.", nil),
			FulfilmentListRequest{}, FulfilmentList{}},
		{fulfilmentRow(FulfilmentHandoverGet, "One of the calling plugin's hand-overs: its key, its lines and, only while it is to be submitted, where they go. found is false for another plugin's.", nil),
			FulfilmentGetRequest{}, FulfilmentGetAnswer{}},
		{fulfilmentRow(FulfilmentHandoverReport, "What the provider said of a hand-over: waiting, accepted, refused, cancelled, not_cancelled or attention, with why, the provider's own reference and its cost. A report older than one the shop has changes nothing. Refused: unknown_handover, closed.",
			&ContractWrite{Record: FulfilmentReportRecord, Emits: EventFulfilmentReported,
				Final: "what a provider said of an order at a moment is a fact: a later report follows it, and none is unsaid"}),
			FulfilmentReportRequest{}, FulfilmentWriteAnswer{}},
		{fulfilmentRow(FulfilmentParcelAdd, "A parcel of a hand-over has left: its lines, carrier and tracking. The shop keeps it with its own shipments and tells the buyer as it does for those. One parcel_ref is one parcel. Refused: unknown_handover, more_than_handed_over.",
			&ContractWrite{Record: FulfilmentParcelRecord, Undo: FulfilmentParcelVoid, Emits: EventFulfilmentParcelAdded}),
			FulfilmentParcel{}, FulfilmentWriteAnswer{}},
		{fulfilmentRow(FulfilmentParcelVoid, "Take back a parcel that was reported by mistake: its lines are still to be sent. Refused: delivered, unknown_write, undone_already.",
			&ContractWrite{Record: FulfilmentParcelRecord, Emits: EventFulfilmentParcelVoided}),
			UndoInput{}, FulfilmentWriteAnswer{}},
	},
}

func TestAHandoverIsOneAPluginCanActOn(t *testing.T) {
	good := func() FulfilmentHandover {
		return FulfilmentHandover{ID: "h1", Key: "0123456789abcdef0123456789abcdef", OrderID: "o1", OrderRef: "NLD-1042", Wants: FulfilmentWantsSubmit,
			Currency: "EUR", Lines: []FulfilmentLine{{LineID: "a", SKU: "TEE", Title: "Tee", ItemRef: "501", Quantity: 2, UnitValueMinor: 1999}},
			To: &ShipAddress{Name: "Ada", Line1: "Ring 1", Country: "AT"}}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*FulfilmentHandover){
		"a key with dashes":              func(h *FulfilmentHandover) { h.Key = "01234567-89ab-cdef-0123-456789abcdef" },
		"no address to send to":          func(h *FulfilmentHandover) { h.To = nil },
		"no street":                      func(h *FulfilmentHandover) { h.To.Line1 = " " },
		"an address while cancelling":    func(h *FulfilmentHandover) { h.Wants = FulfilmentWantsCancel },
		"an address when all is over":    func(h *FulfilmentHandover) { h.Wants = FulfilmentWantsNothing },
		"a word nobody declared":         func(h *FulfilmentHandover) { h.Wants = "print" },
		"no lines":                       func(h *FulfilmentHandover) { h.Lines = nil },
		"a line twice":                   func(h *FulfilmentHandover) { h.Lines = append(h.Lines, h.Lines[0]) },
		"a line with no item":            func(h *FulfilmentHandover) { h.Lines[0].ItemRef = "" },
		"a line of nothing":              func(h *FulfilmentHandover) { h.Lines[0].Quantity = 0 },
		"a currency ISO 4217 lacks":      func(h *FulfilmentHandover) { h.Currency = "XYZ" },
		"a value a buyer could not have": func(h *FulfilmentHandover) { h.Lines[0].UnitValueMinor = -1 },
	} {
		h := good()
		spoil(&h)
		if h.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAFulfilmentReportSaysWhyExactlyWhenItMust(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		r  FulfilmentReportRequest
		ok bool
	}{
		"waiting with its cost":       {FulfilmentReportRequest{ID: "h", State: FulfilmentWaiting, At: now, Cost: &FulfilmentMoney{"USD", 1460}}, true},
		"refused with why":            {FulfilmentReportRequest{ID: "h", State: FulfilmentRefused, At: now, Code: FulfilmentCodeAddress, Reason: "zip"}, true},
		"refused without why":         {FulfilmentReportRequest{ID: "h", State: FulfilmentRefused, At: now}, false},
		"attention, a made-up why":    {FulfilmentReportRequest{ID: "h", State: FulfilmentAttention, At: now, Code: "moon"}, false},
		"accepted with why":           {FulfilmentReportRequest{ID: "h", State: FulfilmentAccepted, At: now, Code: FulfilmentCodeOther}, false},
		"accepted with a made-up why": {FulfilmentReportRequest{ID: "h", State: FulfilmentAccepted, At: now, Code: "moon"}, false},
		"a state nobody declared":     {FulfilmentReportRequest{ID: "h", State: "printed", At: now}, false},
		"no moment":                   {FulfilmentReportRequest{ID: "h", State: FulfilmentAccepted}, false},
		"tomorrow":                    {FulfilmentReportRequest{ID: "h", State: FulfilmentAccepted, At: now.Add(24 * time.Hour)}, false},
		"a cost below nothing":        {FulfilmentReportRequest{ID: "h", State: FulfilmentAccepted, At: now, Cost: &FulfilmentMoney{"USD", -1}}, false},
	} {
		if err := c.r.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAFulfilmentParcelHoldsGoodsAndLinksNowhereElse(t *testing.T) {
	good := FulfilmentParcel{ID: "h", ParcelRef: "10", TrackingURL: "https://track.example/1", Lines: []FulfilmentParcelLine{{"a", 1}}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"javascript:alert(1)", "data:text/html,x", "//track.example/1", "file:///etc/passwd"} {
		p := good
		p.TrackingURL = link
		if p.Validate() == nil {
			t.Errorf("%s was accepted as a tracking link", link)
		}
	}
	for _, lines := range [][]FulfilmentParcelLine{nil, {{"a", 0}}, {{"a", 1}, {"a", 1}}, {{"", 1}}} {
		p := good
		p.Lines = lines
		if p.Validate() == nil {
			t.Errorf("a parcel of %v was accepted", lines)
		}
	}
}

func TestAFulfilmentProductsVariantsAnswerItsChoices(t *testing.T) {
	good := func() FulfilmentProduct {
		return FulfilmentProduct{Ref: "13", Title: "Fox tee", Axes: []string{"Color", "Size"}, Variants: []FulfilmentVariant{
			{ItemRef: "10", Values: []string{"Red", "S"}, Cost: &FulfilmentMoney{"USD", 985}, Available: true}, {ItemRef: "11", Values: []string{"Red", "M"}}}}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*FulfilmentProduct){
		"a choice not answered":        func(p *FulfilmentProduct) { p.Variants[0].Values = []string{"Red"} },
		"two variants alike":           func(p *FulfilmentProduct) { p.Variants[1].Values = []string{"red", "s"} },
		"two variants of one name":     func(p *FulfilmentProduct) { p.Variants[1].ItemRef = "10" },
		"two variants and no choice":   func(p *FulfilmentProduct) { p.Axes = nil; p.Variants[0].Values, p.Variants[1].Values = nil, nil },
		"four choices":                 func(p *FulfilmentProduct) { p.Axes = []string{"a", "b", "c", "d"} },
		"a choice named twice":         func(p *FulfilmentProduct) { p.Axes = []string{"Size", "size"} },
		"no variant":                   func(p *FulfilmentProduct) { p.Variants = nil },
		"no title":                     func(p *FulfilmentProduct) { p.Title = "" },
		"a cost in no currency":        func(p *FulfilmentProduct) { p.Variants[0].Cost = &FulfilmentMoney{AmountMinor: 1} },
		"a title of two lines":         func(p *FulfilmentProduct) { p.Title = "a\nb" },
		"a description without an end": func(p *FulfilmentProduct) { p.Description = strings.Repeat("x", maxFulfilmentBody+1) },
	} {
		p := good()
		spoil(&p)
		if p.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAFulfilmentAnswerIsARecordOrARefusal(t *testing.T) {
	for name, c := range map[string]struct {
		a  FulfilmentWriteAnswer
		ok bool
	}{
		"a record":          {FulfilmentWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "r"}}, true},
		"a record, again":   {FulfilmentWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "r", Already: true}}, true},
		"a refusal":         {FulfilmentWriteAnswer{Refused: FulfilmentTooMany}, true},
		"nothing":           {FulfilmentWriteAnswer{}, false},
		"both":              {FulfilmentWriteAnswer{WriteAnswer: WriteAnswer{RecordID: "r"}, Refused: FulfilmentTooMany}, false},
		"a made-up refusal": {FulfilmentWriteAnswer{Refused: "moon"}, false},
	} {
		if err := c.a.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheFulfilmentEventIsWholeOrRefused(t *testing.T) {
	if e, err := DecodeFulfilmentRequested([]byte(`{"plugin":"p","handover_id":"h","order_id":"o","wants":"submit"}`)); err != nil || e.HandoverID != "h" {
		t.Fatalf("%+v %v", e, err)
	}
	for _, bad := range []string{`{`, `{}`, `{"plugin":"p","handover_id":"h","order_id":"o","wants":"nothing"}`, `{"handover_id":"h","order_id":"o","wants":"submit"}`} {
		if _, err := DecodeFulfilmentRequested([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
