package nilda

import (
	"context"
	"encoding/json"
	"sort"
)

// The two capabilities that let a plugin put something on a PUBLIC page: `widget` and `render.assets`.
//
// Both were reachable before this file existed, in the sense that Core dispatched hooks for them and a
// plugin could answer. What was missing is the only part that matters to an author: the shape. Core
// marshals a request struct, sends the JSON, and unmarshals a response struct — and those structs live in
// Core's `internal/`, which by Go's own rules no plugin can import. An author's options were to
// reverse-engineer field names from a repository they may not have, or to guess. Guessing wrong is silent:
// a mismatched key unmarshals into a zero value, and a widget that renders nothing looks exactly like a
// widget whose plugin is not running.
//
// So these are MIRRORS. The JSON tags here must match Core's exactly or the seam is dead. Two tests hold
// that line: widgets_test.go feeds in payloads copied byte-for-byte from what Core marshals, and Core's own
// sdk_mirror_test.go — the only place that can import both sides — fails if either struct drifts.
//
// The interfaces below are the point of the file. Implement WidgetProvider and you never see a hook name
// or a byte slice; Serve intercepts the two widget hooks and does the JSON. Implement AssetProvider and
// the `render.assets` subscription is added for you, because "I implemented the interface but forgot to
// list the hook in InitResult" is a bug with no symptom.

// Hook names Core dispatches for these two capabilities. Exported because a plugin that would rather
// handle them by hand in HandleHook still needs to match on something other than a string literal.
const (
	// HookWidgetDescribe asks the plugin what widgets it offers. Core sends `{}` and expects the widget
	// list. Like every hook it arrives only at a plugin that SUBSCRIBED to it, under the `widget` grant —
	// Core's Host.Call refuses anything else. Serve subscribes it for you when your Handler implements
	// WidgetProvider; a plugin answering it by hand in HandleHook lists it in InitResult.Hooks itself.
	HookWidgetDescribe = "widget.describe"
	// HookWidgetRender asks for one widget's HTML. Subscribed the same way, under the same grant.
	HookWidgetRender = "widget.render"
	// HookRenderAssets asks for the scripts to add to a public page. It arrives only if "render.assets" is in
	// InitResult.Hooks, under the `render.assets` grant; Serve adds it for a Handler that implements
	// AssetProvider.
	HookRenderAssets = "render.assets"
)

// Widget field types Core's page builder understands. A field with any other type is DROPPED — silently,
// on Core's side — so this list is the contract rather than a suggestion.
//
// It used to be seven types where Core accepts twenty-plus, which made a whole class of widget impossible to
// write as a plugin: no repeater, so no list-shaped widget at all; no media beyond a single image; no date,
// no colour, no icon. A plugin author hitting that had no way to know whether the type was unsupported or
// their spelling was wrong, because the failure is a dropped field with no message.
//
// KEEPING IT IN STEP IS ENFORCED, NOT REMEMBERED. Core depends on this module, so `FieldTypes()` below is
// walked by a test in Core (`internal/plugin/sdk_mirror_test.go`, TestTheSDKFieldVocabularyMatchesCore)
// that asserts every type here is one its field registry (`internal/contenttype`) actually accepts, and
// that every type Core has is either here or declared there as not for plugins, with the reason. Adding a
// type to Core without adding it here is a build failure there, not a discovery by a plugin author.
const (
	// Text-like.
	FieldText     = "text"
	FieldTextarea = "textarea"
	FieldRichText = "richtext"
	FieldLink     = "link"
	FieldURL      = "url"
	FieldEmail    = "email"
	FieldPhone    = "phone"
	FieldColor    = "color"
	// FieldIcon is a name from Core's bundled icon catalogue, not an arbitrary string: the picker offers
	// what the build ships, and an unknown name renders nothing.
	FieldIcon = "icon"

	// Numeric.
	FieldNumber = "number"
	FieldRange  = "range"
	// FieldScale is a bounded whole number — a rating, an NPS score, a 1-to-5 answer.
	FieldScale = "scale"

	FieldBoolean = "boolean"

	// Date and time.
	FieldDate     = "date"
	FieldTime     = "time"
	FieldDateTime = "datetime"

	// Choice. FieldSelect and FieldRadio take one value; the other two take several.
	FieldSelect      = "select"
	FieldRadio       = "radio"
	FieldMultiSelect = "multiselect"
	FieldCheckbox    = "checkbox"

	// Media. Values are Core media IDs, resolved at render — a plugin never handles the file.
	FieldImage   = "image"
	FieldFile    = "file"
	FieldGallery = "gallery"

	// Structural. A repeater is what makes a LIST-shaped widget possible at all: rows of sub-fields the
	// author adds, reorders and removes. Its sub-fields go in WidgetField.Fields.
	FieldRepeater = "repeater"
	FieldGroup    = "group"

	// FieldLikert is a matrix: statements down the side, a shared answer scale across the top. Its rows go
	// in WidgetField.Rows and its columns in Choices.
	FieldLikert = "likert"

	// Display-only. A message shows text in the inspector and collects nothing.
	FieldMessage = "message"

	// FieldHTML is the other display-only one: a block of formatted text rather than a line of it — an
	// explanation with a list in it, or a consent line with a link. It is sanitised on Core's side at
	// render, so a plugin declares it exactly as it declares a message and is not trusted with markup.
	//
	// Both exist because an author uses them for different things, and giving them one type means the
	// short instruction inherits whatever the block was styled with.
	FieldHTML = "html"
)

// FieldTypes returns every type a plugin widget may declare, sorted.
//
// Exported so the contract can be CHECKED rather than described: Core walks this list in a test and fails
// if it names a type Core would drop, or omits one Core accepts. That is what makes "the vocabulary is
// shared" a fact about the build instead of a claim in a document.
func FieldTypes() []string {
	out := []string{
		FieldText, FieldTextarea, FieldRichText, FieldLink, FieldURL, FieldEmail, FieldPhone,
		FieldColor, FieldIcon, FieldNumber, FieldRange, FieldScale, FieldBoolean,
		FieldDate, FieldTime, FieldDateTime,
		FieldSelect, FieldRadio, FieldMultiSelect, FieldCheckbox,
		FieldImage, FieldFile, FieldGallery,
		FieldRepeater, FieldGroup, FieldLikert, FieldMessage, FieldHTML,
	}
	sort.Strings(out)
	return out
}

// Limits Core enforces on these two surfaces. Exceeding one is not an error a plugin is told about — the
// excess is dropped and logged on Core's side — so they are here to be designed against rather than
// discovered.
const (
	// MaxWidgetsPerPlugin is how many widgets one plugin may contribute; the rest are ignored.
	MaxWidgetsPerPlugin = 20
	// MaxWidgetHTMLBytes caps one rendered widget. Larger output is not truncated: the widget draws as a
	// failed one (see WidgetProvider.RenderWidget). A widget may declare its own cap, up to
	// MaxWidgetHTMLBytesCeiling (WidgetDef.MaxHTMLBytes).
	MaxWidgetHTMLBytes = 64 << 10
	// MaxAssetsPerPlugin is how many scripts one plugin may add to a page.
	MaxAssetsPerPlugin = 5
)

// WidgetField is one typed control shown in the page builder for a widget's configuration.
type WidgetField struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Type     string `json:"type"` // one of the Field* constants
	Required bool   `json:"required,omitempty"`
	// Choices are the options for FieldSelect, FieldRadio, FieldMultiSelect and FieldCheckbox. A choice
	// field with none is dropped: an empty dropdown is a control nobody can answer.
	Choices []string `json:"choices,omitempty"`
	// Fields are the sub-fields of a FieldRepeater or FieldGroup — the rows an author adds and reorders.
	// This is what makes a list-shaped widget expressible at all, and it is why the type is recursive.
	//
	// ONE LEVEL. Core validates nested structures, but a repeater inside a repeater inside a repeater is an
	// inspector nobody can use; the limit is stated here so it is designed against rather than discovered.
	Fields []WidgetField `json:"fields,omitempty"`
	// Min, Max and Step bound FieldNumber, FieldRange and FieldScale. Pointers because unset and zero are
	// different answers: a scale starting at 0 is a real scale, and defaulting an unset Min to 0 would
	// silently move every 1-to-5 rating down a notch.
	// One declaration per line, and not for style: `Min, Max, Step *float64 \`json:"min,omitempty"\`` gives
	// all THREE the tag "min", and Go's encoder drops a duplicated tag entirely — so a 1-to-5 scale with
	// 0.5 steps serialised as `{}`. Every numeric bound a widget could declare was silently discarded, in
	// every direction, since the field was written. `go vet` names it; nothing else did.
	Min  *float64 `json:"min,omitempty" jsonschema:"-"`
	Max  *float64 `json:"max,omitempty" jsonschema:"-"`
	Step *float64 `json:"step,omitempty" jsonschema:"-"`
	// Rows are the statements of a FieldLikert — the questions down the side, answered with Choices across
	// the top. Separate from Choices because they are different axes, and a single list cannot be both.
	Rows []string `json:"rows,omitempty"`
	// Placeholder and Help are inspector affordances. Help is where a plugin explains a field it could not
	// name clearly enough — better there than in a README nobody reads while configuring a widget.
	Placeholder string `json:"placeholder,omitempty"`
	Help        string `json:"help,omitempty"`
	// MaxLength and Pattern hold a text's value (FieldText, FieldTextarea, FieldEmail): at most MaxLength
	// characters, and matching Pattern, a Go (RE2) regexp matched UNANCHORED as Core matches it — write ^…$ to
	// hold the whole value. MinItems and MaxItems hold a list's (FieldRepeater's rows, FieldGallery,
	// FieldMultiSelect, FieldCheckbox). Zero is unset. WidgetDef.Validate says which declarations are well formed
	// (v0.73.0). CORE DOES NOT READ THEM YET: its plugin WidgetField has no such keys, so until the Core release that
	// mirrors them (CHANGELOG v0.73.0) they reach Core and are ignored — declare them, and keep checking the value in
	// RenderWidget.
	MaxLength int    `json:"max_length,omitempty"`
	MinItems  int    `json:"min_items,omitempty"`
	MaxItems  int    `json:"max_items,omitempty"`
	Pattern   string `json:"pattern,omitempty"`
}

// WidgetDef is one widget as the plugin offers it.
type WidgetDef struct {
	// Type is the plugin's LOCAL name, e.g. "product-grid". Core namespaces it as "<plugin key>.<type>"
	// using the key it already knows — a plugin cannot claim another's namespace by returning one here.
	Type     string        `json:"type"`
	Label    string        `json:"label"`
	Category string        `json:"category,omitempty"`
	Fields   []WidgetField `json:"fields,omitempty"`
	// MaxHTMLBytes raises (or lowers) this widget's render cap: 0 is MaxWidgetHTMLBytes, and the most is
	// MaxWidgetHTMLBytesCeiling (v0.73.0). Core does not read it yet: until the release that does, every widget is
	// held to MaxWidgetHTMLBytes.
	MaxHTMLBytes int `json:"max_html_bytes,omitempty"`
}

// FormReplacement declares that one of YOUR widgets replaces a form the site's template ships — the
// booking-request form a visitor fills in today, becoming the plugin's own widget with no page edit.
//
// It is the manifest's "form_replacements" (at most 4 entries, at most 8 slugs each; a slug matches
// ^[a-z0-9][a-z0-9-]{1,58}$; declaring it needs the `widget` capability). FormSlugs names the form widgets
// by their slug — the template's "ask-for-a-table", "ask-for-an-appointment" — and Widget is one of the
// plugin's OWN widget types: the local name of WidgetDef, not "<key>.<type>". Config is the widget's
// settings, written the way the page builder stores them.
//
// Core acts on it each time the plugin is switched on, and when a whole-site template is applied while it runs (for the
// pages that apply made), and never edits a live page behind the owner's back: it copies each page whose layout holds a
// matching form widget, swaps the form for yours, and offers the result as a release for the OWNER to review and publish.
// The page, its working version and its live tree are untouched until they do, and on a plan without releases nothing is
// created — the owner is told to add the widget by hand instead. The hosted build, where Core writes a new site's pages
// itself, does not read this: it places only Nilda's own booking widget.
type FormReplacement struct {
	FormSlugs []string       `json:"form_slugs"`
	Widget    string         `json:"widget"`
	Config    map[string]any `json:"config,omitempty"`
}

// WidgetRenderRequest is what Core sends for one widget render.
//
// Deliberately PAGE-level: there is no user, session or request here, and that is not an oversight. Rendered
// pages are cached, so a widget that varied by viewer would serve one visitor's output to the next. Anything
// per-viewer belongs in the browser, against the plugin's own `route`.
type WidgetRenderRequest struct {
	Type    string         `json:"type"` // the local name, namespace already stripped
	Config  map[string]any `json:"config,omitempty"`
	Kind    string         `json:"kind"` // home | single | archive | search | notfound | …
	Locale  string         `json:"locale,omitempty"`
	RTL     bool           `json:"rtl,omitempty"`
	Title   string         `json:"title,omitempty"`
	URL     string         `json:"url,omitempty"`
	SiteURL string         `json:"site_url,omitempty"`
	// Preview is true when this render is the page builder's canvas or a share-link preview of a draft, not
	// a visitor's page; a widget that records where it lives must skip it.
	Preview bool `json:"preview,omitempty"`
	// Shop is the site's shop's doors (v0.74.0): the active shop plugin's CommerceEndpoints as Core kept them — only
	// same-origin paths under the shop's own route — so a widget of ANY plugin can call the shop from the visitor's
	// browser (AddToCart, Cart, LookQuote) instead of hard-coding a path that is another plugin's private choice. Nil
	// when no shop is active. The same for every visitor, so it is page-level like the rest of this request: put the
	// paths you need on your markup (data-* attributes, HTML-escaped) and let your ScriptAsset call them. An empty path
	// is a door that shop does not serve — draw nothing that needs it.
	Shop *CommerceEndpoints `json:"shop,omitempty"`
}

// RenderAssetsRequest is what Core sends once per public page render to each `render.assets` subscriber.
type RenderAssetsRequest struct {
	PageKind string `json:"page_kind"` // home | single | archive | search | notfound | …
	Locale   string `json:"locale"`
}

// ScriptAsset is one script a plugin adds to a page.
//
// A PATH, never markup: Core renders the <script> tag itself, so there is nothing for a plugin to inject
// through. Src must be root-relative, same-origin, and under this plugin's own declared route prefix
// ("/shop/cart.js" for a plugin serving "/shop"). An absolute URL, a protocol-relative "//host/x.js", or a
// path under someone else's prefix is dropped — a plugin cannot pull third-party JavaScript onto the site.
// Src therefore requires the `route` capability as well: a plugin that serves no paths owns none.
type ScriptAsset struct {
	Src   string `json:"src"`
	Defer bool   `json:"defer,omitempty"` // the sane default for a UI script
	Async bool   `json:"async,omitempty"`
}

// WidgetProvider is implemented by a plugin that contributes page-builder widgets. Requires the `widget`
// capability; without it Core never asks, and these methods are never called.
type WidgetProvider interface {
	// Widgets returns the catalogue. Called when the plugin set changes, not per page — treat it as static.
	Widgets() []WidgetDef
	// RenderWidget returns the widget's HTML.
	//
	// SANITIZED by Core before it reaches a page, with its COMPONENT policy: <script>, <iframe>, on* event
	// handlers, javascript: URLs and the style attribute are removed; `class` and `data-*` are KEPT, so the
	// theme can style your markup and your ScriptAsset can find it and read its state. Anything that runs
	// belongs in a ScriptAsset served from the plugin's own route, not in this string.
	//
	// An error, or output over MaxWidgetHTMLBytes, renders nothing on a visitor's page, and on the editor's
	// canvas a box saying the widget could not be shown. A page is never failed by a plugin.
	RenderWidget(ctx context.Context, req WidgetRenderRequest) (string, error)
}

// AssetProvider is implemented by a plugin that loads its own script on public pages. Requires the
// `render.assets` capability and `route`: the scripts are served from the plugin's own route prefix, and Core
// refuses a manifest declaring the first without the second.
//
// Implementing it subscribes the plugin to the hook automatically — see Serve.
type AssetProvider interface {
	// FooterScripts returns the scripts for this page, or nil for none. Called on every uncached public
	// render, so it must not block: no network, no database, just a decision.
	FooterScripts(ctx context.Context, req RenderAssetsRequest) []ScriptAsset
}

// widgetDescribeResponse / widgetRenderResponse / renderAssetsResponse are the wire envelopes. Unexported:
// an author who implements the interfaces never constructs one, and an author who handles the hooks by hand
// is better served by the documented JSON than by a type that would then be part of the SDK's API.
type widgetDescribeResponse struct {
	Widgets []WidgetDef `json:"widgets"`
}

type widgetRenderResponse struct {
	HTML string `json:"html"`
}

type renderAssetsResponse struct {
	FooterScripts []ScriptAsset `json:"footer_scripts,omitempty"`
}

// dispatchProvided handles the hooks the optional interfaces cover, and reports whether it did.
//
// Returning ok=false rather than an error for an unrecognised hook is what keeps this composable: Serve
// tries it first and falls through to the author's HandleHook, so implementing WidgetProvider does not take
// "widget.render" away from a plugin that also wants to see it.
func dispatchProvided(ctx context.Context, h Handler, hook string, payload []byte) (out []byte, ok bool, err error) {
	// The account hooks are answered for a plugin that implements AccountHandler (account.go): implementing it is
	// the whole job, as it is for a payment gateway.
	if ah, is := h.(AccountHandler); is {
		if out, handled, err := DispatchAccount(ctx, hook, payload, ah); handled {
			return out, true, err
		}
	}
	switch hook {
	case HookWidgetDescribe:
		wp, is := h.(WidgetProvider)
		if !is {
			return nil, false, nil
		}
		// An explicit empty list, not null: Core unmarshals this, and `{"widgets":null}` and
		// `{"widgets":[]}` are the same to it, but only one of them reads as an answer. A widget whose
		// limits Core could not honour is dropped and logged (describedWidgets).
		raw, err := json.Marshal(widgetDescribeResponse{Widgets: describedWidgets(wp.Widgets())})
		return raw, true, err

	case HookWidgetRender:
		wp, is := h.(WidgetProvider)
		if !is {
			return nil, false, nil
		}
		var req WidgetRenderRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, err
		}
		html, err := wp.RenderWidget(ctx, req)
		if err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(widgetRenderResponse{HTML: html})
		return raw, true, err

	case HookWidgetCheck:
		return dispatchWidgetCheck(ctx, h, payload)

	case HookRenderAssets:
		ap, is := h.(AssetProvider)
		if !is {
			return nil, false, nil
		}
		var req RenderAssetsRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, err
		}
		raw, err := json.Marshal(renderAssetsResponse{FooterScripts: ap.FooterScripts(ctx, req)})
		return raw, true, err

	// Link targets are answered here for the same reason the widgets are: a picker asking a subscribed
	// plugin that answers nothing shows a person an empty menu.
	case LinkTargetsHook:
		lp, is := h.(LinkTargetProvider)
		if !is {
			return nil, false, nil
		}
		return DispatchLinkTargets(ctx, hook, payload, lp.LinkTargets)

	// The payment hooks are answered here too, and for the reason WidgetProvider's are: a gateway that is
	// subscribed and then fails every payment.start is a checkout that fails, silently, for every payer.
	case HookPaymentDescribe, HookPaymentStart, HookPaymentRefund, HookPaymentSync, HookPaymentForget, HookPaymentCapture,
		HookPaymentVoid, HookPaymentReprice:
		g, is := h.(PaymentGateway)
		if !is {
			return nil, false, nil
		}
		return DispatchPaymentGatewayHook(ctx, nil, g, hook, payload)

	case HookPaymentConfirm, HookPaymentSessionUpdated, HookPaymentRefundUpdated, HookPaymentDisputeUpdated, HookPaymentSavedUpdated:
		c, is := h.(PaymentConsumer)
		if !is {
			return nil, false, nil
		}
		return DispatchPaymentConsumerHook(ctx, nil, c, hook, payload)

	// The privacy hooks too: a holder subscribed and then failing every request is a site that cannot honour an
	// access or erasure request and is told so only by the person who made it.
	case HookPrivacyExport, HookPrivacyErase:
		ph, is := h.(PersonalDataHolder)
		if !is {
			return nil, false, nil
		}
		return DispatchPrivacyHook(ctx, ph, hook, payload)

	// The obligations hooks (door D11): a holder subscribed and then answering nothing is an uninstall that cannot
	// name what it breaks.
	case ObligationsListHook, ObligationsWindDownHook:
		oh, is := h.(ObligationsHolder)
		if !is {
			return nil, false, nil
		}
		return DispatchObligations(ctx, oh, hook, payload)

	// page.access: a gate subscribed and then answering nothing is a members' page nobody can open.
	case HookPageAccess:
		pg, is := h.(PageGate)
		if !is {
			return nil, false, nil
		}
		return DispatchPageAccess(ctx, pg, hook, payload)
	}
	return nil, false, nil
}

// withProvidedHooks adds the subscriptions the optional interfaces imply.
//
// EVERY PROVIDER INTERFACE NEEDS THIS, AND FOR A WHILE ONLY ONE OF THEM GOT IT.
//
// This used to add `render.assets` alone, on the reasoning that "the widget hooks are dispatched to every
// plugin holding the capability, so listing them would be noise". Core does not work that way. Host.Call
// refuses anything the plugin did not subscribe to, by name, before the capability is even consulted:
//
//	if !subscribed {
//	    return nil, fmt.Errorf("plugin %q is not subscribed to hook %q", key, hook)
//	}
//
// The grant is the SECOND filter (filterHooks trims the subscription list to what was granted), not a
// substitute for the first. So implementing WidgetProvider and calling Serve produced a plugin that
// compiled, loaded, was granted `widget`, ran — and answered "not subscribed" every time Core asked what
// widgets it had. dispatchProvided intercepted that hook perfectly, for a call that never arrived. There
// is no ServeWidgetProvider either, so nothing anywhere subscribed it.
//
// The single-purpose Serve wrappers (ServeAuthProvider, ServeField, ServeSearchProvider, ServeCommerce)
// each subscribe their own hooks and are unaffected — but their documentation tells a plugin that does
// more than one thing to use Serve and call DispatchXHook by hand, and that path subscribed nothing.
// ServeAuthProvider's own comment names the outcome: "a plugin that installs cleanly and then never
// hears from the login page."
//
// Adding a hook the plugin was not granted is harmless: Core drops it rather than refusing the plugin, so
// this can never turn a working plugin into a failing one. Duplicates are skipped, because a repeated
// subscription is a double dispatch.
func withProvidedHooks(h Handler, hooks []string) []string {
	have := make(map[string]bool, len(hooks)+len(providerHooks))
	for _, existing := range hooks {
		have[existing] = true
	}
	for _, p := range providerHooks {
		if !p.implemented(h) {
			continue
		}
		for _, hook := range p.hooks {
			if have[hook] {
				continue
			}
			have[hook] = true
			hooks = append(hooks, hook)
		}
	}
	return hooks
}

// providerHooks is the whole table: one row per optional interface, naming what Core has to be told to
// send it. A new provider interface adds a row here — TestEveryProviderInterfaceSubscribesItsHooks fails
// if one is declared and forgotten, which is how the widget row came to be missing.
var providerHooks = []struct {
	name        string
	implemented func(Handler) bool
	hooks       []string
}{
	{"AssetProvider", func(h Handler) bool { _, is := h.(AssetProvider); return is },
		[]string{HookRenderAssets}},
	{"WidgetProvider", func(h Handler) bool { _, is := h.(WidgetProvider); return is },
		[]string{HookWidgetDescribe, HookWidgetRender}},
	// widget.check only for a widget provider that checks its widgets' settings (WidgetChecker, v0.73.0).
	{"WidgetChecker", func(h Handler) bool {
		_, wp := h.(WidgetProvider)
		_, is := h.(WidgetChecker)
		return wp && is
	}, []string{HookWidgetCheck}},
	// link.targets needs `route`, not `hooks`: the paths a target may name are the plugin's own.
	{"LinkTargetProvider", func(h Handler) bool { _, is := h.(LinkTargetProvider); return is },
		[]string{LinkTargetsHook}},
	{"AccountHandler", func(h Handler) bool { _, is := h.(AccountHandler); return is },
		[]string{AccountStartHook, AccountFinishHook, AccountStatusHook, AccountDisconnectHook}},
	{"AuthProvider", func(h Handler) bool { _, is := h.(AuthProvider); return is },
		[]string{HookAuthDescribe, HookAuthStart, HookAuthComplete}},
	{"FieldProvider", func(h Handler) bool { _, is := h.(FieldProvider); return is },
		[]string{HookFieldChoices, HookFieldValidate}},
	{"SearchProvider", func(h Handler) bool { _, is := h.(SearchProvider); return is },
		[]string{HookSearchConfigure, HookSearchIndex, HookSearchRemove, HookSearchTruncate,
			HookSearchQuery, HookSearchHealthy}},
	// CommerceCounter rides on Commerce: commerce.count is only ever asked of a plugin that answers
	// commerce.products, and DispatchCommerceHook returns "not handled" when the counter is absent.
	{"Commerce", func(h Handler) bool { _, is := h.(Commerce); return is },
		[]string{HookCommerceProducts, HookCommerceProduct, HookCommerceEndpoints, HookCommerceCount}},
	// commerce.price_group only for a shop that keeps price groups (CommercePriceGroups); Core asks no other.
	{"CommercePriceGroups", func(h Handler) bool {
		_, shop := h.(Commerce)
		_, is := h.(CommercePriceGroups)
		return shop && is
	}, []string{HookCommercePriceGroup}},
	// commerce.product_for_content only for a shop that knows its product pages (CommerceProductPages).
	{"CommerceProductPages", func(h Handler) bool {
		_, shop := h.(Commerce)
		_, is := h.(CommerceProductPages)
		return shop && is
	}, []string{HookCommerceProductForContent}},
	// commerce.facets only for a shop that offers filters (CommerceFacets).
	{"CommerceFacets", func(h Handler) bool {
		_, shop := h.(Commerce)
		_, is := h.(CommerceFacets)
		return shop && is
	}, []string{HookCommerceFacets}},
	// privacy.* needs `personal_data`: the owner agreed that this plugin is sent a requester's address.
	{"PersonalDataHolder", func(h Handler) bool { _, is := h.(PersonalDataHolder); return is },
		[]string{HookPrivacyExport, HookPrivacyErase}},
	// obligations.* need `datastore` (door D11): a plugin that keeps records of its own; Core sends nothing.
	{"ObligationsHolder", func(h Handler) bool { _, is := h.(ObligationsHolder); return is },
		[]string{ObligationsListHook, ObligationsWindDownHook}},
	// page.access needs `page_access`: the owner agreed that this plugin opens private pages to visitors it names.
	{"PageGate", func(h Handler) bool { _, is := h.(PageGate); return is }, []string{HookPageAccess}},
	{"PaymentGateway", func(h Handler) bool { _, is := h.(PaymentGateway); return is },
		[]string{HookPaymentDescribe, HookPaymentStart, HookPaymentRefund}},
	{"PaymentConsumer", func(h Handler) bool { _, is := h.(PaymentConsumer); return is },
		[]string{HookPaymentConfirm, HookPaymentSessionUpdated, HookPaymentRefundUpdated}},
	// The two optional payment interfaces ride on their side's: payment.sync only for a gateway that syncs,
	// payment.dispute.updated only for a consumer that takes dispute news — a consumer that does not is never sent
	// one, and Core shows the owner so.
	{"PaymentSyncer", func(h Handler) bool {
		_, gw := h.(PaymentGateway)
		_, is := h.(PaymentSyncer)
		return gw && is
	}, []string{HookPaymentSync}},
	// payment.saved.forget only for a gateway that keeps methods (SavedMethodPayer); its charges ride payment.start.
	{"SavedMethodPayer", func(h Handler) bool {
		_, gw := h.(PaymentGateway)
		_, is := h.(SavedMethodPayer)
		return gw && is
	}, []string{HookPaymentForget}},
	// payment.capture and payment.void only for a gateway that holds money for a later capture, or ends a payment page
	// (PaymentCapturer).
	{"PaymentCapturer", func(h Handler) bool {
		_, gw := h.(PaymentGateway)
		_, is := h.(PaymentCapturer)
		return gw && is
	}, []string{HookPaymentCapture, HookPaymentVoid}},
	// payment.reprice only for a gateway whose open orders can be re-priced before the payer approves (PaymentRepricer).
	{"PaymentRepricer", func(h Handler) bool {
		_, gw := h.(PaymentGateway)
		_, is := h.(PaymentRepricer)
		return gw && is
	}, []string{HookPaymentReprice}},
	{"PaymentDisputeConsumer", func(h Handler) bool {
		_, c := h.(PaymentConsumer)
		_, is := h.(PaymentDisputeConsumer)
		return c && is
	}, []string{HookPaymentDisputeUpdated}},
	// payment.saved.updated only for a consumer that watches its kept methods (SavedMethodWatcher, v0.69.0).
	{"SavedMethodWatcher", func(h Handler) bool {
		_, c := h.(PaymentConsumer)
		_, is := h.(SavedMethodWatcher)
		return c && is
	}, []string{HookPaymentSavedUpdated}},
}
