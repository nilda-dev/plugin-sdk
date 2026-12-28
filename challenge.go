package nilda

import (
	"fmt"
	"slices"
	"strings"
)

// The bot checks ("CAPTCHAs") a shop may ask its storefront to show (CommerceEndpoints.Challenge, v0.98.0, EXPERIMENTAL).
// A shop names one of these, never an address: Core holds each one's fixed origins and script, so a plugin cannot open the
// site's page security policy to a host of its choosing. Each is the merchant's own account, with their own site key.
const (
	ChallengeTurnstile       = "turnstile"        // Cloudflare Turnstile
	ChallengeHCaptcha        = "hcaptcha"         // hCaptcha
	ChallengeFriendlyCaptcha = "friendly_captcha" // Friendly Captcha
)

// Challenges is every bot check there is.
func Challenges() []string {
	return []string{ChallengeFriendlyCaptcha, ChallengeHCaptcha, ChallengeTurnstile}
}

// validChallenge refuses a name that is not one of Challenges; "" is no challenge.
func validChallenge(name string) error {
	if name != "" && !slices.Contains(Challenges(), name) {
		return fmt.Errorf("%q is not a challenge; they are %s", name, strings.Join(Challenges(), ", "))
	}
	return nil
}
