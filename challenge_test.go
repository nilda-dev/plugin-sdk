package nilda

import "testing"

func TestAChallengeIsOneOfTheNamed(t *testing.T) {
	for _, ok := range append(Challenges(), "") {
		if err := validChallenge(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"recaptcha", "https://evil.example", "Turnstile"} {
		if validChallenge(bad) == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}
