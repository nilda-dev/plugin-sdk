package nilda

import (
	"fmt"
	"regexp"
	"runtime/debug"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A PERSON'S CONTACT WRITTEN INTO THE WORDS OF AN ERASURE. A kept, held or linked record's kind and note are free text
// the site's owner reads and the site's privacy log keeps, so an address, a phone number or a street address written
// there is a new copy of what was just erased. contactShape says which of the three a text reads as.
//
// It refuses what is CLEARLY one and lets an ambiguous text pass, because a refused answer costs more than a missed one:
// by then the erasure has happened, and the owner is told it failed.
//
//   - Email: the pattern browsers validate <input type=email> with (WHATWG HTML; RFC 5322's atoms, RFC 5321's quoted
//     local part), in any script, its domain with a dot and a last label that is a word — "guest@localhost" and
//     "pkg@1.2.3" are no person's address.
//   - Phone: a run of digits and phone punctuation, as libphonenumber's PhoneNumberMatcher finds one, 7 to 15 digits
//     (E.164's most), that is WRITTEN as a phone: +43…, 0043…, 0660 123…, (555) 123…, 555-123-4567, or after a word such
//     as "Tel.". Like that matcher it passes over a date, a timestamp and digits inside a longer code; and over an
//     amount, a year's reference (2016/679, 2026-000123), a range, a UUID, an IBAN, an IP address, and a number after "order",
//     "invoice" and their like. Bare digits with no 0, no + and no such word are an order number as often as a phone,
//     and pass; 612 345 678 and 555-1234 are read as a phone only after a word such as "for", "call" or "Contact:".
//   - Street: a house number WITH a street word, in the languages Nilda ships (en, de, fr, es, fa, ar), or a name, a
//     number, a postcode and a town, which reads the same in most of Europe.
//
// THE SAME FILE STANDS IN CORE (internal/plugin/privacycontact.go), which checks every answer again: from the package
// line down the two are held byte for byte by Core's TestThePrivacyContactRuleIsTheSDKs. Change this one, then copy it.

// The three things contactShape names, as a refusal says them.
const (
	shapeEmail  = "an email address"
	shapePhone  = "a phone number"
	shapeStreet = "a street address"
)

// contactReader is contactShape for one answer: remembered per text, because an answer names thousands of records with
// the same few notes, and unable to stop its caller. A panic in the rule reads as no contact — what cannot be read passes,
// as what is ambiguous does, because a refused answer reports a finished erasure as failed.
type contactReader struct {
	read func(text string) string // contactShape
	seen map[string]string
	// panicked is the first panic and where it happened, "" when there was none: for the caller to log once. It never
	// holds the text.
	panicked string
}

func newContactReader() *contactReader {
	return &contactReader{read: contactShape, seen: map[string]string{}}
}

func (c *contactReader) shape(text string) (shape string) {
	if known, ok := c.seen[text]; ok {
		return known
	}
	defer func() {
		if p := recover(); p != nil {
			shape = ""
			if c.panicked == "" {
				c.panicked = fmt.Sprintf("%v\n%s", p, debug.Stack())
			}
		}
		c.seen[text] = shape
	}()
	return c.read(text)
}

// contactShape is what text reads as — shapeEmail, shapePhone or shapeStreet — or "" when it names no contact.
func contactShape(text string) string {
	t := foldContactText(text)
	switch {
	case hasEmail(t):
		return shapeEmail
	case !strings.ContainsAny(t, "0123456789"): // most kinds: a phone and a street both need a digit
		return ""
	case hasPhone(blankNumbersThatAreNoPhone(joinUnderscores(t))):
		return shapePhone
	case hasStreet(blank(strings.ReplaceAll(t, "_", " "), fullDate, false)):
		return shapeStreet
	}
	return ""
}

// joinUnderscores reads the underscore between two digits as the hyphen it stands for in a kind: guest_0660_1234567.
func joinUnderscores(t string) string {
	b := []byte(t)
	for i := 1; i+1 < len(b); i++ {
		if b[i] == '_' && isDigit(b[i-1]) && isDigit(b[i+1]) {
			b[i] = '-'
		}
	}
	return string(b)
}

// foldContactText writes a text the one way the patterns read it: digits of any script as ASCII, all space as one " ",
// the many hyphens as "-" (the dashes that separate as "–"), the full-width marks as their plain ones, the Arabic yeh
// and kaf as the Persian ones, and no invisible character, which would otherwise split a number nobody sees split.
func foldContactText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			continue
		}
		if unicode.IsSpace(r) || unicode.Is(unicode.Z, r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		d, digit := decimalDigit(r)
		switch {
		case digit:
			b.WriteByte('0' + d)
		case r == '–' || r == '—' || r == '―':
			b.WriteRune('–')
		case unicode.Is(unicode.Pd, r) || r == '−':
			b.WriteByte('-')
		case r == '。' || r == '｡':
			b.WriteByte('.')
		case r == '﹫':
			b.WriteByte('@')
		case r == '﹢':
			b.WriteByte('+')
		case r == '،':
			b.WriteByte(',')
		case r == 'ي':
			b.WriteRune('ی')
		case r == 'ك':
			b.WriteRune('ک')
		case r >= '！' && r <= '～': // the full-width forms of ASCII
			b.WriteRune(r - '！' + '!')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---- email -----------------------------------------------------------------------------------------------------------

// hasEmail passes over a domain ending in .invalid, which RFC 6761 keeps for addresses that are nobody's: what a plugin
// that anonymises writes in an address's place.
func hasEmail(t string) bool {
	if !strings.Contains(t, "@") {
		return false
	}
	for _, address := range emailShape.FindAllString(t, -1) {
		if !strings.HasSuffix(strings.ToLower(address), ".invalid") {
			return true
		}
	}
	return false
}

var emailShape = regexp.MustCompile(`(?:[\p{L}\p{M}\p{N}!#$%&'*+/=?^_{|}~.` + "`" + `-]|"[^"]+")@` +
	`(?:(?:[\p{L}\p{M}\p{N}](?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?\.)+(?:\p{L}[\p{L}\p{M}]+|xn--[A-Za-z0-9-]+)|\[[0-9A-Fa-f:.IPv]+\])`)

// ---- numbers that are no phone ---------------------------------------------------------------------------------------

// Every alternative stands longest first: Go takes the first that matches, and "2026-12-2" is not the date in 2026-12-24.
const (
	yearShape  = `(?:1[34]|19|20)\d\d` // 13xx and 14xx: the Persian calendar's
	monthDay   = `(?:[12]\d|3[01]|0?[1-9])`
	monthShape = `(?:1[0-2]|0?[1-9])`
	fullDates  = `(?:` + yearShape + `[-./]` + monthDay + `[-./]` + monthDay + // 2026-01-02, 1405/09/30
		`|` + monthDay + `[-./] ?` + monthDay + `[-./] ?` + yearShape + `)` // 02.01.2026, 31. 12. 2026, 3/10/2011
	anyDate = `(?:` + fullDates + `|` + monthShape + `[-./]` + yearShape + // 01/2026
		`|` + monthDay + `/` + monthDay + `/\d\d|` + monthDay + `\.` + monthDay + `\.\d\d)` // 31/10/96, 24.12.26
	thousands = `\d{1,3}(?:\.\d{3})+`
	clockTime = `(?:[01]\d|2[0-3])(?:00|15|30|45)`
	rangeMark = ` ?[-–/] ?`
)

var (
	uuidShape = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	ibanShape = regexp.MustCompile(`[A-Za-z]{2}\d\d(?: ?[A-Za-z0-9]{4}){2,7}(?: ?[A-Za-z0-9]{1,3})?`)
	timeShape = regexp.MustCompile(`(?:[01]?\d|2[0-4]):[0-5]\d(?::[0-5]\d)?`)
	// fullDate is a date with its whole year, all a street reads as one: Hauptstraße 12/2/14 is a house, a stair and a door.
	fullDate = regexp.MustCompile(fullDates)
	// dateShape is a date or two, the first of which may leave out what they share — 01.07-15.07.2026, 10-12.07.2026 — or
	// one with its time in a file's name.
	dateShape = regexp.MustCompile(anyDate + `(?:` + rangeMark + anyDate + `|[-_ ][0-2]\d-[0-5]\d(?:-[0-5]\d)?)?` +
		`|` + monthDay + `(?:[./]` + monthDay + `)?[./]?` + rangeMark + fullDates)
	compactDate = regexp.MustCompile(`(?:19|20)\d\d(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])`)
	// yearReference: Regulation 2016/679, invoice 2026-000123 or 2026-12-000123, 2019-2026, the ministry's 2021-0.500.123.
	yearReference = regexp.MustCompile(yearShape + `-\d(?:\.\d{3})+|` + yearShape + `[-/]\d{1,8}(?:[-/]\d{1,8})?`)
	ipShape       = regexp.MustCompile(`(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}`)
	twoDecimals   = regexp.MustCompile(`\d+\.\d\d(?: ?[–-] ?\d+\.\d\d)?`)  // 1234.56, 18.00-20.00
	amountRange   = regexp.MustCompile(thousands + rangeMark + thousands)  // 100.000-200.000
	clockRange    = regexp.MustCompile(clockTime + ` ?[-–] ?` + clockTime) // 0800-1700
	// GoBD's reference (S 0316/19/10003), a customs tariff (0901.21.00), a UPS parcel (1Z 999 AA1 01 2345 6784).
	officeNumber = regexp.MustCompile(`S \d{4}(?:-[a-z])?/\d\d/\d{4,5}|1Z(?: ?[0-9A-Z]){16}`)
	tariffNumber = regexp.MustCompile(`\d{4}\.\d\d\.\d\d`)
	bookNumber   = regexp.MustCompile(`97[89][- ]\d{1,5}[- ]\d{1,7}[- ]\d{1,7}[- ]\d`)
)

// blankNumbersThatAreNoPhone takes out of a text the numbers that say plainly what they are, so that what stands beside
// one is still read on its own.
func blankNumbersThatAreNoPhone(t string) string {
	t = blankTimes(blankIBANs(t))
	for _, re := range []*regexp.Regexp{uuidShape, officeNumber, dateShape} {
		t = blank(t, re, false)
	}
	for _, re := range []*regexp.Regexp{compactDate, yearReference, tariffNumber, bookNumber, amountRange, clockRange} {
		t = blank(t, re, true)
	}
	return blank(blank(t, ipShape, false), twoDecimals, false)
}

// blank takes out each whole match. One that is part of a longer number — a digit, or a digit behind one mark, on either
// side — stays; alone, so does one another number stands before.
func blank(t string, re *regexp.Regexp, alone bool) string {
	return replaceWhere(t, re, func(before, _, after string) bool {
		return !endsInNumber(before) && !startsWithNumber(after) && !(alone && endsInDigit(strings.TrimRight(before, " )]")))
	})
}

// blankTimes takes out each 18:30 and 18:30:00 no digit touches: in "order 1042:06601234567" there is none.
func blankTimes(t string) string {
	return replaceWhere(t, timeShape, func(before, _, after string) bool {
		return !endsInDigit(before) && (after == "" || !isDigit(after[0]))
	})
}

// blankIBANs takes out each account number that passes its own check, so no phone is taken for one. The pattern reads on
// into the words behind it — "BE68 5390 0754 7034 is kept" — so a match is tried again without its last group.
func blankIBANs(t string) string {
	var b strings.Builder
	for {
		m := ibanShape.FindStringIndex(t)
		if m == nil {
			return b.String() + t
		}
		iban := t[m[0]:m[1]]
		for !isIBAN(iban) {
			iban = iban[:max(0, strings.LastIndexByte(iban, ' '))]
			if iban == "" {
				break
			}
		}
		if iban == "" {
			b.WriteString(t[:m[0]+2]) // its two letters: what follows may begin another
			t = t[m[0]+2:]
			continue
		}
		b.WriteString(t[:m[0]] + "|")
		t = t[m[0]+len(iban):]
	}
}

// isIBAN is ISO 13616's check: the first four characters moved to the end and the letters read as 10 to 35, the whole
// leaves 1 when divided by 97. The shortest has 15 characters.
func isIBAN(s string) bool {
	s = strings.ToUpper(strings.ReplaceAll(s, " ", ""))
	if len(s) < 15 {
		return false
	}
	rest := 0
	for _, r := range s[4:] + s[:4] {
		if r >= 'A' {
			rest = (rest*100 + int(r-'A') + 10) % 97
		} else {
			rest = (rest*10 + int(r-'0')) % 97
		}
	}
	return rest == 1
}

// replaceWhere writes "|", which joins nothing, for each match that ok says is one, given the text around it.
func replaceWhere(t string, re *regexp.Regexp, ok func(before, match, after string) bool) string {
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(t, -1) {
		if ok(t[:m[0]], t[m[0]:m[1]], t[m[1]:]) {
			b.WriteString(t[last:m[0]])
			b.WriteByte('|')
			last = m[1]
		}
	}
	return b.String() + t[last:]
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func endsInDigit(s string) bool { return s != "" && isDigit(s[len(s)-1]) }

func endsInNumber(s string) bool {
	return endsInDigit(s) || (s != "" && strings.IndexByte("-./+", s[len(s)-1]) >= 0 && (s[len(s)-1] == '+' || endsInDigit(s[:len(s)-1])))
}

func startsWithNumber(s string) bool {
	return s != "" && (isDigit(s[0]) || (len(s) > 1 && strings.IndexByte("-./", s[0]) >= 0 && isDigit(s[1])))
}

// ---- phone -----------------------------------------------------------------------------------------------------------

// The digits a phone number has: a local number's 7 to E.164's 15.
const (
	minPhoneShape = 7
	maxPhoneShape = 15
)

var (
	// numberRun is digits with the punctuation a phone is written with between them, at most four marks at a time.
	numberRun   = regexp.MustCompile(`[(\[]?(?:\+ ?)?[(\[]?\d(?:[ ().\[\]/–-]{0,4}\d)*`)
	numberGroup = regexp.MustCompile(`\d+`)
	lastWords   = regexp.MustCompile(`(?:([\p{L}\p{M}]+)[ .:#=()°º/"'-]+)?([\p{L}\p{M}]+)[ .:#=()°º"']*$`)
	codePrefix  = regexp.MustCompile(`[\p{L}\p{M}\p{N}_#./-]+$`)
	currency    = regexp.MustCompile(`^(?:EUR|USD|GBP|CHF|JPY|CNY|INR|IRR|IRT|TRY|AED|SAR|QAR|KWD|EGP|MAD|SEK|NOK|DKK|PLN|CZK|HUF|RON|MXN|ARS|COP|CLP|BRL|CAD|AUD|NZD|kr|euros?|Euro|تومان|تومن|ریال|درهم|دینار|جنیه)(?:[^\p{L}]|$)`)
	currencyEnd = regexp.MustCompile(`(?:^|[^\p{L}])(?:EUR|USD|GBP|CHF|JPY|CNY|INR|IRR|IRT|TRY|AED|SAR|QAR|KWD|EGP|MAD|SEK|NOK|DKK|PLN|CZK|HUF|RON|MXN|ARS|COP|CLP|BRL|CAD|AUD|NZD|kr)$`)
)

// phoneWords say the number after them is a phone's; numberWords say only "number", and towardWords "to", so the word
// before them decides; referenceWords, and any word with one of referenceEndings, say it is a record's. contactWords
// and personWords say it is somebody's, though not that it is a phone: "contact number" says that, "guest number" not. After
// one, or after "to" and "for", digits with only a phone's shape are one.
var (
	phoneWords = wordSet(`tel telnr telephone phone phones cellphone cell mob telefon telefonnr telefonnummer handy handynr handynummer
		mobil mobilnr mobilnummer mobile fax faxnummer whatsapp واتساپ الواتساب الموبایل محمول المحمول تلیفون التلیفون الفاکس گوشی فکس tél téléphone teléfono telefono móvil
		تلفن موبایل همراه هاتف الهاتف جوال الجوال فاکس`)
	contactWords   = wordSet(`contact kontakt contacto تماس اتصال الاتصال التواصل`)
	personWords    = wordSet(`guest gast buyer name call calls anruf reach appeler llamar مهمان نام الضیف`)
	towardWords    = wordSet(`to an au al à به إلى الی for für pour para برای`)
	numberWords    = wordSet(`no nr num number nummer numéro numero número n شماره رقم`)
	referenceWords = wordSet(`order orders booking bookings invoice invoices receipt ref reference id ids sku ean gtin isbn vat case ticket
		tickets payment transaction refund dispute chargeback claim subscription account customer row rows record records inv ord so wc re rg
		contract membership member licence license reservation tracking parcel shipment certificate donation submission entry entries
		voucher coupon card key code serial batch policy project transfer mandate paypal stripe iban bic siren siret abn cpf cnpj nif cif
		uid zip postcode plz seat seats room rooms points tva ust mwst iva kbo bce upc barcode note table level lesson chapter plan course
		bestellung buchung rechnung zahlung beleg aktenzeichen az vertrag auftrag mitglied mandat lieferschein reservierung transaktion
		sendung gutschein lizenz spende kurs zertifikat zimmer plätze punkte konto blz
		rechnungen bestellungen buchungen quittung
		commande facture réservation référence paiement dossier contrat adhésion abonnement suivi colis don reçu billet avoir livraison cadeau série
		commandes factures réservations
		pedido factura reserva referencia pago expediente contrato suscripción transacción envío recibo licencia donación socio albarán cupón regalo seguimiento serie
		pedidos facturas reservas
		سفارش رزرو فاکتور پرداخت پیگیری رهگیری تراکنش قرارداد مرجع اشتراک عضویت بلیت بلیط مجوز کد شناسه رسید نوبت میز هدیه فاکتورهای
		طلب الطلب حجز الحجز فاتورة الفاتورة المعاملة التتبع عقد العقد تذكرة عضوية إيصال الاشتراك الشحنة هدية الفواتير`)
	referenceEndings = []string{"nr", "nummer", "number", "referenz", "zeichen", "code", "karte", "konto", "schlüssel", "schein", "schrift",
		"rechnung", "bestellung", "buchung", "quittung"}
	// recordNumberOf is "numéro de suivi", "Número de serie": a record's number, once it is no phone's and nobody's.
	recordNumberOf = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:n[°º]|num[ée]ro|número) ?(?:de la |de |del |du |des |d['’])(?:\p{L}+ )?\p{L}+[ :#]*$`)
	// phoneStems make such a compound a phone's again: Notfallnummer, Faxnr, phoneNumber. Rufnummer is one and
	// Widerrufnummer is not, so "ruf" stands with what may come before it.
	phoneStems = []string{"rückruf", "notruf", "anruf", "fax", "telefon", "phone", "handy", "mobil", "mobile", "mobilfunk", "cell",
		"kontakt", "contact", "notfall", "festnetz", "whatsapp"}
	// leadingNumberWords stand before the thing they number: شماره تراکنش, رقم المعاملة.
	leadingNumberWords = wordSet(`شماره رقم کد رمز`)
)

func wordSet(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(foldContactText(words)) {
		out[w] = true
	}
	return out
}

func hasPhone(t string) bool {
	for _, m := range numberRun.FindAllStringIndex(t, -1) {
		if isPhone(lastOf(t[:m[0]], 120), t[m[0]:m[1]], t[m[1]:]) {
			return true
		}
	}
	return false
}

// lastOf is the end of s, at most n bytes and from a whole character: the few words before a number say what it is, and a
// note that is all numbers would otherwise be read again for each.
func lastOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for s != "" && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// isPhone reports whether a run of digits and phone punctuation is written as a phone number, given the text around it.
func isPhone(before, run, after string) bool {
	groups := numberGroup.FindAllString(run, -1)
	seps := numberGroup.Split(run, -1)
	digits := len(strings.Join(groups, ""))
	if digits < minPhoneShape || isAmount(groups, seps[1:len(groups)], before, after) {
		return false
	}
	if strings.Contains(seps[0], "+") {
		return groups[0][0] != '0' && !gluedToLetter(before) && reaches(groups, minPhoneShape)
	}
	if next, _ := firstRune(after); unicode.IsLetter(next) && len(groups) == 1 {
		return false // 0660123456abc: a code
	}
	label := readLabel(before)
	switch label {
	case phoneLabel:
		return reaches(groups, minPhoneShape)
	case messageLabel:
		return digits >= 9 && reaches(groups, minPhoneShape)
	}
	reference := label == referenceLabel
	reference = reference || inCode(before) || strings.HasSuffix(strings.TrimRight(before, " "), "#")
	if hasTrunkPrefix(groups, seps, reference) {
		return true
	}
	if reference { // it speaks for the number beside it: order 1042 555-123-4567
		return strings.HasPrefix(seps[1], " ") && isNorthAmerican(groups[1:], seps[1:], true)
	}
	if hasAreaCode(groups, seps) {
		return true
	}
	return label == personLabel && isLocalNumber(groups, seps[1:len(groups)])
}

func firstRune(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
}

func gluedToLetter(before string) bool {
	r := []rune(before)
	return len(r) > 0 && unicode.IsLetter(r[len(r)-1]) && !strings.HasSuffix(strings.ToLower(before), "tel")
}

// reaches reports whether the leading groups add up to a phone's digits, what follows them left aside.
func reaches(groups []string, least int) bool {
	n := 0
	for _, g := range groups {
		if n += len(g); n >= least {
			return n <= maxPhoneShape
		}
	}
	return false
}

// isAmount: thousands grouped by a space or a dot — 1 234 567, 12.500.000 — a long or a three-digit start only beside
// its currency, because 612 345 678 is a Spanish phone.
func isAmount(groups, seps []string, before, after string) bool {
	if len(groups) < 2 || len(groups[0]) > 3 || groups[0][0] == '0' || (seps[0] != " " && seps[0] != ".") {
		return false
	}
	n := len(groups[0])
	for i, g := range groups[1:] {
		if len(g) != 3 || seps[i] != seps[0] {
			return false
		}
		n += 3
	}
	before, after = strings.TrimRight(before, " +-"), strings.TrimLeft(after, " ")
	if decimals := strings.TrimLeft(strings.TrimPrefix(after, ","), "0123456789"); strings.HasPrefix(after, ",") {
		after = strings.TrimLeft(decimals, " ")
	}
	next, _ := firstRune(after)
	rs := []rune(before)
	if unicode.Is(unicode.Sc, next) || (len(rs) > 0 && unicode.Is(unicode.Sc, rs[len(rs)-1])) ||
		currency.MatchString(after) || currencyEnd.MatchString(before) {
		return true
	}
	return !strings.HasSuffix(before, "+") && n <= 10 && (len(groups[0]) < 3 || seps[0] == ".")
}

// What the words just before a number say it is.
const (
	noLabel = iota
	phoneLabel
	messageLabel // "SMS to": a phone, or how many it went to
	personLabel  // somebody's: "Contact:", "guest", "for"
	referenceLabel
)

func readLabel(before string) int {
	before = strings.ReplaceAll(before, "_", " ")
	m := lastWords.FindStringSubmatch(before)
	if m == nil {
		return noLabel
	}
	prev, last := strings.ToLower(m[1]), strings.ToLower(m[2])
	numbered := numberWords[last] || leadingNumberWords[prev]
	switch {
	case phoneWords[last], phoneWords[prev] && numberWords[last], isPhoneCompound(last),
		contactWords[prev] && numberWords[last], contactWords[last] && leadingNumberWords[prev]:
		return phoneLabel
	case (phoneWords[prev] || prev == "sms") && towardWords[last]:
		return messageLabel
	case numbered && (personWords[prev] || personWords[last]):
		return noLabel
	case contactWords[last], personWords[last], towardWords[last]:
		return personLabel
	case referenceWords[last], numbered, isReferenceCompound(last), recordNumberOf.MatchString(before):
		return referenceLabel
	case len(m[2]) == 2 && m[2] == strings.ToUpper(m[2]) && // VAT no. GB
		(referenceWords[prev] || numberWords[prev] || isReferenceCompound(prev)):
		return referenceLabel
	}
	return noLabel
}

// isReferenceCompound: a word that ends in "number" — Vertragsnummer, IdNr; isPhoneCompound: one whose number is a phone's.
func isReferenceCompound(word string) bool {
	_, compound := numberCompound(word)
	return compound
}

func isPhoneCompound(word string) bool {
	stem, compound := numberCompound(word)
	if !compound {
		return false
	}
	for _, phone := range phoneStems {
		if strings.HasSuffix(stem, phone) {
			return true
		}
	}
	return stem == "ruf"
}

func numberCompound(word string) (stem string, compound bool) {
	for _, end := range referenceEndings {
		if stem, compound = strings.CutSuffix(word, end); compound {
			return stem, true
		}
	}
	return "", false
}

// inCode reports whether a number is the tail of a code it is written against without a space: "INV-", "b2-", not "guest_".
func inCode(before string) bool {
	token := codePrefix.FindString(before)
	switch {
	case strings.IndexFunc(token, unicode.IsLetter) < 0, token == "sms_": // a kind's word, where "SMS-" is a code's prefix
		return false
	}
	return strings.ContainsAny(token, "0123456789") || token == strings.ToUpper(token) && token != strings.ToLower(token) ||
		len([]rune(strings.Trim(token, "_#./-"))) <= 3 || gluedToLetter(token)
}

// hasTrunkPrefix: a number dialled with a leading 0 (0660 1234567, 0316/123456, 09121234567) or 00 (0043 660 …),
// wherever in the run it starts. After a record's word or in a code only one written with spaces is a phone: a record's
// number may start with a zero, and is written in one piece or with hyphens.
func hasTrunkPrefix(groups, seps []string, referenced bool) bool {
	if referenced && inFours(groups) {
		return false
	}
	for i, g := range groups {
		// The record's word speaks for the number beside it: in "order 1042 06601234567" the second is its own.
		reference := referenced && (i == 0 || !strings.Contains(seps[i], " "))
		rest := groups[i:]
		next := ""
		if len(rest) > 1 {
			next = rest[1]
		}
		zeros := len(g) - len(strings.TrimLeft(g, "0"))
		if zeros == len(g) && (next == "" || next[0] == '0' || seps[i+1] == ".") || // Chrome 120.0.6099.109
			zeros == 0 || zeros > 2 {
			continue
		}
		if len(g) >= 10 { // in one piece
			if !reference && len(g) <= maxPhoneShape && (zeros == 1 && len(g) <= 13 || zeros == 2 && len(g) >= 11) {
				return true
			}
			continue
		}
		least, longest, padded, spaced := minPhoneShape, 0, false, false
		if zeros == 2 {
			least = 10
		}
		for j, r := range rest {
			longest = max(longest, len(r))
			padded = padded || j > 0 && strings.HasPrefix(r, "000")
			spaced = spaced || j > 0 && strings.Contains(seps[i+j], " ")
		}
		if longest <= 2 {
			least = 9 // 01 23 45 67 89, and no list of small numbers
		}
		if !padded && (spaced || !reference) && len(rest) > 1 && reaches(rest, least) {
			return true
		}
	}
	return false
}

// inFours: a card's or a parcel's code, 1234 0567 8901 2345, whose last group may be short when there are five or more.
// Three groups that start like a phone (0151 1234 5678, a German mobile) are none.
func inFours(groups []string) bool {
	for i, g := range groups {
		if len(g) != 4 && (len(g) > 4 || i < 4 || i < len(groups)-1) {
			return false
		}
	}
	return len(groups) > 3 || len(groups) == 3 && groups[0][0] != '0'
}

// hasAreaCode: (316) 123456, and the North American 555-123-4567 with or without its 1.
func hasAreaCode(groups, seps []string) bool {
	if strings.ContainsAny(seps[0], "([") && len(groups) > 1 && strings.ContainsAny(seps[1], ")]") &&
		len(groups[0]) >= 2 && len(groups[0]) <= 5 && !isYear(groups[0]) && reaches(groups, minPhoneShape) {
		return true
	}
	return isNorthAmerican(groups, seps, false)
}

// isNorthAmerican finds 555-123-4567 in a run; marked asks for a mark between its parts, because a tracking number is
// written 1234 567 890 1234 with spaces alone.
func isNorthAmerican(groups, seps []string, marked bool) bool {
	for i := 0; i+2 < len(groups); i++ {
		if marked && !strings.ContainsAny(seps[i+1]+seps[i+2], "-.)") {
			continue
		}
		if len(groups[i]) == 3 && len(groups[i+1]) == 3 && len(groups[i+2]) == 4 && groups[i][0] >= '2' &&
			!strings.ContainsAny(seps[i+2], "([/") && (i == 0 || groups[i-1] == "1" || len(groups[i-1]) == 4) {
			return true
		}
	}
	return false
}

func isYear(g string) bool {
	return len(g) == 4 && (g[:2] == "19" || g[:2] == "20" || g[:2] == "13" || g[:2] == "14")
}

// isLocalNumber: 555 1234, 612 345 678, 12 34 56 78 — read only after a word that says whose — unless the digits are
// plainly something else: a range, a ratio, a decimal, years, two records' numbers.
func isLocalNumber(groups, seps []string) bool {
	for i, s := range seps {
		if strings.ContainsAny(s, "–") || strings.Contains(s, " -") || strings.Contains(s, "- ") { // 1000 - 2000
			return isLocalNumber(groups[:i+1], seps[:i]) || isLocalNumber(groups[i+1:], seps[i+1:])
		}
	}
	n, long, years, round := 0, 0, 0, true
	for _, g := range groups {
		n += len(g)
		round = round && strings.HasSuffix(g, "0")
		if isYear(g) {
			years++
		}
		if len(g) >= 6 {
			long++
		}
	}
	joined := strings.Join(seps, "")
	switch {
	case len(groups) < 2 || n < minPhoneShape || n > maxPhoneShape || n < 2*len(groups):
		return false
	case strings.ContainsAny(joined, "/([") || long > 1: // 1200/5000; 211-227 (2003); two record numbers
		return false
	case strings.HasPrefix(groups[0], "0"): // a leading zero is hasTrunkPrefix's to read
		return false
	case len(groups) == 2 && (joined == "." || round || years > 0), years == len(groups):
		return false
	case len(groups) == 2 && joined == "-" && (len(groups[0]) == len(groups[1]) || len(groups[0]) == 5): // 1200-3400, a ZIP+4
		return false
	}
	return true
}

// ---- street ----------------------------------------------------------------------------------------------------------

const (
	wordStart = `(?:^|[^\p{L}\p{M}\p{N}])`
	wordEnd   = `(?:$|[^\p{L}\p{M}\p{N}])`
	// houseEnd is wordEnd where a number may count what follows it: "Paseo Marítimo, 4 personas".
	houseEnd = `(?:$|[^\p{L}\p{M}\p{N} ]| (?:$|[^\p{Ll}]))`
	house    = `\d{1,4} ?[a-zA-Z]?(?: ?[-/] ?\d{1,4}[a-zA-Z]?)*`
)

var (
	// 12 Main Street, 221b Baker St, 12 main street
	englishStreet = regexp.MustCompile(wordStart + `(\d{1,5})[a-zA-Z]?(?:[-/]\d{1,4}[a-zA-Z]?)?,? ((?:[\p{L}\d][\p{L}\p{M}\d.'’-]* ){1,4})` +
		`((?i:street|avenue|road|lane|boulevard|st|ave|rd|ln|blvd))` + wordEnd)
	// 12 Elm Court: words with other meanings, so only capitalised and where an address ends.
	englishPlace = regexp.MustCompile(wordStart + `(\d{1,5})[a-zA-Z]?,? ((?:\p{Lu}[\p{L}\p{M}.'’-]* ){1,3})` +
		`(Terrace|Crescent|Court|Place|Way|Close|Drive|Square|Gardens|Mews|Parkway|Ct|Pl|Dr|Sq)\.?(?:$|[,;)]| \d)`)
	streets = []*regexp.Regexp{
		// de: Hauptstraße 12, Mariahilfer Str. 45/3, Neubaugasse 7, Karl-Renner-Ring 3, Kärntner Ring 5, Straße des 17. Juni 135
		regexp.MustCompile(`(?i)[\p{L}\p{M}]{2,}[ -]?(?:straße|strasse|gasse|allee|chaussee) (?:nr\.? ?)?` + house + wordEnd),
		regexp.MustCompile(`(?i)[\p{L}\p{M}]{2,}(?:[ -]str\.?|[^iI \P{L}]str\.?) ?(?:nr\.? ?)?` + house + wordEnd),
		regexp.MustCompile(`\p{L}-[\p{L}\p{M}]+-(?:Platz|Weg|Ring|Damm|Ufer|Kai|Steig|Promenade) ` + house + wordEnd),
		regexp.MustCompile(wordStart + `\p{Lu}[\p{L}\p{M}]+er (?:Ring|Damm|Ufer|Kai|Gürtel|Promenade) ` + house + wordEnd),
		regexp.MustCompile(`(?i)` + wordStart + `(?:straße|strasse) (?:des|der|am|zum|zur) [\p{L}\p{M}\d. ]{2,30} ` + house + wordEnd),
		// fr: 12 rue de la Paix, 5 bis, avenue Foch, 3 place de la République
		regexp.MustCompile(`(?i)` + wordStart + `\d{1,4}(?: ?(?:bis|ter|[A-Da-d]))?,? rue (?:d['’]|l['’])?[\p{L}\p{M}]{2,}`),
		regexp.MustCompile(wordStart + `\d{1,4}(?: ?(?:bis|ter|[A-Da-d]))?,? (?:(?i:avenue|av\.|boulevard|bd\.|allée|impasse|quai|chemin)|[Bb]d) (?:(?:de la|des|du|de) |(?:de )?[dl]['’])?\p{Lu}`),
		regexp.MustCompile(wordStart + `(?:[2-9]|\d{2,4})(?: ?(?:bis|ter|[A-Da-d]))?,? (?i:place|square|route) (?:(?:de la|des|du) |de l['’]|d['’])\p{Lu}`),
		// es: Calle Mayor, 12, C/ Alcalá 5, Avda. de América nº 3, Plaza Mayor, 1
		regexp.MustCompile(wordStart + `(?:(?i:calle) |C/ ?)[\p{L}\p{M}'’ .-]{2,40},? ?(?:n[º°.]+ ?|núm\. ?)?` + house + houseEnd),
		regexp.MustCompile(wordStart + `(?i:avenida|avda\.?|paseo|carrer) (?:(?:de|del|de la|de los|de las) )?\p{Lu}[\p{L}\p{M}'’ .-]{1,40} ?(?:n[º°.]+ ?|núm\. ?)?` + house + wordEnd),
		regexp.MustCompile(wordStart + `(?i:camino|carretera) (?:(?:de|del|de la|de los|de las) )?\p{Lu}[\p{L}\p{M}'’ .-]{1,40} ?(?:n[º°.]+ ?|núm\. ?)?` + house + houseEnd),
		regexp.MustCompile(wordStart + `(?i:avenida|avda\.?|paseo|carrer|camino|carretera) (?:(?:de|del|de la|de los|de las) )?\p{Lu}[\p{L}\p{M}'’ .-]{1,40}, ?(?:n[º°.]+ ?|núm\. ?)?` + house + houseEnd),
		regexp.MustCompile(wordStart + `[Pp]laza (?:(?:de|del|de la|de los|de las) )?\p{Lu}[\p{L}\p{M}'’ .-]{1,40}, ?(?:n[º°.]+ ?)?` + house + houseEnd),
		// fa: خیابان ولیعصر، کوچه یاس، پلاک ۱۲
		regexp.MustCompile(wordStart + `(?:خیابان|بلوار|کوچه|میدان|بزرگراه|بنبست)` + wordEnd + `.{0,80}?پلاک ?:? ?\d{1,5}` + wordEnd),
		// ar: شارع الملك فهد، مبنى 12 and 12 شارع التحرير
		regexp.MustCompile(wordStart + `شارع(?: [\p{L}\p{M}]+){1,5}[ ,]+(?:(?:ال)?(?:رقم|مبنى|بنایة|عمارة|منزل) ?:? ?)?\d{1,5}` + wordEnd),
		regexp.MustCompile(wordStart + `\d{1,5} ?,? شارع [\p{L}\p{M}]`),
	}
	// persianNumber: خیابان آزادی، شماره ۱۲ — "number", so the word before it says whose: فاکتور شماره ۱۰۴۲ is an invoice.
	persianNumber = regexp.MustCompile(wordStart + `(?:خیابان|بلوار|کوچه)` + wordEnd + `.{0,80}?([\p{L}\p{M}]*)[ ,]*شماره ?:? ?\d{1,5}` + wordEnd)
	laneNotStreet = regexp.MustCompile(`(?i)(?:wasch|test|impf|förder)stra(?:ß|ss)e`)
	eventYear     = regexp.MustCompile(`20\d\d`)
	yearBefore    = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:the|in|since|until|by|of) ?$`)
	// Am Hof 5, 1010 Wien; Via Roma 12, 00184 Roma: a name, a number, a postcode, a town — the name a street's or the
	// postcode with its country's letters, because "Newsletter 12, 4812 Empfänger" is written the same.
	postalLine = regexp.MustCompile(wordStart + `(\p{Lu}[\p{L}\p{M}.'’-]+(?: [\p{L}\p{M}.'’-]+){0,3}) ` + house +
		` ?, ?([A-Z]{1,2}-)?(\d{4,5}) (?:[A-Z]{2} )?(\p{Lu}[\p{L}\p{M}]+)`)
	squareName = regexp.MustCompile(`(?i)(?:platz|markt|weg|gasse|ring|hof|ufer|damm|steig|zeile|kai)$|^(?:am|an|auf|im|zum|zur|in der|in den|via|viale|piazza|corso) `)
)

// notAStreetName are the words that stand between a number and "Street", or in a town's place, without naming one: what
// is counted, the months, the money. notAPlaceName are those before "Court" or "Terrace".
var (
	notAStreetName = wordSet(`a an and at by for from in is no not of on or per the to until via way with
		day days week weeks month months year years hour hours business working order orders booking bookings record records item items
		points credits miles coins seats euro euros eur usd gbp chf punkte guthaben crédits puntos créditos
		january february march april may june july august september october november december jan feb mar apr jun jul aug sep sept oct nov dec
		januar februar märz mai juni juli oktober dezember`)
	notAPlaceName = wordSet(`district high higher supreme regional commercial appeal appeals county labour labor civil federal constitutional
		administrative local magistrates tennis squash padel badminton basketball volleyball pickleball beach indoor outdoor food roof sun donation season
		hard flash usb test google parking vip`)
)

func hasStreet(t string) bool {
	noYears := laneNotStreet.ReplaceAllString(blank(t, eventYear, false), "|") // Avenida Festival 2026
	for _, re := range streets {
		if re.MatchString(noYears) {
			return true
		}
	}
	for _, m := range persianNumber.FindAllStringSubmatch(t, -1) {
		if !referenceWords[m[1]] {
			return true
		}
	}
	for _, m := range englishStreet.FindAllStringSubmatchIndex(t, -1) {
		number, name, street := t[m[2]:m[3]], t[m[4]:m[5]], t[m[6]:m[7]]
		next, _ := firstRune(strings.TrimPrefix(t[m[7]:], " "))
		if street == strings.ToLower(street) && unicode.IsLower(next) {
			continue // 1 carbon road bike, 4 street food menus
		}
		if isStreetName(name, street) && !(inThe2000s(number) && yearBefore.MatchString(t[:m[2]])) {
			return true
		}
	}
	for _, m := range englishPlace.FindAllStringSubmatch(t, -1) {
		words := strings.Fields(strings.ToLower(m[2]))
		if !inThe2000s(m[1]) && isStreetName(m[2], m[3]) && !notAPlaceName[words[len(words)-1]] {
			return true
		}
	}
	for _, m := range postalLine.FindAllStringSubmatch(t, -1) {
		if isPostalLine(m[1], m[2], m[3], m[4]) {
			return true
		}
	}
	return false
}

func isPostalLine(name, country, postcode, town string) bool {
	words := strings.Fields(strings.ToLower(name))
	last := strings.Trim(words[len(words)-1], ".")
	if referenceWords[last] || numberWords[last] || notAStreetName[last] || notAStreetName[strings.ToLower(town)] {
		return false
	}
	return country != "" || !isYear(postcode) && squareName.MatchString(name)
}

// inThe2000s: "the 2026 Season Close" counts a year, not a house.
func inThe2000s(n string) bool { return len(n) == 4 && n[:2] == "20" }

// isStreetName: the words before "Street" name one — each capitalised, or one or two plain words written as carelessly
// as the street word itself — and none of them is a word that counts or joins.
func isStreetName(name, street string) bool {
	words := strings.Fields(name)
	lower := street == strings.ToLower(street)
	for _, w := range words {
		first, _ := firstRune(w)
		plain := strings.ToLower(strings.Trim(w, ".,'’"))
		if notAStreetName[plain] || referenceWords[plain] {
			return false
		}
		if !unicode.IsUpper(first) && !unicode.IsDigit(first) && (!lower || len(words) > 2 || strings.HasSuffix(plain, "s")) {
			return false
		}
	}
	return true
}

// decimalDigit is r's value when r is a decimal digit of any script (Unicode category Nd). Unicode writes every such
// digit in a run of ten, zero first, so the value is the distance from the start of its run, modulo ten (some runs —
// the mathematical digits — follow one another directly).
func decimalDigit(r rune) (byte, bool) {
	if r >= '0' && r <= '9' {
		return byte(r - '0'), true
	}
	if r < 0x80 || !unicode.Is(unicode.Nd, r) {
		return 0, false
	}
	start := r
	for unicode.Is(unicode.Nd, start-1) {
		start--
	}
	// An index into the ten values, not a conversion: (r-start) is never negative here (start is the lowest rune of
	// r's run), so the remainder is 0..9 and nothing is narrowed.
	return [10]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}[(r-start)%10], true
}
