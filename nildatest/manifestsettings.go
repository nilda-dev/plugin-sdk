package nildatest

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// ManifestSettings puts into a test Core what Core itself would hand the plugin at Init, for the settings pages
// plugin.json declares and the values an owner saved on them:
//
//	func TestTheOwnerSwitchesItOn(t *testing.T) {
//		core, _ := nildatest.New("my-gateway")
//		nildatest.ManifestSettings(t, core, "plugin.json", map[string]any{"keep_methods": true})
//		…
//	}
//
// Every field the owner did not save arrives as Core sends it: a switch or a text field as its declared default, else
// false or ""; a number only when it has a default; a secret not at all.
//
// It fails the test for a value Core never sends: a key no settings page declares, or a value of another type than its
// field's. SetSettings takes any value for any key, so a test that sets a switch to the word "true" passes there against
// a plugin that never sees the real one switched on.
func ManifestSettings(t testing.TB, core *nilda.Core, manifestPath string, saved map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s: %v", manifestPath, err)
	}
	var man struct {
		AdminPages []struct {
			Kind   string               `json:"kind"`
			Fields []nilda.SettingField `json:"fields"`
		} `json:"admin_pages"`
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	values, declared := map[string]any{}, []string{}
	for _, p := range man.AdminPages {
		if p.Kind != nilda.AdminPageSettings {
			continue
		}
		for _, f := range p.Fields {
			if f.Type == nilda.SettingMessage || slices.Contains(declared, f.Key) {
				continue
			}
			declared = append(declared, f.Key)
			v, given := saved[f.Key]
			if !given {
				if v := unsavedSetting(f); v != nil {
					values[f.Key] = v
				}
				continue
			}
			sent, want := sentSetting(f.Type, v)
			if want != "" {
				t.Fatalf("%s: the setting %q is a %s field, so Core sends %s; the test saved a %T", manifestPath, f.Key,
					f.Type, want, v)
			}
			values[f.Key] = sent
		}
	}
	for _, k := range slices.Sorted(maps.Keys(saved)) {
		if !slices.Contains(declared, k) {
			t.Fatalf("%s: no settings page declares the setting %q (it declares %s)", manifestPath, k,
				strings.Join(declared, ", "))
		}
	}
	SetSettings(core, values)
}

// unsavedSetting is what Core sends for a field the owner did not save, or nil when it sends nothing.
func unsavedSetting(f nilda.SettingField) any {
	if f.Secret {
		return nil
	}
	switch f.Type {
	case nilda.SettingBoolean:
		on, _ := f.Default.(bool)
		return on
	case nilda.SettingNumber:
		if n, ok := f.Default.(float64); ok {
			return n
		}
		return nil
	default:
		s, _ := f.Default.(string)
		return s
	}
}

// sentSetting is a saved value as Core sends it for a field of this type, or what Core sends when v is not that.
func sentSetting(fieldType string, v any) (sent any, want string) {
	switch fieldType {
	case nilda.SettingBoolean:
		if _, ok := v.(bool); !ok {
			return nil, "true or false"
		}
	case nilda.SettingNumber:
		if n, ok := v.(int); ok {
			return float64(n), "" // written as an int in a test, a JSON number on the wire
		}
		if _, ok := v.(float64); !ok {
			return nil, "a number"
		}
	default:
		if _, ok := v.(string); !ok {
			return nil, "text"
		}
	}
	return v, ""
}
