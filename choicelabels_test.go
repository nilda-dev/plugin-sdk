package nilda_test

import (
	"encoding/json"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// The value is what is saved; the label is beside it in the manifest, and never in its place.
func TestAChoiceKeepsItsValueAndCarriesItsLabel(t *testing.T) {
	labels := map[string]string{"not_willing": "Not willing"}
	form := nilda.PageForm{Fields: []nilda.FormField{{Key: "adr", Label: "ADR", Type: nilda.SettingSelect,
		Choices: []string{"willing", "not_willing"}, ChoiceLabels: labels}}}
	for what, v := range map[string]any{
		"a setting": nilda.SettingField{Key: "adr", Label: "ADR", Type: nilda.SettingSelect,
			Choices: []string{"willing", "not_willing"}, ChoiceLabels: labels},
		"a form":        form,
		"a bulk action": nilda.BulkAction{Key: "go", Label: "Go", Fields: form.Fields},
	} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		for _, want := range []string{`"choices":["willing","not_willing"]`, `"choice_labels":{"not_willing":"Not willing"}`} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s: no %s in %s", what, want, raw)
			}
		}
	}
	plain, err := json.Marshal(nilda.SettingField{Key: "k", Type: nilda.SettingSelect, Choices: []string{"a"}})
	if err != nil || strings.Contains(string(plain), "choice_labels") {
		t.Errorf("a field without labels says nothing of them: %s %v", plain, err)
	}
}

// Two choices may swap each other's words: each still reads its own.
func TestChoicesMaySwapWords(t *testing.T) {
	if _, err := json.Marshal(nilda.SettingField{Key: "k", Type: nilda.SettingSelect, Choices: []string{"a", "b"},
		ChoiceLabels: map[string]string{"a": "b", "b": "a"}}); err != nil {
		t.Error(err)
	}
}

// A label Core would refuse does not reach a plugin.json: of a value that is no choice, empty, too long, hidden, or one
// reading for two choices — on a setting, a form's field, a repeater's and a bulk action's.
func TestALabelCoreWouldRefuseIsRefused(t *testing.T) {
	for what, tc := range map[string]struct {
		labels map[string]string
		says   string
	}{
		"no such choice":  {map[string]string{"c": "C"}, "not one of its choices"},
		"empty":           {map[string]string{"a": " "}, "empty label"},
		"too long":        {map[string]string{"a": strings.Repeat("x", nilda.MaxManifestLabelLen+1)}, "characters"},
		"hidden":          {map[string]string{"a": "A\u202e"}, "invisible"},
		"one for two":     {map[string]string{"a": "Same", "b": " Same"}, "would both read"},
		"another's value": {map[string]string{"a": "b"}, "would both read"},
	} {
		field := nilda.FormField{Key: "k", Label: "K", Type: nilda.SettingSelect, Choices: []string{"a", "b"}, ChoiceLabels: tc.labels}
		for where, v := range map[string]any{
			"setting": nilda.SettingField{Key: "k", Type: nilda.SettingSelect, Choices: field.Choices, ChoiceLabels: tc.labels},
			"form":    nilda.PageForm{Fields: []nilda.FormField{field}},
			"repeater": nilda.PageForm{Fields: []nilda.FormField{{Key: "r", Label: "R", Type: nilda.FormRepeater,
				Fields: []nilda.FormField{field}}}},
			"bulk action": nilda.BulkAction{Key: "go", Fields: []nilda.FormField{field}},
		} {
			if _, err := json.Marshal(v); err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("%s, %s: %v, want %q", what, where, err, tc.says)
			}
		}
		// A load's answer is not refused over a label: Core leaves the label out and draws the form.
		if _, err := json.Marshal(nilda.AdminFormResult{Fields: []nilda.FormField{field}}); err != nil {
			t.Errorf("%s: a load was refused: %v", what, err)
		}
	}
}
