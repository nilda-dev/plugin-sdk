package nildatest

import (
	"encoding/json"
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
		"6 a rune hardcoded in Go": {func(f map[string]string) {
			f["main.go"] = goodGo + "var sep = 'س'\n"
		}, "Arabic-script letters"},
		"1 a key German has and English lacks": {func(f map[string]string) {
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "{", `{"shop.only_german": "Nur Deutsch", `, 1)
		}, "a key starts in English"},
		"3 a key a wrapper takes that English lacks": {func(f map[string]string) {
			f["main.go"] = goodGo + "func say(l, k string) string { return words.T(l, k, nil) }\nfunc x(l string) string { return say(l, \"order.missing\") }\n"
		}, "not in translations/en.json"},
		"4 an admin key no page shows": {func(f map[string]string) {
			f["translations/en.json"] = strings.Replace(f["translations/en.json"], "{", `{"admin.unused": "Unused", `, 1)
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "{", `{"admin.unused": "Unbenutzt", `, 1)
			f["plugin.json"] = strings.Replace(f["plugin.json"], `"Orders": "Bestellungen"`, `"Orders": "Bestellungen",
      "Unused": "Unbenutzt"`, 1)
		}, "nothing uses"},
		"4 a mail key of a mail plugin.json does not declare": {func(f map[string]string) {
			f["translations/en.json"] = strings.Replace(f["translations/en.json"], "{", `{"mail.other.subject": "Other", "mail.other.text": "Other.", `, 1)
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "{", `{"mail.other.subject": "Andere", "mail.other.text": "Andere.", `, 1)
		}, "nothing uses"},
		"4 a mail part that is none": {func(f map[string]string) {
			f["translations/en.json"] = strings.Replace(f["translations/en.json"], "{", `{"mail.receipt.body": "Body", `, 1)
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], "{", `{"mail.receipt.body": "Inhalt", `, 1)
		}, "no part of a mail"},
		"4 a mail with a subject and no text": {func(f map[string]string) {
			f["translations/en.json"] = strings.Replace(f["translations/en.json"], `, "mail.receipt.text": "Order {{ order_ref }}."`, "", 1)
			f["translations/de.json"] = strings.Replace(f["translations/de.json"], `, "mail.receipt.text": "Bestellung {{ order_ref }}."`, "", 1)
		}, "needs both"},
		"5 an entry the words do not generate": {func(f map[string]string) {
			f["plugin.json"] = strings.Replace(f["plugin.json"], `"Orders": "Bestellungen"`, `"Orders": "Bestellungen",
      "Shipped": "Versandt"`, 1)
		}, "do not generate"},
		"5 a mail's defaults in a language the words lack": {func(f map[string]string) {
			f["plugin.json"] = strings.Replace(f["plugin.json"], `"defaults": {`, `"defaults": {
        "it": {
          "subject": "Il tuo ordine",
          "text": "Ordine {{ order_ref }}."
        },`, 1)
		}, "the mail receipt's defaults in it"},
	} {
		files := goodPlugin()
		c.change(files)
		errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages, KeyFuncs: map[string]int{"say": 1}})
		if !strings.Contains(strings.Join(errs, "\n"), c.want) {
			t.Errorf("%s: %v, want a failure saying %q", name, errs, c.want)
		}
	}
	// What a plugin may let pass, said: a brand, a word German borrowed, a key built at run time, a key in a constant, a
	// wrapper's key, an admin label plugin.json shows, a hand-kept English block, a file with a language's own name —
	// and a Has of another type that is no key at all.
	files := goodPlugin()
	files["translations/en.json"] = strings.Replace(files["translations/en.json"], "{", `{"shop.brand": "PayPal", "shop.cart": "Cart", "payment.refused.declined": "Declined", "shop.const": "Constant", "shop.said": "Said", "admin.title": "Shop", `, 1)
	files["translations/de.json"] = strings.Replace(files["translations/de.json"], "{", `{"shop.brand": "PayPal", "shop.cart": "Cart", "payment.refused.declined": "Abgelehnt", "shop.const": "Konstante", "shop.said": "Gesagt", "admin.title": "Laden", `, 1)
	files["main.go"] = goodGo + `func brand(l string) string { return words.T(l, "shop.brand", nil) }
func cart(l string) string  { return words.T(l, "shop.cart", nil) }
const constKey = "shop.const"
func c(l string) string     { return words.T(l, constKey, nil) }
func say(l, k string) string { return words.T(l, k, nil) }
func said(l string) string  { return say(l, "shop.said") }
func q(v interface{ Has(string) bool }) bool { return v.Has("k") }
`
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"key": "shop",`, `"key": "shop",
  "name": "Shop",`, 1)
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"Orders": "Bestellungen"`, `"Orders": "Bestellungen",
      "Shop": "Laden"`, 1)
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"translations": {`, `"translations": {
    "en": {
      "ar": "Arabic"
    },`, 1)
	files["languages.go"] = "package main\n\nvar names = []string{\"فارسی\"}\n"
	errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: []string{"EN", "de"},
		SameAsEnglish: []string{"shop.brand", "de:shop.cart"}, DynamicPrefixes: []string{"payment.refused."},
		KeyFuncs: map[string]int{"say": 1}, ScriptAllowed: map[string]string{"languages.go": "a language's own name"},
		KeepTranslations: map[string]string{"en": "raw choice values shown as their English labels"}})
	if len(errs) != 0 {
		t.Errorf("what was let pass failed: %v", errs)
	}
	// A word borrowed in German only is still held in every other language.
	files["translations/fa.json"] = strings.Replace(strings.Replace(files["translations/de.json"], `"Cart"`, `"سبد"`, 1),
		`"Bestellungen"`, `"سفارش‌ها"`, 1)
	errs = checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: []string{"en", "de", "fa"},
		SameAsEnglish: []string{"shop.brand", "fa:shop.cart"}, DynamicPrefixes: []string{"payment.refused."},
		KeyFuncs: map[string]int{"say": 1}, ScriptAllowed: map[string]string{"languages.go": "a language's own name"},
		KeepTranslations: map[string]string{"en": "raw choice values shown as their English labels"}})
	if !strings.Contains(strings.Join(errs, "\n"), `de.json: "shop.cart" is the English`) {
		t.Errorf("a key let pass in one language passed in another: %v", errs)
	}
}

// NILDA_UPDATE_WORDS=1 writes the entries the words generate into plugin.json, in the file's own indentation, the rest
// of the file byte for byte: a hand-kept entry stays, a field of a mail the SDK does not know stays, nothing moves.
func TestCheckWordsRewritesPluginJSONOnAsk(t *testing.T) {
	mail := `{"key": "receipt", "title": "Receipt", "future_field": {"x": 1}, "defaults": {"en": {"subject": "old", "text": "old"}}}`
	for name, manifest := range map[string]string{
		"two spaces": "{\n  \"key\": \"shop\",\n  \"name\": \"Shop\",\n  \"email_templates\": [\n    " + mail + "\n  ],\n  \"translations\": {\n    \"en\": {\n      \"ar\": \"Arabic\"\n    }\n  }\n}\n",
		"four spaces": "{\n    \"key\": \"shop\",\n    \"email_templates\": [\n        {\n            \"key\": \"receipt\",\n            \"title\": \"Receipt\",\n" +
			"            \"future_field\": {\"x\": 1},\n            \"defaults\": {}\n        }\n    ]\n}\n",
		"tabs":     "{\n\t\"key\": \"shop\",\n\t\"email_templates\": [\n\t\t{\n\t\t\t\"key\": \"receipt\",\n\t\t\t\"future_field\": {\"x\": 1}\n\t\t}\n\t]\n}\n",
		"minified": `{"key":"shop","email_templates":[` + mail + `]}`,
		"empty":    "{}",
	} {
		t.Run(name, func(t *testing.T) {
			files := goodPlugin()
			files["plugin.json"] = manifest
			if name == "empty" {
				// No mail declared: its keys would be dead, so this plugin has none.
				files["translations/en.json"] = `{"order.placed": "Order {ref} is placed.", "admin.orders": "Orders"}`
				files["translations/de.json"] = `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen"}`
			}
			dir := aPlugin(t, files)
			check := WordsCheck{Root: dir, Languages: twoLanguages, KeepTranslations: map[string]string{"en": "raw choice values"}}
			t.Setenv("NILDA_UPDATE_WORDS", "1")
			if errs := checkWords(t, check); len(errs) != 0 {
				t.Fatalf("the rewrite failed: %v", errs)
			}
			t.Setenv("NILDA_UPDATE_WORDS", "")
			if errs := checkWords(t, check); len(errs) != 0 {
				t.Fatalf("after the rewrite: %v", errs)
			}
			raw, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, raw)
			}
			if strings.Count(string(raw), `"translations"`) != 1 {
				t.Errorf("translations twice:\n%s", raw)
			}
			if name != "empty" && (!strings.Contains(string(raw), `"future_field"`) ||
				strings.Index(string(raw), `"future_field"`) > strings.Index(string(raw), `"Ihre Bestellung"`)) {
				t.Errorf("a mail's own field was lost or moved:\n%s", raw)
			}
			if name == "two spaces" && (!strings.HasPrefix(string(raw), "{\n  \"key\": \"shop\",\n  \"name\": \"Shop\",\n  \"email_templates\": [\n    {\"key\": \"receipt\", \"title\": \"Receipt\", \"future_field\": {\"x\": 1}, \"defaults\": {") ||
				!strings.Contains(string(raw), "\"en\": {\n      \"ar\": \"Arabic\"\n    }")) {
				t.Errorf("two spaces, after the rewrite:\n%s", raw)
			}
			if name == "four spaces" && !strings.Contains(string(raw), "\n    \"translations\": {\n        \"de\": {\n            \"Orders\": \"Bestellungen\"\n        }\n    }\n}") {
				t.Errorf("four spaces, after the rewrite:\n%s", raw)
			}
			if name == "tabs" && !strings.Contains(string(raw), "\n\t\t\t\"defaults\": {\n\t\t\t\t\"de\": {") {
				t.Errorf("tabs, after the rewrite:\n%s", raw)
			}
			if name == "minified" && strings.Contains(string(raw), "\n") {
				t.Errorf("a minified file grew lines:\n%s", raw)
			}
		})
	}
}

// The rewrite never deletes: an entry the words do not generate, in a language nothing keeps, stays in plugin.json and
// fails the check, naming it.
func TestCheckWordsNeverDeletesAnEntry(t *testing.T) {
	files := goodPlugin()
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"Orders": "Aufträge"`, ``, 1)
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"Orders": "Bestellungen"`, `"Orders": "Alt",
      "Shipped": "Versandt"`, 1)
	dir := aPlugin(t, files)
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	errs := checkWords(t, WordsCheck{Root: dir, Languages: twoLanguages})
	if !strings.Contains(strings.Join(errs, "\n"), `de "Shipped"`) {
		t.Errorf("the stray entry was not named: %v", errs)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if !strings.Contains(string(raw), `"Shipped": "Versandt"`) || !strings.Contains(string(raw), `"Orders": "Bestellungen"`) {
		t.Errorf("after the rewrite:\n%s", raw)
	}
}
