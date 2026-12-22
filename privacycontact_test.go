package nilda

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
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
		"(555) 123-4567", "555-123-4567", "555.123.4567", "1 555 123 4567", "for 555-1234", "Contact: 612 345 678", "pour 12 34 56 78", "call 9123 4567",
		"0660\u00a01234567", "0660\u20111234567", "0660\u20131234567", "＋43 660 1234567", "06\u200b60 1234567",
		"Tel. 6601234567", "phone: 5551234", "Phone number 6601234567", "Telefonnummer: 1234567", "تلفن: 22334455", "phone_6601234567", "WhatsApp 436601234567",
		"kept since 2026-01-02 for 0660 1234567", "0660 1234567 2026-01-02", "+436601234567 2026-01-02", "order 1042, 0660 1234567", "order 12 0660 1234567",
		"guest_06601234567", "booking 0660 1234567", "555-123-4567 555-123-4568", "for Lena (0660 1234567)",
		"06601234567", "0660/1234567", "0660-1234567", "06.12.34.56.78", "Lena Gruber 0660/1234567", "SMS sent to 06601234567 on 2026-01-02", "llamar al 612 345 678",
		"guest_0660_1234567", "guest_555_123_4567", "+43_660_1234567", "sms_06601234567", "Tél. 612345678", "cell: 5551234567", "Mob: 6601234567",
		"Handynr. 6601234567", "SMS to 5551234567", "phoneNumber: 06601234567", `{"phoneNumber":"06601234567"}`, "mobileNumber: 6601234567", "contactNumber: 06601234567",
		"phonenumber: 555-123-4567", "Mobilfunknummer: 06601234567", "Rückrufnummer: 6601234567", "رقم الموبايل: 01012345678", "رقم المحمول 01012345678", "رقم الفاكس 0112345678",
		"شماره گوشی ۰۹۱۲۳۴۵۶۷۸۹", "booking 0151 1234 5678", "AB12 0660 1234567 BE68 5390 0754 7034", "Rufnummer: 06601234567", "Kontaktnummer: 6601234567", "Notfallnummer: 06601234567", "Festnetznummer: 0316/123456", "Faxnr. 0316/123456",
		"شماره تماس ۰۹۱۲۳۴۵۶۷۸۹", "شماره مهمان ۰۹۱۲۳۴۵۶۷۸۹", "شماره واتساپ ۰۹۱۲۳۴۵۶۷۸۹", "رقم الاتصال 0501234567", "رقم التواصل: 0501234567", "رقم الواتساب: 0501234567",
		"Contact number: 06601234567", "guest number 06601234567", "order 1042:06601234567", "#1042:06601234567", "1:0660/1234567", "ref AB12 0660 1234567",
		"TV55 0660 1234 5678", "order 1042 555-123-4567", "order 1042 (555) 123-4567",
		`{"phone":"6601234567"}`, "order 1042 06601234567", "0660\ufe0f1234567", "0660\u034f1234567", "Guest: 06601234567",
	},
	shapeStreet: {
		"12 Main Street", "221b Baker St", "12 main street", "delivered to 1600 Pennsylvania Avenue NW", "5 Abbey Rd.", "12 Main St Springfield", "10 5th Avenue",
		"12 Elm Court, London", "4 Privet Drive", "7 Kings Road",
		"Hauptstraße 12", "hauptstrasse 12a", "Hauptstr. 5", "Mariahilfer Str. 45/3/12", "Mariahilfer Straße 45", "Neubaugasse 7", "Kastanienallee 12",
		"Karl-Renner-Ring 3", "Kärntner Ring 5", "Straße des 17. Juni 135", "Am Hof 5, 1010 Wien", "Hauptplatz 3, A-8010 Graz", "Via Roma 12, 00184 Roma",
		"12 rue de la Paix", "12, rue de Rivoli", "5 bis avenue Foch", "3 place de la République", "Calle Mayor, 12", "calle mayor 12", "C/ Alcalá 5",
		"Avda. de América nº 3", "Plaza Mayor, 1", "خیابان ولیعصر، کوچه یاس، پلاک ۱۲", "خيابان وليعصر پلاك ۱۲", "شارع الملك فهد 12", "شارع الملك فهد، مبنى ١٢", "١٢ شارع التحرير",
		"hauptstrasse_12", "12 High Street", "12 High Street, London", "Hauptstraße 12/2/14", "Neubaugasse 7/1/12", "Hauptstraße Nr. 12", "12 Main  Street", "Hauptstraße  12",
		"12B rue de Rivoli", "شارع الملك فهد، المبنى 12", "Paseo de Gracia 12", "4 Royal Crescent, Bath",
		"خیابان آزادی، شماره ۱۲", "بلوار کشاورز، شماره ۱۲", "Hauptplatz 3, A-9500 Villach", "Bahnhofplatz 1, CH-8000 Zürich",
		"Rathausplatz 1, 3100 Sankt Pölten", "Kornmarkt 2, 6900 Bregenz", "delivered to Paseo de Gracia 12 and invoiced", "Avenida de América 12 piso 3", "کوچه یاس، شماره ۵", "2045 Oak Street", "2012 Main Street, Springfield",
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
		// Only a phone's shape, and no word that says whose.
		"555-1234", "612 345 678", "12 34 56 78", "9123 4567",
		// What the cold reviews of the rule found refused.
		"Rental 01.07-15.07.2026, deposit returned.", "Alquiler 01/07-15/07/2026, fianza devuelta.", "Seminar 10-12.07.2026, drei Tage.", "Workshop 04/05.12.2026, paid.",
		"Newsletter 12, 4812 Empfänger", "Gruppe 3, 1234 Mitglieder.", "Spendenlauf 2026, 4812 Teilnehmer.", "Campaign 12, 4812 Sent, 2201 Opened.",
		"Rechnungen 998-1003 bleiben sieben Jahre.", "Bestellungen 10456 10460 anonymisiert.", "Gutscheincode 1234-5678-9012 eingelöst.", "Lizenzschlüssel 4821-7733-1290 gesperrt",
		"Carte cadeau 1234-5678-9012", "Tarjeta regalo 1234-5678-9012", "کارت هدیه 1234-5678-9012", "بطاقة هدية 1234-5678-9012", "Credit note 0123456789", "UPC 012345678905",
		"Barcode 0123456789012", "Gutschrift 0123456789", "Stornorechnung 0123456789", "Quittung 0123456789", "Avoir n° 0123456789", "Bon de livraison 0123456789",
		"Numéro de série 0123456789", "Numéro de suivi : 0123456789", "Número de seguimiento: 0123456789", "Albarán 0123456789", "شناسه ۰۱۲۳۴۵۶۷۸۹", "رسید ۰۱۲۳۴۵۶۷۸۹", "بلیط ۰۱۲۳۴۵۶۷۸۹",
		"إيصال 0123456789", "الاشتراك 0123456789", "الشحنة 0123456789", "Aufbewahrt nach GoBD (BMF IV A 4 - S 0316/19/10003 :001).",
		"Booking of 1 bowling lane for 6 players on 12 June.", "1 swimming lane for 2 hours", "1 carbon road bike rental", "2 off road tours", "10 km road race entry.",
		"4 vegan street food menus", "Order line: 1 External Hard Drive, EUR 89.00", "Item: 1 Test Drive, no charge", "1 Parking Place, 3 days.", "2 Pickleball Court, 90 minutes",
		"Donation receipt issued under EIN 12-3456789.", "Held since 2026-01-15 18:30:00.123456789 +0100 CET m=+0.012345678",
		"Kept with the address replaced by deleted-1042@anonymised.invalid.", "Commande de 3 BD Astérix, expédiée.", "1 place du Festival, tarif réduit.",
		"Teatro de calle para 12 personas, 120 €.", "Waschstraße 2, Termin 14:30", "Consent given in Chrome 120.0.6099.109 on Windows.", "Windows 10.0.19045.3803",
		"Exported to export_2026-01-15_18-30-00.csv", "export_2026_01_15_18_30_00", "Marketplace sale on eBay 12-34567-89012", "UPS parcel 1Z 999 AA1 01 2345 6784",
		"FedEx 7712 3456 7890", "Customs tariff 0901.21.00, 2 kg coffee.", "Gift card balance 125 000 000 Toman", "Société RCS Paris 732 829 320", "CUIT 30-12345678-9",
		"RUT 12.345.678-9", "KBO 0123.456.789", "Chambres 101 102 104, 3 nuits.", "شعبه خیابان آزادی، نوبت شماره ۱۲.",
		"Vertragsnummer: 0123456789", "Auftragsnummer: 0123456789", "Mandatsreferenz: 0123456789", "Lieferschein: 0123456789", "Transaktion: 0123456789",
		"Rechnungsnr.: 0123456789", "Bestellnr. 0123456789", "Contract: 0123456789", "Membership: 0123456789", "Licence: 0123456789", "Tracking: 0123456789", "PayPal: 0123456789",
		"Contrat : 0123456789", "Suscripción: 0123456789", "کد رهگیری: ۰۱۲۳۴۵۶۷۸۹", "شماره تراکنش: ۰۱۲۳۴۵۶۷۸۹", "رقم المعاملة: 0123456789", "رقم التتبع: 0123456789",
		"Licence key: 555-123-4567", "Voucher: 123-4567", "Gift card: 1234 5678",
		"Rental: 24.12.2026-02.01.2027", "Period: 2026-01-01/2026-12-31", "Zeitraum: 01/2026-12/2026", "Termin: 24.12.26 18:30",
		"Refunded to IBAN DE89 3704 0044 0532 0130 00", "to CH93 0076 2011 6238 5295 7", "to NL91 ABNA 0417 1643 00", "SIREN : 732 829 320", "ABN: 51 824 753 556", "CPF: 123.456.789-09",
		"2026-12-000123", "Seats: 101 102 103 104", "Seats 12 13 14 15", "Opening hours: 0800-1700", "Amount: 100.000-200.000 EUR", "Balance: 123 456 789 points",
		"Loyalty level 3, 5000 Points left", "Course 12, 1500 Credits", "Plan 3, 1200 USD a year", "2025 Donation Drive, receipts kept", "Kept for the 2026 Season Close.",
		"12 Tennis Court, 18:00", "Table 4 roof terrace", "12 cours d'Anglais", "Paseo en barco, 4 personas", "Plaza de parking, 12", "contratos c/ clientes 5",
		"بلیت میدان آزادی، ردیف ۳، شماره ۱۲", "Dispute opened: 2026-12-24", "Subscription period: 2026-01-15 - 2027-01-14", "Course dates: 2026-10-12, 2026-10-19, 2026-10-26",
		"نگهداری تا: ۱۴۱۵-۱۲-۲۹", "2026-12-24T18:30:00Z",
		"kept 7 years (BMF 2021-0.500.123)", "Gift card 1234 0567 8901 2345", "Licence key 1234 0567 8901 2345", "Tracking number: 1234 0567 8901", "Sendungsnummer 0034 0434 1234 5678 9012",
		"SMS 1234567 sent", "SMS: 1000000 sent this year", "client number 1234567", "Newsletter 12, 5000 Empfänger", "Gruppe 3, 1500 Mitglieder", "Room 12, 1200 Guests",
		"Zimmer 101 102 104", "Plätze 12 13 15 16", "Punkte 100 200 500", "VAT GB 123 4567 89", "VAT FR 40 303 265 045", "Konto 0532-0130-00", "iban de89 3704 0044 0532 0130 00",
		"BE68 5390 0754 7034 is kept", "BE68 5390 0754 7034 for 7 years", "Remboursé sur BE68 5390 0754 7034 pour la commande 1042", "IBAN SE45 5000 0000 0583 9825 7466 was refunded",
		"LT12 1000 0111 0100 1000 kept", "VAT no. GB 123 4567 89", "VAT number: GB 123 4567 89", "TVA FR 40 303 265 045", "N° TVA : FR 40 303 265 045", "USt-IdNr. BE 0123.456.789",
		"VAT number IT 01234567890", "Tracking number 1234 567 890 1234", "Kontonummer 12 345 678 9012", "Seats 1042 200 300 4000", "Rechnung 1042 (14) 202600",
		"Widerrufnummer: 1000456", "Abrufnummer 4500012345", "Aufrufnummer: 1000456", "فروشگاه خیابان آزادی، فاکتور شماره ۱۰۴۲", "تحویل در خیابان آزادی، سفارش شماره ۱۲۳۴",
		"Tracking number 9400 1118 0922 3033 0054 23", "Sendungsnummer 0034 0434 1234 5678 90", "SMS to 1000000 subscribers", "SMS an 1234567 Empfänger", "Call no. 1000456 logged",
		"Anruf Nr. 1000456", "le numéro de client 123 456 789", "número de cliente: 123 456 789", "SMS-0123456789", "Avenida Festival 2026", "Camino de Santiago 2026",
		"Kept for the 2026 Wall Street Conference", "Newsletter 12, 5250 Empfänger", "Gruppe 3, 1250 Mitglieder",
		"ref \u212a\u212a11\u212a\u212a\u212a\u212a\u212a\u212a\u212a\u212a",
		"Paseo Marítimo, 4 personas", "Camino de Santiago, 12 etapas", "Avenida Festival, 2 entradas",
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
			return PrivacyErasure{Kept: []PrivacyKept{{Kind: k, ID: "id@example.com", Fields: []string{"amount"}, Basis: PrivacyBasisLegalObligation, Note: n}}}
		},
		"held record 0": func(k, n string) PrivacyErasure {
			return PrivacyErasure{Held: []PrivacyHeld{{Kind: k, ID: "id@example.com", Basis: PrivacyBasisLegalClaims, Note: n}}}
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
				if !strings.Contains(msg, where) || !strings.Contains(msg, "its "+part+" reads as "+shape) ||
					strings.Contains(msg, secret) || strings.Contains(msg, "id@example.com") {
					t.Errorf("%s: %s in its %s is refused with %q", where, shape, part, msg)
				}
			}
		}
	}
}

// A contact is found wherever it stands in a note, and an ordinary note stays ordinary beside another: after a plain word
// as after a colon, which hid two mistakes from the first version of this test.
func TestAContactIsFoundInsideANote(t *testing.T) {
	// "for" says whose a number with only a phone's shape is; "is open:" says nothing.
	onlyAShape := map[string]bool{"555-1234": true, "612 345 678": true, "12 34 56 78": true, "9123 4567": true}
	for before, whose := range map[string]bool{"Kept whole while a dispute is open: ": false, "kept for ": true, "Kept (": false, "نگهداری برای ": true} {
		for want, texts := range contactTexts {
			for _, s := range texts {
				want := want
				if whose && onlyAShape[s] {
					want = shapePhone
				}
				if got := contactShape(before + s + ", until 2026-12-31 (order 1000045678)."); got != want {
					t.Errorf("%q after %q reads as %q, want %q", s, before, got, want)
				}
			}
		}
	}
}

// Every day of a year, in every form a note writes one, is a date.
func TestNoDayOfTheYearIsAPhone(t *testing.T) {
	for day := time.Date(2026, 1, 1, 18, 30, 0, 0, time.UTC); day.Year() < 2028; day = day.AddDate(0, 0, 1) {
		for _, layout := range []string{"2006-01-02", "2006/01/02", "2006.01.02", "02.01.2006", "2.1.2006", "2. 1. 2006", "02/01/2006", "01/02/2006", "1/2/2006", "02-01-2006",
			"02.01.06", "02/01/06", "20060102", "20060102-150405", "2006-01-02 15:04", "2006-01-02T15:04:05Z07:00", "02.01.2006 15:04", "02.01.06 15.04", "01/2006", "2 January 2006", "Jan 2, 2006"} {
			d := day.Format(layout)
			notes := []string{d, "since " + d, "Paid: " + d, "(" + d + ")", d + " chargeback opened", "from " + d + " to " + d, d + " - " + d, "order 7 " + d}
			if !strings.Contains(layout, " ") {
				notes = append(notes, d+"-"+d)
			}
			for _, note := range notes {
				if got := contactShape(note); got != "" {
					t.Fatalf("%q reads as %q", note, got)
				}
			}
		}
	}
}

// Nothing a plugin writes panics the check: it runs on its answer in Serve and again in Core.
func FuzzContactShape(f *testing.F) {
	for _, texts := range contactTexts {
		for _, s := range texts {
			f.Add(s)
		}
	}
	f.Fuzz(func(_ *testing.T, s string) { contactShape(s) })
}

// The same over texts built of the pieces the patterns look for, which random bytes seldom reach: a letter that folds to
// an ASCII one stopped the first version of the IBAN check.
func TestNoMixOfItsOwnPiecesPanicsTheContactRule(t *testing.T) {
	pieces := strings.Split("0|00|0660|1234567|555|12|2026|01|1042|+|(|)|-|.|/|–|_| | |,|:|#|@|a|AB|AB12|BE68|\u212a|\u212a\u212a11|\u212a\u212a\u212a\u212a|KK11|\u017f|İ|ß|order|tel|no.|شماره|خیابان|پلاک|رقم|ال|"+
		"Main|Street|Straße|Calle|C/|Avenida|A-|Wien|EUR|€|\u200b|\xff|٠|۹|𝟗|\n|\"", "|")
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 60_000 {
		var b strings.Builder
		for range 1 + rnd.IntN(14) {
			b.WriteString(pieces[rnd.IntN(len(pieces))])
		}
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("%q: %v", b.String(), p)
				}
			}()
			contactShape(b.String())
		}()
	}
}

// A panic in the rule never reaches the plugin, whose erasure is done by then: the text it was reading passes, a refusal
// for any other reason still stands, and the first panic is kept once, without the text.
func TestAPanicInTheContactRuleLetsTheTextPass(t *testing.T) {
	calls := 0
	words := newContactReader()
	words.read = func(text string) string {
		if strings.Contains(text, "unreadable") {
			calls++
			var none []int
			_ = none[calls]
		}
		return contactShape(text)
	}
	held := func(id, note string) PrivacyHeld {
		return PrivacyHeld{Kind: "booking", ID: id, Basis: PrivacyBasisLegalClaims, Note: note}
	}
	answer := PrivacyErasure{Held: []PrivacyHeld{held("1", "unreadable lena"), held("2", "unreadable lena"), held("3", "unreadable too")}}
	if err := answer.validate(words); err != nil {
		t.Fatalf("a text the rule panicked on was refused: %v", err)
	}
	if calls != 2 {
		t.Errorf("the rule read two texts %d times", calls)
	}
	if !strings.HasPrefix(words.panicked, "runtime error: index out of range [1]") || strings.Contains(words.panicked, "lena") {
		t.Errorf("kept %.120q, want the first panic without the text", words.panicked)
	}
	answer.Held = append(answer.Held, held("4", "kept for guest@example.com"))
	if err := answer.validate(words); err == nil || !strings.Contains(err.Error(), "held record 3 (booking): its note reads as an email address") {
		t.Errorf("after a panic, an address in another note: %v", err)
	}
	if fresh := newContactReader(); fresh.shape("kept for guest@example.com") != shapeEmail || fresh.panicked != "" {
		t.Error("a reader does not read with the rule")
	}
}
