package nildatest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// Suppressions is a fake of the site's email suppression list as a plugin meets it (the `marketing_suppressions`
// capability, SHOP_MARKETING.md §5): Core's /plugin-suppressions routes, answering as Core answers — oldest change
// first after a cursor; every unsubscribe a new change; a reason that only ever gets stronger, the person's unsubscribe
// kept under it; a plugin's complaint kept as an unsubscribe; another plugin's key shown as "plugin"; a lift only of an
// unsubscribe whose latest withdrawal is strictly older than the consent, the entry kept and marked lifted — and Core's
// EventEmailSuppressed, recorded for each change with its reason, source and lift, never the address.
//
//	list := nildatest.NewSuppressions()
//	core, host, srv := list.Core("ecommerce", "marketing_suppressions", "events")
//	defer srv.Close()
//	list.Unsubscribe("jane@example.com", time.Now()) // somebody used Core's unsubscribe link
//	page, _ := core.MarketingSuppressions(ctx, "", 0)
//	events := list.Events()                           // what Core would deliver as email.suppressed
type Suppressions struct {
	mu      sync.Mutex
	seq     int64
	entries map[string]*suppressed
	events  []SuppressionEvent
	lifts   []string
	// liftedAt is each plugin's lifts' moments, for Core's allowance (nilda.MaxLiftsPerDay in any 24 hours).
	liftedAt map[string][]time.Time
}

type suppressed struct {
	reason, source string
	// at is the latest change's moment; withdrawn the latest withdrawal's, which a lift is compared with; unsubscribed
	// whether the person's own unsubscribe lies under a stronger reason.
	at, withdrawn time.Time
	seq           int64
	unsubscribed  bool
	liftedBy      string
}

// SuppressionEvent is one EventEmailSuppressed Core would deliver: the change's cursor, its reason and source, and
// whether it is a lift. Its source is as Core announces it to every plugin alike: a plugin's key, the reader's own
// included, is "plugin" (read the list for your own key in full).
type SuppressionEvent struct {
	Cursor, Reason, Source string
	At                     time.Time
	Lifted                 bool
}

// NewSuppressions builds an empty list.
func NewSuppressions() *Suppressions {
	return &Suppressions{entries: map[string]*suppressed{}, liftedAt: map[string][]time.Time{}}
}

// announced is a source as Core's event carries it, to every plugin alike: no plugin's key.
func announced(source string) string {
	if strings.HasPrefix(source, nilda.SuppressedByPluginPrefix) {
		return nilda.SuppressedByPlugin
	}
	return source
}

// strength orders the reasons: an unsubscribe may be replaced by a stronger reason, never the reverse.
func strength(reason string) int {
	switch reason {
	case nilda.SuppressionUnsubscribe:
		return 1
	default:
		return 2
	}
}

// put is Core's one write. Every unsubscribe is a withdrawal of its own: it takes the next cursor, moves the moment a
// lift is compared with, and un-lifts a lift. A stronger reason replaces an unsubscribe and keeps it underneath; nothing
// weakens a bounce or a complaint.
func (s *Suppressions) put(email, reason, source string, at time.Time) (changed bool, now string) {
	email = strings.ToLower(strings.TrimSpace(email))
	at = at.UTC()
	e, ok := s.entries[email]
	switch {
	case !ok:
		e = &suppressed{reason: reason, source: source}
		s.entries[email] = e
	case reason == nilda.SuppressionUnsubscribe && e.reason == nilda.SuppressionUnsubscribe:
		e.source = source // a repeated unsubscribe: a new act
	case strength(reason) > strength(e.reason):
		e.reason, e.source = reason, source
	default:
		if reason == nilda.SuppressionUnsubscribe {
			e.unsubscribed, e.withdrawn = true, at // under a bounce or a complaint: kept, no change to the list
		}
		return false, e.reason
	}
	if reason == nilda.SuppressionUnsubscribe {
		e.unsubscribed, e.withdrawn = true, at // only an unsubscribe moves the moment a lift is compared with
	}
	s.seq++
	e.at, e.seq, e.liftedBy = at, s.seq, ""
	s.events = append(s.events, SuppressionEvent{Cursor: strconv.FormatInt(s.seq, 10), Reason: e.reason, Source: announced(e.source), At: at})
	return true, e.reason
}

// Unsubscribe is a person using Core's own unsubscribe link at a moment.
func (s *Suppressions) Unsubscribe(email string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.put(email, nilda.SuppressionUnsubscribe, nilda.SuppressedByLink, at)
}

// Report is the mail provider reporting a hard bounce or a complaint.
func (s *Suppressions) Report(email, reason string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.put(email, reason, nilda.SuppressedByProvider, at)
}

// Reason is the reason an address is kept from marketing mail, "" when it is not on the list or its unsubscribe was
// lifted.
func (s *Suppressions) Reason(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[strings.ToLower(strings.TrimSpace(email))]; ok && e.liftedBy == "" {
		return e.reason
	}
	return ""
}

// LiftedBy is the plugin that lifted an address's unsubscribe ("plugin:<key>"), "" when it is not lifted.
func (s *Suppressions) LiftedBy(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[strings.ToLower(strings.TrimSpace(email))]; ok {
		return e.liftedBy
	}
	return ""
}

// Source is where an address's entry came from ("plugin:<key>" for a plugin's SuppressMarketing), "" when it is not on
// the list.
func (s *Suppressions) Source(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[strings.ToLower(strings.TrimSpace(email))]; ok {
		return e.source
	}
	return ""
}

// Events is every EventEmailSuppressed Core would have delivered, oldest first.
func (s *Suppressions) Events() []SuppressionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

// Lifts is every address a plugin lifted, with the plugin, as Core's audit log keeps them ("<key>: <address>").
func (s *Suppressions) Lifts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.lifts)
}

// Core builds a fake Core for the plugin key, granted exactly the capabilities named, whose API answers the list's
// routes. Close the server when done.
func (s *Suppressions) Core(key string, granted ...string) (*nilda.Core, *Host, *httptest.Server) {
	h := newHost(key, granted)
	srv := httptest.NewServer(s.routes(key, h))
	core := nilda.NewCoreForTest(key, granted, h, srv.URL, "test-token", scopesFor(granted))
	return core, h, srv
}

func (s *Suppressions) routes(caller string, h *Host) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(r.URL.Path, "/")
		if path != "plugin-suppressions" && path != "plugin-suppressions/lift" {
			writeError(w, notFound("no such route: %s %s", r.Method, r.URL.Path))
			return
		}
		h.mu.Lock()
		granted := h.granted[nilda.CapMarketingSuppressions]
		h.mu.Unlock()
		if !granted {
			writeError(w, &apiError{http.StatusForbidden, "FORBIDDEN",
				fmt.Sprintf("plugin %q lacks the %q capability — declare it in plugin.json", caller, nilda.CapMarketingSuppressions)})
			return
		}
		switch {
		case r.Method == http.MethodGet && path == "plugin-suppressions":
			s.list(w, r, caller)
		case r.Method == http.MethodPost && path == "plugin-suppressions":
			s.suppress(w, r, caller)
		case r.Method == http.MethodPost && path == "plugin-suppressions/lift":
			s.lift(w, r, caller)
		default:
			writeError(w, notFound("no such route: %s %s", r.Method, r.URL.Path))
		}
	})
}

func (s *Suppressions) list(w http.ResponseWriter, r *http.Request, caller string) {
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, invalid("after is the cursor Core answered"))
			return
		}
		after = n
	}
	limit := nilda.DefaultSuppressionsRead
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > nilda.MaxSuppressionsRead {
			writeError(w, invalid("limit is 1 to %d", nilda.MaxSuppressionsRead))
			return
		}
		if n > 0 {
			limit = n
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []nilda.MarketingSuppression
	for email, e := range s.entries {
		if e.seq > after {
			// Another plugin's key is not this one's to learn; its own is shown in full.
			source := e.source
			if strings.HasPrefix(source, nilda.SuppressedByPluginPrefix) && source != nilda.SuppressedByPluginPrefix+caller {
				source = nilda.SuppressedByPlugin
			}
			all = append(all, nilda.MarketingSuppression{Email: email, Reason: e.reason, Source: source, At: e.at,
				Cursor: strconv.FormatInt(e.seq, 10), Lifted: e.liftedBy != ""})
		}
	}
	slices.SortFunc(all, func(a, b nilda.MarketingSuppression) int {
		x, _ := strconv.ParseInt(a.Cursor, 10, 64)
		y, _ := strconv.ParseInt(b.Cursor, 10, 64)
		return int(x - y)
	})
	page := nilda.MarketingSuppressionsPage{Suppressions: []nilda.MarketingSuppression{}, Next: r.URL.Query().Get("after")}
	for _, e := range all {
		if len(page.Suppressions) == limit {
			page.More = true
			break
		}
		page.Suppressions = append(page.Suppressions, e)
		page.Next = e.Cursor
	}
	answer(w, http.StatusOK, page, nil)
}

func readBody(r *http.Request, v any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func (s *Suppressions) suppress(w http.ResponseWriter, r *http.Request, caller string) {
	var in struct{ Email, Reason, At string }
	if err := readBody(r, &in); err != nil {
		writeError(w, invalid("the body is not JSON"))
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !strings.Contains(email, "@") || len(email) > 254 {
		writeError(w, invalid("email is one address"))
		return
	}
	if in.Reason != nilda.SuppressionUnsubscribe && in.Reason != nilda.SuppressionComplaint {
		writeError(w, invalid("a plugin suppresses for unsubscribe or complaint"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A plugin's report only ever stops marketing mail: its complaint is kept as an unsubscribe.
	changed, now := s.put(email, nilda.SuppressionUnsubscribe, nilda.SuppressedByPluginPrefix+caller, time.Now())
	answer(w, http.StatusOK, nilda.SuppressResult{Suppressed: changed, Reason: now}, nil)
}

func (s *Suppressions) lift(w http.ResponseWriter, r *http.Request, caller string) {
	var in struct {
		Email       string `json:"email"`
		ConsentedAt string `json:"consented_at"`
	}
	if err := readBody(r, &in); err != nil {
		writeError(w, invalid("the body is not JSON"))
		return
	}
	at, err := time.Parse(time.RFC3339Nano, in.ConsentedAt)
	at = at.UTC().Truncate(time.Microsecond) // Core keeps moments to the microsecond, so a tie stays a withdrawal
	if err != nil || at.After(time.Now()) {
		writeError(w, invalid("consented_at is a moment, not later than Core's clock"))
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[email]
	switch {
	case !ok:
		answer(w, http.StatusOK, nilda.LiftResult{}, nil)
	case e.liftedBy != "":
		// Already lifted (a retry whose answer was lost, or another plugin's lift): the address is not blocked. No new
		// change, no event, no allowance spent.
		answer(w, http.StatusOK, nilda.LiftResult{Lifted: true}, nil)
	case e.reason != nilda.SuppressionUnsubscribe || !e.withdrawn.Before(at):
		// A bounce or a complaint, or a withdrawal not older than the consent: it stays.
		answer(w, http.StatusOK, nilda.LiftResult{Reason: e.reason}, nil)
	case !s.takeLift(caller):
		writeError(w, &apiError{http.StatusTooManyRequests, nilda.SuppressionLiftLimitCode,
			fmt.Sprintf("a plugin lifts at most %d unsubscribes in any 24 hours", nilda.MaxLiftsPerDay)})
	default:
		// The entry stays, marked lifted, as a change of its own every reader sees.
		s.seq++
		e.liftedBy, e.seq, e.at = nilda.SuppressedByPluginPrefix+caller, s.seq, time.Now().UTC()
		s.events = append(s.events, SuppressionEvent{Cursor: strconv.FormatInt(s.seq, 10), Reason: e.reason, Source: announced(e.source),
			At: e.at, Lifted: true})
		s.lifts = append(s.lifts, caller+": "+email)
		answer(w, http.StatusOK, nilda.LiftResult{Lifted: true}, nil)
	}
}

// takeLift counts one lift against the caller's allowance, or answers false when it is spent (Core's 429).
func (s *Suppressions) takeLift(caller string) bool {
	since := time.Now().Add(-24 * time.Hour)
	kept := s.liftedAt[caller][:0]
	for _, t := range s.liftedAt[caller] {
		if t.After(since) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= nilda.MaxLiftsPerDay {
		s.liftedAt[caller] = kept
		return false
	}
	s.liftedAt[caller] = append(kept, time.Now())
	return true
}

// ShopMarketing is a fake shop for a plugin that uses shop.marketing/v1 (SHOP_MARKETING.md): it keeps consents as the
// shop keeps them — each change the next sequence, a pending tick never handed over, a withdrawal only to a plugin that had the
// address, the later act winning and a tie going to
// the withdrawal, a withdrawal kept once per idempotency key with the plugin that made it — and answers the four
// methods, checked by the SDK. Register it on a Services desk: desk.Provider("ecommerce", shop).
type ShopMarketing struct {
	mu        sync.Mutex
	seq       int64
	contacts  map[string]*nilda.MarketingContact
	orders    map[string]string
	keys      map[string]nilda.MarketingWithdrawAnswer
	events    []nilda.MarketingConsentChanged
	given     map[string][]string
	withdrawn []string
}

// NewShopMarketing is a shop with no consents.
func NewShopMarketing() *ShopMarketing {
	return &ShopMarketing{contacts: map[string]*nilda.MarketingContact{}, orders: map[string]string{},
		keys: map[string]nilda.MarketingWithdrawAnswer{}, given: map[string][]string{}}
}

// ContactRef is the opaque contact the shop's consent event names for an address (a stand-in for the shop's keyed hash).
func ContactRef(email string) string { return "c-" + strings.ToLower(strings.TrimSpace(email)) }

func (m *ShopMarketing) change(email, state, source string, at time.Time) *nilda.MarketingContact {
	email = strings.ToLower(strings.TrimSpace(email))
	m.seq++
	c, ok := m.contacts[email]
	if !ok {
		c = &nilda.MarketingContact{Email: email}
		m.contacts[email] = c
	}
	c.State, c.Source, c.ChangedAt, c.Sequence = state, source, at.UTC(), m.seq
	switch state {
	case nilda.MarketingSubscribed, nilda.MarketingPending:
		t := at.UTC()
		c.ConsentedAt, c.WithdrawnAt = &t, nil
	case nilda.MarketingUnsubscribed:
		if c.ConsentedAt != nil {
			t := at.UTC()
			c.WithdrawnAt = &t
		}
	}
	m.events = append(m.events, nilda.MarketingConsentChanged{Contact: ContactRef(email), State: state, Source: source, Sequence: m.seq})
	return c
}

// Consent records a person's own consent (source checkout, account or owner) at a moment.
func (m *ShopMarketing) Consent(email, source string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.change(email, nilda.MarketingSubscribed, source, at)
}

// Pending records a tick still waiting for its confirming click.
func (m *ShopMarketing) Pending(email string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.change(email, nilda.MarketingPending, "checkout", at)
}

// Withdraw records a withdrawal on the shop's own doors (My Account, the owner).
func (m *ShopMarketing) Withdraw(email, source string, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.change(email, nilda.MarketingUnsubscribed, source, at)
}

// Order adds an order placed by an address.
func (m *ShopMarketing) Order(orderID, email string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.orders[orderID] = strings.ToLower(strings.TrimSpace(email))
}

// Events is every consent event the shop emitted, oldest first.
func (m *ShopMarketing) Events() []nilda.MarketingConsentChanged {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.events)
}

// Contact is an address's consent now; ok false when the shop holds none.
func (m *ShopMarketing) Contact(email string) (nilda.MarketingContact, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.contacts[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return nilda.MarketingContact{}, false
	}
	return *c, true
}

// Recipients is every plugin the shop handed an address to, as the shop notes them for the person's access request.
func (m *ShopMarketing) Recipients(email string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.given[strings.ToLower(strings.TrimSpace(email))])
}

func (m *ShopMarketing) note(ctx context.Context, email string) {
	caller := nilda.CallOf(ctx).Caller
	if caller != "" && !slices.Contains(m.given[email], caller) {
		m.given[email] = append(m.given[email], caller)
	}
}

// MarketingContacts answers contacts.list.
func (m *ShopMarketing) MarketingContacts(ctx context.Context, req nilda.MarketingContactsRequest) (nilda.MarketingContactsAnswer, error) {
	var after int64
	if req.After != "" {
		n, err := strconv.ParseInt(req.After, 10, 64)
		if err != nil {
			return nilda.MarketingContactsAnswer{}, fmt.Errorf("nildatest: %q is not a cursor this shop gave", req.After)
		}
		after = n
	}
	limit := req.Limit
	if limit == 0 {
		limit = nilda.DefaultMarketingContacts
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []nilda.MarketingContact
	for _, c := range m.contacts {
		if c.Sequence > after {
			all = append(all, *c)
		}
	}
	slices.SortFunc(all, func(a, b nilda.MarketingContact) int { return int(a.Sequence - b.Sequence) })
	out := nilda.MarketingContactsAnswer{Contacts: []nilda.MarketingContact{}, Next: req.After}
	for _, c := range all {
		if !m.handOut(ctx, c) {
			out.Next = nilda.MarketingCursor(c.Sequence) // the cursor moves past it all the same
			continue
		}
		if len(out.Contacts) == limit {
			out.More = true
			break
		}
		m.note(ctx, c.Email)
		out.Contacts = append(out.Contacts, c)
		out.Next = nilda.MarketingCursor(c.Sequence)
	}
	return out, nil
}

// handOut is the shop's rule: a subscribed contact to anybody, a withdrawal only to a plugin that had the address, a
// pending tick to nobody.
func (m *ShopMarketing) handOut(ctx context.Context, c nilda.MarketingContact) bool {
	switch c.State {
	case nilda.MarketingSubscribed:
		return true
	case nilda.MarketingUnsubscribed:
		return slices.Contains(m.given[c.Email], nilda.CallOf(ctx).Caller)
	default:
		return false
	}
}

// ResolveMarketingContact answers contact.resolve.
func (m *ShopMarketing) ResolveMarketingContact(ctx context.Context, req nilda.MarketingResolveRequest) (nilda.MarketingResolveAnswer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.contacts {
		if ContactRef(c.Email) == req.Contact {
			if !m.handOut(ctx, *c) {
				return nilda.MarketingResolveAnswer{}, nil
			}
			m.note(ctx, c.Email)
			at := c.ChangedAt
			return nilda.MarketingResolveAnswer{Found: true, Email: c.Email, State: c.State, ChangedAt: &at, Sequence: c.Sequence,
				Locale: c.Locale}, nil
		}
	}
	return nilda.MarketingResolveAnswer{}, nil
}

// WithdrawMarketingConsent answers consent.withdraw: once per key, the later act winning, a tie the withdrawal's.
func (m *ShopMarketing) WithdrawMarketingConsent(ctx context.Context, req nilda.MarketingWithdrawRequest) (nilda.MarketingWithdrawAnswer, error) {
	call := nilda.CallOf(ctx)
	if call.IdempotencyKey == "" || call.Caller == "" {
		return nilda.MarketingWithdrawAnswer{}, fmt.Errorf("nildatest: a withdrawal needs its caller and an idempotency key")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := call.Caller + "\x00" + call.IdempotencyKey
	if a, ok := m.keys[key]; ok {
		a.Already = true
		return a, nil
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	c, ok := m.contacts[email]
	if !ok {
		return nilda.MarketingWithdrawAnswer{Refused: nilda.MarketingUnknownContact}, nil
	}
	at := time.Now().UTC()
	if req.At != nil {
		at = req.At.UTC()
	}
	a := nilda.MarketingWithdrawAnswer{WriteAnswer: nilda.WriteAnswer{RecordID: "consent-" + email}, State: c.State}
	if c.State != nilda.MarketingUnsubscribed && (c.ConsentedAt == nil || !c.ConsentedAt.After(at)) {
		m.change(email, nilda.MarketingUnsubscribed, nilda.SuppressedByPluginPrefix+call.Caller, at)
		m.withdrawn = append(m.withdrawn, email)
		a.Changed, a.State = true, nilda.MarketingUnsubscribed
	}
	m.keys[key] = a
	return a, nil
}

// MarketingOrderContact answers order.contact: the address only while it is subscribed.
func (m *ShopMarketing) MarketingOrderContact(ctx context.Context, req nilda.MarketingOrderContactRequest) (nilda.MarketingOrderContactAnswer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	email, ok := m.orders[req.OrderID]
	if !ok {
		return nilda.MarketingOrderContactAnswer{Refused: nilda.MarketingOrderNotFound}, nil
	}
	c, ok := m.contacts[email]
	if !ok || c.State != nilda.MarketingSubscribed {
		return nilda.MarketingOrderContactAnswer{Refused: nilda.MarketingNoConsent}, nil
	}
	m.note(ctx, email)
	return nilda.MarketingOrderContactAnswer{Email: email, Locale: c.Locale}, nil
}

// ServiceMethods makes the fake a provider on a Services desk.
func (m *ShopMarketing) ServiceMethods() []nilda.ServiceMethod { return nilda.MarketingMethods(m) }
