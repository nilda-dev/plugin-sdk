package nilda

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nilda-dev/plugin-sdk/contract"
)

// A BUTTON, A FORM OR A SETTING CAN ALWAYS ASK (v0.41.0). An ability that moves money or lets data out asks the person
// before every call (v0.40.0, AlwaysAsk); the same act reached through an admin screen — a row's Refund button, the
// form that issues a gift card, the setting that says where order alerts go — asks too, whatever a connector was
// granted, so the screen is not a second door around the question.
func TestAdminButtonsFormsAndSettingsCanAlwaysAsk(t *testing.T) {
	page := AdminPage{Key: "orders", Label: "Orders", Kind: "list",
		Actions: []RowAction{{Key: "refund", Label: "Refund", AlwaysAsk: true}, {Key: "note", Label: "Note"}},
		Form:    &PageForm{Create: true, AlwaysAsk: true, Fields: []FormField{{Key: "amount", Label: "Amount"}}},
		Fields:  []SettingField{{Key: "alert_email", Label: "Alerts to", Type: SettingText, AlwaysAsk: true}}}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Count(s, `"always_ask":true`) != 3 {
		t.Fatalf("the manifest says always_ask %d times, want 3 (button, form, setting): %s", strings.Count(s, `"always_ask":true`), s)
	}
	var back AdminPage
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !back.Actions[0].AlwaysAsk || back.Actions[1].AlwaysAsk || !back.Form.AlwaysAsk || !back.Fields[0].AlwaysAsk {
		t.Errorf("read back: %+v", back)
	}
}

// A row button's effect says the question in both words. Core asks before every press of a button whose effect is not
// "none" (RowActionSpec.effect); a Core from before a button had an effect reads always_ask alone. So the SDK writes it
// beside every such effect, as it does for a setting's and an ability's, and changes nothing else: a button that
// declares "none", or nothing, is written as it was, and the author's own value is not touched.
func TestARowButtonsEffectWritesAlwaysAsk(t *testing.T) {
	type written struct {
		AlwaysAsk *bool  `json:"always_ask"`
		Effect    string `json:"effect"`
	}
	read := func(what string, v any) (w written) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		return w
	}
	asked := 0
	for _, e := range Effects() {
		a := RowAction{Key: "k", Label: "l", Effect: e}
		if a.Validate() != nil {
			continue // not a button's
		}
		w := read(string(e), a)
		if w.Effect != string(e) || a.AlwaysAsk {
			t.Errorf("%s: written as %+v, the value now %+v", e, w, a)
		}
		if want := e != EffectNone; (w.AlwaysAsk != nil && *w.AlwaysAsk) != want {
			t.Errorf("effect %q: always_ask written %v, want %v", e, w.AlwaysAsk != nil, want)
		} else if want {
			asked++
		}
	}
	if asked < 5 {
		t.Fatalf("only %d effects ask", asked)
	}
	if w := read("nothing declared", RowAction{Key: "k", Label: "l"}); w.AlwaysAsk != nil {
		t.Error("a button that declares nothing is written as if it did")
	}
	if w := read("the author's own", RowAction{Key: "k", Label: "l", AlwaysAsk: true}); w.AlwaysAsk == nil || !*w.AlwaysAsk {
		t.Error("the author's AlwaysAsk is lost")
	}
	// Inside a page too, by pointer or value, and read back it is a button the SDK accepts.
	raw, err := json.Marshal(&AdminPage{Key: "orders", Label: "Orders", Kind: "list", Actions: []RowAction{{Key: "refund", Label: "Refund", Effect: EffectMoney}}})
	if err != nil {
		t.Fatal(err)
	}
	var back AdminPage
	if err := json.Unmarshal(raw, &back); err != nil || !back.Actions[0].AlwaysAsk || back.Actions[0].Validate() != nil {
		t.Errorf("a page's button: %s %v", raw, err)
	}
}

// Core says when a hook call was asked for by the assistant rather than by a person's own press, so a plugin can hold
// the assistant to its own limits on every door.
func TestCallOfSaysTheAssistantAsked(t *testing.T) {
	ctx := withCall(context.Background(), &contract.HookRequest{Hook: "admin.action", ViaAssistant: true})
	if !CallOf(ctx).ViaAssistant {
		t.Fatal("a call the assistant asked for does not say so")
	}
	if CallOf(withCall(context.Background(), &contract.HookRequest{Hook: "admin.action", RequestId: "r1"})).ViaAssistant {
		t.Fatal("a person's own press says the assistant asked")
	}
}
