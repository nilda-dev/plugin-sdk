package nildatest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// errT records every failure and stops at a fatal one, so a test can read what CheckWords said.
type errT struct {
	testing.TB
	errs []string
}

func (e *errT) Helper()                   {}
func (e *errT) Name() string              { return "TestWords" }
func (e *errT) Errorf(s string, a ...any) { e.errs = append(e.errs, fmt.Sprintf(s, a...)) }
func (e *errT) Fatalf(s string, a ...any) { e.errs = append(e.errs, fmt.Sprintf(s, a...)); panic(e) }
func (e *errT) Fatal(a ...any)            { e.errs = append(e.errs, fmt.Sprint(a...)); panic(e) }

func checkWords(t *testing.T, c WordsCheck) []string {
	t.Helper()
	e := &errT{TB: t}
	func() {
		defer func() {
			if r := recover(); r != nil && r != e {
				panic(r)
			}
		}()
		CheckWords(e, c)
	}()
	return e.errs
}

// aPlugin writes a small plugin: its Go, its words in two languages, its plugin.json.
func aPlugin(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const goodGo = `package main

func say(locale, ref string) string { return words.T(locale, "order.placed", map[string]any{"ref": ref}) }
func label() string                 { return words.English("admin.orders") }
`

func goodPlugin() map[string]string {
	return map[string]string{
		"main.go":                 goodGo,
		"main_test.go":            "package main\n\nvar _ = \"سفارش\" // a test may hold any script\n",
		"translations/en.json":    `{"order.placed": "Order {ref} is placed.", "admin.orders": "Orders", "mail.receipt.subject": "Your order", "mail.receipt.text": "Order {{ order_ref }}."}`,
		"translations/de.json":    `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen", "mail.receipt.subject": "Ihre Bestellung", "mail.receipt.text": "Bestellung {{ order_ref }}."}`,
		"plugin.json":             "{\n  \"key\": \"shop\",\n  \"email_templates\": [\n    {\n      \"key\": \"receipt\",\n      \"title\": \"Receipt\",\n      \"defaults\": {\n        \"de\": {\n          \"subject\": \"Ihre Bestellung\",\n          \"text\": \"Bestellung {{ order_ref }}.\"\n        },\n        \"en\": {\n          \"subject\": \"Your order\",\n          \"text\": \"Order {{ order_ref }}.\"\n        }\n      }\n    }\n  ],\n  \"translations\": {\n    \"de\": {\n      \"Orders\": \"Bestellungen\"\n    }\n  }\n}\n",
		"_examples/x/main.go":     "package x\n\nvar _ = \"سفارش\"\n", // folders starting with _ are not the plugin's
		"testdata/fixture.go.txt": "",
	}
}

var twoLanguages = []string{"en", "de"}

// A plugin whose words are whole passes; each way of breaking them is named.
func TestCheckWordsHoldsAPluginsWords(t *testing.T) {
	if errs := checkWords(t, WordsCheck{Root: aPlugin(t, goodPlugin()), Languages: twoLanguages}); len(errs) != 0 {
		t.Fatalf("a whole plugin failed: %v", errs)
	}
	for name, c := range map[string]struct {
		change func(map[string]string)
		want   string
	}{
		"1 a key missing in German": {func(f map[string]string) {
			f["translations/de.json"] = `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen", "mail.receipt.subject": "Ihre Bestellung"}`
		}, "lacks 1 key"},
		"1 German that is the English": {func(f map[string]string) {
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "Bestellungen", "Orders", 1)
		}, "is the English"},
		"2 a hole lost": {func(f map[string]string) {
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "Bestellung {ref} ist", "Bestellung ist", 1)
		}, "has the holes"},
		"3 a key Go names that English lacks": {func(f map[string]string) {
			f["main.go"] = goodGo + "func other(l string) string { return words.T(l, \"order.shipped\", nil) }\n"
		}, "not in translations/en.json"},
		"3 a sentence as a key": {func(f map[string]string) {
			f["main.go"] = goodGo + "func other(l string) string { return words.T(l, \"Your order shipped.\", nil) }\n"
		}, "never a sentence"},
		"4 dead words": {func(f map[string]string) {
			f["translations/en.json"] = strings.Replace(f["translations/en.json"], "{", `{"shop.unused": "Unused", `, 1)
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "{", `{"shop.unused": "Unbenutzt", `, 1)
		}, "no Go literal names"},
		"5 a stale translations block": {func(f map[string]string) {
			f["plugin.json"] = strings.Replace(f["plugin.json"], `"Bestellungen"`, `"Aufträge"`, 1)
		}, "translations are not"},
		"5 stale mail defaults": {func(f map[string]string) {
			f["plugin.json"] = strings.Replace(f["plugin.json"], `"Ihre Bestellung"`, `"Ihr Auftrag"`, 1)
		}, "email_templates defaults"},
		"6 a translation hardcoded in Go": {func(f map[string]string) {
			f["main.go"] = goodGo + "var fa = map[string]string{\"order.placed\": \"سفارش ثبت شد\"}\n"
		}, "Arabic-script letters"},
	} {
		files := goodPlugin()
		c.change(files)
		errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages})
		if !strings.Contains(strings.Join(errs, "\n"), c.want) {
			t.Errorf("%s: %v, want a failure saying %q", name, errs, c.want)
		}
	}
	// What a plugin may let pass, said: a brand, a key built at run time, a file with a language's own name.
	files := goodPlugin()
	files["translations/en.json"] = strings.Replace(files["translations/en.json"], "{", `{"shop.brand": "PayPal", "payment.refused.declined": "Declined", `, 1)
	files["translations/de.json"] = strings.Replace(files["translations/de.json"], "{", `{"shop.brand": "PayPal", "payment.refused.declined": "Abgelehnt", `, 1)
	files["main.go"] = goodGo + "func brand(l string) string { return words.T(l, \"shop.brand\", nil) }\n"
	files["languages.go"] = "package main\n\nvar names = []string{\"فارسی\"}\n"
	errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages, SameAsEnglish: []string{"shop.brand"},
		DynamicPrefixes: []string{"payment.refused."}, ScriptAllowed: map[string]string{"languages.go": "a language's own name"}})
	if len(errs) != 0 {
		t.Errorf("what was let pass failed: %v", errs)
	}
}

// NILDA_UPDATE_WORDS=1 writes plugin.json's two blocks from the words, the rest of the file byte for byte.
func TestCheckWordsRewritesPluginJSONOnAsk(t *testing.T) {
	files := goodPlugin()
	files["plugin.json"] = "{\n  \"key\": \"shop\",\n  \"name\": \"Shop\",\n  \"email_templates\": [\n    {\n      \"key\": \"receipt\",\n      \"title\": \"Receipt\",\n      \"defaults\": {\n        \"en\": {\n          \"subject\": \"old\",\n          \"text\": \"old\"\n        }\n      }\n    }\n  ]\n}\n"
	dir := aPlugin(t, files)
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	if errs := checkWords(t, WordsCheck{Root: dir, Languages: twoLanguages}); len(errs) != 0 {
		t.Fatalf("the rewrite failed: %v", errs)
	}
	t.Setenv("NILDA_UPDATE_WORDS", "")
	if errs := checkWords(t, WordsCheck{Root: dir, Languages: twoLanguages}); len(errs) != 0 {
		t.Fatalf("after the rewrite: %v", errs)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if !strings.HasPrefix(string(raw), "{\n  \"key\": \"shop\",\n  \"name\": \"Shop\",\n  \"email_templates\": [") ||
		!strings.Contains(string(raw), "\"Orders\": \"Bestellungen\"") {
		t.Errorf("plugin.json after the rewrite:\n%s", raw)
	}
}
