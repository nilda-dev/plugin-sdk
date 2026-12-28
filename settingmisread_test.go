package nilda

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

// A switch read as text was off for ever in two payment plugins (2026-12-28): Setting answers "" for true, and nothing said so.
func TestSettingSaysWhenItIsAskedForAValueThatIsNotText(t *testing.T) {
	var buf bytes.Buffer
	c := &Core{logger: newLogger(&buf, "gw")}
	SetSettingsForTest(c, map[string]any{"keep_methods": true, "off": false, "minutes": float64(4711), "mode": "live"})
	for range 3 {
		for _, k := range []string{"keep_methods", "off", "minutes"} {
			if v := c.Setting(k); v != "" {
				t.Fatalf("Setting(%q) = %q; it answers text alone", k, v)
			}
		}
		if c.Setting("mode") != "live" || c.Setting("never_declared") != "" {
			t.Fatal("a text setting, or one that is not there, reads as before")
		}
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines; want one for each key that is not text:\n%s", len(lines), buf.String())
	}
	for i, want := range [][]string{{"keep_methods", "SettingBool"}, {"off", "SettingBool"}, {"minutes", "SettingNumber"}} {
		for _, w := range append(want, `"@level":"warn"`) {
			if !strings.Contains(lines[i], w) {
				t.Errorf("line %d does not say %q: %s", i, w, lines[i])
			}
		}
	}
	if strings.Contains(buf.String(), "4711") || strings.Contains(buf.String(), "true") {
		t.Errorf("a value is in the log:\n%s", buf.String())
	}
}

func TestSettingMayBeMisreadFromManyCallsAtOnce(t *testing.T) {
	var buf bytes.Buffer
	c := &Core{logger: newLogger(&buf, "gw")}
	SetSettingsForTest(c, map[string]any{"keep_methods": true})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { _ = c.Setting("keep_methods") })
	}
	wg.Wait()
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Errorf("%d lines; want one", n)
	}
	var none *Core
	if none.Setting("keep_methods") != "" {
		t.Error("a nil Core stays safe")
	}
}
