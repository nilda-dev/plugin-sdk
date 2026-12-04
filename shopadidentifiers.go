package nilda

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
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
type AdIdentifiersAnswer struct {
	Found       bool   `json:"found"`
	Allowed     bool   `json:"allowed"`
	HashedEmail string `json:"hashed_email,omitempty"`
}

// Validate refuses an answer that would carry anything but a hash, or a hash without consent.
func (a AdIdentifiersAnswer) Validate() error {
	switch {
	case a.Allowed && !a.Found:
		return errors.New("nilda: an order that was not found allows nothing")
	case a.Allowed != (a.HashedEmail != ""):
		return errors.New("nilda: a hashed email rides an allowed answer, and every allowed answer carries one")
	}
	if a.HashedEmail != "" {
		if len(a.HashedEmail) != 64 || strings.Trim(a.HashedEmail, "0123456789abcdef") != "" {
			return errors.New("nilda: a hashed email is 64 lower-case hex characters, never the address")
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
