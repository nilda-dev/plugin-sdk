package nilda

import (
	"encoding/json"
	"testing"
)

// A manifest type with its own MarshalJSON must write the bytes the SDK's wire encoder writes for the struct without the
// method: encodeWire (SetEscapeHTML(false)) is how the SDK hands JSON to Core, and Core's corpus drift test compares
// plugin.json byte for byte. json.Marshal inside the method escaped < > & as \u003c \u003e \u0026 — even under an encoder
// that does not — so a label such as "Refund <now> & more" changed bytes (the review of #103, round 2).
func TestTheManifestMarshallersWriteTheWireEncodersBytes(t *testing.T) {
	const text = "Refund <now> & more"
	type plainRow RowAction
	type plainSetting SettingField
	type plainField FormField
	type plainForm PageForm
	for _, c := range []struct {
		name        string
		with, plain any
		want        string
	}{
		{"RowAction", RowAction{Key: "refund", Label: text, Confirm: text},
			plainRow(RowAction{Key: "refund", Label: text, Confirm: text}),
			`{"key":"refund","label":"Refund <now> & more","confirm":"Refund <now> & more"}`},
		{"SettingField", SettingField{Key: "note", Label: text, Type: FieldText, Help: text},
			plainSetting(SettingField{Key: "note", Label: text, Type: FieldText, Help: text}),
			`{"key":"note","label":"Refund <now> & more","type":"text","help":"Refund <now> & more"}`},
		{"FormField", FormField{Key: "note", Label: text, Type: FieldText, Placeholder: text},
			plainField(FormField{Key: "note", Label: text, Type: FieldText, Placeholder: text}),
			`{"key":"note","label":"Refund <now> & more","type":"text","placeholder":"Refund <now> & more"}`},
		{"PageForm", PageForm{Edit: true, SaveLabel: text, Confirm: text},
			plainForm(PageForm{Edit: true, SaveLabel: text, Confirm: text}),
			`{"edit":true,"save_label":"Refund <now> & more","confirm":"Refund <now> & more","fields":null}`},
	} {
		got, err := encodeWire(c.with)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		before, err := encodeWire(c.plain)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if string(got) != c.want || string(before) != c.want {
			t.Errorf("%s through encodeWire:\n  with its method: %s\n  without it:      %s\n  want:            %s",
				c.name, got, before, c.want)
		}
		// Standing alone, the method writes the same bytes; only an encoder that escapes HTML escapes them.
		if self, err := json.Marshal(c.with); err != nil || string(self) == c.want {
			t.Errorf("%s through json.Marshal kept < > & unescaped (%s, %v) — this test no longer tells the two apart",
				c.name, self, err)
		}
	}
}
