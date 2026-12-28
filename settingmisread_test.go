package nilda

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"testing"
)

// A switch read as text was off for ever in two payment plugins (2026-12-28): Setting answers "" for true, and nothing said so.
func TestASettingReadAsTextAloneIsNamedOnceInitIsDone(t *testing.T) {
	var buf bytes.Buffer
	c := &Core{logger: newLogger(&buf, "gw"), reads: &settingReads{}}
	SetSettingsForTest(c, map[string]any{"keep_methods": true, "off": false, "minutes": float64(4711), "mode": "live",
		"helper_switch": true, "helper_number": float64(4711), "unread": true})
	for range 3 {
		for _, k := range []string{"keep_methods", "off", "minutes", "helper_switch", "helper_number"} {
			if v := c.Setting(k); v != "" {
				t.Fatalf("Setting(%q) = %q; it answers text alone", k, v)
			}
		}
	}
	// One helper for fields of every type asks Setting first, then the right reader (plugin-commerce's screenValue).
	if !c.SettingBool("helper_switch") || c.SettingNumber("helper_number") != 4711 ||
		c.Setting("mode") != "live" || c.Setting("never_declared") != "" {
		t.Fatal("the readers answer as before")
	}
	if buf.Len() != 0 {
		t.Fatalf("said before Init was done: %s", buf.String())
	}
	c.warnMisreadSettings()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines; want one for each key read as text alone:\n%s", len(lines), buf.String())
	}
	for i, want := range [][]string{{"keep_methods", "SettingBool"}, {"minutes", "SettingNumber"}, {"off", "SettingBool"}} {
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

// Serve is what says it: a plugin's author calls nothing. Read from the source, because Init dials a Core.
func TestServeNamesTheMisreadSettingsAfterInit(t *testing.T) {
	src, err := os.ReadFile("serve.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "res, err := s.handler.Init(ctx, core)\n\tcore.warnMisreadSettings()\n") {
		t.Error("Serve no longer names the settings misread at Init")
	}
	if !strings.Contains(string(src), "reads:           &settingReads{},") {
		t.Error("Serve no longer notes how the settings are read, so it names none")
	}
}

func TestSettingsMayBeReadFromManyCallsAtOnce(t *testing.T) {
	c := &Core{reads: &settingReads{}}
	SetSettingsForTest(c, map[string]any{"keep_methods": true})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { _, _ = c.Setting("keep_methods"), c.SettingBool("keep_methods") })
	}
	wg.Wait()
	var none *Core
	if none.Setting("keep_methods") != "" || none.SettingBool("keep_methods") {
		t.Error("a nil Core stays safe")
	}
}

// Only Serve's Core notes its reads, and only while Init runs: a test's Core is freed like any other value, and a read
// costs a running plugin next to nothing.
func TestOnlyInitsReadsAreNoted(t *testing.T) {
	plain := &Core{}
	SetSettingsForTest(plain, map[string]any{"keep_methods": true})
	if n := testing.AllocsPerRun(100, func() { _, _ = plain.Setting("keep_methods"), plain.SettingBool("keep_methods") }); n != 0 {
		t.Errorf("a read of a test's Core allocates %v times", n)
	}
	plain.warnMisreadSettings() // no notes: nothing to say, and no panic
	var buf bytes.Buffer
	c := &Core{logger: newLogger(&buf, "gw"), reads: &settingReads{}}
	SetSettingsForTest(c, map[string]any{"keep_methods": true})
	c.warnMisreadSettings()
	_ = c.Setting("keep_methods")
	if _, noted := c.reads.asText.Load("keep_methods"); noted || buf.Len() != 0 {
		t.Errorf("a read after Init was noted (%v) or named: %s", noted, buf.String())
	}
}
