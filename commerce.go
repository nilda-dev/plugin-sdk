package nilda

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// BEING THE SITE'S SHOP.
//
// Nilda ships nine storefront widgets — Products, Product Field, Product Categories, Cart, Cart Count,
// Add To Cart, Checkout, My Account, Product Reviews — and no commerce code at all. Your plugin supplies
// the products, the prices and the cart URLs; the WIDGETS stay Core's.
//
// # Why the widgets are not yours, and why that is in your interest
//
// The obvious design is for a shop plugin to ship its own thirty widgets. It is what WooCommerce does,
// and it produces a world where a site that switches shops loses every page it built, no theme can style
// a product grid because it does not know what the grid is called, and a new shop has to write thirty
// widgets before it can compete on the one thing that matters.
//
// So the VOCABULARY lives in Core, once, and you supply the data. A site migrating to your plugin keeps
// its pages. A theme that styles `.pb-product-loop` styles yours. And you implement one interface instead
// of a widget library.
//
// # What Core will never ask you, and never do itself
//
// Core learns what a widget DRAWS. It does not learn how a shop WORKS — no tax rules, no coupon logic, no
// order state, and above all NO MONEY ARITHMETIC.
//
// Price is a STRING you have already formatted, symbol and all. Currency, rounding, tax display and locale
// are decisions your shop owns and gets right; a Core that formatted money would be wrong for every shop
// with a rule nobody anticipated. Core never parses it, compares it, or adds it up.
//
// There is no stock COUNT either, only InStock. "3 left" is a merchandising decision with a stock
// accounting model behind it, and a shop that reserves stock at checkout answers it differently from one
// that does not.
//
// # "But my shop has a field yours does not" — CommerceProduct.Extra
//
// It will, and that is expected rather than a problem to raise with us. The named fields are the ones every
// shop has; everything else goes in Extra under your own keys, and an author places it with the Product
// Field widget by typing the key. You do not need a Core release, a new capability or our agreement to
// invent one — which matters, because Core does not change for any single plugin, so a vocabulary with no
// way out would leave you waiting on a release that is never coming.
//
// # The cart cannot be rendered on the server, and that is not about you
//
// Public pages are cached per URL and shared between visitors, so a server-rendered cart would serve one
// shopper's basket to everybody. Core renders SHELLS that call your endpoints from the browser instead.
// That constraint would apply just as much to a widget living inside your plugin, so nothing is lost by
// the widgets being Core's — and the page cache stays correct by construction.
//
// # Forms in your fragments
//
// A fragment may carry ordinary `<form method="post" action="/shop/...">` forms — a checkout, a cart line's
// Remove, an address book. Core's shell sends them itself rather than letting the browser navigate away from
// the themed page: it POSTs the form's fields urlencoded to the form's action (same-origin only; a form with
// no action posts to the mount's own endpoint), and draws your answer back in place — into the nearest
// element inside the mount marked `data-pb-fragment` around the form, else into the whole mount. Answer with
// the HTML that should stand there. To send the shopper to another page (a payment processor's), answer 200
// with the header `Nilda-Redirect: <absolute https URL>` — not a 3xx, which the shell's fetch cannot follow
// across origins — and put the same URL in the body as a link for a browser that posted the form itself. A
// non-2xx answer keeps the form, with what the shopper typed, and shows the mount's failure sentence.
//
// Core's CSRF check lets these through because the browser stamps them same-origin (Sec-Fetch-Site / Origin);
// a plain form a shopper's browser posts to your route without the shell passes the same way.
//
// Your endpoints must be SAME-ORIGIN ROOTED PATHS ("/shop/cart"). Core drops anything that is not a path on
// this site — an absolute URL, "//host", "/\host" — and logs which one, because a shell posts a shopper's
// basket to whatever you name. That is the whole check: Core does not look at the prefix, so put them under
// your own route prefix, the only paths that reach your server.
//
// # The shape
//
//	type shop struct {
//	    core *nilda.Core // kept from Init: Emit (below) is how the storefront hears a price changed
//	    /* your catalogue */
//	}
//
//	func (s *shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
//	    s.core = core
//	    addr, err := nilda.StartHTTP(s) // the cart and checkout, on your route
//	    if err != nil {
//	        return nilda.InitResult{}, err
//	    }
//	    return nilda.InitResult{RouteAddr: addr}, nil // Serve adds the commerce hooks for a Commerce
//	}
//	func (s *shop) HandleHook(ctx context.Context, hook string, p []byte) ([]byte, error) { return nil, nil }
//	func (s *shop) HandleEvent(ctx context.Context, event string, p []byte) error { return nil }
//
//	func (s *shop) Products(ctx context.Context, q CommerceQuery) ([]CommerceProduct, error) { … }
//	func (s *shop) Product(ctx context.Context, id string) (CommerceProduct, bool) { … }
//	func (s *shop) Endpoints(ctx context.Context) CommerceEndpoints { … }
//	func (s *shop) CountProducts(ctx context.Context, q CommerceQuery) (int, bool) { … } // optional
//
//	// The cart and checkout the shells call — the paths Endpoints names, under your route prefix.
//	func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) { … }
//
//	func main() { nilda.Serve(&shop{}) }
//
// A shop is a Handler as well as a Commerce because it must EMIT (EventCommerceCatalogChanged, below), and
// Emit is a method of the *Core that only Init hands out. ServeCommerce takes a bare Commerce and keeps that
// *Core to itself, so a shop built on it cannot emit at all — use it only for a catalogue nothing outside Core
// ever changes (Core's 2026-09-24 whole-plan review, S-2). Serve answers the commerce hooks for any Handler
// that is also a Commerce, exactly as ServeCommerce does.
//
// Declare it in the manifest — `events` too, because the catalogue-changed event below is not optional:
//
//	"capabilities": ["commerce", "route", "events"],
//	"route_prefix": "/shop"
//
// At most ONE plugin on an install may provide the shop. Two would each answer half the catalogue and
// neither would know it, so Core refuses the second at install time rather than at the first missing
// product.

// Commerce hook names. The Core side of this contract is core/internal/plugin/commerce.go.
const (
	HookCommerceProducts  = "commerce.products"
	HookCommerceProduct   = "commerce.product"
	HookCommerceEndpoints = "commerce.endpoints"
	HookCommerceCount     = "commerce.count"
	// HookCommercePriceGroup asks which price group a signed-in visitor is in — see CommercePriceGroups.
	HookCommercePriceGroup = "commerce.price_group"
	// HookCommerceProductForContent asks which product a content item (a product's own page) is — see
	// CommerceProductPages.
	HookCommerceProductForContent = "commerce.product_for_content"
)

// EventCommerceCatalogChanged is what you EMIT when your catalogue moves, and you must.
//
// Nilda caches a rendered page for an hour, and it drops one when something it depends on changes. Your
// catalogue is the one dependency Nilda does not own: a merchant fixing a price in your admin touches
// nothing Core can see, so without this event the storefront serves the old price for the rest of the hour
// and the merchant reports that saving is broken.
//
//	core.Emit(ctx, nilda.EventCommerceCatalogChanged, nil)
//
// Emit it after a price edit, a stock movement, a publish or unpublish, and at the end of an import — once
// for the batch, not once per row. There is no payload: the message is "something is different", and Core
// answers by dropping every page that drew any of your catalogue. Declare the `events` capability to use it.
//
// Only the plugin that provides the shop is obeyed. Core ignores it from anyone else, because a purge any
// plugin could trigger is a cache stampede one bad plugin away.
const EventCommerceCatalogChanged = "commerce.catalog.changed"

// EventCommerceEndpointsChanged is what you EMIT when your CommerceEndpoints answer may differ: a setting that switches
// the bot check, the express buttons, a market or the payment marks was saved. Core keeps your answer between restarts and asks again
// only on this; a catalogue change asks nothing. Meanwhile pages are served with the kept answer. v0.98.0, experimental.
//
//	core.Emit(ctx, nilda.EventCommerceEndpointsChanged, nil)
const EventCommerceEndpointsChanged = "commerce.endpoints.changed"

// EventCommerceSKURenamed is what the shop EMITS when it renamed SKUs (its product form changes a product's or a
// choice's code), after the commit: {"renamed": [{"from": "TSHIRT-M", "to": "TSHIRT-MED"}, …]}. A plugin that keeps
// SKUs — a wholesale price, an offer, a licence-key product, a back-in-stock request — subscribes and rewrites its
// own, applying the list as ONE mapping (two codes may have swapped) and leaving what was sold under an old code
// (a receipt, a key already delivered) as it was. Without it the price, the offer or the key delivery quietly
// stops: the shop's new code names nothing the plugin knows.
const EventCommerceSKURenamed = "commerce.sku_renamed"

// CommerceTerm is one product category, carrying the archive URL a chip links to.
type CommerceTerm struct {
	Label string `json:"label"`
	URL   string `json:"url"`
	// Taxonomy is which vocabulary this belongs to — "product_cat", "brand". Empty means unspecified, and
	// a widget filtering by taxonomy then matches it either way.
	Taxonomy string `json:"taxonomy,omitempty"`
	// Slug is your own key for the term. Carried because a query-string selection has no archive path in
	// it, and parsing the slug back out of a URL breaks the day the permalink scheme changes.
	Slug string `json:"slug,omitempty"`
}

// CommerceVariation is one axis of choice a shopper answers before the item is addable — "Size", with its
// options.
//
// The options are STRINGS, not priced variants: a per-combination price belongs to your pricing rules, and
// Core holding a matrix of them would be Core re-implementing your catalogue. What Core owns is asking the
// question and handing the answer back to your add-to-cart endpoint.
type CommerceVariation struct {
	// Name is what the shopper is choosing — the control's label.
	Name string `json:"name"`
	// Key is what your endpoint receives. Empty falls back to a slug of Name.
	Key string `json:"key,omitempty"`
	// Options are the answers, in the order you want them offered.
	Options []string `json:"options,omitempty"`
	// Selected opens the control on a particular option. Empty means the first.
	Selected string `json:"selected,omitempty"`
}

// CommerceImage is one photo of a product's gallery.
type CommerceImage struct {
	// URL is the photo, already resolved, as Image is — for a photo that is not in the site's media library.
	// A library photo needs only MediaID: Core knows its own files, and a URL per photo would cost you a lookup
	// per photo per page.
	URL string `json:"url,omitempty"`
	// Alt describes the photo for somebody who cannot see it; empty takes the media library's own words.
	Alt string `json:"alt,omitempty"`
	// MediaID is the photo's id in the site's media library, when it is one: Core then draws it at every
	// size the library keeps — a phone fetches a phone-sized file — with its own alt text and its box
	// reserved before it loads, exactly as its own image widget does. A photo from elsewhere leaves it empty
	// and gives URL. One of the two is required; a photo with neither is skipped.
	MediaID string `json:"media_id,omitempty"`
	// Selection is the choice this photo shows, as Variations name it (a variation's Key → one of its
	// Options): {"Colour": "Black"}. Picking that choice turns the gallery to this photo; the gallery never
	// changes the choice. Empty for a photo of the product as a whole.
	Selection map[string]string `json:"selection,omitempty"`
}

// CommerceProduct is a product as a WIDGET DRAWS IT.
type CommerceProduct struct {
	// ID is your own id for the item, and what comes back to you on Product and on add-to-cart.
	ID string `json:"id"`
	// Title and URL are the tile's text and its link.
	Title string `json:"title"`
	URL   string `json:"url,omitempty"`
	// Excerpt is the short description a card shows. PLAIN TEXT — a card is not the place for markup, and
	// the full description belongs to the product page.
	Excerpt string `json:"excerpt,omitempty"`
	// Image is an already-resolved URL. You know your own media; a second lookup here would be Core
	// guessing at somebody else's storage. It is the product's MAIN photo — the one a tile shows; the
	// product page's gallery shows Images.
	Image string `json:"image,omitempty"`
	// Images are the product's photos in the order its page's gallery shows them, Image's first. Leave it
	// empty and the gallery shows Image alone, as a product with one photo.
	Images []CommerceImage `json:"images,omitempty"`
	// Price and OldPrice are FORMATTED BY YOU, symbol and all. An empty OldPrice strikes nothing through.
	Price    string `json:"price,omitempty"`
	OldPrice string `json:"old_price,omitempty"`
	// InStock drives the one piece of state a storefront must show honestly.
	InStock bool `json:"in_stock,omitempty"`
	// Badge is your own word for whatever you want flagged — "Sale", "New", "Bundle".
	Badge string `json:"badge,omitempty"`
	// SKU is your code for the item, shown on a product page: somebody ordering by phone, checking a
	// parcel or matching a spreadsheet needs it, and Core cannot derive it from anything it holds.
	SKU string `json:"sku,omitempty"`
	// Rating is 0–5 and RatingCount is how many people said so. 0 means you did not answer, not "nobody
	// liked it" — leave both alone and the widget draws nothing. A NUMBER rather than your own stars,
	// because Core already draws a row of marks and two implementations disagree about half a star.
	Rating      float64 `json:"rating,omitempty"`
	RatingCount int     `json:"rating_count,omitempty"`
	// Terms are the product's categories.
	Terms []CommerceTerm `json:"terms,omitempty"`
	// Variations are the choices a shopper must make. A shop with variations and no way to express them
	// is the case that actually breaks: the button adds the default variant silently, and the shopper
	// finds out what size they bought when it arrives.
	Variations []CommerceVariation `json:"variations,omitempty"`
	// RelatedIDs are OTHER products (your own ids) a shopper is offered alongside this one because they are
	// alike — same category, "customers who viewed this also viewed", or however your catalogue decides
	// it. Core resolves each one through your own Product(ctx, id), exactly as a single-product page
	// already does, so a related tile is drawn by the SAME code that draws every other one — nothing about
	// it is invented on Core's side. Leave it empty and the Related Products row draws nothing, the way an
	// absent Badge already does.
	RelatedIDs []string `json:"related_ids,omitempty"`
	// UpsellIDs are the products YOU chose to put beside this one — "You may also like", a merchant's own
	// curated list, as distinct from RelatedIDs' algorithmic pick. Kept as a separate field rather than
	// folded into RelatedIDs because that is a real, useful distinction to a shopper and the reference
	// builder's own Elementor widgets keep it too (a "Product Related" widget and a separate "Upsells"
	// one) — collapsing the two would mean a shop that wants both cannot have them.
	UpsellIDs []string `json:"upsell_ids,omitempty"`
	// Extra is ANYTHING ELSE YOUR SHOP SELLS ON, and it is the reason this struct does not have to grow a
	// field every time somebody's catalogue is different from somebody else's.
	//
	// The fields above are the ones every shop has. Yours will have some nobody else does — "Delivery in 3
	// days", "Minimum order 5", "Serves 4", "2.4 kg", a licence term, a lead time. Put them here under
	// your own keys and an author picks one in the Product Field widget by typing the key. No Core release,
	// no capability, no permission: a key you invent this afternoon works on this afternoon's Core.
	//
	// STRINGS, formatted by you, exactly like Price. Core escapes the value and prints it, and it never
	// parses, compares, sorts or does arithmetic on anything in here — which is precisely why you may put
	// whatever you like in it without Core ever being wrong about what it means.
	//
	// Keep it to the handful an author would actually place on a page. Core sorts the keys and keeps the
	// first 20, and trims a value past 200 characters, because this is rendered into a page that is then
	// CACHED and shared: it is a place for a short fact beside a price, not for your product's full
	// description or a blob of JSON you meant to parse on the other side.
	Extra map[string]string `json:"extra,omitempty"`
	// PreOrder marks an item sold before it exists (from v0.30.0): Core's add-to-cart button then says
	// "Pre-order" and draws the date it ships by and the line about how it is paid under it — what the buyer
	// must be told before they pay (Directive 2011/83/EU Art. 6(1)(g)). Set InStock too: a pre-order is
	// bought whatever the stock. Nil for an item sold as itself.
	PreOrder *CommercePreOrder `json:"pre_order,omitempty"`
	// PriceFrom says Price is the lowest of several — a product whose choices cost different amounts — and Core prints
	// its own "From" before it, in the page's language (Shopify's `price_varies`, WooCommerce's price range). Set it only
	// beside a Price (v0.58.0).
	PriceFrom bool `json:"price_from,omitempty"`
	// UnitPrice is the price per unit of measure, FORMATTED BY YOU — "€12.40 / kg" — which Core draws beside every price
	// it draws for the product: a tile, the product page, a search hit. Where the law asks for it (EU Directive 98/6/EC
	// for goods sold by weight, volume or length) it is not optional for the shop. One plain line of at most
	// MaxCommerceNote characters (v0.58.0).
	UnitPrice string `json:"unit_price,omitempty"`
	// StockNote is the stock line a shopper reads — "Only 3 left" — set by you only when the merchant turned it on; Core
	// draws it under the price. Still no count: the words and when to say them are yours. One plain line of at most
	// MaxCommerceNote characters (v0.58.0).
	StockNote string `json:"stock_note,omitempty"`
	// PriceNote is what the price says about tax and delivery — "incl. VAT, plus delivery", "zzgl. MwSt.", a small
	// business's "No VAT charged" — FORMATTED BY YOU, in the call's language, which Core draws beside every price it
	// draws for the product: a tile, the product page, a related or upsell tile, a search hit (v0.81.0). Where the law
	// asks for it (Germany PAngV § 3, Austria ECG § 5(2): a consumer's price says whether it includes VAT and whether
	// delivery comes on top) it belongs beside EVERY price, not only the product page's; what it says is the shop's
	// duty, and Core never reads it. Empty draws nothing. One plain line of at most MaxCommerceNote characters.
	PriceNote string `json:"price_note,omitempty"`
	// Choices are every sellable combination of Variations, for the PRODUCT PAGE (Product and ProductForContent; leave
	// it empty on a grid's Products, which never draws it): Core carries them as data so the page follows the shopper's
	// choice — price, code, stock, photo — before anything is added. At most MaxCommerceChoices (v0.58.0).
	Choices []CommerceChoice `json:"choices,omitempty"`
	// ChoicesComplete (v0.59.0) says Choices name EVERY combination that exists — in stock or not. Core then draws a
	// combination Choices do not name as one the shop does not offer ("M — Unavailable", the add button off, no
	// back-in-stock form), and keeps "Sold out" for a named one whose InStock is false. False (the default): a
	// combination not named is drawn as before. Needs Choices.
	ChoicesComplete bool `json:"choices_complete,omitempty"`
	// Facts are the product's machine values — a decimal amount, its ISO currency, a schema.org availability and
	// condition, GTIN, MPN, brand — which Core writes into the page's structured data and never draws (v0.58.0).
	Facts *CommerceFacts `json:"facts,omitempty"`
	// Plans are the purchase options the product is sold on besides a one-time purchase — its subscription plans —
	// for the PRODUCT PAGE (Product and ProductForContent; leave it empty on a grid's Products), priced by you for this
	// call's viewer. Core's add-to-cart offers them beside "One-time purchase" and sends the chosen one's ID back as
	// `selling_plan`; a shop that answers Plans reads it there, and refuses a plan it no longer offers on that SKU with
	// 409 {"code":"plan_unavailable"} rather than adding the item without it. At most MaxCommercePlans; none on a
	// pre-order (v0.69.0, EXPERIMENTAL; see CommercePlan).
	Plans []CommercePlan `json:"plans,omitempty"`
	// AIGenerated is the record that the site's assistant wrote the words this product is drawn with — its title,
	// excerpt and description, as answered in this call's language (a translation carries the translation's own
	// record) — and Core draws the AI mark (EU AI Act Art. 50(2)) from it on every tile and page it draws the product
	// on, in the same machine-readable form as on its own AI-written pages. NIL IS A PERSON'S WORDS, the default: an
	// older plugin, and a product nobody's assistant wrote, are drawn unmarked as before. An older Core ignores it
	// (v0.80.0, EXPERIMENTAL until Core draws it; see CommerceAIRecord).
	AIGenerated *CommerceAIRecord `json:"ai_generated,omitempty"`
	// MembersOnly says this call's viewer may see the item and not buy it: it is for the members of a group they are not
	// in (v0.96.0, EXPERIMENTAL; docs/SHOP_GROUPS.md). Core draws its line and link in place of the buying controls. Your
	// add-to-cart and your checkout still refuse the sale: a page is never what holds a lock. An older Core ignores it and
	// draws the button, whose add you then refuse with 409 and words. Set it by the viewer's PRICE GROUP alone, as every
	// price is — a member's page is kept for their whole group — and leave it nil for a viewer who may buy.
	MembersOnly *CommerceMembersOnly `json:"members_only,omitempty"`
}

// CommerceMembersOnly is what a viewer who may not buy an item reads instead of its button, FORMATTED BY YOU in the
// call's language.
type CommerceMembersOnly struct {
	// Text is one plain line of at most MaxCommerceNote characters: "Only for members".
	Text string `json:"text"`
	// JoinLabel and JoinPath are the way in, a path of this site. Both or neither.
	JoinLabel string `json:"join_label,omitempty"`
	JoinPath  string `json:"join_path,omitempty"`
}

// CommercePreOrder is what a pre-order's buyer reads beside its button, both FORMATTED BY YOU in the shop's
// language, as Price is.
type CommercePreOrder struct {
	// ShipsBy is the promise, a sentence with its date: "Ships by 15 March 2027".
	ShipsBy string `json:"ships_by"`
	// Note is how it is paid: "Your card is saved now and charged when it ships."
	Note string `json:"note,omitempty"`
}

// CommerceQuery is what a catalogue widget asks for. Deliberately small: you own querying, and every field
// here is something an AUTHOR chose in a panel rather than a filter language Core would have to define and
// keep compatible across plugins.
type CommerceQuery struct {
	// Term is a category/collection slug or name; empty means everything.
	Term   string `json:"term,omitempty"`
	Search string `json:"search,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
	// Sort is "" | newest | price-asc | price-desc | name | best-selling | rating. "" is your own default order (Core
	// calls it "Recommended"); best-selling and rating (highest first) are by what you count as sold and rated (v0.58.0).
	// Anything you do not support: fall back to your own default order rather than returning nothing.
	Sort     string `json:"sort,omitempty"`
	Featured bool   `json:"featured,omitempty"`
	// ShowPricesIncludingTax is Core telling you HOW THE PRICE MUST READ on this site, and it is a
	// DECISION rather than a fact for you to interpret.
	//
	// EU Directive 98/6/EC says the selling price shown to a consumer is the final price including VAT.
	// Whether that binds this site is a legal question about where it operates, and Core answers it —
	// `internal/compliance` holds the one country table in the product, precisely so a second one does
	// not appear in every shop plugin and drift from it. You never learn the country and you should not
	// want to: your shipping zones are the merchant's configuration and your tax rates are matched
	// against the BUYER'S address, and neither of those answers this.
	//
	// IT ARRIVES ON THE QUERY RATHER THAN AT INIT, deliberately. An owner correcting their address must
	// change what the next page renders, not what the next RESTART renders — a value frozen at Init is
	// the same defect as a base URL read once at boot.
	//
	// Price and OldPrice are formatted by YOU, symbol and all, so honouring this means rendering the
	// gross figure in those strings. Core never parses a price and cannot do it for you. If your shop
	// genuinely cannot compute a gross figure, render what you have rather than nothing: a missing price
	// is a broken page, and a net price is at worst the gap this flag exists to close.
	ShowPricesIncludingTax bool `json:"show_prices_including_tax,omitempty"`
	// Viewer is the signed-in visitor this page is drawn for, when your PriceGroup put them in a price group of
	// their own — nil for everybody else, who see the public price. CommerceViewerOf reads it from the context
	// too, for Product, whose signature has no query.
	Viewer *CommerceViewer `json:"viewer,omitempty"`
	// Filters are what the shopper narrowed the catalogue by in Core's product filter (EXPERIMENTAL, v0.58.0); nil
	// narrows nothing. Honour them in Products and CountProducts alike, so the pager and the list agree.
	Filters *CommerceFilters `json:"filters,omitempty"`
	// Locale is the language the page is drawn in — the reader's, as Core rendered it (/fr/… is "fr") — as a lowercase
	// language code, one of the site's published languages (v0.69.0). Answer titles, descriptions, choice names and
	// category names in it where your catalogue holds them, and in your own language where it does not: a product with
	// no French title is drawn with its own, never with none. "" from an older Core: answer in your own language.
	// CommerceLocaleOf reads it from the context too, for Product and ProductForContent, whose signatures have no query.
	// Core keeps a page per address and language, so an answer that varies by Locale is still safe to cache.
	Locale string `json:"locale,omitempty"`
	// Market is the key of the market the visitor chose, one of your CommerceEndpoints.Markets (v0.99.0, EXPERIMENTAL);
	// "" for the main prices. Price, sort, filter and count in it, and leave out what is not sold there: Core keeps the
	// pages drawn for a market apart from everybody else's. CommerceMarketOf reads it from the context too.
	Market string `json:"market,omitempty"`
}

// CommerceViewer is a signed-in visitor with prices of their own: a business buyer in a wholesale group, a member
// with a member price. Core sends it only after your PriceGroup named a group for them.
//
// PRICE THEM BY THE GROUP AND NOTHING ELSE. Core keeps one rendered page per group and serves it to every member of
// that group — the way Adobe Commerce varies its page cache by customer group and Shopware by its context hash —
// so a price that depended on the one person (a quote they alone accepted, their own basket) would be shown to the
// next member of the group who opens the page. UserID is there to look the group's terms up, not to personalise.
type CommerceViewer struct {
	UserID     string `json:"user_id"`
	PriceGroup string `json:"price_group"`
}

// MaxPriceGroupLength bounds a price group's name: it becomes part of Core's cache keys.
const MaxPriceGroupLength = 64

// CommercePriceGroups is an OPTIONAL extra: which price group a signed-in visitor is in, so the storefront can show
// them their own prices — on the product page and in every grid, as Shopify B2B, BigCommerce price lists and
// Adobe Commerce shared catalogs do for a signed-in business buyer.
//
// Answer "" for a visitor who sees the public price; that is everybody unless you say otherwise, and it is what a
// shop without this method gets. Answer a short stable name of your own for a group — the same for every member of
// it ("b2b:<group id>"), at most MaxPriceGroupLength printable ASCII characters. Core then asks for products with
// the Viewer set, keeps the pages it draws for that group apart from everyone else's, and never serves them to
// anybody outside the group. An error is treated as "" — the public price — never as a guess.
//
// Core asks once per page a signed-in visitor opens, so answer from what you hold; it is on the page's time.
type CommercePriceGroups interface {
	PriceGroup(ctx context.Context, userID string) (string, error)
}

// ValidPriceGroup says whether a price group's name is one Core keeps: empty, or at most MaxPriceGroupLength
// printable ASCII characters with no space.
func ValidPriceGroup(g string) bool {
	if len(g) > MaxPriceGroupLength {
		return false
	}
	for i := 0; i < len(g); i++ {
		if g[i] <= ' ' || g[i] > '~' {
			return false
		}
	}
	return true
}

// CommerceEndpoints are the same-origin paths your plugin serves. Core renders shells that call them; it
// never proxies, parses or caches their responses.
//
// Rooted paths only ("/shop/cart"). Core drops an absolute URL and logs which one.
type CommerceEndpoints struct {
	// Cart is a GET returning this visitor's cart as an HTML fragment.
	Cart string `json:"cart,omitempty"`
	// AddToCart is a POST. It receives the product id and, when the product has them, the shopper's
	// variation answers.
	AddToCart string `json:"add_to_cart,omitempty"`
	// Checkout and Account are pages you own.
	Checkout string `json:"checkout,omitempty"`
	Account  string `json:"account,omitempty"`
	// Reviews is a GET answering ONE product's reviews (and your review form) as an HTML fragment. Core's
	// Product Reviews widget asks it with `?sku=<the product's id>` — the id your Products/Product answer —
	// and draws the answer inside the site's page; the form in it is sent by the shell (see "Forms in your
	// fragments" above). Leave it empty and the widget draws nothing.
	Reviews string `json:"reviews,omitempty"`
	// StockAlert is a POST taking a sold-out item's back-in-stock request: the product id, the shopper's variation
	// answers (as AddToCart receives them) and `email`; it answers JSON {"status", "message"} — subscribed, already
	// or refused, and the sentence the shopper reads. Core's add-to-cart widget draws a "notify me" form beside a
	// sold-out item's button only while it is set, so set it only while the shop takes requests and leave it empty
	// otherwise. The request and the answer are StockAlertRequest and StockAlertResult. From v0.22.0.
	StockAlert string `json:"stock_alert,omitempty"`
	// StockAlertConsent is the sentence the form shows under the email box — how the address is used, in the
	// shop's words. Empty: Core's own sentence, in the
	// page's language. Either way Core links the site's privacy notice beside it, and the form sends the sentence it
	// showed with the request (`consent_text`), so what the shopper agreed to can be kept. From v0.23.0.
	StockAlertConsent string `json:"stock_alert_consent,omitempty"`
	// Express is a POST taking an ExpressRequest as JSON and answering an ExpressAnswer as JSON: the express wallet
	// buttons' one door into your checkout (v0.58.0, EXPERIMENTAL, commerceexpress.go). Core's express widget calls it
	// from the visitor's browser, on your route, so your basket's cookie goes with it. Set it only while the shop offers
	// express checkout; empty, Core draws no wallet buttons.
	Express string `json:"express,omitempty"`
	// PaymentMarks are the marks of every way your checkout takes money today, for Core's payment-methods strip: the
	// gateway methods you offer (each PaymentOption.Marks, from Payments.Methods) and your own offline methods
	// (PaymentMarkBankTransfer, PaymentMarkCashOnDelivery) — each one of PaymentMarks(), none twice, in the order to
	// draw them. Yours, not Core's, because only you know which methods your checkout offers: the strip may never show
	// a method a buyer then cannot choose. Empty draws no strip (v0.58.0).
	PaymentMarks []string `json:"payment_marks,omitempty"`
	// SearchSuggest is a GET answering what a shopper's search box offers as they type, as JSON CommerceSearchAnswer
	// (v0.69.0): `?q=<what they typed>&limit=<hits>` — your products that match, with their picture and price for the
	// viewer, the searches it completes to, and the search you ran instead when a word was a typo. Core's search box
	// scoped to your products asks it beside its own search, so a shop on a site without a typo-tolerant search engine
	// still forgives "candel". Answer in the visitor's language (VisitorLocale) and for the signed-in viewer's price
	// group; never cache it shared. Empty, the box asks Core's search alone.
	SearchSuggest string `json:"search_suggest,omitempty"`
	// LookQuote is a POST taking a LookQuoteRequest as JSON and answering a LookQuoteAnswer as JSON, or a
	// LookQuoteRefusal (v0.74.0, EXPERIMENTAL, commercelookquote.go): what up to MaxLookQuoteLines of your variants, by
	// SKU, cost together as a basket of their own — each line at the visitor's price, your automatic discounts on that
	// set and the total — before anything is put in the basket. A widget that sells pieces together (a lookbook's "shop
	// the look", another plugin's) asks it from the visitor's browser, on your route, so your basket cookie and the
	// visitor's sign-in go with it; it learns the path from WidgetRenderRequest.Shop. It changes nothing. Answer with
	// Cache-Control: no-store, never cached shared. Empty, such a widget shows no look price.
	LookQuote string `json:"look_quote,omitempty"`
	// Basket is a GET answering the visitor's basket as JSON — {"lines": [{"sku", "qty"}, ...]}, a BasketAnswer
	// (v0.75.0, EXPERIMENTAL, commercebasket.go) — same-origin from the visitor's browser, so your basket cookie and the
	// visitor's sign-in go with it. Spell the keys "sku" and "qty" exactly (a browser's script reads line.sku); more keys
	// beside them are yours. Cart is the HTML to draw; this is the data a widget reads: to reconcile what its adds put
	// in the basket, and to know whether the basket holds only a look (BasketAnswer.HoldsOnly), the one case where a
	// LookQuote's saving is the checkout's. Answer with Cache-Control: no-store, never cached shared. Empty, a widget
	// cannot read the basket and shows no look saving.
	Basket string `json:"basket,omitempty"`
	// ItemOptions is a GET answering one item's options as JSON — `?sku=<the product's or a variant's SKU>`, an ItemOptionsAnswer
	// (v0.89.0, EXPERIMENTAL, shopoptions.go, docs/SHOP_OPTIONS.md): its option groups with each price as this viewer
	// pays it, and its buyer-chosen amount when it has one — same-origin from the visitor's browser, in the visitor's
	// language, Cache-Control: no-store. A widget that lets a buyer choose draws from it and posts the picks with
	// AddToCart (AddToCartRequest.Choices), so the price it shows is the price charged. Empty, no widget draws choices.
	ItemOptions string `json:"item_options,omitempty"`
	// Challenge names the bot check the storefront may show for this shop — one of Challenges(), "" for none (v0.98.0,
	// EXPERIMENTAL). While it is named, Core opens that provider's fixed origins on the site's public pages and only
	// there, and its shop widgets load the provider's script when one of your fragments asks: mark the place inside the
	// form with `<div data-pb-challenge="turnstile" data-sitekey="...">` (the provider you named, the merchant's own
	// site key). The provider puts its token in a field of the form (Turnstile "cf-turnstile-response", hCaptcha
	// "h-captcha-response", Friendly Captcha "frc-captcha-response"), which you verify on your server with the merchant's
	// secret, over your own network grant. A fragment without the marker loads nothing.
	Challenge string `json:"challenge,omitempty"`
	// Markets are the markets a visitor may choose, in the order to offer them; none, and the shop has its main prices alone
	// (v0.99.0, EXPERIMENTAL, commercemarkets.go). While there is one, Core lets no shared cache outside it (a CDN) keep a
	// page of the site, because one page address then has several prices. Emit EventCommerceEndpointsChanged when a market is
	// switched on or off, or its name or currency changes.
	Markets []CommerceMarket `json:"markets,omitempty"`
	// MainCurrency is the ISO 4217 code of the main prices, which the market widget offers beside the markets.
	MainCurrency string `json:"main_currency,omitempty"`
	// Market is where a visitor chooses: a POST of the form field "market" — a Markets key, or "" for the main prices —
	// that sets CommerceMarketCookie, moves the visitor's basket to that market and answers 204; 404 for a market
	// that is no longer there. A GET answers a CommerceMarketAnswer. Both same-origin, Cache-Control: no-store.
	Market string `json:"market,omitempty"`
	// MemberPrices says that some signed-in buyers have prices of their own (a wholesale group, a members' group): your
	// PriceGroup names a group for somebody today (v0.99.0, EXPERIMENTAL). One page address then has several prices for the
	// other reason, and Core lets no shared cache outside it (a CDN) keep a page of the site, exactly as while there is one of
	// Markets. False, or left out, is as before: a CDN may keep the public page and hand it to a member too. Emit
	// EventCommerceEndpointsChanged when it changes. Your PriceGroup decides whose price it is; this never does.
	MemberPrices bool `json:"member_prices,omitempty"`
}

// Commerce is the interface a shop plugin implements.
type Commerce interface {
	// Products answers a catalogue widget. The same answer for every visitor, so its output is cacheable
	// with the page — never vary it by who is asking, because you are not told and the page is shared. The one
	// exception is the price group your CommercePriceGroups named, which arrives as q.Viewer.
	Products(ctx context.Context, q CommerceQuery) ([]CommerceProduct, error)
	// Product resolves the item a single-product page is about. found=false renders nothing rather than
	// an empty frame.
	Product(ctx context.Context, id string) (p CommerceProduct, found bool)
	// Endpoints are the URLs the client shells call.
	Endpoints(ctx context.Context) CommerceEndpoints
}

// CommerceCounter is an OPTIONAL extra: how many products a query matches, so a catalogue that pages can
// say "showing 1–12 of 240". Return ok=false if your engine cannot count cheaply — the widget loses that
// one line, which is better than a wrong total.
//
// The query you receive has no Limit or Offset: the count is about the whole result set.
type CommerceCounter interface {
	CountProducts(ctx context.Context, q CommerceQuery) (total int, ok bool)
}

// CommerceProductPages is an OPTIONAL extra: the product a content item — a product's own page — is, so a product widget
// placed on that page with no product chosen draws it. Core asks with the page's content id; the answer is the same
// product, priced the same way, that Product(ctx, sku) would give. found=false means the page is no product's, and the
// widget draws nothing. Answered by the hook commerce.product_for_content, which Serve subscribes only for a shop that
// implements this.
type CommerceProductPages interface {
	ProductForContent(ctx context.Context, contentID string) (p CommerceProduct, found bool)
}

// grossPricesKey carries Core's price-display decision to a hook whose Go signature cannot take it.
//
// THE PAYLOAD IS THE WIRE TRUTH and this is only the Go surface of it. Every commerce hook receives
// `show_prices_including_tax` in its JSON, because a plugin written in another language reads the payload
// and has no Go context to read; DispatchCommerceHook lifts it into the context so `Product(ctx, id)` —
// whose signature is published and may not change under existing plugins (additive only) — can still see
// it. One fact, one place on the wire, two ways to reach it in-process.
type grossPricesKey struct{}

// ShowPricesIncludingTax reports whether Core says a consumer price on this site must include tax.
//
// It answers false when nothing set it, which is the safe direction: a shop rendering net prices where
// gross is wanted is the state every install is in today.
func ShowPricesIncludingTax(ctx context.Context) bool {
	v, _ := ctx.Value(grossPricesKey{}).(bool)
	return v
}

// commerceViewerKey carries the price group's viewer to Product, as grossPricesKey carries the price display.
type commerceViewerKey struct{}

// CommerceViewerOf is the signed-in visitor in a price group this commerce hook is drawn for (CommerceViewer), or
// false for the public price.
func CommerceViewerOf(ctx context.Context) (CommerceViewer, bool) {
	v, ok := ctx.Value(commerceViewerKey{}).(CommerceViewer)
	return v, ok
}

// withCommerceViewer puts a payload's viewer in the context; one with no group is no viewer.
func withCommerceViewer(ctx context.Context, v *CommerceViewer) context.Context {
	if v == nil || v.UserID == "" || v.PriceGroup == "" {
		return ctx
	}
	return context.WithValue(ctx, commerceViewerKey{}, *v)
}

// commerceLocaleKey carries the page's language to Product and ProductForContent, as commerceViewerKey carries the
// viewer.
type commerceLocaleKey struct{}

// CommerceLocaleOf is the language the page this commerce hook is drawn for is in (CommerceQuery.Locale), or false when
// Core did not say (an older Core): answer in your own language then.
func CommerceLocaleOf(ctx context.Context) (string, bool) {
	l, ok := ctx.Value(commerceLocaleKey{}).(string)
	return l, ok && l != ""
}

// withCommerceLocale puts a payload's locale in the context; one that is no language code (two or three lowercase
// letters, as VisitorLocale reads one) is no locale.
func withCommerceLocale(ctx context.Context, l string) context.Context {
	if !validLocaleCode(l) {
		return ctx
	}
	return context.WithValue(ctx, commerceLocaleKey{}, l)
}

// validLocaleCode is a language code as Core sends one: two or three lowercase ASCII letters.
func validLocaleCode(l string) bool {
	if len(l) < 2 || len(l) > 3 {
		return false
	}
	for i := 0; i < len(l); i++ {
		if l[i] < 'a' || l[i] > 'z' {
			return false
		}
	}
	return true
}

// commerceCtx is the context a commerce hook's answer is drawn in: the price display, the viewer, the
// language and the market.
func commerceCtx(ctx context.Context, gross bool, v *CommerceViewer, locale, market string) context.Context {
	return withCommerceMarket(withCommerceLocale(withCommerceViewer(withGrossPrices(ctx, gross), v), locale), market)
}

// validQueryFilters refuses a query whose filters Core never sends (CommerceFilters.Validate).
func validQueryFilters(q CommerceQuery) error {
	if q.Filters == nil {
		return nil
	}
	return q.Filters.Validate()
}

// withGrossPrices is how the dispatcher puts it there.
func withGrossPrices(ctx context.Context, v bool) context.Context {
	if !v {
		return ctx
	}
	return context.WithValue(ctx, grossPricesKey{}, true)
}

// ServeCommerce runs a plugin whose whole job is the shop. Use Serve with your own Handler and
// DispatchCommerceHook when your plugin does other things too.
//
// YOUR CART ENDPOINTS ARE SERVED TOO when c is also an http.Handler: ServeCommerce starts it on the plugin's
// route (StartHTTP), which is what the `route` capability and route_prefix in the manifest are for. It has to
// be — Endpoints names paths under your prefix that the storefront's shells call from the browser, and
// before this, a shop built on ServeCommerce answered every product question and 502'd every "add to cart"
// (the 2026-09-23 plugin hunt's M15). A Commerce that is not an http.Handler serves no route at all.
func ServeCommerce(c Commerce) {
	Serve(&commerceOnlyHandler{c: c})
}

type commerceOnlyHandler struct {
	c    Commerce
	core *Core
}

func (h *commerceOnlyHandler) Init(ctx context.Context, core *Core) (InitResult, error) {
	h.core = core
	// Subscribed unconditionally, like the search and auth hooks: Core delivers them only to a plugin
	// granted `commerce`, so asking without the capability is harmless — and not asking WITH it would be
	// a plugin that installs cleanly and is then never asked for a single product.
	res := InitResult{Hooks: []string{
		HookCommerceProducts, HookCommerceProduct, HookCommerceEndpoints, HookCommerceCount,
	}}
	if _, ok := h.c.(CommercePriceGroups); ok {
		res.Hooks = append(res.Hooks, HookCommercePriceGroup)
	}
	if _, ok := h.c.(CommerceProductPages); ok {
		res.Hooks = append(res.Hooks, HookCommerceProductForContent)
	}
	if _, ok := h.c.(CommerceFacets); ok {
		res.Hooks = append(res.Hooks, HookCommerceFacets)
	}
	if routes, ok := h.c.(http.Handler); ok {
		addr, err := StartHTTP(routes)
		if err != nil {
			return InitResult{}, err
		}
		res.RouteAddr = addr
	}
	return res, nil
}

func (h *commerceOnlyHandler) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	out, handled, err := DispatchCommerceHook(ctx, h.core, h.c, hook, payload)
	if !handled {
		return nil, fmt.Errorf("unknown hook %q", hook)
	}
	return out, err
}

func (h *commerceOnlyHandler) HandleEvent(context.Context, string, []byte) error { return nil }

// DispatchCommerceHook routes one commerce hook to c. handled=false means it was not a commerce hook, so
// a plugin that does several things can pass it on rather than failing it.
func DispatchCommerceHook(ctx context.Context, _ *Core, c Commerce, hook string, payload []byte) (out []byte, handled bool, err error) {
	switch hook {
	case HookCommerceProducts:
		var q CommerceQuery
		if err := json.Unmarshal(payload, &q); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.products payload: %w", err)
		}
		if err := validQueryFilters(q); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.products payload: %w", err)
		}
		products, err := c.Products(commerceCtx(ctx, q.ShowPricesIncludingTax, q.Viewer, q.Locale, q.Market), q)
		if err != nil {
			return nil, true, err
		}
		for _, p := range products {
			if err := p.Validate(); err != nil {
				return nil, true, err
			}
		}
		// A nil slice marshals as null, and a caller reading `.products[0]` on null is a crash in
		// whatever language reads it next. An empty catalogue is a list with nothing in it.
		if products == nil {
			products = []CommerceProduct{}
		}
		b, err := json.Marshal(map[string]any{"products": products})
		return b, true, err

	case HookCommerceProduct:
		var in struct {
			ID                     string          `json:"id"`
			ShowPricesIncludingTax bool            `json:"show_prices_including_tax,omitempty"`
			Viewer                 *CommerceViewer `json:"viewer,omitempty"`
			Locale                 string          `json:"locale,omitempty"`
			Market                 string          `json:"market,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.product payload: %w", err)
		}
		p, found := c.Product(commerceCtx(ctx, in.ShowPricesIncludingTax, in.Viewer, in.Locale, in.Market), in.ID)
		if !found {
			// An explicit null, not an omitted key: "we looked and there is no such product" and "the
			// plugin did not answer" must not be the same bytes.
			return []byte(`{"product":null}`), true, nil
		}
		if err := p.Validate(); err != nil {
			return nil, true, err
		}
		b, err := json.Marshal(map[string]any{"product": p})
		return b, true, err

	case HookCommerceEndpoints:
		ep := c.Endpoints(ctx)
		if err := validMarks(ep.PaymentMarks); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.endpoints payment_marks: %w", err)
		}
		if err := validChallenge(ep.Challenge); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.endpoints challenge: %w", err)
		}
		if err := ep.ValidateMarkets(); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.endpoints: %w", err)
		}
		b, err := json.Marshal(ep)
		return b, true, err

	case HookCommerceCount:
		counter, ok := c.(CommerceCounter)
		if !ok {
			// Not an error: counting is optional, and an error here would be logged on every page of
			// every catalogue that pages.
			return []byte(`{}`), true, nil
		}
		var q CommerceQuery
		if err := json.Unmarshal(payload, &q); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.count payload: %w", err)
		}
		if err := validQueryFilters(q); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.count payload: %w", err)
		}
		total, answered := counter.CountProducts(commerceCtx(ctx, q.ShowPricesIncludingTax, q.Viewer, q.Locale, q.Market), q)
		if !answered {
			return []byte(`{}`), true, nil
		}
		b, err := json.Marshal(map[string]any{"total": total})
		return b, true, err

	case HookCommerceProductForContent:
		pages, ok := c.(CommerceProductPages)
		if !ok {
			return []byte(`{"product":null}`), true, nil
		}
		var in struct {
			ContentID              string          `json:"content_id"`
			ShowPricesIncludingTax bool            `json:"show_prices_including_tax,omitempty"`
			Viewer                 *CommerceViewer `json:"viewer,omitempty"`
			Locale                 string          `json:"locale,omitempty"`
			Market                 string          `json:"market,omitempty"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.product_for_content payload: %w", err)
		}
		if in.ContentID == "" {
			return []byte(`{"product":null}`), true, nil
		}
		p, found := pages.ProductForContent(commerceCtx(ctx, in.ShowPricesIncludingTax, in.Viewer, in.Locale, in.Market), in.ContentID)
		if !found {
			return []byte(`{"product":null}`), true, nil
		}
		if err := p.Validate(); err != nil {
			return nil, true, err
		}
		b, err := json.Marshal(map[string]any{"product": p})
		return b, true, err

	case HookCommerceFacets:
		var in struct {
			CommerceQuery
			Want []string `json:"want"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.facets payload: %w", err)
		}
		if err := validQueryFilters(in.CommerceQuery); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.facets payload: %w", err)
		}
		if err := validFacetWant(in.Want); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.facets payload: %w", err)
		}
		facets, ok := c.(CommerceFacets)
		if !ok || len(in.Want) == 0 {
			return []byte(`{"facets":[]}`), true, nil
		}
		q := in.CommerceQuery
		got, err := facets.Facets(commerceCtx(ctx, q.ShowPricesIncludingTax, q.Viewer, q.Locale, q.Market), q, in.Want)
		if err != nil {
			return nil, true, err
		}
		if err := validFacets(in.Want, got); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.facets answer: %w", err)
		}
		if got == nil {
			got = []CommerceFacet{}
		}
		b, err := json.Marshal(map[string]any{"facets": got})
		return b, true, err

	case HookCommercePriceGroup:
		groups, ok := c.(CommercePriceGroups)
		if !ok {
			return []byte(`{"price_group":""}`), true, nil
		}
		var in struct {
			UserID string `json:"user_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, fmt.Errorf("nilda: commerce.price_group payload: %w", err)
		}
		if in.UserID == "" {
			return []byte(`{"price_group":""}`), true, nil
		}
		g, err := groups.PriceGroup(ctx, in.UserID)
		if err != nil {
			return nil, true, err
		}
		if !ValidPriceGroup(g) {
			return nil, true, fmt.Errorf("nilda: price group %q is not at most %d printable ASCII characters", g, MaxPriceGroupLength)
		}
		b, err := json.Marshal(map[string]string{"price_group": g})
		return b, true, err
	}
	return nil, false, nil
}
