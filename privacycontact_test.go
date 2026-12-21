package nilda

import (
	"strings"
	"testing"
)

// contactTexts are the texts the rule is held to, each with what it reads as ("" = allowed). The allowed ones include
// every note the shop and the booking plugin send today.
var contactTexts = map[string][]string{
	shapeEmail: {
		"guest@example.com", "kept for lena.gruber+shop@mail.example.co.uk until 2027", "Lena <lena@example.at>", "mailto:o'brien@example.ie",
		`"lena gruber"@example.com`, "lena@müller.de", "لنا@مثال.ایران", "lena@xn--mller-kva.de", "lena＠example．com", "le\u200bna@exam\u00adple.com",
		"lena@[192.168.0.1]", "guest_lena@example.com", "(lena@example.com)", "LENA@EXAMPLE.COM.",
	},
	shapePhone: {
		"+43 660 1234567", "+436601234567", "+43 (0) 660 123 45 67", "(+43) 660 1234567", "+1 (555) 123-4567", "+1-555-123-4567", "+44 20 7946 0958",
		"0043 660 1234567", "00436601234567", "0660 1234567", "0660/1234567", "0660 / 123 45 67", "0316-123456", "(0316) 123456", "06601234567",
		"01 23 45 67 89", "01.23.45.67.89", "020 7946 0958", "0 532 123 45 67", "09123456789", "۰۹۱۲ ۳۴۵ ۶۷۸۹", "٠٩١٢٣٤٥٦٧٨٩", "+۹۸ ۹۱۲ ۳۴۵ ۶۷۸۹",
		"(555) 123-4567", "555-123-4567", "555.123.4567", "1 555 123 4567", "555-1234", "612 345 678", "12 34 56 78", "9123 4567",
		"0660\u00a01234567", "0660\u20111234567", "0660\u20131234567", "＋43 660 1234567", "06\u200b60 1234567",
		"Tel. 6601234567", "phone: 5551234", "Phone number 6601234567", "Telefonnummer: 1234567", "تلفن: 22334455", "phone_6601234567", "WhatsApp 436601234567",
		"kept since 2026-01-02 for 0660 1234567", "0660 1234567 2026-01-02", "+436601234567 2026-01-02", "order 1042, 0660 1234567", "order 12 0660 1234567",
		"guest_06601234567", "booking 0660 1234567", "555-123-4567 555-123-4568", "for Lena (0660 1234567)",
	},
	shapeStreet: {
		"12 Main Street", "221b Baker St", "12 main street", "delivered to 1600 Pennsylvania Avenue NW", "5 Abbey Rd.", "12 Main St Springfield", "10 5th Avenue",
		"12 Elm Court, London", "4 Privet Drive", "7 Kings Road",
		"Hauptstraße 12", "hauptstrasse 12a", "Hauptstr. 5", "Mariahilfer Str. 45/3/12", "Mariahilfer Straße 45", "Neubaugasse 7", "Kastanienallee 12",
		"Karl-Renner-Ring 3", "Kärntner Ring 5", "Straße des 17. Juni 135", "Am Hof 5, 1010 Wien", "Hauptplatz 3, A-8010 Graz", "Via Roma 12, 00184 Roma",
		"12 rue de la Paix", "12, rue de Rivoli", "5 bis avenue Foch", "3 place de la République", "Calle Mayor, 12", "calle mayor 12", "C/ Alcalá 5",
		"Avda. de América nº 3", "Plaza Mayor, 1", "خیابان ولیعصر، کوچه یاس، پلاک ۱۲", "خيابان وليعصر پلاك ۱۲", "شارع الملك فهد 12", "شارع الملك فهد، مبنى ١٢", "١٢ شارع التحرير",
		"hauptstrasse_12",
	},
	"": {
		"", "booking", "marketing_unsubscribe_pending", "unmatched_withdrawal", "gift_card_recipient", "back_in_stock", "address", "phone", "email", "phone_number",
		"a chargeback is open", "until the list has taken it", "BAO §132: seven years", "BAO §132: kept seven years",
		// The booking plugin's.
		"BAO §132 / UGB §212: seven years from the end of the payment year, without the guest's name, email or phone.",
		"On a dispute hold since 2026-01-02: kept whole until it is settled and for one month after.",
		"A dispute hold ended on 2026-12-31: kept whole for one month after it.",
		"A payment failure or chargeback entry, kept while the guest's booking is on a dispute hold.",
		"A payment failure or chargeback entry in the recycle bin, kept while the guest's booking is on a dispute hold.",
		// The shop's.
		"Switched off — nobody can sign in as them to spend it; its movements stay as the shop's money does. Its balance, €1,234,567.00, is still owed: the owner is told.",
		"Its balance, IRR 12,500,000, is still owed: the owner is told.",
		"Kept whole while a payment dispute on this order is open, and one month after it settles.",
		"Still open with goods to deliver: the order keeps only what delivering and invoicing it need — your email, delivery and billing address, pickup point, its items' details and shipping labels. They are erased once it is delivered (or a month after its last parcel) or cancelled; the rest is erased now.",
		"Your withdrawal from an order still open: kept with the order until the shop has answered it and the order is delivered or cancelled, then erased with it.",
		"Paid, and its invoice is still to be issued: an invoice names its buyer, so the order is kept whole until it is issued. Ask again after that.",
		"Another address of yours that a newsletter service received (merged into your customer record, or typed by your account at our checkout), kept with its date only until the site's unsubscribe list, which every such service follows, has taken it; then deleted.",
		"The accounting facts of a sale, kept 7 years from the end of the year (BAO §132; 10 for a sale declared through the One-Stop Shop), without the buyer's name, email, phone, street or note.",
		"A keyed hash of the address (not the address) with the moment the person withdrew their marketing consent, kept to honour that withdrawal (GDPR Art. 17(3)(b), 21(3)); no access request returns it after this erasure.",
		"deleted then (GDPR Art. 17(3)(b), 21(3)). Erasing it would let that mail reach it again.",
		// Dates and times.
		"2026-01-02", "until 02.01.2026", "31. 12. 2026", "3/10/2011", "31/10/96 12:30", "2026-01-02 18:00", "2026-01-02 - 2026-02-02", "2026-01-02T18:00:00Z",
		"20260102-180000", "۱۴۰۵/۰۹/۳۰", "01/2026 - 03/2026", "08.00-17.00", "2019-2026", "2025/26 2026/27", "from 2019 2020 2021",
		// Counts, amounts, measures.
		"5000 records", "1000-2000 records", "100-1000 rows", "1200/5000 kept", "1234567", "1 234 567", "1.234.567,00 EUR", "12.500.000 ₫", "612 345 678 EUR", "€ 612 345 678",
		"+1 234 567 IRR", "10.00 - 20.00", "1234.56-2345.67", "48.208176, 16.373819", "1, 2, 3, 4, 5, 6, 7, 8", "99.95 % of 1000000",
		// References.
		"order 1000045678", "order #10000456", "#1000 45678", "order no. 1234-567", "Order 1234 5678 9012", "INV-2026-000123", "2026-000123", "WC-0660123456", "b-1042-5555",
		"order_0123456789", "Rechnung Nr. 2026/00012345", "Rechnungsnummer 123 456 789", "invoice 0123456789", "Regulation (EU) 2016/679", "Art. 6(1)(c) Regulation 2016/679 17(3)",
		"0b6a1d7e-3f7e-4a43-9d1c-446655440000", "ch_3Nf0660123456xyz", "pi_06601234567", "123-4567890-1234567", "AT61 1904 3002 3457 3201", "ATU12345678", "4111 1111 1111 1111",
		"ISBN 978-3-16-148410-0", "192.168.100.200", "1734822000", "سفارش ۱۰۰۰۰۴۵۶۷۸", "transaction 123-456-7890", "VLDB J. 12(3): 211-227 (2003)",
		// Words beside numbers.
		"3 orders on Main Street", "a 2 way street", "12 District Court", "until 2026 High Court rules", "5 May St. Stephen", "Sitzplatz 12", "Stellplatz 7", "Käufer 12", "Catering 12",
		"via Stripe 12", "Rechnungszeile 5", "during 14 days", "1 place VIP", "plaza 5", "Order 12, 1010 Items", "Section 5, 2026 Regulation", "Street 12", "the Hauptstraße shop",
		"pkg@1.2.3", "@nilda", "3 @ 5.00", "guest@localhost", "30 Days Close.", "Registr. 5",
	},
}

func TestContactShapeReadsAnAddressAPhoneAndAStreetAndNothingElse(t *testing.T) {
	for want, texts := range contactTexts {
		for _, s := range texts {
			if got := contactShape(s); got != want {
				t.Errorf("%q reads as %q, want %q", s, got, want)
			}
		}
	}
}

// The rule stands in Validate for a kept, a held and a linked record alike, on the kind and on the note, and the refusal
// says what was found without repeating it: an error reaches the request's answer and the log.
func TestAnErasureNamesNoContactInAKindOrANote(t *testing.T) {
	place := map[string]func(kind, note string) PrivacyErasure{
		"kept record 0": func(k, n string) PrivacyErasure {
			return PrivacyErasure{Kept: []PrivacyKept{{Kind: k, ID: "b-1", Fields: []string{"amount"}, Basis: PrivacyBasisLegalObligation, Note: n}}}
		},
		"held record 0": func(k, n string) PrivacyErasure {
			return PrivacyErasure{Held: []PrivacyHeld{{Kind: k, ID: "b-1", Basis: PrivacyBasisLegalClaims, Note: n}}}
		},
		"linked entry 0": func(k, n string) PrivacyErasure {
			return PrivacyErasure{Linked: []PrivacyLinked{{Kind: k, Link: PrivacyLinkMerged, Count: 1, Basis: PrivacyBasisLegalObligation, Note: n}}}
		},
	}
	for where, answer := range place {
		if err := answer("booking", "BAO §132: seven years, order 1000045678").Validate(); err != nil {
			t.Errorf("%s with an ordinary note: %v", where, err)
		}
		for shape, secret := range map[string]string{shapeEmail: "guest@example.com", shapePhone: "+436601234567", shapeStreet: "Hauptstraße 12"} {
			for part, err := range map[string]error{
				"kind": answer(secret, "").Validate(),
				"note": answer("booking", "kept for "+secret).Validate(),
			} {
				if err == nil {
					t.Errorf("%s: %s in its %s was accepted", where, shape, part)
					continue
				}
				msg := err.Error()
				if !strings.Contains(msg, where) || !strings.Contains(msg, "its "+part+" reads as "+shape) || strings.Contains(msg, secret) {
					t.Errorf("%s: %s in its %s is refused with %q", where, shape, part, msg)
				}
			}
		}
	}
}

// A contact is found wherever it stands in a note, and an ordinary note stays ordinary beside another.
func TestAContactIsFoundInsideANote(t *testing.T) {
	const before, after = "Kept whole while a dispute is open: ", ", until 2026-12-31 (order 1000045678)."
	for want, texts := range contactTexts {
		for _, s := range texts {
			if got := contactShape(before + s + after); got != want {
				t.Errorf("%q inside a note reads as %q, want %q", s, got, want)
			}
		}
	}
}
