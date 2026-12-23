package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// A PAGE ONLY SOME VISITORS MAY READ (`page_access`, EXPERIMENTAL; P12 memberships).
//
// A page's own status decides who reads it, and Core holds it: a PRIVATE page is in no list, search, feed, sitemap or
// API answer, and for a visitor it is not there. This hook lets a plugin OPEN one private page to one signed-in visitor
// for one request. It can only open: a published page is never asked about, so no plugin can close one, and with no
// answer — the plugin stopped, failed, was removed, or does not know the page — the page stays private. That is why
// members' content is safe when a memberships plugin is gone.
//
// Core asks the plugins granted `page_access` when a visitor opens the address of a private page. An answer is one of:
//
//   - not Gated: the page is not one of yours. Core goes on as if nobody had been asked: not found.
//   - Gated and Allowed: Core draws the page for this visitor, kept out of every shared cache.
//   - Gated and not Allowed: Core draws its site's own page with your Notice — a sentence and a way in — or, with no
//     Notice, answers not found. The page's title and words are never in it.
//
// Implement PageGate on your Handler and declare `page_access`; Serve subscribes the hook and answers it. You are on the
// page's time: answer from what you hold.

// HookPageAccess asks whether a visitor may read a private page.
const HookPageAccess = "page.access"

// A notice's bounds: one heading, one short paragraph, one button.
const (
	MaxPageNoticeTitle = 120
	MaxPageNoticeText  = 400
	MaxPageNoticeLabel = 60
)

// PageAccessRequest is the question.
type PageAccessRequest struct {
	ContentID string `json:"content_id"`
	// UserID is Core's account id of the signed-in visitor, from their session; "" for one who is not signed in.
	UserID string `json:"user_id,omitempty"`
	// Locale is the language the page is asked for in; answer the notice's words in it.
	Locale string `json:"locale,omitempty"`
}

// PageAccessNotice is what a visitor who may not read the page is told, as plain text Core draws.
type PageAccessNotice struct {
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	// ButtonLabel and ButtonPath are one way on — join, or sign in: a path of this site. Both or neither.
	ButtonLabel string `json:"button_label,omitempty"`
	ButtonPath  string `json:"button_path,omitempty"`
}

// PageAccessAnswer is the answer; the zero value is "not mine".
type PageAccessAnswer struct {
	Gated   bool              `json:"gated"`
	Allowed bool              `json:"allowed"`
	Notice  *PageAccessNotice `json:"notice,omitempty"`
}

// Validate refuses an answer Core could not carry out.
func (a PageAccessAnswer) Validate() error {
	if !a.Gated && (a.Allowed || a.Notice != nil) {
		return errors.New("nilda: a page that is not yours is neither opened nor explained")
	}
	if a.Notice == nil {
		return nil
	}
	if a.Allowed {
		return errors.New("nilda: a page that is opened carries no notice")
	}
	n := a.Notice
	for _, f := range []struct {
		what, v  string
		max      int
		required bool
	}{{"title", n.Title, MaxPageNoticeTitle, true}, {"text", n.Text, MaxPageNoticeText, false}, {"button_label", n.ButtonLabel, MaxPageNoticeLabel, false}} {
		if f.v == "" && !f.required {
			continue
		}
		if strings.TrimSpace(f.v) == "" || utf8.RuneCountInString(f.v) > f.max || !plainLine(f.v) {
			return fmt.Errorf("nilda: a page notice's %s is one plain line of at most %d characters", f.what, f.max)
		}
	}
	if (n.ButtonLabel == "") != (n.ButtonPath == "") {
		return errors.New("nilda: a page notice's button has its label and its path, or neither")
	}
	return sitePath("a page notice's button_path", n.ButtonPath)
}

// PageGate is a plugin that opens private pages to the visitors it names.
type PageGate interface {
	PageAccess(ctx context.Context, req PageAccessRequest) (PageAccessAnswer, error)
}

// DispatchPageAccess answers page.access from g, checking the answer before Core does. handled is false for any other
// hook.
func DispatchPageAccess(ctx context.Context, g PageGate, hook string, payload []byte) (out []byte, handled bool, err error) {
	if hook != HookPageAccess {
		return nil, false, nil
	}
	var req PageAccessRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, true, fmt.Errorf("nilda: %s payload: %w", HookPageAccess, err)
	}
	if strings.TrimSpace(req.ContentID) == "" {
		return nil, true, fmt.Errorf("nilda: %s names no page", HookPageAccess)
	}
	a, err := g.PageAccess(ctx, req)
	if err != nil {
		return nil, true, err
	}
	if err := a.Validate(); err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(a)
	return b, true, err
}
