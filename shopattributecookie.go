package nilda

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"
)

// A FIELD FILLED IN FROM WHAT ITS OWN PLUGIN REMEMBERED IN THE BUYER'S BROWSER (AttributeField.Remembered; ATTRIBUTES.md
// §3a). EXPERIMENTAL.
//
// An affiliate's link opens a page of the plugin's; the code it carries is wanted days later, at the shop's checkout, where
// no plugin is called with the buyer's browser. So the plugin keeps the value in a cookie made here, and the shop, drawing
// the checkout, fills the field from it. The buyer SEES it in the field, may change or clear it, and what the form posts is
// the value: nothing reaches the order that was not on the buyer's screen.
//
//   - The cookie's name is made from the plugin's key and the field's, never declared, so the shop can only ever read the
//     cookie of the field's own plugin.
//   - The value is the visitor's to change, as anything in a browser is. RememberedAttribute answers only what CheckValue
//     would take had it been typed, and the shop checks it again when the order is placed.
//   - Keeping it is storage on the visitor's device (Directive 2002/58/EC Art. 5(3)): the PLUGIN asks the visitor first and
//     calls RememberAttribute only after their yes, and offers the way back (ForgetAttribute).

// MaxAttributeRemembered is the longest a field may be remembered in a browser.
const MaxAttributeRemembered = 90 * 24 * time.Hour

// AttributeCookieName is the cookie a remembered field is kept in: attr_<plugin>.<key>.
func AttributeCookieName(plugin, key string) string { return "attr_" + plugin + "." + key }

// RememberAttribute sets the cookie that fills f at the shop's checkout for keep. It refuses a field that is not Remembered, a
// value CheckValue refuses, a keep past MaxAttributeRemembered and a plugin key no cookie can be named by. Call it only once the visitor agreed.
func RememberAttribute(w http.ResponseWriter, plugin string, f AttributeField, value string, keep time.Duration) error {
	if !f.Remembered {
		return fmt.Errorf("nilda: field %s is not a remembered one", f.Key)
	}
	if keep < time.Second || keep > MaxAttributeRemembered {
		return fmt.Errorf("nilda: a field is remembered for 1 second to %d days", int(MaxAttributeRemembered.Hours()/24))
	}
	if value == "" {
		return errors.New("nilda: there is no value to remember; ForgetAttribute takes one back")
	}
	if err := checkRemembered(f, value); err != nil {
		return err
	}
	c := attributeCookie(plugin, f.Key, url.QueryEscape(value), int(keep/time.Second))
	if err := c.Valid(); err != nil { // http.SetCookie drops such a one without a word
		return fmt.Errorf("nilda: field %s cannot be remembered for plugin %q: %w", f.Key, plugin, err)
	}
	http.SetCookie(w, c)
	return nil
}

// ForgetAttribute takes the cookie back when the visitor wishes it. The shop never does: a buyer whose payment failed orders
// again, and the value is still theirs.
func ForgetAttribute(w http.ResponseWriter, plugin, key string) {
	http.SetCookie(w, attributeCookie(plugin, key, "", -1))
}

// RememberedAttribute is what the visitor's browser holds for f, for the shop to draw the field with. ok is false for a field
// that is not Remembered, for no cookie, and for a value that would be refused had it been typed. Draw it only into a page
// no cache keeps.
func RememberedAttribute(r *http.Request, plugin string, f AttributeField) (value string, ok bool) {
	if !f.Remembered {
		return "", false
	}
	c, err := r.Cookie(AttributeCookieName(plugin, f.Key))
	if err != nil {
		return "", false
	}
	v, err := url.QueryUnescape(c.Value)
	if err != nil || v == "" || checkRemembered(f, v) != nil {
		return "", false
	}
	return v, true
}

// checkRemembered holds a text to the field's own rule. A remembered field is a text, so no day is needed.
func checkRemembered(f AttributeField, value string) error {
	if !utf8.ValidString(value) { // json.Marshal would mend it into something else than what was kept
		return errors.New("nilda: a remembered value is text")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return f.CheckValue(raw, time.Time{})
}

// attributeCookie is a site-wide, first-party cookie no script reads: the plugin's page sets it, the shop's reads it.
func attributeCookie(plugin, key, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: AttributeCookieName(plugin, key), Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
}
