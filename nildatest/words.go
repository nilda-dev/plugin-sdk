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
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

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
	// Languages are the languages every key must be in. Default nilda.ShippedLanguages().
	Languages []string
	// SameAsEnglish are keys whose words may equal the English: "shop.brand" in every language, "de:shop.cart" in
	// German only (a word German borrowed). A brand ("PayPal"), a code.
	SameAsEnglish []string
	// DynamicPrefixes are key prefixes the code builds at run time ("payment.refused." + code): no literal names such a
	// key, so the dead-word check leaves them be. Every key under one must still be in every language.
	DynamicPrefixes []string
	// KeyFuncs are functions or methods of the plugin's own that take a key, by name → the index of the argument that
	// holds it: a wrapper like `func say(locale, key string) string` is {"say": 1}. A literal passed there is checked
	// like one passed to T.
	KeyFuncs map[string]int
	// ScriptAllowed are non-test Go files (slash paths under Root) that may hold Arabic-script letters in a string or
	// rune literal, each with its reason: a language's own name in a picker, a digit table.
	ScriptAllowed map[string]string
	// KeepTranslations are languages of plugin.json's `translations` ("*" for every language) that may hold entries the
	// words do not generate, each with its reason: "en" mapping a raw choice value to its English label, "*" while a
	// plugin moves its labels into the words in slices. In any other language such an entry fails — an admin label
	// reworded in plugin.json but not in en.json leaves one behind. A mail's `defaults` in a language the words lack is
	// held the same way.
	KeepTranslations map[string]string
}

// CheckWords holds a plugin's words to the format (nilda.Words) and fails t for each of:
//
//  1. a key missing in any of the Languages, whose words there are the English (unless SameAsEnglish lets it), or
//     that a language has and English does not;
//  2. a translation whose placeholders ({ref}, a mail's {{ … }} and {% … %}) are not the English's;
//  3. a key named in Go (words.T(locale, "…"), English("…"), InEveryLanguage("…"), HasKey("…"), and each of
//     KeyFuncs) that en.json does not hold, or that has no key's shape;
//  4. a key of en.json nothing uses — dead words: an "admin." key whose English plugin.json does not show and no Go
//     literal names; a "mail.<template>." key whose template plugin.json does not declare (or a part other than
//     subject, text, html; or a mail with a subject and no text); any other key no Go string literal equals, unless
//     it is under one of DynamicPrefixes;
//  5. plugin.json's `translations`, or a mail's `defaults` in its `email_templates`, that differ from what the words
//     generate (nilda.Words.ManifestTranslations, EmailDefaults), or hold entries the words do not generate in a
//     language KeepTranslations does not name, or pass Core's bounds (languages, strings per language).
//     NILDA_UPDATE_WORDS=1 writes the generated entries in place, in the file's own indentation; it never deletes an
//     entry and never touches the rest of the file;
//  6. a string or rune literal in non-test Go holding Arabic-script letters, unless its file is in ScriptAllowed: every
//     per-language table of sentences has its Persian and Arabic cells, so a translation hardcoded in Go cannot pass.
//
// What no scan can tell — English a buyer reads written into Go instead of a key, a key passed through a variable to a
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
	if len(c.Languages) == 0 {
		c.Languages = nilda.ShippedLanguages()
	}
	for i, l := range c.Languages {
		c.Languages[i] = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(l), "_", "-"))
	}
	w, err := nilda.LoadWords(os.DirFS(c.Root), c.Dir)
	if err != nil {
		t.Fatalf("the words do not load: %v", err)
	}
	same := setOf(c.SameAsEnglish)
	keys := w.Keys()

	// 1 and 2: every key in every language, its holes kept; no key English lacks.
	for _, lang := range c.Languages {
		if lang == nilda.WordsSource {
			continue
		}
		var missing []string
		for _, key := range keys {
			en := w.English(key)
			text, ok := w.Text(lang, key)
			switch {
			case !ok:
				missing = append(missing, key)
			case text == en && !same[key] && !same[lang+":"+key]:
				t.Errorf("%s/%s.json: %q is the English %q (a brand or a code? list %q or %q in SameAsEnglish)",
					c.Dir, lang, key, en, key, lang+":"+key)
			case !reflect.DeepEqual(nilda.WordsPlaceholders(text), nilda.WordsPlaceholders(en)):
				t.Errorf("%s/%s.json: %q has the holes %v; the English has %v", c.Dir, lang, key,
					nilda.WordsPlaceholders(text), nilda.WordsPlaceholders(en))
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s/%s.json lacks %d key(s): %s", c.Dir, lang, len(missing), strings.Join(firstOf(missing, 20), ", "))
		}
	}
	for _, lang := range w.Languages() {
		var extra []string
		for _, key := range w.KeysIn(lang) {
			if !w.HasKey(key) {
				extra = append(extra, key)
			}
		}
		if len(extra) > 0 {
			t.Errorf("%s/%s.json has %d key(s) %s.json does not (a key starts in English): %s", c.Dir, lang, len(extra),
				nilda.WordsSource, strings.Join(firstOf(extra, 20), ", "))
		}
	}

	// 3 and 6: what the Go sources name and hold.
	scan := scanWordsSources(t, c.Root, c.KeyFuncs)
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
		_, all := c.KeepTranslations["*"]
		_, one := c.KeepTranslations[lang]
		return all || one
	}
	var stale, strays []string
	merged := map[string]map[string]string{}
	for lang, entries := range man.translations {
		for english, said := range entries {
			if merged[lang] == nil {
				merged[lang] = map[string]string{}
			}
			merged[lang][english] = said
			if _, ok := generated[lang][english]; !ok && !kept(lang) {
				strays = append(strays, fmt.Sprintf("%s %q", lang, english))
			}
		}
	}
	for lang, entries := range generated {
		for english, said := range entries {
			if merged[lang][english] != said {
				stale = append(stale, fmt.Sprintf("%s %q", lang, english))
			}
			if merged[lang] == nil {
				merged[lang] = map[string]string{}
			}
			merged[lang][english] = said
		}
	}
	if n := len(nonEmpty(merged)); n > nilda.MaxManifestTranslationLocales {
		t.Errorf("%s's translations would carry %d languages; Core takes at most %d", c.Manifest, n, nilda.MaxManifestTranslationLocales)
	}
	for lang, entries := range merged {
		if len(entries) > nilda.MaxManifestTranslationStrings {
			t.Errorf("%s's translations would carry %d strings in %s; Core takes at most %d", c.Manifest, len(entries), lang,
				nilda.MaxManifestTranslationStrings)
		}
	}
	var mailStale []int
	mailDefaults := map[int]map[string]nilda.EmailTemplateText{}
	for i, tpl := range man.templates {
		want := w.EmailDefaults(tpl.Key)
		if len(want) == 0 {
			continue
		}
		all := map[string]nilda.EmailTemplateText{}
		for lang, text := range tpl.Defaults {
			all[lang] = text
			if _, ok := want[lang]; !ok && !kept(lang) {
				strays = append(strays, fmt.Sprintf("the mail %s's defaults in %s", tpl.Key, lang))
			}
		}
		changed := false
		for lang, text := range want {
			if old, ok := tpl.Defaults[lang]; !ok || old != text {
				changed = true
			}
			all[lang] = text
		}
		if changed {
			mailStale = append(mailStale, i)
			mailDefaults[i] = all
		}
	}
	if len(strays) > 0 {
		t.Errorf("%s holds %d entries the words do not generate (an admin label reworded in one place only? a "+
			"language kept by hand: list it in KeepTranslations with its reason; the rewrite never deletes them): %s",
			c.Manifest, len(strays), strings.Join(firstOf(strays, 20), ", "))
	}
	if os.Getenv("NILDA_UPDATE_WORDS") == "1" && (len(stale) > 0 || len(mailStale) > 0) {
		out, err := rewriteManifestWords(raw, len(stale) > 0, merged, mailStale, mailDefaults)
		if err != nil {
			t.Fatalf("%s: %v", manifestPath, err)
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
		for _, i := range mailStale {
			names = append(names, man.templates[i].Key)
		}
		t.Errorf("%s's email_templates defaults are not what %s/ generates (%s); run NILDA_UPDATE_WORDS=1 go test -run %s",
			c.Manifest, c.Dir, strings.Join(names, ", "), t.Name())
	}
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

// rewriteManifestWords writes the generated entries into plugin.json: each stale mail's `defaults` (last first, so
// the earlier ones stay where they are), then `translations`.
func rewriteManifestWords(raw []byte, translations bool, merged map[string]map[string]string, mails []int,
	defaults map[int]map[string]nilda.EmailTemplateText) ([]byte, error) {
	top := bytes.IndexByte(raw, '{')
	if top < 0 {
		return nil, errors.New("not a JSON object")
	}
	if len(mails) > 0 {
		members, _, err := jsonObject(raw, top)
		if err != nil {
			return nil, err
		}
		var list *jsonMember
		for i := range members {
			if members[i].name == "email_templates" {
				list = &members[i]
			}
		}
		if list == nil {
			return nil, errors.New("no email_templates")
		}
		starts, err := jsonArrayElements(raw, list.valStart)
		if err != nil {
			return nil, err
		}
		sort.Sort(sort.Reverse(sort.IntSlice(mails)))
		for _, i := range mails {
			if i >= len(starts) || raw[starts[i]] != '{' {
				return nil, fmt.Errorf("email_templates[%d] is not an object", i)
			}
			if raw, err = setJSONMember(raw, starts[i], "defaults", defaults[i]); err != nil {
				return nil, err
			}
		}
	}
	if translations {
		var err error
		if raw, err = setJSONMember(raw, top, "translations", nonEmpty(merged)); err != nil {
			return nil, err
		}
	}
	if !json.Valid(raw) {
		return nil, errors.New("the rewrite would not be valid JSON; nothing was written")
	}
	return raw, nil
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

// setJSONMember sets name in the object whose '{' is raw[start] to value: in place where it is, else after the last
// member, written in the indentation the object's own members use (none in a minified file). Every other byte of raw
// stays as it was.
func setJSONMember(raw []byte, start int, name string, value any) ([]byte, error) {
	members, end, err := jsonObject(raw, start)
	if err != nil {
		return nil, err
	}
	braceIndent := lineIndent(raw, start)
	quoted, _ := json.Marshal(name)
	for _, m := range members {
		if m.name == name {
			indent, multiline := keyIndent(raw, m.keyStart)
			body, err := encodeJSON(value, indent, indentUnit(indent, braceIndent), multiline)
			if err != nil {
				return nil, err
			}
			return splice(raw, m.valStart, m.valEnd, body), nil
		}
	}
	if len(members) == 0 {
		indent := braceIndent + "  "
		body, err := encodeJSON(value, indent, "  ", true)
		if err != nil {
			return nil, err
		}
		obj := "{\n" + indent + string(quoted) + ": " + string(body) + "\n" + braceIndent + "}"
		return splice(raw, start, end+1, []byte(obj)), nil
	}
	last := members[len(members)-1]
	indent, multiline := keyIndent(raw, last.keyStart)
	body, err := encodeJSON(value, indent, indentUnit(indent, braceIndent), multiline)
	if err != nil {
		return nil, err
	}
	member := "," + string(quoted) + ":"
	if multiline {
		member = ",\n" + indent + string(quoted) + ": "
	}
	return splice(raw, last.valEnd, last.valEnd, append([]byte(member), body...)), nil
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

// indentUnit is one level of indentation: what a member's indent adds to its object's line.
func indentUnit(indent, braceIndent string) string {
	if strings.HasPrefix(indent, braceIndent) && len(indent) > len(braceIndent) {
		return indent[len(braceIndent):]
	}
	return "  "
}

func encodeJSON(value any, prefix, unit string, multiline bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if multiline {
		enc.SetIndent(prefix, unit)
	}
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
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

// scanWordsSources reads every non-test Go file under root.
func scanWordsSources(t testing.TB, root string, keyFuncs map[string]int) wordsScan {
	t.Helper()
	takes := map[string]int{"T": 1, "English": 0, "InEveryLanguage": 0, "HasKey": 0}
	for name, arg := range keyFuncs {
		takes[name] = arg
	}
	s := wordsScan{named: map[string]string{}, literal: map[string]bool{}}
	fset := token.NewFileSet()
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
		rel = filepath.ToSlash(rel)
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				var name string
				switch fn := x.Fun.(type) {
				case *ast.SelectorExpr:
					name = fn.Sel.Name
				case *ast.Ident:
					if _, own := keyFuncs[fn.Name]; own {
						name = fn.Name
					}
				}
				arg, ok := takes[name]
				if !ok || arg < 0 || len(x.Args) <= arg {
					return true
				}
				if lit, ok := x.Args[arg].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if key, err := strconv.Unquote(lit.Value); err == nil {
						if _, seen := s.named[key]; !seen {
							s.named[key] = fmt.Sprintf("%s:%d", rel, fset.Position(lit.Pos()).Line)
						}
					}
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
					s.script = append(s.script, fmt.Sprintf("%s:%d", rel, fset.Position(x.Pos()).Line))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("reading the Go sources under %s: %v", root, err)
	}
	return s
}

func hasArabicScript(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Arabic, r) {
			return true
		}
	}
	return false
}

func setOf(xs []string) map[string]bool {
	out := map[string]bool{}
	for _, x := range xs {
		out[x] = true
	}
	return out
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

// nonEmpty drops the languages with nothing in them, so an absent block and an empty one compare equal.
func nonEmpty(m map[string]map[string]string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for k, v := range m {
		if len(v) > 0 {
			out[k] = v
		}
	}
	return out
}
