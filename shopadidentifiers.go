package nilda

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// THE BUYER'S HASHED EMAIL FOR AN AD NETWORK, ONLY WITH THEIR CONSENT, ENFORCED BY THE SHOP (door D1, shop.events/v1's
// ad_identifiers.get; SHOP_EVENTS.md §6). EXPERIMENTAL.
//
// An ad network matches a conversion to a person by their hashed email (Google Ads' enhanced conversions, Meta's
// Conversions API). The shop gives the address itself only to a plugin that delivers a line of the order
// (shop.orders/v1); an ad plugin delivers nothing. So the shop hashes it, by the network's own rule, and answers the
// hash for ONE order and only when that order's consent snapshot — copied when it was placed — says the visitor allowed
// their data to be sent for advertising (ad_user_data granted). The rule is the shop's to apply, not the plugin's to
// promise: a "no" carries nothing, and no plugin ever holds the address.

// ShopAdIdentifiersGet is shop.events/v1's method for the hashed email.
const ShopAdIdentifiersGet = "ad_identifiers.get"

// The hashing rules a network asks for.
const (
	// AdEmailSHA256 is trimmed, lower case, SHA-256, lower-case hex — Meta's, TikTok's and most networks' rule.
	AdEmailSHA256 = "sha256"
	// AdEmailGoogle is AdEmailSHA256 after Google's own step: a gmail.com or googlemail.com name loses its dots and its
	// +tag (Google Ads API, enhanced conversions for web, "Normalize and hash user-provided data").
	AdEmailGoogle = "google"
)

// AdEmailSchemes is every hashing rule.
func AdEmailSchemes() []string { return []string{AdEmailSHA256, AdEmailGoogle} }

// HashEmailForAds is an email hashed by a network's rule. The shop answers ad_identifiers.get with it; a plugin needs it
// only to test against.
func HashEmailForAds(email, scheme string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(email))
	name, domain, ok := strings.Cut(e, "@")
	if !ok || name == "" || domain == "" {
		return "", errors.New("nilda: that is not an email address")
	}
	switch scheme {
	case AdEmailSHA256:
	case AdEmailGoogle:
		if domain == "gmail.com" || domain == "googlemail.com" {
			name, _, _ = strings.Cut(name, "+")
			e = strings.ReplaceAll(name, ".", "") + "@" + domain
		}
	default:
		return "", fmt.Errorf("nilda: %q is not a hashing rule (%v)", scheme, AdEmailSchemes())
	}
	sum := sha256.Sum256([]byte(e))
	return hex.EncodeToString(sum[:]), nil
}

// AdIdentifiersRequest asks for one order's identifiers, hashed by a network's rule.
type AdIdentifiersRequest struct {
	OrderID string `json:"order_id"`
	Scheme  string `json:"scheme"`
}

// Validate refuses a request with no order or an unknown rule.
func (r AdIdentifiersRequest) Validate() error {
	if strings.TrimSpace(r.OrderID) == "" || len(r.OrderID) > 64 {
		return errors.New("nilda: ad identifiers are asked for one order, by its id")
	}
	for _, s := range AdEmailSchemes() {
		if r.Scheme == s {
			return nil
		}
	}
	return fmt.Errorf("nilda: %q is not a hashing rule (%v)", r.Scheme, AdEmailSchemes())
}

// AdIdentifiersAnswer is the shop's answer: Found says the order exists; Allowed that its consent snapshot says
// ad_user_data granted and it has an email, and only then HashedEmail.
//
// THE BROWSER THE ORDER WAS PLACED FROM (from v0.90.0; SHOP_EVENTS.md §7). A network's server-side API matches a
// website conversion by the browser it came from as well as by the hashed email: Meta's Conversions API REQUIRES
// client_user_agent and event_source_url for a website event, TikTok's Events API page.url; both take the client's IP
// address and their own first-party cookies. The shop captures them from the request that placed the order, in
// checkout's own transaction, ONLY when Core told it the visitor granted ad_user_data — nothing is captured otherwise —
// and the network's cookies and click ids only when ad_storage was granted too (reading a stored identifier is
// storage, ePrivacy Art. 5(3)). It keeps them at most AdBrowserKept, and answers them only on an Allowed answer. None is
// hashed: the networks ask for them as they are. Each is empty when the shop did not capture it.
type AdIdentifiersAnswer struct {
	Found       bool   `json:"found"`
	Allowed     bool   `json:"allowed"`
	HashedEmail string `json:"hashed_email,omitempty"`
	// HashExpired says the order's consent allows it but the hash's window has passed (an enhancement is due within a
	// day or two of the conversion; the shop answers the hash 48 hours): Allowed stays true, so "too late for the hash"
	// is never read as "the visitor said no", and the browser fields ride it while the shop still keeps them
	// (AdBrowserKept). From v0.90.0.
	HashExpired bool `json:"hash_expired,omitempty"`

	// ClientUserAgent is the browser's User-Agent header as it reached the shop.
	ClientUserAgent string `json:"client_user_agent,omitempty"`
	// ClientIPAddress is the visitor's address as Core settled it (never a client's own X-Forwarded-For), IPv4 or IPv6.
	ClientIPAddress string `json:"client_ip_address,omitempty"`
	// EventSourceURL is the absolute address of the page the order was placed on, without its query or fragment.
	EventSourceURL string `json:"event_source_url,omitempty"`
	// The networks' own first-party cookies and click ids, read from the request, only with ad_storage granted too:
	// Meta's _fbp and _fbc, TikTok's _ttp and ttclid, Pinterest's _epik.
	FBP    string `json:"fbp,omitempty"`
	FBC    string `json:"fbc,omitempty"`
	TTP    string `json:"ttp,omitempty"`
	TTClid string `json:"ttclid,omitempty"`
	Epik   string `json:"epik,omitempty"`
}

// The bounds of the browser fields.
const (
	// AdBrowserKept is the longest the shop keeps an order's browser fields: Meta refuses a website event older than
	// seven days, so nothing is kept for longer than any network accepts it.
	AdBrowserKept         = 7 * 24 * time.Hour
	MaxAdUserAgent        = 512
	MaxAdEventSourceURL   = 2048
	MaxAdBrowserCookieLen = 512
)

// browser reports whether the answer carries any browser field.
func (a AdIdentifiersAnswer) browser() bool {
	return a.ClientUserAgent != "" || a.ClientIPAddress != "" || a.EventSourceURL != "" || a.FBP != "" || a.FBC != "" ||
		a.TTP != "" || a.TTClid != "" || a.Epik != ""
}

// Validate refuses an answer that would carry anything but a hash and the browser's own fields, or anything without
// consent.
func (a AdIdentifiersAnswer) Validate() error {
	switch {
	case a.Allowed && !a.Found:
		return errors.New("nilda: an order that was not found allows nothing")
	case !a.Allowed && (a.HashedEmail != "" || a.HashExpired):
		return errors.New("nilda: a hashed email, or its expiry, rides an allowed answer only")
	case a.Allowed && (a.HashedEmail == "") != a.HashExpired:
		return errors.New("nilda: an allowed answer carries the hashed email, or says its window passed — exactly one")
	case !a.Allowed && a.browser():
		return errors.New("nilda: the browser an order came from rides an allowed answer only")
	}
	if a.HashedEmail != "" {
		if len(a.HashedEmail) != 64 || strings.Trim(a.HashedEmail, "0123456789abcdef") != "" {
			return errors.New("nilda: a hashed email is 64 lower-case hex characters, never the address")
		}
	}
	return ValidateAdBrowser(a.ClientUserAgent, a.ClientIPAddress, a.EventSourceURL, a.FBP, a.FBC, a.TTP, a.TTClid, a.Epik)
}

// ValidateAdBrowser holds the browser fields to their shapes: a User-Agent is one plain line, an IP address parses, the
// page is an absolute http(s) address with no query, fragment or credentials, and a cookie is one token. The shop
// checks what it captures with it before keeping it.
func ValidateAdBrowser(userAgent, ip, pageURL string, cookies ...string) error {
	if len(userAgent) > MaxAdUserAgent || !utf8.ValidString(userAgent) || !plainLine(userAgent) {
		return fmt.Errorf("nilda: a client user agent is one plain line of at most %d bytes", MaxAdUserAgent)
	}
	if ip != "" {
		addr, err := netip.ParseAddr(ip)
		if err != nil || addr.Zone() != "" || addr.String() != ip {
			return errors.New("nilda: a client IP address is one IPv4 or IPv6 address in its canonical form")
		}
	}
	if pageURL != "" {
		u, err := url.Parse(pageURL)
		if err != nil || len(pageURL) > MaxAdEventSourceURL || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
			u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(pageURL, " \t\r\n#?") {
			return errors.New("nilda: an event source URL is the page's absolute http(s) address, without query, fragment or credentials")
		}
	}
	for _, c := range cookies {
		if len(c) > MaxAdBrowserCookieLen || strings.Trim(c, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-~") != "" {
			return fmt.Errorf("nilda: a network's cookie or click id is one token of letters, digits and . _ - ~, at most %d bytes",
				MaxAdBrowserCookieLen)
		}
	}
	return nil
}

// AdIdentifiersProvider is the shop's half: it answers from the order's own consent snapshot. Serve finds it beside the
// events read.
type AdIdentifiersProvider interface {
	AdIdentifiers(ctx context.Context, req AdIdentifiersRequest) (AdIdentifiersAnswer, error)
}

// AdIdentifiersMethods answers ad_identifiers.get, checking the request before the shop sees it and the answer before
// it leaves.
func AdIdentifiersMethods(p AdIdentifiersProvider) []ServiceMethod {
	return []ServiceMethod{
		Serves(ContractShopEvents, ShopAdIdentifiersGet, func(ctx context.Context, req AdIdentifiersRequest) (AdIdentifiersAnswer, error) {
			if err := req.Validate(); err != nil {
				return AdIdentifiersAnswer{}, err
			}
			return checked(p.AdIdentifiers(ctx, req))
		}),
	}
}

// AdIdentifiers asks the shop for one order's hashed email by a network's rule. One shop answers, so none answering is
// an error; Allowed false is the shop's answer, never an error.
func (s *Services) AdIdentifiers(ctx context.Context, req AdIdentifiersRequest) (AdIdentifiersAnswer, error) {
	if err := req.Validate(); err != nil {
		return AdIdentifiersAnswer{}, err
	}
	res, err := s.Call(ctx, ContractShopEvents, ShopAdIdentifiersGet, req, ServiceCallOptions{})
	if err != nil {
		return AdIdentifiersAnswer{}, err
	}
	if len(res.Answers) == 0 {
		return AdIdentifiersAnswer{}, fmt.Errorf("nilda: no shop answered %s %s", ContractShopEvents, ShopAdIdentifiersGet)
	}
	var a AdIdentifiersAnswer
	if err := res.Answers[0].Decode(&a); err != nil {
		return AdIdentifiersAnswer{}, err
	}
	return a, a.Validate()
}
