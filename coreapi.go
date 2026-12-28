package nilda

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CORE'S OWN RESOURCES, TYPED. Every route below is one of Core's REST API (/api/rest/v1, the address Init hands the
// plugin), answering {"data": …}; the structs carry only fields Core's handlers really return, under Core's names
// (coreapi_test.go holds each to Core's source when Core is beside the SDK). A plugin used to call these through the
// untyped Get/Post/JSON and decode into structs it wrote itself — Core's JSON shapes copied by hand, which nothing told
// it when they moved. A non-2xx answer is an *APIError, as from JSON; each method's comment names the capability whose
// scope Core checks (a call without it is a 403 — APIError.Forbidden).

// ---- users (users.read) ----------------------------------------------------------------------------------------

// User is an account as Core's API shows it (Core's user.PublicUser, read-only over the API: no password, no reason
// for a suspension).
type User struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	// Status is UserStatusActive, UserStatusPending, UserStatusSuspended or UserStatusBanned.
	Status string `json:"status"`
	// EmailVerifiedAt is when the account confirmed its address; nil while it has not — an address nobody has
	// confirmed is one the account's holder may only have typed.
	EmailVerifiedAt *time.Time `json:"email_verified_at"`
	LastLoginAt     *time.Time `json:"last_login_at"`
	// Language is the account's own choice of language ("" for the site's).
	Language  string    `json:"language"`
	Timezone  string    `json:"timezone"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Roles are the role names the account holds. Core sends them only where its own admin list does; elsewhere nil.
	Roles []string `json:"roles,omitempty"`
	// AvatarMediaID is the media item of the account's picture; "" for none.
	AvatarMediaID string `json:"avatar_media_id"`
	// The author profile: what the site may show of this person on an author page. Each is "" when not filled in.
	// ProfilePublic is whether the account chose to have that page at all; a plugin showing these elsewhere should
	// honour it the same way.
	Bio           string `json:"bio"`
	AuthorSlug    string `json:"author_slug"`
	ProfilePublic bool   `json:"profile_public"`
	JobTitle      string `json:"job_title"`
	Location      string `json:"location"`
	Pronouns      string `json:"pronouns"`
	Website       string `json:"website"`
}

// An account's status (Core's users_status_check).
const (
	UserStatusActive    = "active"
	UserStatusPending   = "pending"
	UserStatusSuspended = "suspended"
	UserStatusBanned    = "banned"
)

// UserQuery narrows Users. An empty field is any.
type UserQuery struct {
	// Role is a role's name ("admin", "editor", …): only accounts holding it.
	Role string
	// Status is one of the UserStatus… values.
	Status string
	// Limit is at most 100 (Core's bound); 0 is Core's default page of 20. Offset skips that many.
	Limit, Offset int
}

// User reads one account — GET /users/{id}, `users.read`. An account Core does not have (or has erased) is a 404
// (APIError.NotFound): the one answer that means it is gone; any other error says nothing about whether it exists.
func (a *API) User(ctx context.Context, id string) (User, error) {
	var out struct {
		Data User `json:"data"`
	}
	if err := a.Get(ctx, "/users/"+url.PathEscape(id), nil, &out); err != nil {
		return User{}, err
	}
	return out.Data, nil
}

// Users lists accounts, newest first — GET /users?role=&status=&limit=&offset=, `users.read`.
func (a *API) Users(ctx context.Context, q UserQuery) ([]User, error) {
	query := url.Values{}
	if q.Role != "" {
		query.Set("role", q.Role)
	}
	if q.Status != "" {
		query.Set("status", q.Status)
	}
	setPaging(query, q.Limit, q.Offset)
	var out struct {
		Data []User `json:"data"`
	}
	if err := a.Get(ctx, "/users", query, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// ---- the site and its published pages (no capability: Core's public reads) -------------------------------------

// Site is the site's own settings as Core's stable API answers them.
type Site struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	// BaseURL is the site's public address, "https://example.com" — what a link in a mail or a feed is built on.
	BaseURL string `json:"base_url"`
	// Locale is the site's language; Timezone the IANA zone its owner set ("" is UTC).
	Locale   string `json:"locale"`
	Timezone string `json:"timezone"`
}

// Site reads the site's settings — GET /site, no capability (a public read).
func (a *API) Site(ctx context.Context) (Site, error) {
	var out struct {
		Data Site `json:"data"`
	}
	if err := a.Get(ctx, "/site", nil, &out); err != nil {
		return Site{}, err
	}
	return out.Data, nil
}

// PublishedPage is a published content item in full, as Core's stable API answers it.
type PublishedPage struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	Slug  string `json:"slug"`
	// Excerpt is "" when the item has none.
	Excerpt string `json:"excerpt,omitempty"`
	// Body is the stored Lexical document (BodyText reads it as plain text).
	Body        json.RawMessage `json:"body,omitempty"`
	PublishedAt *time.Time      `json:"published_at,omitempty"`
	AuthorID    string          `json:"author_id,omitempty"`
	// Values are the item's custom-field values, by field name.
	Values map[string]any `json:"values,omitempty"`
	// HeadMeta is the SEO head Core resolved for the page; nil when it resolved none.
	HeadMeta *HeadMeta `json:"head_meta,omitempty"`
	Locale   string    `json:"locale"`
}

// HeadMeta is the head Core writes for a page: its canonical address, robots rule and social cards. An empty field is
// one Core resolved nothing for.
type HeadMeta struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	// Canonical is the page's own address as Core states it — the one to link to.
	Canonical          string `json:"canonical,omitempty"`
	Robots             string `json:"robots,omitempty"`
	OGType             string `json:"og_type,omitempty"`
	OGTitle            string `json:"og_title,omitempty"`
	OGDescription      string `json:"og_description,omitempty"`
	OGImage            string `json:"og_image,omitempty"`
	OGURL              string `json:"og_url,omitempty"`
	TwitterCard        string `json:"twitter_card,omitempty"`
	TwitterTitle       string `json:"twitter_title,omitempty"`
	TwitterDescription string `json:"twitter_description,omitempty"`
	TwitterImage       string `json:"twitter_image,omitempty"`
}

// PageBySlug reads the PUBLISHED item at slug — GET /pages/{slug}?type=, no capability. contentType ("page") narrows
// the lookup, "" is any type. A slug nothing published answers is a 404: a draft is not found here, and neither is a page
// in another language than the site's default (read that one with Get and ?locale=).
func (a *API) PageBySlug(ctx context.Context, slug, contentType string) (PublishedPage, error) {
	query := url.Values{}
	if contentType != "" {
		query.Set("type", contentType)
	}
	var out struct {
		Data PublishedPage `json:"data"`
	}
	if err := a.Get(ctx, "/pages/"+url.PathEscape(strings.Trim(slug, "/")), query, &out); err != nil {
		return PublishedPage{}, err
	}
	return out.Data, nil
}

// Crumb is one step of a content item's breadcrumb trail: its words and its address on the site.
type Crumb struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Breadcrumbs reads a content item's trail, the site's home first and the item itself last — GET /breadcrumbs/{id},
// no capability. The last crumb's URL is the item's address on the site, by the site's permalink settings (a crumb
// whose address Core cannot build is left out). A 404 when Core has no trail for it.
func (a *API) Breadcrumbs(ctx context.Context, contentID string) ([]Crumb, error) {
	var out struct {
		Data []Crumb `json:"data"`
	}
	if err := a.Get(ctx, "/breadcrumbs/"+url.PathEscape(contentID), nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// ---- taxonomies and terms (taxonomy.read / taxonomy.write) -----------------------------------------------------

// Term is one term of a taxonomy (a category, a tag, a plugin's own vocabulary).
type Term struct {
	ID         string `json:"id"`
	TaxonomyID string `json:"taxonomy_id"`
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	// ParentID is the term above it in a hierarchical taxonomy; "" at the top.
	ParentID    string `json:"parent_id,omitempty"`
	Description string `json:"description,omitempty"`
	// ImageMediaID is the media item the term's archive shows; "" for none.
	ImageMediaID string `json:"image_media_id,omitempty"`
	// Count is how many items carry it.
	Count int `json:"count"`
}

// NewTerm is a term to create. Slug is derived from Name when empty, and made unique within the taxonomy by Core.
type NewTerm struct {
	Name         string `json:"name"`
	Slug         string `json:"slug,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	Description  string `json:"description,omitempty"`
	ImageMediaID string `json:"image_media_id,omitempty"`
	// Meta is the term's own key/value data, each value stored as its JSON.
	Meta map[string]any `json:"meta,omitempty"`
}

// Paging is one page of a list: Limit at most 100 (0 is Core's default of 20), Offset at most 10,000.
type Paging struct {
	Limit, Offset int
}

// ContentRef is a content item a term lists: who it is, not its body.
type ContentRef struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Title  string `json:"title"`
	Slug   string `json:"slug"`
	Status string `json:"status"`
}

// TermContentQuery is one page of a term's items; IncludeChildren also lists what is filed under the term's
// descendants (a parent category showing its subcategories' products).
type TermContentQuery struct {
	Limit, Offset   int
	IncludeChildren bool
}

// TaxonomyTerms lists a taxonomy's terms by name — GET /taxonomies/{key}/terms?limit=&offset=, `taxonomy.read`.
func (a *API) TaxonomyTerms(ctx context.Context, taxonomy string, p Paging) ([]Term, error) {
	query := url.Values{}
	setPaging(query, p.Limit, p.Offset)
	var out struct {
		Data []Term `json:"data"`
	}
	if err := a.Get(ctx, "/taxonomies/"+url.PathEscape(taxonomy)+"/terms", query, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// CreateTerm adds a term to a taxonomy — POST /taxonomies/{key}/terms, `taxonomy.write` — and answers it as Core made
// it (its id and the slug Core gave it).
func (a *API) CreateTerm(ctx context.Context, taxonomy string, in NewTerm) (Term, error) {
	var out struct {
		Data Term `json:"data"`
	}
	if err := a.Post(ctx, "/taxonomies/"+url.PathEscape(taxonomy)+"/terms", in, &out); err != nil {
		return Term{}, err
	}
	return out.Data, nil
}

// TermContent lists the PUBLISHED items filed under a term — GET /terms/{id}/content, `taxonomy.read` — and how many
// there are in all. A taxonomy applies to more than one content type: check each item's Type.
func (a *API) TermContent(ctx context.Context, termID string, q TermContentQuery) (items []ContentRef, total int64, err error) {
	query := url.Values{}
	setPaging(query, q.Limit, q.Offset)
	if q.IncludeChildren {
		query.Set("include_children", "true")
	}
	var out struct {
		Data []ContentRef `json:"data"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := a.Get(ctx, "/terms/"+url.PathEscape(termID)+"/content", query, &out); err != nil {
		return nil, 0, err
	}
	return out.Data, out.Meta.Total, nil
}

// MaxTermsPerCall is how many distinct terms Core reads in one GET /terms/content (Core's taxonomy.MaxTermsPerBatch).
// TermContents sends ⌈n/MaxTermsPerCall⌉ calls for n terms.
const MaxTermsPerCall = 100

// TermContentPage is one term's answer in TermContents: the page and total TermContent answers for it alone.
type TermContentPage struct {
	TermID string       `json:"term_id"`
	Total  int64        `json:"total"`
	Items  []ContentRef `json:"items"`
}

// TermContents lists the PUBLISHED items of many terms at once — GET /terms/content?ids=, `taxonomy.read` — keyed by
// term id: for each, the page q asks for (Limit, Offset and IncludeChildren apply to EACH term) and its total, exactly
// what TermContent answers for that term. Use it where a page lists many terms (a storefront's category facet): one
// call per MaxTermsPerCall distinct ids, one query each in Core, instead of a call and three queries per term. The calls
// go one after another, so the plugin never holds more than one of a Cloud site's five database connections for it.
//
// A term Core does not have (deleted since you listed it) is absent from the map rather than an error; an id named
// twice is read once. No ids is an empty map and no call. Needs a Core that serves GET /terms/content (added
// 2026-11-17): an older one answers 422, reading "content" as a term id (APIError.Validation) — call TermContent per
// term there.
func (a *API) TermContents(ctx context.Context, termIDs []string, q TermContentQuery) (map[string]TermContentPage, error) {
	out := map[string]TermContentPage{}
	seen := make(map[string]bool, len(termIDs))
	ids := make([]string, 0, len(termIDs))
	for _, id := range termIDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for start := 0; start < len(ids); start += MaxTermsPerCall {
		query := url.Values{}
		query.Set("ids", strings.Join(ids[start:min(start+MaxTermsPerCall, len(ids))], ","))
		setPaging(query, q.Limit, q.Offset)
		if q.IncludeChildren {
			query.Set("include_children", "true")
		}
		var page struct {
			Data []TermContentPage `json:"data"`
		}
		if err := a.Get(ctx, "/terms/content", query, &page); err != nil {
			return nil, err
		}
		for _, tc := range page.Data {
			if tc.Items == nil {
				tc.Items = []ContentRef{}
			}
			out[tc.TermID] = tc
		}
	}
	return out, nil
}

// MaxTermContentIDs is how many ids Core answers in one TermContentIDs (Core's taxonomy.MaxTermContentIDs).
const MaxTermContentIDs = 20_000

// TermContentIDsQuery narrows TermContentIDs: Type to one content type ("" is every type), IncludeChildren also what is
// filed under the term's descendants.
type TermContentIDsQuery struct {
	Type            string
	IncludeChildren bool
}

// TermContentIDs is what TermContentIDs answers: the ids, at most MaxTermContentIDs of them, and how many there are in all.
type TermContentIDs struct {
	IDs   []string `json:"ids"`
	Total int64    `json:"total"`
}

// TermContentIDs lists the ids of the PUBLISHED items filed under a term, all of them in one call — GET
// /terms/{id}/content-ids, `taxonomy.read` — the same items, in the same order, as TermContent pages. Use it where you
// filter your own records by membership (a shop's category page). A Core without the route (added in 2026-12) answers
// 404 (APIError.NotFound), as it does for a term it does not have: page with TermContent there.
func (a *API) TermContentIDs(ctx context.Context, termID string, q TermContentIDsQuery) (TermContentIDs, error) {
	query := url.Values{}
	if q.Type != "" {
		query.Set("type", q.Type)
	}
	if q.IncludeChildren {
		query.Set("include_children", "true")
	}
	var out struct {
		Data TermContentIDs `json:"data"`
	}
	if err := a.Get(ctx, "/terms/"+url.PathEscape(termID)+"/content-ids", query, &out); err != nil {
		return TermContentIDs{}, err
	}
	return out.Data, nil
}

// ContentTerms reads every term a content item carries, by taxonomy key — GET /content/{type}/{id}/terms,
// `taxonomy.read`. A taxonomy the item has no term of is absent. The key is the one Core STORES, a slug: a taxonomy your
// manifest declares as "acme_shop_brand" is "acme-shop-brand" here.
func (a *API) ContentTerms(ctx context.Context, contentType, id string) (map[string][]Term, error) {
	var out struct {
		Data map[string][]Term `json:"data"`
	}
	if err := a.Get(ctx, contentPath(contentType, id)+"/terms", nil, &out); err != nil {
		return nil, err
	}
	if out.Data == nil {
		out.Data = map[string][]Term{}
	}
	return out.Data, nil
}

// SetContentTerms files a content item under exactly termIDs of ONE taxonomy, keeping the terms it carries of every
// other — `taxonomy.write`. Core's PUT /content/{type}/{id}/terms REPLACES the item's terms across EVERY taxonomy, so
// sending one taxonomy's ids would take off the categories and tags a person gave the item in Core's editor; this
// reads the item's terms first and sends the others back with yours. Empty termIDs takes the item out of that taxonomy.
// taxonomy is the key as your manifest declares it or as Core stores it (ContentTerms).
// Two writers of the same item at once can still cross (the read and the write are two calls).
func (a *API) SetContentTerms(ctx context.Context, contentType, id, taxonomy string, termIDs []string) error {
	current, err := a.ContentTerms(ctx, contentType, id)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	ids := []string{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, t := range termIDs {
		add(t)
	}
	if _, ok := current[taxonomy]; !ok {
		// The answer is by the stored key. Left as declared, the item's old terms of this very taxonomy would be sent
		// back as another's, and nothing could be taken off.
		taxonomy = storedTaxonomyKey(taxonomy)
	}
	for key, terms := range current {
		if key == taxonomy {
			continue
		}
		for _, t := range terms {
			add(t.ID)
		}
	}
	return a.JSON(ctx, http.MethodPut, contentPath(contentType, id)+"/terms", map[string]any{"term_ids": ids}, nil)
}

// storedTaxonomyKey is the key Core stores a declared taxonomy key under (Core's taxonomy.StoredKey, for the letters,
// digits and underscores a manifest may use): each run of underscores a hyphen, none at the ends.
func storedTaxonomyKey(key string) string {
	return strings.Join(strings.FieldsFunc(key, func(r rune) bool { return r == '_' || r == '-' }), "-")
}

// ---- menus (menus.read / menus.write) --------------------------------------------------------------------------

// Menu is one of the site's menus; Location is where the theme draws it ("" while it is assigned nowhere).
type Menu struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
}

// The locations Core resolves a menu at (Core's menu.Locations). A menu assigned elsewhere saves and is drawn nowhere.
const (
	MenuLocationPrimary = "primary"
	MenuLocationFooter  = "footer"
	MenuLocationMobile  = "mobile"
	MenuLocationSocial  = "social"
)

// What a menu item links to (Core's menu item types).
const (
	MenuItemURL     = "url"     // an address: URL
	MenuItemContent = "content" // a content item: ContentID; its label and address follow the item
	MenuItemTerm    = "term"    // a term's archive: TermID
	MenuItemHome    = "home"    // the site's home
	MenuItemLabel   = "label"   // words with no link, a parent for the items under it
)

// MenuItem is one entry of a menu's tree, as the admin sees it (broken links included and marked).
type MenuItem struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	// Badge is the short word beside the label ("New"); Icon a name from Core's icon catalogue drawn before it, and
	// IconActive the one drawn while the entry's panel is open ("" keeps Icon). A name the catalogue lacks draws nothing.
	Badge      string `json:"badge,omitempty"`
	Icon       string `json:"icon,omitempty"`
	IconActive string `json:"icon_active,omitempty"`
	// URL is the address the entry links to — for a content or term entry, the one Core derived from it.
	URL       string `json:"url"`
	ContentID string `json:"content_id,omitempty"`
	TermID    string `json:"term_id,omitempty"`
	ParentID  string `json:"parent_id,omitempty"`
	Position  int    `json:"position"`
	OpenNew   bool   `json:"open_new,omitempty"`
	// Broken is an entry the site does not draw (its page gone or unpublished); BrokenReason says which.
	Broken       bool   `json:"broken,omitempty"`
	BrokenReason string `json:"broken_reason,omitempty"`
	// CSSClass is added to the entry's element; Locale, when set, shows the entry only in that language.
	CSSClass string     `json:"css_class,omitempty"`
	Locale   string     `json:"locale,omitempty"`
	Children []MenuItem `json:"children"`
}

// MenuTree is a menu with its entries, nested.
type MenuTree struct {
	Menu  Menu       `json:"menu"`
	Items []MenuItem `json:"items"`
}

// NewMenuItem is an entry to add: Type is one of the MenuItem… values, and the field it names is required (URL for
// MenuItemURL, ContentID, TermID; Label for MenuItemHome and MenuItemLabel). ParentID nests it under an entry.
type NewMenuItem struct {
	Type        string `json:"type"`
	Label       string `json:"label,omitempty"`
	URL         string `json:"url,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
	TermID      string `json:"term_id,omitempty"`
	ParentID    string `json:"parent_id,omitempty"`
	Description string `json:"description,omitempty"`
	OpenNew     bool   `json:"open_new,omitempty"`
	Badge       string `json:"badge,omitempty"`
	Icon        string `json:"icon,omitempty"`
	IconActive  string `json:"icon_active,omitempty"`
	// LabelOverride keeps Label on a content or term entry, which otherwise follows its target's title.
	LabelOverride bool   `json:"label_override,omitempty"`
	CSSClass      string `json:"css_class,omitempty"`
	Locale        string `json:"locale,omitempty"`
}

// Menus lists the site's menus — GET /menus, `menus.read`.
func (a *API) Menus(ctx context.Context) ([]Menu, error) {
	var out struct {
		Data []Menu `json:"data"`
	}
	if err := a.Get(ctx, "/menus", nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Menu reads one menu and its tree — GET /menus/{id}, `menus.read`.
func (a *API) Menu(ctx context.Context, id string) (MenuTree, error) {
	var out struct {
		Data MenuTree `json:"data"`
	}
	if err := a.Get(ctx, "/menus/"+url.PathEscape(id), nil, &out); err != nil {
		return MenuTree{}, err
	}
	return out.Data, nil
}

// CreateMenu makes a menu at a location (a MenuLocation… value, or "" for none) — POST /menus, `menus.write`.
func (a *API) CreateMenu(ctx context.Context, name, location string) (Menu, error) {
	var out struct {
		Data Menu `json:"data"`
	}
	if err := a.Post(ctx, "/menus", map[string]string{"name": name, "location": location}, &out); err != nil {
		return Menu{}, err
	}
	return out.Data, nil
}

// AddMenuItem appends an entry to a menu (last among its siblings) — POST /menus/{id}/items, `menus.write`.
func (a *API) AddMenuItem(ctx context.Context, menuID string, in NewMenuItem) (MenuItem, error) {
	var out struct {
		Data MenuItem `json:"data"`
	}
	if err := a.Post(ctx, "/menus/"+url.PathEscape(menuID)+"/items", in, &out); err != nil {
		return MenuItem{}, err
	}
	return out.Data, nil
}

// ---- a page's layout and publishing (content.read / content.write) ---------------------------------------------

// HoldingPage is a page whose layout (live, or its working version) holds a widget.
type HoldingPage struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Slug string `json:"slug"`
	// Status is "published" or "draft"; the published come first.
	Status string `json:"status"`
	// FrontPage is true for the page `/` serves. A home that shows a widget is still the home: a plugin looking for
	// the page its widget lives on (the shop's products page) should pass it over.
	FrontPage bool `json:"front_page,omitempty"`
}

// LayoutWrite is Core's answer to a layout write: where it went, and the page's stamp after it.
type LayoutWrite struct {
	ContentID string `json:"content_id"`
	// WrittenTo is LayoutWrittenToPage, or LayoutWrittenToWorkingVersion for a live page: the working version holds
	// the layout until the page's working version is published (the site still draws the old one meanwhile).
	WrittenTo string `json:"written_to"`
	Live      bool   `json:"live"`
	// LastEditedAt is the stamp a following SetLayout passes as basedOn.
	LastEditedAt string `json:"last_edited_at,omitempty"`
}

// Where a layout write went (Core's pagebuilder.LayoutWrittenTo…).
const (
	LayoutWrittenToPage           = "page"
	LayoutWrittenToWorkingVersion = "working_version"
)

// PublishResult is Core's answer to a publish.
type PublishResult struct {
	Status string `json:"status"`
	// BecameFrontPage: the site had no home page, and this one became it.
	BecameFrontPage bool `json:"became_front_page,omitempty"`
}

// HoldingPages lists the published and draft pages whose layout holds a widget (a Widget… key), published first, at
// most 50 — GET /layouts/holding?widget=, `content.read`. Core lets a plugin ask 30 times a minute: a page that already
// holds your widget is found once, when you are about to make one.
func (a *API) HoldingPages(ctx context.Context, widget string) ([]HoldingPage, error) {
	var out struct {
		Data []HoldingPage `json:"data"`
	}
	if err := a.Get(ctx, "/layouts/holding", url.Values{"widget": {widget}}, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// SetLayout writes a page's whole layout — PUT /content/{type}/{id}/layout, `content.write`. Core validates every
// widget's config as its page builder does (a 422 names what it refused). basedOn is the LastEditedAt a previous write
// answered: a page edited since is a 409 (APIError.Conflict) and nothing is written; "" writes without that check.
func (a *API) SetLayout(ctx context.Context, contentType, id string, tree LayoutTree, basedOn string) (LayoutWrite, error) {
	if tree.Nodes == nil {
		tree.Nodes = []LayoutNode{}
	}
	body := map[string]any{"tree": tree}
	if basedOn != "" {
		body["based_on"] = basedOn
	}
	var out struct {
		Data LayoutWrite `json:"data"`
	}
	if err := a.JSON(ctx, http.MethodPut, contentPath(contentType, id)+"/layout", body, &out); err != nil {
		return LayoutWrite{}, err
	}
	return out.Data, nil
}

// PublishContent publishes a content item — POST /content/{type}/{id}/publish, `content.write`.
func (a *API) PublishContent(ctx context.Context, contentType, id string) (PublishResult, error) {
	var out struct {
		Data PublishResult `json:"data"`
	}
	if err := a.Post(ctx, contentPath(contentType, id)+"/publish", nil, &out); err != nil {
		return PublishResult{}, err
	}
	return out.Data, nil
}

// ---- media (media.read) ----------------------------------------------------------------------------------------

// MediaItem is one file of the site's media library.
type MediaItem struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	MimeType string `json:"mime_type"`
	Size     int64  `json:"size_bytes"`
	// Width and Height are an image's, nil for anything else.
	Width  *int   `json:"width,omitempty"`
	Height *int   `json:"height,omitempty"`
	Alt    string `json:"alt_text"`
	Status string `json:"status"`
	// URL is the file's address on the site, a path ("/api/v1/media/…/file?c=…") — what a page links to. A private
	// item's is not that public address: it opens only for a signed-in person allowed to see the library.
	URL string `json:"url"`
	// Private is true for a file Core serves to nobody on its public address — a file that is sold (a paid
	// download), opened only through MediaFile by a plugin with media.read and by staff in the library. Set it with
	// SetMediaPrivate.
	Private   bool      `json:"private"`
	CreatedAt time.Time `json:"created_at"`
	Tags      []string  `json:"tags"`
	// FolderID is the library folder the file is filed in; "" for none.
	FolderID string `json:"folder_id,omitempty"`
	// FocalX and FocalY are the point a crop keeps, each 0–1 across and down the picture.
	FocalX float64 `json:"focal_x"`
	FocalY float64 `json:"focal_y"`
	// SrcSet is the srcset attribute value per format ("webp", "avif", …); a private item has none.
	SrcSet map[string]string `json:"srcset,omitempty"`
	// Blurhash and DominantColor (#rrggbb) are what a page draws while the picture loads.
	Blurhash      string `json:"blurhash,omitempty"`
	DominantColor string `json:"dominant_color,omitempty"`
	// SourceWidth, SourceHeight and SourceSize are the upload's, when Core's upload cap made the stored file
	// smaller; 0 for a file stored as it came.
	SourceWidth  int   `json:"source_width,omitempty"`
	SourceHeight int   `json:"source_height,omitempty"`
	SourceSize   int64 `json:"source_size_bytes,omitempty"`
	// Placeholder is a file nobody chose: a design's stand-in picture, waiting for the owner's own.
	Placeholder bool `json:"placeholder,omitempty"`
	// DownloadOnly is a file a page must never draw (HTML, an archive, an office file): Core serves it only as a
	// download, with no derivatives.
	DownloadOnly bool `json:"download_only,omitempty"`
	// Title, Caption and Description are the file's own words, plain text the owner edits beside the alt text ("" for
	// none); an import brings them from the old site.
	Title       string `json:"title"`
	Caption     string `json:"caption"`
	Description string `json:"description"`
	// Parent is the content item the file was uploaded to; nil when it is attached to nothing.
	Parent *MediaParent `json:"parent,omitempty"`
}

// MediaParent is the content item a media file was uploaded to (Core's media.Parent). Title is "" with Restricted true
// where the caller may not read the item, and "" with Trashed true where the item is in the Trash.
type MediaParent struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Restricted bool   `json:"restricted,omitempty"`
	Trashed    bool   `json:"trashed,omitempty"`
}

// Media reads one media item — GET /media/{id}, `media.read`.
func (a *API) Media(ctx context.Context, id string) (MediaItem, error) {
	var out struct {
		Data MediaItem `json:"data"`
	}
	if err := a.Get(ctx, "/media/"+url.PathEscape(id), nil, &out); err != nil {
		return MediaItem{}, err
	}
	return out.Data, nil
}

// MediaBytes is a media file Core opened: read it, then Close it. What a download needs to answer its own visitor rides
// with the bytes, as Core served them — a plugin that streams the file on (a paid download) copies these headers and
// needs no second read of the item.
type MediaBytes struct {
	io.ReadCloser
	// Item is the media item, as GET /media/{id} answered it (its Filename, MimeType, Size and URL).
	Item MediaItem
	// ContentType is the type Core served the bytes as (Content-Type).
	ContentType string
	// Size is the length Core sent (Content-Length), -1 when it sent none: the whole file's, or the part's when
	// Status is 206.
	Size int64
	// Disposition is Core's Content-Disposition — "attachment" with the file's name for a file a browser must not
	// show inline (an SVG, a document), "" for one it shows (an image). A plugin offering a download sets its own
	// attachment header when this is empty.
	Disposition string
	// Status is what Core answered: 200 for the whole file, 206 for the part MediaOpen.Range asked for.
	Status int
	// ETag names these exact bytes: a visitor sends it back as If-Range to go on with a download. "" when Core sent none.
	ETag string
	// AcceptRanges is Core's Accept-Ranges, "bytes" for a file that can be read in parts.
	AcceptRanges string
	// ContentRange is a 206's Content-Range ("bytes 100-199/500"), "" for the whole file.
	ContentRange string
	// Offset is where in the file the bytes start: 0 for the whole file.
	Offset int64
	// Total is the whole file's length, whichever part this is; -1 when Core did not say it.
	Total int64
}

// MediaFile opens a media item's bytes — `media.read`. It reads the item (GET /media/{id}), then the ORIGINAL file
// through the API's own file route (GET /media/{id}/file) with the plugin's token, so a private item opens too —
// the one a plugin sells. Close what it answers. A file Core will not serve is an *APIError.
//
// The bytes are read with no total timeout: ctx is what bounds the read, so a large file a buyer downloads slowly
// arrives whole. A Core that sends nothing for DefaultMediaIdleTimeout while the file is read fails the read with
// ErrMediaStalled. A handler streaming it on lifts its own response's write deadline too (see StartHTTP). To pass a
// visitor's Range on, so a download that was cut goes on where it stopped, use OpenMediaFile.
func (a *API) MediaFile(ctx context.Context, id string) (*MediaBytes, error) {
	return a.OpenMediaFile(ctx, id, MediaOpen{})
}

// SetMediaPrivate makes a media item private, or public again — PATCH /media/{id}, `media.write`. A private item is
// served to nobody on its public address: set it on a file you sell before you deliver it. Core refuses to make
// private a file a page, a post or a setting shows (it would break them), with an *APIError that names them; upload a
// copy for the sale instead. It answers the item as Core now holds it.
func (a *API) SetMediaPrivate(ctx context.Context, id string, private bool) (MediaItem, error) {
	var out struct {
		Data MediaItem `json:"data"`
	}
	if err := a.Patch(ctx, "/media/"+url.PathEscape(id), map[string]bool{"private": private}, &out); err != nil {
		return MediaItem{}, err
	}
	return out.Data, nil
}

// ---- site audit (site_audit.read) -------------------------------------------------------------------------------

// SiteAuditRun is a run of Core's own checks over the published pages, as Core answers it: Status is "running",
// "failed" or "done", and a done run carries its Snapshot.
type SiteAuditRun struct {
	ID       string             `json:"id"`
	Status   string             `json:"status"`
	Snapshot *SiteAuditSnapshot `json:"snapshot,omitempty"`
	// NextStartAfter is set when a start answered a snapshot still too fresh to run again: a start before it gets
	// this run back.
	NextStartAfter *time.Time `json:"next_start_after,omitempty"`
}

// SiteAuditSnapshot is a finished run's answer: who the site is, which pages were checked, and one section per area
// (seo, meta, speed, links, accessibility, ai — the keys Core's Sections carries).
type SiteAuditSnapshot struct {
	// Lang is the language the findings' text was written for: the site's default language.
	Lang     string                       `json:"lang"`
	Site     SiteAuditSite                `json:"site"`
	Pages    SiteAuditPages               `json:"pages"`
	Sections map[string]*SiteAuditSection `json:"sections"`
}

// SiteAuditSite is who a snapshot is about.
type SiteAuditSite struct {
	Name      string   `json:"name"`
	Address   string   `json:"address"`
	Language  string   `json:"language"`
	Languages []string `json:"languages"`
	LogoURL   string   `json:"logo_url"`
}

// SiteAuditPages are the published pages a run checked, at most Cap, newest first: Skipped of Total were not.
// NotChecked are pages a check refused.
type SiteAuditPages struct {
	Checked    []SiteAuditPage `json:"checked"`
	NotChecked []SiteAuditPage `json:"not_checked"`
	Total      int             `json:"total"`
	Skipped    int             `json:"skipped"`
	Cap        int             `json:"cap"`
}

// SiteAuditPage is one checked page.
type SiteAuditPage struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

// SiteAuditSection is one area's findings and the numbers its score is made of.
type SiteAuditSection struct {
	PagesChecked   int                `json:"pages_checked"`
	PagesWithError int                `json:"pages_with_error"`
	Findings       []SiteAuditFinding `json:"findings"`
	// Collecting (speed) is false when real-user measurement is off: zero pages checked then means nothing is
	// measuring, not that nothing is slow. P75 is the site's 75th percentile per vital that has enough samples.
	Collecting *bool              `json:"collecting,omitempty"`
	P75        map[string]float64 `json:"p75,omitempty"`
	// Unchecked (accessibility) counts the pages whose body held nothing to check, so zero checked pages is never
	// read as an accessible site.
	Unchecked int `json:"unchecked,omitempty"`
	// ScannedAt (links) is the last finished link scan; nil when none has run, which is not an all-clear.
	ScannedAt *time.Time `json:"scanned_at,omitempty"`
}

// SiteAuditFinding is one check's verdict over the pages it holds on. Target is what a broken link points at;
// Translated says Title and Fix are in the snapshot's Lang; PageTitles keeps a page's own sentence where it differs
// from Title. PageWhere says, per page URL, where ON that page the finding sits — "in the page body", "in the page
// layout" or "in the custom field <key>" — in the snapshot's Lang (Translated is false when it is not); only broken
// links set it, the other checks being about the page as a whole, and a link recorded before Core kept its source
// has no entry. It names the place, never the field's value.
type SiteAuditFinding struct {
	Key        string            `json:"key"`
	Severity   string            `json:"severity"`
	Title      string            `json:"title"`
	Why        string            `json:"why,omitempty"`
	Fix        string            `json:"fix,omitempty"`
	Target     string            `json:"target,omitempty"`
	Translated bool              `json:"translated"`
	URLs       []string          `json:"urls"`
	PageTitles map[string]string `json:"page_titles,omitempty"`
	PageWhere  map[string]string `json:"page_where,omitempty"`
}

// StartSiteAudit starts a run of Core's checks — POST /site-audit/runs, `site_audit.read`. One run goes at a time:
// while one is running, or a finished snapshot is still fresh (NextStartAfter), the answer is that run and nothing
// new starts. Poll it with SiteAuditRun.
func (a *API) StartSiteAudit(ctx context.Context) (SiteAuditRun, error) {
	var out struct {
		Data SiteAuditRun `json:"data"`
	}
	if err := a.Post(ctx, "/site-audit/runs", nil, &out); err != nil {
		return SiteAuditRun{}, err
	}
	return out.Data, nil
}

// SiteAuditRun reads a run — GET /site-audit/runs/{id}, `site_audit.read`: still running, failed, or done with its
// snapshot. Read-only.
func (a *API) SiteAuditRun(ctx context.Context, id string) (SiteAuditRun, error) {
	var out struct {
		Data SiteAuditRun `json:"data"`
	}
	if err := a.Get(ctx, "/site-audit/runs/"+url.PathEscape(id), nil, &out); err != nil {
		return SiteAuditRun{}, err
	}
	return out.Data, nil
}

// ---- print (render.pdf) -------------------------------------------------------------------------------------------

// RenderPDF turns self-contained HTML into a PDF through Core's browser — POST /render/pdf, `render.pdf`. The HTML is
// at most 5 MiB, its images are `data:` URIs: the tab fetches nothing else, runs no JavaScript, and stops at 30 seconds
// or a page cap. A site with no browser configured, a document too large or too long, and a print that fails come
// back as an *APIError. The PDF's bytes are the answer.
//
// The call is made once, with no retry, and not bounded by the client's 30-second timeout: ctx bounds it.
func (a *API) RenderPDF(ctx context.Context, html string) ([]byte, error) {
	if a == nil {
		return nil, errNoAPI
	}
	const path = "/render/pdf"
	client := a.stream
	if client == nil {
		client = a.http
	}
	res, err := a.doWith(ctx, client, http.MethodPost, path, []byte(html), "text/html; charset=utf-8")
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, a.readResponse(res, http.MethodPost, path, nil)
	}
	defer res.Body.Close()
	return io.ReadAll(res.Body)
}

func contentPath(contentType, id string) string {
	return "/content/" + url.PathEscape(contentType) + "/" + url.PathEscape(id)
}

func setPaging(q url.Values, limit, offset int) {
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
}
