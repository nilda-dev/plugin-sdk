package nildatest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// siteItem is a content item as a plugin reads it back.
type siteItem struct {
	ID          string          `json:"id"`
	Status      string          `json:"status"`
	Title       string          `json:"title"`
	Slug        string          `json:"slug"`
	Body        json.RawMessage `json:"body"`
	Excerpt     string          `json:"excerpt"`
	Version     int             `json:"version"`
	Values      map[string]any  `json:"values"`
	Locale      string          `json:"locale"`
	PublishedAt *time.Time      `json:"published_at"`
	ScheduledAt *time.Time      `json:"scheduled_at"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type siteItemCaller struct {
	t    *testing.T
	api  *nilda.API
	site *Site
}

func newItemCaller(t *testing.T, site *Site, granted ...string) (siteItemCaller, *httptest.Server) {
	t.Helper()
	core, _, srv := site.Core("shop", append([]string{nilda.CapContentRead, nilda.CapContentWrite}, granted...)...)
	t.Cleanup(srv.Close)
	return siteItemCaller{t, core.API(), site}, srv
}

// call sends one request and answers the item with the status Core's envelope carried (0 is success).
func (c siteItemCaller) call(method, path string, body any) (siteItem, int) {
	c.t.Helper()
	var out struct {
		Data siteItem `json:"data"`
	}
	err := c.api.JSON(context.Background(), method, path, body, &out)
	if err != nil && apiStatus(err) == 0 {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	return out.Data, apiStatus(err)
}

func (c siteItemCaller) must(method, path string, body any) siteItem {
	c.t.Helper()
	it, status := c.call(method, path, body)
	if status != 0 {
		c.t.Fatalf("%s %s %v: refused %d", method, path, body, status)
	}
	return it
}

func (c siteItemCaller) refused(want int, method, path string, body any) {
	c.t.Helper()
	if _, status := c.call(method, path, body); status != want {
		c.t.Errorf("%s %s %v: %d, want %d", method, path, body, status, want)
	}
}

// Core: an item starts at version 0, a PATCH adds 1, and one naming another version (none is 0) is a 409 that writes
// nothing.
func TestSiteHoldsAnEditToTheVersionItRead(t *testing.T) {
	site := NewSite()
	c, _ := newItemCaller(t, site)
	made := c.must("POST", "/content/shop_product", map[string]any{"title": "Apron", "values": map[string]any{"sku": "AP-1"}})
	at := "/content/shop_product/" + made.ID
	if made.Version != 0 {
		t.Fatalf("a new item is at version %d, want 0", made.Version)
	}
	if it := c.must("PATCH", at, map[string]any{"title": "Linen apron"}); it.Version != 1 {
		t.Errorf("no version on an item nobody edited: version %d after it, want 1", it.Version)
	}
	c.refused(http.StatusConflict, "PATCH", at, map[string]any{"title": "No version", "values": map[string]any{"sku": "X"}})
	c.refused(http.StatusConflict, "PATCH", at, map[string]any{"title": "Stale", "version": 0, "status": "published"})
	c.refused(http.StatusConflict, "PATCH", at, map[string]any{"title": "Ahead", "version": 2})
	if it := c.must("GET", at, nil); it.Title != "Linen apron" || it.Version != 1 || it.Status != "draft" || it.Values["sku"] != "AP-1" {
		t.Errorf("a refused edit wrote: %+v", it)
	}
	if it := c.must("PATCH", at, map[string]any{"version": 1}); it.Version != 2 {
		t.Errorf("an edit that names nothing: version %d, want 2", it.Version)
	}
	if p, _ := site.Page(made.ID); p.Version != 2 {
		t.Errorf("Page says version %d, want 2", p.Version)
	}
}

// Core judges the request before the version, so a stale edit that is also wrong is the 422.
func TestSiteRefusesTheRequestBeforeTheVersion(t *testing.T) {
	c, _ := newItemCaller(t, NewSite())
	made := c.must("POST", "/content/page", map[string]any{"title": "Cart", "status": "published"})
	at := "/content/page/" + made.ID
	c.must("PATCH", at, map[string]any{"title": "Basket"})
	for name, body := range map[string]any{
		"an empty title":           map[string]any{"title": " "},
		"a body that is no body":   map[string]any{"body": map[string]any{"text": "no"}},
		"an unknown status":        map[string]any{"status": "live"},
		"published to scheduled":   map[string]any{"status": "scheduled", "scheduled_at": "2036-01-01T00:00:00Z"},
		"a version that is a word": map[string]any{"version": "1"},
		"a list":                   []string{"title"},
	} {
		if _, status := c.call("PATCH", at, body); status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d, want 422", name, status)
		}
	}
	if it := c.must("GET", at, nil); it.Version != 1 || it.Title != "Basket" {
		t.Errorf("a refused edit wrote: %+v", it)
	}
	c.refused(http.StatusUnprocessableEntity, "POST", "/content/page", map[string]any{"title": ""})
	c.refused(http.StatusUnprocessableEntity, "POST", "/content/page", map[string]any{"title": "A", "status": "live"})
	c.refused(http.StatusUnprocessableEntity, "POST", "/content/page", map[string]any{"title": "A", "locale": "klingon"})
	c.refused(http.StatusUnprocessableEntity, "POST", "/content/page", map[string]any{"title": "A", "status": "scheduled"})
	c.refused(http.StatusUnprocessableEntity, "POST", "/content/page",
		map[string]any{"title": "A", "status": "scheduled", "scheduled_at": "2020-01-01T00:00:00Z"})
}

// Core's publish route, terms, a layout write and a translation are no edit of the item: its version stays.
func TestSiteOnlyAnEditMovesTheVersion(t *testing.T) {
	ctx := context.Background()
	site := NewSite()
	c, _ := newItemCaller(t, site, nilda.CapTaxonomyRead, nilda.CapTaxonomyWrite)
	term := site.AddTerm("category", nilda.NewTerm{Name: "Linen"})
	made := c.must("POST", "/content/page", map[string]any{"title": "Cart"})
	if _, err := c.api.PublishContent(ctx, "page", made.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.api.JSON(ctx, "PUT", "/content/page/"+made.ID+"/terms", map[string]any{"term_ids": []string{term.ID}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.api.SetLayout(ctx, "page", made.ID, nilda.LayoutTree{Nodes: []nilda.LayoutNode{}}, ""); err != nil {
		t.Fatal(err)
	}
	c.must("POST", "/content/page/"+made.ID+"/translations/de", nil)
	if it := c.must("GET", "/content/page/"+made.ID, nil); it.Version != 0 || it.Status != "published" {
		t.Errorf("version %d and %s, want 0 and published", it.Version, it.Status)
	}
}

// Somebody else's edit of an item is one version on, so the version a plugin read before is stale.
func TestSiteAddPageOverAnItemIsAnEditOfIt(t *testing.T) {
	site := NewSite()
	c, _ := newItemCaller(t, site)
	made := c.must("POST", "/content/shop_product",
		map[string]any{"title": "Apron", "status": "published", "values": map[string]any{"sku": "AP-1"}})
	at := "/content/shop_product/" + made.ID
	p, _ := site.Page(made.ID)
	p.Title = "The owner's apron"
	p.Values["sku"] = "not saved" // Page answers a copy
	p.Values = nil
	site.AddPage(p)
	c.refused(http.StatusConflict, "PATCH", at, map[string]any{"title": "The plugin's", "version": made.Version})
	it := c.must("GET", at, nil)
	if it.Version != 1 || it.Title != "The owner's apron" || it.Values["sku"] != "AP-1" {
		t.Errorf("after the owner's edit: %+v", it)
	}
	if it.PublishedAt == nil || !it.PublishedAt.Equal(*made.PublishedAt) || !it.CreatedAt.Equal(made.CreatedAt) || !it.UpdatedAt.After(made.UpdatedAt) {
		t.Errorf("its dates: %v, %v, %v", it.PublishedAt, it.CreatedAt, it.UpdatedAt)
	}
	c.must("PATCH", at, map[string]any{"title": "The plugin's", "version": it.Version})
	if id := site.AddPage(SitePage{Title: "Edited before", Version: 4}); c.must("GET", "/content/page/"+id, nil).Version != 4 {
		t.Error("a page added at version 4 is not at it")
	}
}

// If-Match holds the edit to a version over HTTP: 412 when it does not hold, and "*" names none.
func TestSiteIfMatch(t *testing.T) {
	site := NewSite()
	c, srv := newItemCaller(t, site)
	at := "/content/page/" + site.AddPage(SitePage{Title: "Cart"})
	c.must("PATCH", at, map[string]any{"title": "Basket"})
	send := func(ifMatch, body string) (int, string, string) {
		req, _ := http.NewRequest("PATCH", srv.URL+at, strings.NewReader(body))
		req.Header.Set("If-Match", ifMatch)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("ETag"), string(raw)
	}
	for _, tc := range []struct {
		ifMatch, body string
		want          int
		etag          string
	}{
		{`"0"`, `{"title":"A","version":1}`, 412, ""},
		{`W/"1"`, `{"title":"A","version":1}`, 412, ""},
		{`*`, `{"title":"A"}`, 409, ""},
		{`"7", "1"`, `{"title":"A"}`, 200, `"2"`},
	} {
		if status, etag, body := send(tc.ifMatch, tc.body); status != tc.want || etag != tc.etag {
			t.Errorf("If-Match %s: %d with ETag %s, want %d with %s: %s", tc.ifMatch, status, etag, tc.want, tc.etag, body)
		}
	}
}

// What a plugin writes in values and excerpt is answered, on every read; values are merged key by key.
func TestSiteAnswersValuesAndExcerpt(t *testing.T) {
	site := NewSite()
	c, _ := newItemCaller(t, site)
	made := c.must("POST", "/content/shop_product", map[string]any{"title": "Apron", "status": "published",
		"body": nilda.TextBody("Washed linen.\n\nMade in Porto."), "values": map[string]any{"sku": "AP-1", "care": []string{"cold"}}})
	at := "/content/shop_product/" + made.ID
	if made.Excerpt != "Washed linen. Made in Porto." {
		t.Errorf("an excerpt nobody wrote is %q, want the body's words", made.Excerpt)
	}
	it := c.must("PATCH", at, map[string]any{"version": 0, "values": map[string]any{"sku": "AP-2", "colour": nil},
		"body": nilda.TextBody("Heavy cotton.")})
	if want := map[string]any{"sku": "AP-2", "care": []any{"cold"}, "colour": nil}; !reflect.DeepEqual(it.Values, want) {
		t.Errorf("values %v, want %v", it.Values, want)
	}
	if it.Excerpt != made.Excerpt {
		t.Errorf("a new body alone changed the excerpt to %q", it.Excerpt)
	}
	if it = c.must("PATCH", at, map[string]any{"version": 1, "excerpt": ""}); it.Excerpt != "Heavy cotton." {
		t.Errorf("an emptied excerpt is %q, want the body's words", it.Excerpt)
	}
	if it = c.must("PATCH", at, map[string]any{"version": 2, "excerpt": "Our best seller"}); it.Excerpt != "Our best seller" {
		t.Errorf("a written excerpt is %q", it.Excerpt)
	}
	page, err := c.api.PageBySlug(context.Background(), "apron", "shop_product")
	if err != nil || page.Excerpt != "Our best seller" || page.Values["sku"] != "AP-2" || page.PublishedAt == nil {
		t.Errorf("PageBySlug: %+v, %v", page, err)
	}
	if p, _ := site.Page(made.ID); p.Excerpt != "Our best seller" || p.Values["sku"] != "AP-2" {
		t.Errorf("Page: %+v", p)
	}
	long := c.must("POST", "/content/page", map[string]any{"title": "Long", "body": nilda.TextBody(strings.Repeat("sixteen letters ", 20))})
	if want := strings.TrimSpace(strings.Repeat("sixteen letters ", 10)) + "…"; long.Excerpt != want {
		t.Errorf("a long body's excerpt is %q, want %q", long.Excerpt, want)
	}
	var raw struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	empty := c.must("POST", "/content/page", map[string]any{"title": "Empty"})
	if err := c.api.Get(context.Background(), "/content/page/"+empty.ID, nil, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw.Data["values"]) != "{}" || string(raw.Data["body"]) != "{}" || raw.Data["excerpt"] != nil || raw.Data["published_at"] != nil {
		t.Errorf("an empty draft answers %s", raw.Data)
	}
}

// The publish date: the first one is kept while the item is published or private, and goes with a draft.
func TestSitePublishDates(t *testing.T) {
	c, _ := newItemCaller(t, NewSite())
	made := c.must("POST", "/content/page", map[string]any{"title": "Cart"})
	at := "/content/page/" + made.ID
	if made.PublishedAt != nil {
		t.Errorf("a draft is published at %v", made.PublishedAt)
	}
	first := c.must("PATCH", at, map[string]any{"version": 0, "status": "published"})
	if first.PublishedAt == nil {
		t.Fatal("a published item has no date")
	}
	if it := c.must("PATCH", at, map[string]any{"version": 1, "status": "private"}); it.PublishedAt == nil || !it.PublishedAt.Equal(*first.PublishedAt) {
		t.Errorf("private: %v, want %v", it.PublishedAt, first.PublishedAt)
	}
	if err := c.api.Post(context.Background(), at+"/publish", nil, nil); err != nil {
		t.Fatal(err)
	}
	if it := c.must("GET", at, nil); it.PublishedAt == nil || !it.PublishedAt.Equal(*first.PublishedAt) {
		t.Errorf("published again: %v, want %v", it.PublishedAt, first.PublishedAt)
	}
	if it := c.must("PATCH", at, map[string]any{"version": 2, "status": "draft"}); it.PublishedAt != nil {
		t.Errorf("back to a draft, still published at %v", it.PublishedAt)
	}
	soon := time.Date(2036, 1, 1, 9, 0, 0, 0, time.UTC)
	it := c.must("PATCH", at, map[string]any{"version": 3, "status": "scheduled", "scheduled_at": soon})
	if it.PublishedAt != nil || it.ScheduledAt == nil || !it.ScheduledAt.Equal(soon) {
		t.Errorf("scheduled: published %v, scheduled %v", it.PublishedAt, it.ScheduledAt)
	}
	if it = c.must("PATCH", at, map[string]any{"version": 4, "title": "Basket"}); it.ScheduledAt == nil || it.Status != "scheduled" {
		t.Errorf("an edit of a scheduled item lost its date: %+v", it)
	}
	// One a test added is dated too, so an edit of its words is taken as Core takes it.
	added := c.site.AddPage(SitePage{Title: "Soon", Status: "scheduled"})
	if it = c.must("PATCH", "/content/page/"+added, map[string]any{"title": "Sooner"}); it.ScheduledAt == nil || it.Status != "scheduled" {
		t.Errorf("an added scheduled page after an edit: %+v", it)
	}
}

// POST …/translations/{lang}: a linked draft copy with its own version, one per language.
func TestSiteTranslations(t *testing.T) {
	site := NewSite()
	site.SetSite(nilda.Site{Locale: "en"})
	c, _ := newItemCaller(t, site)
	made := c.must("POST", "/content/shop_product", map[string]any{"title": "Apron", "status": "published", "excerpt": "Linen",
		"body": nilda.TextBody("Washed linen."), "values": map[string]any{"sku": "AP-1"}})
	at := "/content/shop_product/" + made.ID
	source := c.must("PATCH", at, map[string]any{"version": 0, "title": "Linen apron"})

	c.refused(http.StatusUnprocessableEntity, "POST", at+"/translations/en", nil) // its own language, before it has any other
	de := c.must("POST", at+"/translations/de-AT", nil)
	if de.ID == made.ID || de.Locale != "de" || de.Status != "draft" || de.Version != 0 || de.PublishedAt != nil {
		t.Errorf("the translation: %+v", de)
	}
	if de.Title != "Linen apron" || de.Slug != source.Slug || de.Excerpt != "Linen" || de.Values["sku"] != "AP-1" ||
		nilda.BodyText(de.Body) != "Washed linen." {
		t.Errorf("the translation is not a copy: %+v", de)
	}
	for _, lang := range []string{"de", "DE", "en", "en-GB", "zz", "mul"} {
		c.refused(http.StatusUnprocessableEntity, "POST", at+"/translations/"+lang, nil)
	}
	deAt := "/content/shop_product/" + de.ID
	c.refused(http.StatusUnprocessableEntity, "POST", deAt+"/translations/en", nil) // the source is the group's English one
	c.must("POST", deAt+"/translations/fa", nil)
	c.refused(http.StatusUnprocessableEntity, "POST", at+"/translations/fa", nil)
	c.refused(http.StatusNotFound, "POST", "/content/page/"+made.ID+"/translations/fr", nil)

	c.must("PATCH", deAt, map[string]any{"version": 0, "title": "Leinenschürze", "status": "published"})
	if it := c.must("GET", at, nil); it.Version != 1 || it.Title != "Linen apron" {
		t.Errorf("the translation's edit reached its source: %+v", it)
	}
	if page, err := c.api.PageBySlug(context.Background(), source.Slug, ""); err != nil || page.ID != made.ID {
		t.Errorf("the slug both share answers %+v, %v; want the site's language", page, err)
	}
	c.must("PATCH", at, map[string]any{"version": 1, "status": "draft"})
	if page, err := c.api.PageBySlug(context.Background(), source.Slug, ""); apiStatus(err) != http.StatusNotFound {
		t.Errorf("only the German page is published, and the site's language answers %+v, %v; want a 404", page, err)
	}
	if err := c.api.Delete(context.Background(), deAt); err != nil {
		t.Fatal(err)
	}
	c.must("POST", at+"/translations/de", nil) // a deleted translation leaves its language free
}

// Core's DELETE answers 204 with no body, and the item is not found afterwards.
func TestSiteDeleteAnswersNoContent(t *testing.T) {
	site := NewSite()
	c, srv := newItemCaller(t, site)
	at := "/content/page/" + site.AddPage(SitePage{Title: "Cart"})
	req, _ := http.NewRequest("DELETE", srv.URL+at, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Errorf("DELETE answered %d, want 204", res.StatusCode)
	}
	c.refused(http.StatusNotFound, "GET", at, nil)
}

// A translation is a content write: without content.write it is refused.
func TestSiteTranslationNeedsContentWrite(t *testing.T) {
	site := NewSite()
	core, _, srv := site.Core("shop", nilda.CapContentRead)
	defer srv.Close()
	id := site.AddPage(SitePage{Title: "Cart"})
	if err := core.API().Post(context.Background(), "/content/page/"+id+"/translations/de", nil, nil); apiStatus(err) != http.StatusForbidden {
		t.Errorf("without content.write: %v, want 403", err)
	}
}
