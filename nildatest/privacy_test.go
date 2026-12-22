package nildatest

import (
	"cmp"
	"context"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// memBook is a guest book in memory: rows by email and by phone (as the guest typed it), one with a paid deposit
// (kept for the accounts once anonymised) and one under an open chargeback (held whole).
type memBook struct {
	rows map[string]memRow
	// lie makes it report the erasure and keep the rows; recount makes the second erase count again; holdUnknown
	// holds a record it never had; leakPhone answers about another guest's phone too; byEmail names the address of a
	// row it found by phone.
	lie, recount, holdUnknown, leakPhone, byEmail, relink bool
	erases                                                int
	// note is what it says of a held record, in place of an ordinary one.
	note string
}

type memRow struct {
	email, phone    string
	deposit, appeal bool
}

func newMemBook() *memBook {
	return &memBook{rows: map[string]memRow{
		"b1": {email: "guest@example.com", phone: "+43 660 1234567"},
		"b2": {email: "guest@example.com", phone: "+43 (660) 123 45 67", deposit: true},
		"b3": {email: "guest@example.com", phone: "0043 660 1234567", appeal: true},
		"b9": {email: "other@example.com", phone: "+43 660 9999999"},
	}}
}

func (m *memBook) ExportPersonalData(_ context.Context, req nilda.PrivacyRequest) (nilda.PrivacyExport, error) {
	var out nilda.PrivacyExport
	for id, r := range m.rows {
		rec := nilda.PrivacyRecord{Kind: "booking", ID: id, Data: map[string]any{"deposit": r.deposit}}
		switch {
		case req.Asked(r.email):
			rec.Email = r.email
		case req.AskedPhone(r.phone) && m.byEmail:
			rec.Email = r.email
		case req.AskedPhone(r.phone), m.leakPhone && r.phone != "" && len(req.Phones) > 0:
			rec.Phone = r.phone
		default:
			continue
		}
		out.Records = append(out.Records, rec)
	}
	return out, nil
}

func (m *memBook) ErasePersonalData(_ context.Context, req nilda.PrivacyRequest) (nilda.PrivacyErasure, error) {
	var out nilda.PrivacyErasure
	for id, r := range m.rows {
		if !req.Asked(r.email) && !req.AskedPhone(r.phone) {
			continue
		}
		switch {
		case r.appeal:
			out.Held = append(out.Held, nilda.PrivacyHeld{Kind: "booking", ID: id, Basis: nilda.PrivacyBasisLegalClaims,
				Note: cmp.Or(m.note, "a chargeback is open")})
			continue
		case r.deposit:
			out.Kept = append(out.Kept, nilda.PrivacyKept{Kind: "booking", ID: id, Basis: nilda.PrivacyBasisLegalObligation,
				Fields: []string{"amount", "currency", "paid_at"}})
		default:
			out.Erased++
		}
		if !m.lie {
			r.email, r.phone = "", "" // anonymised: no longer found by the address or the phone
			m.rows[id] = r
		}
	}
	if m.recount && m.erases > 0 {
		out.Erased++ // the second run counts a record it already erased
	}
	if m.relink || m.erases == 0 {
		// What it kept about an address the request did not name (an address merged into this guest's record): counted,
		// never a record — the first run only, unless relink keeps more each time.
		out.Linked = append(out.Linked, nilda.PrivacyLinked{Kind: "blocklist_hash", Link: nilda.PrivacyLinkMerged, Count: 1,
			Basis: nilda.PrivacyBasisLegalObligation})
	}
	m.erases++
	if m.holdUnknown {
		out.Held = append(out.Held, nilda.PrivacyHeld{Kind: "booking", ID: "nowhere", Basis: nilda.PrivacyBasisLegalClaims})
	}
	return out, nil
}

// The round Core runs — export, erase, export again — passes for a holder that does what it says, and names the
// lie for one that does not.
func TestCheckPersonalDataHolder(t *testing.T) {
	ctx := context.Background()
	if err := CheckPersonalDataHolder(ctx, newMemBook(), " Guest@Example.com"); err != nil {
		t.Fatalf("a correct holder failed the round: %v", err)
	}
	if got := newMemBook().rows["b9"].email; got != "other@example.com" {
		t.Fatalf("fixture: %q", got)
	}

	for name, c := range map[string]struct {
		book *memBook
		want string
	}{
		"says erased, keeps the rows":    {&memBook{rows: newMemBook().rows, lie: true}, "still returns"},
		"counts again on the second run": {&memBook{rows: newMemBook().rows, recount: true}, "second erase"},
		"holds a record it never had":    {&memBook{rows: newMemBook().rows, holdUnknown: true}, "never returned"},
		"keeps more each time it erases": {&memBook{rows: newMemBook().rows, relink: true}, "second erase"},
	} {
		err := CheckPersonalDataHolder(ctx, c.book, "guest@example.com")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error saying %q", name, err, c.want)
		}
	}

	// A note that says whose record it kept puts the erased person back into the site's privacy log: the author's own
	// test refuses it, as Serve and Core do.
	for note, want := range map[string]string{
		"kept for guest@example.com":   "its note reads as an email address",
		"kept for +43 660 1234567":     "its note reads as a phone number",
		"delivered to Hauptstraße 12a": "its note reads as a street address",
	} {
		err := CheckPersonalDataHolder(ctx, &memBook{rows: newMemBook().rows, note: note}, "guest@example.com")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a held record noted %q: got %v, want an error saying %q", note, err, want)
		}
	}

	// A holder that finds nothing proves nothing: the author is told to seed a record first.
	if err := CheckPersonalDataHolder(ctx, newMemBook(), "nobody@example.com"); err == nil ||
		!strings.Contains(err.Error(), "found nothing") {
		t.Errorf("an empty round passed: %v", err)
	}
}

// The same round asked by phone (B31): a holder that finds its guests by phone answers with records naming the phone,
// erases them, and changes nothing the second time; a record about another phone refuses the whole answer.
func TestCheckPersonalDataHolderByPhone(t *testing.T) {
	ctx := context.Background()
	if err := CheckPersonalDataHolderByPhone(ctx, newMemBook(), "+43 660 1234567"); err != nil {
		t.Fatalf("a correct holder failed the phone round: %v", err)
	}
	for name, c := range map[string]struct {
		book *memBook
		want string
	}{
		"says erased, keeps the rows":      {&memBook{rows: newMemBook().rows, lie: true}, "still returns"},
		"counts again on the second run":   {&memBook{rows: newMemBook().rows, recount: true}, "second erase"},
		"answers about another phone too":  {&memBook{rows: newMemBook().rows, leakPhone: true}, "not asked about"},
		"names the address, not the phone": {&memBook{rows: newMemBook().rows, byEmail: true}, "not asked about"},
	} {
		err := CheckPersonalDataHolderByPhone(ctx, c.book, "0043 660 1234567")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error saying %q", name, err, c.want)
		}
	}
	if err := CheckPersonalDataHolderByPhone(ctx, newMemBook(), "0660 7654321"); err == nil ||
		!strings.Contains(err.Error(), "found nothing") {
		t.Errorf("an empty phone round passed: %v", err)
	}
	if err := CheckPersonalDataHolderByPhone(ctx, newMemBook(), "12"); err == nil ||
		!strings.Contains(err.Error(), "not a phone") {
		t.Errorf("a phone that normalises to nothing was checked: %v", err)
	}
}
