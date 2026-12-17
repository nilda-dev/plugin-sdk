package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// THE SHOP'S MARKETING CONSENT, FOR A PLUGIN THAT SENDS OR SYNCS MARKETING MAIL (door shop.marketing/v1,
// SHOP_MARKETING.md). EXPERIMENTAL.
//
// The shop keeps each buyer's marketing consent with its proof (GDPR Art. 7(1)): when it was given, the sentence the
// person saw and its version, where, and the confirming click of a double opt-in. A marketing plugin — one that syncs a
// list to a mail provider, or sends campaigns itself — needs exactly the people who agreed, and must hear every
// withdrawal. The rules this door enforces are the shop's, not the plugin's to promise:
//
//   - Only a person with a recorded consent is ever handed to a plugin as subscribed. A tick still waiting for its
//     confirming click is pending, never subscribed.
//   - An unsubscribe ANYWHERE withdraws marketing consent EVERYWHERE (the site owner's decision of 2026-12-17): the
//     site's own unsubscribe link (Core's suppression list), the shop's own doors, and a provider's unsubscribe or spam
//     complaint written back by a plugin through consent.withdraw. The later act wins and a tie goes to the withdrawal.
//   - No plugin can give a consent: the door has no subscribe method, and a withdrawal has no undo.
//   - The shop notes every plugin it handed an address to (GDPR Art. 15(1)(c): the recipients), and Core's privacy
//     erasure reaches every plugin that holds personal data (privacy.erase): a plugin that received addresses here
//     declares `personal_data` and erases them, at its provider too.
//
//	shop.marketing/v1  the shop PROVIDES, a marketing plugin USES: contacts.list, contact.resolve, consent.withdraw,
//	                   order.contact.

// ContractShopMarketing is the shop's door for its marketing consent.
const ContractShopMarketing = "shop.marketing/v1"

// Its methods.
const (
	MarketingContactsList    = "contacts.list"
	MarketingContactResolve  = "contact.resolve"
	MarketingConsentWithdraw = "consent.withdraw"
	MarketingOrderContact    = "order.contact"
)

// MarketingConsentRecord is the record consent.withdraw writes; EventMarketingConsentChanged the event the shop emits
// for every change of a consent, whoever made it (MarketingConsentChanged).
const (
	MarketingConsentRecord       = "marketing.consent"
	EventMarketingConsentChanged = "ecommerce.marketing_consent_changed"
)

// The states a consent is in.
const (
	// MarketingSubscribed: the person agreed and the shop holds the proof. The one state a plugin may mail.
	MarketingSubscribed = "subscribed"
	// MarketingPending: ticked, waiting for its confirming click (double opt-in). NOT a consent: never mail it, never
	// sync it to a provider as subscribed.
	MarketingPending = "pending"
	// MarketingUnsubscribed: withdrawn, or never given.
	MarketingUnsubscribed = "unsubscribed"
)

// MarketingStates is every state, in the order a consent passes through them.
func MarketingStates() []string {
	return []string{MarketingPending, MarketingSubscribed, MarketingUnsubscribed}
}

// Why a withdrawal reached the shop from outside it (MarketingWithdrawRequest.Reason).
const (
	// WithdrawProviderUnsubscribe: the person unsubscribed at the plugin's mail provider.
	WithdrawProviderUnsubscribe = "provider_unsubscribe"
	// WithdrawProviderComplaint: the person reported a mail as spam at the provider — a withdrawal as well.
	WithdrawProviderComplaint = "provider_complaint"
	// WithdrawSiteUnsubscribe: the person used the site's own unsubscribe link (Core's suppression list), which the
	// plugin read before the shop did. The shop reads the same list itself; the second report answers changed false.
	WithdrawSiteUnsubscribe = "site_unsubscribe"
)

// MarketingWithdrawReasons is every reason a withdrawal may give.
func MarketingWithdrawReasons() []string {
	return []string{WithdrawProviderComplaint, WithdrawProviderUnsubscribe, WithdrawSiteUnsubscribe}
}

// The codes a call may be refused with. A refusal is the ANSWER, never an error (WRITE_COMMANDS.md §7).
const (
	// MarketingUnknownContact: consent.withdraw for an address the shop holds no consent record for (never bought,
	// never ticked, or erased). Nothing was written.
	MarketingUnknownContact = "unknown_contact"
	// MarketingNoConsent: order.contact for an order whose buyer's consent is not subscribed.
	MarketingNoConsent = "no_marketing_consent"
	// MarketingOrderNotFound: order.contact for an order the shop does not have.
	MarketingOrderNotFound = "not_found"
)

// The contract's bounds.
const (
	// MaxMarketingContacts is the most contacts one contacts.list page carries; DefaultMarketingContacts the page a
	// request naming none gets.
	MaxMarketingContacts     = 500
	DefaultMarketingContacts = 100
	// MaxMarketingProvider is the longest a provider's name may be ("brevo", "mailchimp").
	MaxMarketingProvider = 64
	maxMarketingEmail    = 254
	maxMarketingCursor   = 64
	maxMarketingText     = 128
)

// MarketingContactsRequest is contacts.list: the consents that changed after a cursor ("" for the first page).
type MarketingContactsRequest struct {
	After string `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// Validate refuses a page outside the bound or a cursor no shop gave.
func (r MarketingContactsRequest) Validate() error {
	if r.Limit < 0 || r.Limit > MaxMarketingContacts {
		return fmt.Errorf("nilda: a contacts.list page is 1 to %d contacts (0 for %d)", MaxMarketingContacts, DefaultMarketingContacts)
	}
	if len(r.After) > maxMarketingCursor || !plainLine(r.After) {
		return errors.New("nilda: a contacts.list cursor is the next the shop answered, nothing else")
	}
	return nil
}

// MarketingContact is one address's consent as the shop holds it now.
type MarketingContact struct {
	Email string `json:"email"`
	State string `json:"state"`
	// ChangedAt is when the consent last changed; Sequence the shop's counter of consent changes at that change. It
	// rises with every change the shop records (it may skip, never go back), so the larger of two is the newer state.
	ChangedAt time.Time `json:"changed_at"`
	Sequence  int64     `json:"sequence"`
	// ConsentedAt is when the consent was given (subscribed; for pending, when it was ticked); ConfirmedAt when its
	// confirming click came (double opt-in); WithdrawnAt when it was withdrawn (unsubscribed after a consent).
	ConsentedAt *time.Time `json:"consented_at,omitempty"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
	WithdrawnAt *time.Time `json:"withdrawn_at,omitempty"`
	// Source is where the last change came from: checkout, account, owner — or, for a withdrawal, site_unsubscribe or
	// plugin:<key> for a plugin's consent.withdraw.
	Source string `json:"source"`
	// TextVersion fingerprints the sentence the person agreed to; Locale is the language they read it in.
	TextVersion string `json:"text_version,omitempty"`
	Locale      string `json:"locale,omitempty"`
	// CustomerUserID is the buyer's Core account, when they have one.
	CustomerUserID string `json:"customer_user_id,omitempty"`
}

// Validate refuses a contact that is not one a consent can be.
func (c MarketingContact) Validate() error {
	if err := marketingEmail(c.Email); err != nil {
		return err
	}
	if !slices.Contains(MarketingStates(), c.State) {
		return fmt.Errorf("nilda: a contact's state is %v, not %q", MarketingStates(), c.State)
	}
	switch {
	case c.ChangedAt.IsZero():
		return errors.New("nilda: a contact says when its consent last changed")
	case c.Sequence <= 0:
		return errors.New("nilda: a contact carries the shop's sequence of its last change")
	case c.State == MarketingSubscribed && c.ConsentedAt == nil:
		return errors.New("nilda: a subscribed contact carries when the consent was given — a consent without its moment is no consent")
	case c.State != MarketingUnsubscribed && c.WithdrawnAt != nil:
		return errors.New("nilda: only an unsubscribed contact carries withdrawn_at")
	}
	for what, v := range map[string]string{"source": c.Source, "text_version": c.TextVersion, "locale": c.Locale,
		"customer_user_id": c.CustomerUserID} {
		if err := attributeText(what, v, maxMarketingText, what == "source"); err != nil {
			return err
		}
	}
	return nil
}

// MarketingContactsAnswer is a page of contacts.list, oldest change first. Next is the cursor to ask after; More says
// another page follows. A page may be empty with More false: nothing changed since.
type MarketingContactsAnswer struct {
	Contacts []MarketingContact `json:"contacts"`
	Next     string             `json:"next"`
	More     bool               `json:"more"`
}

// Validate refuses a page larger than the bound, out of order, or carrying a contact that is not one.
func (a MarketingContactsAnswer) Validate() error {
	if len(a.Contacts) > MaxMarketingContacts {
		return fmt.Errorf("nilda: a contacts.list page carries at most %d contacts", MaxMarketingContacts)
	}
	if len(a.Next) > maxMarketingCursor || !plainLine(a.Next) {
		return errors.New("nilda: a contacts.list cursor is one short plain line")
	}
	var last int64
	for _, c := range a.Contacts {
		if err := c.Validate(); err != nil {
			return err
		}
		if c.Sequence <= last {
			return errors.New("nilda: a contacts.list page is in the order its consents changed, each once")
		}
		last = c.Sequence
	}
	if a.More && len(a.Contacts) == 0 {
		return errors.New("nilda: a page that says more follows carries contacts")
	}
	return nil
}

// MarketingResolveRequest is contact.resolve: the opaque contact an EventMarketingConsentChanged event named.
type MarketingResolveRequest struct {
	Contact string `json:"contact"`
}

// Validate refuses an empty or oversized contact.
func (r MarketingResolveRequest) Validate() error {
	if strings.TrimSpace(r.Contact) == "" || len(r.Contact) > maxMarketingCursor || !plainLine(r.Contact) {
		return errors.New("nilda: contact.resolve takes the contact a consent event named")
	}
	return nil
}

// MarketingResolveAnswer is the address behind a contact. Found false carries nothing else.
type MarketingResolveAnswer struct {
	Found     bool       `json:"found"`
	Email     string     `json:"email,omitempty"`
	State     string     `json:"state,omitempty"`
	ChangedAt *time.Time `json:"changed_at,omitempty"`
	Sequence  int64      `json:"sequence,omitempty"`
	Locale    string     `json:"locale,omitempty"`
}

// Validate refuses an answer that found nothing and says something, or found something and leaves part out.
func (a MarketingResolveAnswer) Validate() error {
	if !a.Found {
		if a != (MarketingResolveAnswer{}) {
			return errors.New("nilda: a contact that was not found carries nothing else")
		}
		return nil
	}
	if err := marketingEmail(a.Email); err != nil {
		return err
	}
	if !slices.Contains(MarketingStates(), a.State) || a.ChangedAt == nil || a.Sequence <= 0 {
		return errors.New("nilda: a resolved contact carries its state, when it changed and its sequence")
	}
	return attributeText("locale", a.Locale, maxMarketingText, false)
}

// MarketingWithdrawRequest is consent.withdraw: a withdrawal made outside the shop.
type MarketingWithdrawRequest struct {
	Email  string `json:"email"`
	Reason string `json:"reason"`
	// Provider names where it happened: the mail provider ("brevo"), or "site" for WithdrawSiteUnsubscribe.
	Provider string `json:"provider"`
	// At is when the person withdrew, as the provider or Core's list says it; nil is now. The later act wins and a
	// tie goes to the withdrawal: a withdrawal older than a consent given afterwards changes nothing.
	At *time.Time `json:"at,omitempty"`
}

// Validate refuses a request no shop could record.
func (r MarketingWithdrawRequest) Validate() error {
	if err := marketingEmail(r.Email); err != nil {
		return err
	}
	if !slices.Contains(MarketingWithdrawReasons(), r.Reason) {
		return fmt.Errorf("nilda: a withdrawal's reason is %v, not %q", MarketingWithdrawReasons(), r.Reason)
	}
	if err := attributeText("provider", r.Provider, MaxMarketingProvider, true); err != nil {
		return err
	}
	if r.At != nil && r.At.After(time.Now().Add(5*time.Minute)) {
		return errors.New("nilda: a withdrawal cannot have happened in the future")
	}
	return nil
}

// MarketingWithdrawAnswer is consent.withdraw's answer: the consent record and whether this call withdrew it, or the
// refusal. Changed false with a record is an address already withdrawn, or one whose person consented again after
// the withdrawal reported (State says which).
type MarketingWithdrawAnswer struct {
	WriteAnswer
	Changed bool   `json:"changed"`
	State   string `json:"state,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// Validate refuses an answer that is neither a record nor a known refusal, or both.
func (a MarketingWithdrawAnswer) Validate() error {
	switch {
	case a.Refused == "" && a.RecordID == "":
		return errors.New("nilda: a withdrawal's answer names the consent record, or refused says why nothing was written")
	case a.Refused != "" && (a.RecordID != "" || a.Already || a.Changed || a.State != ""):
		return errors.New("nilda: a refused withdrawal carries nothing else")
	case a.Refused != "" && a.Refused != MarketingUnknownContact:
		return fmt.Errorf("nilda: refused %q is not a code consent.withdraw knows (%s)", a.Refused, MarketingUnknownContact)
	case a.Refused == "" && !slices.Contains(MarketingStates(), a.State):
		return errors.New("nilda: a withdrawal's answer says the consent's state now")
	case a.Changed && a.State != MarketingUnsubscribed:
		return errors.New("nilda: a withdrawal that changed the consent leaves it unsubscribed")
	}
	return attributeText("record_id", a.RecordID, maxRewardID, false)
}

// MarketingOrderContactRequest is order.contact: one order's buyer.
type MarketingOrderContactRequest struct {
	OrderID string `json:"order_id"`
}

// Validate refuses a request with no order.
func (r MarketingOrderContactRequest) Validate() error {
	if strings.TrimSpace(r.OrderID) == "" || len(r.OrderID) > 64 {
		return errors.New("nilda: order.contact asks for one order, by its id")
	}
	return nil
}

// MarketingOrderContactAnswer is the buyer's address and language while their consent is subscribed, or the refusal.
type MarketingOrderContactAnswer struct {
	Email   string `json:"email,omitempty"`
	Locale  string `json:"locale,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// Validate refuses an answer that carries an address with a refusal, or neither.
func (a MarketingOrderContactAnswer) Validate() error {
	switch a.Refused {
	case "":
		if err := marketingEmail(a.Email); err != nil {
			return err
		}
		return attributeText("locale", a.Locale, maxMarketingText, false)
	case MarketingNoConsent, MarketingOrderNotFound:
		if a.Email != "" || a.Locale != "" {
			return errors.New("nilda: a refused order.contact carries no address")
		}
		return nil
	default:
		return fmt.Errorf("nilda: refused %q is not a code order.contact knows", a.Refused)
	}
}

// MarketingConsentChanged is the data of EventMarketingConsentChanged: an address's consent changed — requested
// (pending), given (subscribed) or withdrawn (unsubscribed), and where. NEVER the address: Contact is an opaque name the
// shop keys with its own secret, the same for one address every time; contact.resolve gives the address to a plugin
// that uses this contract. Sequence is the shop's counter of consent changes (MarketingContact.Sequence), so the
// larger of two events about one contact is the newer; 0 from a shop older than it.
type MarketingConsentChanged struct {
	Contact  string `json:"contact"`
	State    string `json:"state"`
	Source   string `json:"source"`
	Sequence int64  `json:"sequence,omitempty"`
}

// DecodeMarketingConsentChanged decodes an EventMarketingConsentChanged delivery, refusing one that is not whole.
func DecodeMarketingConsentChanged(data []byte) (MarketingConsentChanged, error) {
	var e MarketingConsentChanged
	if err := json.Unmarshal(data, &e); err != nil {
		return e, fmt.Errorf("nilda: %s does not decode: %w", EventMarketingConsentChanged, err)
	}
	if (MarketingResolveRequest{Contact: e.Contact}).Validate() != nil || !slices.Contains(MarketingStates(), e.State) ||
		e.Sequence < 0 {
		return e, fmt.Errorf("nilda: %s carries a contact, a state of %v and a sequence never below 0", EventMarketingConsentChanged,
			MarketingStates())
	}
	return e, nil
}

func marketingEmail(e string) error {
	name, domain, ok := strings.Cut(e, "@")
	if !ok || name == "" || domain == "" || len(e) > maxMarketingEmail || !utf8.ValidString(e) ||
		strings.TrimSpace(e) != e || strings.ContainsAny(e, " \t\r\n<>,;\"") {
		return errors.New("nilda: that is not one email address")
	}
	return nil
}

// ---- the shop's side ------------------------------------------------------------------------------------------

// MarketingProvider is the shop. consent.withdraw is answered through the shop's one write-command helper
// (WRITE_COMMANDS.md §3): keyed, kept with the calling plugin, emitted once committed.
type MarketingProvider interface {
	MarketingContacts(ctx context.Context, req MarketingContactsRequest) (MarketingContactsAnswer, error)
	ResolveMarketingContact(ctx context.Context, req MarketingResolveRequest) (MarketingResolveAnswer, error)
	WithdrawMarketingConsent(ctx context.Context, req MarketingWithdrawRequest) (MarketingWithdrawAnswer, error)
	MarketingOrderContact(ctx context.Context, req MarketingOrderContactRequest) (MarketingOrderContactAnswer, error)
}

// MarketingMethods are the shop's marketing methods, each checking the request before the shop sees it and the answer
// before it leaves. Serve finds a MarketingProvider by itself.
func MarketingMethods(p MarketingProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractShopMarketing, MarketingContactsList, func(ctx context.Context, req MarketingContactsRequest) (MarketingContactsAnswer, error) {
			if err := req.Validate(); err != nil {
				return MarketingContactsAnswer{}, err
			}
			a, err := p.MarketingContacts(ctx, req)
			if err != nil {
				return a, err
			}
			if a.Contacts == nil {
				a.Contacts = []MarketingContact{}
			}
			return a, a.Validate()
		}),
		Serves(ContractShopMarketing, MarketingContactResolve, func(ctx context.Context, req MarketingResolveRequest) (MarketingResolveAnswer, error) {
			if err := req.Validate(); err != nil {
				return MarketingResolveAnswer{}, err
			}
			return checked(p.ResolveMarketingContact(ctx, req))
		}),
		Serves(ContractShopMarketing, MarketingConsentWithdraw, func(ctx context.Context, req MarketingWithdrawRequest) (MarketingWithdrawAnswer, error) {
			if err := req.Validate(); err != nil {
				return MarketingWithdrawAnswer{}, err
			}
			return checked(p.WithdrawMarketingConsent(ctx, req))
		}),
		Serves(ContractShopMarketing, MarketingOrderContact, func(ctx context.Context, req MarketingOrderContactRequest) (MarketingOrderContactAnswer, error) {
			if err := req.Validate(); err != nil {
				return MarketingOrderContactAnswer{}, err
			}
			return checked(p.MarketingOrderContact(ctx, req))
		}),
	}
}

// ---- a marketing plugin's side --------------------------------------------------------------------------------

// MarketingContacts asks the shop for the consents that changed after a cursor. Keep Next and ask again while More.
func (s *Services) MarketingContacts(ctx context.Context, req MarketingContactsRequest) (MarketingContactsAnswer, error) {
	var a MarketingContactsAnswer
	return a, marketingCall(ctx, s, MarketingContactsList, "", req, &a)
}

// ResolveMarketingContact asks the shop for the address behind a consent event's contact.
func (s *Services) ResolveMarketingContact(ctx context.Context, contact string) (MarketingResolveAnswer, error) {
	var a MarketingResolveAnswer
	return a, marketingCall(ctx, s, MarketingContactResolve, "", MarketingResolveRequest{Contact: contact}, &a)
}

// WithdrawMarketingConsent reports a withdrawal made at the provider (or by the site's own link) to the shop. key is
// derived from what the withdrawal IS ("brevo:unsub:<provider event id>"), never random: a retry with it is answered
// with the first withdrawal.
func (s *Services) WithdrawMarketingConsent(ctx context.Context, key string, req MarketingWithdrawRequest) (MarketingWithdrawAnswer, error) {
	if strings.TrimSpace(key) == "" {
		return MarketingWithdrawAnswer{}, errors.New("nilda: a withdrawal is a write and needs an idempotency key derived from what it is")
	}
	var a MarketingWithdrawAnswer
	return a, marketingCall(ctx, s, MarketingConsentWithdraw, key, req, &a)
}

// MarketingOrderContact asks the shop for one order's buyer address, answered only while their consent is subscribed.
func (s *Services) MarketingOrderContact(ctx context.Context, orderID string) (MarketingOrderContactAnswer, error) {
	var a MarketingOrderContactAnswer
	return a, marketingCall(ctx, s, MarketingOrderContact, "", MarketingOrderContactRequest{OrderID: orderID}, &a)
}

type marketingRequest interface{ Validate() error }

type marketingAnswer interface{ Validate() error }

func marketingCall(ctx context.Context, s *Services, method, key string, req marketingRequest, out marketingAnswer) error {
	if err := req.Validate(); err != nil {
		return err
	}
	res, err := s.Call(ctx, ContractShopMarketing, method, req, ServiceCallOptions{IdempotencyKey: key})
	if err != nil {
		return err
	}
	if len(res.Answers) == 0 {
		return fmt.Errorf("nilda: no shop answered %s %s", ContractShopMarketing, method)
	}
	if err := res.Answers[0].Decode(out); err != nil {
		return err
	}
	return out.Validate()
}

// MarketingCursor is a contacts.list cursor for a sequence: what a shop answers as Next, and what a plugin keeps.
func MarketingCursor(sequence int64) string {
	if sequence <= 0 {
		return ""
	}
	return strconv.FormatInt(sequence, 10)
}
