package nildatest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// Payments is Core's side of the payment contract, in memory: the sessions and refunds, the one state machine,
// who may touch which session, and the hooks Core sends — sent through the SAME dispatch a plugin's Serve runs
// (nilda.DispatchPaymentGatewayHook, DispatchPaymentConsumerHook), so a gateway or a consumer is exercised the
// way Core exercises it, refusals included.
//
// A gateway's test, end to end with no Core running:
//
//	pay := nildatest.NewPayments()
//	core, _, srv := pay.Core("stripe", "payment_gateway", "route")
//	defer srv.Close()
//	g := &Gateway{}
//	if _, err := g.Init(ctx, core); err != nil { t.Fatal(err) }
//	pay.Gateway("stripe", g)
//
//	s, _ := pay.CreateSession(ctx, "shop", nilda.PaymentSessionParams{Gateway: "stripe", Method: "card", …})
//	res := nildatest.Webhook(g.routes, "/stripe/webhook", body, header) // what the processor sends
//	if got, _ := pay.GetSession(s.ID); got.Status != nilda.PaymentResolved { … }
//
// A consumer's test swaps the sides: pay.Consumer("shop", shop), a StubGateway as the gateway, and Deliver to
// run the job that tells the consumer — Core tells it from a job, never inside the call that changed the
// session, and so does this.
type Payments struct {
	// SiteURL is the site's own origin. A return or cancel address anywhere else is refused, as Core refuses
	// it. Set it before the first call; the default is "https://site.test".
	SiteURL string
	// Now is the clock a kept method's next charge is judged by (a subscription's interval); nil is time.Now. Move it
	// forward to charge next month's renewal in a test.
	Now func() time.Time
	// Site, when set, answers the routes a plugin holding users.read calls beside the payment ones (GET /users and
	// GET /users/{id}), from that Site's accounts and under that Site's scope check — so a test that needs both a
	// payment service and the site's users runs on one fake Core. Set it before the first call. Nil is the old
	// behaviour: only /payments is served and /users is a 404.
	Site *Site

	mu       sync.Mutex
	hosts    map[string]*Host // plugin key → the fake Core it was given, for its grants
	gateways []string         // registration order: the order Methods lists them in
	off      map[string]bool  // gateways switched off, as the owner switches a plugin off in Plugins
	gateway  map[string]nilda.PaymentGateway
	consumer map[string]nilda.PaymentConsumer
	sessions map[string]*nilda.PaymentSession
	// byKey is the session each consumer's key made ("consumer\x00key").
	byKey     map[string]string
	order     []string // session ids, oldest first
	refunds   map[string]*nilda.PaymentRefund
	refundDue map[string]bool // refunds the delivery job still has to ask their gateway about
	// unmatched are refunds made at the processor that Core KEPT as money no payment holds, in the refund's shape it
	// answers with (FailureCode nilda.FailureUnmatched): never booked against the order, never told to a consumer.
	unmatched map[string]*nilda.PaymentRefund
	reported  map[string]reportedMoney // session id → what a processor took that did not match, as Core keeps it
	keys      map[string]replay        // caller + idempotency key → the first answer
	disputes  map[string]*nilda.PaymentDispute
	secrets   map[string]map[string]string // gateway key → name → value, as Core keeps them (encrypted there)
	saved     map[string]*savedMethod      // kept payment methods by id, with their tokens (paymentsaved.go)
	// savedNews is what each kept method was before its processor last changed it, owed to its consumer (v0.69.0);
	// methodEvents the processor events already applied, per gateway, event and method.
	savedNews    map[string]nilda.PaymentSavedUpdate
	methodEvents map[string]bool
	owed         []owed // what the consumers have not heard yet, oldest change first
	log          []Delivery
	// holdDue are the sessions whose capture or void the gateway has not answered yet; asking the ones being asked
	// right now — Core asks under the session's lock (paymentcapture.go).
	holdDue map[string]bool
	asking  map[string]bool
	// holdAsks counts the unanswered asks of a reader's void: after maxReaderVoidAsks it is left for a person, as Core
	// leaves it (paymentinperson.go).
	holdAsks map[string]int
	// approved are the sessions whose payer's approval reached Core (the gateway asked Confirm), and credentialed the
	// ones a delegated credential started: neither is re-priced (paymentexpress.go).
	approved     map[string]bool
	credentialed map[string]bool
}

// Delivery is one attempt to tell a consumer about a change.
type Delivery struct {
	// Dispute is the dispute told about, for nilda.HookPaymentDisputeUpdated; the zero value otherwise.
	Dispute nilda.PaymentDispute
	// Saved is the kept method told about, for nilda.HookPaymentSavedUpdated (v0.69.0); the zero value otherwise.
	Saved    nilda.PaymentSavedUpdate
	Consumer string
	// Hook is nilda.HookPaymentSessionUpdated or nilda.HookPaymentRefundUpdated.
	Hook    string
	Session nilda.PaymentSession
	Refund  nilda.PaymentRefund // the zero value for a session's change
	// Err is what the consumer answered: nil means it heard it, anything else means Core owes it again.
	Err error
}

type owed struct{ session, refund, dispute, saved string }

type replay struct {
	sum    [sha256.Size]byte
	status int
	body   []byte
}

// The budgets Core gives the payment hooks: 15 seconds for a gateway's (Core's own Stripe call has always had
// fifteen), the ordinary plugin call's 5 seconds for a consumer's.
const (
	gatewayHookBudget  = 15 * time.Second
	consumerHookBudget = 5 * time.Second
	// sessionLifetime is Core's default expiry for a session its gateway gave none: 24 hours, the default
	// Stripe Checkout gives its own sessions.
	sessionLifetime = 24 * time.Hour
	// maxProviderRef is the bound on a processor's reference, Core's and the SDK's (payment.go's, which the
	// SDK's TestTheKitsBoundsAreTheSDKs holds this copy to).
	maxProviderRef = 255
	// maxPaymentText is the bound on a reason, a note or a failure message, Core's and the SDK's — held by the same
	// test.
	maxPaymentText = 500
)

// runes cuts s to at most max characters, as Core's textcap.Runes does.
func runes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// NewPayments builds an empty payment service.
func NewPayments() *Payments {
	return &Payments{
		hosts:     map[string]*Host{},
		off:       map[string]bool{},
		gateway:   map[string]nilda.PaymentGateway{},
		consumer:  map[string]nilda.PaymentConsumer{},
		sessions:  map[string]*nilda.PaymentSession{},
		byKey:     map[string]string{},
		refunds:   map[string]*nilda.PaymentRefund{},
		refundDue: map[string]bool{},
		unmatched: map[string]*nilda.PaymentRefund{},
		reported:  map[string]reportedMoney{},
		keys:      map[string]replay{},
		disputes:  map[string]*nilda.PaymentDispute{},
		secrets:   map[string]map[string]string{},
		saved:     map[string]*savedMethod{}, savedNews: map[string]nilda.PaymentSavedUpdate{},
		holdDue:  map[string]bool{},
		asking:   map[string]bool{},
		holdAsks: map[string]int{},

		approved:     map[string]bool{},
		credentialed: map[string]bool{},
	}
}

// Core builds a fake Core for the plugin key, granted exactly the capabilities named, whose API is this
// payment service answering as Core answers that plugin: its calls land here under its own identity, so a
// gateway reports only on the sessions routed to it and a consumer reads only the ones it created. Close the
// server when done.
func (p *Payments) Core(key string, granted ...string) (*nilda.Core, *Host, *httptest.Server) {
	h := newHost(key, granted)
	p.mu.Lock()
	p.hosts[key] = h
	p.mu.Unlock()
	srv := httptest.NewServer(p.routes(key))
	core := nilda.NewCoreForTest(key, granted, h, srv.URL, "test-token", scopesFor(granted))
	core.SiteURL = strings.TrimRight(p.site(), "/") // what Core's Init hands a plugin (v0.10.4)
	return core, h, srv
}

// site is the site's own origin, as SiteURL or its default.
func (p *Payments) site() string {
	if p.SiteURL == "" {
		return "https://site.test"
	}
	return p.SiteURL
}

// Gateway installs g as the gateway plugin key. Core sends it the payment hooks only while that plugin holds
// payment_gateway: if key has a Core from this service, its grants decide, as they do in Core.
func (p *Payments) Gateway(key string, g nilda.PaymentGateway) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, seen := p.gateway[key]; !seen {
		p.gateways = append(p.gateways, key)
	}
	p.gateway[key] = g
}

// SwitchGateway switches an installed gateway plugin off or on again, as the owner does in Plugins: a gateway that
// is off offers no method and starts no payment, and Readiness lists it with Enabled false.
func (p *Payments) SwitchGateway(key string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.off[key] = !on
}

// Consumer installs c as the consumer plugin key: the one Core asks to confirm, and tells about its sessions.
func (p *Payments) Consumer(key string, c nilda.PaymentConsumer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.consumer[key] = c
}

// ---- what a test reads -----------------------------------------------------------------------------------

// GetSession returns a session as Core holds it now.
func (p *Payments) GetSession(id string) (nilda.PaymentSession, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[id]
	if !ok {
		return nilda.PaymentSession{}, false
	}
	return *s, true
}

// GetRefund returns a refund as Core holds it now — or a refund made at the processor that Core kept as money no
// payment holds (its Unmatched is true).
func (p *Payments) GetRefund(id string) (nilda.PaymentRefund, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.refunds[id]
	if !ok {
		r, ok = p.unmatched[id]
	}
	if !ok {
		return nilda.PaymentRefund{}, false
	}
	return *r, true
}

// Sessions returns every session, oldest first.
func (p *Payments) Sessions() []nilda.PaymentSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]nilda.PaymentSession, 0, len(p.order))
	for _, id := range p.order {
		out = append(out, *p.sessions[id])
	}
	return out
}

// Deliveries returns every attempt to tell a consumer something, in order — the ones it refused included.
func (p *Payments) Deliveries() []Delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Delivery(nil), p.log...)
}

// ---- Core's own jobs, run when a test says --------------------------------------------------------------

// Deliver runs Core's delivery job once. First every capture or void a gateway has not answered is asked again, with
// the same key (paymentcapture.go). Then every refund still `requested` is asked of its gateway
// (payment.refund) — a new one's FIRST ask happens here, as in Core, where CreateRefund only records the refund,
// and one whose answer was lost is asked again. Then every consumer that has not heard a change is told the
// session's — or the refund's — state as it is NOW, oldest change first. It returns how many deliveries are
// still owed: a consumer that answered with an error is owed until it answers without one, which is the
// promise Core makes about "the customer paid".
func (p *Payments) Deliver(ctx context.Context) int {
	p.askHoldsDue(ctx) // captures and voids whose answer was lost, asked again with the same key
	p.mu.Lock()
	due := make([]string, 0, len(p.refundDue))
	for id := range p.refundDue {
		due = append(due, id)
	}
	p.mu.Unlock()
	slices.Sort(due)
	for _, id := range due {
		p.askRefund(ctx, id)
	}

	p.mu.Lock()
	queue := p.owed
	p.owed = nil
	p.mu.Unlock()
	for _, o := range queue {
		p.deliver(ctx, o)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.owed)
}

// Expire runs Core's expiry for one session, as if its ExpiresAt had passed: a session nothing decided —
// created or redirected — becomes expired, and its consumer is owed the news. A session the processor has
// (pending) is not expired: the processor decides it. Anything else is refused, as the job would leave it.
func (p *Payments) Expire(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[id]
	if !ok {
		return fmt.Errorf("nildatest: no payment session %q", id)
	}
	if s.Status != nilda.PaymentCreated && s.Status != nilda.PaymentRedirected {
		return fmt.Errorf("nildatest: a %s session does not expire; only one nothing has decided does", s.Status)
	}
	p.move(s, nilda.PaymentExpired)
	return nil
}

// ExpireByHand moves a session to expired whatever its status, as a row edited outside Core would be — a restore of
// old data, a hand edit. Core's own paths never expire a charge of a kept method (its expiry moves one to pending, a
// start answer is never expired, pending never moves to expired), so this is the only way a test reaches what door D5
// books as a DUPLICATE: an expired renewal charge whose money arrives after another charge took its cycle.
func (p *Payments) ExpireByHand(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[id]
	if !ok {
		return fmt.Errorf("nildatest: no payment session %q", id)
	}
	s.Status, s.ClientAction, s.UpdatedAt = nilda.PaymentExpired, "", time.Now().UTC()
	p.owe(owed{session: s.ID})
	return nil
}

// reportedMoney is what a processor said it took, when that was not what the session asked.
type reportedMoney struct {
	amount   int64
	currency string
}

// Decide is a PERSON settling a pending payment, as the site owner does on Settings → Payments (Core's
// Decide), so a consumer can test what it is then told. decision is "resolve" or "reject"; note, at most 500
// characters and with no NUL in it, is the person's own words.
//
// "resolve" calls it paid. A payment Core held because the processor took a different amount is resolved AT
// THE PROCESSOR'S AMOUNT — the consumer is told a resolved session whose AmountMinor is not the one it asked
// for, and books that — and one the processor took in another currency is refused: that money is refunded at
// the processor, never booked as this payment. "reject" closes it without money: amount_mismatch stays the
// reason when that is why it was held, cancelled otherwise, and the note is its failure message. Only a pending
// payment can be decided. The consumer is owed the news, as after any change.
//
// A payment still waiting at its card reader (in person, not held for a mismatch, its void not given up) is decided
// as Core decides it: a reject calls the reader off first (payment.void), and a RESOLVE asks the gateway to look first
// (payment.sync, through Sync). If the look-up reports the money, the payment ends on the gateway's word. While it
// still waits, the resolve is refused, in Core's words (Core's audit of 2026-12-04): nobody knows yet whether the
// payer paid. To resolve one in a test, report it from the gateway; or reject it.
func (p *Payments) Decide(id, decision, note string) (nilda.PaymentSession, error) {
	if decision != "resolve" && decision != "reject" {
		return nilda.PaymentSession{}, fmt.Errorf("nildatest: a decision is resolve or reject, not %q", decision)
	}
	if utf8.RuneCountInString(note) > maxPaymentText {
		return nilda.PaymentSession{}, fmt.Errorf("nildatest: a note is at most %d characters", maxPaymentText)
	}
	if strings.IndexByte(note, 0) >= 0 {
		return nilda.PaymentSession{}, fmt.Errorf("nildatest: text in a payment may not hold a NUL character")
	}
	// A payment still waiting at its card reader is called off THERE first, as Core does: the void's answer ends it, and
	// no answer is an error with the void still owed. One whose void the kit stopped asking is the person's to close.
	p.mu.Lock()
	if s, ok := p.sessions[id]; ok && decision == "reject" && s.Reader != "" && voidable(*s) && !p.voidGivenUp(*s) {
		p.mu.Unlock()
		out, err := p.callOffReader(context.Background(), id)
		if err != nil {
			return nilda.PaymentSession{}, fmt.Errorf("nildatest: the card reader's gateway did not answer the call to "+
				"stop it; the payment stays pending until it answers: %w", err)
		}
		if out.Status != nilda.PaymentPending {
			return out, nil
		}
		p.mu.Lock()
	}
	// A resolve of a payment still waiting at its reader asks the gateway first (payment.sync, as Core's Decide does):
	// what it finds it reports, and the payment ends on its word. Still waiting after that, the resolve is refused below.
	if s, ok := p.sessions[id]; ok && decision == "resolve" && p.waitingAtReader(*s) {
		p.mu.Unlock()
		_ = p.Sync(context.Background(), id) // Core goes on whatever the look-up answered
		p.mu.Lock()
		if after, ok := p.sessions[id]; ok && after.Status == nilda.PaymentResolved {
			p.mu.Unlock()
			return *after, nil
		}
	}
	defer p.mu.Unlock()
	s, ok := p.sessions[id]
	if !ok {
		return nilda.PaymentSession{}, fmt.Errorf("nildatest: no payment session %q", id)
	}
	if s.Status != nilda.PaymentPending {
		return nilda.PaymentSession{}, fmt.Errorf("nildatest: only a payment that is pending can be decided by a person; this one is %s", s.Status)
	}
	if decision == "resolve" && p.waitingAtReader(*s) {
		return nilda.PaymentSession{}, fmt.Errorf("nildatest: this payment is still waiting at its card reader, and the " +
			"gateway has not said the payer paid; it resolves by itself when the gateway reports the money. To stop it, " +
			"reject it: the reader is called off first")
	}
	took, held := p.reported[s.ID]
	held = held && s.FailureCode == nilda.PaymentFailAmountMismatch
	if decision == "resolve" {
		if held {
			if took.currency != s.Currency {
				return nilda.PaymentSession{}, fmt.Errorf("nildatest: the processor took %s for a payment asked in %s; that "+
					"cannot be booked as this payment — refund it at the processor and reject this one", took.currency, s.Currency)
			}
			s.AmountMinor = took.amount
			delete(p.reported, s.ID)
		} else if s.CaptureRequestedMinor > 0 {
			s.AmountMinor = s.CaptureRequestedMinor // a capture the processor sat on: what was asked is what was taken
		}
		s.FailureCode, s.FailureReason, s.FailureMessage = "", "", ""
		p.move(s, nilda.PaymentResolved)
		p.voidAskAfter(s, nilda.PaymentPending)
		return *s, nil
	}
	code := nilda.PaymentFailCancelled
	if s.FailureCode == nilda.PaymentFailAmountMismatch {
		code = nilda.PaymentFailAmountMismatch
	}
	s.FailureCode, s.FailureReason, s.FailureMessage = code, "", note
	p.move(s, nilda.PaymentRejected)
	p.voidAskAfter(s, nilda.PaymentPending)
	return *s, nil
}

// ---- the consumer's side, callable directly --------------------------------------------------------------

// CreateSession creates a payment as the consumer plugin would, through the same checks, and asks the gateway
// to start it — for a gateway's test, which has no consumer of its own. It is not keyed: every call is a new
// attempt. (A consumer's own calls, through its Core's API, go through the idempotency layer as in Core.)
func (p *Payments) CreateSession(ctx context.Context, consumer string, params nilda.PaymentSessionParams) (nilda.PaymentSession, error) {
	return p.createSession(ctx, consumer, params)
}

// ---- the HTTP surface, as Core serves it under /api/rest/v1 ---------------------------------------------

// routes answers one plugin's calls. The server is bound to the plugin, so the caller is never taken from the
// request: there is no header a test could set to be somebody else.
func (p *Payments) routes(caller string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) > 0 && parts[0] == "users" && p.Site != nil {
			p.mu.Lock()
			h := p.hosts[caller]
			p.mu.Unlock()
			p.Site.serve(h, w, r)
			return
		}
		if len(parts) < 2 || parts[0] != "payments" {
			writeError(w, notFound("no such route: %s %s", r.Method, r.URL.Path))
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		ctx := r.Context()
		if p.savedRoutes(w, r, caller, parts, body) || p.captureRoutes(w, r, caller, parts, body) ||
			p.repriceRoutes(w, r, caller, parts, body) {
			return
		}
		switch {
		case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "methods":
			if err := p.may(caller, "payment_session"); err != nil {
				writeError(w, err)
				return
			}
			opts, err := p.methods(ctx, r.URL.Query().Get("currency"))
			answer(w, http.StatusOK, opts, err)

		case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "readiness":
			if err := p.may(caller, "payment_session"); err != nil {
				writeError(w, err)
				return
			}
			ready, err := p.readiness(ctx, r.URL.Query().Get("currency"))
			answer(w, http.StatusOK, ready, err)

		case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "sessions":
			p.keyed(w, r, caller, body, func() (int, any, error) {
				var params nilda.PaymentSessionParams
				if err := json.Unmarshal(body, &params); err != nil {
					return 0, nil, invalid("the body is not a payment session: %v", err)
				}
				s, err := p.createSession(ctx, caller, params)
				p.remember(r, caller, s, err)
				return http.StatusCreated, s, err
			})

		case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "sessions":
			s, err := p.sessionByKey(caller, r.URL.Query().Get("key"))
			answer(w, http.StatusOK, s, err)

		case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "sessions":
			s, err := p.readSession(caller, parts[2])
			answer(w, http.StatusOK, s, err)

		case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "sessions" && parts[3] == "refunds":
			p.keyed(w, r, caller, body, func() (int, any, error) {
				var params nilda.PaymentRefundParams
				if err := json.Unmarshal(body, &params); err != nil {
					return 0, nil, invalid("the body is not a refund: %v", err)
				}
				rf, err := p.createRefund(ctx, caller, parts[2], params)
				return http.StatusCreated, rf, err
			})

		case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "refunds":
			rf, err := p.readRefund(caller, parts[2])
			answer(w, http.StatusOK, rf, err)

		case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "sessions" && parts[3] == "disputes":
			d, err := p.reportDispute(caller, parts[2], body)
			answer(w, http.StatusOK, d, err)

		case r.Method == http.MethodGet && len(parts) == 4 && parts[1] == "sessions" && parts[3] == "disputes":
			list, err := p.listDisputes(caller, parts[2])
			answer(w, http.StatusOK, list, err)

		case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "disputes" && parts[3] == "supersede":
			d, err := p.supersedeDispute(caller, parts[2], body)
			answer(w, http.StatusOK, d, err)

		case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "disputes":
			d, err := p.readDispute(caller, parts[2])
			answer(w, http.StatusOK, d, err)

		case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "sessions" && parts[3] == "external-refunds":
			rf, err := p.externalRefund(caller, parts[2], body)
			answer(w, http.StatusOK, rf, err)

		case (r.Method == http.MethodPut || r.Method == http.MethodGet) && len(parts) == 3 && parts[1] == "secrets":
			v, err := p.secret(caller, r.Method, parts[2], body)
			answer(w, http.StatusOK, v, err)

		case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "sessions":
			s, err := p.report(ctx, caller, parts[2], parts[3], body)
			answer(w, http.StatusOK, s, err)

		case r.Method == http.MethodPost && len(parts) == 4 && parts[1] == "refunds":
			rf, err := p.reportRefund(caller, parts[2], parts[3], body)
			answer(w, http.StatusOK, rf, err)

		default:
			writeError(w, notFound("no such route: %s %s", r.Method, r.URL.Path))
		}
	})
}

// keyed runs a write that must name its attempt, and answers a repeat the way Core's idempotency layer does:
// the same key and the same request get the first answer back, marked Idempotent-Replayed; the same key on a
// different request is refused; a repeat while the first is still running is a 409; a refused request (4xx)
// and an UNAVAILABLE one (503: nothing changed) keep nothing, so a retry runs.
func (p *Payments) keyed(w http.ResponseWriter, r *http.Request, caller string, body []byte, run func() (int, any, error)) {
	key := r.Header.Get("Idempotency-Key")
	if strings.TrimSpace(key) == "" {
		writeError(w, invalid("a payment write needs an Idempotency-Key naming this attempt"))
		return
	}
	if len(key) > 255 {
		writeError(w, invalid("Idempotency-Key is longer than 255 characters"))
		return
	}
	slot := caller + "\x00" + key
	sum := sha256.Sum256(append([]byte(r.Method+" "+r.URL.Path+"\n"), body...))
	p.mu.Lock()
	prev, seen := p.keys[slot]
	if !seen {
		p.keys[slot] = replay{sum: sum} // claimed: status 0 until the first answer is in
	}
	p.mu.Unlock()
	if seen {
		// In flight FIRST, as Core's answerRepeat: a claim has no answer to compare a body with until it is done,
		// so a repeat while the first runs is a 409 whatever it carries.
		if prev.status == 0 {
			writeError(w, &apiError{http.StatusConflict, "CONFLICT",
				"a request with this Idempotency-Key is still being processed; ask again in a moment"})
			return
		}
		if prev.sum != sum {
			writeError(w, invalid("this Idempotency-Key was used for a different request"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(prev.status)
		_, _ = w.Write(prev.body)
		return
	}
	// A PANIC is recorded as the 500 it is, as Core's layer does before re-panicking: left claimed, every retry
	// answered 409 "still being processed" for good, and the author never saw their own handler's panic.
	defer func() {
		if r := recover(); r != nil {
			p.mu.Lock()
			p.keys[slot] = replay{sum: sum, status: http.StatusInternalServerError,
				body: []byte(`{"error":{"code":"INTERNAL","message":"internal error"}}`)}
			p.mu.Unlock()
			panic(r)
		}
	}()
	status, v, err := run()
	rec := httptest.NewRecorder()
	answer(rec, status, v, err)
	p.mu.Lock()
	if (rec.Code >= 400 && rec.Code < 500) || rec.Code == http.StatusServiceUnavailable {
		delete(p.keys, slot) // it changed nothing: the key is given back
	} else {
		p.keys[slot] = replay{sum: sum, status: rec.Code, body: rec.Body.Bytes()}
	}
	p.mu.Unlock()
	for k, vs := range rec.Header() {
		w.Header()[k] = vs
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

// ---- the rules -------------------------------------------------------------------------------------------

func (p *Payments) may(caller, capability string) error {
	p.mu.Lock()
	h := p.hosts[caller]
	p.mu.Unlock()
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.granted[capability] {
		return &apiError{http.StatusForbidden, "FORBIDDEN",
			fmt.Sprintf("plugin %q lacks the %q capability — declare it in plugin.json", caller, capability)}
	}
	return nil
}

// installedGateway returns the gateway plugin key, if it is installed and holds payment_gateway.
func (p *Payments) installedGateway(key string) (nilda.PaymentGateway, bool) {
	p.mu.Lock()
	g, ok := p.gateway[key]
	off := p.off[key]
	p.mu.Unlock()
	if !ok || off || p.may(key, "payment_gateway") != nil {
		return nil, false
	}
	return g, true
}

// installedConsumer returns the consumer plugin key, if it is installed and holds payment_session: Core sends
// the consumer hooks to nobody else.
func (p *Payments) installedConsumer(key string) (nilda.PaymentConsumer, bool) {
	p.mu.Lock()
	c, ok := p.consumer[key]
	p.mu.Unlock()
	if !ok || p.may(key, "payment_session") != nil {
		return nil, false
	}
	return c, true
}

func (p *Payments) describe(ctx context.Context, key string) ([]nilda.PaymentMethod, bool) {
	g, ok := p.installedGateway(key)
	if !ok {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, gatewayHookBudget)
	defer cancel()
	out, _, err := nilda.DispatchPaymentGatewayHook(ctx, nil, g, nilda.HookPaymentDescribe, []byte(`{}`))
	if err != nil {
		return nil, false // Core logs it and lists the gateway's methods as none
	}
	var res nilda.PaymentDescribeResponse
	if json.Unmarshal(out, &res) != nil {
		return nil, false
	}
	return res.Methods, true
}

func (p *Payments) methods(ctx context.Context, currency string) ([]nilda.PaymentOption, error) {
	code := strings.ToUpper(strings.TrimSpace(currency))
	if _, ok := nilda.MinorUnits(code); !ok {
		return nil, invalid("%q is not a currency ISO 4217 gives a minor unit to", currency)
	}
	p.mu.Lock()
	keys := append([]string(nil), p.gateways...)
	p.mu.Unlock()
	opts := []nilda.PaymentOption{}
	for _, key := range keys {
		methods, ok := p.describe(ctx, key)
		if !ok {
			continue
		}
		for _, m := range methods {
			if takes(m, code) {
				opts = append(opts, nilda.PaymentOption{Gateway: key, Method: m.Key, Label: m.Label,
					Description: m.Description, Refunds: m.Refunds, Test: m.Test, Supports: nilda.SupportsOf(m),
					CredentialTypes: m.CredentialTypes, Readers: m.Readers, Express: m.Express, Marks: m.Marks,
					CurrencyDigits: digitsOf(m, code)})
			}
		}
	}
	return opts, nil
}

// readiness is Core's answer to Payments.Readiness: every gateway registered (a plugin holding payment_gateway),
// in registration order, with its switch; and the switched-on methods that take the currency.
func (p *Payments) readiness(ctx context.Context, currency string) (nilda.PaymentsReadiness, error) {
	opts, err := p.methods(ctx, currency)
	if err != nil {
		return nilda.PaymentsReadiness{}, err
	}
	p.mu.Lock()
	keys := append([]string(nil), p.gateways...)
	off := make(map[string]bool, len(p.off))
	for k, v := range p.off {
		off[k] = v
	}
	p.mu.Unlock()
	out := nilda.PaymentsReadiness{Gateways: []nilda.PaymentGatewayState{}, MethodsOn: len(opts)}
	for _, key := range keys {
		if p.may(key, "payment_gateway") != nil {
			continue
		}
		out.Gateways = append(out.Gateways, nilda.PaymentGatewayState{Key: key, Name: key, Enabled: !off[key]})
	}
	for _, o := range opts {
		if o.Test {
			out.Test = true
		}
	}
	return out, nil
}

// digitsOf is the asked currency's entry of the method's CurrencyDigits, as Core passes it on: nil when the gateway
// states none for it.
func digitsOf(m nilda.PaymentMethod, currency string) map[string]int {
	if d, ok := m.CurrencyDigits[currency]; ok {
		return map[string]int{currency: d}
	}
	return nil
}

func takes(m nilda.PaymentMethod, currency string) bool {
	if len(m.Currencies) == 0 {
		return true
	}
	for _, c := range m.Currencies {
		if strings.EqualFold(c, currency) {
			return true
		}
	}
	return false
}

func (p *Payments) method(ctx context.Context, gateway, key, currency string) (nilda.PaymentMethod, error) {
	methods, ok := p.describe(ctx, gateway)
	if !ok {
		return nilda.PaymentMethod{}, invalid("no gateway %q is installed and taking payments", gateway)
	}
	for _, m := range methods {
		if m.Key == key {
			if !takes(m, currency) {
				return nilda.PaymentMethod{}, invalid("gateway %q's %q does not take %s", gateway, key, currency)
			}
			return m, nil
		}
	}
	return nilda.PaymentMethod{}, invalid("gateway %q offers no method %q", gateway, key)
}

func (p *Payments) onSite(field, raw string) error {
	if raw == "" {
		return nil
	}
	site := p.site()
	want, _ := url.Parse(site)
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, want.Scheme) || !strings.EqualFold(u.Host, want.Host) {
		return invalid("%s must be on this site (%s), got %q", field, site, raw)
	}
	return nil
}

func (p *Payments) createSession(ctx context.Context, consumer string, params nilda.PaymentSessionParams) (nilda.PaymentSession, error) {
	if err := p.may(consumer, "payment_session"); err != nil {
		return nilda.PaymentSession{}, err
	}
	if err := params.Validate(); err != nil {
		return nilda.PaymentSession{}, invalid("%v", err)
	}
	if err := p.onSite("return_url", params.ReturnURL); err != nil {
		return nilda.PaymentSession{}, err
	}
	if err := p.onSite("cancel_url", params.CancelURL); err != nil {
		return nilda.PaymentSession{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(params.Currency))
	m, err := p.method(ctx, params.Gateway, params.Method, currency)
	if err != nil {
		return nilda.PaymentSession{}, err
	}
	// A delegated credential only on a method that takes its type, as Core refuses (v0.20.0).
	if params.Credential != nil && !slices.Contains(m.CredentialTypes, params.Credential.Type) {
		return nilda.PaymentSession{}, invalid("%q of %q does not take a %s credential", params.Method, params.Gateway,
			params.Credential.Type)
	}
	if err := mayKeep(m, params); err != nil {
		return nilda.PaymentSession{}, err
	}
	// An update keeps the kind and rhythm of the agreement it replaces, a method this consumer kept, as Core refuses.
	if err := p.keepsRhythm(consumer, params.Save); err != nil {
		return nilda.PaymentSession{}, err
	}
	// In person only through a method that takes cards at a reader, at one of its readers; and such a method takes no
	// session without one, as Core refuses (v0.58.0, door D5).
	if err := atReader(m, params); err != nil {
		return nilda.PaymentSession{}, err
	}
	// A hold only through a method that can hold, as Core refuses (v0.58.0).
	capture := nilda.CaptureAutomatic
	if params.Capture == nilda.CaptureManual {
		if !nilda.Supports(nilda.SupportsOf(m), nilda.SupportManualCapture) {
			return nilda.PaymentSession{}, invalid("%q of %q cannot hold the money for a later capture; it takes it at once",
				params.Method, params.Gateway)
		}
		capture = nilda.CaptureManual
	}
	now := time.Now().UTC()
	expires := now.Add(sessionLifetime)
	s := &nilda.PaymentSession{
		ID: newID(), Consumer: consumer, Gateway: params.Gateway, Method: params.Method,
		Reference: params.Reference, AmountMinor: params.AmountMinor, Currency: currency,
		Status: nilda.PaymentCreated, Test: m.Test, Description: params.Description,
		ReturnURL: params.ReturnURL, CancelURL: params.CancelURL, Email: params.Email, Locale: params.Locale,
		Supports: nilda.SupportsOf(m), Fulfilment: params.Fulfilment,
		BillingAddress: params.BillingAddress, ShippingAddress: params.ShippingAddress, Save: params.Save,
		Reader: params.Reader, Capture: capture, ExpiresAt: &expires, CreatedAt: now, UpdatedAt: now,
		Lines: params.Lines, Breakdown: params.Breakdown, Agreement: params.Agreement, Cycle: params.Cycle,
	}
	if s.CancelURL == "" {
		s.CancelURL = s.ReturnURL
	}
	p.mu.Lock()
	// The payer paying a renewal's cycle on-session holds it as a kept charge does (v0.69.0): Core's one index.
	if err := p.cycleFreeLocked(consumer, params.Agreement, params.Cycle); err != nil {
		p.mu.Unlock()
		return nilda.PaymentSession{}, err
	}
	p.sessions[s.ID] = s
	p.order = append(p.order, s.ID)
	if params.Credential != nil {
		p.credentialed[s.ID] = true // its type is the session's record in Core (credential_type), never the token
	}
	snapshot := *s
	p.mu.Unlock()

	res, err := p.start(ctx, snapshot, params.Credential)
	p.mu.Lock()
	p.applyStart(s, res, err, now)
	// The till's Cancel sent before this answer: handed to the reader now, or dropped (voidAskAfter), as Core does.
	p.voidAskAfter(s, nilda.PaymentCreated)
	handOn := s.VoidRequested && p.holdDue[s.ID]
	out := *s
	p.mu.Unlock()
	if handOn {
		if got, err := p.askHold(ctx, s.ID); err == nil {
			return got, nil
		}
		out, _ = p.GetSession(s.ID) // an unanswered void stays owed; the till hears the payment as it stands
	}
	return out, nil
}

// applyStart records the gateway's start answer, as Core's applyStart does. Callers hold p.mu.
func (p *Payments) applyStart(s *nilda.PaymentSession, res nilda.PaymentStartResult, err error, now time.Time) {
	if s.Status != nilda.PaymentCreated {
		// The gateway reported an outcome before its start answer arrived — its processor settled at once.
		// That report is the truth; the start answer describes a moment already past.
		return
	}
	defer func() {
		if s.Reader != "" && s.Status == nilda.PaymentPending {
			// A payment waiting at its reader waits minutes, not the day a page is given (paymentinperson.go).
			var at *time.Time
			if err == nil {
				at = res.ExpiresAt
			}
			t := readerDeadline(now, at)
			s.ExpiresAt = &t
		}
	}()
	if err != nil && s.Reader != "" {
		// The amount may be on the reader, and the payer's card on it: held pending and looked up (Sync), as Core does —
		// never closed as "nothing was charged", which would send the till to take the money twice.
		p.move(s, nilda.PaymentPending)
		return
	}
	if err == nil && s.Reader != "" && res.Status == nilda.PaymentRedirected {
		// The payer is at a reader: a gateway that answers with a page sent nothing to it.
		s.FailureCode, s.FailureReason, s.FailureMessage = nilda.PaymentFailInvalidRequest, "", "the payer is at a card reader, not on a page; nothing was charged"
		p.move(s, nilda.PaymentRejected)
		return
	}
	if err != nil {
		// The gateway did not answer. The session is closed, and the consumer can offer the payer another try.
		// No message, as Core writes none: the code is the answer, and a consumer showing FailureMessage would
		// show text here that a real site never sends.
		s.FailureCode, s.FailureReason = nilda.PaymentFailProviderUnavailable, ""
		s.FailureMessage = ""
		p.move(s, nilda.PaymentRejected)
		return
	}
	s.ProviderRef = res.ProviderRef
	if res.ExpiresAt != nil && res.ExpiresAt.After(now) {
		t := res.ExpiresAt.UTC()
		s.ExpiresAt = &t
	}
	switch res.Status {
	case nilda.PaymentRedirected:
		s.RedirectURL = res.RedirectURL
		s.ClientAction = res.ClientAction // kept while the session is redirected (move drops it)
	case nilda.PaymentRejected:
		s.FailureCode, s.FailureReason, s.FailureMessage = res.FailureCode, res.FailureReason, res.FailureMessage
	}
	p.move(s, res.Status)
}

func (p *Payments) start(ctx context.Context, s nilda.PaymentSession, cred *nilda.PaymentCredential) (nilda.PaymentStartResult, error) {
	g, ok := p.installedGateway(s.Gateway)
	if !ok {
		return nilda.PaymentStartResult{}, fmt.Errorf("gateway %q is not installed", s.Gateway)
	}
	// The credential rides the start request once and is kept nowhere — as Core does.
	payload, _ := json.Marshal(nilda.PaymentStartRequest{Session: s, Credential: cred})
	ctx, cancel := context.WithTimeout(ctx, gatewayHookBudget)
	defer cancel()
	out, _, err := nilda.DispatchPaymentGatewayHook(ctx, nil, g, nilda.HookPaymentStart, payload)
	if err != nil {
		return nilda.PaymentStartResult{}, err
	}
	var res nilda.PaymentStartResult
	if err := json.Unmarshal(out, &res); err != nil {
		return nilda.PaymentStartResult{}, err
	}
	return res, nil
}

// move changes a session's status by the state machine and owes its consumer the news. Callers hold p.mu.
func (p *Payments) move(s *nilda.PaymentSession, to string) bool {
	if s.Status == to || !nilda.PaymentCanMove(s.Status, to) {
		return false
	}
	from := s.Status
	s.Status = to
	if to != nilda.PaymentRedirected {
		s.ClientAction = "" // the payer's page needs it only while the session waits there
	}
	s.UpdatedAt = time.Now().UTC()
	p.owe(owed{session: s.ID})
	p.cycleMovedLocked(s, from) // a renewal's cycle: promotion, the retell, a duplicate settling (paymentsaved.go)
	return true
}

// owe queues a delivery once: a consumer is told the latest state, not every state it missed.
func (p *Payments) owe(o owed) {
	if !slices.Contains(p.owed, o) {
		p.owed = append(p.owed, o)
	}
}

func (p *Payments) deliver(ctx context.Context, o owed) {
	if o.saved != "" {
		p.deliverSaved(ctx, o)
		return
	}
	p.mu.Lock()
	s := *p.sessions[o.session]
	var rf nilda.PaymentRefund
	var dp nilda.PaymentDispute
	hook := nilda.HookPaymentSessionUpdated
	payload, _ := json.Marshal(nilda.PaymentSessionUpdate{Session: s})
	switch {
	case o.refund != "":
		rf = *p.refunds[o.refund]
		hook = nilda.HookPaymentRefundUpdated
		payload, _ = json.Marshal(nilda.PaymentRefundUpdate{Refund: rf, Session: s})
	case o.dispute != "":
		dp = *p.disputes[o.dispute]
		hook = nilda.HookPaymentDisputeUpdated
		payload, _ = json.Marshal(nilda.PaymentDisputeUpdate{Dispute: dp, Session: s})
	}
	p.mu.Unlock()
	c, ok := p.installedConsumer(s.Consumer)

	var err error
	handled := true
	if !ok {
		err = fmt.Errorf("consumer %q is not installed", s.Consumer)
	} else {
		cctx, cancel := context.WithTimeout(ctx, consumerHookBudget)
		_, handled, err = nilda.DispatchPaymentConsumerHook(cctx, nil, c, hook, payload)
		cancel()
	}
	if ok && !handled {
		// A consumer that does not take dispute news (no PaymentDisputeConsumer) is never subscribed to the hook,
		// so Core cannot send it: the delivery is recorded as refused and not owed again — as Core keeps the row
		// and shows the owner that this consumer does not hear disputes.
		err = ErrNotSubscribed
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = append(p.log, Delivery{Consumer: s.Consumer, Hook: hook, Session: s, Refund: rf, Dispute: dp, Err: err})
	if err != nil && !errors.Is(err, ErrNotSubscribed) {
		p.owe(o)
	}
}

// ErrNotSubscribed is a delivery Core does not make because the plugin never subscribed to the hook: a consumer
// that does not implement nilda.PaymentDisputeConsumer, a gateway that does not implement nilda.PaymentSyncer.
var ErrNotSubscribed = errors.New("not subscribed")

// readSession is the session, for its consumer or its gateway; anyone else is told it does not exist.
// remember keeps which session a consumer's key made, as Core's payment tables keep it for good.
func (p *Payments) remember(r *http.Request, caller string, s nilda.PaymentSession, err error) {
	if err != nil || s.ID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.byKey[caller+"\x00"+r.Header.Get("Idempotency-Key")] = s.ID
}

// sessionByKey is Core's GET /payments/sessions?key=: the caller's own session made under key, never another's.
func (p *Payments) sessionByKey(caller, key string) (nilda.PaymentSession, error) {
	if key == "" {
		return nilda.PaymentSession{}, invalid("name the Idempotency-Key the payment was asked under (?key=)")
	}
	p.mu.Lock()
	id := p.byKey[caller+"\x00"+key]
	p.mu.Unlock()
	return p.readSession(caller, id)
}

func (p *Payments) readSession(caller, id string) (nilda.PaymentSession, error) {
	if p.may(caller, "payment_session") != nil && p.may(caller, "payment_gateway") != nil {
		return nilda.PaymentSession{}, p.may(caller, "payment_session")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[id]
	if !ok || (s.Consumer != caller && s.Gateway != caller) {
		return nilda.PaymentSession{}, notFound("no payment session %q", id)
	}
	return *s, nil
}

func (p *Payments) readRefund(caller, id string) (nilda.PaymentRefund, error) {
	if p.may(caller, "payment_session") != nil && p.may(caller, "payment_gateway") != nil {
		return nilda.PaymentRefund{}, p.may(caller, "payment_session")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rf, ok := p.refunds[id]
	if !ok {
		// A refund kept as money no payment holds is the gateway's to read, never the consumer's: it is not the order's.
		if u, ok := p.unmatched[id]; ok && p.sessions[u.Session].Gateway == caller {
			return *u, nil
		}
		return nilda.PaymentRefund{}, notFound("no refund %q", id)
	}
	s := p.sessions[rf.Session]
	if s.Consumer != caller && s.Gateway != caller {
		return nilda.PaymentRefund{}, notFound("no refund %q", id)
	}
	return *rf, nil
}

// report applies a gateway's resolve, reject, pending or confirm to a session routed to it.
func (p *Payments) report(ctx context.Context, caller, id, verb string, body []byte) (any, error) {
	if err := p.may(caller, "payment_gateway"); err != nil {
		return nil, err
	}
	// The body first, as Core validates a report before it looks the session up: a malformed one is 422 whether
	// or not the session exists, never a 404.
	if err := checkReport(verb, body); err != nil {
		return nil, err
	}
	p.mu.Lock()
	s, ok := p.sessions[id]
	if !ok || s.Gateway != caller {
		p.mu.Unlock()
		return nil, notFound("no payment session %q", id)
	}
	if verb == "confirm" {
		snapshot := *s
		p.mu.Unlock()
		return p.confirm(ctx, snapshot)
	}
	defer p.mu.Unlock()
	if p.asking[id] {
		// Core holds the session's lock while it asks the gateway to capture or void it: a report made from inside that
		// hook waits on the lock until the hook's time runs out. Refused here at once, so the author sees why.
		return nil, &apiError{http.StatusConflict, "CONFLICT", "Core is asking this gateway to capture or void this " +
			"payment right now: answer the hook — its answer is the report — rather than reporting from inside it"}
	}

	// A report that ends what a void was asked to let go drops the void; one that leaves a start's cancel waiting at its
	// reader hands it on (Core's voidAskAfter).
	was := s.Status
	out, err := func() (any, error) {
		switch verb {
		case "authorize":
			return p.authorize(s, body)

		case "resolve":
			var r nilda.PaymentResolution
			if err := json.Unmarshal(body, &r); err != nil {
				return nil, invalid("the body is not a resolution: %v", err)
			}
			if err := r.Validate(); err != nil {
				return nil, invalid("%v", err)
			}
			// Nothing below writes to the session until the report is known to apply: a refused report changes
			// nothing, not even the processor's reference.
			// Core's normalisation (strings.ToUpper(strings.TrimSpace(...))) before the comparison: " eur" is EUR there.
			took := reportedMoney{amount: r.AmountMinor, currency: strings.ToUpper(strings.TrimSpace(r.Currency))}
			// A capture asked for is what the processor must say it took (v0.58.0); otherwise the payment's amount.
			if took.amount != expectedAmount(*s) || took.currency != s.Currency {
				// The processor took something other than what was asked. Neither paid nor unpaid: a person
				// decides, so the session is held where the consumer ships nothing.
				if s.Status != nilda.PaymentPending && !nilda.PaymentCanMove(s.Status, nilda.PaymentPending) {
					return nil, conflict(s)
				}
				// The same mismatch again — the processor's redelivery — changes nothing, as in Core. What the
				// processor reported is the owner's to read (Settings → Payments), not the wire's: no failure message.
				if s.Status == nilda.PaymentPending && s.FailureCode == nilda.PaymentFailAmountMismatch && p.reported[s.ID] == took {
					return *s, nil
				}
				p.reported[s.ID] = took
				if r.ProviderRef != "" {
					s.ProviderRef = r.ProviderRef
				}
				// Money, held for a person, for a cycle another charge holds: a duplicate of it, as Core (paysMoney).
				if holder := p.lateForHeldCycleLocked(s); holder != "" {
					s.DuplicateOf = holder
				}
				s.FailureCode, s.FailureReason, s.FailureMessage = nilda.PaymentFailAmountMismatch, "", ""
				if !p.move(s, nilda.PaymentPending) {
					// Already pending: the status is the same, the reason is not — the consumer hears it.
					s.UpdatedAt = time.Now().UTC()
					p.owe(owed{session: s.ID})
				}
				return *s, nil
			}
			// A LATE ANSWER FOR A CYCLE TAKEN MEANWHILE (door D5): money for a renewal's charge that had EXPIRED, arriving
			// while another charge holds its cycle (paid or still deciding), is booked — resolved, naming that charge —
			// never refused: the payer paid twice, and the consumer refunds it once that charge has resolved, as Core does.
			// A REJECTED charge's money is refused below (409), as any rejected payment's is.
			if paid := p.lateForHeldCycleLocked(s); paid != "" {
				if r.ProviderRef != "" {
					s.ProviderRef = r.ProviderRef
				}
				now := time.Now().UTC()
				s.DuplicateOf, s.FailureCode, s.FailureReason, s.FailureMessage, s.Instrument, s.ResolvedAt = paid, "", "", "", r.Instrument, &now
				s.Status, s.UpdatedAt = nilda.PaymentResolved, now
				p.owe(owed{session: s.ID})
				return *s, nil
			}
			if s.Status != nilda.PaymentResolved && !nilda.PaymentCanMove(s.Status, nilda.PaymentResolved) {
				return nil, conflict(s)
			}
			if r.Saved != nil && s.Save == nil {
				return nil, invalid("this session keeps no payment method; it was not created with Save")
			}
			if r.ProviderRef != "" && s.Status != nilda.PaymentResolved {
				s.ProviderRef = r.ProviderRef
			}
			if s.Status == nilda.PaymentResolved {
				// The kept method may arrive after the money (a capture event before the order that names it): kept
				// then, and the consumer told — as Core does.
				if r.Saved != nil && s.Save != nil && s.SavedMethod == "" {
					p.keep(s, r.Saved)
					s.UpdatedAt = time.Now().UTC()
					p.owe(owed{session: s.ID})
				}
				return *s, nil
			}
			p.keep(s, r.Saved)
			// A captured hold resolves at what was taken: AmountMinor becomes it, and a refund is bounded by it.
			s.AmountMinor = expectedAmount(*s)
			// What the payer paid with and when the money arrived: kept from the first resolution, as Core does.
			s.Instrument = r.Instrument
			now := time.Now().UTC()
			s.ResolvedAt = &now
			return p.apply(s, nilda.PaymentResolved)

		case "reject":
			var r nilda.PaymentRejection
			if err := json.Unmarshal(body, &r); err != nil {
				return nil, invalid("the body is not a rejection: %v", err)
			}
			// Core never refuses a report for its reason (v0.91.0): one it does not keep — a later SDK's, or one beside
			// another code — is dropped and the failure kept.
			r.FailureReason = keptFailureReason(r.FailureCode, r.FailureReason)
			if err := r.Validate(); err != nil {
				return nil, invalid("%v", err)
			}
			if s.Status == nilda.PaymentRejected {
				return *s, nil // the same verdict again: nothing to change
			}
			if !nilda.PaymentCanMove(s.Status, nilda.PaymentRejected) {
				return nil, conflict(s)
			}
			if r.ProviderRef != "" {
				s.ProviderRef = r.ProviderRef
			}
			s.FailureCode, s.FailureReason, s.FailureMessage = r.FailureCode, r.FailureReason, r.FailureMessage
			// A hold whose void was asked that the processor reports cancelled or lapsed IS that void, whose answer was lost:
			// it ends as the void's answer ends it, and the void is no longer owed (Core's Reject).
			if voidable(*s) && s.VoidRequested &&
				(r.FailureCode == nilda.PaymentFailCancelled || r.FailureCode == nilda.PaymentFailExpired) {
				s.FailureCode, s.FailureReason, s.FailureMessage, s.VoidRequested = nilda.PaymentFailVoided, "", "", false
				delete(p.holdDue, id)
			}
			return p.apply(s, nilda.PaymentRejected)

		case "pending":
			var r struct {
				ProviderRef string `json:"provider_ref"`
			}
			if len(body) > 0 {
				if err := json.Unmarshal(body, &r); err != nil {
					return nil, invalid("the body is not a pending report: %v", err)
				}
			}
			if len(r.ProviderRef) > maxProviderRef {
				return nil, invalid("a processor's reference is at most %d bytes", maxProviderRef)
			}
			if s.Status == nilda.PaymentPending {
				return *s, nil // already pending: nothing changes, the reference included (Core's MarkPending)
			}
			// No money, for a cycle another charge holds: refused, the charge stays expired — never "paid twice" (Core).
			if holder := p.lateForHeldCycleLocked(s); holder != "" {
				return nil, &apiError{http.StatusConflict, "CONFLICT", fmt.Sprintf("cycle %d of agreement %q is held by "+
					"charge %s; this charge stays expired — money reported on it later is booked as that charge's duplicate",
					s.Cycle, s.Agreement, holder)}
			}
			if !nilda.PaymentCanMove(s.Status, nilda.PaymentPending) {
				return nil, conflict(s)
			}
			if r.ProviderRef != "" {
				s.ProviderRef = r.ProviderRef
			}
			return p.apply(s, nilda.PaymentPending)
		}
		return nil, notFound("no such report %q", verb)
	}()
	// The processor's risk verdict rides a hold or a resolution Core accepted (v0.58.0, EXPERIMENTAL): kept once, the
	// consumer told when it is all that changed (paymentrisk.go).
	if err == nil && (verb == "authorize" || verb == "resolve") && keepRisk(s, reportedRisk(body)) {
		p.owe(owed{session: s.ID})
	}
	p.voidAskAfter(s, was)
	if _, ok := out.(nilda.PaymentSession); ok && err == nil {
		return *s, nil
	}
	return out, err
}

// checkReport refuses a malformed report body, before any session is read — Core's order.
func checkReport(verb string, body []byte) error {
	switch verb {
	case "resolve":
		var r nilda.PaymentResolution
		if err := json.Unmarshal(body, &r); err != nil {
			return invalid("the body is not a resolution: %v", err)
		}
		if err := r.Validate(); err != nil {
			return invalid("%v", err)
		}
	case "reject":
		var r nilda.PaymentRejection
		if err := json.Unmarshal(body, &r); err != nil {
			return invalid("the body is not a rejection: %v", err)
		}
		if err := r.Validate(); err != nil {
			return invalid("%v", err)
		}
	case "authorize":
		var a nilda.PaymentAuthorization
		if err := json.Unmarshal(body, &a); err != nil {
			return invalid("the body is not an authorization: %v", err)
		}
		if err := a.Validate(); err != nil {
			return invalid("%v", err)
		}
	case "pending", "refund-resolve":
		var r struct {
			ProviderRef string `json:"provider_ref"`
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &r); err != nil {
				return invalid("the body is not a %s report: %v", verb, err)
			}
		}
		if len(r.ProviderRef) > maxProviderRef {
			return invalid("a processor's reference is at most %d bytes", maxProviderRef)
		}
		// Core's validateProviderRef: a NUL never reaches the database.
		if strings.IndexByte(r.ProviderRef, 0) >= 0 {
			return invalid("text in a payment may not hold a NUL character")
		}
	}
	return nil
}

// apply moves s to the status a report names: the same status is a no-op, a move the machine refuses is a
// 409 carrying where the session is. Callers hold p.mu.
func (p *Payments) apply(s *nilda.PaymentSession, to string) (any, error) {
	if s.Status == to {
		return *s, nil
	}
	if !p.move(s, to) {
		return nil, conflict(s)
	}
	if to == nilda.PaymentResolved && s.FailureCode == nilda.PaymentFailAmountMismatch {
		s.FailureCode, s.FailureReason, s.FailureMessage = "", "", ""
	}
	return *s, nil
}

func (p *Payments) confirm(ctx context.Context, s nilda.PaymentSession) (any, error) {
	if s.Status != nilda.PaymentCreated && s.Status != nilda.PaymentRedirected && s.Status != nilda.PaymentPending {
		return nil, conflict(&s)
	}
	// The payer approved at the processor: the amount they approved is the amount, so the session is re-priced no more.
	// One its consumer is calling off is refused, as Core refuses it: the page was given up, so nothing may be taken there.
	p.mu.Lock()
	p.approved[s.ID] = true
	callingOff := p.sessions[s.ID].VoidRequested
	p.mu.Unlock()
	if callingOff {
		return nil, errCallingOff()
	}
	c, ok := p.installedConsumer(s.Consumer)
	if !ok {
		return nil, &apiError{http.StatusServiceUnavailable, "UNAVAILABLE",
			fmt.Sprintf("the consumer %q could not be asked; ask again later", s.Consumer)}
	}
	payload, _ := json.Marshal(nilda.PaymentConfirmRequest{Session: s})
	cctx, cancel := context.WithTimeout(ctx, consumerHookBudget)
	defer cancel()
	out, _, err := nilda.DispatchPaymentConsumerHook(cctx, nil, c, nilda.HookPaymentConfirm, payload)
	if err != nil {
		return nil, &apiError{http.StatusServiceUnavailable, "UNAVAILABLE",
			fmt.Sprintf("the consumer %q could not decide: %v; ask again later", s.Consumer, err)}
	}
	var res nilda.PaymentConfirmResult
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, &apiError{http.StatusServiceUnavailable, "UNAVAILABLE", "the consumer's answer did not parse"}
	}
	if !res.Proceed {
		// The reason is bounded as Core bounds it — what is stored and what the gateway is answered.
		res.Reason = runes(res.Reason, maxPaymentText)
		p.mu.Lock()
		// Only if the session can still be refused, as Core: one the gateway settled while the consumer was being
		// asked has nothing to refuse, and writing consumer_refused onto it left a resolved payment with a
		// refusal's code.
		if live := p.sessions[s.ID]; nilda.PaymentCanMove(live.Status, nilda.PaymentRejected) {
			live.FailureCode, live.FailureReason, live.FailureMessage = nilda.PaymentFailConsumerRefused, "", res.Reason
			p.move(live, nilda.PaymentRejected)
		}
		p.mu.Unlock()
		return res, nil
	}
	// Ended while the consumer was asked: its yes is about a payment that is over (Core's keepOpenForCapture).
	p.mu.Lock()
	defer p.mu.Unlock()
	if live := p.sessions[s.ID]; live.Status != nilda.PaymentCreated && live.Status != nilda.PaymentRedirected &&
		live.Status != nilda.PaymentPending {
		return nil, conflict(live)
	}
	return res, nil
}

// errCallingOff is Core's answer to a gateway that would take the money of a payment its consumer is calling off.
func errCallingOff() error {
	return &apiError{http.StatusConflict, "CONFLICT", "this payment is being called off; take nothing"}
}

func (p *Payments) createRefund(ctx context.Context, caller, sessionID string, params nilda.PaymentRefundParams) (nilda.PaymentRefund, error) {
	if err := p.may(caller, "payment_session"); err != nil {
		return nilda.PaymentRefund{}, err
	}
	if err := params.Validate(); err != nil {
		return nilda.PaymentRefund{}, invalid("%v", err)
	}
	p.mu.Lock()
	s, ok := p.sessions[sessionID]
	if !ok || s.Consumer != caller {
		p.mu.Unlock()
		return nilda.PaymentRefund{}, notFound("no payment session %q", sessionID)
	}
	// Core's order: the status, then whether the gateway can be asked (503), then the sum (422) at the write — so
	// an over-refund while the gateway is down answers 503, as it does on a real site.
	if s.Status == nilda.PaymentAuthorized {
		p.mu.Unlock()
		return nilda.PaymentRefund{}, &apiError{http.StatusConflict, "CONFLICT",
			"this payment is only held, not taken: capture it, or void it to let the hold go — there is nothing to refund"}
	}
	if s.Status != nilda.PaymentResolved {
		p.mu.Unlock()
		return nilda.PaymentRefund{}, &apiError{http.StatusConflict, "CONFLICT",
			fmt.Sprintf("only a resolved payment can be refunded; this one is %s", s.Status)}
	}
	gateway, currency, supports, paid := s.Gateway, s.Currency, s.Supports, s.AmountMinor
	p.mu.Unlock()

	// As Core's refundable: a gateway that is not running is UNAVAILABLE — ask again later — and what the method
	// could do is what it could do WHEN THE PAYMENT WAS MADE (the session's Supports, copied at creation), never
	// what the gateway says today: a gateway whose key was removed would otherwise make every old payment
	// unrefundable (v0.10.4, B3).
	if _, ok := p.installedGateway(gateway); !ok {
		return nilda.PaymentRefund{}, &apiError{http.StatusServiceUnavailable, "UNAVAILABLE",
			fmt.Sprintf("the gateway %q that took this payment is not running; ask again later", gateway)}
	}
	if !nilda.Supports(supports, nilda.SupportRefund) {
		return nilda.PaymentRefund{}, invalid("the method this payment was made with cannot give money back through Nilda")
	}
	if params.AmountMinor < paid && !nilda.Supports(supports, nilda.SupportPartialRefund) {
		return nilda.PaymentRefund{}, invalid("the method this payment was made with gives money back only in full")
	}
	now := time.Now().UTC()
	rf := &nilda.PaymentRefund{ID: newID(), Session: sessionID, AmountMinor: params.AmountMinor,
		Currency: currency, Status: nilda.RefundRequested, Reason: params.Reason, CreatedAt: now, UpdatedAt: now}
	p.mu.Lock()
	// Asked again at the moment of writing: a second refund may have been written while the gateway was
	// asked about the method, and two refunds that each fit alone must not both be written.
	if err := p.refundFits(s, params.AmountMinor); err != nil {
		p.mu.Unlock()
		return nilda.PaymentRefund{}, err
	}
	p.refunds[rf.ID] = rf
	// Asked by the delivery job (Deliver), as Core asks it: CreateRefund answers REQUESTED and never waits on
	// the processor inside the consumer's call — an owner's row action has five seconds, a processor fifteen.
	p.refundDue[rf.ID] = true
	got := *rf
	p.mu.Unlock()
	return got, nil
}

// refundFits refuses a refund of an unpaid session, or one that would take the session's refunds — resolved
// and still in flight — past what was paid. Callers hold p.mu.
func (p *Payments) refundFits(s *nilda.PaymentSession, amount int64) error {
	if s.Status != nilda.PaymentResolved {
		return &apiError{http.StatusConflict, "CONFLICT",
			fmt.Sprintf("only a resolved payment can be refunded; this one is %s", s.Status)}
	}
	committed := p.committedRefunds(s.ID)
	// What the payer's bank has taken or is taking back, as Core counts it (v0.40.0): an open chargeback refuses any
	// refund, a lost one's amount is already given back — one in another currency counts as the whole payment.
	var lost int64
	for _, d := range p.disputes {
		if d.Session != s.ID || d.Stage != nilda.DisputeChargeback {
			continue
		}
		switch d.Status {
		case nilda.DisputeNeedsResponse, nilda.DisputeUnderReview:
			return &apiError{http.StatusConflict, "CONFLICT",
				"the payer's bank is taking this payment back (an open chargeback), so a refund now could pay it twice"}
		case nilda.DisputeLost:
			if d.Currency != s.Currency {
				lost += s.AmountMinor
			} else {
				lost += d.AmountMinor
			}
		}
	}
	if committed+lost+amount > s.AmountMinor {
		// As Core (lock-B round 6, P10): the refusal carries the numbers it was decided on, read by
		// nilda.RefundRefusalOf, so a consumer never guesses what the bank returned from the sentence.
		reason := nilda.RefundRefusalExceedsPaid
		if lost > 0 {
			reason = nilda.RefundRefusalLostChargeback
		}
		rest := s.AmountMinor - lost - committed
		if rest < 0 {
			rest = 0
		}
		return &detailedError{invalid("a refund of %d would take this payment's refunds to %d, past the %d paid less the %d a lost chargeback returned",
			amount, committed+amount, s.AmountMinor, lost).(*apiError),
			nilda.RefundRefusal{Reason: reason, PaidMinor: s.AmountMinor, ChargedBackMinor: lost,
				RefundedMinor: committed, RefundableMinor: rest, Currency: s.Currency}}
	}
	return nil
}

// committedRefunds is what a session's refunds have taken back or are taking, as Core's SumCommittedRefunds counts it:
// every refund not rejected and not reversed, and every refund made at the processor that Core kept for a person on
// this payment and that was not reversed — money that left, which uncounted would let the payment be refunded again
// beside it. Callers hold p.mu.
func (p *Payments) committedRefunds(session string) int64 {
	var committed int64
	for _, rf := range p.refunds {
		if rf.Session == session && rf.Status != nilda.RefundRejected && rf.ReversedAt == nil {
			committed += rf.AmountMinor
		}
	}
	if s := p.sessions[session]; s != nil && s.Status == nilda.PaymentResolved {
		for _, u := range p.unmatched {
			if u.Session == session && u.ReversedAt == nil {
				committed += u.AmountMinor
			}
		}
	}
	return committed
}

// recountRefunded sets a session's RefundedMinor to what its resolved refunds gave back, less any reversed — as
// Core's recountRefunded does, capped at what was paid. Callers hold p.mu.
func (p *Payments) recountRefunded(session string) {
	s := p.sessions[session]
	var total int64
	for _, rf := range p.refunds {
		if rf.Session == session && rf.Status == nilda.RefundResolved && rf.ReversedAt == nil {
			total += rf.AmountMinor
		}
	}
	s.RefundedMinor = min(total, s.AmountMinor)
}

// askRefund sends payment.refund for a requested refund. An unanswered one stays requested and is asked
// again by the delivery job — the processor may have given the money back before the answer was lost, so
// calling it failed would invite a second refund. The refund's id is the gateway's idempotency key.
func (p *Payments) askRefund(ctx context.Context, id string) {
	p.mu.Lock()
	rf := p.refunds[id]
	if rf.Status != nilda.RefundRequested {
		delete(p.refundDue, id)
		p.mu.Unlock()
		return
	}
	req := nilda.PaymentRefundRequest{Refund: *rf, Session: *p.sessions[rf.Session]}
	p.mu.Unlock()

	var res nilda.PaymentRefundResult
	g, ok := p.installedGateway(req.Session.Gateway)
	err := fmt.Errorf("gateway %q is not installed", req.Session.Gateway)
	if ok {
		payload, _ := json.Marshal(req)
		gctx, cancel := context.WithTimeout(ctx, gatewayHookBudget)
		var out []byte
		out, _, err = nilda.DispatchPaymentGatewayHook(gctx, nil, g, nilda.HookPaymentRefund, payload)
		cancel()
		if err == nil {
			err = json.Unmarshal(out, &res)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.refundDue[id] = true
		return
	}
	delete(p.refundDue, id)
	// The answer may arrive after a webhook already settled the refund; then it describes a moment past.
	if !nilda.RefundCanMove(rf.Status, res.Status) {
		return
	}
	if res.ProviderRef != "" {
		rf.ProviderRef = res.ProviderRef
	}
	if res.Status == nilda.RefundRejected {
		rf.FailureCode, rf.FailureMessage = res.FailureCode, res.FailureMessage
	}
	p.moveRefund(rf, res.Status)
}

// moveRefund changes a refund's status by the machine, keeps the session's refunded total, and owes the
// consumer the news. Callers hold p.mu.
func (p *Payments) moveRefund(rf *nilda.PaymentRefund, to string) bool {
	if rf.Status == to || !nilda.RefundCanMove(rf.Status, to) {
		return false
	}
	rf.Status = to
	rf.UpdatedAt = time.Now().UTC()
	if to == nilda.RefundResolved {
		p.recountRefunded(rf.Session)
	}
	p.owe(owed{session: rf.Session, refund: rf.ID})
	p.resettleLocked(rf.Session) // a duplicate this refund held back is settled again (paymentsaved.go)
	return true
}

// reportRefund applies a gateway's resolve or reject to a refund of a session routed to it.
func (p *Payments) reportRefund(caller, id, verb string, body []byte) (any, error) {
	if err := p.may(caller, "payment_gateway"); err != nil {
		return nil, err
	}
	check := verb
	if verb == "resolve" {
		check = "refund-resolve"
	}
	if err := checkReport(check, body); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	rf, ok := p.refunds[id]
	if !ok {
		// A refund Core kept as money no payment holds can be reported reversed (and only that): recorded on it once,
		// with no money moved and nothing of the order changed.
		if u, ok := p.unmatched[id]; ok && verb == "reverse" && p.sessions[u.Session].Gateway == caller {
			var r nilda.PaymentRejection
			if err := json.Unmarshal(body, &r); err != nil {
				return nil, invalid("the body is not a rejection: %v", err)
			}
			if err := r.Validate(); err != nil {
				return nil, invalid("%v", err)
			}
			if u.ReversedAt == nil {
				now := time.Now().UTC()
				u.ReversedAt, u.UpdatedAt = &now, now
			}
			return *u, nil
		}
	}
	if !ok || p.sessions[rf.Session].Gateway != caller {
		return nil, notFound("no refund %q", id)
	}
	var to string
	switch verb {
	case "resolve":
		var r struct {
			ProviderRef string `json:"provider_ref"`
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &r); err != nil {
				return nil, invalid("the body is not a refund resolution: %v", err)
			}
		}
		if len(r.ProviderRef) > maxProviderRef {
			return nil, invalid("a processor's reference is at most %d bytes", maxProviderRef)
		}
		if r.ProviderRef != "" && rf.Status != nilda.RefundResolved && rf.Status != nilda.RefundRejected {
			rf.ProviderRef = r.ProviderRef
		}
		to = nilda.RefundResolved
	case "reverse":
		var r nilda.PaymentRejection
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, invalid("the body is not a rejection: %v", err)
		}
		if err := r.Validate(); err != nil {
			return nil, invalid("%v", err)
		}
		// Only a refund that went through can be undone; it STAYS resolved (a final status), gains ReversedAt, and
		// the consumer is told again. It no longer counts in the session's refunded total: the payment can be
		// refunded again up to what was paid.
		if rf.Status != nilda.RefundResolved {
			return nil, &apiError{http.StatusConflict, "CONFLICT",
				fmt.Sprintf("only a resolved refund can be reversed; this one is %s", rf.Status)}
		}
		if rf.ReversedAt != nil {
			return *rf, nil // the same news again
		}
		now := time.Now().UTC()
		rf.ReversedAt, rf.UpdatedAt = &now, now
		rf.FailureCode, rf.FailureMessage = r.FailureCode, r.FailureMessage
		p.recountRefunded(rf.Session)
		p.owe(owed{session: rf.Session, refund: rf.ID})
		p.resettleLocked(rf.Session) // undone: a duplicate's money is staying again (paymentsaved.go)
		return *rf, nil
	case "reject":
		var r nilda.PaymentRejection
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, invalid("the body is not a rejection: %v", err)
		}
		if err := r.Validate(); err != nil {
			return nil, invalid("%v", err)
		}
		if rf.Status != nilda.RefundRejected && nilda.RefundCanMove(rf.Status, nilda.RefundRejected) {
			rf.FailureCode, rf.FailureMessage = r.FailureCode, r.FailureMessage
			if r.ProviderRef != "" {
				rf.ProviderRef = r.ProviderRef
			}
		}
		to = nilda.RefundRejected
	default:
		return nil, notFound("no such report %q", verb)
	}
	if rf.Status == to {
		return *rf, nil
	}
	if !p.moveRefund(rf, to) {
		return nil, &apiError{http.StatusConflict, "CONFLICT",
			fmt.Sprintf("this refund is already %s; that report cannot change it", rf.Status)}
	}
	delete(p.refundDue, id)
	return *rf, nil
}

// ---- answers, in Core's envelope -------------------------------------------------------------------------

// apiError is one refusal, with the status and the code Core's error envelope carries.
type apiError struct {
	status  int
	code    string
	message string
}

// detailedError is an apiError with Core's structured detail beside the sentence (its error body's "details").
// Its own type, so the many positional apiError literals stay as they are.
type detailedError struct {
	*apiError
	details any
}

func (e *detailedError) Unwrap() error { return e.apiError }

func (e *apiError) Error() string { return e.message }

func invalid(format string, a ...any) error {
	return &apiError{http.StatusUnprocessableEntity, "VALIDATION", fmt.Sprintf(format, a...)}
}

func notFound(format string, a ...any) error {
	return &apiError{http.StatusNotFound, "NOT_FOUND", fmt.Sprintf(format, a...)}
}

func conflict(s *nilda.PaymentSession) error {
	return &apiError{http.StatusConflict, "CONFLICT",
		fmt.Sprintf("this payment is already %s; that report cannot change it", s.Status)}
}

func answer(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": v})
}

func writeError(w http.ResponseWriter, err error) {
	var details any
	if de, ok := err.(*detailedError); ok {
		err, details = de.apiError, de.details
	}
	ae, ok := err.(*apiError)
	if !ok {
		ae = &apiError{http.StatusInternalServerError, "INTERNAL", "internal error"}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(ae.status)
	body := map[string]any{"code": ae.code, "message": ae.message}
	if details != nil {
		body["details"] = details
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": body})
}

// newID is a random UUID, the shape Core's ids have: a plugin that stores one somewhere with a length limit
// meets the real length here.
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ---- webhooks and a gateway to test a consumer with -------------------------------------------------------

// Webhook delivers one POST to your plugin's HTTP handler the way Core's proxy delivers a path your manifest
// declares in webhook_paths: the body byte for byte — a processor's signature is over those exact bytes — the
// caller's headers as sent, and no X-Nilda-* header at all, since Core strips any a caller sends and adds no
// identity on a webhook path. path is the whole path your server sees, route prefix included
// ("/stripe/webhook").
func Webhook(h http.Handler, path string, body []byte, header http.Header) *http.Response {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	for k, vs := range header {
		if strings.HasPrefix(strings.ToLower(k), "x-nilda-") {
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result()
}

// StubGateway is a gateway whose answers a test sets, for testing a CONSUMER without writing one.
type StubGateway struct {
	// Methods is what it offers. Nil offers one: "card", in any currency, able to refund.
	Methods []nilda.PaymentMethod
	// Start answers every payment.start. The zero value sends the payer to https://pay.test/<session id>. Started records
	// the sessions it was asked to start, in order — what the gateway was told, the item lines included (v0.58.0).
	Start   nilda.PaymentStartResult
	Started []nilda.PaymentSession
	// CredentialStart answers a payment.start carrying a delegated credential (CredentialPayer). The zero value
	// says resolved: the processor took the money. Charged records the credentials it was handed, in order.
	CredentialStart nilda.PaymentStartResult
	Charged         []nilda.PaymentCredential
	// Refund answers every payment.refund. The zero value says pending.
	Refund nilda.PaymentRefundResult
	// SavedStart answers a charge of a kept method (SavedMethodPayer). The zero value says resolved. SavedCharged
	// records the tokens it was handed, Forgotten the ones it let go of, in order.
	SavedStart   nilda.PaymentStartResult
	SavedCharged []string
	Forgotten    []string
	// SavedSessions are the sessions those charges were for, in order — what the gateway was told of each, its
	// OffSession included (v0.58.0).
	SavedSessions []nilda.PaymentSession
	// CaptureResult answers every payment.capture (PaymentCapturer) — the zero value says the processor took what was
	// asked — unless CaptureErr is set: no answer, as a processor that could not be reached. VoidResult and VoidErr
	// likewise for payment.void (the zero value: released). Captured and Voided record what it was asked, in order.
	CaptureResult nilda.PaymentCaptureResult
	CaptureErr    error
	Captured      []nilda.PaymentCaptureRequest
	VoidResult    nilda.PaymentVoidResult
	VoidErr       error
	Voided        []nilda.PaymentVoidRequest
	// RepriceResult answers every payment.reprice (PaymentRepricer, v0.58.0 EXPERIMENTAL) — the zero value says the
	// processor's order now asks the new amount; one with a FailureMessage and Repriced false is the processor's refusal —
	// unless RepriceErr is set: no answer. Repriced records what it was asked, in order.
	RepriceResult nilda.PaymentRepriceResult
	RepriceErr    error
	Repriced      []nilda.PaymentRepriceRequest
}

// StartPaymentWithSaved answers with SavedStart and records the token.
func (g *StubGateway) StartPaymentWithSaved(_ context.Context, s nilda.PaymentSession, token string) (nilda.PaymentStartResult, error) {
	g.SavedCharged = append(g.SavedCharged, token)
	g.SavedSessions = append(g.SavedSessions, s)
	if g.SavedStart.Status == "" {
		return nilda.PaymentStartResult{Status: nilda.PaymentResolved, ProviderRef: "stub_" + s.ID}, nil
	}
	return g.SavedStart, nil
}

// ForgetSaved records the token it let go of.
func (g *StubGateway) ForgetSaved(_ context.Context, token string) error {
	g.Forgotten = append(g.Forgotten, token)
	return nil
}

// DescribePayments answers with Methods.
func (g *StubGateway) DescribePayments(context.Context) ([]nilda.PaymentMethod, error) {
	if g.Methods == nil {
		return []nilda.PaymentMethod{{Key: "card", Label: "Card", Refunds: true, Test: true}}, nil
	}
	return g.Methods, nil
}

// StartPaymentWithCredential answers with CredentialStart and records the credential.
func (g *StubGateway) StartPaymentWithCredential(_ context.Context, s nilda.PaymentSession, c nilda.PaymentCredential) (nilda.PaymentStartResult, error) {
	g.Charged = append(g.Charged, c)
	if g.CredentialStart.Status == "" {
		return nilda.PaymentStartResult{Status: nilda.PaymentResolved, ProviderRef: "stub_" + s.ID}, nil
	}
	return g.CredentialStart, nil
}

// StartPayment answers with Start.
func (g *StubGateway) StartPayment(_ context.Context, s nilda.PaymentSession) (nilda.PaymentStartResult, error) {
	g.Started = append(g.Started, s)
	if g.Start.Status == "" {
		return nilda.PaymentStartResult{Status: nilda.PaymentRedirected, RedirectURL: "https://pay.test/" + s.ID,
			ProviderRef: "stub_" + s.ID}, nil
	}
	return g.Start, nil
}

// RefundPayment answers with Refund.
func (g *StubGateway) RefundPayment(context.Context, nilda.PaymentRefund, nilda.PaymentSession) (nilda.PaymentRefundResult, error) {
	if g.Refund.Status == "" {
		return nilda.PaymentRefundResult{Status: nilda.RefundPending}, nil
	}
	return g.Refund, nil
}

// keptFailureReason is the reason Core keeps from a gateway's report: the reported one when it is one of the SDK's,
// beside declined; else none (Core's keptFailureReason, internal/payments/service.go).
func keptFailureReason(code, reason string) string {
	if code != nilda.PaymentFailDeclined {
		return ""
	}
	for _, r := range nilda.PaymentFailureReasons() {
		if r == reason {
			return reason
		}
	}
	return ""
}
