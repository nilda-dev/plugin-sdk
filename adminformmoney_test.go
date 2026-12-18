package nilda

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// SH-I7 (full walk 2026-11-26, v0.76.0): a plugin form had one generic "Save", and on the shop's refund form that Save
// moved money at once. A form names its own button (save_label) and asks a question before it runs (confirm); Core draws
// both (core #709). Both are words the owner reads, so the SDK holds them to Core's bounds — save_label a label, confirm
// a help text — and to Core's hidden-character rule, and a form that breaks either does not marshal into plugin.json.
func TestAMoneyFormNamesItsButtonAndAsksBeforeItSaves(t *testing.T) {
	form := func(label, confirm string) PageForm {
		return PageForm{Edit: true, AlwaysAsk: true, SaveLabel: label, Confirm: confirm,
			Fields: []FormField{{Key: "amount", Label: "Amount", Type: FormMoney}}}
	}

	ok := form("Refund 3 items", "The money goes back to the customer's card. This cannot be undone.")
	if err := ok.Validate(); err != nil {
		t.Fatalf("a plain label and question were refused: %v", err)
	}
	raw, err := json.Marshal(ok)
	if err != nil {
		t.Fatalf("a plain label and question did not marshal: %v", err)
	}
	for _, want := range []string{`"save_label":"Refund 3 items"`,
		`"confirm":"The money goes back to the customer's card. This cannot be undone."`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("plugin.json must carry %s; it reads %s", want, raw)
		}
	}
	var back PageForm
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.SaveLabel != ok.SaveLabel || back.Confirm != ok.Confirm {
		t.Errorf("read back: %+v", back)
	}

	// Neither set: the form is the one it always was, and plugin.json does not mention either key.
	raw, err = json.Marshal(form("", ""))
	if err != nil || strings.Contains(string(raw), "save_label") || strings.Contains(string(raw), "confirm") {
		t.Errorf("an unset label and question are written: %s, %v", raw, err)
	}

	// The bounds are Core's, counted in characters: a Persian label as long as an English one passes, the half-space
	// (zero-width non-joiner) Persian spells with included.
	for _, good := range []PageForm{
		form(strings.Repeat("x", MaxManifestLabelLen), strings.Repeat("y", MaxManifestHelpLen)),
		form("بازپرداخت سه کالا", "پول به کارت مشتری برمی\u200Cگردد."),
	} {
		if err := good.Validate(); err != nil {
			t.Errorf("a value at Core's bound was refused: %v", err)
		}
	}

	for name, bad := range map[string]PageForm{
		"a button label that is a paragraph":       form(strings.Repeat("x", MaxManifestLabelLen+1), ""),
		"a question past help's bound":             form("", strings.Repeat("y", MaxManifestHelpLen+1)),
		"a label holding a direction override":     form("Refund \u202E3 items", ""),
		"a question holding a direction isolate":   form("", "Refund \u2066all\u2069?"),
		"a label holding a zero-width space":       form("Ref\u200Bund", ""),
		"a question holding a control character":   form("", "Refund\x07?"),
		"a joiner splitting a Latin word":          form("Ref\u200Dund", ""),
		"a label holding an invisible filler":      form("Refund\u3164", ""),
		"a question that is not UTF-8":             form("", "Refund \xff"),
		"a question holding a line separator mark": form("", "Refund\u2028now"),
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: Validate passed it", name)
		}
		if _, err := json.Marshal(bad); err == nil {
			t.Errorf("%s: it marshalled into plugin.json", name)
		}
		if _, err := json.Marshal(AdminPage{Key: "refunds", Label: "Refunds", Kind: "list", Form: &bad}); err == nil {
			t.Errorf("%s: a list page holding it marshalled", name)
		}
	}
}

// The hidden-character rule is Core's hiddenRune (core internal/plugin/plaintext.go), the one validateForm applies to
// every word of a form: the SDK's list of invisible and direction-changing characters is Core's, character for
// character.
func TestTheFormsHiddenCharacterRuleIsCores(t *testing.T) {
	src := coreSource(t, "internal", "plugin", "plaintext.go")
	body := upTo(t, from(t, src, "func isBidiOrInvisible(r rune) bool {", "core plaintext.go"), "return false",
		"core plaintext.go isBidiOrInvisible")
	if !strings.Contains(src, "unicode.Is(unicode.Cc, r), unicode.Is(unicode.Cf, r), isBidiOrInvisible(r)") {
		t.Error("core's hiddenRune no longer refuses Cc, Cf and isBidiOrInvisible: hold the SDK's hiddenRune to what it does now")
	}
	var core []rune
	for _, lit := range regexp.MustCompile(`'(?:\\u[0-9A-Fa-f]{4}|[^'\\])'`).FindAllString(body, -1) {
		s, err := strconv.Unquote(lit)
		if err != nil || utf8.RuneCountInString(s) != 1 {
			t.Fatalf("core's isBidiOrInvisible holds %s, which this guard cannot read: %v", lit, err)
		}
		core = append(core, []rune(s)[0])
	}
	if len(core) == 0 {
		t.Fatal("read no character from core's isBidiOrInvisible — repoint this guard")
	}
	for _, r := range core {
		if !isBidiOrInvisible(r) {
			t.Errorf("core treats %U as invisible; the SDK's isBidiOrInvisible does not", r)
		}
	}
	if n := len(bidiOrInvisible); n != len(core) {
		t.Errorf("the SDK lists %d invisible characters and core %d", n, len(core))
	}
}

// v0.77.0: a form narrows always_ask by saying "ask": "changed_fields" (core #804, validateForm). The SDK holds the key to
// Core's rule — the one value, and only beside always_ask — so a plugin.json written from Go cannot carry one Core refuses.
func TestAFormNarrowsAlwaysAskOnlyByItsOwnWord(t *testing.T) {
	form := func(alwaysAsk bool, ask string) PageForm {
		return PageForm{Edit: true, AlwaysAsk: alwaysAsk, Ask: ask,
			Fields: []FormField{{Key: "amount", Label: "Amount", Type: FormMoney}}}
	}

	ok := form(true, AskChangedFields)
	if err := ok.Validate(); err != nil {
		t.Fatalf("the one value beside always_ask was refused: %v", err)
	}
	raw, err := json.Marshal(ok)
	if err != nil || !strings.Contains(string(raw), `"ask":"changed_fields"`) {
		t.Errorf("plugin.json must carry the ask key: %s, %v", raw, err)
	}
	var back PageForm
	if err := json.Unmarshal(raw, &back); err != nil || back.Ask != AskChangedFields {
		t.Errorf("read back: %+v, %v", back, err)
	}

	// Unset: the key is not written, and every form asks before every save as it always did.
	raw, err = json.Marshal(form(true, ""))
	if err != nil || strings.Contains(string(raw), `"ask"`) {
		t.Errorf("an unset ask is written: %s, %v", raw, err)
	}

	for name, bad := range map[string]PageForm{
		"another value":      form(true, "never"),
		"without always_ask": form(false, AskChangedFields),
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: Core refuses it, the SDK let it pass", name)
		}
		if _, err := json.Marshal(bad); err == nil {
			t.Errorf("%s: marshalled into a plugin.json Core refuses at install", name)
		}
	}
}

// v0.92.0: only a field that takes a value has an effect (core internal/plugin/adminform.go, validateForm). A stat and
// a message are only shown and a repeater's value is its rows, so Core refuses the whole manifest for an effect on one —
// the shop's door D3 put "none" on two repeaters and three stats and Core refused the shop (2026-12-18). The SDK refuses
// it in Core's words, at the top of a form and in a repeater's row, and lets the repeater's own fields keep theirs.
func TestOnlyAFieldThatTakesAValueHasAnEffect(t *testing.T) {
	row := []FormField{{Key: "price", Label: "Price", Type: FormMoney, Effect: EffectMoney}}
	for _, bad := range []FormField{
		{Key: "sold_30", Label: "Sold in 30 days", Type: FormStat, Effect: EffectNone},
		{Key: "note", Type: SettingMessage, Effect: EffectNone},
		{Key: "variants", Label: "Variants", Type: FormRepeater, Effect: EffectMoney, Fields: row},
	} {
		if _, err := json.Marshal(bad); err == nil || !strings.Contains(err.Error(), valuelessEffectWords) ||
			!strings.Contains(err.Error(), strconv.Quote(bad.Key)) {
			t.Errorf("a %s with an effect marshalled, or did not say so in Core's words naming it: %v", bad.Type, err)
		}
		form := PageForm{Edit: true, Fields: []FormField{bad}}
		if err := form.Validate(); err == nil || !strings.Contains(err.Error(), valuelessEffectWords) {
			t.Errorf("a form holding a %s with an effect validated, or not in Core's words: %v", bad.Type, err)
		}
		if _, err := json.Marshal(form); err == nil {
			t.Errorf("a form holding a %s with an effect marshalled into a plugin.json Core refuses", bad.Type)
		}
		// The same field in a repeater's row: Validate names the repeater.
		nested := PageForm{Edit: true, Fields: []FormField{{Key: "rows", Label: "Rows", Type: FormRepeater,
			Fields: []FormField{bad}}}}
		if err := nested.Validate(); err == nil || !strings.Contains(err.Error(), `repeater "rows"`) {
			t.Errorf("a repeater row's %s with an effect validated, or did not name its repeater: %v", bad.Type, err)
		}
		// Without its effect, it is a field like any other.
		bad.Effect = ""
		if _, err := json.Marshal(bad); err != nil {
			t.Errorf("a %s with no effect refused: %v", bad.Type, err)
		}
	}

	// A repeater with no effect of its own keeps its fields', and a stat beside them says nothing: Core's shape.
	ok := PageForm{Edit: true, AlwaysAsk: true, Ask: AskChangedFields, Fields: []FormField{
		{Key: "variants", Label: "Variants", Type: FormRepeater, Fields: row},
		{Key: "sold_30", Label: "Sold in 30 days", Type: FormStat},
		{Key: "title", Label: "Title", Type: SettingText, Effect: EffectNone},
	}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("Core's shape refused: %v", err)
	}
	raw, err := json.Marshal(ok)
	if err != nil || strings.Count(string(raw), `"effect"`) != 2 || !strings.Contains(string(raw), `"effect":"money"`) {
		t.Errorf("Core's shape is not written with its two field effects: %s, %v", raw, err)
	}
}

// The rule and its words are Core's: validateForm refuses an effect on exactly a stat, a message and a repeater, in the
// sentence errValuelessEffect repeats (core internal/plugin/adminform.go).
func TestTheValuelessEffectRuleIsCores(t *testing.T) {
	src := coreSource(t, "internal", "plugin", "adminform.go")
	if !strings.Contains(src, `add(at+".effect", "`+valuelessEffectWords+`")`) {
		t.Error("core's validateForm no longer refuses an effect in these words: hold errValuelessEffect to what it says now")
	}
	if !strings.Contains(src, `if fl.Effect != "" && (noValue(fl.Type) || fl.Type == nilda.FormRepeater) {`) ||
		!strings.Contains(src, "func noValue(t string) bool { return t == nilda.SettingMessage || t == nilda.FormStat }") {
		t.Error("core no longer refuses an effect on exactly a stat, a message and a repeater: hold errValuelessEffect to its types")
	}
}
