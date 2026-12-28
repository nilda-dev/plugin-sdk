package nilda

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rememberedField() AttributeField {
	return AttributeField{Key: "referral_code", Target: AttributeOrder, Type: AttributeText, Label: map[string]string{"en": "Referral code"},
		Shown: []string{AttributeShownCheckout}, MinLength: 4, MaxLength: 20, Remembered: true}
}

// browser answers a request that carries the cookies a response set.
func browser(w *httptest.ResponseRecorder) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/shop/checkout", nil)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge >= 0 {
			r.AddCookie(c)
		}
	}
	return r
}

func TestARememberedFieldComesBackAsTyped(t *testing.T) {
	f := rememberedField()
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"ABCDEFGH2", "کد معرف", `a "b"; c=d`} {
		w := httptest.NewRecorder()
		if err := RememberAttribute(w, "loyalty", f, v, 30*24*time.Hour); err != nil {
			t.Fatal(err)
		}
		c := w.Result().Cookies()[0]
		if c.Name != "attr_loyalty.referral_code" || c.Path != "/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 30*24*3600 {
			t.Fatalf("%+v", c)
		}
		if got, ok := RememberedAttribute(browser(w), "loyalty", f); !ok || got != v {
			t.Errorf("%q came back as %q (%v)", v, got, ok)
		}
		if got, ok := RememberedAttribute(browser(w), "wishlist", f); ok {
			t.Errorf("another plugin's field was filled from loyalty's cookie: %q", got)
		}
	}
	w := httptest.NewRecorder()
	ForgetAttribute(w, "loyalty", f.Key)
	if c := w.Result().Cookies()[0]; c.MaxAge >= 0 || c.Path != "/" || c.Name != AttributeCookieName("loyalty", f.Key) {
		t.Errorf("the cookie is not taken back: %+v", c)
	}
}

// What a browser holds is the visitor's to write: only what the field would take, typed, comes out.
func TestARememberedValueIsHeldLikeATypedOne(t *testing.T) {
	f := rememberedField()
	for _, raw := range []string{"", "abc", strings.Repeat("a", 21), "%zz", "line%0Abreak", "%00%00%00%00", "%ff%fe%fd%fc"} {
		r := httptest.NewRequest(http.MethodGet, "/shop/checkout", nil)
		r.Header.Set("Cookie", AttributeCookieName("loyalty", f.Key)+"="+raw)
		if v, ok := RememberedAttribute(r, "loyalty", f); ok {
			t.Errorf("%q was taken as %q", raw, v)
		}
	}
	plain := f
	plain.Remembered = false
	r := httptest.NewRequest(http.MethodGet, "/shop/checkout", nil)
	r.Header.Set("Cookie", AttributeCookieName("loyalty", f.Key)+"=ABCDEFGH2")
	if _, ok := RememberedAttribute(r, "loyalty", plain); ok {
		t.Error("a field that is not a remembered one was filled from a cookie")
	}
	if _, ok := RememberedAttribute(r, "loyalty", f); !ok {
		t.Error("the fixture is wrong: a good value was refused")
	}
	w := httptest.NewRecorder()
	for name, err := range map[string]error{"not remembered": RememberAttribute(w, "loyalty", plain, "ABCDEFGH2", time.Hour), "too short": RememberAttribute(w, "loyalty", f, "abc", time.Hour),
		"nothing": RememberAttribute(w, "loyalty", f, "", time.Hour), "too long kept": RememberAttribute(w, "loyalty", f, "ABCDEFGH2", MaxAttributeRemembered+time.Second),
		"not kept": RememberAttribute(w, "loyalty", f, "ABCDEFGH2", 0), "no cookie's name": RememberAttribute(w, "a b;c", f, "ABCDEFGH2", time.Hour)} {
		if err == nil {
			t.Errorf("%s: a cookie was set", name)
		}
	}
	if len(w.Result().Cookies()) != 0 {
		t.Error("a refused value left a cookie")
	}
}

// Only a line of text on the order, asked at checkout: there the buyer sees what is filled in before the order is placed.
func TestOnlyACheckoutTextIsRemembered(t *testing.T) {
	for name, change := range map[string]func(*AttributeField){
		"a customer's":        func(f *AttributeField) { f.Target = AttributeCustomer },
		"a line's":            func(f *AttributeField) { f.Target = AttributeLine },
		"a tick":              func(f *AttributeField) { f.Type, f.MinLength, f.MaxLength = AttributeBoolean, 0, 0 },
		"an email":            func(f *AttributeField) { f.Type = AttributeEmail },
		"one nobody is asked": func(f *AttributeField) { f.Shown = []string{AttributeShownOrder} },
	} {
		f := rememberedField()
		change(&f)
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "remembered") {
			t.Errorf("%s field: %v", name, err)
		}
	}
}
