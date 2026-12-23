package nildatest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// THE FAKE SITE'S CONTENT WRITES, as Core's content service decides them (Core: internal/api/rest/crud.go and
// translations.go, internal/content/service.go, internal/translation/create.go). The order of the refusals is Core's
// too: what is wrong with the request (422) comes before the version (409), and a refused write changes nothing.

// sitePageState is a content item with what Core keeps beside the words.
type sitePageState struct {
	SitePage
	stamp       time.Time // what a layout write is based on
	created     time.Time
	updated     time.Time
	scheduledAt *time.Time
	group       string // the item and its translations share one; "" for an item with none
}

// siteExcerptLength is the length Core trims an excerpt it derives to, unless the site sets another (EXCERPT_LENGTH).
const siteExcerptLength = 160

// siteTransitions is Core's graph of status changes (internal/content/transitions.go): from, and where it may go.
// Staying where it is is always allowed.
var siteTransitions = map[string][]string{
	"draft":     {"pending", "private", "published", "scheduled"},
	"pending":   {"draft", "private", "published"},
	"scheduled": {"draft", "pending", "private", "published"},
	"published": {"draft", "pending", "private"},
	"private":   {"draft", "pending", "published"},
}

const errStaleVersion = "the item was modified by someone else; reload and retry"

// putPage stores what a test added. Over an id the site has it is somebody else's edit of that item, in Core's admin
// or by another plugin: one version more.
func (s *Site) putPage(p SitePage) {
	now := s.tick()
	old := s.items[p.ID]
	next := &sitePageState{SitePage: p, stamp: now, created: now, updated: now}
	var published *time.Time
	if old != nil {
		next.Version = old.Version + 1
		next.created, next.group, published = old.created, old.group, old.PublishedAt
		if p.Values == nil {
			next.Values = old.Values
		}
		next.scheduledAt = old.scheduledAt
	}
	switch {
	case p.Status != "scheduled":
		next.scheduledAt = nil
	case next.scheduledAt == nil: // Core has no scheduled item without a date, and refuses the next edit of one
		tomorrow := now.Add(24 * time.Hour)
		next.scheduledAt = &tomorrow
	}
	if p.PublishedAt != nil {
		published = p.PublishedAt
	}
	if p.Status != "draft" || (old != nil && old.Status != "draft") { // else a draft keeps a date it was given
		published = publishedAs(p.Status, published, now)
	}
	next.PublishedAt = copyTime(published)
	next.Values = cloneValues(next.Values)
	next.Excerpt = excerptOf(p.Excerpt, p.Body)
	s.store(next)
}

func (s *Site) store(it *sitePageState) {
	if _, ok := s.items[it.ID]; !ok {
		s.order = append(s.order, it.ID)
	}
	s.items[it.ID] = it
}

// writeContent serves POST /content/{type} and PATCH /content/{type}/{id}. Core finds the item before it reads the
// request, and answers a body that is not this route's shape with one sentence.
func (s *Site) writeContent(w http.ResponseWriter, r *http.Request, parts []string, raw []byte) {
	badBody := invalid("invalid request body")
	if len(parts) == 2 {
		var in siteNewContent
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, badBody)
			return
		}
		it, err := s.createContent(parts[1], in)
		if err != nil {
			writeError(w, err)
			return
		}
		answer(w, http.StatusCreated, contentAnswer(it), nil)
		return
	}
	it, ok := s.typed(w, parts)
	if !ok {
		return
	}
	var in siteContentEdit
	if json.Unmarshal(raw, &in) != nil {
		writeError(w, badBody)
		return
	}
	if err := s.updateContent(it, in, r.Header.Get("If-Match")); err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("ETag", versionTag(it))
	answer(w, http.StatusOK, contentAnswer(it), nil)
}

// siteNewContent is what POST /content/{type} reads of its body.
type siteNewContent struct {
	Title       string          `json:"title"`
	Slug        string          `json:"slug"`
	Body        json.RawMessage `json:"body"`
	Excerpt     string          `json:"excerpt"`
	Status      string          `json:"status"`
	ScheduledAt *time.Time      `json:"scheduled_at"`
	Locale      string          `json:"locale"`
	Values      map[string]any  `json:"values"`
}

// createContent is Core's Create: a title is needed, the status is a draft unless the caller says, an excerpt nobody
// wrote is the body's first words, and the item starts at version 0.
func (s *Site) createContent(contentType string, in siteNewContent) (*sitePageState, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, refused("title", "the title cannot be empty")
	}
	if err := nilda.CheckBody(in.Body); err != nil {
		return nil, invalid("body: %s", err.Error())
	}
	if in.Status == "" {
		in.Status = "draft"
	}
	if err := s.checkStatus("", in.Status, in.ScheduledAt); err != nil {
		return nil, err
	}
	locale := s.locale()
	if strings.TrimSpace(in.Locale) != "" {
		code, ok := languageCode(in.Locale)
		if !ok {
			return nil, refused("locale", "unknown locale")
		}
		locale = code
	}
	now := s.tick()
	it := &sitePageState{SitePage: SitePage{ID: newID(), Type: contentType, Title: in.Title, Status: in.Status, Body: in.Body,
		Locale: locale, Slug: s.uniqueSlug(contentType, locale, cmp.Or(slugOf(in.Slug), slugOf(in.Title)), ""),
		Excerpt: excerptOf(in.Excerpt, in.Body), Values: cloneValues(in.Values),
		PublishedAt: publishedAs(in.Status, nil, now)}, stamp: now, created: now, updated: now}
	if in.Status == "scheduled" {
		it.scheduledAt = copyTime(in.ScheduledAt)
	}
	s.store(it)
	return it, nil
}

// siteContentEdit is what PATCH /content/{type}/{id} reads of its body. A field left out stays as it is; a version left
// out is 0, which only an item nobody has edited yet is at.
type siteContentEdit struct {
	Title       *string         `json:"title"`
	Slug        *string         `json:"slug"`
	Body        json.RawMessage `json:"body"`
	Excerpt     *string         `json:"excerpt"`
	Status      *string         `json:"status"`
	ScheduledAt *time.Time      `json:"scheduled_at"`
	Values      map[string]any  `json:"values"`
	Version     int32           `json:"version"`
}

// updateContent is Core's Update: every refusal of the request itself, then the version, then the write, which adds 1
// to the version whatever it changed.
func (s *Site) updateContent(it *sitePageState, in siteContentEdit, ifMatch string) error {
	expected := int(in.Version)
	if h := strings.TrimSpace(ifMatch); h != "" && h != "*" { // "*" names no version, so the body's still counts
		if !contains(strings.Split(strings.ReplaceAll(h, " ", ""), ","), versionTag(it)) {
			return &apiError{http.StatusPreconditionFailed, "PRECONDITION_FAILED", "the resource was modified since you last fetched it"}
		}
		expected = it.Version
	}
	next := it.SitePage
	if in.Title != nil {
		if strings.TrimSpace(*in.Title) == "" {
			return refused("title", "the title cannot be empty")
		}
		next.Title = *in.Title
	}
	if in.Slug != nil {
		next.Slug = s.uniqueSlug(it.Type, s.localeOf(it), cmp.Or(slugOf(*in.Slug), slugOf(next.Title)), it.ID)
	}
	if in.Body != nil {
		if err := nilda.CheckBody(in.Body); err != nil {
			return invalid("body: %s", err.Error())
		}
		next.Body = in.Body
	}
	if in.Excerpt != nil { // a new body alone leaves the excerpt; an empty excerpt asks for the body's first words
		next.Excerpt = excerptOf(*in.Excerpt, next.Body)
	}
	if in.Status != nil {
		next.Status = cmp.Or(*in.Status, "draft")
	}
	scheduledAt := in.ScheduledAt
	if scheduledAt == nil {
		scheduledAt = it.scheduledAt
	}
	if err := s.checkStatus(it.Status, next.Status, scheduledAt); err != nil {
		return err
	}
	if expected != it.Version {
		return &apiError{http.StatusConflict, "CONFLICT", errStaleVersion}
	}
	now := s.tick()
	if it.Status != "draft" || next.Status != "draft" { // a draft that stays one keeps a date it was given
		next.PublishedAt = publishedAs(next.Status, it.PublishedAt, now)
	}
	if next.Status != "scheduled" {
		scheduledAt = nil
	}
	if in.Values != nil { // the keys sent are written, the others stay
		next.Values = cloneValues(it.Values)
		for k, v := range in.Values {
			next.Values[k] = v
		}
	}
	next.Version++
	it.SitePage, it.scheduledAt, it.stamp, it.updated = next, copyTime(scheduledAt), now, now
	return nil
}

// publishContent is Core's publish route: it keeps the first publish date, and adds nothing to the version.
func (s *Site) publishContent(it *sitePageState) {
	now := s.tick()
	it.PublishedAt = publishedAs("published", it.PublishedAt, now)
	it.Status, it.scheduledAt, it.stamp, it.updated = "published", nil, now, now
}

// translateContent is Core's CreateTranslation: a draft copy of the item in another language, linked to it. The layout
// and the terms are not copied.
func (s *Site) translateContent(src *sitePageState, lang string) (*sitePageState, error) {
	target, ok := languageCode(lang)
	if !ok {
		return nil, refused("locale", "unknown locale")
	}
	if target == s.localeOf(src) {
		return nil, refused("locale", "the target locale is the source's own locale")
	}
	for _, it := range s.items {
		if src.group != "" && it.group == src.group && s.localeOf(it) == target {
			return nil, refused("locale", "a translation in this locale already exists")
		}
	}
	it, err := s.createContent(src.Type, siteNewContent{Title: src.Title, Slug: src.Slug, Body: src.Body,
		Excerpt: src.Excerpt, Values: src.Values, Locale: target})
	if err != nil {
		return nil, err
	}
	if src.group == "" {
		src.group = newID()
	}
	it.group = src.group
	return it, nil
}

// checkStatus is Core's resolveStatus: a status Core has, that this one may move to ("" is a new item), and a future
// date for a scheduled one. The site's own clock says what is future, so a test's dates do not age.
func (s *Site) checkStatus(from, to string, scheduledAt *time.Time) error {
	if _, ok := siteTransitions[to]; !ok {
		return refused("status", "must be draft, pending, published, scheduled, or private")
	}
	if from != "" && from != to && !contains(siteTransitions[from], to) {
		moves := append([]string(nil), siteTransitions[from]...)
		sort.Strings(moves)
		return refused("status", "cannot move from "+from+" to "+to+" (from "+from+" you can move to: "+strings.Join(moves, ", ")+")")
	}
	if to == "scheduled" && (scheduledAt == nil || scheduledAt.Before(s.clock)) {
		return refused("scheduled_at", "must be a future time")
	}
	return nil
}

// refused is a 422 naming the field, in the sentence and in the details.
func refused(field, why string) error {
	message := why
	if !strings.Contains(why, field) {
		message = field + ": " + why
	}
	return &detailedError{&apiError{http.StatusUnprocessableEntity, "VALIDATION", message}, []map[string]string{{field: why}}}
}

// publishedAs is the date an item in status carries: a published or private one the date it has, else now; any other
// none.
func publishedAs(status string, has *time.Time, now time.Time) *time.Time {
	switch {
	case status != "published" && status != "private":
		return nil
	case has != nil:
		return copyTime(has)
	}
	return &now
}

// contentAnswer is an item as Core's content routes answer it.
func contentAnswer(it *sitePageState) map[string]any {
	out := map[string]any{"id": it.ID, "type": it.Type, "status": it.Status, "title": it.Title, "slug": it.Slug,
		"body": json.RawMessage(`{}`), "version": it.Version, "trashed": false, "values": cloneValues(it.Values),
		"locale": it.Locale, "created_at": it.created, "updated_at": it.updated}
	if len(it.Body) > 0 {
		out["body"] = it.Body
	}
	if it.Excerpt != "" {
		out["excerpt"] = it.Excerpt
	}
	if it.PublishedAt != nil {
		out["published_at"] = *it.PublishedAt
	}
	if it.scheduledAt != nil {
		out["scheduled_at"] = *it.scheduledAt
	}
	return out
}

// versionTag is an item's ETag: its version.
func versionTag(it *sitePageState) string { return `"` + strconv.Itoa(it.Version) + `"` }

// excerptOf is an excerpt somebody wrote, or the first words of the body: up to the "<!--more-->" mark, else cut at a
// whole word.
func excerptOf(written string, body json.RawMessage) string {
	if strings.TrimSpace(written) != "" {
		return written
	}
	var doc any
	_ = json.Unmarshal(body, &doc)
	text := strings.Join(strings.Fields(strings.Join(bodyWords(doc), " ")), " ")
	if before, _, ok := strings.Cut(text, "<!--more-->"); ok {
		return strings.TrimSpace(before)
	}
	runes := []rune(text)
	if len(runes) <= siteExcerptLength {
		return text
	}
	cut := string(runes[:siteExcerptLength])
	if runes[siteExcerptLength] != ' ' {
		if i := strings.LastIndex(cut, " "); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.TrimSpace(cut) + "…"
}

// bodyWords is every piece of text in a Lexical body, in its order.
func bodyWords(node any) []string {
	var out []string
	switch n := node.(type) {
	case map[string]any:
		if t, ok := n["text"].(string); ok {
			out = append(out, t)
		}
		if children, ok := n["children"].([]any); ok {
			out = append(out, bodyWords(children)...)
		}
		out = append(out, bodyWords(n["root"])...)
	case []any:
		for _, c := range n {
			out = append(out, bodyWords(c)...)
		}
	}
	return out
}

// languageCode is Core's i18n.Language: the code of the language a tag names ("en-US" is "en"), false for one that
// names none.
func languageCode(tag string) (string, bool) {
	code := strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(code, "-_"); i >= 0 {
		code = code[:i]
	}
	parsed, err := language.Parse(code)
	if code == "" || err != nil {
		return "", false
	}
	base, _ := parsed.Base()
	for _, none := range []string{"und", "mul", "zxx"} {
		if code == none || base.String() == none {
			return "", false
		}
	}
	return code, display.English.Tags().Name(parsed) != "" || display.Self.Name(parsed) != ""
}

// locale is the language the site is written in: SetSite's, else Core's own default.
func (s *Site) locale() string {
	if code, ok := languageCode(s.site.Locale); ok {
		return code
	}
	return "en"
}

// localeOf is an item's language; one added without is in the site's.
func (s *Site) localeOf(it *sitePageState) string {
	if code, ok := languageCode(it.Locale); ok {
		return code
	}
	return s.locale()
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

// cloneValues copies an item's values, nested ones too, so a test's map and the site's never share one. Never nil.
func cloneValues(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return cloneValues(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = cloneValue(v[i])
		}
		return out
	}
	return v
}
