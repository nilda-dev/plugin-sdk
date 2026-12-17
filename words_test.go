package nilda

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func wordsFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys["translations/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

// A plugin's words, read: the exact language, its base, English, the key — never blank; holes filled once.
func TestWordsAreReadAndFallBackNeverToBlank(t *testing.T) {
	w, err := LoadWords(wordsFS(map[string]string{
		"en.json":    `{"order.placed": "Order {ref} is placed.", "shop.hello": "Hello", "admin.orders": "Orders"}`,
		"de.json":    `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen"}`,
		"pt-br.json": `{"shop.hello": "Olá"}`,
		"notes.txt":  "not words",
	}), WordsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ locale, key, want string }{
		{"de", "order.placed", "Bestellung N-1 ist aufgegeben."},
		{"de-AT", "order.placed", "Bestellung N-1 ist aufgegeben."},
		{"de_at", "order.placed", "Bestellung N-1 ist aufgegeben."},
		{"de", "shop.hello", "Hello"}, // German has none: the English
		{"pt-BR", "shop.hello", "Olá"},
		{"pt", "shop.hello", "Hello"},
		{"", "order.placed", "Order N-1 is placed."},
		{"fa", "shop.missing", "shop.missing"}, // no file has it: the key, which a test can see
	} {
		if got := w.T(c.locale, c.key, map[string]any{"ref": "N-1"}); got != c.want {
			t.Errorf("T(%q, %q) = %q, want %q", c.locale, c.key, got, c.want)
		}
	}
	// One pass: a value is never read again for holes, and a hole args lacks stays as written.
	if got := w.T("en", "order.placed", map[string]any{"ref": "{ref}"}); got != "Order {ref} is placed." {
		t.Errorf("a value holding a hole: %q", got)
	}
	if got := w.T("en", "order.placed", nil); got != "Order {ref} is placed." {
		t.Errorf("no args: %q", got)
	}
	if w.English("admin.orders") != "Orders" || w.English("admin.none") != "admin.none" || !w.Has("shop.hello") || w.Has("shop.missing") {
		t.Error("English and Has")
	}
	if got := w.All("admin.orders"); !reflect.DeepEqual(got, map[string]string{"en": "Orders", "de": "Bestellungen"}) {
		t.Errorf("All: %v", got)
	}
	if got := w.Languages(); !reflect.DeepEqual(got, []string{"de", "en", "pt-br"}) {
		t.Errorf("Languages: %v", got)
	}
	if got := w.Keys(); !reflect.DeepEqual(got, []string{"admin.orders", "order.placed", "shop.hello"}) {
		t.Errorf("Keys: %v", got)
	}
}

// What LoadWords refuses, each with a reason a person can act on.
func TestWordsThatCannotBeReadAreRefused(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no English":          {"de.json": `{"shop.hello": "Hallo"}`},
		"a sentence as a key": {"en.json": `{"Your payment was declined.": "Your payment was declined."}`},
		"a key with no dot":   {"en.json": `{"hello": "Hello"}`},
		"a key twice":         {"en.json": `{"shop.hello": "Hello", "shop.hello": "Hi"}`},
		"an empty text":       {"en.json": `{"shop.hello": "  "}`},
		"a text not a string": {"en.json": `{"shop.hello": 3}`},
		"not an object":       {"en.json": `["shop.hello"]`},
		"something after":     {"en.json": `{"shop.hello": "Hello"} {}`},
		"a key English lacks": {"en.json": `{"shop.hello": "Hello"}`, "de.json": `{"shop.bye": "Tschüss"}`},
		"no language tag":     {"en.json": `{"shop.hello": "Hello"}`, "German.json": `{"shop.hello": "Hallo"}`},
		"a NUL":               {"en.json": "{\"shop.hello\": \"Hel\\u0000lo\"}"},
		"thirteen languages": func() map[string]string {
			m := map[string]string{"en.json": `{"shop.hello": "Hello"}`}
			for _, l := range []string{"de", "fr", "es", "it", "nl", "pl", "pt", "sv", "da", "fi", "cs", "el"} {
				m[l+".json"] = `{"shop.hello": "x"}`
			}
			return m
		}(),
	} {
		if _, err := LoadWords(wordsFS(files), WordsDir); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	if _, err := LoadWords(wordsFS(nil), WordsDir); err == nil {
		t.Error("no folder: loaded")
	}
	defer func() {
		if recover() == nil {
			t.Error("MustLoadWords did not panic on words it cannot read")
		}
	}()
	MustLoadWords(wordsFS(map[string]string{"de.json": `{"shop.hello": "Hallo"}`}), WordsDir)
}

// A text's holes: T's {name}, a mail's Liquid output and tags, spaces inside ignored.
func TestWordsPlaceholders(t *testing.T) {
	got := WordsPlaceholders("Hi {name}, order {{ order_number }} {%if note%}{{note}}{% endif %}")
	want := []string{"{%endif%}", "{%ifnote%}", "{name}", "{{note}}", "{{order_number}}"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if !ValidWordsKey("checkout.payment_declined") || ValidWordsKey("Checkout.x") || ValidWordsKey("checkout") ||
		ValidWordsKey("a."+strings.Repeat("b", MaxWordsKeyLen)) {
		t.Error("ValidWordsKey")
	}
}

// plugin.json's translations, generated: what Core draws ("admin.") and what plugin.json itself shows, keyed by the
// English; one English with two translations in a language is refused.
func TestTheManifestsTranslationsAreGeneratedFromTheWords(t *testing.T) {
	w, err := LoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.orders": "Orders", "admin.ok": "OK", "page.refund": "Refund", "shop.hidden": "Not on the manifest",
			"mail.receipt.subject": "Your order", "mail.receipt.text": "Thanks for order {{ order_ref }}."}`,
		"de.json": `{"admin.orders": "Bestellungen", "admin.ok": "OK", "page.refund": "Erstatten", "shop.hidden": "Nicht im Manifest",
			"mail.receipt.subject": "Ihre Bestellung", "mail.receipt.text": "Danke für Bestellung {{ order_ref }}."}`,
		"fa.json": `{"mail.receipt.subject": "سفارش شما"}`,
	}), WordsDir)
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"key": "shop", "admin": {"pages": [{"label": "Refund"}]},
		"translations": {"de": {"Not on the manifest": "x"}}, "email_templates": [{"key": "receipt", "title": "Not on the manifest"}]}`)
	got, err := w.ManifestTranslations(manifest)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{"de": {"Orders": "Bestellungen", "Refund": "Erstatten"}} // "OK" is the English
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	defaults := w.EmailDefaults("receipt")
	if len(defaults) != 2 || defaults["de"].Subject != "Ihre Bestellung" || defaults["en"].Text != "Thanks for order {{ order_ref }}." {
		t.Errorf("EmailDefaults: %+v (Persian has no text, so it is not a language of the mail)", defaults)
	}
	if len(w.EmailDefaults("none")) != 0 {
		t.Error("a mail with no words has defaults")
	}

	clash, _ := LoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.order_noun": "Order", "admin.order_verb": "Order"}`,
		"de.json": `{"admin.order_noun": "Bestellung", "admin.order_verb": "Bestellen"}`,
	}), WordsDir)
	if _, err := clash.ManifestTranslations(nil); err == nil || !strings.Contains(err.Error(), "admin.order_verb") {
		t.Errorf("one English, two German words: %v", err)
	}
}
