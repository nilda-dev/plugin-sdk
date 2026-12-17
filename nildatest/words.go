package nildatest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// WordsCheck says where a plugin keeps its words and what CheckWords may let pass (v0.91.0).
type WordsCheck struct {
	// Root is the plugin's folder: its Go sources, its plugin.json and its translations folder. Default ".".
	Root string
	// Dir is the translations folder under Root. Default nilda.WordsDir.
	Dir string
	// Manifest is plugin.json under Root; "-" for a plugin with none. Default "plugin.json".
	Manifest string
	// Languages are the languages every key must be in. Default nilda.ShippedLanguages(). Every other file in Dir is
	// still held to the rest: its holes, its braces, no key English lacks.
	Languages []string
	// SameAsEnglish are keys whose words may equal the English: "shop.brand" in every language, "de:shop.cart" in
	// German only (a word German borrowed). A brand ("PayPal"), a code.
	SameAsEnglish []string
	// DynamicPrefixes are key prefixes the code builds at run time ("payment.refused." + code): no literal names such a
	// key, so the dead-word check leaves them be. Every key under one must still be in every language.
	DynamicPrefixes []string
	// KeyFuncs are functions or methods of the plugin's own that take a key, by name → the index (from 0) of the
	// argument that holds it: a wrapper like `func say(locale, key string) string` is {"say": 1}. A key passed there —
	// a literal, or a constant of the same package — is checked like one passed to T.
	KeyFuncs map[string]int
	// WordsVars are the names the plugin's *nilda.Words is reached by ("words" for words.T, p.words.T). Empty: a call
	// named T, English, InEveryLanguage or HasKey counts on any receiver, so a method of that name on another type
	// (cfg.HasKey("database.url")) is read as a key; name the variable here and only calls on it count.
	WordsVars []string
	// ScriptAllowed are non-test Go files (slash paths under Root) that may hold Arabic-script letters in a string or
	// rune literal, each with its reason: a language's own name in a picker, a digit table.
	ScriptAllowed map[string]string
	// KeepTranslations are languages of plugin.json's `translations` ("*" for every language) that may hold entries the
	// words do not generate, each with its reason: "en" mapping a raw choice value to its English label, "*" while a
	// plugin moves its labels into the words in slices. In any other language such an entry fails — an admin label
	// reworded in plugin.json but not in en.json leaves one behind. While a language is kept, an entry whose English
	// plugin.json no longer shows and no Go literal holds is only logged. A mail's `defaults` in a language the words
	// lack is held the same way.
	KeepTranslations map[string]string
}

// CheckWords holds a plugin's words to the format (nilda.Words) and fails t for each of:
//
//  1. a key missing in any of the Languages, or — in any language file — whose words are the English (unless
//     SameAsEnglish lets it), or that English does not have;
//  2. a text whose holes are not the English's ({ref}, a mail's {{ … }} and {% … %}), a brace that is no hole
//     ({orderRef}, { ref }), a {name} in a mail's words (Core's mail prints it as written) or Liquid outside them, and
//     a mail's subject past Core's 200 characters;
//  3. a key named in Go (words.T(locale, "…"), English, InEveryLanguage, HasKey, and each of KeyFuncs — a literal, or
//     a constant of the same package) that en.json does not hold, or that has no key's shape;
//  4. a key of en.json nothing uses — dead words: an "admin." key whose English plugin.json does not show and no Go
//     literal names; a "mail.<template>." key whose template plugin.json does not declare (or a part other than
//     subject, text, html; or a mail with a subject and no text); any other key no Go string literal equals, unless
//     it is under one of DynamicPrefixes; and a regional file's admin words whose base language has no file;
//  5. plugin.json's `translations`, or a mail's `defaults` in its `email_templates`, that differ from what the words
//     generate (nilda.Words.ManifestTranslations, EmailDefaults), or hold entries the words do not generate in a
//     language KeepTranslations does not name, or pass Core's bounds (languages, strings, bytes per language and in
//     all, characters, hidden characters), or a member named twice in one object anywhere in plugin.json.
//     NILDA_UPDATE_WORDS=1 writes each generated entry in place — an entry where it is, a new one after the last of
//     its object — in the file's own indentation and line ends: every other byte stays, the order of entries and a
//     mail's fields the SDK does not know included, and no entry is ever deleted;
//  6. a string or rune literal in non-test Go holding Arabic-script letters, unless its file is in ScriptAllowed: every
//     per-language table of sentences has its Persian and Arabic cells, so a translation hardcoded in Go cannot pass.
//
// What no scan can tell — English a buyer reads written into Go instead of a key, a key passed through a variable or a
// function KeyFuncs does not name — is the author's (nilda.Words).
func CheckWords(t testing.TB, c WordsCheck) {
	t.Helper()
	if c.Root == "" {
		c.Root = "."
	}
	if c.Dir == "" {
		c.Dir = nilda.WordsDir
	}
	if c.Manifest == "" {
		c.Manifest = "plugin.json"
	}
	langs := c.Languages
	if len(langs) == 0 {
		langs = nilda.ShippedLanguages()
	}
	c.Languages = make([]string, len(langs))
	for i, l := range langs {
		c.Languages[i] = wordsLang(l)
	}
	for name, arg := range c.KeyFuncs {
		if arg < 0 {
			t.Fatalf("WordsCheck.KeyFuncs[%q] is %d: the index of the argument that holds the key, from 0", name, arg)
		}
	}
	w, err := nilda.LoadWords(os.DirFS(c.Root), c.Dir)
	if err != nil {
		t.Fatalf("the words do not load: %v", err)
	}
	same := map[string]bool{}
	for _, s := range c.SameAsEnglish {
		if lang, key, ok := strings.Cut(s, ":"); ok {
			s = wordsLang(lang) + ":" + key
		}
		same[s] = true
	}
	keys := w.Keys()

	// 1: every key in every language.
	for _, lang := range c.Languages {
		if lang == nilda.WordsSource {
			continue
		}
		var missing []string
		for _, key := range keys {
			if _, ok := w.Exact(lang, key); !ok {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s/%s.json lacks %d key(s): %s", c.Dir, lang, len(missing), strings.Join(firstOf(missing, 20), ", "))
		}
	}
	// 1 and 2, in every file: no key English lacks, no English copied, the holes kept, no stray brace.
	for _, lang := range w.Languages() {
		var extra []string
		for _, key := range w.KeysIn(lang) {
			text, _ := w.Exact(lang, key)
			checkWordsText(t, c.Dir, lang, key, text)
			if !w.HasKey(key) {
				extra = append(extra, key)
				continue
			}
			if lang == nilda.WordsSource {
				continue
			}
			en := w.English(key)
			switch {
			case text == en && !same[key] && !same[lang+":"+key] && hasLetters(wordsHole.ReplaceAllString(en, "")):
				t.Errorf("%s/%s.json: %q is the English %q (a brand or a code? list %q or %q in SameAsEnglish)",
					c.Dir, lang, key, en, key, lang+":"+key)
			case !reflect.DeepEqual(nilda.WordsPlaceholders(text), nilda.WordsPlaceholders(en)):
				t.Errorf("%s/%s.json: %q has the holes %v; the English has %v", c.Dir, lang, key,
					nilda.WordsPlaceholders(text), nilda.WordsPlaceholders(en))
			}
		}
		if len(extra) > 0 {
			t.Errorf("%s/%s.json has %d key(s) %s.json does not (a key starts in English): %s", c.Dir, lang, len(extra),
				nilda.WordsSource, strings.Join(firstOf(extra, 20), ", "))
		}
		if base, _, regional := strings.Cut(lang, "-"); regional {
			if !hasLanguage(w, base) {
				for _, key := range w.KeysIn(lang) {
					if strings.HasPrefix(key, "admin.") {
						t.Errorf("%s/%s.json has admin words and there is no %s.json: Core reads admin labels by the "+
							"base language, so they never reach plugin.json", c.Dir, lang, base)
						break
					}
				}
			}
		}
	}

	// 3 and 6: what the Go sources name and hold.
	scan := scanWordsSources(t, c.Root, c.KeyFuncs, c.WordsVars)
	var unknown []string
	for key, at := range scan.named {
		switch {
		case !nilda.ValidWordsKey(key):
			t.Errorf("%s names %q as a key: a key is lowercase words joined by dots, never a sentence", at, key)
		case !w.HasKey(key):
			unknown = append(unknown, fmt.Sprintf("%q (%s)", key, at))
		}
	}
	if len(unknown) > 0 {
		t.Errorf("%d key(s) named in Go are not in %s/%s.json: %s", len(unknown), c.Dir, nilda.WordsSource,
			strings.Join(firstOf(unknown, 20), ", "))
	}
	for _, at := range scan.script {
		file, _, _ := strings.Cut(at, ":")
		if _, ok := c.ScriptAllowed[file]; !ok {
			t.Errorf("%s: a literal holds Arabic-script letters — a translation belongs in %s/, never in Go "+
				"(a language's own name? list the file in ScriptAllowed with its reason)", at, c.Dir)
		}
	}

	// plugin.json: what it shows, the mails it declares.
	var raw []byte
	man := manifestWords{shown: map[string]bool{}}
	manifestPath := filepath.Join(c.Root, c.Manifest)
	if c.Manifest != "-" {
		if raw, err = os.ReadFile(manifestPath); err != nil {
			t.Fatalf("%s: %v (a plugin with none says Manifest: \"-\")", manifestPath, err)
		}
		if dup := duplicateMember(raw); dup != "" {
			t.Fatalf("%s names %s twice in one object; Core reads the last, this check cannot tell which you meant — "+
				"keep one", c.Manifest, dup)
		}
		if man, err = readManifestWords(raw); err != nil {
			t.Fatalf("%s: %v", manifestPath, err)
		}
	}

	// 4: dead words.
	mailParts := map[string]map[string]bool{}
	for _, key := range keys {
		if !strings.HasPrefix(key, "mail.") {
			continue
		}
		tpl, part, _ := strings.Cut(strings.TrimPrefix(key, "mail."), ".")
		if part != "subject" && part != "text" && part != "html" {
			t.Errorf("%s/%s.json: %q is no part of a mail: mail.<template>.subject, .text or .html", c.Dir, nilda.WordsSource, key)
			continue
		}
		if mailParts[tpl] == nil {
			mailParts[tpl] = map[string]bool{}
		}
		mailParts[tpl][part] = true
	}
	for tpl, parts := range mailParts {
		if !parts["subject"] || !parts["text"] {
			t.Errorf("%s/%s.json: the mail %q needs both mail.%s.subject and mail.%s.text", c.Dir, nilda.WordsSource, tpl, tpl, tpl)
		}
	}
	var dead []string
	for _, key := range keys {
		if _, ok := scan.named[key]; ok || scan.literal[key] || hasPrefix(key, c.DynamicPrefixes) {
			continue
		}
		if strings.HasPrefix(key, "admin.") && man.shown[w.English(key)] {
			continue
		}
		if tpl, _, _ := strings.Cut(strings.TrimPrefix(key, "mail."), "."); strings.HasPrefix(key, "mail.") && man.declared(tpl) {
			continue
		}
		dead = append(dead, key)
	}
	if len(dead) > 0 {
		t.Errorf("%d key(s) of %s/%s.json nothing uses — no Go literal names it, plugin.json shows no admin key's English "+
			"and declares no mail key's template (dead words; a key built at run time: list its prefix in DynamicPrefixes; "+
			"a wrapper that takes keys: name it in KeyFuncs): %s", len(dead), c.Dir, nilda.WordsSource,
			strings.Join(firstOf(dead, 20), ", "))
	}

	// 5: plugin.json as the words generate it.
	if c.Manifest == "-" {
		return
	}
	generated, err := w.ManifestTranslations()
	if err != nil {
		t.Fatal(err)
	}
	kept := func(lang string) bool {
		for k := range c.KeepTranslations {
			if k == "*" || wordsLang(k) == wordsLang(lang) {
				return true
			}
		}
		return false
	}
	var stale, strays, orphans []string
	edits := map[string]map[string]string{} // language → English → the words, for each entry that is not as generated
	merged := map[string]map[string]string{}
	for lang, entries := range man.translations {
		merged[lang] = map[string]string{}
		for english, said := range entries {
			merged[lang][english] = said
			if _, ok := generated[lang][english]; ok {
				continue
			}
			switch {
			case !kept(lang):
				strays = append(strays, fmt.Sprintf("%s %q", lang, english))
			case !man.shown[english] && !scan.literal[english]:
				orphans = append(orphans, fmt.Sprintf("%s %q", lang, english))
			}
		}
	}
	for lang, entries := range generated {
		for english, said := range entries {
			if old, ok := merged[lang][english]; ok && old == said {
				continue
			}
			stale = append(stale, fmt.Sprintf("%s %q", lang, english))
			if merged[lang] == nil {
				merged[lang] = map[string]string{}
			}
			merged[lang][english] = said
			if edits[lang] == nil {
				edits[lang] = map[string]string{}
			}
			edits[lang][english] = said
		}
	}
	checkManifestBounds(t, c.Manifest, merged)
	if len(orphans) > 0 {
		t.Logf("%s keeps %d translation(s) whose English it no longer shows and no Go literal holds (kept by "+
			"KeepTranslations; once the language is no longer kept they fail): %s", c.Manifest, len(orphans),
			strings.Join(firstOf(orphans, 20), ", "))
	}
	var mailStale []mailEdit
	for i, tpl := range man.templates {
		want := w.EmailDefaults(tpl.Key)
		if len(want) == 0 {
			continue
		}
		for lang := range tpl.Defaults {
			if _, ok := want[lang]; !ok && !kept(lang) {
				strays = append(strays, fmt.Sprintf("the mail %s's defaults in %s", tpl.Key, lang))
			}
		}
		for lang, text := range want {
			old := tpl.Defaults[lang]
			fields := map[string]string{}
			if old.Subject != text.Subject {
				fields["subject"] = text.Subject
			}
			if old.Text != text.Text {
				fields["text"] = text.Text
			}
			switch {
			case text.HTML != "" && old.HTML != text.HTML:
				fields["html"] = text.HTML
			case text.HTML == "" && old.HTML != "":
				// The words own this mail's subject and text and have no html: the html there is older words, which
				// every mail client that reads HTML would show. The rewrite never deletes it, so it is named.
				strays = append(strays, fmt.Sprintf("the mail %s's html in %s (the words have no mail.%s.html: add it, "+
					"or remove the html by hand)", tpl.Key, lang, tpl.Key))
			}
			if len(fields) > 0 {
				mailStale = append(mailStale, mailEdit{template: i, key: tpl.Key, lang: lang, fields: fields})
			}
		}
	}
	if len(strays) > 0 {
		t.Errorf("%s holds %d entries the words do not generate (an admin label reworded in one place only? a "+
			"language kept by hand: list it in KeepTranslations with its reason; the rewrite never deletes them): %s",
			c.Manifest, len(strays), strings.Join(firstOf(strays, 20), ", "))
	}
	if os.Getenv("NILDA_UPDATE_WORDS") == "1" && (len(stale) > 0 || len(mailStale) > 0) {
		out, err := rewriteManifestWords(raw, edits, mailStale)
		if err != nil {
			t.Fatalf("%s: %v; nothing was written", manifestPath, err)
		}
		if err := os.WriteFile(manifestPath, out, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if len(stale) > 0 {
		t.Errorf("%s's translations are not what %s/ generates (%s); run NILDA_UPDATE_WORDS=1 go test -run %s",
			c.Manifest, c.Dir, strings.Join(firstOf(stale, 10), ", "), t.Name())
	}
	if len(mailStale) > 0 {
		var names []string
		for _, m := range mailStale {
			names = append(names, m.key+" "+m.lang)
		}
		t.Errorf("%s's email_templates defaults are not what %s/ generates (%s); run NILDA_UPDATE_WORDS=1 go test -run %s",
			c.Manifest, c.Dir, strings.Join(firstOf(names, 10), ", "), t.Name())
	}
}

// wordsHole is nilda's own hole: a {name} T fills, a mail's Liquid {{ … }} and {% … %}. words_test.go holds the two
// to the same holes.
var wordsHole = regexp.MustCompile(`(?s)\{\{.*?\}\}|\{%.*?%\}|\{[a-z][a-z0-9_]*\}`)

// checkWordsText holds one text to the holes its namespace may have: Liquid in a mail's words only, a {name} in every
// other word, no brace that is neither, and a mail's subject within Core's bound.
func checkWordsText(t testing.TB, dir, lang, key, text string) {
	t.Helper()
	mail := strings.HasPrefix(key, "mail.")
	if mail && strings.HasSuffix(key, ".html") {
		text = styleBody.ReplaceAllString(text, "") // a mail's <style> block is CSS, braces and all
	}
	for _, hole := range wordsHole.FindAllString(text, -1) {
		liquid := strings.HasPrefix(hole, "{{") || strings.HasPrefix(hole, "{%")
		switch {
		case strings.HasPrefix(key, "admin."):
			t.Errorf("%s/%s.json: %q holds %s; Core looks an admin label up by its exact English, so it holds no hole",
				dir, lang, key, hole)
		case mail && !liquid:
			t.Errorf("%s/%s.json: %q holds %s; a mail's words are Liquid — write {{ %s }}, or Core's mail prints it as written",
				dir, lang, key, hole, strings.Trim(hole, "{}"))
		case !mail && liquid:
			t.Errorf("%s/%s.json: %q holds the Liquid %s; only a mail's words (mail.…) are Liquid — T fills {name}",
				dir, lang, key, hole)
		}
	}
	if rest := wordsHole.ReplaceAllString(text, ""); strings.ContainsAny(rest, "{}") {
		t.Errorf("%s/%s.json: %q holds a brace that is no hole; a hole is {name} in lowercase letters, digits and "+
			"underscores (or a mail's {{ … }}): %q", dir, lang, key, text)
	}
	if strings.HasSuffix(key, ".subject") && mail && utf8.RuneCountInString(text) > nilda.MaxManifestEmailSubjectLen {
		t.Errorf("%s/%s.json: %q is %d characters; a mail's subject is at most %d", dir, lang, key,
			utf8.RuneCountInString(text), nilda.MaxManifestEmailSubjectLen)
	}
}

// checkManifestBounds holds plugin.json's translations, as they would be written, to what Core takes at install.
func checkManifestBounds(t testing.TB, manifest string, merged map[string]map[string]string) {
	t.Helper()
	if len(merged) > nilda.MaxManifestTranslationLocales {
		t.Errorf("%s's translations would carry %d languages; Core takes at most %d (an empty one counts)", manifest,
			len(merged), nilda.MaxManifestTranslationLocales)
	}
	total := 0
	for lang, entries := range merged {
		if len(entries) > nilda.MaxManifestTranslationStrings {
			t.Errorf("%s's translations would carry %d strings in %s; Core takes at most %d", manifest, len(entries), lang,
				nilda.MaxManifestTranslationStrings)
		}
		size := 0
		for english, said := range entries {
			size += len(english) + len(said)
		}
		if size > nilda.MaxManifestTranslationLocaleBytes {
			t.Errorf("%s's translations would carry %d bytes in %s; Core takes at most %d", manifest, size, lang,
				nilda.MaxManifestTranslationLocaleBytes)
		}
		total += size
	}
	if total > nilda.MaxManifestTranslationBytes {
		t.Errorf("%s's translations would carry %d bytes in all; Core takes at most %d", manifest, total,
			nilda.MaxManifestTranslationBytes)
	}
}

func wordsLang(lang string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"))
}

func hasLanguage(w *nilda.Words, lang string) bool {
	for _, l := range w.Languages() {
		if l == lang {
			return true
		}
	}
	return false
}

// manifestWords is what CheckWords reads in plugin.json: every text it shows (outside `translations` and the mails'
// `defaults`), its translations, and its mails with their defaults, in file order.
type manifestWords struct {
	shown        map[string]bool
	translations map[string]map[string]string
	templates    []struct {
		Key      string                             `json:"key"`
		Defaults map[string]nilda.EmailTemplateText `json:"defaults"`
	}
}

func (m manifestWords) declared(tpl string) bool {
	for _, t := range m.templates {
		if t.Key == tpl {
			return true
		}
	}
	return false
}

func readManifestWords(raw []byte) (manifestWords, error) {
	m := manifestWords{shown: map[string]bool{}}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return m, err
	}
	for k, v := range doc {
		var val any
		if err := json.Unmarshal(v, &val); err != nil {
			return m, err
		}
		switch k {
		case "translations":
			if err := json.Unmarshal(v, &m.translations); err != nil {
				return m, fmt.Errorf("translations: %w", err)
			}
		case "email_templates":
			if err := json.Unmarshal(v, &m.templates); err != nil {
				return m, fmt.Errorf("email_templates: %w", err)
			}
			list, _ := val.([]any)
			for _, tpl := range list {
				fields, _ := tpl.(map[string]any)
				for name, f := range fields {
					if name != "defaults" {
						collectStrings(f, m.shown)
					}
				}
			}
		default:
			collectStrings(val, m.shown)
		}
	}
	return m, nil
}

func collectStrings(v any, into map[string]bool) {
	switch x := v.(type) {
	case string:
		into[x] = true
	case []any:
		for _, e := range x {
			collectStrings(e, into)
		}
	case map[string]any:
		for _, e := range x {
			collectStrings(e, into)
		}
	}
}

// duplicateMember names the first member a JSON object of raw holds twice (`"translations" "de" "Orders"`), "" when
// none.
func duplicateMember(raw []byte) string {
	type frame struct {
		object  bool
		names   map[string]bool
		path    string
		wantKey bool
		last    string
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var stack []*frame
	closed := func() {
		stack = stack[:len(stack)-1]
		if n := len(stack); n > 0 && stack[n-1].object {
			stack[n-1].wantKey = true
		}
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		var top *frame
		if n := len(stack); n > 0 {
			top = stack[n-1]
		}
		if top != nil && top.object && top.wantKey {
			if tok == json.Delim('}') {
				closed()
				continue
			}
			name, _ := tok.(string)
			if top.names[name] {
				return strings.TrimSpace(top.path + " " + strconv.Quote(name))
			}
			top.names[name], top.last, top.wantKey = true, name, false
			continue
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			path := ""
			if top != nil {
				path = top.path + " []"
				if top.object {
					path = top.path + " " + strconv.Quote(top.last)
				}
			}
			stack = append(stack, &frame{object: tok == json.Delim('{'), names: map[string]bool{},
				path: strings.TrimSpace(path), wantKey: true})
		case json.Delim(']'):
			closed()
		default:
			if top != nil && top.object {
				top.wantKey = true
			}
		}
	}
}

// mailEdit is one language of one mail's defaults to write: the fields the words own and that differ.
type mailEdit struct {
	template  int
	key, lang string
	fields    map[string]string
}

// mailFields is the order a mail's fields are written in when they are new.
var mailFields = []string{"subject", "text", "html"}

// rewriteManifestWords writes the generated entries into plugin.json, each where it is or after the last of its
// object: the mails' defaults first (last template first, so the earlier ones stay where they are), then the
// translations. Nothing it does not write moves.
func rewriteManifestWords(raw []byte, edits map[string]map[string]string, mails []mailEdit) ([]byte, error) {
	j := jsonFile{raw: raw, unit: "  "}
	top := bytes.IndexByte(raw, '{')
	if top < 0 {
		return nil, errors.New("not a JSON object")
	}
	if members, _, err := jsonObject(raw, top); err == nil && len(members) > 0 {
		if in, ok := keyIndent(raw, members[0].keyStart); ok && in != "" {
			j.unit = in
		}
	}
	sort.SliceStable(mails, func(a, b int) bool {
		if mails[a].template != mails[b].template {
			return mails[a].template > mails[b].template
		}
		return mails[a].lang < mails[b].lang
	})
	for _, m := range mails {
		list, err := j.member(top, "email_templates")
		if err != nil {
			return nil, err
		}
		starts, err := jsonArrayElements(j.raw, list.valStart)
		if err != nil {
			return nil, err
		}
		if m.template >= len(starts) || j.raw[starts[m.template]] != '{' {
			return nil, fmt.Errorf("email_templates[%d] is not an object", m.template)
		}
		defaults, err := j.object(starts[m.template], "defaults")
		if err != nil {
			return nil, err
		}
		lang, err := j.object(defaults, m.lang)
		if err != nil {
			return nil, err
		}
		var names []string
		values := map[string]any{}
		for _, f := range mailFields {
			if v, ok := m.fields[f]; ok {
				names, values[f] = append(names, f), v
			}
		}
		if err := j.setMembers(lang, names, values); err != nil {
			return nil, err
		}
	}
	langs := make([]string, 0, len(edits))
	for lang := range edits {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		translations, err := j.object(top, "translations")
		if err != nil {
			return nil, err
		}
		block, err := j.object(translations, lang)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(edits[lang]))
		values := map[string]any{}
		for english, said := range edits[lang] {
			names, values[english] = append(names, english), said
		}
		sort.Strings(names)
		if err := j.setMembers(block, names, values); err != nil {
			return nil, err
		}
	}
	if !json.Valid(j.raw) {
		return nil, errors.New("the rewrite would not be valid JSON")
	}
	return j.raw, nil
}

// jsonFile is plugin.json being written in place, and one level of its indentation (its first member's, "  " for a
// file with none).
type jsonFile struct {
	raw  []byte
	unit string
}

// member is the object's member name; an error when it has none.
func (j *jsonFile) member(obj int, name string) (jsonMember, error) {
	members, _, err := jsonObject(j.raw, obj)
	if err != nil {
		return jsonMember{}, err
	}
	for _, m := range members {
		if m.name == name {
			return m, nil
		}
	}
	return jsonMember{}, fmt.Errorf("no %q", name)
}

// object is where the object under the member name of the object at obj starts, written as {} first when there is
// none (or it is null); an error when it is there and is something else.
func (j *jsonFile) object(obj int, name string) (int, error) {
	m, err := j.member(obj, name)
	if err != nil || bytes.HasPrefix(j.raw[m.valStart:], []byte("null")) {
		if err := j.setMembers(obj, []string{name}, map[string]any{name: json.RawMessage("{}")}); err != nil {
			return 0, err
		}
		if m, err = j.member(obj, name); err != nil {
			return 0, err
		}
	}
	if j.raw[m.valStart] != '{' {
		return 0, fmt.Errorf("%q is not an object", name)
	}
	return m.valStart, nil
}

// setMembers writes values into the object whose '{' is raw[start]: a member that is there gets its value in place, a
// new one goes after the last member, in the order names gives, in the indentation and line end of the object's own
// members (none in a one-line object). An empty object takes its style from the line it is on: on a line of its own
// key, one member a line; inside a one-line object, one line. Every other byte stays as it was.
func (j *jsonFile) setMembers(start int, names []string, values map[string]any) error {
	members, end, err := jsonObject(j.raw, start)
	if err != nil {
		return err
	}
	braceIndent := lineIndent(j.raw, start)
	nl := lineEnd(j.raw, start)
	indent, multiline := "", false
	for _, m := range members {
		if in, ok := keyIndent(j.raw, m.keyStart); ok {
			indent, multiline = in, true
			break
		}
	}
	if len(members) == 0 {
		// The '{' ends a line that starts with its own key (or is the file's own first): one member a line.
		ownLine := len(bytes.TrimSpace(j.raw[:start])) == 0
		if ks := bytes.LastIndexByte(j.raw[:start], '\n'); !ownLine && ks >= 0 {
			ownLine = bytes.HasPrefix(bytes.TrimLeft(j.raw[ks+1:start], " \t"), []byte(`"`))
		}
		indent, multiline = braceIndent+j.unit, ownLine && bytes.Contains(j.raw, []byte("\n"))
	}
	have := map[string]bool{}
	for _, m := range members {
		have[m.name] = true
	}
	type cut struct {
		from, to int
		with     []byte
	}
	var cuts []cut
	var add bytes.Buffer
	n := 0
	for _, name := range names {
		if have[name] {
			continue
		}
		body, err := encodeJSON(values[name])
		if err != nil {
			return err
		}
		key, err := encodeJSON(name)
		if err != nil {
			return err
		}
		if len(members) > 0 || n > 0 {
			add.WriteByte(',')
		}
		if multiline {
			add.WriteString(nl + indent + string(key) + ": ")
		} else {
			add.Write(key)
			add.WriteByte(':')
		}
		add.Write(body)
		n++
	}
	if n > 0 {
		if len(members) == 0 {
			closing := "}"
			if multiline {
				closing = nl + braceIndent + "}"
			}
			cuts = append(cuts, cut{start, end + 1, append(append([]byte("{"), add.Bytes()...), closing...)})
		} else {
			last := members[len(members)-1]
			cuts = append(cuts, cut{last.valEnd, last.valEnd, add.Bytes()})
		}
	}
	for i := len(members) - 1; i >= 0; i-- {
		m := members[i]
		v, ok := values[m.name]
		if !ok {
			continue
		}
		body, err := encodeJSON(v)
		if err != nil {
			return err
		}
		cuts = append(cuts, cut{m.valStart, m.valEnd, body})
	}
	// Last first, so each cut's offsets are still the file's.
	sort.SliceStable(cuts, func(a, b int) bool { return cuts[a].from > cuts[b].from })
	for _, c := range cuts {
		j.raw = splice(j.raw, c.from, c.to, c.with)
	}
	return nil
}

// lineEnd is the line end of the line holding raw[i]: "\r\n" or "\n" as that line has it, the file's first one for a
// last line with none.
func lineEnd(raw []byte, i int) string {
	at := bytes.IndexByte(raw[i:], '\n')
	if at < 0 {
		at = bytes.IndexByte(raw, '\n')
		if at < 0 {
			return "\n"
		}
	} else {
		at += i
	}
	if at > 0 && raw[at-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// encodeJSON is one value the rewrite writes: a text, a name, or an empty object {} it fills member by member after —
// never a whole block, so nothing it did not mean to write is re-encoded. "&", "<" and ">" are written as they are.
func encodeJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// jsonMember is one member of a JSON object in a file: where its key starts, and its value's bytes
// [valStart, valEnd).
type jsonMember struct {
	name                       string
	keyStart, valStart, valEnd int
}

// jsonObject reads the object whose '{' is raw[start]: its members, and the index of its closing '}'.
func jsonObject(raw []byte, start int) ([]jsonMember, int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw[start:]))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, 0, errors.New("not a JSON object")
	}
	var members []jsonMember
	for dec.More() {
		before := start + int(dec.InputOffset())
		tok, err := dec.Token()
		if err != nil {
			return nil, 0, err
		}
		name, _ := tok.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, 0, err
		}
		end := start + int(dec.InputOffset())
		members = append(members, jsonMember{
			name:     name,
			keyStart: before + bytes.IndexByte(raw[before:], '"'),
			valStart: end - len(v),
			valEnd:   end,
		})
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, 0, errors.New("not a JSON object")
	}
	return members, start + int(dec.InputOffset()) - 1, nil
}

// jsonArrayElements are the indexes where each element of the array whose '[' is raw[start] begins.
func jsonArrayElements(raw []byte, start int) ([]int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw[start:]))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, errors.New("not a JSON array")
	}
	var starts []int
	for dec.More() {
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		starts = append(starts, start+int(dec.InputOffset())-len(v))
	}
	return starts, nil
}

// lineIndent is the blanks the line holding raw[i] starts with.
func lineIndent(raw []byte, i int) string {
	ls := bytes.LastIndexByte(raw[:i], '\n') + 1
	j := ls
	for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t') {
		j++
	}
	return string(raw[ls:j])
}

// keyIndent is the indentation of a key that starts its own line, and whether it does (false in a minified file).
func keyIndent(raw []byte, keyStart int) (string, bool) {
	ls := bytes.LastIndexByte(raw[:keyStart], '\n')
	if ls < 0 {
		return "", false
	}
	before := raw[ls+1 : keyStart]
	if len(bytes.Trim(before, " \t")) > 0 {
		return "", false
	}
	return string(before), true
}

func splice(raw []byte, from, to int, with []byte) []byte {
	out := make([]byte, 0, len(raw)-(to-from)+len(with))
	out = append(out, raw[:from]...)
	out = append(out, with...)
	return append(out, raw[to:]...)
}

// wordsScan is what the Go sources say about the words: each key named where a key is taken (key → where), every
// string literal, and where a literal holds Arabic-script letters.
type wordsScan struct {
	named   map[string]string
	literal map[string]bool
	script  []string
}

// scanWordsSources reads every non-test Go file under root, a package (a folder) at a time, so a key a call takes
// through a constant of the same package is read as the constant's text.
func scanWordsSources(t testing.TB, root string, keyFuncs map[string]int, wordsVars []string) wordsScan {
	t.Helper()
	takes := map[string]int{"T": 1, "English": 0, "InEveryLanguage": 0, "HasKey": 0}
	for name, arg := range keyFuncs {
		takes[name] = arg
	}
	vars := map[string]bool{}
	for _, v := range wordsVars {
		vars[v] = true
	}
	s := wordsScan{named: map[string]string{}, literal: map[string]bool{}}
	fset := token.NewFileSet()
	type file struct {
		rel string
		ast *ast.File
	}
	byDir := map[string][]file{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "vendor" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		byDir[filepath.Dir(p)] = append(byDir[filepath.Dir(p)], file{filepath.ToSlash(rel), f})
		return nil
	})
	if err != nil {
		t.Fatalf("reading the Go sources under %s: %v", root, err)
	}
	for _, files := range byDir {
		// The package's own constants — declared at the top level of a file, each holding one string literal — by name.
		// A variable is no constant, and a name declared in a function is that function's own (localNames).
		consts := map[string]string{}
		for _, f := range files {
			for _, decl := range f.ast.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Names) != len(vs.Values) {
						continue
					}
					for i, name := range vs.Names {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if v, err := strconv.Unquote(lit.Value); err == nil {
								consts[name.Name] = v
							}
						}
					}
				}
			}
		}
		for _, f := range files {
			for _, decl := range f.ast.Decls {
				var locals map[string]bool // the names the function being read declares: its parameters, its own vars
				if fn, ok := decl.(*ast.FuncDecl); ok {
					locals = localNames(fn)
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.CallExpr:
						var name string
						switch fn := x.Fun.(type) {
						case *ast.SelectorExpr:
							name = fn.Sel.Name
							if _, own := keyFuncs[name]; !own && len(vars) > 0 && !vars[receiverName(fn.X)] {
								return true
							}
						case *ast.Ident:
							if _, own := keyFuncs[fn.Name]; own {
								name = fn.Name
							}
						}
						arg, ok := takes[name]
						if !ok || len(x.Args) <= arg {
							return true
						}
						var key string
						switch a := x.Args[arg].(type) {
						case *ast.BasicLit:
							if a.Kind != token.STRING {
								return true
							}
							v, err := strconv.Unquote(a.Value)
							if err != nil {
								return true
							}
							key = v
						case *ast.Ident:
							v, ok := consts[a.Name]
							if !ok || locals[a.Name] {
								return true
							}
							key = v
						default:
							return true
						}
						if _, seen := s.named[key]; !seen {
							s.named[key] = fmt.Sprintf("%s:%d", f.rel, fset.Position(x.Args[arg].Pos()).Line)
						}
					case *ast.BasicLit:
						if x.Kind != token.STRING && x.Kind != token.CHAR {
							return true
						}
						v, err := strconv.Unquote(x.Value)
						if err != nil {
							return true
						}
						if x.Kind == token.STRING {
							s.literal[v] = true
						}
						if hasArabicScript(v) {
							s.script = append(s.script, fmt.Sprintf("%s:%d", f.rel, fset.Position(x.Pos()).Line))
						}
					}
					return true
				})
			}
		}
	}
	sort.Strings(s.script)
	return s
}

// localNames are the names a function declares — its receiver, parameters and results, and every name declared inside
// it, a closure's included: a key passed by one of these names is the function's own value, never a package constant.
func localNames(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	fields := func(list *ast.FieldList) {
		if list == nil {
			return
		}
		for _, f := range list.List {
			for _, n := range f.Names {
				names[n.Name] = true
			}
		}
	}
	fields(fn.Recv)
	fields(fn.Type.Params)
	fields(fn.Type.Results)
	if fn.Body == nil {
		return names
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						names[id.Name] = true
					}
				}
			}
		case *ast.ValueSpec:
			for _, id := range x.Names {
				names[id.Name] = true
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{x.Key, x.Value} {
				if id, ok := e.(*ast.Ident); ok && x.Tok == token.DEFINE {
					names[id.Name] = true
				}
			}
		case *ast.FuncLit:
			fields(x.Type.Params)
			fields(x.Type.Results)
		}
		return true
	})
	return names
}

// receiverName is the last name of a call's receiver: words for words.T, words for p.words.T.
func receiverName(x ast.Expr) string {
	switch r := x.(type) {
	case *ast.Ident:
		return r.Name
	case *ast.SelectorExpr:
		return r.Sel.Name
	}
	return ""
}

// hasLetters is whether s holds a letter: a text that is only holes, tags and punctuation says the same in every
// language.
func hasLetters(s string) bool {
	s = htmlTag.ReplaceAllString(s, "")
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

var (
	htmlTag   = regexp.MustCompile(`<[^>]*>`)
	styleBody = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
)

func hasArabicScript(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Arabic, r) {
			return true
		}
	}
	return false
}

func hasPrefix(key string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

func firstOf(xs []string, n int) []string {
	sort.Strings(xs)
	if len(xs) > n {
		return append(xs[:n:n], fmt.Sprintf("… and %d more", len(xs)-n))
	}
	return xs
}
