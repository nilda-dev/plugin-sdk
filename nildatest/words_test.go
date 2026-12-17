package nildatest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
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

// A FILE OUTSIDE Languages IS STILL HELD: its holes, its braces — a misspelt Liquid variable in an Italian mail
// would reach plugin.json, where Core refuses it.
func TestCheckWordsHoldsEveryFileItLoads(t *testing.T) {
	files := goodPlugin()
	files["translations/it.json"] = `{"order.placed": "Ordine {reff} effettuato.", "admin.orders": "Ordini", "mail.receipt.subject": "Il tuo ordine", "mail.receipt.text": "Ordine {{ order_reff }}."}`
	errs := strings.Join(checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages}), "\n")
	for _, want := range []string{`it.json: "order.placed" has the holes`, `it.json: "mail.receipt.text" has the holes`} {
		if !strings.Contains(errs, want) {
			t.Errorf("want %q in: %s", want, errs)
		}
	}
}

// What is no hole is named: a brace of another shape, a {name} in a mail's words, Liquid outside them, any hole in an
// admin label, a subject past Core's bound.
func TestCheckWordsNamesWhatIsNoHole(t *testing.T) {
	for name, c := range map[string]struct {
		en, de, want string
	}{
		"a camel-case hole": {`"order.placed": "Order {orderRef} is placed."`, `"order.placed": "Bestellung {orderRef} ist aufgegeben."`, "a brace that is no hole"},
		"a spaced hole":     {`"order.placed": "Order { ref } is placed."`, `"order.placed": "Bestellung { ref } ist aufgegeben."`, "a brace that is no hole"},
		"T's hole in a mail": {`"mail.receipt.text": "Order {ref}."`, `"mail.receipt.text": "Bestellung {ref}."`,
			"a mail's words are Liquid"},
		"Liquid outside a mail": {`"order.placed": "Order {{ ref }} is placed."`, `"order.placed": "Bestellung {{ ref }} ist aufgegeben."`,
			"only a mail's words (mail.…) are Liquid"},
		"a hole in an admin label": {`"admin.orders": "Orders {n}"`, `"admin.orders": "Bestellungen {n}"`, "holds no hole"},
		"a long subject": {`"mail.receipt.subject": "` + strings.Repeat("a", 201) + `"`, `"mail.receipt.subject": "` + strings.Repeat("b", 201) + `"`,
			"a mail's subject is at most 200"},
	} {
		files := goodPlugin()
		key := c.en[1 : strings.Index(c.en[1:], `"`)+1]
		files["translations/en.json"] = replaceKey(t, files["translations/en.json"], key, c.en)
		files["translations/de.json"] = replaceKey(t, files["translations/de.json"], key, c.de)
		errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages})
		if !strings.Contains(strings.Join(errs, "\n"), c.want) {
			t.Errorf("%s: %v, want a failure saying %q", name, errs, c.want)
		}
	}
}

// replaceKey puts member (`"key": "text"`) in place of key's member in a one-line words file.
func replaceKey(t *testing.T, file, key, member string) string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(file), &m); err != nil {
		t.Fatal(err)
	}
	var parts []string
	for k, v := range m {
		if k == key {
			parts = append(parts, member)
			continue
		}
		b, _ := json.Marshal(v)
		parts = append(parts, fmt.Sprintf("%q: %s", k, b))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// A key passed through a constant of the same package is the constant's text: one en.json lacks is named.
func TestCheckWordsReadsAKeyThroughAConstant(t *testing.T) {
	files := goodPlugin()
	files["main.go"] = goodGo + "const missing = \"shop.missing\"\n\nfunc m(l string) string { return words.T(l, missing, nil) }\n"
	errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages})
	if !strings.Contains(strings.Join(errs, "\n"), `"shop.missing"`) {
		t.Errorf("a missing key through a constant passed: %v", errs)
	}
}

// WordsVars: a method named like a Words method on another type is no key once the plugin names its words variable;
// a KeyFuncs index below 0 is a mistake said at once; the caller's Languages are not rewritten.
func TestCheckWordsReadsOnlyTheWordsItIsTold(t *testing.T) {
	files := goodPlugin()
	files["main.go"] = goodGo + "func cfgHas(cfg interface{ HasKey(string) bool }) bool { return cfg.HasKey(\"database.url\") }\n"
	if errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages}); !strings.Contains(strings.Join(errs, "\n"), "database.url") {
		t.Errorf("with no WordsVars any receiver counts: %v", errs)
	}
	langs := []string{"EN", "De"}
	if errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: langs, WordsVars: []string{"words"}}); len(errs) != 0 {
		t.Errorf("cfg.HasKey was read as a key: %v", errs)
	}
	if langs[0] != "EN" || langs[1] != "De" {
		t.Errorf("CheckWords rewrote the caller's Languages: %v", langs)
	}
	if errs := checkWords(t, WordsCheck{Root: aPlugin(t, goodPlugin()), Languages: twoLanguages, KeyFuncs: map[string]int{"say": -1}}); !strings.Contains(strings.Join(errs, "\n"), "from 0") {
		t.Errorf("a negative KeyFuncs index passed: %v", errs)
	}
}

// A member named twice in one object anywhere in plugin.json is refused: Core reads the last, so neither the check nor
// a rewrite can say which one was meant.
func TestCheckWordsRefusesAMemberNamedTwice(t *testing.T) {
	for name, manifest := range map[string]string{
		"translations twice": `{"key": "shop", "translations": {"de": {"Orders": "A"}}, "translations": {"de": {"Orders": "Bestellungen"}}}`,
		"an entry twice":     `{"key": "shop", "translations": {"de": {"Orders": "Bestellungen", "Orders": "Aufträge"}}}`,
		"a mail's defaults twice": `{"key": "shop", "email_templates": [{"key": "receipt", "defaults": {}, "defaults": {}}],
			"translations": {"de": {"Orders": "Bestellungen"}}}`,
	} {
		files := goodPlugin()
		files["plugin.json"] = manifest
		errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages})
		if !strings.Contains(strings.Join(errs, "\n"), "twice in one object") {
			t.Errorf("%s: %v", name, errs)
		}
	}
}

// A plugin moving its labels in slices keeps every language by hand: its hand-written entries pass, one plugin.json no
// longer shows is only logged, and a regional file's admin words without their base language are named.
func TestCheckWordsWhileAPluginMovesInSlices(t *testing.T) {
	files := goodPlugin()
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"Orders": "Bestellungen"`, `"Orders": "Bestellungen",
      "Gone label": "Weg"`, 1)
	if errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages,
		KeepTranslations: map[string]string{"*": "moving in slices"}}); len(errs) != 0 {
		t.Errorf("a kept orphan failed: %v", errs)
	}
	files = goodPlugin()
	files["translations/pt-br.json"] = `{"admin.orders": "Pedidos"}`
	errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages})
	if !strings.Contains(strings.Join(errs, "\n"), "there is no pt.json") {
		t.Errorf("a regional file's admin words without their base: %v", errs)
	}
}

// THE REWRITE TOUCHES ONLY WHAT CHANGED: one changed entry in a hand-ordered block is one changed line, a new one goes
// after the last, CRLF stays CRLF, a member sharing a line does not make the insert minified, a null block becomes
// an object, and a kept language's mail fields the SDK does not know stay.
func TestCheckWordsRewriteIsOneLinePerEntry(t *testing.T) {
	files := goodPlugin()
	files["translations/en.json"] = `{"order.placed": "Order {ref} is placed.", "admin.orders": "Orders", "admin.zebra": "Zebra", "mail.receipt.subject": "Your order", "mail.receipt.text": "Order {{ order_ref }}."}`
	files["translations/de.json"] = `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen", "admin.zebra": "Zebra (de)", "mail.receipt.subject": "Ihre Bestellung", "mail.receipt.text": "Bestellung {{ order_ref }}."}`
	files["main.go"] = goodGo + "func z() string { return words.English(\"admin.zebra\") }\n"
	files["plugin.json"] = "{\n  \"key\": \"shop\",\n  \"email_templates\": [\n    {\n      \"key\": \"receipt\",\n      \"title\": \"Receipt\",\n      \"defaults\": {\n        \"de\": {\n          \"subject\": \"Ihre Bestellung\",\n          \"text\": \"Bestellung {{ order_ref }}.\"\n        },\n        \"en\": {\n          \"subject\": \"old\",\n          \"preheader\": \"KEEP ME\",\n          \"text\": \"Order {{ order_ref }}.\"\n        }\n      }\n    }\n  ],\n  \"translations\": {\n    \"de\": {\n      \"Yak\": \"Yak (kept)\",\n      \"Orders\": \"Alt\",\n      \"Apple\": \"Apfel\"\n    }\n  }\n}\n"
	dir := aPlugin(t, files)
	check := WordsCheck{Root: dir, Languages: twoLanguages, KeepTranslations: map[string]string{"*": "moving in slices"}}
	before, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	if errs := checkWords(t, check); len(errs) != 0 {
		t.Fatalf("the rewrite failed: %v", errs)
	}
	t.Setenv("NILDA_UPDATE_WORDS", "")
	if errs := checkWords(t, check); len(errs) != 0 {
		t.Fatalf("after the rewrite: %v", errs)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	want := strings.NewReplacer(`"subject": "old"`, `"subject": "Your order"`,
		`"Orders": "Alt",`, `"Orders": "Bestellungen",`,
		`"Apple": "Apfel"`, "\"Apple\": \"Apfel\",\n      \"Zebra\": \"Zebra (de)\"").Replace(string(before))
	if string(after) != want {
		t.Errorf("the rewrite moved more than the entries it wrote:\n got %s\nwant %s", after, want)
	}

	// CRLF, a member sharing a line, a null block.
	files = goodPlugin()
	files["plugin.json"] = strings.ReplaceAll("{\n  \"key\": \"shop\", \"name\": \"Shop\",\n  \"email_templates\": [{\"key\": \"receipt\", \"title\": \"Receipt\", \"defaults\": {\"de\": {\"subject\": \"Ihre Bestellung\", \"text\": \"Bestellung {{ order_ref }}.\"}, \"en\": {\"subject\": \"Your order\", \"text\": \"Order {{ order_ref }}.\"}}}],\n  \"translations\": null\n}\n", "\n", "\r\n")
	dir = aPlugin(t, files)
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	if errs := checkWords(t, WordsCheck{Root: dir, Languages: twoLanguages}); len(errs) != 0 {
		t.Fatalf("the rewrite failed: %v", errs)
	}
	t.Setenv("NILDA_UPDATE_WORDS", "")
	if errs := checkWords(t, WordsCheck{Root: dir, Languages: twoLanguages}); len(errs) != 0 {
		t.Fatalf("after the rewrite: %v", errs)
	}
	after, _ = os.ReadFile(filepath.Join(dir, "plugin.json"))
	if strings.Count(string(after), "\n") != strings.Count(string(after), "\r\n") {
		t.Errorf("a bare line end in a CRLF file:\n%q", after)
	}
	if !strings.Contains(string(after), "\"translations\": {\r\n    \"de\": {\r\n      \"Orders\": \"Bestellungen\"\r\n    }\r\n  }") {
		t.Errorf("the null block, after the rewrite:\n%q", after)
	}
}

// A pretty file whose last members share a line still gets a pretty insert, after the last of them.
func TestCheckWordsInsertsInTheFilesOwnStyle(t *testing.T) {
	files := goodPlugin()
	files["plugin.json"] = "{\n  \"key\": \"shop\",\n  \"email_templates\": [{\"key\": \"receipt\", \"title\": \"Receipt\", \"defaults\": {\"de\": {\"subject\": \"Ihre Bestellung\", \"text\": \"Bestellung {{ order_ref }}.\"}, \"en\": {\"subject\": \"Your order\", \"text\": \"Order {{ order_ref }}.\"}}}], \"name\": \"Shop\"\n}\n"
	dir := aPlugin(t, files)
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	if errs := checkWords(t, WordsCheck{Root: dir, Languages: twoLanguages}); len(errs) != 0 {
		t.Fatalf("the rewrite failed: %v", errs)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if !strings.HasSuffix(string(after), "\"name\": \"Shop\",\n  \"translations\": {\n    \"de\": {\n      \"Orders\": \"Bestellungen\"\n    }\n  }\n}\n") {
		t.Errorf("the insert, in a pretty file whose last members share a line:\n%s", after)
	}
}

// nildatest's hole is nilda's: the same holes in the same texts.
func TestTheCheckReadsTheHolesTheWordsDo(t *testing.T) {
	for _, text := range []string{"Hi {name}, {{ order_number }} {%if note%}{{note}}{% endif %}", "{{a}}{b}{%c%}", "none", "{x_1} {{ y }}\n{%\nz\n%}"} {
		got := wordsHole.FindAllString(text, -1)
		if len(got) != len(nilda.WordsPlaceholders(text)) {
			t.Errorf("%q: the check reads %v, the words %v", text, got, nilda.WordsPlaceholders(text))
		}
	}
}

// A MAIL'S OLD HTML IS NAMED: the words own its subject and text and have no html, so the html plugin.json still holds
// is older words every HTML mail client would show. The rewrite never deletes it; the check names it.
func TestCheckWordsNamesAMailsOldHTML(t *testing.T) {
	files := goodPlugin()
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"text": "Bestellung {{ order_ref }}."`,
		`"text": "Bestellung {{ order_ref }}.",
          "html": "<p>Alte Worte {{ order_ref }}</p>"`, 1)
	errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages})
	if !strings.Contains(strings.Join(errs, "\n"), "the mail receipt's html in de") {
		t.Errorf("a mail's old html passed: %v", errs)
	}
}

// A function's own names are its own: a wrapper's parameter called key, and a variable or constant called key in
// another function, never make that text a key; a CSS block in a mail's html is CSS; a text that is only holes says
// the same in every language; a label with "&" is written as it is.
func TestCheckWordsReadsWhatAPluginReallyWrites(t *testing.T) {
	files := goodPlugin()
	files["main.go"] = goodGo + `func say(l, key string) string { return words.T(l, key, nil) }
func header() string { var key = "Content-Type"; return key }
func other() string { const key = "shop.other"; return key }
var mutable = "Content-Type" // a variable is no constant: its text at run time is anybody's guess
func m(l string) string { return words.T(l, mutable, nil) }
func headline(l string) string { return words.T(l, "shop.headline", nil) }
`
	files["translations/en.json"] = strings.Replace(files["translations/en.json"], "{", `{"shop.headline": "{headline}", "mail.receipt.html": "<style>@media (max-width:600px){p{margin:0}}</style><p>Order {{ order_ref }}.</p>", `, 1)
	files["translations/de.json"] = strings.Replace(files["translations/de.json"], "{", `{"shop.headline": "{headline}", "mail.receipt.html": "<style>@media (max-width:600px){p{margin:0}}</style><p>Bestellung {{ order_ref }}.</p>", `, 1)
	files["plugin.json"] = strings.Replace(strings.Replace(files["plugin.json"], `"text": "Bestellung {{ order_ref }}."`,
		`"text": "Bestellung {{ order_ref }}.",
          "html": "<style>@media (max-width:600px){p{margin:0}}</style><p>Bestellung {{ order_ref }}.</p>"`, 1),
		`"text": "Order {{ order_ref }}."`, `"text": "Order {{ order_ref }}.",
          "html": "<style>@media (max-width:600px){p{margin:0}}</style><p>Order {{ order_ref }}.</p>"`, 1)
	if errs := checkWords(t, WordsCheck{Root: aPlugin(t, files), Languages: twoLanguages, KeyFuncs: map[string]int{"say": 1}}); len(errs) != 0 {
		t.Errorf("what a plugin really writes failed: %v", errs)
	}

	files = goodPlugin()
	files["translations/en.json"] = `{"order.placed": "Order {ref} is placed.", "admin.orders": "Orders & returns", "mail.receipt.subject": "Your order", "mail.receipt.text": "Order {{ order_ref }}."}`
	files["translations/de.json"] = `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen & Rücksendungen", "mail.receipt.subject": "Ihre Bestellung", "mail.receipt.text": "Bestellung {{ order_ref }}."}`
	files["plugin.json"] = strings.Replace(files["plugin.json"], `"Orders": "Bestellungen"`, `"Old": "Alt"`, 1)
	dir := aPlugin(t, files)
	check := WordsCheck{Root: dir, Languages: twoLanguages, KeepTranslations: map[string]string{"de": "moving"}}
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	if errs := checkWords(t, check); len(errs) != 0 {
		t.Fatalf("the rewrite failed: %v", errs)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if !strings.Contains(string(raw), `"Orders & returns": "Bestellungen & Rücksendungen"`) {
		t.Errorf("a label with & was not written as it is:\n%s", raw)
	}
}

// THE REWRITE'S STYLE, LINE BY LINE: an insert takes the line end of its own line, not the file's first CRLF; an empty
// object inside a one-line object stays on that line; a mail's new fields come subject, text, html.
func TestCheckWordsWritesInTheStyleOfTheLineItWritesOn(t *testing.T) {
	files := goodPlugin()
	files["translations/en.json"] = `{"order.placed": "Order {ref} is placed.", "admin.orders": "Orders", "mail.receipt.subject": "Your order", "mail.receipt.text": "Order {{ order_ref }}.", "mail.receipt.html": "<p>Order {{ order_ref }}.</p>"}`
	files["translations/de.json"] = `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen", "mail.receipt.subject": "Ihre Bestellung", "mail.receipt.text": "Bestellung {{ order_ref }}.", "mail.receipt.html": "<p>Bestellung {{ order_ref }}.</p>"}`
	// One line of the file ends in CRLF; the block the new label goes into ends its lines in LF.
	files["plugin.json"] = "{\n  \"key\": \"shop\",\r\n  \"email_templates\": [\n    {\"key\": \"receipt\", \"title\": \"Receipt\", \"defaults\": {}}\n  ],\n  \"translations\": {\n    \"de\": {\n      \"Old\": \"Alt\"\n    }\n  }\n}\n"
	dir := aPlugin(t, files)
	check := WordsCheck{Root: dir, Languages: twoLanguages, KeepTranslations: map[string]string{"de": "moving"}}
	t.Setenv("NILDA_UPDATE_WORDS", "1")
	if errs := checkWords(t, check); len(errs) != 0 {
		t.Fatalf("the rewrite failed: %v", errs)
	}
	t.Setenv("NILDA_UPDATE_WORDS", "")
	if errs := checkWords(t, check); len(errs) != 0 {
		t.Fatalf("after the rewrite: %v", errs)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	want := `    {"key": "receipt", "title": "Receipt", "defaults": {"de":{"subject":"Ihre Bestellung","text":"Bestellung {{ order_ref }}.","html":"<p>Bestellung {{ order_ref }}.</p>"},"en":{"subject":"Your order","text":"Order {{ order_ref }}.","html":"<p>Order {{ order_ref }}.</p>"}}}` + "\n"
	if !strings.Contains(string(raw), want) || !strings.Contains(string(raw), "\"Old\": \"Alt\",\n      \"Orders\": \"Bestellungen\"\n    }") {
		t.Errorf("after the rewrite:\n%q\nwant the line %q, and the new label in LF", raw, want)
	}
}
