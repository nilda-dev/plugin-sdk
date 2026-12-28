package nildatest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const settingsManifest = `{"admin_pages": [
  {"key": "settings", "kind": "settings", "fields": [
    {"key": "keep_methods", "type": "boolean", "default": false},
    {"key": "webhook", "type": "boolean", "default": true},
    {"key": "minutes", "type": "number"},
    {"key": "tries", "type": "number", "default": 3},
    {"key": "mode", "type": "select", "choices": ["test", "live"], "default": "test"},
    {"key": "note", "type": "text"},
    {"key": "secret_key", "type": "text", "secret": true}]},
  {"key": "log", "kind": "report", "fields": [{"key": "show", "type": "text"}]}]}`

func writeSettingsManifest(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin.json")
	if err := os.WriteFile(path, []byte(settingsManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestManifestSettingsHandsOverWhatCoreWould(t *testing.T) {
	core, _ := New("gw")
	ManifestSettings(t, core, writeSettingsManifest(t), nil)
	if core.SettingBool("keep_methods") || !core.SettingBool("webhook") || core.Setting("mode") != "test" ||
		core.SettingNumber("tries") != 3 {
		t.Error("the declared defaults did not arrive")
	}
	if core.HasSetting("minutes") || core.HasSetting("secret_key") || core.HasSetting("note") {
		t.Error("a number with no default, a secret nobody typed or an empty text arrived as set")
	}
	ManifestSettings(t, core, writeSettingsManifest(t), map[string]any{"keep_methods": true, "minutes": 45, "mode": "live",
		"secret_key": "sk_test"})
	if !core.SettingBool("keep_methods") || core.SettingNumber("minutes") != 45 || core.Setting("mode") != "live" ||
		core.Setting("secret_key") != "sk_test" || !core.SettingBool("webhook") {
		t.Error("what the owner saved did not arrive beside the defaults")
	}
}

// failsWith runs f and answers what it failed the test with.
type failsWith struct {
	testing.TB
	said string
}

func (f *failsWith) Helper() {}
func (f *failsWith) Fatalf(format string, args ...any) {
	f.said = fmt.Sprintf(format, args...)
	panic(f)
}

func TestManifestSettingsRefusesAValueCoreNeverSends(t *testing.T) {
	path := writeSettingsManifest(t)
	for name, c := range map[string]struct {
		saved map[string]any
		want  string
	}{
		"a switch as a word":        {map[string]any{"keep_methods": "true"}, `"keep_methods" is a boolean field, so Core sends true or false`},
		"a number as a word":        {map[string]any{"minutes": "45"}, "Core sends a number"},
		"a text as a switch":        {map[string]any{"note": true}, "Core sends text"},
		"a key nobody declares":     {map[string]any{"keep_method": true}, `no settings page declares the setting "keep_method"`},
		"a report page's own field": {map[string]any{"show": "all"}, "no settings page declares"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &failsWith{TB: t}
			core, _ := New("gw")
			func() {
				defer func() { _ = recover() }()
				ManifestSettings(f, core, path, c.saved)
			}()
			if !strings.Contains(f.said, c.want) {
				t.Errorf("said %q; want %q", f.said, c.want)
			}
		})
	}
}
