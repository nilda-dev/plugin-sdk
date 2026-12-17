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
		"en.json":      `{"order.placed": "Order {ref} is placed.", "shop.hello": "Hello", "admin.orders": "Orders"}`,
		"de.json":      `{"order.placed": "Bestellung {ref} ist aufgegeben.", "admin.orders": "Bestellungen"}`,
		"pt-br.json":   `{"shop.hello": "Olá"}`,
		"zh-hant.json": "\ufeff{\"shop.hello\": \"你好\"}", // a byte-order mark first, as some editors write
		"notes.txt":    "not words",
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
		{"fa", "shop.missing", "shop.missing"},   // no file has it: the key, which a test can see
		{"zh-Hant-TW", "shop.hello", "你好"},       // each shorter tag in turn
		{"pt-BR, pt;q=0.9", "shop.hello", "Olá"}, // a header's list: its first tag
		{"de;q=0.8", "order.placed", "Bestellung N-1 ist aufgegeben."},
		{"it-CH, it;q=0.9, de;q=0.8", "order.placed", "Bestellung N-1 ist aufgegeben."}, // no Italian: the next tag
		{"*", "order.placed", "Order N-1 is placed."},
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
	if w.English("admin.orders") != "Orders" || w.English("admin.none") != "admin.none" || !w.HasKey("shop.hello") || w.HasKey("shop.missing") {
		t.Error("English and HasKey")
	}
	if got := w.InEveryLanguage("admin.orders"); !reflect.DeepEqual(got, map[string]string{"en": "Orders", "de": "Bestellungen"}) {
		t.Errorf("InEveryLanguage: %v", got)
	}
	if got := w.Languages(); !reflect.DeepEqual(got, []string{"de", "en", "pt-br", "zh-hant"}) {
		t.Errorf("Languages: %v", got)
	}
	if got := w.Keys(); !reflect.DeepEqual(got, []string{"admin.orders", "order.placed", "shop.hello"}) {
		t.Errorf("Keys: %v", got)
	}
	if got := w.KeysIn("DE"); !reflect.DeepEqual(got, []string{"admin.orders", "order.placed"}) {
		t.Errorf("KeysIn: %v", got)
	}
	if text, ok := w.Exact("pt_BR", "shop.hello"); !ok || text != "Olá" {
		t.Errorf("Exact names a file whatever the tag's case: %q %v", text, ok)
	}
	if _, ok := w.Exact("pt", "shop.hello"); ok {
		t.Error("Exact fell back")
	}
	// Language: only a file holding every key English has is a page's language — here none but English is.
	for locale, want := range map[string]string{"de-AT": "en", "pt-BR": "en", "it": "en", "": "en", "zh-Hant-TW": "en"} {
		if got := w.Language(locale); got != want {
			t.Errorf("Language(%q) = %q, want %q", locale, got, want)
		}
	}
	whole := MustLoadWords(wordsFS(map[string]string{
		"en.json":    `{"shop.hello": "Hello", "shop.bye": "Bye"}`,
		"de.json":    `{"shop.hello": "Hallo", "shop.bye": "Tschüss"}`,
		"pt-br.json": `{"shop.hello": "Olá"}`, // sparse: a page in it would be mostly English
	}), WordsDir)
	for locale, want := range map[string]string{"de-AT": "de", "it, de;q=0.9": "de", "pt-BR": "en", "de;q=0, pt": "en",
		"de;q=0.0;x=1": "en", "DE;Q=0.5": "de"} {
		if got := whole.Language(locale); got != want {
			t.Errorf("Language(%q) = %q, want %q", locale, got, want)
		}
	}
	if got := whole.T("de;q=0, en", "shop.hello", nil); got != "Hello" {
		t.Errorf("a refused tag was read: %q", got)
	}
	if got := w.T("en", "order.placed", map[string]any{"ref": nil}); got != "Order  is placed." {
		t.Errorf("a nil value: %q", got)
	}
}

// A mail's Liquid is never T's: {{name}} and {% if %} stay as written, spaces or none, beside a {name} T fills.
func TestWordsLeaveLiquidAsWritten(t *testing.T) {
	w := MustLoadWords(wordsFS(map[string]string{
		"en.json": "{\"mail.x.text\": \"Hi {{name}}, {{ name }} {%if name%}{name}{% endif %}\"}",
	}), WordsDir)
	got := w.T("en", "mail.x.text", map[string]any{"name": "Bob"})
	if got != "Hi {{name}}, {{ name }} {%if name%}Bob{% endif %}" {
		t.Errorf("%q", got)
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
		"no language tag":     {"en.json": `{"shop.hello": "Hello"}`, "German.json": `{"shop.hello": "Hallo"}`},
		"a capital in a tag":  {"en.json": `{"shop.hello": "Hello"}`, "pt-BR.json": `{"shop.hello": "Olá"}`},
		"a long region":       {"en.json": `{"shop.hello": "Hello"}`, "de-abcdefghi.json": `{"shop.hello": "Hallo"}`},
		"a NUL":               {"en.json": "{\"shop.hello\": \"Hel\\u0000lo\"}"},
		"English and thirteen others": func() map[string]string {
			m := map[string]string{"en.json": `{"shop.hello": "Hello"}`}
			for _, l := range []string{"de", "fr", "es", "it", "nl", "pl", "pt", "sv", "da", "fi", "cs", "el", "hu"} {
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
	// English and the twelve others plugin.json can carry load; a key English lacks loads (nildatest.CheckWords
	// fails on it), so a later version can give plural forms their own keys.
	twelve := map[string]string{"en.json": `{"shop.hello": "Hello"}`, "de.json": `{"shop.bye": "Tschüss"}`}
	for _, l := range []string{"fr", "es", "it", "nl", "pl", "pt", "sv", "da", "fi", "cs", "el"} {
		twelve[l+".json"] = `{"shop.hello": "x"}`
	}
	twelve["es-419.json"] = `{"shop.hello": "Hola"}` // a regional file Core takes for a mail (^[a-z]{2,3}(-[a-z0-9]{2,8})?$)
	if _, err := LoadWords(wordsFS(twelve), WordsDir); err == nil {
		t.Error("fourteen files loaded")
	}
	delete(twelve, "el.json")
	if _, err := LoadWords(wordsFS(twelve), WordsDir); err != nil {
		t.Errorf("English, a regional file and eleven others: %v", err)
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

// plugin.json's translations, generated from the "admin." keys alone, keyed by the English, base languages only; one
// English with two translations in a language is refused, and so is a text Core would refuse.
func TestTheManifestsTranslationsAreGeneratedFromTheWords(t *testing.T) {
	w, err := LoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.orders": "Orders", "admin.ok": "OK", "admin.status.open": "Open", "store.open_button": "Open",
			"mail.receipt.subject": "Your order", "mail.receipt.text": "Thanks for order {{ order_ref }}."}`,
		"de.json": `{"admin.orders": "Bestellungen", "admin.ok": "OK", "admin.status.open": "Offen", "store.open_button": "Öffnen",
			"mail.receipt.subject": "Ihre Bestellung", "mail.receipt.text": "Danke für Bestellung {{ order_ref }}."}`,
		"pt-br.json": `{"admin.orders": "Pedidos"}`,
		"fa.json":    `{"mail.receipt.subject": "سفارش شما"}`,
	}), WordsDir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.ManifestTranslations()
	if err != nil {
		t.Fatalf("a storefront word that shares an admin label's English is its own word: %v", err)
	}
	// "OK" is the English; "Öffnen" is a storefront word; pt-br is no tag Core reads labels by.
	want := map[string]map[string]string{"de": {"Orders": "Bestellungen", "Open": "Offen"}}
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

	clash := MustLoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.order_noun": "Order", "admin.order_verb": "Order"}`,
		"de.json": `{"admin.order_noun": "Bestellung", "admin.order_verb": "Bestellen"}`,
	}), WordsDir)
	if _, err := clash.ManifestTranslations(); err == nil || !strings.Contains(err.Error(), "admin.order_verb") {
		t.Errorf("one English, two German words: %v", err)
	}
	long := MustLoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.help": "` + strings.Repeat("a", MaxManifestTranslationLen+1) + `"}`,
	}), WordsDir)
	if _, err := long.ManifestTranslations(); err == nil || !strings.Contains(err.Error(), "admin.help") {
		t.Errorf("a label longer than Core takes: %v", err)
	}
	hidden := MustLoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.orders": "Orders"}`,
		"de.json": "{\"admin.orders\": \"Bestel\u00adlungen\"}",
	}), WordsDir)
	if _, err := hidden.ManifestTranslations(); err == nil || !strings.Contains(err.Error(), "hidden character") {
		t.Errorf("a soft hyphen Core refuses: %v", err)
	}
	joined := MustLoadWords(wordsFS(map[string]string{
		"en.json": `{"admin.orders": "Orders"}`,
		"fa.json": "{\"admin.orders\": \"سفارش\u200cها\"}",
	}), WordsDir)
	if _, err := joined.ManifestTranslations(); err != nil {
		t.Errorf("a joiner inside a Persian word is refused: %v", err)
	}
}
