package nildatest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// The v0.10.4 additions to Core's side, in memory — disputes, refunds undone and made elsewhere, a gateway's own
// secrets, and the pull path — each as Core decides it (core's internal/payments), so a plugin tested here meets
// the same refusals on a real site.

// GetDispute returns a dispute as Core holds it now.
func (p *Payments) GetDispute(id string) (nilda.PaymentDispute, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.disputes[id]
	if !ok {
		return nilda.PaymentDispute{}, false
	}
	return *d, true
}

// Disputes returns every dispute, oldest first.
func (p *Payments) Disputes() []nilda.PaymentDispute {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]nilda.PaymentDispute, 0, len(p.disputes))
	for _, d := range p.disputes {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt) || (out[i].CreatedAt.Equal(out[j].CreatedAt) && out[i].ID < out[j].ID)
	})
	return out
}

// Secret returns a gateway's secret as Core keeps it (encrypted there).
func (p *Payments) Secret(gateway, name string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.secrets[gateway][name]
	return v, ok
}

// Sync runs Core's pull path for one session: payment.sync to its gateway, which looks the payment up at its
// processor and reports what it finds with the ordinary calls. A gateway that does not implement
// nilda.PaymentSyncer is never subscribed to the hook, and Sync answers ErrNotSubscribed, as Core's sweep skips it.
func (p *Payments) Sync(ctx context.Context, sessionID string) error {
	p.mu.Lock()
	s, ok := p.sessions[sessionID]
	var snapshot nilda.PaymentSession
	if ok {
		snapshot = *s
	}
	p.mu.Unlock()
	if !ok {
		return fmt.Errorf("nildatest: no payment session %q", sessionID)
	}
	g, ok := p.installedGateway(snapshot.Gateway)
	if !ok {
		return fmt.Errorf("gateway %q is not installed", snapshot.Gateway)
	}
	if snapshot.ChargedSaved != "" && snapshot.Status == nilda.PaymentPending && snapshot.ProviderRef == "" && !p.pressOver(snapshot) {
		return p.restartCharge(ctx, sessionID) // a charge nobody answered: asked again, as Core asks (paymentsaved.go)
	}
	payload, _ := json.Marshal(nilda.PaymentSyncRequest{Session: snapshot})
	gctx, cancel := context.WithTimeout(ctx, gatewayHookBudget)
	defer cancel()
	_, handled, err := nilda.DispatchPaymentGatewayHook(gctx, nil, g, nilda.HookPaymentSync, payload)
	if !handled {
		return ErrNotSubscribed
	}
	return err
}

// reportDispute is a gateway's snapshot of one dispute (Core's ReportDispute): one dispute per processor id, a
// verdict never taken back, a chargeback never an inquiry again, the money fields always the latest, and the
// consumer told of every change.
func (p *Payments) reportDispute(caller, sessionID string, body []byte) (nilda.PaymentDispute, error) {
	if err := p.may(caller, "payment_gateway"); err != nil {
		return nilda.PaymentDispute{}, err
	}
	var r nilda.PaymentDisputeReport
	if err := json.Unmarshal(body, &r); err != nil {
		return nilda.PaymentDispute{}, invalid("the body is not a dispute report: %v", err)
	}
	if err := r.Validate(); err != nil {
		return nilda.PaymentDispute{}, invalid("%v", err)
	}
	r.Currency = strings.ToUpper(strings.TrimSpace(r.Currency))
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[sessionID]
	if !ok || s.Gateway != caller {
		return nilda.PaymentDispute{}, notFound("no payment session %q", sessionID)
	}
	var cur *nilda.PaymentDispute
	count := 0
	for _, d := range p.disputes {
		if p.sessions[d.Session].Gateway == caller && d.ProviderRef == r.ProviderRef {
			cur = d
		}
		if d.Session == sessionID {
			count++
		}
	}
	now := time.Now().UTC()
	if cur == nil {
		if count >= nilda.MaxDisputesPerSession {
			return nilda.PaymentDispute{}, invalid("this payment already has %d disputes, the most Nilda keeps", count)
		}
		d := &nilda.PaymentDispute{ID: newID(), Session: sessionID, CreatedAt: now}
		applyDispute(d, r, now)
		p.disputes[d.ID] = d
		p.owe(owed{session: sessionID, dispute: d.ID})
		p.resettleLocked(sessionID) // a duplicate a dispute held back is settled again (paymentsaved.go)
		return *d, nil
	}
	if cur.Session != sessionID {
		return nilda.PaymentDispute{}, &apiError{http.StatusConflict, "CONFLICT",
			"this dispute was reported on another payment"}
	}
	if cur.Stage == nilda.DisputeChargeback && r.Stage == nilda.DisputeInquiry {
		return nilda.PaymentDispute{}, &apiError{http.StatusConflict, "CONFLICT", "a chargeback does not become an inquiry again"}
	}
	if r.Status != cur.Status && !nilda.DisputeCanMove(cur.Status, r.Status) {
		return nilda.PaymentDispute{}, &apiError{http.StatusConflict, "CONFLICT",
			fmt.Sprintf("this dispute is already %s; that report cannot change it", cur.Status)}
	}
	next := *cur
	applyDispute(&next, r, now)
	if sameDispute(next, *cur) {
		return *cur, nil // the same snapshot again: the processor's redelivery
	}
	if cur.SupersededBy != "" {
		return nilda.PaymentDispute{}, &apiError{http.StatusConflict, "CONFLICT",
			"this dispute was superseded by another that carries its money; report that one"}
	}
	// A dispute that carries others' money keeps carrying all of it while it still holds money, as Core holds it:
	// reported smaller than what it superseded, the report is taken — its verdict with it — at no less than what it
	// carries (0 is the whole payment, more than any part); in another currency it is refused. Won or closed, the money
	// came back, and it is taken as reported.
	if nilda.DisputeCarriesMoney(next.Stage, next.Status) {
		carried := p.supersededBy(cur.ID, "")
		if carried > 0 && !strings.EqualFold(next.Currency, cur.Currency) {
			return nilda.PaymentDispute{}, &apiError{http.StatusConflict, "CONFLICT", "this dispute carries the money of " +
				"disputes it superseded; it cannot be reported in another currency"}
		}
		if carried > 0 && next.AmountMinor != 0 && next.AmountMinor < carried {
			next.AmountMinor = carried
			if sameDispute(next, *cur) {
				return *cur, nil
			}
		}
	}
	*cur = next
	p.owe(owed{session: sessionID, dispute: cur.ID})
	p.resettleLocked(sessionID) // a chargeback won or closed: a duplicate's money is staying (paymentsaved.go)
	return *cur, nil
}

// supersedeDispute closes a gateway's own dispute because another of its disputes on the same payment carries its
// money (Core's SupersedeDispute, v0.85.0): closed, no funds held, SupersededBy set — even after a verdict of lost —
// and the consumer told. It refuses what would make money vanish, and answers a retry with the dispute as it is.
func (p *Payments) supersedeDispute(caller, id string, body []byte) (nilda.PaymentDispute, error) {
	if err := p.may(caller, "payment_gateway"); err != nil {
		return nilda.PaymentDispute{}, err
	}
	// Core's order: an id that is no id is 404 before anything in the body is weighed (internal/payments/disputes.go).
	if !uuidShape(id) {
		return nilda.PaymentDispute{}, notFound("no dispute %q", id)
	}
	var in struct {
		By string `json:"by"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nilda.PaymentDispute{}, invalid("the body is not a dispute to supersede by: %v", err)
	}
	if strings.TrimSpace(in.By) == "" {
		return nilda.PaymentDispute{}, invalid("superseding a dispute needs the dispute that carries its money (by)")
	}
	if !uuidShape(in.By) {
		return nilda.PaymentDispute{}, notFound("no dispute %q", in.By)
	}
	if in.By == id {
		return nilda.PaymentDispute{}, invalid("a dispute cannot supersede itself")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	mine := func(d *nilda.PaymentDispute) bool {
		return p.sessions[d.Session] != nil && p.sessions[d.Session].Gateway == caller
	}
	cur, ok := p.disputes[id]
	if !ok || !mine(cur) {
		return nilda.PaymentDispute{}, notFound("no dispute %q", id)
	}
	by, ok := p.disputes[in.By]
	if !ok || !mine(by) {
		return nilda.PaymentDispute{}, notFound("no dispute %q", in.By)
	}
	if err := supersedeRefusal(*cur, *by, p.supersededBy(by.ID, cur.ID)); err != nil {
		return nilda.PaymentDispute{}, err
	}
	if cur.SupersededBy == by.ID {
		return *cur, nil // superseded already, by the same one: a retry
	}
	now := time.Now().UTC()
	cur.Status, cur.FundsHeld, cur.Refundable, cur.SupersededBy, cur.UpdatedAt = nilda.DisputeClosed, false, false, by.ID, now
	if cur.ClosedAt == nil {
		cur.ClosedAt = &now
	}
	p.owe(owed{session: cur.Session, dispute: cur.ID})
	p.resettleLocked(cur.Session) // a lost chargeback closed: a duplicate's money may be staying (paymentsaved.go)
	return *cur, nil
}

// supersededBy is what the disputes by already supersedes add up to, leaving out except.
func (p *Payments) supersededBy(by, except string) int64 {
	var sum int64
	for _, d := range p.disputes {
		if d.SupersededBy == by && d.ID != except {
			sum += d.AmountMinor
		}
	}
	return sum
}

// supersedeRefusal is Core's list of what a supersede may not do (internal/payments/disputes.go), in Core's order;
// carried is what by already supersedes besides cur.
func supersedeRefusal(cur, by nilda.PaymentDispute, carried int64) error {
	conflict := func(why string) error { return &apiError{http.StatusConflict, "CONFLICT", why} }
	switch {
	case cur.Session != by.Session:
		return conflict("the dispute that carries its money is on another payment")
	case cur.SupersededBy == by.ID:
		return nil
	case cur.SupersededBy != "":
		return conflict("this dispute is already superseded by another")
	case by.SupersededBy != "":
		return conflict("the dispute that would carry its money is itself superseded")
	case cur.Stage != nilda.DisputeChargeback:
		return conflict("an inquiry took no money for another dispute to carry")
	case cur.Status == nilda.DisputeWon:
		return conflict("this dispute is won: it took no money for another dispute to carry")
	case !nilda.DisputeCarriesMoney(by.Stage, by.Status):
		return conflict("the dispute that would carry its money carries none: only a chargeback still open, or lost, does")
	case !strings.EqualFold(cur.Currency, by.Currency):
		return conflict("the dispute that would carry its money is in another currency")
	case cur.AmountMinor == 0:
		// A lost dispute with no amount counts as the whole payment (the refund room's rule): one with an amount would
		// count less, and one with none carries 0 in the sum, so it could later be reported with an amount.
		return conflict("this dispute has no amount, which counts as the whole payment: no other dispute can carry it")
	case cur.AmountMinor > by.AmountMinor || carried > by.AmountMinor-cur.AmountMinor:
		return conflict("the dispute that would carry its money carries less than it would then supersede")
	}
	return nil
}

// applyDispute writes a report onto a dispute, as Core does: closed_at when it first reaches a final status.
func applyDispute(d *nilda.PaymentDispute, r nilda.PaymentDisputeReport, now time.Time) {
	d.ProviderRef, d.Stage, d.Status, d.Reason = r.ProviderRef, r.Stage, r.Status, r.Reason
	d.AmountMinor, d.Currency, d.FundsHeld, d.Refundable, d.URL = r.AmountMinor, r.Currency, r.FundsHeld, r.Refundable, r.URL
	d.RespondBy, d.EvidenceSubmittedAt, d.OpenedAt = utc(r.RespondBy), utc(r.EvidenceSubmittedAt), utc(r.OpenedAt)
	if nilda.DisputeFinal(d.Status) && d.ClosedAt == nil {
		t := now
		d.ClosedAt = &t
	}
	d.UpdatedAt = now
}

func sameDispute(a, b nilda.PaymentDispute) bool {
	a.UpdatedAt, b.UpdatedAt = time.Time{}, time.Time{}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond) // Postgres keeps microseconds
	return &u
}

func (p *Payments) listDisputes(caller, sessionID string) ([]nilda.PaymentDispute, error) {
	if _, err := p.readSession(caller, sessionID); err != nil {
		return nil, err
	}
	out := []nilda.PaymentDispute{}
	for _, d := range p.Disputes() {
		if d.Session == sessionID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *Payments) readDispute(caller, id string) (nilda.PaymentDispute, error) {
	d, ok := p.GetDispute(id)
	if !ok {
		return nilda.PaymentDispute{}, notFound("no dispute %q", id)
	}
	if _, err := p.readSession(caller, d.Session); err != nil {
		return nilda.PaymentDispute{}, notFound("no dispute %q", id)
	}
	return d, nil
}

// externalRefund records a refund made at the processor outside Nilda (Core's ReportExternalRefund): resolved at
// once, External, added to the session's refunded total, the consumer told. The same processor refund twice is
// one refund. A refund of money no payment holds — on a payment Nilda refused, or past what was paid — is KEPT for
// the owner instead and answered in the refund's shape with FailureCode nilda.FailureUnmatched: nothing of the
// order changes and the consumer is not told. One past the cap only because a refund Nilda asked for is still
// waiting for its gateway is a 503, never final: the gateway reports it again shortly.
func (p *Payments) externalRefund(caller, sessionID string, body []byte) (nilda.PaymentRefund, error) {
	if err := p.may(caller, "payment_gateway"); err != nil {
		return nilda.PaymentRefund{}, err
	}
	var r nilda.PaymentExternalRefund
	if err := json.Unmarshal(body, &r); err != nil {
		return nilda.PaymentRefund{}, invalid("the body is not an external refund: %v", err)
	}
	if err := r.Validate(); err != nil {
		return nilda.PaymentRefund{}, invalid("%v", err)
	}
	currency := strings.ToUpper(strings.TrimSpace(r.Currency))
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sessions[sessionID]
	if !ok || s.Gateway != caller {
		return nilda.PaymentRefund{}, notFound("no payment session %q", sessionID)
	}
	for _, rf := range p.refunds {
		if rf.Session == sessionID && rf.External && rf.ProviderRef == r.ProviderRef {
			return *rf, nil
		}
	}
	for _, u := range p.unmatched {
		if u.Session == sessionID && u.ProviderRef == r.ProviderRef {
			return *u, nil // already kept: the same answer again
		}
	}
	now := time.Now().UTC()
	keep := func() (nilda.PaymentRefund, error) {
		u := &nilda.PaymentRefund{ID: newID(), Session: sessionID, AmountMinor: r.AmountMinor, Currency: currency,
			Status: nilda.RefundResolved, ProviderRef: r.ProviderRef, External: true, FailureCode: nilda.FailureUnmatched,
			FailureMessage: "kept as money no payment holds: not booked against the order; the owner settles it",
			CreatedAt:      now, UpdatedAt: now}
		p.unmatched[u.ID] = u
		return *u, nil
	}
	// A refund on a payment Nilda refused gives back money the processor took after the refusal: no payment holds it.
	if s.Status == nilda.PaymentRejected {
		return keep()
	}
	if s.Status != nilda.PaymentResolved {
		return nilda.PaymentRefund{}, &apiError{http.StatusConflict, "CONFLICT",
			fmt.Sprintf("only a resolved payment has refunds; this one is %s", s.Status)}
	}
	if currency != s.Currency {
		return nilda.PaymentRefund{}, invalid("the refund is in %s, the payment in %s", currency, s.Currency)
	}
	committed := p.committedRefunds(sessionID)
	if committed > s.AmountMinor || r.AmountMinor > s.AmountMinor-committed {
		var asking int64
		for _, rf := range p.refunds {
			if rf.Session == sessionID && rf.Status == nilda.RefundRequested && rf.ReversedAt == nil {
				asking += rf.AmountMinor
			}
		}
		if rest := committed - asking; rest <= s.AmountMinor && r.AmountMinor <= s.AmountMinor-rest {
			return nilda.PaymentRefund{}, &apiError{http.StatusServiceUnavailable, "UNAVAILABLE",
				"refunds Nilda asked for on this payment are still waiting for their gateway's answer, and with them " +
					"this refund would give back more than was paid; report it again shortly"}
		}
		// More given back than the payment holds: money the processor had beside it.
		return keep()
	}
	rf := &nilda.PaymentRefund{ID: newID(), Session: sessionID, AmountMinor: r.AmountMinor, Currency: currency,
		Status: nilda.RefundResolved, Reason: runes(r.Reason, maxPaymentText), ProviderRef: r.ProviderRef,
		External: true, CreatedAt: now, UpdatedAt: now}
	p.refunds[rf.ID] = rf
	p.recountRefunded(sessionID)
	p.owe(owed{session: sessionID, refund: rf.ID})
	return *rf, nil
}

// secret keeps and reads a gateway's own secrets (Core's /payments/secrets/{name}).
func (p *Payments) secret(caller, method, name string, body []byte) (any, error) {
	if err := p.may(caller, "payment_gateway"); err != nil {
		return nil, err
	}
	if !validSecretName(name) {
		return nil, invalid("a secret's name is 1–64 lowercase letters, digits or underscores")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if method == http.MethodGet {
		v, ok := p.secrets[caller][name]
		if !ok {
			return nil, notFound("no secret %q", name)
		}
		return map[string]string{"value": v}, nil
	}
	var in struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.Value == "" || len(in.Value) > 4096 {
		return nil, invalid("a secret's value is 1–4096 bytes")
	}
	if p.secrets[caller] == nil {
		p.secrets[caller] = map[string]string{}
	}
	p.secrets[caller][name] = in.Value
	return map[string]string{}, nil
}

func validSecretName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
