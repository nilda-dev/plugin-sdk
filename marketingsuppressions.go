package nilda

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// THE SITE'S EMAIL SUPPRESSION LIST, FOR A PLUGIN THAT KEEPS MARKETING CONSENT IN STEP WITH IT (`marketing_suppressions`,
// from v0.90.0; SHOP_MARKETING.md §5). EXPERIMENTAL.
//
// Core keeps one suppression list for the whole site: an address that used the unsubscribe link of any marketing mail,
// whose mailbox bounced hard, or that reported a mail as spam gets no marketing mail from Core again (a bounce or a
// complaint stops every mail but a password reset's kind). The site owner decided on 2026-12-17 that an unsubscribe
// ANYWHERE withdraws marketing consent EVERYWHERE, so the plugins that keep consent must follow this list, and add to it:
//
//   - MarketingSuppressions reads the list after a cursor, oldest change first: each address, its reason, where it came
//     from and when. The shop reads it to withdraw the consent of an address that unsubscribed by Core's link; a
//     marketing plugin reads it to stop its provider mailing an address that bounced, complained or unsubscribed.
//   - SuppressMarketing adds an address: a withdrawal the plugin recorded (the shop's own doors, a provider's
//     unsubscribe or complaint) stops Core's marketing lane too. A reason only ever gets stronger.
//   - LiftMarketingSuppression lifts an UNSUBSCRIBE — never a bounce or a complaint — when the person consented again
//     strictly AFTER it, by their own act the plugin recorded (the later act wins, and a tie stays a withdrawal). Core
//     keeps who lifted it in its audit log. An administrator still cannot lift a person's own unsubscribe.
//
// Core tells a change with the event EventEmailSuppressed — its reason and source, NEVER the address: read the list
// after your cursor to learn which. A hard bounce is deliverability, not a consent withdrawal: the shop does not
// withdraw a consent for it, while a plugin stops mailing the address.

// The reasons an address is on the list (Core's own words).
const (
	SuppressionUnsubscribe = "unsubscribe"
	SuppressionHardBounce  = "hard_bounce"
	SuppressionComplaint   = "complaint"
)

// SuppressionReasons is every reason Core lists.
func SuppressionReasons() []string {
	return []string{SuppressionComplaint, SuppressionHardBounce, SuppressionUnsubscribe}
}

// The sources Core names (MarketingSuppression.Source): its own unsubscribe link, the mail provider's bounce or
// complaint report, a withdrawal Core does not say more about (a privacy erasure is shown so, never as what it was), and
// a plugin's SuppressMarketing — "plugin:<your key>" for your own, "plugin" for another plugin's, whose key is not
// yours to learn.
const (
	SuppressedByLink         = "link"
	SuppressedByProvider     = "provider"
	SuppressedByWithdrawal   = "withdrawn"
	SuppressedByPlugin       = "plugin"
	SuppressedByPluginPrefix = "plugin:"
)

// The bounds of a read.
const (
	MaxSuppressionsRead     = 500
	DefaultSuppressionsRead = 100
)

// MaxLiftsPerDay is how many unsubscribes one plugin may lift in any 24 hours; past it LiftMarketingSuppression is
// refused with HTTP 429 and the code SuppressionLiftLimitCode. Lift again later: the refusal lifted nothing.
const MaxLiftsPerDay = 100

// SuppressionLiftLimitCode is the error code of a lift refused at MaxLiftsPerDay.
const SuppressionLiftLimitCode = "lift_limit"

// MarketingSuppression is one address on the list, as it is since its latest change.
type MarketingSuppression struct {
	Email  string `json:"email"`
	Reason string `json:"reason"`
	Source string `json:"source"`
	// At is when it was put on the list or its reason last changed.
	At time.Time `json:"at"`
	// Cursor is this change's place in the list: read after it to get only what changed since.
	Cursor string `json:"cursor"`
	// Lifted says the person's own unsubscribe was lifted by their later consent, recorded by a plugin through
	// LiftMarketingSuppression: the address is no longer kept from the site's marketing lane. The entry stays on the list
	// as a change of its own (the list keeps each address's latest state, so a reader behind it reads only the lift);
	// a plugin keeps mailing the address only if its OWN consent says so. Only an unsubscribe is ever lifted. The next withdrawal un-lifts it, as a new change.
	Lifted bool `json:"lifted,omitempty"`
}

// MarketingSuppressionsPage is a page of the list, oldest change first. Next is the cursor to read after; More says
// another page follows now. More false says nothing further is settled yet, not that the list ends: Core never hands
// out a change while one before it is still committing, so a page may stop short. Keep Next and read again later.
// A Core that can only read (a standby) refuses the read with HTTP 503 rather than answer wrongly.
type MarketingSuppressionsPage struct {
	Suppressions []MarketingSuppression `json:"suppressions"`
	Next         string                 `json:"next"`
	More         bool                   `json:"more"`
}

// Validate refuses a page that is not one the list can be.
func (p MarketingSuppressionsPage) Validate() error {
	if len(p.Suppressions) > MaxSuppressionsRead {
		return fmt.Errorf("nilda: a suppression page carries at most %d entries", MaxSuppressionsRead)
	}
	var last int64
	for _, s := range p.Suppressions {
		if err := marketingEmail(s.Email); err != nil {
			return err
		}
		if !slices.Contains(SuppressionReasons(), s.Reason) {
			return fmt.Errorf("nilda: a suppression's reason is %v, not %q", SuppressionReasons(), s.Reason)
		}
		if s.Lifted && s.Reason != SuppressionUnsubscribe {
			return errors.New("nilda: only an unsubscribe is ever lifted")
		}
		n, err := strconv.ParseInt(s.Cursor, 10, 64)
		if err != nil || n <= last || s.At.IsZero() {
			return errors.New("nilda: a suppression page is oldest change first, each with its cursor and moment")
		}
		last = n
	}
	return nil
}

// MarketingSuppressions reads the list after a cursor ("" for the start), at most limit entries (0 for
// DefaultSuppressionsRead). Requires `marketing_suppressions`; a refusal is an *APIError (403 without it).
func (c *Core) MarketingSuppressions(ctx context.Context, after string, limit int) (MarketingSuppressionsPage, error) {
	if limit < 0 || limit > MaxSuppressionsRead {
		return MarketingSuppressionsPage{}, fmt.Errorf("nilda: a suppression page is 1 to %d entries (0 for %d)", MaxSuppressionsRead,
			DefaultSuppressionsRead)
	}
	if after != "" {
		if n, err := strconv.ParseInt(after, 10, 64); err != nil || n < 0 {
			return MarketingSuppressionsPage{}, errors.New("nilda: a suppression cursor is the one Core answered")
		}
	}
	q := url.Values{}
	if after != "" {
		q.Set("after", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/plugin-suppressions"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var env struct {
		Data MarketingSuppressionsPage `json:"data"`
	}
	if err := c.API().JSON(ctx, http.MethodGet, path, nil, &env); err != nil {
		return MarketingSuppressionsPage{}, err
	}
	page := env.Data
	if page.Suppressions == nil {
		page.Suppressions = []MarketingSuppression{}
	}
	return page, page.Validate()
}

// SuppressResult is what SuppressMarketing changed: Suppressed is true when the withdrawal was written as a change of the
// list (every withdrawal is, unless a bounce or a complaint is already there, which stays — Suppressed false), and
// Reason is the reason on the list now.
type SuppressResult struct {
	Suppressed bool   `json:"suppressed"`
	Reason     string `json:"reason"`
}

// SuppressMarketing puts an address on the list for a withdrawal the plugin recorded: SuppressionUnsubscribe, or
// SuppressionComplaint for a spam report at a provider. A plugin's report only ever stops MARKETING mail: Core keeps a
// plugin's complaint as an unsubscribe (Reason in the answer says what it keeps), so no plugin can stop an address's
// password resets or receipts. at is when the person withdrew (zero for now); Core stamps its own moment and keeps the
// plugin as the source. Every call is a withdrawal of its own: it takes a new place in the list and un-lifts a lift.
func (c *Core) SuppressMarketing(ctx context.Context, email, reason string, at time.Time) (SuppressResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if err := marketingEmail(email); err != nil {
		return SuppressResult{}, err
	}
	if reason != SuppressionUnsubscribe && reason != SuppressionComplaint {
		return SuppressResult{}, fmt.Errorf("nilda: a plugin suppresses for %s or %s; a bounce is the mail provider's to report",
			SuppressionUnsubscribe, SuppressionComplaint)
	}
	body := map[string]string{"email": email, "reason": reason}
	if !at.IsZero() {
		body["at"] = at.UTC().Format(time.RFC3339Nano)
	}
	var env struct {
		Data SuppressResult `json:"data"`
	}
	if err := c.API().JSON(ctx, http.MethodPost, "/plugin-suppressions", body, &env); err != nil {
		return SuppressResult{}, err
	}
	return env.Data, nil
}

// LiftResult is what LiftMarketingSuppression did. Lifted true: the address's unsubscribe is lifted — by this call, or
// already (a retry whose answer was lost, or another plugin's lift: no new change then). Lifted false with a Reason is
// an address that stays on the list — a bounce or a complaint, or an unsubscribe not older than the consent; with no
// Reason, an address not on the list.
type LiftResult struct {
	Lifted bool   `json:"lifted"`
	Reason string `json:"reason,omitempty"`
}

// LiftMarketingSuppression lifts an address's UNSUBSCRIBE because the person consented again at consentedAt, by their
// own act (a box they ticked and confirmed, their own account page) — never for a consent somebody else recorded for
// them. Core lifts it only when the latest withdrawal is strictly older than the consent, never a bounce or a complaint,
// and never for a consent later than Core's own clock (a 422). It keeps the entry, marks it lifted, tells every plugin
// (email.suppressed with lifted) and keeps who lifted it in its audit log; a plugin lifts at most 100 a day (a 429,
// code lift_limit).
func (c *Core) LiftMarketingSuppression(ctx context.Context, email string, consentedAt time.Time) (LiftResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if err := marketingEmail(email); err != nil {
		return LiftResult{}, err
	}
	if consentedAt.IsZero() || consentedAt.After(time.Now()) {
		return LiftResult{}, errors.New("nilda: a lift names when the person consented again, which is not in the future")
	}
	body := map[string]string{"email": email, "consented_at": consentedAt.UTC().Format(time.RFC3339Nano)}
	var env struct {
		Data LiftResult `json:"data"`
	}
	if err := c.API().JSON(ctx, http.MethodPost, "/plugin-suppressions/lift", body, &env); err != nil {
		return LiftResult{}, err
	}
	return env.Data, nil
}
