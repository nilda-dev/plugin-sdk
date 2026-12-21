package nilda

import (
	"regexp"
	"strings"
	"unicode"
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
//     amount, a year's reference (2016/679, 2026-000123), a range, a UUID, an IP address, and a number after "order",
//     "invoice" and their like. Bare digits with no 0, no + and no such word are an order number as often as a phone,
//     and pass.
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

// contactShape is what text reads as — shapeEmail, shapePhone or shapeStreet — or "" when it names no contact.
func contactShape(text string) string {
	t := foldContactText(text)
	switch {
	case strings.Contains(t, "@") && emailShape.MatchString(t):
		return shapeEmail
	case !strings.ContainsAny(t, "0123456789"): // most kinds: a phone and a street both need a digit
		return ""
	case hasPhone(blankNumbersThatAreNoPhone(t)):
		return shapePhone
	case hasStreet(blankDates(strings.ReplaceAll(t, "_", " "))):
		return shapeStreet
	}
	return ""
}

// foldContactText writes a text the one way the patterns read it: digits of any script as ASCII, every space as " ",
// the many hyphens as "-" (the dashes that separate as "–"), the full-width marks as their plain ones, the Arabic yeh
// and kaf as the Persian ones, and no invisible character, which would otherwise split a number nobody sees split.
func foldContactText(s string) string {
	var b strings.Builder
	for _, r := range s {
		d, digit := decimalDigit(r)
		switch {
		case digit:
			b.WriteByte('0' + d)
		case unicode.Is(unicode.Cf, r):
		case unicode.IsSpace(r) || unicode.Is(unicode.Z, r):
			b.WriteByte(' ')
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

var emailShape = regexp.MustCompile(`(?:[\p{L}\p{M}\p{N}!#$%&'*+/=?^_{|}~.` + "`" + `-]|"[^"]+")@` +
	`(?:(?:[\p{L}\p{M}\p{N}](?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?\.)+(?:\p{L}[\p{L}\p{M}]+|xn--[A-Za-z0-9-]+)|\[[0-9A-Fa-f:.IPv]+\])`)

// ---- numbers that are no phone ---------------------------------------------------------------------------------------

const (
	yearShape = `(?:1[34]|19|20)\d\d` // 13xx and 14xx: the Persian calendar's
	monthDay  = `(?:0?[1-9]|[12]\d|3[01])`
)

var (
	uuidShape = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	dateShape = regexp.MustCompile(yearShape + `[-./]` + monthDay + `[-./]` + monthDay + // 2026-01-02, 1405/09/30
		`|` + monthDay + `[-./] ?` + monthDay + `[-./] ?` + yearShape + // 02.01.2026, 31. 12. 2026, 3/10/2011
		`|` + monthDay + `/` + monthDay + `/\d\d` + // 31/10/96
		`|(?:0?[1-9]|1[0-2])[-./]` + yearShape) // 01/2026
	compactDate = regexp.MustCompile(`(?:19|20)\d\d(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])`)
	// yearReference: Regulation 2016/679, invoice 2026-000123, 2019-2026.
	yearReference = regexp.MustCompile(yearShape + `[-/]\d{1,8}`)
	ipShape       = regexp.MustCompile(`(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}`)
	twoDecimals   = regexp.MustCompile(`\d+\.\d\d(?: ?[–-] ?\d+\.\d\d)?`) // 1234.56, 18.00-20.00
	bookNumber    = regexp.MustCompile(`97[89][- ]\d{1,5}[- ]\d{1,7}[- ]\d{1,7}[- ]\d`)
)

// blankNumbersThatAreNoPhone takes out of a text the numbers that say plainly what they are, so that what stands beside
// one is still read on its own.
func blankNumbersThatAreNoPhone(t string) string {
	t = blank(t, uuidShape, false)
	t = blankDates(t)
	for _, re := range []*regexp.Regexp{compactDate, yearReference, bookNumber} {
		t = blank(t, re, true)
	}
	return blank(blank(t, ipShape, false), twoDecimals, false)
}

func blankDates(t string) string { return blank(t, dateShape, false) }

// blank replaces each whole match with "|", which joins nothing. A match that is part of a longer number — a digit, or
// a digit behind one mark, on either side — stays; alone, so does one another number stands before.
func blank(t string, re *regexp.Regexp, alone bool) string {
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(t, -1) {
		before, after := t[:m[0]], t[m[1]:]
		if endsInNumber(before) || startsWithNumber(after) || (alone && endsInDigit(strings.TrimRight(before, " )]"))) {
			continue
		}
		b.WriteString(t[last:m[0]])
		b.WriteByte('|')
		last = m[1]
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
	numberRun   = regexp.MustCompile(`[(\[]?\+? ?[(\[]?\d(?:[ ().\[\]/–-]{0,4}\d)*`)
	numberGroup = regexp.MustCompile(`\d+`)
	lastWords   = regexp.MustCompile(`(?:([\p{L}\p{M}]+)[ .:#=()°º/-]+)?([\p{L}\p{M}]+)[ .:#=()°º]*$`)
	codePrefix  = regexp.MustCompile(`[\p{L}\p{M}\p{N}_#./-]+$`)
	currency    = regexp.MustCompile(`^(?:EUR|USD|GBP|CHF|JPY|CNY|INR|IRR|IRT|TRY|AED|SAR|QAR|KWD|EGP|MAD|SEK|NOK|DKK|PLN|CZK|HUF|RON|MXN|ARS|COP|CLP|BRL|CAD|AUD|NZD|kr|euros?|Euro|تومان|تومن|ریال|درهم|دینار|جنیه)(?:[^\p{L}]|$)`)
	currencyEnd = regexp.MustCompile(`(?:^|[^\p{L}])(?:EUR|USD|GBP|CHF|JPY|CNY|INR|IRR|IRT|TRY|AED|SAR|QAR|KWD|EGP|MAD|SEK|NOK|DKK|PLN|CZK|HUF|RON|MXN|ARS|COP|CLP|BRL|CAD|AUD|NZD|kr)$`)
)

// phoneWords say the number after them is a phone's; numberWords say only "number", so the word before them decides;
// referenceWords say it is a record's.
var (
	phoneWords = wordSet(`tel telephone phone phones cellphone telefon telefonnr telefonnummer handy handynummer mobil mobilnummer
		mobile fax whatsapp téléphone portable teléfono telefono móvil تلفن موبایل همراه هاتف الهاتف جوال الجوال فاکس`)
	numberWords    = wordSet(`no nr num number nummer numéro numero número n شماره رقم`)
	referenceWords = wordSet(`order orders booking bookings invoice invoices receipt ref reference id ids sku ean gtin isbn vat case ticket
		payment transaction refund dispute chargeback claim subscription account customer row rows record records inv ord so wc re rg
		zip postcode plz bestellung bestellnummer buchung buchungsnummer rechnung rechnungsnummer zahlung beleg aktenzeichen az kundennummer
		commande facture réservation référence paiement dossier pedido factura reserva referencia pago expediente
		سفارش رزرو فاکتور پرداخت پیگیری طلب الطلب حجز الحجز فاتورة الفاتورة`)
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
		if isPhone(t[:m[0]], t[m[0]:m[1]], t[m[1]:]) {
			return true
		}
	}
	return false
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
		return !gluedToLetter(before) && reaches(groups, minPhoneShape)
	}
	if next, _ := firstRune(after); unicode.IsLetter(next) && len(groups) == 1 {
		return false // 0660123456abc: a code
	}
	labelled, reference := readLabel(before)
	if labelled {
		return reaches(groups, minPhoneShape)
	}
	code := codeBefore(before)
	reference = reference || strings.HasSuffix(strings.TrimRight(before, " "), "#")
	if hasTrunkPrefix(groups, seps, reference || code == strongCode) {
		return true
	}
	if reference || code == strongCode {
		return false
	}
	if hasAreaCode(groups, seps) {
		return true
	}
	return code == noCode && isLocalNumber(groups, seps[1:len(groups)])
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

// readLabel reads the word just before a number: a phone's, or a record's.
func readLabel(before string) (phone, reference bool) {
	m := lastWords.FindStringSubmatch(strings.ReplaceAll(before, "_", " "))
	if m == nil {
		return false, false
	}
	prev, last := strings.ToLower(m[1]), strings.ToLower(m[2])
	if phoneWords[last] || (numberWords[last] && phoneWords[prev]) {
		return true, false
	}
	return false, referenceWords[last] || numberWords[last]
}

// What a number is attached to, without a space: "INV-", "b2-" make it part of a code; "guest_" may, or may not.
const (
	noCode = iota
	weakCode
	strongCode
)

func codeBefore(before string) int {
	token := codePrefix.FindString(before)
	letters := strings.IndexFunc(token, unicode.IsLetter) >= 0
	switch {
	case !letters:
		return noCode
	case strings.ContainsAny(token, "0123456789"), token == strings.ToUpper(token) && token != strings.ToLower(token),
		len([]rune(strings.Trim(token, "_#./-"))) <= 3, gluedToLetter(token):
		return strongCode
	}
	return weakCode
}

// hasTrunkPrefix: a number dialled with a leading 0 (0660 1234567, 0316/123456, 09121234567) or 00 (0043 660 …),
// wherever in the run it starts. After a record's word or in a code only one written with spaces is a phone: a record's
// number may start with a zero, and is written in one piece or with hyphens.
func hasTrunkPrefix(groups, seps []string, reference bool) bool {
	for i, g := range groups {
		rest := groups[i:]
		next := ""
		if len(rest) > 1 {
			next = rest[1]
		}
		zeros := len(g) - len(strings.TrimLeft(g, "0"))
		if zeros == len(g) && (next == "" || next[0] == '0') || zeros == 0 || zeros > 2 {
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

// hasAreaCode: (316) 123456, and the North American 555-123-4567 with or without its 1.
func hasAreaCode(groups, seps []string) bool {
	if strings.ContainsAny(seps[0], "([") && len(groups) > 1 && strings.ContainsAny(seps[1], ")]") &&
		len(groups[0]) >= 2 && len(groups[0]) <= 5 && !isYear(groups[0]) && reaches(groups, minPhoneShape) {
		return true
	}
	for i := 0; i+2 < len(groups); i++ {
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

// isLocalNumber: 555 1234, 612 345 678, 12 34 56 78 — no sign of a phone but its shape, so anything else the digits can
// be comes first: a range, a ratio, a decimal, a list of numbers.
func isLocalNumber(groups, seps []string) bool {
	for i, s := range seps {
		if strings.ContainsAny(s, "–") || strings.Contains(s, " -") || strings.Contains(s, "- ") { // 1000 - 2000
			return isLocalNumber(groups[:i+1], seps[:i]) || isLocalNumber(groups[i+1:], seps[i+1:])
		}
	}
	n, long, round, years := 0, 0, true, false
	for _, g := range groups {
		n += len(g)
		round = round && strings.HasSuffix(g, "0")
		years = years || isYear(g)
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
	case len(groups) == 2 && (joined == "." || round || years):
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
	house     = `\d{1,4} ?[a-zA-Z]?(?: ?[-/] ?\d{1,4}[a-zA-Z]?)*`
)

var (
	// 12 Main Street, 221b Baker St, 12 main street
	englishStreet = regexp.MustCompile(wordStart + `\d{1,5}[a-zA-Z]?(?:[-/]\d{1,4}[a-zA-Z]?)?,? ((?:[\p{L}\d][\p{L}\p{M}\d.'’-]* ){1,4})` +
		`((?i:street|avenue|road|lane|boulevard|terrace|crescent|st|ave|rd|ln|blvd))` + wordEnd)
	// 12 Elm Court: words with other meanings, so only capitalised and where an address ends.
	englishPlace = regexp.MustCompile(wordStart + `\d{1,5}[a-zA-Z]?,? ((?:\p{Lu}[\p{L}\p{M}.'’-]* ){1,3})` +
		`(Court|Place|Way|Close|Drive|Square|Gardens|Mews|Parkway|Ct|Pl|Dr|Sq)\.?(?:$|[,;)]| \d)`)
	streets = []*regexp.Regexp{
		// de: Hauptstraße 12, Mariahilfer Str. 45/3, Neubaugasse 7, Karl-Renner-Ring 3, Kärntner Ring 5, Straße des 17. Juni 135
		regexp.MustCompile(`(?i)[\p{L}\p{M}]{2,}[ -]?(?:straße|strasse|gasse|allee|chaussee) ` + house + wordEnd),
		regexp.MustCompile(`(?i)[\p{L}\p{M}]{2,}(?:[ -]str\.?|[^iI \P{L}]str\.?) ?` + house + wordEnd),
		regexp.MustCompile(`\p{L}-[\p{L}\p{M}]+-(?:Platz|Weg|Ring|Damm|Ufer|Kai|Steig|Promenade) ` + house + wordEnd),
		regexp.MustCompile(wordStart + `\p{Lu}[\p{L}\p{M}]+er (?:Ring|Damm|Ufer|Kai|Gürtel|Promenade) ` + house + wordEnd),
		regexp.MustCompile(`(?i)` + wordStart + `(?:straße|strasse) (?:des|der|am|zum|zur) [\p{L}\p{M}\d. ]{2,30} ` + house + wordEnd),
		// fr: 12 rue de la Paix, 5 bis, avenue Foch, 3 place de la République
		regexp.MustCompile(`(?i)` + wordStart + `\d{1,4}(?: ?(?:bis|ter))?,? rue (?:d['’]|l['’])?[\p{L}\p{M}]{2,}`),
		regexp.MustCompile(wordStart + `\d{1,4}(?: ?(?:bis|ter))?,? (?i:avenue|av\.|boulevard|bd\.?|allée|impasse|quai|chemin) (?:(?:de la|des|du|de) |(?:de )?[dl]['’])?\p{Lu}`),
		regexp.MustCompile(wordStart + `\d{1,4}(?: ?(?:bis|ter))?,? (?i:place|square|route|cours) (?:(?:de la|des|du) |de l['’]|d['’])\p{Lu}`),
		// es: Calle Mayor, 12, C/ Alcalá 5, Avda. de América nº 3, Plaza Mayor, 1
		regexp.MustCompile(wordStart + `(?:(?i:calle|avenida|avda\.?|paseo|carrer|camino|carretera) |[Cc]/ ?)[\p{L}\p{M}'’ .-]{2,40},? ?(?:n[º°.]+ ?|núm\. ?)?` + house + wordEnd),
		regexp.MustCompile(wordStart + `[Pp]laza [\p{L}\p{M}'’ .-]{2,40}, ?(?:n[º°.]+ ?)?` + house + wordEnd),
		// fa: خیابان ولیعصر، کوچه یاس، پلاک ۱۲
		regexp.MustCompile(wordStart + `(?:خیابان|بلوار|کوچه|میدان|بزرگراه|بنبست)` + wordEnd + `.{0,80}?(?:پلاک|شماره) ?:? ?\d{1,5}` + wordEnd),
		// ar: شارع الملك فهد، مبنى 12 and 12 شارع التحرير
		regexp.MustCompile(wordStart + `شارع(?: [\p{L}\p{M}]+){1,5}[ ,]+(?:(?:رقم|مبنى|بنایة|عمارة|منزل) ?:? ?)?\d{1,5}` + wordEnd),
		regexp.MustCompile(wordStart + `\d{1,5} ?,? شارع [\p{L}\p{M}]`),
	}
	// Am Hof 5, 1010 Wien; Via Roma 12, 00184 Roma: a name, a number, a postcode, a town.
	postalLine = regexp.MustCompile(wordStart + `(\p{Lu}[\p{L}\p{M}.'’-]+(?: [\p{L}\p{M}.'’-]+){0,3}) ` + house +
		` ?, ?(?:[A-Z]{1,2}-)?(\d{4,5}) (?:[A-Z]{2} )?(\p{Lu}[\p{L}\p{M}]+)`)
)

// notAStreetName are the words that stand between a number and "street", "court" or a town's place without naming one:
// what is counted, the months, the courts.
var notAStreetName = wordSet(`a an and at by for from in is no not of on or per the to until via way with
	day days week weeks month months year years hour hours business working order orders booking bookings record records item items
	january february march april may june july august september october november december jan feb mar apr jun jul aug sep sept oct nov dec
	district high higher supreme regional commercial appeal county labour labor civil federal constitutional administrative local
	januar februar märz mai juni juli oktober dezember euro`)

func hasStreet(t string) bool {
	for _, re := range streets {
		if re.MatchString(t) {
			return true
		}
	}
	for _, m := range englishStreet.FindAllStringSubmatch(t, -1) {
		if isStreetName(m[1], m[2]) {
			return true
		}
	}
	for _, m := range englishPlace.FindAllStringSubmatch(t, -1) {
		if isStreetName(m[1], m[2]) {
			return true
		}
	}
	for _, m := range postalLine.FindAllStringSubmatch(t, -1) {
		names := strings.Fields(strings.ToLower(m[1]))
		last := strings.Trim(names[len(names)-1], ".")
		if !referenceWords[last] && !numberWords[last] && !notAStreetName[last] && !notAStreetName[strings.ToLower(m[3])] && !isYear(m[2]) {
			return true
		}
	}
	return false
}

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
