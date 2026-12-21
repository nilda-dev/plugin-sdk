package nilda

import (
	"encoding/json"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// WHAT A FORM FIELD TAKES, IN ONE PLACE (v0.94.0; plugin-commerce's security backlog row 341). Core checks every value a
// person or the assistant sends to a form before it calls your admin.form.save hook. A plugin that reaches the same save
// by another door — the shop's change_products, which edits many products' fields in one call — has no Core form in
// front of it, so it repeated Core's rule in a copy, and a change to Core's was never seen there. The rule is here now,
// for both: Core's form door and yours hold a value to the same bounds, lengths and formats.
// TestTheFormValueRuleIsCores holds it to Core's source.

// The bounds of one form value.
const (
	// maxFormTextLen bounds one text value; maxFormTextareaLen a long one. A field's own MaxLength narrows either.
	maxFormTextLen     = 2000
	maxFormTextareaLen = 20000
	// maxFormListItems bounds a gallery, a tags field or a multiple reference; maxRepeaterRows a repeater's rows.
	maxFormListItems = 100
	maxRepeaterRows  = 200
	// maxFormNumber is the largest number a form takes: 2^53 − 1, the last whole number a JSON number holds exactly.
	maxFormNumber = 1<<53 - 1
	// maxRowIDLen bounds the id of a row, in bytes, wherever one is named.
	maxRowIDLen = 256
)

// formDatePattern is a date as a form sends it.
var formDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// formMediaID is a Core media id: the text Postgres's uuid input reads.
var formMediaID = regexp.MustCompile(`^(\{[0-9a-fA-F]{4}(-?[0-9a-fA-F]{4}){7}\}|[0-9a-fA-F]{4}(-?[0-9a-fA-F]{4}){7})$`)

// CheckFormValue checks one value against the field it is for, by the rule Core's own form door applies (v0.94.0): its
// type, its Min and Max, its length, its Choices, its format, and a picture or a file being a Media id. It returns the
// value in the shape a save hook is promised — an int64 for money, a []string for a gallery, tags or a multiple
// reference — and "", or nil and why it does not fit: a fixed English sentence to put in a FormError's Message.
//
// Call it at every door of yours that writes what one of your forms writes and that Core's form does not stand in front
// of, with the FormField you declared:
//
//	value, problem := nilda.CheckFormValue(field, sent)
//	if problem != "" {
//		return nilda.FormError{Field: field.Key, Message: problem}
//	}
//
// It reads the value alone, so four things stay the caller's: a value left empty fits every text, choice, date and
// picture field, and nil fits every field — refuse one that is Required with EmptyFormValue; a field that is ReadOnly is
// yours to refuse; ShownWhen and RequiredWhen read the values beside it; and a repeater's rows are counted here and
// their own fields are not — check each with its FormField. A media id is checked for its shape, not for the file being
// there. A stat, a message and a type the SDK does not know take no value.
func CheckFormValue(f FormField, v any) (value any, problem string) {
	if v == nil {
		return nil, ""
	}
	str := func() (string, bool) { s, ok := v.(string); return s, ok }
	limit := func(n int) int {
		if f.MaxLength > 0 && f.MaxLength < n {
			return f.MaxLength
		}
		return n
	}
	switch f.Type {
	case SettingText, SettingPhone, SettingColor, SettingTextarea:
		s, ok := str()
		if !ok {
			return nil, "must be text"
		}
		max := limit(maxFormTextLen)
		if f.Type == SettingTextarea {
			max = limit(maxFormTextareaLen)
		}
		if len([]rune(s)) > max {
			return nil, fmt.Sprintf("must be at most %d characters", max)
		}
		return s, ""
	case SettingEmail:
		s, ok := str()
		if !ok {
			return nil, "must be text"
		}
		// maxFormTextLen bounds every text value Core forwards: an address and a web address are text too, and each parser
		// below would otherwise read whatever length it was sent.
		if len([]rune(s)) > limit(maxFormTextLen) {
			return nil, fmt.Sprintf("must be at most %d characters", limit(maxFormTextLen))
		}
		if s != "" {
			if a, err := mail.ParseAddress(s); err != nil || a.Address != s {
				return nil, "must be an email address"
			}
		}
		return s, ""
	case SettingURL:
		s, ok := str()
		if !ok {
			return nil, "must be text"
		}
		if len([]rune(s)) > limit(maxFormTextLen) {
			return nil, fmt.Sprintf("must be at most %d characters", limit(maxFormTextLen))
		}
		if s != "" {
			if u, err := url.Parse(s); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return nil, "must be a web address starting with https://"
			}
		}
		return s, ""
	case SettingNumber, FormMoney:
		n, ok := v.(float64)
		if !ok {
			if jn, isNum := v.(json.Number); isNum {
				var err error
				if n, err = jn.Float64(); err != nil {
					return nil, "must be a number"
				}
				ok = true
			}
		}
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, "must be a number"
		}
		// Past 2^53 a number is no longer the one typed, and past 2^63 money's int64 is whatever the machine makes of
		// it (1e19 became MinInt64 on amd64, after passing a minimum of 0 — the 2026-10-17 security review).
		if math.Abs(n) > maxFormNumber {
			return nil, "is too large"
		}
		if f.Type == FormMoney && n != math.Trunc(n) {
			return nil, "must be a whole number of cents"
		}
		if f.Min != nil && n < *f.Min {
			return nil, "must be at least " + strconv.FormatFloat(*f.Min, 'f', -1, 64)
		}
		if f.Max != nil && n > *f.Max {
			return nil, "must be at most " + strconv.FormatFloat(*f.Max, 'f', -1, 64)
		}
		if f.Type == FormMoney {
			return int64(n), ""
		}
		return n, ""
	case SettingBoolean:
		b, ok := v.(bool)
		if !ok {
			return nil, "must be on or off"
		}
		return b, ""
	case SettingSelect, SettingRadio:
		s, ok := str()
		if !ok {
			return nil, "must be one of the choices"
		}
		if s != "" && !slices.Contains(f.Choices, s) {
			return nil, "must be one of the choices"
		}
		return s, ""
	case FormDate:
		s, ok := str()
		if !ok || (s != "" && !formDatePattern.MatchString(s)) {
			return nil, "must be a date, YYYY-MM-DD"
		}
		if s != "" {
			if _, err := time.Parse(time.DateOnly, s); err != nil {
				return nil, "must be a date, YYYY-MM-DD"
			}
		}
		return s, ""
	case FormDateTime:
		s, ok := str()
		if !ok {
			return nil, "must be a date and time"
		}
		if s != "" {
			if _, err := time.Parse(time.RFC3339, s); err != nil {
				return nil, "must be a date and time"
			}
		}
		return s, ""
	// A PICTURE OR A FILE IS A MEDIA ID (the second review of 2026-11-18, R4): never a URL or a script the browser chose,
	// which whatever the plugin draws from the value would carry. "" is no picture.
	case FormImage:
		s, ok := str()
		if !ok || (s != "" && !formMediaID.MatchString(s)) {
			return nil, "must be a picture from Media"
		}
		return s, ""
	case FormFile: // the file a plugin sells: one media id of any kind, private ones too (SPEC_23 §17)
		s, ok := str()
		if !ok || (s != "" && !formMediaID.MatchString(s)) {
			return nil, "must be a file from Media"
		}
		return s, ""
	case FormGallery, FormTags:
		items, msg := formStringList(v)
		if msg != "" {
			return nil, msg
		}
		for _, it := range items {
			if f.Type == FormTags {
				if len(f.Choices) > 0 && !slices.Contains(f.Choices, it) {
					return nil, "must be among the choices"
				}
				if len([]rune(it)) > 120 {
					return nil, "each must be at most 120 characters"
				}
			} else if len(it) > maxRowIDLen {
				return nil, "must be pictures from Media"
			}
		}
		return items, ""
	case FormReference:
		if f.Multiple {
			items, msg := formStringList(v)
			if msg != "" {
				return nil, msg
			}
			for _, it := range items { // a row id is bounded wherever it is named, as the single reference and a gallery item are
				if len(it) > maxRowIDLen {
					return nil, "must be one of the rows offered"
				}
			}
			return items, ""
		}
		s, ok := str()
		if !ok || len(s) > maxRowIDLen {
			return nil, "must be one of the rows offered"
		}
		return s, ""
	case FormRepeater:
		rows, ok := v.([]any)
		if !ok {
			return nil, "must be a list of rows"
		}
		if len(rows) > maxRepeaterRows {
			return nil, fmt.Sprintf("at most %d rows", maxRepeaterRows)
		}
		return rows, "" // each row's own fields are the caller's to check, one by one: it knows the row's index
	}
	return nil, "is not a field this form can take"
}

// EmptyFormValue reports whether v answers nothing, as Core's form door reads it for a Required field (v0.94.0): nil,
// text that is only spaces, an empty list. A number is never empty, 0 included, nor is a switch that is off.
func EmptyFormValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	}
	return false
}

// formStringList reads a JSON list of strings.
func formStringList(v any) ([]string, string) {
	raw, ok := v.([]any)
	if !ok {
		if ss, isStrings := v.([]string); isStrings {
			raw = make([]any, len(ss))
			for i, s := range ss {
				raw[i] = s
			}
		} else {
			return nil, "must be a list"
		}
	}
	if len(raw) > maxFormListItems {
		return nil, fmt.Sprintf("at most %d items", maxFormListItems)
	}
	out := make([]string, 0, len(raw))
	for _, it := range raw {
		s, ok := it.(string)
		if !ok {
			return nil, "must be a list of words"
		}
		out = append(out, s)
	}
	return out, ""
}
