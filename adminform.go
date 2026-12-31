package nilda

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"unicode"
	"unicode/utf8"
)

// EDIT FORMS: a list page that can also create and change its rows.
//
// A "list" page is read-only on purpose (see AdminPage.Actions): Core never writes your table, because a row
// written behind your back is your logic bypassed. A FORM keeps that rule and adds the half that was missing —
// the owner can open a row, change it and press Save — by sending what they typed to YOU. Core draws the form
// from what you declare, checks the plain things itself (a required field left empty, a number that is not one, a
// choice that is not offered), and calls your `admin.form.save` hook; you check the rest, save it your own way and
// answer with what you saved, or with what is wrong, field by field. Nothing is written until you say so.
//
// The same declaration is drawn in the admin panel, in the Nilda app on the owner's phone, and given to the site's
// assistant (Core's plugin_form and plugin_form_save tools, over MCP too): one form, three doors, and your one
// save hook behind all of them.
//
// A form hangs off a list page (AdminPage.Form) rather than being a page of its own: the list is where its rows
// are found, searched and opened, and its New button is where a new one starts.

// Form field types. A form takes every settings type (SettingFieldTypes), the date and media types of the widget
// vocabulary (one set of names to learn), and four of its own.
const (
	FormDate     = FieldDate     // "2026-10-24"
	FormDateTime = FieldDateTime // RFC 3339, in the site's time zone on screen
	FormImage    = FieldImage    // one Core media id
	FormGallery  = FieldGallery  // Core media ids, in order; the first is the main one
	// FormFile is one Core media id of any kind — a document, an archive, a picture: the file a downloadable product
	// sells, as WooCommerce's "Downloadable files" picks it. Core's picker for it offers the library's private files
	// too (MediaItem.Private), since a file a plugin sells is one it makes private.
	FormFile = FieldFile
	// FormRepeater is a group of rows the owner adds, reorders and removes — the sizes of a product, the tiers of a
	// price. Its sub-fields are FormField.Fields, one level deep. The value is a list of objects.
	FormRepeater = FieldRepeater
	// FormMoney is an amount in the shop's currency, in MINOR units on the wire (cents): "20.00 €" arrives as 2000.
	// Set FormField.Currency to fix the currency; empty means the site's own.
	FormMoney = "money"
	// FormTags is several short texts — free words, or only Choices when there are any. The value is a list.
	FormTags = "tags"
	// FormReference picks rows of ANOTHER of your list pages, by id: a discount's products, a group's members. The
	// page is FormField.Reference; Multiple allows several. The value is an id, or a list of ids.
	FormReference = "reference"
	// FormStat is a figure you fill and nobody types — "sold in 30 days: 146". It is shown, never sent back.
	FormStat = "stat"
)

// FormFieldTypes returns every type a form field may declare, sorted. Core holds its own list equal to it.
func FormFieldTypes() []string {
	out := append(SettingFieldTypes(), FormDate, FormDateTime, FormImage, FormFile, FormGallery, FormRepeater,
		FormMoney, FormTags, FormReference, FormStat)
	sort.Strings(out)
	return out
}

// PageForm is a list page's form: whether rows can be created and edited here, how the form is laid out, and its
// fields.
type PageForm struct {
	// Create adds a New button to the list; Edit makes each row open in the form. A form with neither is refused.
	Create bool `json:"create,omitempty"`
	Edit   bool `json:"edit,omitempty"`
	// CreateLabel is the New button's words — "New product". Empty reads "New".
	CreateLabel string `json:"create_label,omitempty"`
	// SaveLabel is the Save button's words (v0.76.0) — "Refund 3 items", for a form whose save is not a "Save" because it
	// moves money. Empty reads "Save". At most MaxManifestLabelLen characters, with no hidden character (Validate).
	SaveLabel string `json:"save_label,omitempty"`
	// Confirm is a sentence the person must confirm before the save runs (v0.76.0) — "The money goes back to the
	// customer's card. This cannot be undone." Empty: no question of yours. On an AlwaysAsk form Core shows its own
	// warning first and this sentence beside it, as the plugin's. At most MaxManifestHelpLen characters (Core holds it
	// to a help text's bound), with no hidden character (Validate). An older Core ignores both keys.
	Confirm string `json:"confirm,omitempty"`
	// Sections group the fields, in order. A form with none is one section.
	Sections []FormSection `json:"sections,omitempty"`
	Fields   []FormField   `json:"fields"`
	// AlwaysAsk makes the assistant ask the person before every save of this form, whatever a connector was granted
	// (v0.41.0) — for a form that moves money, such as one that issues a gift card.
	AlwaysAsk bool `json:"always_ask,omitempty"`
	// Ask narrows AlwaysAsk by the form's own word (v0.77.0): AskChangedFields asks only when a field the save changes has
	// an effect that asks — a field that declares none counts as money — so a mail-only tick its author marked "none"
	// saves unasked. Empty (the default) asks before every save, whatever the fields' effects say. Valid only beside
	// AlwaysAsk (Validate). An older Core ignores the key and asks before every save, the stricter reading.
	Ask string `json:"ask,omitempty"`
	// Permission is the key of one of your manifest's `permissions` a person needs to SAVE this form (v0.70.0);
	// opening it is the page's. Empty: only those who may configure the whole plugin.
	Permission string `json:"permission,omitempty"`
	// Undo is how a save is taken back on Core's AI changes ledger (v0.85.0, actionundo.go): an edit by saving the
	// row's previous values again (Resave — not with a file, gallery or secret field, nor an Extra card), or by an
	// ability; a new row by an ability that removes it (Create). The
	// zero value declares nothing. Declared at Init too (InitResult.AdminPages) and in plugin.json, as a row action's.
	Undo FormUndo `json:"undo,omitzero"`
}

// AskChangedFields is the one value Ask takes: ask only for the fields a save changes (v0.77.0).
const AskChangedFields = "changed_fields"

// Validate reports whether Core accepts the form's SaveLabel and Confirm (v0.76.0) and Ask (v0.77.0): Core's validateForm
// holds the first to a label's bound (MaxManifestLabelLen) and the second to a help text's (MaxManifestHelpLen), both in
// characters, and refuses either when it holds a control, invisible or direction-changing character — what the owner reads before money
// moves must be what its bytes say. Core refuses an Ask that is not AskChangedFields, and one on a form without
// AlwaysAsk. And it refuses an Effect on a field that takes no value — a stat, a message, a repeater itself, at the
// top or in a repeater's row (v0.92.0) — in Core's words. And it refuses choice_labels Core would refuse (v0.100.0,
// choicelabels.go), at the top or in a repeater's row. It checks those five and nothing else, so a form that sets
// none of them always passes; a plugin.json read back into a PageForm is held by calling it in a test.
// MarshalJSON calls it, so a plugin.json written from Go cannot carry a value Core refuses at install.
func (f PageForm) Validate() error {
	switch {
	case f.Ask == "":
	case f.Ask != AskChangedFields:
		return fmt.Errorf("nilda: form ask %q is not how a form asks; the one choice is %q (leave it out to ask before every save)",
			f.Ask, AskChangedFields)
	case !f.AlwaysAsk:
		return fmt.Errorf("nilda: form ask narrows always_ask, which this form does not set")
	}
	for _, w := range []struct {
		key, v string
		max    int
	}{{"save_label", f.SaveLabel, MaxManifestLabelLen}, {"confirm", f.Confirm, MaxManifestHelpLen}} {
		if n := utf8.RuneCountInString(w.v); n > w.max {
			return fmt.Errorf("nilda: form %s is %d characters; Core's bound is %d", w.key, n, w.max)
		}
		if hiddenRune(w.v) {
			return fmt.Errorf("nilda: form %s holds a control, invisible or direction-changing character — "+
				"what the owner reads must be what it says", w.key)
		}
	}
	for _, fl := range f.Fields {
		if err := errValuelessEffect(fl); err != nil {
			return err
		}
		if err := checkChoiceLabels("form field", fl.Key, fl.Choices, fl.ChoiceLabels); err != nil {
			return err
		}
		for _, sub := range fl.Fields {
			if err := errValuelessEffect(sub); err != nil {
				return fmt.Errorf("repeater %q: %w", fl.Key, err)
			}
			if err := checkChoiceLabels("form field", sub.Key, sub.Choices, sub.ChoiceLabels); err != nil {
				return fmt.Errorf("repeater %q: %w", fl.Key, err)
			}
		}
	}
	return nil
}

// MarshalJSON writes the form as plugin.json declares it, refusing what Validate refuses.
func (f PageForm) MarshalJSON() ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	type plain PageForm // without this method
	return encodeWire(plain(f))
}

// hiddenRune is Core's hiddenRune (core internal/plugin/plaintext.go), the rule validateForm holds every word of a form
// to: a control or format character, an invalid byte, or one of the invisible and direction-changing characters Core
// lists — the line break and the zero-width non-joiner and joiner aside, which are spelling (Persian writes its
// half-space with the first) — and a joiner sitting between two Latin letters or digits, where it changes nothing a
// reader sees and splits a word. TestTheFormsHiddenCharacterRuleIsCores holds the list to Core's.
func hiddenRune(s string) bool {
	runes := []rune(s)
	for i, r := range runes {
		switch {
		case r == '\n':
		case isJoiner(r):
			j := i
			for j < len(runes) && isJoiner(runes[j]) {
				j++
			}
			start := i
			for start > 0 && isJoiner(runes[start-1]) {
				start--
			}
			if start > 0 && j < len(runes) && isLatinWordRune(runes[start-1]) && isLatinWordRune(runes[j]) {
				return true
			}
		case r == utf8.RuneError, unicode.Is(unicode.Cc, r), unicode.Is(unicode.Cf, r), isBidiOrInvisible(r):
			return true
		}
	}
	return false
}

// bidiOrInvisible are the characters Core's isBidiOrInvisible names beyond the control and format categories: the line
// and paragraph separators, the interlinear annotation marks and the object replacement character, and the fillers and
// blanks that draw as nothing.
var bidiOrInvisible = map[rune]bool{
	'\u2028': true, '\u2029': true, '\uFFF9': true, '\uFFFA': true, '\uFFFB': true, '\uFFFC': true,
	'\u034F': true, '\u115F': true, '\u1160': true, '\u17B4': true, '\u17B5': true, '\u2800': true, '\u3164': true,
	'\uFFA0': true,
}

func isBidiOrInvisible(r rune) bool { return bidiOrInvisible[r] }

// isJoiner is the zero-width non-joiner or joiner.
func isJoiner(r rune) bool { return r == '\u200C' || r == '\u200D' }

// isLatinWordRune is a Latin letter or an ASCII digit: the characters a brand name is written with.
func isLatinWordRune(r rune) bool {
	return unicode.Is(unicode.Latin, r) && unicode.IsLetter(r) || r >= '0' && r <= '9'
}

// FormSection is one card of the form.
type FormSection struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
	// Side puts the card in the narrow column beside the form on a wide screen (status, categories, figures); on a
	// phone, and in the panel at a narrow width, the side cards come after the main ones, as Shopify stacks them.
	Side bool `json:"side,omitempty"`
	// Folded starts the card closed, showing its label and a one-line summary — for what is rarely changed.
	Folded bool `json:"folded,omitempty"`
	// Extra makes this card YOURS TO FILL PER ROW (v0.70.0): its fields are not declared here but answered by your
	// form load, as AdminFormResult.Fields with this section's key — fields the owner defined themselves (a shop's
	// custom product fields), which no manifest written in advance can list. Core holds them to the same vocabulary
	// and checks a save against the fields the load answered, never against what the browser sends. At most
	// MaxExtraFormFields; no repeaters, galleries, figures, secrets, effects or conditions. A picture (FormImage) or a file
	// (FormFile) is one Media id, and an extra card's picture must be one the library has. A form declares at most one
	// extra card.
	Extra bool `json:"extra,omitempty"`
}

// MaxExtraFormFields bounds the fields one form load answers for its extra card.
const MaxExtraFormFields = 40

// FormField is one control of a form.
type FormField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"` // one of FormFieldTypes
	// Section is the FormSection.Key the field sits in; empty is the first section.
	Section     string `json:"section,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Help        string `json:"help,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	// Default is what a NEW row starts with. Its type must match Type.
	Default any `json:"default,omitempty"`
	// Choices are the options of a select, radio or tags field.
	Choices []string `json:"choices,omitempty"`
	// ChoiceLabels (v0.100.0, EXPERIMENTAL) is what a person reads for a choice, by its value, in English:
	// {"not_willing": "Not willing"}. The value is what is saved and sent. See choicelabels.go.
	ChoiceLabels map[string]string `json:"choice_labels,omitempty"`
	// Unit is shown after a number — "kg", "%".
	Unit string `json:"unit,omitempty"`
	// Min and Max bound a number or a money amount (minor units for money); MaxLength bounds text.
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	MaxLength int      `json:"max_length,omitempty"`
	// Currency fixes a money field's currency (ISO 4217). Empty is the form's own `currency` field — declare one,
	// read-only, and answer the row's currency in it (a shop whose currency the owner chooses) — else the amount is
	// shown with two decimals and no sign.
	Currency string `json:"currency,omitempty"`
	// Reference is the key of another of your list pages, for a reference field; Multiple allows several picks.
	Reference string `json:"reference,omitempty"`
	Multiple  bool   `json:"multiple,omitempty"`
	// Fields are a repeater's sub-fields, one level deep.
	Fields []FormField `json:"fields,omitempty"`
	// ShownWhen shows the field only while another field holds a value; RequiredWhen makes it required then.
	ShownWhen    *FieldCondition `json:"shown_when,omitempty"`
	RequiredWhen *FieldCondition `json:"required_when,omitempty"`
	// ReadOnly shows the value without letting it be changed here (an order number, a created date).
	ReadOnly bool `json:"read_only,omitempty"`
	// Hidden (v0.59.0) is a value the form carries and nobody sees: Core does not draw it in the panel or the app, and
	// posts it back on save exactly as your load answered it (or as the assistant sent it) — a repeater row's own id,
	// a parent's id. It is checked like its Type and may be Required. Not with ReadOnly (that is a value never posted),
	// Secret, ShownWhen, RequiredWhen or a Default; not on a stat, message or repeater. The assistant still reads and
	// sends it: it is not a secret. An older Core ignores the key and draws the field as a normal box, as before.
	Hidden bool `json:"hidden,omitempty"`
	// Secret is a text or long-text value that is written and never shown back — licence keys pasted in, a token.
	// Load it empty. A person types it, on your screen: Core refuses the assistant's save that gives one a value
	// (Core #446).
	Secret bool `json:"secret,omitempty"`
	// Effect is what saving a change to this field does in the world, as SettingField.Effect (manifest key `effect`):
	// EffectCredential for a key or password (it must be Secret), EffectSignIn for a value that decides who can sign
	// in (an issuer, a client id; allowed on a field whose value stays visible), EffectRedirect for where mail or money
	// goes. An effect Core does not know does not marshal. Core reads it from its follow-up unit; until then it is
	// ignored there. Only a field that takes a value has one (v0.92.0): not a stat or a message, which are only shown,
	// nor a repeater itself, whose value is its rows — a repeater's own fields declare theirs, and Core reads the
	// repeater's from them. Core refuses the whole manifest for one, so MarshalJSON and PageForm.Validate refuse it too.
	Effect Effect `json:"effect,omitempty"`
}

// valuelessEffectWords is Core's sentence for an effect on a field that takes no value (core internal/plugin/adminform.go,
// validateForm); TestTheValuelessEffectRuleIsCores holds it to Core's source.
const valuelessEffectWords = "only a field that takes a value has an effect — a repeater's own fields declare theirs"

// errValuelessEffect is Core's refusal of an effect on a field that takes no value, in Core's own words, or nil: a
// stat, a message or a repeater declares none.
func errValuelessEffect(f FormField) error {
	if f.Effect == "" || (f.Type != FormStat && f.Type != SettingMessage && f.Type != FormRepeater) {
		return nil
	}
	return fmt.Errorf("nilda: form field %q is a %s and declares the effect %q: %s", f.Key, f.Type, f.Effect,
		valuelessEffectWords)
}

// MarshalJSON writes the field as plugin.json declares it, held to SettingField's rules for its Effect: one Core
// knows, a credential only on a Secret field, and none on a field that takes no value (v0.92.0).
func (f FormField) MarshalJSON() ([]byte, error) {
	if err := checkEffect("form field", f.Key, f.Effect, false); err != nil {
		return nil, err
	}
	if err := errValuelessEffect(f); err != nil {
		return nil, err
	}
	if f.Effect == EffectCredential && !f.Secret {
		return nil, fmt.Errorf("form field %q declares the effect %q but is not Secret — a credential field must be "+
			"secret: true, or the assistant would show its value to the model", f.Key, f.Effect)
	}
	type plain FormField // without this method
	return encodeWire(plain(f))
}

// FieldCondition names another field of the same form (or of the same repeater row) and the value it must hold.
// Equals compares with the field's value; NotEmpty asks only that it has one.
type FieldCondition struct {
	Field    string `json:"field"`
	Equals   any    `json:"equals,omitempty"`
	NotEmpty bool   `json:"not_empty,omitempty"`
}

// AdminFormLoadHook is called to open a form: an existing row (its values to edit) or a new one (its starting
// values). AdminFormSaveHook is called when the owner — or the assistant, after the owner's yes — saves it.
//
// SUBSCRIBE BOTH, as the other admin hooks; the grant is `admin_page`:
//
//	return nilda.InitResult{Hooks: []string{nilda.AdminFormLoadHook, nilda.AdminFormSaveHook}}, nil
const (
	AdminFormLoadHook = "admin.form.load"
	AdminFormSaveHook = "admin.form.save"
)

// AdminFormRequest is one open or one save of a form. ID is the row's primary key as text, "" for a new row.
// On a save, Values are every writable field the form declares, as the owner left them (money in minor units, a
// gallery a list of media ids, a repeater a list of objects) — a field the assistant did not send arrives with the
// value your load answered — and Version is the one your load answered with, so a save started before somebody
// else's can be told apart from one started after.
type AdminFormRequest struct {
	Page    string         `json:"page"`
	ID      string         `json:"id,omitempty"`
	Values  map[string]any `json:"values,omitempty"`
	Version string         `json:"version,omitempty"`
}

// AdminFormResult answers a load or a save.
//
// A load: ID, Title (the form's heading — the product's name), Values and Version. A save that worked: the same,
// as saved (ID is the new row's for a create). A save that did not: Errors, field by field, and nothing saved —
// Core shows them where the owner can fix them and the assistant reads them as the reason. Warnings are said and
// do not stop the save ("one photo has no description").
//
// A save whose Version is older than the row's is a CONFLICT: answer with Conflict — the row as it is now and who
// changed it — and save nothing, so the owner chooses instead of somebody's change being lost.
type AdminFormResult struct {
	ID       string         `json:"id,omitempty"`
	Title    string         `json:"title,omitempty"`
	Values   map[string]any `json:"values,omitempty"`
	Version  string         `json:"version,omitempty"`
	Errors   []FormError    `json:"errors,omitempty"`
	Warnings []FormError    `json:"warnings,omitempty"`
	Conflict *FormConflict  `json:"conflict,omitempty"`
	// Fields are the extra card's fields for THIS row, on a load (FormSection.Extra, v0.70.0): each names the extra
	// section as its Section, and its key must not be one of the form's declared fields. Their values ride in Values
	// like any other field's. Ignored on a save's answer.
	Fields []FormField `json:"fields,omitempty"`
	// Undo is a save's way back (v0.85.0), when the form declares an ability for it: FormUndo.Create.By for a new row
	// (its Args name the row this save created), the edit's By for a changed one. A Resave form answers none — Core
	// keeps the values and the version the row had before the save itself. Serve takes off one the declaration does
	// not call for, one on a load, and one on a save that saved nothing (Errors or Conflict).
	Undo *WayBack `json:"undo,omitempty"`
}

// FormError is one thing wrong (or worth saying) about a field. Field is a path: "price", or "variants.1.price"
// for a repeater row's field; "" is the form as a whole. Message is a fixed sentence the owner can act on, resolved
// through your manifest's translations like an action's message.
type FormError struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// FormConflict is the row as it is now, after a change made since the owner opened it: who made it ("the
// assistant", a person's name), when (RFC 3339), and the row's current values and version.
type FormConflict struct {
	By      string         `json:"by,omitempty"`
	At      string         `json:"at,omitempty"`
	Values  map[string]any `json:"values,omitempty"`
	Version string         `json:"version,omitempty"`
}

// DispatchAdminForm routes a form's load and save to your two handlers, as DispatchAdminAction does a row action:
//
//	if out, handled, err := nilda.DispatchAdminForm(ctx, hook, payload, p.loadForm, p.saveForm); handled {
//		return out, err
//	}
//
// An error you return is the reason the form could not be opened or saved, shown to the owner — for what is wrong
// with a field, answer Errors instead, so it is shown at the field. handled=false means the hook was not a form's.
func DispatchAdminForm(ctx context.Context, hook string, payload []byte,
	load, save func(context.Context, AdminFormRequest) (AdminFormResult, error)) (out []byte, handled bool, err error) {
	var fn func(context.Context, AdminFormRequest) (AdminFormResult, error)
	switch hook {
	case AdminFormLoadHook:
		fn = load
	case AdminFormSaveHook:
		fn = save
	default:
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: a form was %s and this plugin registered no handler", map[string]string{
			AdminFormLoadHook: "opened", AdminFormSaveHook: "saved"}[hook])
	}
	var req AdminFormRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, true, fmt.Errorf("nilda: %s payload: %w", hook, err)
	}
	res, err := fn(ctx, req)
	if err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(res)
	return b, true, err
}
