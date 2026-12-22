package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// typedCall is one request a typed method sent, as Core's API receives it.
type typedCall struct {
	Method, Path, Query string
	Body                map[string]any
	Auth                string
	ContentType, Raw    string // the body as sent, for a request that is not JSON (a print's HTML)
}

// coreAPIStub answers each request with the canned body for its "METHOD /path" (the path below /api/rest/v1, or a
// full path for one outside it) and records what arrived.
func coreAPIStub(t *testing.T, answers map[string]string) (*API, *[]typedCall) {
	t.Helper()
	var calls []typedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := typedCall{Method: r.Method, Path: strings.TrimPrefix(r.URL.EscapedPath(), "/api/rest/v1"),
			Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), ContentType: r.Header.Get("Content-Type")}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if !strings.HasPrefix(c.ContentType, "application/json") {
				c.Raw = string(raw)
			} else if err := json.Unmarshal(raw, &c.Body); err != nil {
				t.Errorf("%s %s sent a body that is not a JSON object: %s", r.Method, r.URL.Path, raw)
			}
		}
		calls = append(calls, c)
		ans, ok := answers[r.Method+" "+c.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"no such route"}}`))
			return
		}
		if strings.HasPrefix(ans, "FILE ") {
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", "attachment; filename=guide.pdf")
			_, _ = w.Write([]byte(strings.TrimPrefix(ans, "FILE ")))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = w.Write([]byte(ans))
	}))
	t.Cleanup(srv.Close)
	return newAPI(srv.URL+"/api/rest/v1", "nlda_tok", nil), &calls
}

func onlyCall(t *testing.T, calls []typedCall, method, path, query string) typedCall {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("sent %d requests, want one: %+v", len(calls), calls)
	}
	c := calls[0]
	if c.Method != method || c.Path != path || c.Query != query {
		t.Errorf("sent %s %s?%s, want %s %s?%s", c.Method, c.Path, c.Query, method, path, query)
	}
	if c.Auth != "Bearer nlda_tok" {
		t.Errorf("the token did not ride the request: %q", c.Auth)
	}
	return c
}

func TestUserAndUsersReadCoresAccounts(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"GET /users/7c9e6679-7425-40de-944b-e07fc1f90ae7": `{"data":{"id":"7c9e6679-7425-40de-944b-e07fc1f90ae7",
			"email":"ana@example.com","display_name":"Ana","avatar_media_id":null,"status":"active",
			"email_verified_at":"2026-10-01T09:30:00.123456Z","last_login_at":null,"created_at":"2026-09-30T08:00:00Z",
			"updated_at":"2026-10-01T09:30:00Z","bio":null,"language":"fa","timezone":"Asia/Tehran","author_slug":null,
			"profile_public":false,"job_title":null,"location":null,"pronouns":null,"website":null,"social_links":null}}`,
		"GET /users": `{"data":[{"id":"u2","email":"new@example.com","status":"active","email_verified_at":null,
			"created_at":"2026-10-02T00:00:00Z"},{"id":"u1","email":"owner@example.com","status":"active",
			"email_verified_at":"2026-01-01T00:00:00Z","created_at":"2026-01-01T00:00:00Z"}]}`,
	})
	u, err := api.User(ctx, "7c9e6679-7425-40de-944b-e07fc1f90ae7")
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/users/7c9e6679-7425-40de-944b-e07fc1f90ae7", "")
	if u.Email != "ana@example.com" || u.DisplayName != "Ana" || u.Status != UserStatusActive || u.EmailVerifiedAt == nil ||
		u.EmailVerifiedAt.Day() != 1 || u.LastLoginAt != nil || u.Language != "fa" || u.Timezone != "Asia/Tehran" ||
		u.CreatedAt.IsZero() {
		t.Errorf("the account decoded as %+v", u)
	}

	*calls = nil
	list, err := api.Users(ctx, UserQuery{Role: "admin", Status: UserStatusActive, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/users", "limit=100&role=admin&status=active")
	if len(list) != 2 || list[1].Email != "owner@example.com" || list[0].EmailVerifiedAt != nil {
		t.Errorf("the list decoded as %+v", list)
	}

	*calls = nil
	_, err = api.User(ctx, "gone")
	var ae *APIError
	if !errors.As(err, &ae) || !ae.NotFound() {
		t.Errorf("an account Core does not have answered %v, want a 404", err)
	}
}

func TestSitePageAndBreadcrumbsReadTheStableAPI(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"GET /site": `{"data":{"title":"Santoor","description":"Instruments","base_url":"https://santoor.example",
			"locale":"de","timezone":"Europe/Vienna"}}`,
		"GET /pages/agb": `{"data":{"id":"p1","type":"page","title":"AGB","slug":"agb","body":{"root":{"type":"root",
			"children":[]}},"published_at":"2026-10-01T00:00:00Z","head_meta":{"title":"AGB","canonical":
			"https://santoor.example/agb","robots":"index,follow"},"locale":"de"}}`,
		"GET /breadcrumbs/c1": `{"data":[{"label":"Home","url":"/"},{"label":"Kettles","url":"/shop/kettles"},
			{"label":"Copper kettle","url":"/shop/kettles/copper"}]}`,
	})
	site, err := api.Site(ctx)
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/site", "")
	if site != (Site{Title: "Santoor", Description: "Instruments", BaseURL: "https://santoor.example", Locale: "de",
		Timezone: "Europe/Vienna"}) {
		t.Errorf("the site decoded as %+v", site)
	}

	*calls = nil
	page, err := api.PageBySlug(ctx, "/agb", "page")
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/pages/agb", "type=page")
	if page.ID != "p1" || page.Slug != "agb" || page.HeadMeta == nil || page.HeadMeta.Canonical != "https://santoor.example/agb" ||
		page.PublishedAt == nil || page.Locale != "de" || CheckBody(page.Body) != nil {
		t.Errorf("the page decoded as %+v", page)
	}

	*calls = nil
	crumbs, err := api.Breadcrumbs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/breadcrumbs/c1", "")
	if len(crumbs) != 3 || crumbs[2] != (Crumb{Label: "Copper kettle", URL: "/shop/kettles/copper"}) {
		t.Errorf("the trail decoded as %+v", crumbs)
	}
}

// TermContents sends ONE call per MaxTermsPerCall distinct ids — never one per term — in the order the ids were named,
// each id once, with the page asked of every term; and answers each term found by its id.
func TestTermContentsReadsManyTermsInFewCalls(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"GET /terms/content": `{"data":[{"term_id":"t1","total":41,"items":[{"id":"c1","type":"product","title":"Kettle",
			"slug":"kettle","status":"published"}]},{"term_id":"t2","total":0,"items":[]}]}`,
	})
	ids := []string{"t1", "t2"}
	for i := 3; len(ids) < MaxTermsPerCall+50; i++ {
		ids = append(ids, "t"+strconv.Itoa(i))
	}
	named := append(append([]string{}, ids...), "t1", "t2") // repeats are read once
	got, err := api.TermContents(ctx, named, TermContentQuery{Limit: 20, IncludeChildren: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 {
		t.Fatalf("%d distinct ids made %d calls, want 2", len(ids), len(*calls))
	}
	for i, want := range [][]string{ids[:MaxTermsPerCall], ids[MaxTermsPerCall:]} {
		c := (*calls)[i]
		if c.Method != "GET" || c.Path != "/terms/content" ||
			c.Query != "ids="+strings.Join(want, "%2C")+"&include_children=true&limit=20" {
			t.Errorf("call %d was %s %s?%s", i, c.Method, c.Path, c.Query)
		}
	}
	if len(got) != 2 || got["t1"].Total != 41 || len(got["t1"].Items) != 1 || got["t1"].Items[0].Slug != "kettle" ||
		got["t2"].Items == nil {
		t.Errorf("the answers decoded as %+v", got)
	}

	*calls = nil
	if got, err := api.TermContents(ctx, nil, TermContentQuery{}); err != nil || len(got) != 0 || got == nil || len(*calls) != 0 {
		t.Errorf("no ids: %v, %v and %d calls; want an empty map and no call", got, err, len(*calls))
	}
}

func TestTermsReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"GET /taxonomies/product_category/terms": `{"data":[{"id":"t1","taxonomy_id":"x1","name":"Kitchen","slug":"kitchen",
			"count":3},{"id":"t2","taxonomy_id":"x1","name":"Knives","slug":"knives","parent_id":"t1","count":1}]}`,
		"POST /taxonomies/product_category/terms": `{"data":{"id":"t9","taxonomy_id":"x1","name":"Tea","slug":"tea-2","count":0}}`,
		"GET /terms/t1/content": `{"data":[{"id":"c1","type":"product","title":"Kettle","slug":"kettle","status":"published"},
			{"id":"c2","type":"post","title":"News","slug":"news","status":"published"}],"meta":{"page":1,"size":0,"total":41}}`,
		"GET /content/product/c1/terms": `{"data":{"product_category":[{"id":"t1","taxonomy_id":"x1","name":"Kitchen",
			"slug":"kitchen","count":3}],"tag":[{"id":"g1","taxonomy_id":"x2","name":"Sale","slug":"sale","count":9}]}}`,
		"PUT /content/product/c1/terms": `{"data":{"ok":true}}`,
	})
	terms, err := api.TaxonomyTerms(ctx, "product_category", Paging{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/taxonomies/product_category/terms", "limit=200")
	if len(terms) != 2 || terms[1].ParentID != "t1" || terms[0].Count != 3 || terms[0].TaxonomyID != "x1" {
		t.Errorf("the terms decoded as %+v", terms)
	}

	*calls = nil
	made, err := api.CreateTerm(ctx, "product_category", NewTerm{Name: "Tea"})
	if err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, *calls, "POST", "/taxonomies/product_category/terms", "")
	if !reflect.DeepEqual(c.Body, map[string]any{"name": "Tea"}) {
		t.Errorf("the create sent %v; an absent parent must be absent (Core reads null as the top level, \"\" as no id)", c.Body)
	}
	if made.ID != "t9" || made.Slug != "tea-2" {
		t.Errorf("the created term decoded as %+v", made)
	}

	*calls = nil
	items, total, err := api.TermContent(ctx, "t1", TermContentQuery{Limit: 1000, IncludeChildren: true})
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/terms/t1/content", "include_children=true&limit=1000")
	if len(items) != 2 || items[0].Type != "product" || items[1].Status != "published" || total != 41 {
		t.Errorf("the term's items decoded as %+v (total %d)", items, total)
	}

	*calls = nil
	byTax, err := api.ContentTerms(ctx, "product", "c1")
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/content/product/c1/terms", "")
	if len(byTax["product_category"]) != 1 || byTax["tag"][0].Name != "Sale" {
		t.Errorf("the item's terms decoded as %+v", byTax)
	}

	// The merge: the tag a person gave the item stays, the shop's own taxonomy is replaced.
	*calls = nil
	if err := api.SetContentTerms(ctx, "product", "c1", "product_category", []string{"t9", "t2", "t9"}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || (*calls)[0].Method != "GET" || (*calls)[1].Method != "PUT" ||
		(*calls)[1].Path != "/content/product/c1/terms" {
		t.Fatalf("the merge sent %+v, want the read and then the PUT", *calls)
	}
	var sent []string
	for _, v := range (*calls)[1].Body["term_ids"].([]any) {
		sent = append(sent, v.(string))
	}
	sort.Strings(sent)
	if !reflect.DeepEqual(sent, []string{"g1", "t2", "t9"}) {
		t.Errorf("the PUT carried %v, want the new categories and the tag kept (t1 taken off, t9 once)", sent)
	}
}

// Core answers an item's terms by the STORED key, a slug: a taxonomy named as the manifest declares it matched none of
// them, so its own old terms went back with the new ones and nothing was ever taken off.
func TestSetContentTermsTakesTheDeclaredKey(t *testing.T) {
	api, calls := coreAPIStub(t, map[string]string{
		"GET /content/product/c1/terms": `{"data":{"acme-shop-brand":[{"id":"b1"}],"tag":[{"id":"g1"}]}}`,
		"PUT /content/product/c1/terms": `{"data":{"ok":true}}`,
	})
	for _, key := range []string{"acme_shop_brand", "acme-shop-brand"} {
		*calls = nil
		if err := api.SetContentTerms(context.Background(), "product", "c1", key, []string{"b2"}); err != nil {
			t.Fatal(err)
		}
		if got := (*calls)[len(*calls)-1].Body["term_ids"]; !reflect.DeepEqual(got, []any{"b2", "g1"}) {
			t.Errorf("%q sent %v, want the new brand and the tag: the old brand b1 is taken off", key, got)
		}
	}
}

func TestMenusReadsAndWrites(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"GET /menus": `{"data":[{"id":"m1","name":"Main","location":"primary"},{"id":"m2","name":"Footer","location":"footer"}]}`,
		"GET /menus/m2": `{"data":{"menu":{"id":"m2","name":"Footer","location":"footer"},"items":[{"id":"i1","type":"label",
			"label":"Legal","url":"","position":1,"mega":{"enabled":false},"children":[{"id":"i2","type":"url",
			"label":"Withdraw","url":"/withdraw","parent_id":"i1","position":1,"mega":{"enabled":false},"children":[]}]}]}}`,
		"POST /menus":          `{"data":{"id":"m3","name":"Footer","location":"footer"}}`,
		"POST /menus/m3/items": `{"data":{"id":"i9","type":"url","label":"Withdraw","url":"/withdraw","position":1,"children":null}}`,
	})
	menus, err := api.Menus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/menus", "")
	if len(menus) != 2 || menus[0].Location != MenuLocationPrimary || menus[1].Location != MenuLocationFooter {
		t.Errorf("the menus decoded as %+v", menus)
	}

	*calls = nil
	tree, err := api.Menu(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/menus/m2", "")
	if tree.Menu.Name != "Footer" || len(tree.Items) != 1 || tree.Items[0].Type != MenuItemLabel ||
		len(tree.Items[0].Children) != 1 || tree.Items[0].Children[0].URL != "/withdraw" ||
		tree.Items[0].Children[0].ParentID != "i1" {
		t.Errorf("the menu decoded as %+v", tree)
	}

	*calls = nil
	m, err := api.CreateMenu(ctx, "Footer", MenuLocationFooter)
	if err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, *calls, "POST", "/menus", "")
	if !reflect.DeepEqual(c.Body, map[string]any{"name": "Footer", "location": "footer"}) || m.ID != "m3" {
		t.Errorf("the create sent %v and decoded %+v", c.Body, m)
	}

	*calls = nil
	item, err := api.AddMenuItem(ctx, "m3", NewMenuItem{Type: MenuItemURL, Label: "Withdraw", URL: "/withdraw"})
	if err != nil {
		t.Fatal(err)
	}
	c = onlyCall(t, *calls, "POST", "/menus/m3/items", "")
	if !reflect.DeepEqual(c.Body, map[string]any{"type": "url", "label": "Withdraw", "url": "/withdraw"}) {
		t.Errorf("the item sent %v; an id it does not name must be absent (Core parses it as a uuid)", c.Body)
	}
	if item.ID != "i9" || item.Position != 1 {
		t.Errorf("the item decoded as %+v", item)
	}
}

func TestLayoutsPublishAndMedia(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"GET /layouts/holding": `{"data":[{"id":"p1","type":"page","slug":"cart","status":"published"},
			{"id":"p2","type":"page","slug":"cart-2","status":"draft"}]}`,
		"PUT /content/page/p2/layout": `{"data":{"content_id":"p2","written_to":"page","live":false,
			"last_edited_at":"2026-11-03T10:00:00.5Z"}}`,
		"POST /content/page/p2/publish": `{"data":{"status":"published","became_front_page":true}}`,
		"GET /media/f1": `{"data":{"id":"f1","filename":"guide.pdf","mime_type":"application/pdf","size_bytes":7,
			"alt_text":"","tags":[],"focal_x":0.5,"focal_y":0.5,"status":"ready","url":"/api/v1/media/f1/file?c=ab12",
			"created_at":"2026-10-01T00:00:00Z"}}`,
		"GET /media/f1/file": "FILE %PDF-1.",
		"PATCH /media/f1": `{"data":{"id":"f1","filename":"guide.pdf","private":true,
			"url":"/api/v1/media/f1/private-file"}}`,
	})
	holders, err := api.HoldingPages(ctx, WidgetCart)
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "GET", "/layouts/holding", "widget=cart")
	if len(holders) != 2 || holders[0] != (HoldingPage{ID: "p1", Type: "page", Slug: "cart", Status: "published"}) {
		t.Errorf("the holders decoded as %+v", holders)
	}

	*calls = nil
	tree := LayoutTree{Nodes: []LayoutNode{{ID: "shop-cart", Kind: LayoutSection, Children: []LayoutNode{{ID: "c",
		Kind: LayoutColumn, Children: []LayoutNode{{ID: "w", Kind: LayoutWidget, Widget: WidgetCart}}}}}}}
	w, err := api.SetLayout(ctx, "page", "p2", tree, "2026-11-03T09:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, *calls, "PUT", "/content/page/p2/layout", "")
	if c.Body["based_on"] != "2026-11-03T09:00:00Z" {
		t.Errorf("based_on was not sent: %v", c.Body)
	}
	var back struct {
		Tree LayoutTree `json:"tree"`
	}
	raw, _ := json.Marshal(c.Body)
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back.Tree, tree) {
		t.Errorf("the tree sent was %s", raw)
	}
	if w.WrittenTo != LayoutWrittenToPage || w.Live || w.LastEditedAt == "" || w.ContentID != "p2" {
		t.Errorf("the write decoded as %+v", w)
	}

	*calls = nil
	if _, err := api.SetLayout(ctx, "page", "p2", LayoutTree{}, ""); err != nil {
		t.Fatal(err)
	}
	if b := (*calls)[0].Body; b["based_on"] != nil || !reflect.DeepEqual(b["tree"], map[string]any{"nodes": []any{}}) {
		t.Errorf("an empty tree with no stamp sent %v, want {\"tree\":{\"nodes\":[]}}", b)
	}

	*calls = nil
	pub, err := api.PublishContent(ctx, "page", "p2")
	if err != nil {
		t.Fatal(err)
	}
	onlyCall(t, *calls, "POST", "/content/page/p2/publish", "")
	if pub.Status != "published" || !pub.BecameFrontPage {
		t.Errorf("the publish decoded as %+v", pub)
	}

	*calls = nil
	file, err := api.MediaFile(ctx, "f1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(file)
	_ = file.Close()
	if string(body) != "%PDF-1." || file.ContentType != "application/pdf" {
		t.Errorf("the file read as %q (%s)", body, file.ContentType)
	}
	if file.Item.Filename != "guide.pdf" || file.Size != 7 || file.Disposition != `attachment; filename=guide.pdf` {
		t.Errorf("the file came with %+v, want the item, its length and Core's attachment header", file)
	}
	if len(*calls) != 2 || (*calls)[0].Path != "/media/f1" || (*calls)[1].Path != "/media/f1/file" {
		t.Errorf("the file was fetched by %+v, want the item and then the API's own file route", *calls)
	}
	if (*calls)[1].Auth != "Bearer nlda_tok" {
		t.Error("the file was fetched without the plugin's token — a private file would not open")
	}

	*calls = nil
	item, err := api.SetMediaPrivate(ctx, "f1", true)
	if err != nil {
		t.Fatal(err)
	}
	pc := onlyCall(t, *calls, "PATCH", "/media/f1", "")
	if !reflect.DeepEqual(pc.Body, map[string]any{"private": true}) || !item.Private {
		t.Errorf("SetMediaPrivate sent %v and answered %+v, want {\"private\":true} and the private item", pc.Body, item)
	}
}

// MediaFile never fetches the address an item's url names: a url off Core's host is not followed, and the bytes come
// from the API's own file route either way.
func TestMediaFileNeverFollowsTheItemsURL(t *testing.T) {
	api, calls := coreAPIStub(t, map[string]string{
		"GET /media/f1":      `{"data":{"id":"f1","url":"https://images.example.com/x.jpg"}}`,
		"GET /media/f1/file": "FILE %PDF-1.",
	})
	f, err := api.MediaFile(context.Background(), "f1")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if len(*calls) != 2 || (*calls)[1].Path != "/media/f1/file" {
		t.Errorf("sent %+v, want the item and its file through the API", *calls)
	}
	if _, err := (*API)(nil).MediaFile(context.Background(), "f1"); err == nil {
		t.Error("a plugin with no API read a file")
	}
	if _, err := (*API)(nil).SetMediaPrivate(context.Background(), "f1", true); err == nil {
		t.Error("a plugin with no API changed a file")
	}
}

// ---- held to Core's source -----------------------------------------------------------------------------------

// jsonNames is every json field name a struct's tags name.
func jsonNames(v any) []string {
	rt := reflect.TypeOf(v)
	var out []string
	for i := 0; i < rt.NumField(); i++ {
		if name := regexp.MustCompile(`^[a-z0-9_]+`).FindString(rt.Field(i).Tag.Get("json")); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// coreStruct is the body of `type <name> struct {` in one of Core's files.
func coreStruct(t *testing.T, src, name, where string) string {
	t.Helper()
	return upTo(t, from(t, src, "type "+name+" struct {", where), "\n}", where+" "+name)
}

// Every route the typed client calls is one Core registers, under the scope the doc comment names.
func TestTheTypedRoutesAreCoresOwn(t *testing.T) {
	resources := coreSource(t, "internal", "api", "rest", "resources_core.go")
	crud := coreSource(t, "internal", "api", "rest", "crud.go")
	layouts := coreSource(t, "internal", "api", "rest", "layouts.go")
	stable := coreSource(t, "internal", "api", "stable", "handlers.go")
	media := coreSource(t, "internal", "media", "handlers.go")
	for _, r := range []struct{ src, where, route string }{
		{resources, "rest/resources_core.go", `g.GET("/users/:id", s.getUser)`},
		{resources, "rest/resources_core.go", `g.GET("/users", s.listUsers)`},
		{stable, "stable/handlers.go", `rg.GET("/site", h.site)`},
		{stable, "stable/handlers.go", `rg.GET("/pages/:slug", h.pageBySlug)`},
		{stable, "stable/handlers.go", `rg.GET("/breadcrumbs/:id", h.breadcrumbs)`},
		{resources, "rest/resources_core.go", `g.GET("/content/:type/:id/terms", s.getContentTerms)`},
		{resources, "rest/resources_core.go", `g.PUT("/content/:type/:id/terms", s.assignContentTerms)`},
		{resources, "rest/resources_core.go", `g.GET("/terms/:id/content", s.getTermContent)`},
		{resources, "rest/resources_core.go", `g.GET("/terms/content", s.getTermContents)`},
		{resources, "rest/resources_core.go", `g.GET("/taxonomies/:key/terms", s.listTerms)`},
		{resources, "rest/resources_core.go", `g.POST("/taxonomies/:key/terms", s.createTerm)`},
		{resources, "rest/resources_core.go", `g.GET("/menus", s.listMenus)`},
		{resources, "rest/resources_core.go", `g.GET("/menus/:id", s.getMenu)`},
		{resources, "rest/resources_core.go", `g.POST("/menus", s.createMenu)`},
		{resources, "rest/resources_core.go", `g.POST("/menus/:id/items", s.addMenuItem)`},
		{resources, "rest/resources_core.go", `g.GET("/media/:id", s.getMedia)`},
		{resources, "rest/resources_core.go", `g.GET("/media/:id/file", s.getMediaFile)`},
		{resources, "rest/resources_core.go", `g.PATCH("/media/:id", s.updateMedia)`},
		{layouts, "rest/layouts.go", `g.GET("/layouts/holding", s.layoutsHolding)`},
		{layouts, "rest/layouts.go", `g.PUT("/content/:type/:id/layout", s.putLayout)`},
		{crud, "rest/crud.go", `g.POST("/content/:type/:id/publish", s.publishContent)`},
		{media, "media/handlers.go", `m.GET("/:id/file", h.serveFile)`},
		{coreSource(t, "internal", "siteauditapi", "rest.go"), "siteauditapi/rest.go", `g.POST("/runs", func(c *gin.Context) {`},
		{coreSource(t, "internal", "siteauditapi", "rest.go"), "siteauditapi/rest.go", `g.GET("/runs/:id", func(c *gin.Context) {`},
		{coreSource(t, "internal", "siteauditapi", "rest.go"), "siteauditapi/rest.go", `rg.Group("/site-audit"`},
		{coreSource(t, "internal", "renderpdf", "rest.go"), "renderpdf/rest.go", `g.POST("/pdf", h.print)`},
		{coreSource(t, "internal", "renderpdf", "rest.go"), "renderpdf/rest.go", `rg.Group("/render"`},
	} {
		if !strings.Contains(r.src, r.route) {
			t.Errorf("Core's %s no longer registers %s", r.where, r.route)
		}
	}
	// The scopes each comment names: the handler's own requireScope call.
	for handler, scope := range map[string]string{
		"getUser": "ScopeReadUsers", "listUsers": "ScopeReadUsers",
		"getContentTerms": "ScopeReadTaxonomy", "assignContentTerms": "ScopeWriteTaxonomy",
		"getTermContent": "ScopeReadTaxonomy", "getTermContents": "ScopeReadTaxonomy", "listTerms": "ScopeReadTaxonomy", "createTerm": "ScopeWriteTaxonomy",
		"listMenus": "ScopeReadMenus", "getMenu": "ScopeReadMenus", "createMenu": "ScopeWriteMenus",
		"addMenuItem": "ScopeWriteMenus", "getMedia": "ScopeReadMedia", "getMediaFile": "ScopeReadMedia",
		"updateMedia": "ScopeWriteMedia",
	} {
		body := upTo(t, from(t, resources, "func (s *Server) "+handler+"(", "rest/resources_core.go"), "\n}",
			"rest/resources_core.go "+handler)
		if !strings.Contains(body, "apistandards."+scope) {
			t.Errorf("Core's %s no longer checks %s — the SDK's doc comment names it", handler, scope)
		}
	}
	// The two doors' scopes, and what a print is: the HTML as the body, the PDF as the answer.
	if !strings.Contains(coreSource(t, "internal", "siteauditapi", "rest.go"), "apistandards.ScopeReadSiteAudit") {
		t.Error("Core's site-audit routes no longer check ScopeReadSiteAudit — the SDK's doc comment names it")
	}
	pdf := coreSource(t, "internal", "renderpdf", "rest.go")
	if !strings.Contains(pdf, "apistandards.ScopeRenderPDF") || !strings.Contains(pdf, `c.Data(http.StatusOK, "application/pdf", pdf)`) ||
		!strings.Contains(pdf, "MaxHTMLBytes = 5 << 20") {
		t.Error("Core's print door no longer checks ScopeRenderPDF, answers application/pdf, or caps the document at 5 MiB")
	}
	// The layout and publish routes take the content scope from the method, on the content group.
	if !strings.Contains(crud, `g := root.Group("", apistandards.RequireContentScope())`) ||
		!strings.Contains(from(t, crud, `g := root.Group("", apistandards.RequireContentScope())`, "rest/crud.go"),
			"s.registerLayouts(g)") {
		t.Error("Core's layout and publish routes are no longer on the content-scope group")
	}
	// The plugin's API base is /api/rest/v1, where these routes are mounted, and the media file's address is Core's
	// /api/v1 (the one MediaFile fetches on Core's own host).
	if !strings.Contains(coreSource(t, "pkg", "config", "config.go"), `"http://127.0.0.1:%d/api/rest/v1"`) {
		t.Error("Core's plugin API base is no longer /api/rest/v1")
	}
	if !strings.Contains(coreSource(t, "internal", "media", "service.go"), `u := "/api/v1/media/" + id.String() + "/file"`) {
		t.Error("Core's media url is no longer /api/v1/media/{id}/file — MediaFile resolves it on Core's host")
	}
	// A private item's address is the signed-in library's, never the public file route (SetMediaPrivate's doc, the fake).
	if !strings.Contains(coreSource(t, "internal", "media", "service.go"), `"/api/v1/media/" + id.String() + "/private-file"`) {
		t.Error("Core's private media url is no longer /api/v1/media/{id}/private-file — the fake answers it")
	}
}

// Every json name a typed struct reads is one Core's handler writes.
func TestTheTypedShapesAreCores(t *testing.T) {
	user := coreStruct(t, coreSource(t, "internal", "user", "public.go"), "PublicUser", "core user/public.go")
	stableContract := coreSource(t, "internal", "api", "stable", "contract.go")
	discovery := coreSource(t, "internal", "api", "stable", "discovery.go")
	taxSvc := coreSource(t, "internal", "taxonomy", "service.go")
	menuSvc := coreSource(t, "internal", "menu", "service.go")
	plugLayout := coreSource(t, "internal", "pagebuilder", "pluginlayout.go")
	mediaSvc := coreSource(t, "internal", "media", "service.go")
	resources := coreSource(t, "internal", "api", "rest", "resources_core.go")
	crud := coreSource(t, "internal", "api", "rest", "crud.go")
	audit := coreSource(t, "internal", "siteauditapi", "siteaudit.go")
	for _, c := range []struct {
		name string
		ours any
		core string
	}{
		{"SiteAuditRun", SiteAuditRun{}, coreStruct(t, audit, "Run", "core siteauditapi/siteaudit.go")},
		{"SiteAuditSnapshot", SiteAuditSnapshot{}, coreStruct(t, audit, "Snapshot", "core siteauditapi/siteaudit.go")},
		{"SiteAuditSite", SiteAuditSite{}, coreStruct(t, audit, "Site", "core siteauditapi/siteaudit.go")},
		{"SiteAuditPages", SiteAuditPages{}, coreStruct(t, audit, "Pages", "core siteauditapi/siteaudit.go")},
		{"SiteAuditPage", SiteAuditPage{}, coreStruct(t, audit, "Page", "core siteauditapi/siteaudit.go")},
		{"SiteAuditSection", SiteAuditSection{}, coreStruct(t, audit, "Section", "core siteauditapi/siteaudit.go")},
		{"SiteAuditFinding", SiteAuditFinding{}, coreStruct(t, audit, "Finding", "core siteauditapi/siteaudit.go")},
		{"User", User{}, user},
		{"Site", Site{}, coreStruct(t, stableContract, "Site", "core stable/contract.go")},
		{"PublishedPage", PublishedPage{}, coreStruct(t, stableContract, "Page", "core stable/contract.go")},
		{"HeadMeta", HeadMeta{}, coreStruct(t, stableContract, "HeadMeta", "core stable/contract.go")},
		{"Crumb", Crumb{}, coreStruct(t, discovery, "Crumb", "core stable/discovery.go")},
		{"Term", Term{}, coreStruct(t, taxSvc, "Term", "core taxonomy/service.go")},
		{"NewTerm", NewTerm{}, coreStruct(t, taxSvc, "TermInput", "core taxonomy/service.go")},
		{"ContentRef", ContentRef{}, coreStruct(t, taxSvc, "ContentRef", "core taxonomy/service.go")},
		{"TermContentPage", TermContentPage{}, coreStruct(t, coreSource(t, "internal", "taxonomy", "query.go"), "TermContent",
			"core taxonomy/query.go")},
		{"Menu", Menu{}, coreStruct(t, menuSvc, "Menu", "core menu/service.go")},
		{"MenuItem", MenuItem{}, coreStruct(t, menuSvc, "MenuItem", "core menu/service.go")},
		{"NewMenuItem", NewMenuItem{}, coreStruct(t, menuSvc, "MenuItemInput", "core menu/service.go")},
		{"HoldingPage", HoldingPage{}, coreStruct(t, plugLayout, "WidgetHolder", "core pagebuilder/pluginlayout.go")},
		{"LayoutWrite", LayoutWrite{}, coreStruct(t, plugLayout, "LayoutWrite", "core pagebuilder/pluginlayout.go")},
		{"MediaItem", MediaItem{}, coreStruct(t, mediaSvc, "Media", "core media/service.go")},
		{"MediaParent", MediaParent{}, coreStruct(t, coreSource(t, "internal", "media", "words.go"), "Parent",
			"core media/words.go")},
		// The two answers built in the handler itself: the menu read and the publish.
		{"MenuTree", MenuTree{}, upTo(t, from(t, resources, "func (s *Server) getMenu(", "rest/resources_core.go"), "\n}",
			"rest/resources_core.go getMenu")},
		{"PublishResult", PublishResult{}, upTo(t, from(t, crud, "func (s *Server) publishContent(", "rest/crud.go"), "\n}",
			"rest/crud.go publishContent")},
	} {
		for _, name := range jsonNames(c.ours) {
			if !regexp.MustCompile(`"` + name + `[",]`).MatchString(c.core) {
				t.Errorf("%s reads %q, which Core's answer does not carry", c.name, name)
			}
		}
	}
	// The terms of an item are keyed by taxonomy; the term content's total rides meta; the menu create's body.
	if !strings.Contains(coreSource(t, "internal", "taxonomy", "query.go"),
		"func (s *Service) TermsForContent(ctx context.Context, contentID uuid.UUID) (map[string][]Term, error)") {
		t.Error("Core's item terms are no longer a map of taxonomy key to terms")
	}
	if !strings.Contains(resources, "Envelope{Data: items, Meta: &Meta{Page: (offset / limit) + 1, Total: total}}") {
		t.Error("Core's term content no longer carries its total in meta")
	}
	if !strings.Contains(coreSource(t, "internal", "taxonomy", "query.go"),
		"const MaxTermsPerBatch = "+strconv.Itoa(MaxTermsPerCall)+"\n") {
		t.Errorf("Core's batch term read no longer takes %d terms a call — MaxTermsPerCall is Core's bound", MaxTermsPerCall)
	}
	if !regexp.MustCompile(`TermIDs \[\]uuid\.UUID +` + "`" + `json:"term_ids"`).MatchString(resources) {
		t.Error("Core's term PUT no longer reads term_ids")
	}
	body := coreStruct(t, resources, "menuBody", "core rest/resources_core.go")
	for _, f := range []string{`json:"name"`, `json:"location"`} {
		if !strings.Contains(body, f) {
			t.Errorf("Core's menu create no longer reads %s", f)
		}
	}
	put := coreStruct(t, coreSource(t, "internal", "api", "rest", "layouts.go"), "putLayoutReq", "core rest/layouts.go")
	for _, f := range []string{`json:"tree"`, `json:"based_on"`} {
		if !strings.Contains(put, f) {
			t.Errorf("Core's layout PUT no longer reads %s", f)
		}
	}
}

// The other direction: every json name Core's struct writes (or, for an input, reads) is one the SDK's type carries,
// so a field Core adds is not silently dropped on the plugin's side. TestTheTypedShapesAreCores only proves the SDK
// reads nothing Core does not send, which let Core's page_where go unread and, before this guard covered every shape,
// a user's profile, a term's image, a menu entry's icon and badge, and a media item's tags, focal point and
// placeholder flag. A name Core sends that the SDK leaves out on purpose is in notCarried, with the reason; a gap not
// yet closed is in pendingShapeFields, which may only shrink.
func TestTheTypedShapesCarryEverythingCoreSends(t *testing.T) {
	audit := coreSource(t, "internal", "siteauditapi", "siteaudit.go")
	stable := coreSource(t, "internal", "api", "stable", "contract.go")
	taxSvc := coreSource(t, "internal", "taxonomy", "service.go")
	menuSvc := coreSource(t, "internal", "menu", "service.go")
	plugLayout := coreSource(t, "internal", "pagebuilder", "pluginlayout.go")
	mediaSvc := coreSource(t, "internal", "media", "service.go")
	resources := coreSource(t, "internal", "api", "rest", "resources_core.go")
	crud := coreSource(t, "internal", "api", "rest", "crud.go")
	sa := func(name string) string { return coreStruct(t, audit, name, "core siteauditapi/siteaudit.go") }
	tagged := regexp.MustCompile("json:\"([a-zA-Z0-9_]+)")
	// A struct's names are its json tags; an answer built in the handler is the keys of its gin.H and data[...].
	built := regexp.MustCompile(`"([a-z_]+)": |data\["([a-z_]+)"\] =`)
	type shape struct {
		core string // the struct's source, or the handler's body
		ours any
	}
	shapes := []shape{
		{sa("Run"), SiteAuditRun{}}, {sa("Snapshot"), SiteAuditSnapshot{}}, {sa("Site"), SiteAuditSite{}},
		{sa("Pages"), SiteAuditPages{}}, {sa("Page"), SiteAuditPage{}}, {sa("Section"), SiteAuditSection{}},
		{sa("Finding"), SiteAuditFinding{}},
		{coreStruct(t, coreSource(t, "internal", "user", "public.go"), "PublicUser", "core user/public.go"), User{}},
		{coreStruct(t, stable, "Site", "core stable/contract.go"), Site{}},
		{coreStruct(t, stable, "Page", "core stable/contract.go"), PublishedPage{}},
		{coreStruct(t, stable, "HeadMeta", "core stable/contract.go"), HeadMeta{}},
		{coreStruct(t, coreSource(t, "internal", "api", "stable", "discovery.go"), "Crumb", "core stable/discovery.go"), Crumb{}},
		{coreStruct(t, taxSvc, "Term", "core taxonomy/service.go"), Term{}},
		{coreStruct(t, taxSvc, "TermInput", "core taxonomy/service.go"), NewTerm{}},
		{coreStruct(t, taxSvc, "ContentRef", "core taxonomy/service.go"), ContentRef{}},
		{coreStruct(t, coreSource(t, "internal", "taxonomy", "query.go"), "TermContent", "core taxonomy/query.go"),
			TermContentPage{}},
		{coreStruct(t, menuSvc, "Menu", "core menu/service.go"), Menu{}},
		{coreStruct(t, menuSvc, "MenuItem", "core menu/service.go"), MenuItem{}},
		{coreStruct(t, menuSvc, "MenuItemInput", "core menu/service.go"), NewMenuItem{}},
		{coreStruct(t, plugLayout, "WidgetHolder", "core pagebuilder/pluginlayout.go"), HoldingPage{}},
		{coreStruct(t, plugLayout, "LayoutWrite", "core pagebuilder/pluginlayout.go"), LayoutWrite{}},
		{coreStruct(t, mediaSvc, "Media", "core media/service.go"), MediaItem{}},
		{coreStruct(t, coreSource(t, "internal", "media", "words.go"), "Parent", "core media/words.go"), MediaParent{}},
		{upTo(t, from(t, resources, "func (s *Server) getMenu(", "rest/resources_core.go"), "\n}",
			"rest/resources_core.go getMenu"), MenuTree{}},
		{upTo(t, from(t, crud, "func (s *Server) publishContent(", "rest/crud.go"), "\n}", "rest/crud.go publishContent"),
			PublishResult{}},
	}
	// Left out on purpose. Each reason is why a plugin is better off without the field than with it.
	notCarried := map[string]string{
		"User.social_links": "Core's column is raw JSON held as []byte, which encoding/json writes as base64 — a string " +
			"no plugin can read as links; carry it once Core sends it as JSON",
	}
	// Not yet carried: each is a nested shape of Core's own that needs its own SDK type and its own guard. This list
	// may only shrink — an entry the SDK now carries fails below until it is taken off.
	pendingShapeFields := map[string]string{
		"MenuItem.mega":          "Core's MegaConfig (a panel's columns and featured content) needs a typed mirror",
		"MenuItem.visibility":    "Core's Visibility (who and where an entry shows) needs a typed mirror",
		"NewMenuItem.mega":       "as MenuItem.mega: an entry added through the SDK has no panel",
		"NewMenuItem.visibility": "as MenuItem.visibility: an entry added through the SDK shows to everyone",
		"MediaItem.derivatives":  "Core's Derivative (each resized variant's width, format and url) needs a typed mirror",
		"MediaItem.credit":       "Core's Credit (a sample photo's author and provider) needs a typed mirror",
		"MediaItem.ai_generated": "Core's aiprovenance.Record (which capability drew it, and when) needs a typed mirror",
	}
	const pendingAtMost = 7 // lower it with the list; never raise it
	if len(pendingShapeFields) > pendingAtMost {
		t.Errorf("pendingShapeFields has %d entries; it may only shrink (at most %d)", len(pendingShapeFields), pendingAtMost)
	}
	seen := map[string]bool{}
	for _, s := range shapes {
		ours := "," + strings.Join(jsonNames(s.ours), ",") + ","
		typ := strings.TrimPrefix(fmt.Sprintf("%T", s.ours), "nilda.")
		var names []string
		for _, m := range tagged.FindAllStringSubmatch(s.core, -1) {
			names = append(names, m[1])
		}
		if len(names) == 0 {
			for _, m := range built.FindAllStringSubmatch(s.core, -1) {
				names = append(names, m[1]+m[2])
			}
		}
		if len(names) == 0 {
			t.Errorf("found no json names in Core's source for %s — repoint the guard", typ)
		}
		for _, n := range names {
			key := typ + "." + n
			_, ignored := notCarried[key]
			_, pending := pendingShapeFields[key]
			carried := strings.Contains(ours, ","+n+",")
			seen[key] = true
			switch {
			case carried && (ignored || pending):
				t.Errorf("%s is carried now: take it off notCarried/pendingShapeFields", key)
			case !carried && !ignored && !pending:
				t.Errorf("Core sends %q, which the SDK's %s does not carry — add the field, or list it with a reason", n, typ)
			}
		}
	}
	for _, list := range []map[string]string{notCarried, pendingShapeFields} {
		for key := range list {
			if !seen[key] {
				t.Errorf("%s is listed, but Core's shape no longer has it: take it off the list", key)
			}
		}
	}
	// page_where is per page URL, a sentence each, as Core keys it.
	if !regexp.MustCompile(`PageWhere +map\[string\]string +` + "`" + `json:"page_where,omitempty"`).MatchString(audit) {
		t.Error("Core's Finding no longer carries page_where as a map of page URL to sentence — repoint SiteAuditFinding.PageWhere")
	}
}

// The constants are Core's own words.
func TestTheTypedConstantsAreCores(t *testing.T) {
	menus := coreSource(t, "internal", "menu", "menus.go")
	want := `var Locations = []string{"` + strings.Join([]string{MenuLocationPrimary, MenuLocationFooter,
		MenuLocationMobile, MenuLocationSocial}, `", "`) + `"}`
	if !strings.Contains(menus, want) {
		t.Errorf("Core's menu locations are not %s", want)
	}
	svc := coreSource(t, "internal", "menu", "service.go")
	for core, ours := range map[string]string{"TypeContent": MenuItemContent, "TypeTerm": MenuItemTerm,
		"TypeURL": MenuItemURL, "TypeHome": MenuItemHome, "TypeLabel": MenuItemLabel} {
		if !regexp.MustCompile(core + ` += "` + ours + `"`).MatchString(svc) {
			t.Errorf("Core's %s is not %q", core, ours)
		}
	}
	layout := coreSource(t, "internal", "pagebuilder", "pluginlayout.go")
	for _, c := range []string{`LayoutWrittenToPage           = "` + LayoutWrittenToPage + `"`,
		`LayoutWrittenToWorkingVersion = "` + LayoutWrittenToWorkingVersion + `"`} {
		if !strings.Contains(layout, c) {
			t.Errorf("Core's layout write no longer answers %s", c)
		}
	}
	check := coreSource(t, "migrations", "0113_users_status_check.up.sql")
	want = `CHECK (status IN ('` + strings.Join([]string{UserStatusActive, UserStatusSuspended, UserStatusPending,
		UserStatusBanned}, `', '`) + `'))`
	if !strings.Contains(check, want) {
		t.Errorf("Core's account statuses are not %s", want)
	}
}

// AN ID THAT IS "." OR ".." NEVER LEAVES THE PLUGIN (the 2026-11-16 hunt, finding 5). url.PathEscape escapes neither
// dot, so User(ctx, "..") asked for GET /users/.., which resolves to /users — another route than the one row the call
// names — and a write aimed at one row aimed at its collection. The stub answers every route, so before the guard each
// of these reached it.
func TestADotSegmentIDNeverReachesCore(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{"..", ".", "../admin", `..\admin`, "x/../../admin"} {
		api, calls := coreAPIStub(t, map[string]string{})
		var errs []error
		_, err := api.User(ctx, id)
		errs = append(errs, err)
		_, err = api.Media(ctx, id)
		errs = append(errs, err)
		_, err = api.MediaFile(ctx, id)
		errs = append(errs, err)
		_, err = api.SetMediaPrivate(ctx, id, true)
		errs = append(errs, err)
		_, err = api.Menu(ctx, id)
		errs = append(errs, err)
		_, err = api.Breadcrumbs(ctx, id)
		errs = append(errs, err)
		_, err = api.PublishContent(ctx, "post", id)
		errs = append(errs, err)
		_, err = api.PublishContent(ctx, id, "abc")
		errs = append(errs, err)
		_, err = api.CreateTerm(ctx, id, NewTerm{Name: "x"})
		errs = append(errs, err)
		_, err = api.PageBySlug(ctx, id, "")
		errs = append(errs, err)
		_, err = api.SiteAuditRun(ctx, id)
		errs = append(errs, err)
		// A plugin's own call, built the way core.go's own example builds one, meets the same guard.
		errs = append(errs, api.Get(ctx, "/pages/"+url.PathEscape(id), nil, nil))
		errs = append(errs, api.Delete(ctx, "/content/post/"+url.PathEscape(id)))
		_, err = api.Do(ctx, http.MethodGet, "/users/"+url.PathEscape(id), nil)
		errs = append(errs, err)
		for i, err := range errs {
			if err == nil || !strings.Contains(err.Error(), "path segment") {
				t.Errorf("id %q, call %d: %v; want the dot-segment refusal", id, i, err)
			}
		}
		if len(*calls) != 0 {
			t.Errorf("id %q reached Core: %+v", id, *calls)
		}
	}

	// A path a plugin escaped itself is read as Core's server reads it: decoded once.
	api, calls := coreAPIStub(t, map[string]string{})
	for _, path := range []string{"/users/%2e%2e", "/users/%2E.", "/pages/..%2Fadmin", "/pages/a%2F..%2F..%2Fadmin",
		"/users/../admin?x=1", "/./users"} {
		if err := api.Get(ctx, path, nil, nil); err == nil || !strings.Contains(err.Error(), "path segment") {
			t.Errorf("Get(%q): %v; want the dot-segment refusal", path, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("an escaped dot segment reached Core: %+v", *calls)
	}

	// What is not a dot segment still goes: dots inside a name, three dots, a nested page's escaped slash.
	api, calls = coreAPIStub(t, map[string]string{
		"GET /users/a..b": `{"data":{"id":"a..b"}}`, "GET /users/...": `{"data":{"id":"..."}}`,
		"GET /pages/parent%2Fchild": `{"data":{"id":"p"}}`, "GET /users/.hidden": `{"data":{"id":".hidden"}}`,
		// A raw id that LOOKS escaped is escaped again (%252e%252e): one decode leaves "%2e%2e", not a dot segment.
		"GET /users/%252e%252e": `{"data":{"id":"%2e%2e"}}`,
	})
	for _, id := range []string{"a..b", "...", ".hidden", "%2e%2e"} {
		if u, err := api.User(ctx, id); err != nil || u.ID != id {
			t.Errorf("User(%q) = %+v, %v", id, u, err)
		}
	}
	if _, err := api.PageBySlug(ctx, "/parent/child/", ""); err != nil {
		t.Errorf("a nested slug was refused: %v", err)
	}
	if len(*calls) != 5 {
		t.Errorf("calls = %+v", *calls)
	}
}

func TestSiteAuditStartsOneRunAndReadsIt(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{
		"POST /site-audit/runs": `{"data":{"id":"r1","status":"running"}}`,
		"GET /site-audit/runs/r1": `{"data":{"id":"r1","status":"done","snapshot":{"lang":"en",
			"site":{"name":"Shop","address":"https://shop.example","language":"en","languages":["en","de"],"logo_url":""},
			"pages":{"checked":[{"url":"/","title":"Home"}],"not_checked":[],"total":3,"skipped":2,"cap":1},
			"sections":{"speed":{"pages_checked":1,"pages_with_error":0,"findings":[],"collecting":false,"p75":{"lcp":2100.5}},
				"seo":{"pages_checked":1,"pages_with_error":1,"findings":[{"key":"meta.description.missing","severity":"warning",
				"title":"No description","translated":true,"urls":["/"],"page_titles":{"/":"Home"}}]},
				"links":{"pages_checked":1,"pages_with_error":1,"findings":[{"key":"links.broken","severity":"error","title":"Broken link",
				"target":"/gone","translated":true,"urls":["/"],"page_where":{"/":"in the custom field hero_link"}}],
				"scanned_at":"2026-12-01T10:00:00Z"}}},
			"next_start_after":"2026-12-12T10:00:00Z"}}`,
	})
	started, err := api.StartSiteAudit(ctx)
	if err != nil || started.ID != "r1" || started.Status != "running" || started.Snapshot != nil {
		t.Fatalf("StartSiteAudit = %+v, %v", started, err)
	}
	run, err := api.SiteAuditRun(ctx, "r1")
	if err != nil || run.Status != "done" || run.Snapshot == nil || run.NextStartAfter == nil {
		t.Fatalf("SiteAuditRun = %+v, %v", run, err)
	}
	snap := run.Snapshot
	if snap.Site.Name != "Shop" || snap.Pages.Skipped != 2 || len(snap.Pages.Checked) != 1 || snap.Pages.Checked[0].Title != "Home" {
		t.Errorf("snapshot = %+v", snap)
	}
	speed, seo, links := snap.Sections["speed"], snap.Sections["seo"], snap.Sections["links"]
	if speed.Collecting == nil || *speed.Collecting || speed.P75["lcp"] != 2100.5 {
		t.Errorf("speed = %+v", speed)
	}
	if f := seo.Findings[0]; f.Key != "meta.description.missing" || !f.Translated || f.URLs[0] != "/" || f.PageTitles["/"] != "Home" {
		t.Errorf("finding = %+v", f)
	}
	if links.ScannedAt == nil || links.ScannedAt.Year() != 2026 || links.Findings[0].PageWhere["/"] != "in the custom field hero_link" {
		t.Errorf("links = %+v", links)
	}
	if len(*calls) != 2 || (*calls)[0].Method != "POST" || (*calls)[0].Path != "/site-audit/runs" ||
		(*calls)[1].Path != "/site-audit/runs/r1" || (*calls)[1].Auth != "Bearer nlda_tok" {
		t.Errorf("calls = %+v", *calls)
	}
	var none *API
	if _, err := none.StartSiteAudit(ctx); err == nil {
		t.Error("a plugin with no API started a run")
	}
	if _, err := none.SiteAuditRun(ctx, "r1"); err == nil {
		t.Error("a plugin with no API read a run")
	}
}

func TestRenderPDFSendsTheHTMLAndReturnsTheBytes(t *testing.T) {
	ctx := context.Background()
	api, calls := coreAPIStub(t, map[string]string{"POST /render/pdf": "FILE %PDF-1.7 bytes"})
	html := "<html><body dir=\"rtl\"><p>گزارش</p></body></html>"
	pdf, err := api.RenderPDF(ctx, html)
	if err != nil || string(pdf) != "%PDF-1.7 bytes" {
		t.Fatalf("RenderPDF = %q, %v", pdf, err)
	}
	c := (*calls)[0]
	if len(*calls) != 1 || c.Method != "POST" || c.Path != "/render/pdf" || c.Raw != html ||
		!strings.HasPrefix(c.ContentType, "text/html") || c.Auth != "Bearer nlda_tok" {
		t.Errorf("calls = %+v", *calls)
	}
	// Core's refusal comes back as it is: an *APIError, not a PDF of the error.
	refused, _ := coreAPIStub(t, map[string]string{})
	if got, err := refused.RenderPDF(ctx, "<p>x</p>"); err == nil || got != nil {
		t.Errorf("a refused print answered %q, %v", got, err)
	} else if ae := (*APIError)(nil); !errors.As(err, &ae) || ae.Status != http.StatusNotFound {
		t.Errorf("err = %v; want an *APIError", err)
	}
	var none *API
	if _, err := none.RenderPDF(ctx, "<p>x</p>"); err == nil {
		t.Error("a plugin with no API printed")
	}
}
