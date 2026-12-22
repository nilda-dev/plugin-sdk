package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// ANSWERING THE SITE'S PRIVACY REQUESTS ABOUT THE PEOPLE IN YOUR OWN TABLES (Core D-103; docs/PLUGIN_SDK.md,
// "Answering privacy requests").
//
// The site owner is the controller of everything your plugin keeps about a person — a guest's bookings, a waiting
// list, a blocklist — and Nilda is their processor (GDPR Art. 28(3)(e): help them answer a person's requests). Core's
// Privacy screen hands a person their data (Art. 15, 20) and erases it (Art. 17) for everything Core keeps; it cannot
// read your tables, because it cannot know which column is a person. So, granted `personal_data`, you answer two
// hooks Core sends itself:
//
//	privacy.export  your records for the addresses and phones in the request, each labelled with the one it matched
//	privacy.erase   erase or anonymise them, and say what you KEPT (facts the law makes you keep, anonymised) and what
//	                you HELD (records an open dispute keeps whole), each with its basis
//
// Implement PersonalDataHolder on your Handler and Serve subscribes and answers both. Core asks every holder at
// once, each within PrivacyHookBudget, and after an erase it asks privacy.export again: anything still found that
// you did not declare held is reported to the owner as not erased.
//
// Core sends only addresses it is entitled to send: a signed-in person's own verified ones, or the one an operator
// holding privacy.manage typed. A phone is never verified, so only that operator types one. Never store them for
// anything else.

// The two hooks.
const (
	HookPrivacyExport = "privacy.export"
	HookPrivacyErase  = "privacy.erase"
)

// PrivacyHookBudget is how long one privacy hook may take: an erasure may walk several tables, or wait on a service
// your plugin keeps data in. Past it Core reports you as not having answered.
const PrivacyHookBudget = 15 * time.Second

// The grounds a record may be kept or held on (GDPR Art. 17(3)).
const (
	// PrivacyBasisLegalObligation: a law makes you keep it — the accounting facts of a payment (amount, currency,
	// date, reference, status, the processor's reference; Austria's BAO §132 and UGB §212 keep them seven years).
	// Art. 17(3)(b).
	PrivacyBasisLegalObligation = "legal_obligation"
	// PrivacyBasisLegalClaims: an open dispute, a chargeback or a claim keeps the record whole until it is settled.
	// Art. 17(3)(e).
	PrivacyBasisLegalClaims = "legal_claims"
)

// MaxPrivacyRecords is the most records one answer may carry; Core refuses a larger answer whole.
const MaxPrivacyRecords = 5000

// The longest a kind, an id, a note and a kept field may be.
const (
	maxPrivacyKind  = 64
	maxPrivacyID    = 128
	maxPrivacyNote  = 500
	maxPrivacyField = 64
	maxKeptFields   = 32
)

// PrivacyRequest is what Core asks about: email addresses, already trimmed and lower-cased, phone numbers in their
// NormalizePrivacyPhone form, and the request's id (the same on the erase and on the export that checks it), for your
// own log. Either list may be empty; a Core older than phones sends none.
type PrivacyRequest struct {
	Emails []string `json:"emails"`
	// Phones are numbers an operator holding privacy.manage typed for a guest — never a verified contact, so Core does
	// not send one for a person's own request. The national and the international form of one number are two entries:
	// NormalizePrivacyPhone does not guess a country code, so Core's screen asks for both.
	Phones    []string `json:"phones,omitempty"`
	RequestID string   `json:"request_id"`
}

// Asked reports whether email is one of the request's addresses, compared the way Core compares them (trimmed,
// lower-cased). Match your rows with the same rule.
func (r PrivacyRequest) Asked(email string) bool {
	e := NormalizePrivacyEmail(email)
	for _, a := range r.Emails {
		if NormalizePrivacyEmail(a) == e && e != "" {
			return true
		}
	}
	return false
}

// NormalizePrivacyEmail is the one rule an address is compared by: trimmed and lower-cased.
func NormalizePrivacyEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// AskedPhone reports whether phone is one of the request's phones, compared by NormalizePrivacyPhone. A phone that
// normalises to "" is never asked about.
func (r PrivacyRequest) AskedPhone(phone string) bool {
	p := NormalizePrivacyPhone(phone)
	if p == "" {
		return false
	}
	for _, a := range r.Phones {
		if NormalizePrivacyPhone(a) == p {
			return true
		}
	}
	return false
}

// The bounds of a phone number's normal form, in digits.
const (
	minPrivacyPhoneDigits = 6
	maxPrivacyPhoneDigits = 20
)

// NormalizePrivacyPhone is the one rule a phone number is compared by: its digits, written as ASCII, a leading "00"
// dropped, and "" when fewer than 6 or more than 20 digits remain. "+43 660 1234567" and "0043 660 1234567" are one
// number (436601234567); "0660 1234567" is another (06601234567), because the rule never guesses a country. It is
// exact on purpose — never a suffix or a fuzzy match: an erasure that matched the wrong guest cannot be taken back.
// Match your rows by this form (booking's blocklist uses the same rule).
//
// A digit is any decimal digit Unicode knows, read as its value: "۰۹۱۲ ۳۴۵ ۶۷۸۹" (Persian) and "٠٩١٢٣٤٥٦٧٨٩" (Arabic-
// Indic) are 09123456789, as the same number typed with ASCII digits is. It used to keep ASCII digits only, so a
// number a guest typed on a Persian or Arabic keyboard normalised to "" and was never found — neither exported nor
// erased, with nothing saying so (the 2026-11-11 review of the SDK, finding 9).
func NormalizePrivacyPhone(phone string) string {
	var digits strings.Builder
	for _, r := range phone {
		if d, ok := decimalDigit(r); ok {
			digits.WriteByte('0' + d)
		}
	}
	out := strings.TrimPrefix(digits.String(), "00")
	if len(out) < minPrivacyPhoneDigits || len(out) > maxPrivacyPhoneDigits {
		return ""
	}
	return out
}

// PrivacyRecord is one thing you keep about the person, as they should read it.
type PrivacyRecord struct {
	// Kind is what it is, in your words: "booking", "waitlist", "blocklist".
	Kind string `json:"kind"`
	// ID is your record's id — the same one an erasure names in Kept or Held.
	ID string `json:"id"`
	// Email is the request address this record matched, or Phone the request phone: exactly one of the two. Core
	// refuses an answer naming one it did not ask about.
	Email string `json:"email,omitempty"`
	Phone string `json:"phone,omitempty"`
	// Data is the record itself: what the person gave you and what you noted about them.
	Data map[string]any `json:"data"`
}

// PrivacyExport is the answer to privacy.export: every record for the request's addresses. None is an empty list.
type PrivacyExport struct {
	Records []PrivacyRecord `json:"records"`
}

// Validate checks an answer against the request it answers.
func (e PrivacyExport) Validate(req PrivacyRequest) error {
	if len(e.Records) > MaxPrivacyRecords {
		return fmt.Errorf("nilda: a privacy answer carries %d records, more than %d", len(e.Records), MaxPrivacyRecords)
	}
	for i, r := range e.Records {
		if err := checkPrivacyRef(r.Kind, r.ID); err != nil {
			return fmt.Errorf("nilda: privacy record %d: %w", i, err)
		}
		email, phone := strings.TrimSpace(r.Email) != "", strings.TrimSpace(r.Phone) != ""
		switch {
		case !email && !phone:
			return fmt.Errorf("nilda: privacy record %d (%s %s) names no address and no phone", i, r.Kind, r.ID)
		case email && phone:
			return fmt.Errorf("nilda: privacy record %d (%s %s) names an address and a phone: name the one it matched", i, r.Kind, r.ID)
		case email && !req.Asked(r.Email):
			return fmt.Errorf("nilda: privacy record %d (%s %s) is about an address Core was not asked about", i, r.Kind, r.ID)
		case phone && !req.AskedPhone(r.Phone):
			return fmt.Errorf("nilda: privacy record %d (%s %s) is about a phone Core was not asked about", i, r.Kind, r.ID)
		}
	}
	return nil
}

// PrivacyKept is a record you anonymised and kept part of because a law makes you keep it: the fields that remain
// (which must no longer identify the person) and why.
type PrivacyKept struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	Fields []string `json:"fields"`
	Basis  string   `json:"basis"`
	Note   string   `json:"note,omitempty"`
}

// PrivacyHeld is a record you did NOT erase, whole, and why — an open dispute. It is still found by its address,
// and Core tells the owner so.
type PrivacyHeld struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Basis string `json:"basis"`
	Note  string `json:"note,omitempty"`
}

// How a PrivacyLinked entry is linked to the person, though the request did not name it.
const (
	// PrivacyLinkMerged: an address the site's owner merged into the person's record (one person who used two
	// addresses — a shop's duplicate customer merged into the one kept).
	PrivacyLinkMerged = "merged"
	// PrivacyLinkTypedByAccount: an address the person's own account typed for a record (a signed-in buyer who gave
	// another contact address at a checkout).
	PrivacyLinkTypedByAccount = "typed_by_account"
)

// MaxPrivacyLinked is the most PrivacyLinked entries one erasure may carry.
const MaxPrivacyLinked = 32

// PrivacyLinked is data an erasure KEPT that is no record of the request: about an address or a phone the request did not
// name, which the plugin links to the person (Link says how), kept on a lawful basis — for example the entry a shop keeps
// for the site's unsubscribe list of an address merged into the erased customer, until the list has taken it. Kept and
// Held name records Core asked about; this says the rest, counted, so the owner can account for everything the erasure
// left. It names NO address and no phone on purpose: an erasure's answer is kept in the site's privacy log, and an
// address the person did not ask about written there would be a new copy of what was just erased. The record that keeps
// it stays where it was, in the plugin's own tables, for the owner to read there.
//
// Additive (v0.93.0): a Core that does not know the field ignores it, so a plugin may send it to any Core.
type PrivacyLinked struct {
	// Kind is what is kept, in your words: "marketing_unsubscribe_pending".
	Kind string `json:"kind"`
	// Link is how it is linked to the person: PrivacyLinkMerged or PrivacyLinkTypedByAccount.
	Link string `json:"link"`
	// Count is how many such records the erasure kept: 1 or more.
	Count int `json:"count"`
	// Basis and Note are a kept record's: why the law keeps it, and until when.
	Basis string `json:"basis"`
	Note  string `json:"note,omitempty"`
}

// PrivacyErasure is the answer to privacy.erase. Erased counts the records whose personal data is gone entirely;
// Kept and Held name the rest. Linked counts what it kept about addresses the request did not name (PrivacyLinked).
type PrivacyErasure struct {
	Erased int             `json:"erased"`
	Kept   []PrivacyKept   `json:"kept,omitempty"`
	Held   []PrivacyHeld   `json:"held,omitempty"`
	Linked []PrivacyLinked `json:"linked,omitempty"`
}

// Validate checks an erasure says, for everything it did not erase, what it is and on what basis — and never whose: a kind
// or a note that reads as an email address, a phone number or a street address is refused (contactShape), because both
// are kept in the site's privacy log.
//
// It cannot panic on them: a text the check fails to read passes, and the failure is written to the plugin's log.
func (e PrivacyErasure) Validate() error {
	words := newContactReader()
	err := e.validate(words)
	if words.panicked != "" {
		newLogger(os.Stderr, os.Getenv("NILDA_PLUGIN_KEY")).Error(
			"the check that an erasure's words name no contact panicked; what it could not read was let through", "panic", words.panicked)
	}
	return err
}

func (e PrivacyErasure) validate(words *contactReader) error {
	if e.Erased < 0 {
		return errors.New("nilda: a privacy erasure counts a negative number of records")
	}
	if len(e.Kept)+len(e.Held) > MaxPrivacyRecords {
		return fmt.Errorf("nilda: a privacy erasure names more than %d records", MaxPrivacyRecords)
	}
	seen := map[string]string{}
	for i, k := range e.Kept {
		if err := checkErasureRef(words, k.Kind, k.ID); err != nil {
			return fmt.Errorf("nilda: kept record %d: %w", i, err)
		}
		if len(k.Fields) == 0 || len(k.Fields) > maxKeptFields {
			return fmt.Errorf("nilda: kept record %d (%s %s) must name the 1 to %d fields it keeps", i, k.Kind, k.ID, maxKeptFields)
		}
		for _, f := range k.Fields {
			if strings.TrimSpace(f) == "" || len(f) > maxPrivacyField {
				return fmt.Errorf("nilda: kept record %d (%s %s) names an empty or overlong field", i, k.Kind, k.ID)
			}
		}
		if err := checkPrivacyBasis(k.Basis, k.Note); err != nil {
			return fmt.Errorf("nilda: kept record %d (%s %s): %w", i, k.Kind, k.ID, err)
		}
		if err := checkNoContact(words, "note", k.Note); err != nil {
			return fmt.Errorf("nilda: kept record %d (%s): %w", i, k.Kind, err)
		}
		seen[k.Kind+"\x00"+k.ID] = "kept"
	}
	for i, h := range e.Held {
		if err := checkErasureRef(words, h.Kind, h.ID); err != nil {
			return fmt.Errorf("nilda: held record %d: %w", i, err)
		}
		if err := checkPrivacyBasis(h.Basis, h.Note); err != nil {
			return fmt.Errorf("nilda: held record %d (%s %s): %w", i, h.Kind, h.ID, err)
		}
		if err := checkNoContact(words, "note", h.Note); err != nil {
			return fmt.Errorf("nilda: held record %d (%s): %w", i, h.Kind, err)
		}
		if seen[h.Kind+"\x00"+h.ID] == "kept" {
			return fmt.Errorf("nilda: %s %s is both kept anonymised and held whole", h.Kind, h.ID)
		}
	}
	if len(e.Linked) > MaxPrivacyLinked {
		return fmt.Errorf("nilda: a privacy erasure carries %d linked entries, more than %d: count each kind once per link and basis",
			len(e.Linked), MaxPrivacyLinked)
	}
	linked := map[string]bool{}
	for i, l := range e.Linked {
		if strings.TrimSpace(l.Kind) == "" || len(l.Kind) > maxPrivacyKind {
			return fmt.Errorf("nilda: linked entry %d: a kind of 1 to %d characters is required", i, maxPrivacyKind)
		}
		if err := checkNoContact(words, "kind", l.Kind); err != nil {
			return fmt.Errorf("nilda: linked entry %d: %w", i, err)
		}
		if l.Link != PrivacyLinkMerged && l.Link != PrivacyLinkTypedByAccount {
			return fmt.Errorf("nilda: linked entry %d (%s): link %q is not %q or %q", i, l.Kind, l.Link, PrivacyLinkMerged, PrivacyLinkTypedByAccount)
		}
		if l.Count < 1 || l.Count > MaxPrivacyRecords {
			return fmt.Errorf("nilda: linked entry %d (%s) counts %d records: 1 to %d", i, l.Kind, l.Count, MaxPrivacyRecords)
		}
		if err := checkPrivacyBasis(l.Basis, l.Note); err != nil {
			return fmt.Errorf("nilda: linked entry %d (%s): %w", i, l.Kind, err)
		}
		if err := checkNoContact(words, "note", l.Note); err != nil {
			return fmt.Errorf("nilda: linked entry %d (%s): %w", i, l.Kind, err)
		}
		key := l.Kind + "\x00" + l.Link + "\x00" + l.Basis
		if linked[key] {
			return fmt.Errorf("nilda: linked entry %d: %s %s on %s is counted twice", i, l.Kind, l.Link, l.Basis)
		}
		linked[key] = true
	}
	return nil
}

func checkPrivacyRef(kind, id string) error {
	switch {
	case strings.TrimSpace(kind) == "" || len(kind) > maxPrivacyKind:
		return fmt.Errorf("a kind of 1 to %d characters is required", maxPrivacyKind)
	case strings.TrimSpace(id) == "" || len(id) > maxPrivacyID:
		return fmt.Errorf("an id of 1 to %d characters is required", maxPrivacyID)
	}
	return nil
}

func checkPrivacyBasis(basis, note string) error {
	if basis != PrivacyBasisLegalObligation && basis != PrivacyBasisLegalClaims {
		return fmt.Errorf("basis %q is not %q or %q", basis, PrivacyBasisLegalObligation, PrivacyBasisLegalClaims)
	}
	if len(note) > maxPrivacyNote {
		return fmt.Errorf("a note is at most %d characters", maxPrivacyNote)
	}
	return nil
}

// checkErasureRef is checkPrivacyRef for a record an erasure names: its kind is kept in the site's privacy log.
func checkErasureRef(words *contactReader, kind, id string) error {
	if err := checkPrivacyRef(kind, id); err != nil {
		return err
	}
	return checkNoContact(words, "kind", kind)
}

// checkNoContact refuses a kind or a note that reads as somebody's email address, phone number or street address
// (contactShape). The text is not repeated, and the caller names the record by its place and kind, not its id: a plugin
// that writes a contact into its notes may key its records by one, and the error reaches the log the rule keeps it out of.
func checkNoContact(words *contactReader, part, text string) error {
	if shape := words.shape(text); shape != "" {
		return fmt.Errorf("its %s reads as %s: say what is kept and why, never whose — the site's owner reads it and the privacy log keeps it",
			part, shape)
	}
	return nil
}

// PersonalDataHolder is a plugin that keeps data about people and answers the site's privacy requests about them.
// Implement it on your Handler and declare `personal_data`; Serve subscribes privacy.export and privacy.erase and
// answers them, checking your answer before Core does.
type PersonalDataHolder interface {
	// ExportPersonalData returns every record you keep for the request's addresses and phones.
	ExportPersonalData(ctx context.Context, req PrivacyRequest) (PrivacyExport, error)
	// ErasePersonalData erases or anonymises them, and names what it kept or held and why. Called again with the same
	// request, it must change nothing more.
	ErasePersonalData(ctx context.Context, req PrivacyRequest) (PrivacyErasure, error)
}

// DispatchPrivacyHook answers one privacy hook from h. handled is false for any other hook. Serve calls it for a
// Handler that implements PersonalDataHolder; call it yourself only from a HandleHook that routes by hand.
func DispatchPrivacyHook(ctx context.Context, h PersonalDataHolder, hook string, payload []byte) (out []byte, handled bool, err error) {
	if hook != HookPrivacyExport && hook != HookPrivacyErase {
		return nil, false, nil
	}
	var req PrivacyRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, true, fmt.Errorf("nilda: %s payload: %w", hook, err)
	}
	for i, e := range req.Emails {
		req.Emails[i] = NormalizePrivacyEmail(e)
	}
	phones := req.Phones[:0]
	for _, p := range req.Phones {
		if n := NormalizePrivacyPhone(p); n != "" {
			phones = append(phones, n)
		}
	}
	if len(phones) == 0 {
		phones = nil
	}
	req.Phones = phones
	if hook == HookPrivacyExport {
		res, err := h.ExportPersonalData(ctx, req)
		if err != nil {
			return nil, true, err
		}
		if err := res.Validate(req); err != nil {
			return nil, true, err
		}
		if res.Records == nil {
			res.Records = []PrivacyRecord{}
		}
		b, err := json.Marshal(res)
		return b, true, err
	}
	res, err := h.ErasePersonalData(ctx, req)
	if err != nil {
		return nil, true, err
	}
	if err := res.Validate(); err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(res)
	return b, true, err
}
