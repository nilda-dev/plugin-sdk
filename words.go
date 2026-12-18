package nilda

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A PLUGIN'S OWN WORDS, IN EVERY LANGUAGE IT SHIPS (v0.91.0).
//
// Core translates what Core draws, and a plugin's admin labels through plugin.json's `translations`. Everything a plugin
// draws or sends itself — its storefront, a checkout's answer, a buyer's page, a mail's default words — it had to
// translate itself, and every plugin did it its own way: phrase tables in Go, a map per language, a second copy for
// plugin.json. Those words are now FILES, in one format every plugin uses, outside developers' included:
//
//	translations/en.json   {"checkout.payment_declined": "Your payment was declined.", "order.placed": "Order {ref} is placed."}
//	translations/de.json   {"checkout.payment_declined": "Ihre Zahlung wurde abgelehnt.", "order.placed": "Bestellung {ref} ist aufgegeben."}
//
//	//go:embed translations/*.json
//	var translationFiles embed.FS
//	var words = nilda.MustLoadWords(translationFiles, nilda.WordsDir)
//
//	words.T(locale, "order.placed", map[string]any{"ref": order.Ref})
//
// A KEY IS A NAME, NEVER A SENTENCE: lowercase words joined by dots ("checkout.payment_declined"). Go names only keys;
// the sentences live in the files, so rewording the English never orphans its translations, and a translator edits
// files only. en.json is the source every other language is checked against (nildatest.CheckWords).
//
// Three namespaces mean something:
//   - "admin." keys are words CORE draws for you — a page label, a column, a notice, a report's status. plugin.json's
//     `translations` block is generated from them alone (ManifestTranslations), keyed by their English as Core looks a
//     label up; plugin.json shows that English, or your Go writes it as words.English("admin.…"), never as a literal.
//     Rewording an admin label means rewording it in en.json and plugin.json alike: Core matches the two by that text,
//     so an admin label holds no hole.
//   - "mail.<template>.subject", ".text" and ".html" are a declared mail's default words (EmailDefaults), generated
//     into plugin.json's `email_templates`; their holes are Core's Liquid ({{ order_number }}), copied untouched.
//   - every other key is a word you draw or send yourself, read at run time with T, its holes {name}. Its words never
//     reach plugin.json, so the same English can be a different word here than on an admin page ("Open" the button,
//     "Open" the status).
//
// THIS DIFFERS FROM CORE'S OWN CATALOGUES BY DESIGN: Core keys its catalogues by the English sentence; a plugin keys by
// name. plugin.json's `translations` stays keyed by English, because that is how Core looks a label up — the part the
// words generate is never written by hand.
//
// What no scan can tell is English a BUYER reads from English the model or the owner reads: an ability's description,
// a log line and an error for the owner stay English in Go, and nothing mechanical can say that a sentence written into
// a buyer's page in Go should have been a key. nildatest.CheckWords catches what can be caught — a key missing in a
// language, a placeholder lost, a key no code names, a stale plugin.json, a translation hardcoded in Go — and the rest
// is the author's. It sees a key where Go names it — a literal, or a top-level constant of the same package — at T,
// English, InEveryLanguage and HasKey, and at a wrapper of yours it is told about (WordsCheck.KeyFuncs); any string
// literal equal to a key keeps that key from being dead; a key built at run time ("payment.refused." + code) it sees
// only by its prefix (WordsCheck.DynamicPrefixes).
//
// Plural forms are not in this version: a language holds the keys English holds, no more (nildatest.CheckWords). A
// sentence about a count says it the way every language can ("Items: {count}").

// WordsDir is the folder of a plugin's words, beside its plugin.json: one <language>.json per language.
const WordsDir = "translations"

// WordsSource is the language every other is held to: en.json must exist, and holds every key.
const WordsSource = "en"

// MaxWordsLanguages bounds the language files a plugin ships, English and regional files included: English and the
// MaxManifestTranslationLocales other languages plugin.json's `translations` can carry.
const MaxWordsLanguages = MaxManifestTranslationLocales + 1

// MaxWordsKeyLen bounds a key; MaxWordsTextBytes one text (a mail's body is the longest: Core takes 32 KB).
const (
	MaxWordsKeyLen    = 128
	MaxWordsTextBytes = 32 << 10
)

// shippedLanguages are the six languages Nilda ships its own words in.
var shippedLanguages = []string{"en", "fa", "ar", "de", "es", "fr"}

// ShippedLanguages are the languages Nilda ships its own words in — what nildatest.CheckWords asks of a plugin by
// default. A fresh slice each call.
func ShippedLanguages() []string { return append([]string(nil), shippedLanguages...) }

var (
	wordsKeyShape = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)
	// A file's language: a lowercase tag ("de", "pt-br", "es-419", "zh-hant"), Core's shape for a mail's language. A
	// base language's admin words reach plugin.json's translations, whose shape it also is; a regional file reaches only
	// a mail's defaults.
	wordsLangShape = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})?$`)
	// A placeholder T fills ({ref}); a mail's Liquid output ({{ order_number }}) and tag ({% if note %}), which T
	// leaves as written.
	wordsHole = regexp.MustCompile(`(?s)\{\{.*?\}\}|\{%.*?%\}|\{[a-z][a-z0-9_]*\}`)
)

// ValidWordsKey reports whether key has a key's shape: lowercase words of letters, digits and underscores joined by at
// least one dot, at most MaxWordsKeyLen.
func ValidWordsKey(key string) bool {
	return len(key) <= MaxWordsKeyLen && wordsKeyShape.MatchString(key)
}

// WordsPlaceholders are the holes of a text, sorted: each {name} T fills, and each Liquid {{ … }} and {% … %} a mail
// reads, spaces inside them ignored. A translation must keep the same holes as its English (nildatest.CheckWords).
func WordsPlaceholders(text string) []string {
	holes := wordsHole.FindAllString(text, -1)
	for i, h := range holes {
		holes[i] = strings.Join(strings.Fields(h), "")
	}
	sort.Strings(holes)
	return holes
}

// Words is a plugin's words, every language it ships, as LoadWords read them.
type Words struct {
	byLang map[string]map[string]string
	// whole are the languages whose file holds every key English has — the ones a page can say it is in.
	whole map[string]bool
}

// LoadWords reads every <language>.json in dir of fsys (an embed.FS, usually): a flat JSON object of key → text.
// It refuses en.json missing, a file name that is no lowercase language tag ("de", "pt-br", "es-419"), a key of another shape, a
// key twice in a file, an empty text, a text past MaxWordsTextBytes or not UTF-8, and more than MaxWordsLanguages
// languages. A key missing in a language other than English, or one English lacks, is not refused here — T falls back
// to the English — but nildatest.CheckWords fails on both.
func LoadWords(fsys fs.FS, dir string) (*Words, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("nilda: the words folder %q: %w", dir, err)
	}
	w := &Words{byLang: map[string]map[string]string{}}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || path.Ext(name) != ".json" {
			continue
		}
		lang := strings.TrimSuffix(name, ".json")
		if !wordsLangShape.MatchString(lang) {
			return nil, fmt.Errorf("nilda: %s/%s: %q is no lowercase language tag (\"de\", \"pt-br\")", dir, name, lang)
		}
		raw, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("nilda: %s/%s: %w", dir, name, err)
		}
		texts, err := readWordsFile(raw)
		if err != nil {
			return nil, fmt.Errorf("nilda: %s/%s: %w", dir, name, err)
		}
		w.byLang[lang] = texts
	}
	if _, ok := w.byLang[WordsSource]; !ok {
		return nil, fmt.Errorf("nilda: the words folder %q has no %s.json, the source every language is held to", dir, WordsSource)
	}
	if len(w.byLang) > MaxWordsLanguages {
		return nil, fmt.Errorf("nilda: %d languages in %q; at most %d, English included", len(w.byLang), dir, MaxWordsLanguages)
	}
	w.whole = map[string]bool{}
	for lang, texts := range w.byLang {
		whole := true
		for key := range w.byLang[WordsSource] {
			if _, ok := texts[key]; !ok {
				whole = false
				break
			}
		}
		w.whole[lang] = whole
	}
	return w, nil
}

// readWordsFile is one language's file: a flat object of key → text, each key once.
func readWordsFile(raw []byte) (map[string]string, error) {
	raw = bytes.TrimPrefix(raw, []byte("\ufeff")) // the byte-order mark some editors write first
	if !utf8.Valid(raw) {
		return nil, errors.New("not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("not a JSON object of key → text")
	}
	out := map[string]string{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		if !ValidWordsKey(key) {
			return nil, fmt.Errorf("%q is no key: lowercase words joined by dots (\"checkout.payment_declined\"), at most %d", key, MaxWordsKeyLen)
		}
		var text string
		if err := dec.Decode(&text); err != nil {
			return nil, fmt.Errorf("%q: its value is not a text: %w", key, err)
		}
		switch {
		case strings.TrimSpace(text) == "":
			return nil, fmt.Errorf("%q is empty", key)
		case len(text) > MaxWordsTextBytes:
			return nil, fmt.Errorf("%q is past %d bytes", key, MaxWordsTextBytes)
		case strings.ContainsRune(text, 0):
			return nil, fmt.Errorf("%q holds a NUL character", key)
		}
		if _, twice := out[key]; twice {
			return nil, fmt.Errorf("%q is in the file twice", key)
		}
		out[key] = text
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errors.New("not a JSON object of key → text")
	}
	if _, err := dec.Token(); err == nil {
		return nil, errors.New("something follows the object")
	}
	return out, nil
}

// MustLoadWords is LoadWords for a package variable: it panics on a folder LoadWords refuses, so a plugin with broken
// words fails at its first test, never on a buyer's page.
func MustLoadWords(fsys fs.FS, dir string) *Words {
	w, err := LoadWords(fsys, dir)
	if err != nil {
		panic(err)
	}
	return w
}

// wordsLanguages are the languages a locale is looked up in, most exact first: "zh-Hant-TW" reads "zh-hant-tw", then
// "zh-hant", then "zh"; "de_AT" reads "de-at", then "de". A header's list ("it-CH, de;q=0.9") is read tag by tag, in
// the order it is written; a tag it refuses (q=0) is skipped.
func wordsLanguages(locale string) []string {
	var out []string
	seen := map[string]bool{}
	for _, tag := range strings.Split(locale, ",") {
		tag, params, _ := strings.Cut(tag, ";")
		if refusedTag(params) {
			continue
		}
		l := wordsLang(tag)
		for l != "" && l != "*" {
			if !seen[l] {
				seen[l] = true
				out = append(out, l)
			}
			i := strings.LastIndexByte(l, '-')
			if i < 0 {
				break
			}
			l = l[:i]
		}
	}
	return out
}

// refusedTag is a header tag's parameters saying q=0: the browser does not want it.
func refusedTag(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(strings.TrimSpace(k), "q") {
			if q, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && q <= 0 {
				return true
			}
		}
	}
	return false
}

// wordsLang is a language as the files name it: lowercase, "-" between its parts.
func wordsLang(lang string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"))
}

// T is key's words in locale, with each {name} filled from args: the exact language ("pt-br"), else each shorter tag
// ("pt"), else the next tag of a header's list, else English, else the key itself — never blank, so a key no file has
// shows as itself on the page, which a test can see. A value is written with fmt's %v (nil as nothing); a {name} args
// does not hold stays as it is, a value is never read again for holes (one pass), and a mail's Liquid ({{ name }},
// {% if … %}) is left as written.
func (w *Words) T(locale, key string, args map[string]any) string {
	text, ok := w.lookup(locale, key)
	if !ok {
		return key
	}
	if len(args) == 0 || !strings.Contains(text, "{") {
		return text
	}
	// A Liquid hole ({{name}}, {% if %}) is matched whole, so it never names an argument and stays as written.
	return wordsHole.ReplaceAllStringFunc(text, func(hole string) string {
		v, ok := args[hole[1:len(hole)-1]]
		switch {
		case !ok:
			return hole
		case v == nil:
			return ""
		}
		return fmt.Sprint(v)
	})
}

func (w *Words) lookup(locale, key string) (string, bool) {
	for _, lang := range append(wordsLanguages(locale), WordsSource) {
		if t, ok := w.byLang[lang][key]; ok {
			return t, true
		}
	}
	return "", false
}

// Language is the language a page for locale is in: the first of T's languages whose file holds every key English
// has, else English — what a page's lang attribute says, so a screen reader reads the words in the language they are
// in. A sparse file (a regional one holding a few words of its own) is never the page's language: most of its words
// come from elsewhere.
func (w *Words) Language(locale string) string {
	for _, lang := range wordsLanguages(locale) {
		if w.whole[lang] {
			return lang
		}
	}
	return WordsSource
}

// English is key's English words: what a plugin writes where Core translates by the English text (an admin notice, a
// report's status), so its Go names the key and never the sentence. The key itself when en.json has none.
func (w *Words) English(key string) string {
	if t, ok := w.byLang[WordsSource][key]; ok {
		return t
	}
	return key
}

// Exact is key's words in exactly lang ("pt-BR" and "pt_br" name pt-br.json), with no fallback; ok is false when that
// language has none.
func (w *Words) Exact(lang, key string) (text string, ok bool) {
	text, ok = w.byLang[wordsLang(lang)][key]
	return text, ok
}

// HasKey reports whether en.json holds key.
func (w *Words) HasKey(key string) bool {
	_, ok := w.byLang[WordsSource][key]
	return ok
}

// InEveryLanguage is key's words in every language that has them, by language — for a field of the contract that is
// itself a per-language map (PaymentMethod.TestHint). Empty when English has none.
func (w *Words) InEveryLanguage(key string) map[string]string {
	out := map[string]string{}
	if !w.HasKey(key) {
		return out
	}
	for lang, texts := range w.byLang {
		if t, ok := texts[key]; ok {
			out[lang] = t
		}
	}
	return out
}

// Languages are the languages the words are in, sorted, English among them, each as its file names it ("pt-br").
func (w *Words) Languages() []string {
	out := make([]string, 0, len(w.byLang))
	for lang := range w.byLang {
		out = append(out, lang)
	}
	sort.Strings(out)
	return out
}

// Keys are every key of en.json, sorted.
func (w *Words) Keys() []string { return w.KeysIn(WordsSource) }

// KeysIn are every key of lang's file, sorted; none for a language the words are not in.
func (w *Words) KeysIn(lang string) []string {
	texts := w.byLang[wordsLang(lang)]
	out := make([]string, 0, len(texts))
	for k := range texts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ManifestTranslations is the part of plugin.json's `translations` block the words generate: for every key under
// "admin.", each other language's words keyed by the English, as Core looks a label up. Only a language Core reads
// there gets a block — a base language ("pt"), since Core reads a page's labels by the site's primary tag; a regional
// file's admin words ("pt-br") never reach plugin.json. A translation equal to its English is left out (Core shows the
// English anyway). It is an error for two admin keys with one English to say different words in a language (Core looks
// a label up by its English, so one English text has one translation), and for a text Core would refuse in the
// manifest: past MaxManifestTranslationLen characters, or holding a hidden character (a control, a direction mark, a
// soft hyphen — a joiner inside a Persian or Arabic word is fine).
func (w *Words) ManifestTranslations() (map[string]map[string]string, error) {
	en := w.byLang[WordsSource]
	byEnglish := map[string][]string{}
	for key, text := range en {
		if strings.HasPrefix(key, "admin.") {
			if err := manifestText(key, WordsSource, text); err != nil {
				return nil, err
			}
			byEnglish[text] = append(byEnglish[text], key)
		}
	}
	out := map[string]map[string]string{}
	for english, keys := range byEnglish {
		sort.Strings(keys)
		for lang, texts := range w.byLang {
			if lang == WordsSource || strings.Contains(lang, "-") {
				continue
			}
			var said, saidBy string
			for _, key := range keys {
				t, ok := texts[key]
				if !ok || t == english {
					continue
				}
				if err := manifestText(key, lang, t); err != nil {
					return nil, err
				}
				if said != "" && t != said {
					return nil, fmt.Errorf("nilda: %q is %q under %s and %q under %s in %s.json; Core looks a label up by its "+
						"English, so one English text has one translation", english, said, saidBy, t, key, lang)
				}
				said, saidBy = t, key
			}
			if said != "" {
				if out[lang] == nil {
					out[lang] = map[string]string{}
				}
				out[lang][english] = said
			}
		}
	}
	return out, nil
}

// manifestText refuses a text plugin.json's translations cannot carry, as Core would at install.
func manifestText(key, lang, text string) error {
	if n := utf8.RuneCountInString(text); n > MaxManifestTranslationLen {
		return fmt.Errorf("nilda: %s is %d characters in %s.json; plugin.json's translations take at most %d",
			key, n, lang, MaxManifestTranslationLen)
	}
	if hiddenRune(text) {
		return fmt.Errorf("nilda: %s in %s.json holds a hidden character (a control, a direction mark, a soft hyphen); "+
			"Core refuses it in plugin.json's translations", key, lang)
	}
	return nil
}

// EmailDefaults is a declared mail's default words by language, from its "mail.<templateKey>.subject", ".text" and
// ".html" keys — what plugin.json's `email_templates` entry carries as `defaults`. A language is there only with both
// its subject and its text. Empty when English has neither.
func (w *Words) EmailDefaults(templateKey string) map[string]EmailTemplateText {
	prefix := "mail." + templateKey + "."
	out := map[string]EmailTemplateText{}
	for lang, texts := range w.byLang {
		subject, okS := texts[prefix+"subject"]
		text, okT := texts[prefix+"text"]
		if !okS || !okT {
			continue
		}
		out[lang] = EmailTemplateText{Subject: subject, Text: text, HTML: texts[prefix+"html"]}
	}
	if _, ok := out[WordsSource]; !ok {
		return map[string]EmailTemplateText{}
	}
	return out
}
