package nildatest

import (
	"bytes"
	"encoding/json"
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
	// SameAsEnglish are keys whose words may equal the English in another language: a brand ("PayPal"), a code.
	SameAsEnglish []string
	// DynamicPrefixes are key prefixes the code builds at run time ("payment.refused." + code): no literal names such a
	// key, so the dead-word check leaves them be. Every key under one must still be in every language.
	DynamicPrefixes []string
	// ScriptAllowed are non-test Go files (slash paths under Root) that may hold Arabic-script letters in a string
	// literal, each with its reason: a language's own name in a picker, a digit table.
	ScriptAllowed map[string]string
}

// CheckWords holds a plugin's words to the format (nilda.Words) and fails t for each of:
//
//  1. a key missing in any of the Languages, or whose words there are the English (unless listed in SameAsEnglish);
//  2. a translation whose placeholders ({ref}, a mail's {{ … }} and {% … %}) are not the English's;
//  3. a key named in Go (words.T(locale, "…"), English("…"), All("…"), Has("…")) that en.json does not hold, or that has
//     no key's shape;
//  4. a key of en.json that no Go literal names — dead words — unless it is under "admin." or "mail." (plugin.json reads
//     those) or under one of DynamicPrefixes;
//  5. plugin.json's `translations`, or a mail's `defaults` in its `email_templates`, that differ from what the words
//     generate (nilda.Words.ManifestTranslations, EmailDefaults) — NILDA_UPDATE_WORDS=1 rewrites both blocks in place,
//     the rest of the file byte for byte;
//  6. a string literal in non-test Go holding Arabic-script letters, unless its file is in ScriptAllowed: every
//     per-language table of sentences has its Persian and Arabic cells, so a translation hardcoded in Go cannot pass.
//
// What no scan can tell — English a buyer reads written into Go instead of a key — is the author's (nilda.Words).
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
	w, err := nilda.LoadWords(os.DirFS(c.Root), c.Dir)
	if err != nil {
		t.Fatalf("the words do not load: %v", err)
	}
	same := setOf(c.SameAsEnglish)
	keys := w.Keys()

	// 1 and 2: every key in every language, its holes kept.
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
			case text == en && !same[key]:
				t.Errorf("%s/%s.json: %q is the English %q (a brand or a code? list the key in SameAsEnglish)", c.Dir, lang, key, en)
			case !reflect.DeepEqual(nilda.WordsPlaceholders(text), nilda.WordsPlaceholders(en)):
				t.Errorf("%s/%s.json: %q has the holes %v; the English has %v", c.Dir, lang, key,
					nilda.WordsPlaceholders(text), nilda.WordsPlaceholders(en))
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s/%s.json lacks %d key(s): %s", c.Dir, lang, len(missing), strings.Join(firstOf(missing, 20), ", "))
		}
	}

	// 3, 4 and 6: what the Go sources name and hold.
	used, script := scanWordsSources(t, c.Root)
	var unknown []string
	for key, at := range used {
		switch {
		case !nilda.ValidWordsKey(key):
			t.Errorf("%s names %q as a key: a key is lowercase words joined by dots, never a sentence", at, key)
		case !w.Has(key):
			unknown = append(unknown, fmt.Sprintf("%q (%s)", key, at))
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		t.Errorf("%d key(s) named in Go are not in %s/%s.json: %s", len(unknown), c.Dir, nilda.WordsSource,
			strings.Join(firstOf(unknown, 20), ", "))
	}
	var dead []string
	for _, key := range keys {
		if _, ok := used[key]; ok || strings.HasPrefix(key, "admin.") || strings.HasPrefix(key, "mail.") || hasPrefix(key, c.DynamicPrefixes) {
			continue
		}
		dead = append(dead, key)
	}
	if len(dead) > 0 {
		t.Errorf("%d key(s) of %s/%s.json no Go literal names (dead words, or a key built at run time: list its "+
			"prefix in DynamicPrefixes): %s", len(dead), c.Dir, nilda.WordsSource, strings.Join(firstOf(dead, 20), ", "))
	}
	for _, at := range script {
		file, _, _ := strings.Cut(at, ":")
		if _, ok := c.ScriptAllowed[file]; !ok {
			t.Errorf("%s: a string literal holds Arabic-script letters — a translation belongs in %s/, never in Go "+
				"(a language's own name? list the file in ScriptAllowed with its reason)", at, c.Dir)
		}
	}

	// 5: plugin.json as the words generate it.
	if c.Manifest == "-" {
		return
	}
	manifestPath := filepath.Join(c.Root, c.Manifest)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("%s: %v (a plugin with none says Manifest: \"-\")", manifestPath, err)
	}
	translations, err := w.ManifestTranslations(raw)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Translations   map[string]map[string]string `json:"translations"`
		EmailTemplates []nilda.EmailTemplateDecl    `json:"email_templates"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	templates, mailStale := m.EmailTemplates, false
	for i, tpl := range templates {
		if want := w.EmailDefaults(tpl.Key); len(want) > 0 && !reflect.DeepEqual(tpl.Defaults, want) {
			templates[i].Defaults, mailStale = want, true
		}
	}
	translationsStale := !reflect.DeepEqual(nonEmpty(m.Translations), nonEmpty(translations))
	if os.Getenv("NILDA_UPDATE_WORDS") == "1" && (translationsStale || mailStale) {
		if translationsStale {
			raw = replaceTopLevel(t, raw, "translations", translations)
		}
		if mailStale {
			raw = replaceTopLevel(t, raw, "email_templates", templates)
		}
		if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if translationsStale {
		t.Errorf("%s's translations are not what %s/ generates; run NILDA_UPDATE_WORDS=1 go test -run %s", c.Manifest, c.Dir, t.Name())
	}
	if mailStale {
		t.Errorf("%s's email_templates defaults are not what %s/ generates; run NILDA_UPDATE_WORDS=1 go test -run %s", c.Manifest, c.Dir, t.Name())
	}
}

// scanWordsSources reads every non-test Go file under root: the keys its literals name at T, English, All and Has
// (key → where), and where a literal holds Arabic-script letters.
func scanWordsSources(t testing.TB, root string) (map[string]string, []string) {
	t.Helper()
	used := map[string]string{}
	var script []string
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
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				arg := -1
				switch sel.Sel.Name {
				case "T":
					arg = 1
				case "English", "All", "Has":
					arg = 0
				}
				if arg >= 0 && len(x.Args) > arg {
					if lit, ok := x.Args[arg].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if key, err := strconv.Unquote(lit.Value); err == nil {
							if _, seen := used[key]; !seen {
								used[key] = fmt.Sprintf("%s:%d", rel, fset.Position(lit.Pos()).Line)
							}
						}
					}
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					if s, err := strconv.Unquote(x.Value); err == nil && hasArabicScript(s) {
						script = append(script, fmt.Sprintf("%s:%d", rel, fset.Position(x.Pos()).Line))
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("reading the Go sources under %s: %v", root, err)
	}
	return used, script
}

func hasArabicScript(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Arabic, r) {
			return true
		}
	}
	return false
}

// replaceTopLevel writes value as plugin.json's top-level field name in its two-space style, where the field is, or
// last; the rest of the file is left byte for byte.
func replaceTopLevel(t testing.TB, raw []byte, name string, value any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("  ", "  ")
	if err := enc.Encode(value); err != nil {
		t.Fatal(err)
	}
	body := bytes.TrimRight(buf.Bytes(), "\n")
	key := []byte("\n  \"" + name + "\": ")
	if i := bytes.Index(raw, key); i >= 0 {
		start := i + len(key)
		end := closingBracket(t, raw, start)
		return append(append(append([]byte{}, raw[:start]...), body...), raw[end+1:]...)
	}
	last := bytes.LastIndexByte(raw, '}')
	if last < 0 {
		t.Fatal("plugin.json is not an object")
	}
	head := bytes.TrimRight(raw[:last], " \t\n")
	out := append(append([]byte{}, head...), []byte(",\n  \""+name+"\": ")...)
	out = append(out, body...)
	return append(append(out, '\n'), raw[last:]...)
}

// closingBracket is the index of the bracket closing the one at raw[start], strings skipped.
func closingBracket(t testing.TB, raw []byte, start int) int {
	t.Helper()
	depth, inString, escaped := 0, false, false
	for i := start; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inString && escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case c == '"':
			inString = !inString
		case inString:
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	t.Fatal("unbalanced plugin.json")
	return 0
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
