package nilda

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// D-120 C (2026-12-11): everything the assistant does can be taken back — its presses of a plugin's row buttons, its
// bulk runs and its form saves too, not only its abilities. These hold the SDK half: the declarations (RowAction.Undo,
// BulkAction.Undo, PageForm.Undo, AbilityUndo.Bin), what Init refuses, what plugin.json carries, and what Serve takes
// off an answer before Core reads it.

// undoActionAbilities are undoPlugin's abilities and the three the admin pages below name: a run's inverse that takes
// it back by its run id, an ability that bins a product, and the read a run's check is.
func undoActionAbilities() []Ability {
	run := ObjectSchema(map[string]any{"run": map[string]any{"type": "string"}}, "run")
	return append(undoPlugin(),
		Ability{Name: "restore_prices", Class: ClassWrite, InputSchema: run},
		Ability{Name: "bin_product", Class: ClassDestructive, InputSchema: checkSchema, Undo: AbilityUndo{Bin: true}},
	)
}

// undoPages is a shop's products page declaring every shape: a row action undone by an ability with a check, one that
// bins the row, one with no way back and a compensation, a money button undone by money, buttons that declare nothing
// (one that changes nothing, one a person presses), a bulk run undone by its run id, and two forms — one whose edit is
// re-saved and whose new row is removed by an ability, one whose edit is undone by an ability with a check and whose new
// row has no way back.
func undoPages() []AdminPage {
	text := []FormField{{Key: "name", Label: "Name", Type: FieldText}, {Key: "photo", Label: "Photo", Type: FormImage}}
	return []AdminPage{{
		Key: "products", Label: "Products", Kind: "list", Table: "products",
		Actions: []RowAction{
			{Key: "reprice", Label: "Reprice", Undo: AbilityUndo{By: "set_price", Check: "product_version"}},
			{Key: "delete", Label: "Delete", Effect: EffectBulk, Undo: AbilityUndo{Bin: true}},
			{Key: "mail", Label: "Mail", Effect: EffectOutboundMail, Undo: NoUndo(UndoReasonSent, "mail_correction")},
			{Key: "capture", Label: "Capture", Effect: EffectMoney, Undo: UndoBy("refund")},
			{Key: "look", Label: "Look", Effect: EffectNone},
			{Key: "purge", Label: "Delete for good", Effect: EffectDeletePermanent},
			{Key: "plain", Label: "Plain"},
		},
		BulkActions: []BulkAction{
			{Key: "reprice", Label: "Reprice", Confirm: "Reprice them?", Undo: UndoBy("restore_prices")},
			{Key: "tag", Label: "Tag", Confirm: "Tag them?"},
		},
		Form: &PageForm{Create: true, Edit: true, Fields: text,
			Undo: FormUndo{Resave: true, Create: UndoBy("delete_product")}},
	}, {
		Key: "notes", Label: "Notes", Kind: "list", Table: "notes",
		Form: &PageForm{Create: true, Edit: true, Fields: text, Undo: FormUndo{
			AbilityUndo: AbilityUndo{By: "set_price", Check: "product_version"},
			Create:      NoUndo(UndoReasonInPlugin, "")}},
	}}
}

func TestWellDeclaredActionWaysBackPassInit(t *testing.T) {
	s := &pluginServer{handler: &recordingHandler{}}
	if _, err := s.wire(InitResult{Abilities: undoActionAbilities(), AdminPages: undoPages()}); err != nil {
		t.Fatalf("Init refused admin pages whose ways back are all sound: %v", err)
	}
}

// A stricter inverse is fine for an action too, and every mode that names no inverse passes alone.
func TestActionWaysBackCoreCanTakeAreAccepted(t *testing.T) {
	for why, p := range map[string]AdminPage{
		"a plain change undone by something that asks every time": {Key: "p", Actions: []RowAction{
			{Key: "a", Effect: EffectPublish, Undo: UndoBy("send_offer")}}},
		"an outward change undone by an outward ability": {Key: "p", Actions: []RowAction{
			{Key: "a", Effect: EffectOutward, Undo: UndoBy("delete_product")}}},
		"a charged change undone by a charged one": {Key: "p", Actions: []RowAction{
			{Key: "a", Effect: EffectSpend, Undo: UndoBy("buy_credit")}}},
		"no way back, no compensation": {Key: "p", Actions: []RowAction{
			{Key: "a", Undo: NoUndo(UndoReasonOutside, "")}}},
		"every reason Core translates": {Key: "p", Actions: func() []RowAction {
			var out []RowAction
			for _, r := range UndoReasons() {
				out = append(out, RowAction{Key: string(r), Undo: NoUndo(r, "")})
			}
			return out
		}()},
		"a row binned with no effect declared": {Key: "p", Actions: []RowAction{{Key: "a", Undo: AbilityUndo{Bin: true}}}},
		"a bulk run with no way back": {Key: "p", BulkActions: []BulkAction{
			{Key: "b", Undo: NoUndo(UndoReasonQueued, "mail_correction")}}},
		"a bulk run undone with a check": {Key: "p", BulkActions: []BulkAction{
			{Key: "b", Undo: AbilityUndo{By: "restore_prices", Check: "product_version"}}}},
		"a resave form with a repeater of plain rows": {Key: "p", Form: &PageForm{Edit: true, Undo: FormUndo{Resave: true},
			Fields: []FormField{{Key: "sizes", Type: FormRepeater, Fields: []FormField{{Key: "size", Type: FieldText}}}}}},
		"a form that only creates, with a create way back": {Key: "p", Form: &PageForm{Create: true,
			Undo: FormUndo{Create: AbilityUndo{By: "delete_product", Check: "product_version"}}}},
		"a form whose edit has no way back": {Key: "p", Form: &PageForm{Edit: true,
			Undo: FormUndo{AbilityUndo: NoUndo(UndoReasonOutside, "mail_correction")}}},
	} {
		if err := checkAdminUndo([]AdminPage{p}, undoActionAbilities()); err != nil {
			t.Errorf("%s: refused: %v", why, err)
		}
	}
}

// Every rule an ability's way back is held to holds an action's, and those only an action has; each refusal names the
// action and says what to do.
func TestInitRefusesAnActionWayBackCoreCouldNotTake(t *testing.T) {
	row := func(effect Effect, u AbilityUndo) AdminPage {
		return AdminPage{Key: "orders", Actions: []RowAction{{Key: "act", Effect: effect, Undo: u}}}
	}
	bulk := func(u AbilityUndo) AdminPage {
		return AdminPage{Key: "orders", BulkActions: []BulkAction{{Key: "run", Undo: u}}}
	}
	form := func(f PageForm) AdminPage { return AdminPage{Key: "orders", Form: &f} }
	both := PageForm{Create: true, Edit: true}
	withUndo := func(f PageForm, u FormUndo, fields ...FormField) PageForm {
		f.Undo, f.Fields = u, fields
		return f
	}
	for _, c := range []struct {
		why   string
		page  AdminPage
		words []string // fragments the refusal must say
	}{
		// The rules of checkAbilityUndo, with the action as the change.
		{"an inverse this plugin does not declare", row("", UndoBy("remove_order")), []string{"row action \"act\"", "remove_order"}},
		{"an inverse a person must perform (a credential)", row("", UndoBy("set_api_key")), []string{"set_api_key", "person's own act"}},
		{"an inverse a person must perform (sign_in)", row("", UndoBy("set_issuer")), []string{"set_issuer"}},
		{"an inverse no undo door reaches (importer only)", row("", UndoBy("import_rows")), []string{"import_rows", "both doors"}},
		{"an inverse that changes nothing", row("", UndoBy("list_products")), []string{"changes nothing"}},
		{"a money press undone by something that is not money", row(EffectMoney, UndoBy("send_offer")), []string{"money"}},
		{"an undeclared (outward) press undone by an effect of none", row("", UndoBy("draft_note")),
			[]string{"asks before a build runs it"}},
		{"mail undone by something that does not ask every time", row(EffectOutboundMail, UndoBy("draft_note")),
			[]string{"asks before every call"}},
		{"a charged press undone by something not charged", row(EffectSpend, UndoBy("refund")), []string{"charged"}},
		{"a check this plugin does not declare", row("", AbilityUndo{By: "set_price", Check: "price_ver"}), []string{"price_ver"}},
		{"a check that is not a read", row("", AbilityUndo{By: "set_price", Check: "delete_product"}), []string{"read"}},
		{"a check whose schema is not the target", row("", AbilityUndo{By: "set_price", Check: "list_products"}),
			[]string{"list_products", "kind"}},
		{"a check without an inverse", row("", AbilityUndo{Check: "product_version"}), []string{"set By"}},
		{"a way back and no way back at once", row("", AbilityUndo{By: "set_price", NoUndo: UndoReasonSent}), []string{"both"}},
		{"a compensation beside a way back", row("", AbilityUndo{By: "set_price", Compensation: "mail_correction"}),
			[]string{"compensation"}},
		{"a compensation alone", row("", AbilityUndo{Compensation: "mail_correction"}), []string{"NoUndo"}},
		{"a reason Core does not translate", row("", NoUndo("because", "")), []string{"because"}},
		{"a compensation this plugin does not declare", row("", NoUndo(UndoReasonSent, "apologise")), []string{"apologise"}},
		{"a compensation a person must perform", row("", NoUndo(UndoReasonSent, "set_api_key")), []string{"set_api_key"}},
		// What only a row action has: a press that changes nothing, or that only a person makes, declares none.
		{"a press of effect none with a way back", row(EffectNone, UndoBy("set_price")), []string{"effect none"}},
		{"a press of effect none with no way back", row(EffectNone, NoUndo(UndoReasonSent, "")), []string{"effect none"}},
		{"a permanent delete with a way back", row(EffectDeletePermanent, NoUndo(UndoReasonPermanent, "")),
			[]string{"person's own act", "delete_permanent"}},
		{"a credential press with a way back", row(EffectCredential, AbilityUndo{Bin: true}), []string{"person's own act"}},
		// The bin is its own way back: nothing beside it.
		{"the bin and an inverse", row("", AbilityUndo{Bin: true, By: "set_price"}), []string{"bin", "set_price", "choose one"}},
		{"the bin and no way back", row("", AbilityUndo{Bin: true, NoUndo: UndoReasonSent}), []string{"bin", "choose one"}},
		{"the bin and a check", row("", AbilityUndo{Bin: true, Check: "product_version"}), []string{"check"}},
		{"the bin and a compensation", row("", AbilityUndo{Bin: true, Compensation: "mail_correction"}), []string{"compensation"}},
		// A bulk run.
		{"a bulk run from the bin", bulk(AbilityUndo{Bin: true}), []string{"bulk action \"run\"", "run id"}},
		{"a bulk run undone by an inverse it does not declare", bulk(UndoBy("unprice")), []string{"unprice"}},
		{"a bulk run undone by something weaker", bulk(UndoBy("draft_note")), []string{"asks before a build runs it"}},
		{"a bulk run with a check and no inverse", bulk(AbilityUndo{Check: "product_version"}), []string{"set By"}},
		// A form.
		{"a resave beside an edit's inverse", form(withUndo(both, FormUndo{Resave: true,
			AbilityUndo: UndoBy("set_price")})), []string{"Resave", "set_price", "choose one"}},
		{"a resave over a file", form(withUndo(both, FormUndo{Resave: true}, FormField{Key: "manual", Type: FormFile})),
			[]string{"\"manual\"", "file"}},
		{"a resave over a gallery", form(withUndo(both, FormUndo{Resave: true}, FormField{Key: "photos", Type: FormGallery})),
			[]string{"\"photos\"", "gallery"}},
		{"a resave over a secret", form(withUndo(both, FormUndo{Resave: true},
			FormField{Key: "licence", Type: FieldText, Secret: true})), []string{"\"licence\"", "secret"}},
		{"a resave over a repeater's file", form(withUndo(both, FormUndo{Resave: true}, FormField{Key: "files",
			Type: FormRepeater, Fields: []FormField{{Key: "doc", Type: FormFile}}})), []string{"\"files.doc\""}},
		// A card the load fills per row may hold a file Init cannot see: Resave is refused beside one, whatever it holds.
		{"a resave beside a card filled per row", form(func() PageForm {
			f := withUndo(both, FormUndo{Resave: true}, FormField{Key: "name", Type: FieldText})
			f.Sections = []FormSection{{Key: "main", Label: "Main"}, {Key: "custom", Label: "Custom", Extra: true}}
			return f
		}()), []string{"FormSection.Extra", "By"}},
		{"an edit from the bin", form(withUndo(both, FormUndo{AbilityUndo: AbilityUndo{Bin: true}})), []string{"bin"}},
		{"a new row from the bin", form(withUndo(both, FormUndo{Create: AbilityUndo{Bin: true}})), []string{"create.bin"}},
		{"an edit's way back on a form that edits nothing", form(withUndo(PageForm{Create: true},
			FormUndo{Resave: true})), []string{"Edit is false"}},
		{"an edit's inverse on a form that edits nothing", form(withUndo(PageForm{Create: true},
			FormUndo{AbilityUndo: UndoBy("set_price")})), []string{"Edit is false"}},
		{"a new row's way back on a form that creates nothing", form(withUndo(PageForm{Edit: true},
			FormUndo{Create: UndoBy("delete_product")})), []string{"Create is false"}},
		{"an edit undone by an inverse it does not declare", form(withUndo(both,
			FormUndo{AbilityUndo: UndoBy("unedit")})), []string{"form of page \"orders\"'s edit", "unedit"}},
		{"an edit undone by a read", form(withUndo(both, FormUndo{AbilityUndo: UndoBy("list_products")})),
			[]string{"changes nothing"}},
		{"a new row removed by an ability it does not declare", form(withUndo(both,
			FormUndo{Create: UndoBy("remove_row")})), []string{"new row", "remove_row"}},
		{"a new row removed by something weaker", form(withUndo(both, FormUndo{Create: UndoBy("draft_note")})),
			[]string{"asks before a build runs it"}},
		{"a new row with a reason Core does not translate", form(withUndo(both, FormUndo{Create: NoUndo("gone", "")})),
			[]string{"gone"}},
	} {
		err := checkAdminUndo([]AdminPage{c.page}, undoActionAbilities())
		if err == nil {
			t.Errorf("%s: Init went on", c.why)
			continue
		}
		for _, w := range c.words {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: the refusal does not say %q: %v", c.why, w, err)
			}
		}
		// The same refusal stops Init, which is where an author meets it.
		s := &pluginServer{handler: &recordingHandler{}}
		if _, err := s.wire(InitResult{Abilities: undoActionAbilities(), AdminPages: []AdminPage{c.page}}); err == nil {
			t.Errorf("%s: checkAdminUndo refused it and Init did not", c.why)
		}
	}
}

// An ability may take its change to the bin too: Bin alone, and only on an ability that changes something.
func TestAnAbilitysBinIsHeldLikeItsOtherWaysBack(t *testing.T) {
	if err := checkAbilityUndo(undoActionAbilities()); err != nil {
		t.Fatalf("an ability that bins its row was refused: %v", err)
	}
	for why, u := range map[string]AbilityUndo{
		"the bin and an inverse":   {Bin: true, By: "delete_product"},
		"the bin and no way back":  {Bin: true, NoUndo: UndoReasonPermanent},
		"the bin and a check":      {Bin: true, Check: "product_version"},
		"the bin and compensation": {Bin: true, Compensation: "mail_correction"},
	} {
		list := append(undoPlugin(), Ability{Name: "bin_it", Class: ClassDestructive, Undo: u})
		if err := checkAbilityUndo(list); err == nil || !strings.Contains(err.Error(), "bin_it") {
			t.Errorf("%s: %v", why, err)
		}
	}
	list := append(undoPlugin(), Ability{Name: "peek", Class: ClassRead, Undo: AbilityUndo{Bin: true}})
	if err := checkAbilityUndo(list); err == nil || !strings.Contains(err.Error(), "changes nothing") {
		t.Errorf("a read that bins: %v", err)
	}
	// The declaration reaches Core in the Init answer (AbilityUndo.bin, proto field 5).
	for _, a := range abilitiesToContract(undoActionAbilities()) {
		if a.GetName() == "bin_product" && (!a.GetUndo().GetBin() || a.GetUndo().GetBy() != "") {
			t.Errorf("bin_product reached Core as %+v", a.GetUndo())
		}
		if a.GetName() == "create_product" && a.GetUndo().GetBin() {
			t.Errorf("an ability with an inverse reached Core as binned: %+v", a.GetUndo())
		}
	}
}

// THE DECLARATIONS AS plugin.json WRITES THEM. Core reads the manifest, so the keys are the contract: "undo" on a row
// action, a bulk action and a form; inside it by, check, no_undo, compensation and bin; a form's resave and create
// beside its edit's keys, flattened. A declaration of nothing writes nothing.
func TestTheActionUndoDeclarationsRoundTripAsPluginJSONWritesThem(t *testing.T) {
	for _, c := range []struct {
		name string
		v    any
		want string
	}{
		{"an inverse with a check", AbilityUndo{By: "set_price", Check: "product_version"},
			`{"by":"set_price","check":"product_version"}`},
		{"no way back, with a compensation", NoUndo(UndoReasonSent, "mail_correction"),
			`{"no_undo":"sent","compensation":"mail_correction"}`},
		{"the bin", AbilityUndo{Bin: true}, `{"bin":true}`},
		{"nothing", AbilityUndo{}, `{}`},
		{"a row action with a way back", RowAction{Key: "k", Label: "l", Undo: AbilityUndo{Bin: true}},
			`{"key":"k","label":"l","undo":{"bin":true}}`},
		{"a row action with none", RowAction{Key: "k", Label: "l"}, `{"key":"k","label":"l"}`},
		{"a bulk action with a way back", BulkAction{Key: "k", Label: "l", Undo: UndoBy("restore_prices")},
			`{"key":"k","label":"l","undo":{"by":"restore_prices"}}`},
		{"a bulk action with none", BulkAction{Key: "k", Label: "l"}, `{"key":"k","label":"l"}`},
		{"a form re-saved, its new row removed", PageForm{Edit: true, Create: true,
			Undo: FormUndo{Resave: true, Create: UndoBy("delete_product")}},
			`{"create":true,"edit":true,"fields":null,"undo":{"resave":true,"create":{"by":"delete_product"}}}`},
		{"a form whose edit has an inverse, flattened", PageForm{Edit: true,
			Undo: FormUndo{AbilityUndo: AbilityUndo{By: "set_price", Check: "product_version"}}},
			`{"edit":true,"fields":null,"undo":{"by":"set_price","check":"product_version"}}`},
		{"a form with no way back at all", PageForm{Edit: true}, `{"edit":true,"fields":null}`},
		{"a form's new row with none", FormUndo{Create: NoUndo(UndoReasonInPlugin, "")},
			`{"create":{"no_undo":"in_plugin"}}`},
	} {
		got, err := json.Marshal(c.v)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if string(got) != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
		// And back: what plugin.json says is what Serve and Core read.
		back := reflect.New(reflect.TypeOf(c.v))
		if err := json.Unmarshal(got, back.Interface()); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(back.Elem().Interface(), c.v) {
			t.Errorf("%s: read back as %+v, wrote %+v", c.name, back.Elem().Interface(), c.v)
		}
	}
	// A whole page, as plugin.json declares it, reads back declaration for declaration.
	raw, err := json.Marshal(undoPages())
	if err != nil {
		t.Fatal(err)
	}
	var back []AdminPage
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(declaredAdminWayBacks(back), declaredAdminWayBacks(undoPages())) {
		t.Errorf("the pages' ways back did not survive plugin.json:\n%s", raw)
	}
}

// THE WAY BACK FROM ONE CALL, as each admin answer carries it: `undo`, a WayBack, and nothing when there is none.
func TestTheActionAnswersCarryTheirWayBack(t *testing.T) {
	wb := &WayBack{Args: map[string]any{"run": "r1"}, Target: UndoTarget{Kind: "price_run", ID: "r1"}, Version: "v2"}
	const want = `"undo":{"args":{"run":"r1"},"target":{"kind":"price_run","id":"r1"},"version":"v2"}`
	for name, c := range map[string]struct{ with, without any }{
		"row":  {AdminActionResult{Message: "Done", Undo: wb}, AdminActionResult{Message: "Done"}},
		"bulk": {AdminBulkActionResult{Run: "r1", Undo: wb}, AdminBulkActionResult{Run: "r1"}},
		"form": {AdminFormResult{ID: "p1", Undo: wb}, AdminFormResult{ID: "p1"}},
	} {
		got, _ := json.Marshal(c.with)
		if !strings.Contains(string(got), want) {
			t.Errorf("%s: %s", name, got)
		}
		back := reflect.New(reflect.TypeOf(c.with))
		if err := json.Unmarshal(got, back.Interface()); err != nil {
			t.Fatal(err)
		}
		undo := back.Elem().FieldByName("Undo").Interface().(*WayBack)
		if undo == nil || undo.Target != wb.Target || undo.Version != "v2" || undo.Args.(map[string]any)["run"] != "r1" {
			t.Errorf("%s: read back %+v", name, undo)
		}
		if got, _ := json.Marshal(c.without); strings.Contains(string(got), "undo") {
			t.Errorf("%s: an answer with no way back wrote one: %s", name, got)
		}
	}
	// In the bin's mode the way back is the entry alone.
	bin, _ := json.Marshal(AdminActionResult{Undo: &WayBack{Target: UndoTarget{Kind: "product", ID: "p1"}}})
	if string(bin) != `{"undo":{"args":null,"target":{"kind":"product","id":"p1"}}}` {
		t.Errorf("a binned press's answer: %s", bin)
	}
}

// adminServer is a pluginServer wired with undoPages, whose HandleHook answers whatever answer holds.
func adminServer(t *testing.T, res InitResult) (*recordingHandler, func(hook, payload string, answer any) map[string]json.RawMessage) {
	t.Helper()
	h := &recordingHandler{}
	s := &pluginServer{handler: h}
	if _, err := s.wire(res); err != nil {
		t.Fatal(err)
	}
	return h, func(hook, payload string, answer any) map[string]json.RawMessage {
		t.Helper()
		h.answer, _ = json.Marshal(answer)
		resp, err := s.HandleHook(context.Background(), &contract.HookRequest{Hook: hook, Payload: []byte(payload),
			CallerKind: CallerKindAI})
		if err != nil {
			t.Fatalf("%s: a call whose change applied answered an error: %v", hook, err)
		}
		var out map[string]json.RawMessage
		if err := json.Unmarshal(resp.GetPayload(), &out); err != nil {
			t.Fatalf("%s: %v", hook, err)
		}
		return out
	}
}

// Serve holds a row press's way back to its button's declaration: kept when it fits, taken off — and the press's own
// answer left as it was — when the declaration does not call for one, or when it breaks it.
func TestServeHoldsARowPresssWayBackToItsDeclaration(t *testing.T) {
	_, call := adminServer(t, InitResult{Abilities: undoActionAbilities(), AdminPages: undoPages()})
	press := func(action string) string { return `{"page":"products","action":"` + action + `","id":"p1"}` }
	target := UndoTarget{Kind: "product", ID: "p1"}
	checked := func(wb WayBack) AdminActionResult { return AdminActionResult{Message: "Repriced", Undo: &wb} }

	// Kept: an inverse's arguments its schema accepts, the target, the version its check compares.
	good := call(AdminActionHook, press("reprice"), checked(WayBack{Args: map[string]any{"id": "p1"}, Target: target,
		Version: "v7"}))
	if !strings.Contains(string(good["undo"]), `"version":"v7"`) || string(good["message"]) != `"Repriced"` {
		t.Errorf("a sound way back did not reach Core: %v", good)
	}
	// Kept: a binned row's entry, alone.
	if out := call(AdminActionHook, press("delete"), AdminActionResult{Undo: &WayBack{Target: target}}); out["undo"] == nil {
		t.Errorf("a sound bin way back was taken off: %v", out)
	}
	if out := call(AdminActionHook, press("delete"), AdminActionResult{Undo: &WayBack{Args: map[string]any{},
		Target: target}}); out["undo"] == nil {
		t.Errorf("a bin way back with empty args was taken off: %v", out)
	}
	// No way back in the answer: nothing to hold.
	if out := call(AdminActionHook, press("reprice"), AdminActionResult{Message: "Repriced"}); out["undo"] != nil {
		t.Errorf("an undo appeared: %v", out)
	}

	long := func(n int) string { return strings.Repeat("x", n) }
	for why, c := range map[string]struct {
		action string
		wb     WayBack
	}{
		"args the inverse's schema refuses": {"reprice", WayBack{Args: map[string]any{"id": 7}, Target: target, Version: "v1"}},
		"args that are not an object":       {"reprice", WayBack{Args: []string{"p1"}, Target: target, Version: "v1"}},
		"args past Core's bound": {"reprice", WayBack{Args: map[string]any{"id": "p1", "note": long(MaxWayBackArgsBytes)},
			Target: target, Version: "v1"}},
		"no target":                           {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Version: "v1"}},
		"a target with no id":                 {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: "product"}, Version: "v1"}},
		"a kind past Core's bound":            {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: long(MaxUndoKindBytes + 1), ID: "p1"}, Version: "v1"}},
		"an id past Core's bound":             {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: "product", ID: long(MaxUndoIDBytes + 1)}, Version: "v1"}},
		"a version past Core's":               {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Target: target, Version: long(MaxUndoVersionBytes + 1)}},
		"a control character":                 {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: "product", ID: "p\n1"}, Version: "v1"}},
		"a checked press, no version":         {"reprice", WayBack{Args: map[string]any{"id": "p1"}, Target: target}},
		"a version with no check":             {"capture", WayBack{Args: map[string]any{"id": "p1"}, Target: target, Version: "v1"}},
		"a bin entry with args":               {"delete", WayBack{Args: map[string]any{"id": "p1"}, Target: target}},
		"a bin entry with a version":          {"delete", WayBack{Target: target, Version: "v1"}},
		"a bin entry Core.Trash would refuse": {"delete", WayBack{Target: UndoTarget{Kind: "Product", ID: "p1"}}},
		"a bin entry with no id":              {"delete", WayBack{Target: UndoTarget{Kind: "product"}}},
		// A declaration that calls for no way back carries none.
		"a press declared with no way back":   {"mail", WayBack{Args: map[string]any{"id": "p1"}, Target: target}},
		"a press that declares nothing":       {"plain", WayBack{Args: map[string]any{"id": "p1"}, Target: target}},
		"a button this page does not declare": {"refund", WayBack{Args: map[string]any{"id": "p1"}, Target: target}},
	} {
		out := call(AdminActionHook, press(c.action), AdminActionResult{Message: "Done", Undo: &c.wb})
		if out["undo"] != nil || string(out["message"]) != `"Done"` {
			t.Errorf("%s: kept, or the answer was changed: %v", why, out)
		}
	}
	// Within the bounds exactly is kept.
	edge := WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: long(MaxUndoKindBytes), ID: long(MaxUndoIDBytes)},
		Version: long(MaxUndoVersionBytes)}
	if out := call(AdminActionHook, press("reprice"), checked(edge)); out["undo"] == nil {
		t.Errorf("a way back at Core's bounds was taken off")
	}
}

// A plugin that declares its pages to nobody — no AdminPages at Init — has nothing for an answer's way back to fit:
// every one is taken off, so Core never reads a way back Serve could not hold.
func TestAnAnswersWayBackIsTakenOffWhenInitDeclaredNoPages(t *testing.T) {
	_, call := adminServer(t, InitResult{Abilities: undoActionAbilities()})
	out := call(AdminActionHook, `{"page":"products","action":"reprice","id":"p1"}`, AdminActionResult{Message: "Done",
		Undo: &WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: "product", ID: "p1"}, Version: "v1"}})
	if out["undo"] != nil || string(out["message"]) != `"Done"` {
		t.Errorf("kept with no declaration: %v", out)
	}
}

// A bulk batch's way back: the run's, by its run id, held to the bulk action's declaration.
func TestServeHoldsABulkRunsWayBackToItsDeclaration(t *testing.T) {
	_, call := adminServer(t, InitResult{Abilities: undoActionAbilities(), AdminPages: undoPages()})
	batch := func(action string) string {
		return `{"page":"products","action":"` + action + `","ids":["p1","p2"],"run":"r1","batch":2,"total":90}`
	}
	run := UndoTarget{Kind: "price_run", ID: "r1"}
	good := call(AdminBulkActionHook, batch("reprice"), AdminBulkActionResult{Run: "r1",
		Undo: &WayBack{Args: map[string]any{"run": "r1"}, Target: run}})
	if good["undo"] == nil || string(good["run"]) != `"r1"` {
		t.Errorf("a sound run way back did not reach Core: %v", good)
	}
	for why, c := range map[string]struct {
		action string
		wb     WayBack
	}{
		"args the inverse's schema refuses": {"reprice", WayBack{Args: map[string]any{"ids": []string{"p1"}}, Target: run}},
		"no target":                         {"reprice", WayBack{Args: map[string]any{"run": "r1"}}},
		"a version with no check":           {"reprice", WayBack{Args: map[string]any{"run": "r1"}, Target: run, Version: "v1"}},
		"a run that declares nothing":       {"tag", WayBack{Args: map[string]any{"run": "r1"}, Target: run}},
	} {
		out := call(AdminBulkActionHook, batch(c.action), AdminBulkActionResult{Run: "r1", Undo: &c.wb})
		if out["undo"] != nil || string(out["run"]) != `"r1"` {
			t.Errorf("%s: kept, or the answer was changed: %v", why, out)
		}
	}
}

// A form save's way back: a new row's by Create, an edit's by the form's own inverse, never a Resave form's (Core keeps
// the previous values itself), never a load's, never a save's that saved nothing.
func TestServeHoldsAFormSavesWayBackToItsDeclaration(t *testing.T) {
	_, call := adminServer(t, InitResult{Abilities: undoActionAbilities(), AdminPages: undoPages()})
	created := &WayBack{Args: map[string]any{"id": "p9"}, Target: UndoTarget{Kind: "product", ID: "p9"}}
	edited := &WayBack{Args: map[string]any{"id": "n1"}, Target: UndoTarget{Kind: "note", ID: "n1"}, Version: "v3"}

	if out := call(AdminFormSaveHook, `{"page":"products","values":{"name":"Mug"}}`,
		AdminFormResult{ID: "p9", Undo: created}); out["undo"] == nil || string(out["id"]) != `"p9"` {
		t.Errorf("a new row's sound way back did not reach Core: %v", out)
	}
	if out := call(AdminFormSaveHook, `{"page":"notes","id":"n1","values":{"name":"x"},"version":"v2"}`,
		AdminFormResult{ID: "n1", Version: "v3", Undo: edited}); out["undo"] == nil {
		t.Errorf("an edit's sound way back did not reach Core: %v", out)
	}
	for why, c := range map[string]struct {
		hook, payload string
		res           AdminFormResult
	}{
		"an edit of a Resave form": {AdminFormSaveHook, `{"page":"products","id":"p1","values":{"name":"x"}}`,
			AdminFormResult{ID: "p1", Undo: &WayBack{Args: map[string]any{"id": "p1"}, Target: UndoTarget{Kind: "product", ID: "p1"}}}},
		"a new row whose way back is none": {AdminFormSaveHook, `{"page":"notes","values":{"name":"x"}}`,
			AdminFormResult{ID: "n2", Undo: created}},
		"an edit's way back with no version for its check": {AdminFormSaveHook, `{"page":"notes","id":"n1"}`,
			AdminFormResult{ID: "n1", Undo: &WayBack{Args: map[string]any{"id": "n1"}, Target: UndoTarget{Kind: "note", ID: "n1"}}}},
		"a save that answered errors": {AdminFormSaveHook, `{"page":"products","values":{}}`,
			AdminFormResult{Errors: []FormError{{Field: "name", Message: "Required"}}, Undo: created}},
		"a save that answered a conflict": {AdminFormSaveHook, `{"page":"notes","id":"n1","version":"v1"}`,
			AdminFormResult{Conflict: &FormConflict{Version: "v2"}, Undo: edited}},
		"a load": {AdminFormLoadHook, `{"page":"products","id":"p1"}`, AdminFormResult{ID: "p1", Undo: created}},
		"a form this plugin does not declare": {AdminFormSaveHook, `{"page":"orders","values":{}}`,
			AdminFormResult{ID: "o1", Undo: created}},
	} {
		out := call(c.hook, c.payload, c.res)
		if out["undo"] != nil {
			t.Errorf("%s: kept: %v", why, out)
		}
		if c.res.ID != "" && string(out["id"]) != `"`+c.res.ID+`"` {
			t.Errorf("%s: the answer was changed: %v", why, out)
		}
	}
}

// A hook that is not an admin page's, and an ability with no declared inverse and no bin, keep an `undo` field of their
// own: it is the plugin's business.
func TestServeLeavesOtherHooksUndoAlone(t *testing.T) {
	h, call := adminServer(t, InitResult{Abilities: undoActionAbilities(), AdminPages: undoPages()})
	// No Run anywhere in undoActionAbilities: each ability call reaches HandleHook, the path an admin answer takes too.
	for _, ability := range []string{"delete_product", "mail_customers"} { // nothing declared; NoUndo declared
		before := len(h.seen)
		if out := call(AbilityHook(ability), `{"id":"p1"}`, map[string]any{"undo": "mine"}); string(out["undo"]) != `"mine"` {
			t.Errorf("ability %s's own field was rewritten: %v", ability, out)
		}
		if len(h.seen) != before+1 || h.seen[before] != AbilityHook(ability) {
			t.Errorf("ability %s did not reach HandleHook: %v", ability, h.seen)
		}
	}
	if out := call("schedule:nightly", `{}`, map[string]any{"undo": "mine"}); string(out["undo"]) != `"mine"` {
		t.Errorf("a schedule's own field was rewritten: %v", out)
	}
	if out := call(AdminReportHook, `{"page":"sales"}`, map[string]any{"undo": "mine"}); string(out["undo"]) != `"mine"` {
		t.Errorf("a report's own field was rewritten: %v", out)
	}
}

// An ability declared with Bin carries its entry alone, held as a row press's is.
func TestAnAbilitysBinWayBackIsHeld(t *testing.T) {
	_, call := adminServer(t, InitResult{Abilities: undoActionAbilities()})
	hook, payload := AbilityHook("bin_product"), `{"kind":"product","id":"p1"}`
	if out := call(hook, payload, map[string]any{"undo": WayBack{Target: UndoTarget{Kind: "product", ID: "p1"}}}); out["undo"] == nil {
		t.Errorf("a sound bin way back was taken off: %v", out)
	}
	if out := call(hook, payload, map[string]any{"undo": WayBack{Args: map[string]any{"id": "p1"},
		Target: UndoTarget{Kind: "product", ID: "p1"}}}); out["undo"] != nil {
		t.Errorf("a bin way back with args was kept: %v", out)
	}
}

// What changes something and declares no way back is warned about, never refused; what changes nothing, what only a
// person does, and what declares there is none are not.
func TestUndoWarningsNameWhatDeclaresNoWayBack(t *testing.T) {
	pages := undoPages()
	pages = append(pages, AdminPage{Key: "drafts", Form: &PageForm{Create: true, Edit: true}})
	got := UndoWarnings(undoActionAbilities(), pages)
	want := []string{
		`ability "delete_product" changes something and declares no Undo`,
		`ability "refund" changes something and declares no Undo`,
		`ability "mail_correction" changes something and declares no Undo`,
		`ability "import_rows" changes something and declares no Undo`,
		`ability "draft_note" changes something and declares no Undo`,
		`ability "send_offer" changes something and declares no Undo`,
		`ability "buy_credit" changes something and declares no Undo`,
		`ability "restore_prices" changes something and declares no Undo`,
		`row action "plain" of page "products" changes something and declares no Undo`,
		`bulk action "tag" of page "products" changes rows and declares no Undo`,
		`the form of page "drafts" edits rows and declares no way back for an edit (undo.resave or undo.by)`,
		`the form of page "drafts" creates rows and declares no way back for a new row (undo.create)`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("UndoWarnings:\n got %q\nwant %q", got, want)
	}
	if w := UndoWarnings(nil, nil); len(w) != 0 {
		t.Errorf("nothing declared, warned %q", w)
	}
	// A warning never stops Init.
	s := &pluginServer{handler: &recordingHandler{}}
	if _, err := s.wire(InitResult{Abilities: undoActionAbilities(), AdminPages: pages}); err != nil {
		t.Errorf("a warning stopped Init: %v", err)
	}
}

// Init holds every row button of InitResult.AdminPages to RowAction.Validate — Core's validateRowActionEffect — naming
// the page, so its author meets the refusal (the review of #103, round 1). Core refuses these on a list or report page;
// the SDK refuses them on every page, since a button elsewhere is never pressed.
func TestInitRefusesARowButtonCoreWouldRefuse(t *testing.T) {
	for why, a := range map[string]RowAction{
		"an unknown effect":  {Key: "act", Effect: "refundd"},
		"none beside asking": {Key: "act", Effect: EffectNone, AlwaysAsk: true},
		"a credential":       {Key: "act", Effect: EffectCredential},
		"who may sign in":    {Key: "act", Effect: EffectSignIn},
		"a secret on a card": {Key: "act", Effect: EffectSecretOnCard},
		"a panel card":       {Key: "act", Effect: EffectPanelCard},
	} {
		s := &pluginServer{handler: &recordingHandler{}}
		_, err := s.wire(InitResult{Abilities: undoActionAbilities(),
			AdminPages: []AdminPage{{Key: "orders", Actions: []RowAction{{Key: "fine"}, a}}}})
		if err == nil || !strings.Contains(err.Error(), `admin page "orders"`) || !strings.Contains(err.Error(), `"act"`) {
			t.Errorf("%s: Init answered %v", why, err)
		}
	}
	// Checked before the ways back, so a button's own effect is the refusal an author reads first.
	s := &pluginServer{handler: &recordingHandler{}}
	_, err := s.wire(InitResult{Abilities: undoActionAbilities(), AdminPages: []AdminPage{{Key: "orders",
		Actions: []RowAction{{Key: "act", Effect: EffectCredential, Undo: UndoBy("nowhere")}}}}})
	if err == nil || !strings.Contains(err.Error(), "names a value a person types") {
		t.Errorf("a credential button with a broken way back: %v", err)
	}
	// Every button undoPages declares — none, money, outbound mail, bulk, delete_permanent, nothing — passes.
	if _, err := (&pluginServer{handler: &recordingHandler{}}).wire(InitResult{Abilities: undoActionAbilities(),
		AdminPages: undoPages()}); err != nil {
		t.Errorf("sound buttons refused: %v", err)
	}
}
