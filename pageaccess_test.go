package nilda

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type gate struct {
	plainOnly
	answer PageAccessAnswer
	err    error
}

func (g gate) PageAccess(context.Context, PageAccessRequest) (PageAccessAnswer, error) {
	return g.answer, g.err
}

func TestAPageGateOpensExplainsOrSaysItIsNotItsPage(t *testing.T) {
	t.Parallel()
	notice := func(edit func(*PageAccessNotice)) PageAccessAnswer {
		n := &PageAccessNotice{Title: "For members", Text: "Join to read this.", ButtonLabel: "Join", ButtonPath: "/memberships"}
		edit(n)
		return PageAccessAnswer{Gated: true, Notice: n}
	}
	for name, tc := range map[string]struct {
		a  PageAccessAnswer
		ok bool
	}{
		"not mine":             {PageAccessAnswer{}, true},
		"opened":               {PageAccessAnswer{Gated: true, Allowed: true}, true},
		"closed, no word":      {PageAccessAnswer{Gated: true}, true},
		"closed, explained":    {notice(func(*PageAccessNotice) {}), true},
		"opened, not mine":     {PageAccessAnswer{Allowed: true}, false},
		"opened and explained": {PageAccessAnswer{Gated: true, Allowed: true, Notice: &PageAccessNotice{Title: "x"}}, false},
		"no title":             {notice(func(n *PageAccessNotice) { n.Title = "" }), false},
		"a long text":          {notice(func(n *PageAccessNotice) { n.Text = strings.Repeat("x", MaxPageNoticeText+1) }), false},
		"a label, no path":     {notice(func(n *PageAccessNotice) { n.ButtonPath = "" }), false},
		"a path off the site":  {notice(func(n *PageAccessNotice) { n.ButtonPath = "//evil.example" }), false},
		"a script":             {notice(func(n *PageAccessNotice) { n.ButtonPath = "javascript:alert(1)" }), false},
	} {
		_, handled, err := DispatchPageAccess(context.Background(), gate{answer: tc.a}, HookPageAccess, []byte(`{"content_id":"c"}`))
		if !handled || (err == nil) != tc.ok {
			t.Errorf("%s: handled %v, %v", name, handled, err)
		}
	}
	if _, _, err := DispatchPageAccess(context.Background(), gate{}, HookPageAccess, []byte(`{}`)); err == nil {
		t.Error("a question about no page was answered")
	}
	if _, _, err := DispatchPageAccess(context.Background(), gate{err: errors.New("down")}, HookPageAccess, []byte(`{"content_id":"c"}`)); err == nil {
		t.Error("a gate's failure became an answer")
	}
	if _, handled, _ := DispatchPageAccess(context.Background(), gate{}, "content.saved", nil); handled {
		t.Error("another hook was taken")
	}
	if got := withProvidedHooks(gate{}, nil); !slices.Contains(got, HookPageAccess) {
		t.Errorf("a page gate is not subscribed: %v", got)
	}
}
