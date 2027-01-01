package nilda

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// A PLUGIN'S OWN CORNER OF THE ADMIN.
//
// Until this existed a plugin could serve the public site and contribute page-builder widgets, and had
// nowhere at all in the panel. Installing one added a row to the Plugins list and nothing else: no screen,
// no settings, no way to ask the site owner a question. That is why the moment a plugin needs an API key —
// which is most of the integrations a marketplace exists for — it could not be written. There was no place
// for the owner to type it.
//
// # It is DECLARED, like everything else a plugin contributes
//
// A plugin says WHAT its pages contain; Core draws them with the panel's own controls. It ships no
// JavaScript into the admin, which is the same rule the editor commands and the declared tables follow, and
// for the same three reasons: the plugin is a separate process with no route to the browser, the admin's CSP
// refuses third-party script, and the panel holds an administrator's session. Every other CMS extends its
// admin by injecting code — a WordPress plugin enqueues a script, a Strapi plugin ships React — and every
// one of them pays for it with a panel that a bad plugin can break.
//
// The cost is honest: you can express what the vocabulary below expresses, and no more. If your plugin
// needs a canvas, serve it from your own `route` and link to it.
//
// # Where it lands
//
// One section in the sidebar, named after your plugin, below Core's own rows. A plugin cannot choose to sit
// above Media — WordPress lets it, and the result is a rail nobody arranged where an owner cannot tell
// which rows came from what they installed. A person who uses your plugin daily can drag it up themselves.
//
// # The declaration types are the manifest, typed
//
// AdminPage, SettingField, ListColumn and RowAction describe the `admin_pages` block of plugin.json. Nothing
// in Serve reads them — Core reads the manifest FILE, not your code — so declaring a page means writing it in
// plugin.json. They exist so a Go author can generate or test that block from typed values instead of
// hand-written JSON, and Core holds them equal to its own parser, field for field (its sdk_mirror_test).
// The request and result types further down (AdminAction, AdminReportRequest, …) are the ones that travel
// at run time.

// Setting field types an admin page may declare. They are the SAME vocabulary the page builder uses for
// widget configuration (widgets.go) — deliberately, so an author learns one set of type names — minus the
// structural and page-only ones, which a settings form has no meaning for.
const (
	SettingText     = FieldText
	SettingTextarea = FieldTextarea
	SettingURL      = FieldURL
	SettingEmail    = FieldEmail
	SettingPhone    = FieldPhone
	SettingNumber   = FieldNumber
	SettingBoolean  = FieldBoolean
	SettingSelect   = FieldSelect
	SettingRadio    = FieldRadio
	SettingColor    = FieldColor
	SettingMessage  = FieldMessage
)

// SettingFieldTypes returns every type an admin-page field may declare, sorted.
//
// Exported so the contract can be CHECKED rather than described: Core walks this list in a test and fails if
// it names a type Core would drop. A field with an unknown type is dropped on Core's side, silently, which
// an author has no way to distinguish from a typo.
func SettingFieldTypes() []string {
	out := []string{
		SettingText, SettingTextarea, SettingURL, SettingEmail, SettingPhone,
		SettingNumber, SettingBoolean, SettingSelect, SettingRadio, SettingColor, SettingMessage,
	}
	sort.Strings(out)
	return out
}

// SettingField is one control on a declared admin page.
type SettingField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"` // one of the Setting* constants

	// Secret marks a credential: an API key, a webhook signing secret, a gateway password.
	//
	// Core encrypts it at rest and NEVER sends it back — the screen shows that a value is configured, not
	// what it is. This is the one thing a plugin must not do for itself. An author storing a Zarinpal key in
	// their own table is not being careless; encryption simply is not their job, and if two hundred authors
	// each solve it, some number of them store it in plain text on somebody else's site.
	//
	// It also means YOUR plugin receives the real value at Init and the admin screen does not, which is the
	// right way round: the process that must call the gateway needs the key, and the browser never does.
	//
	// SETTINGS PAGES ONLY, and only on a text or textarea field. On a report page Fields are filters — never
	// stored, never masked, and carried in the page's address on every view — so Core refuses `secret` there
	// at install rather than promise protection a filter cannot have.
	Secret bool `json:"secret,omitempty"`

	Required bool `json:"required,omitempty"`
	// Default is what the field holds until the owner sets it. Its type must match Type.
	Default any `json:"default,omitempty"`
	// Choices are the options for SettingSelect and SettingRadio. A choice field with none is dropped: an
	// empty dropdown is a control nobody can answer.
	Choices []string `json:"choices,omitempty"`
	// ChoiceLabels (v0.100.0, EXPERIMENTAL) is what a person reads for a choice, by its value, in English:
	// {"not_willing": "Not willing"}. The value is what is saved and sent; on a report page it is the filter's value.
	// See choicelabels.go.
	ChoiceLabels map[string]string `json:"choice_labels,omitempty"`
	// Placeholder and Help are affordances on the form. Help is where you explain a field you could not name
	// clearly enough — "find this under Account → API in your Kavenegar panel" belongs there, not in a README
	// the owner is not reading while looking at the box.
	Placeholder string `json:"placeholder,omitempty"`
	Help        string `json:"help,omitempty"`
	// AlwaysAsk makes the assistant ask the person before it saves a change to this field, whatever a connector was
	// granted (v0.41.0) — for a setting that sends the site's data somewhere, such as where order alerts are mailed.
	// Declare Effect instead (v0.65.0): it says why, and the SDK writes always_ask from it.
	AlwaysAsk bool `json:"always_ask,omitempty"`
	// Effect is what saving a change to this field does in the world that its page cannot say (v0.65.0): where the
	// shop's order alerts are mailed is EffectRedirect, say, and booking terms or a privacy notice is EffectPolicy
	// (v0.78.0), which asks where EffectPublish does not. Core asks the person before the assistant saves a change
	// to a field whose effect asks (Effect.AlwaysAsks), whatever a connector was granted. Its JSON carries
	// `"always_ask": true` beside the effect when the effect asks, so a Core that reads only always_ask asks all the
	// same. An effect Core does not know does not marshal, nor does AlwaysAsk beside an effect that does not ask.
	Effect Effect `json:"effect,omitempty"`
}

// MarshalJSON writes the field as plugin.json declares it, with always_ask set when its Effect asks.
func (f SettingField) MarshalJSON() ([]byte, error) {
	if err := checkEffect("setting", f.Key, f.Effect, f.AlwaysAsk); err != nil {
		return nil, err
	}
	if f.Effect == EffectCredential && !f.Secret {
		return nil, fmt.Errorf("setting %q declares the effect %q but is not Secret — a credential field must be "+
			"secret: true, or the assistant would show its value to the model (Core refuses it at install)", f.Key, f.Effect)
	}
	if err := checkChoiceLabels("setting", f.Key, f.Choices, f.ChoiceLabels); err != nil {
		return nil, err
	}
	type plain SettingField // without this method
	p := plain(f)
	p.AlwaysAsk = f.AlwaysAsk || f.Effect.AlwaysAsks()
	return encodeWire(p)
}

// AdminPage is one page inside your plugin's section of the sidebar.
type AdminPage struct {
	// Key is stable and yours alone — Core namespaces the route with your plugin key, so two plugins may
	// both have a "settings" page.
	Key   string `json:"key"`
	Label string `json:"label"`
	// Icon is a name from Core's bundled icon set; unknown names fall back to a generic one rather than
	// rendering nothing.
	Icon string `json:"icon,omitempty"`
	// Group files the page under a heading in your section of the sidebar (v0.32.0) — a shop's "Sales", "Catalog",
	// "Settings" — so a section of many pages reads in a few kinds rather than one long list. Pages with the same
	// group sit together, under the heading, in the order you declare them; a page with none sits above the first
	// heading. Your own word, translated through your translations like a label; at most 120 characters.
	Group string `json:"group,omitempty"`
	// Kind is what the page IS: "settings" — a form Core renders, validates and stores; "list" — read-only
	// rows from one of your own declared tables; "report" — read-only rows YOU compute, for anything a
	// "list" page cannot show because it is not one table's rows (a total, a GROUP BY, a number joined
	// across several of your own tables).
	//
	// A page whose kind Core does not recognise is dropped at install rather than rendered blank — and the
	// install reports it among the fields that Nilda does not know — so a plugin built against a newer Nilda
	// degrades to its other pages instead of being refused. When no page is left, the `admin_page` grant is
	// dropped (and reported) with the last one, since Core refuses the grant without a page. `nilda plugin
	// check` still refuses an unknown kind, since there the author is the one reading the error.
	Kind string `json:"kind"`
	// Fields means two different things depending on Kind. On a "settings" page they are STORED
	// configuration, read back at your next Init. On a "report" page they are FILTER INPUTS — a date
	// range, a choice of which report to show — sent to you fresh on every request and never stored at
	// all; there is nothing to persist about "which report am I looking at right now." A "calendar"
	// page's fields are filters in exactly the same way. Same vocabulary in every case, so an author
	// learns one set of controls — except Secret, which only a settings page can hold (see
	// SettingField.Secret).
	Fields []SettingField `json:"fields,omitempty"`
	// Help is shown at the top of the page — one or two sentences on what this page is for.
	Help string `json:"help,omitempty"`
	// Install (unreleased) is, on a "list" or "settings" page, the capability or contract of one of YOUR manifest's
	// `recommends` — the page's counterpart of a report cell's ReportLink.Install. While nothing on the site brings
	// it, Core draws its Install / Switch on line for it at the top of the page — a shop's Payments page, "Take card
	// payments", the marketplace's gateways with an Install button — to whoever may install plugins, and nothing
	// once one is switched on. Core refuses a value that is not one of your recommends, and a report or calendar page
	// that sets it (a report has the Install cell). An older Core ignores the key. Advice on the page, never a gate:
	// the page works whether or not the recommendation is met.
	Install string `json:"install,omitempty"`
	// Status (v0.79.0), on a "settings" page, is the key of one of YOUR "report" pages whose answer says whether what
	// this page configures works — a gateway's connection. Core asks that report when the page opens and draws its
	// AdminReportResult.Status above the form: green with its headline ("Connected — test mode"), or red with the reason
	// and a link to the full report. A "Check connection" button asks again without saving, and a successful Save asks
	// again by itself. Core refuses a value that is not a report page of your manifest, and the key on any other kind
	// of page; AdminPage.ValidateStatus holds the same rule in your tests. An older Core ignores the key.
	Status string `json:"status,omitempty"`
	// Permission is the key of one of your manifest's `permissions` a person needs to OPEN this page (v0.70.0,
	// permissions.go). Empty: only those who may configure the whole plugin. A list page's row and bulk actions and
	// its form's save each name their own; a settings page's permission also saves it.
	Permission string `json:"permission,omitempty"`

	// --- kind: "list" ---

	// Table is one of YOUR OWN declared tables. Core created it from your manifest and owns it, so a list
	// page can only ever show storage the site owner already approved at install.
	Table   string       `json:"table,omitempty"`
	Columns []ListColumn `json:"columns,omitempty"`
	// OrderBy is one of that table's columns; Order is "asc" or "desc".
	OrderBy string `json:"order_by,omitempty"`
	Order   string `json:"order,omitempty"`
	// Search are the TEXT columns the search box looks in. Empty means no search box, which is better than
	// one that silently matches nothing.
	Search []string `json:"search,omitempty"`
	// Filters are drop-downs above the rows that narrow them (v0.38.0): by one value of a column — a booking's
	// status — or by a stretch of days — today, this week, next month. At most MaxListFilters. Core builds the
	// query from the declaration and binds what the owner chose; nothing they type becomes SQL.
	Filters []ListFilter `json:"filters,omitempty"`
	// Detail is the key of a TEXT column of Table, shown after the name wherever rows of this page are PICKED (a
	// form's reference field) or NAMED (a list column with Reference): "Yoga flow · yoga-flow-2". It tells apart
	// two rows whose first column reads the same — a class's slug, a product's code. A row with no value there
	// is shown by its name alone. Only a "list" page may set it; it must be a column of Table other than the
	// first of Columns, and a text column (not money, not a number). It need NOT be among the displayed Columns:
	// Core reads it for the rows it offers regardless (v0.35.0).
	Detail string `json:"detail,omitempty"`
	// Actions are buttons on each row, and they are why a list page is READ-ONLY.
	//
	// If Core let an administrator edit your orders row directly, it would set `status = 'refunded'` without
	// the refund happening, the email going out or the stock coming back — YOUR logic bypassed by YOUR admin
	// screen, with nobody able to tell. So Core shows the row and you change it: pressing an action calls
	// your `admin.action` hook with the row's primary key, and what happens next is yours.
	//
	// A REPORT page may declare Actions too (v0.42.0): its rows show them through a ColumnAction cell, and a press
	// sends the row's ReportRowKey cell as the id (reportcells.go). ShownWhen is a list page's alone — on a report
	// the cell itself says whether the row has the button.
	Actions []RowAction `json:"actions,omitempty"`
	// RowState (v0.59.0) is what each row IS that its table cannot say — a status worked out from other tables,
	// which buttons fit it now. Core asks your `admin.list.rows` hook once per page of rows it shows (at most 50 ids)
	// and draws the answer: Columns as extra cells after the page's own Columns, and, with Actions, only the row
	// actions you name for that row (RowState.Actions narrows Actions per row). Nil: the page is drawn as before. A
	// convenience of the screen, never a lock — your admin.action hook still checks every press. An older Core
	// ignores it and draws the page as before.
	RowState *ListRowState `json:"row_state,omitempty"`
	// BulkActions are actions on many rows at once (v0.70.0, adminbulk.go): Core draws a box on every row and "all
	// rows matching this view", and hands the chosen rows to your `admin.bulk_action` hook in batches. At most
	// MaxPageBulkActions. A list page with bulk actions needs a primary key on its table, as one with Actions does.
	BulkActions []BulkAction `json:"bulk_actions,omitempty"`
	// Form lets the owner create and edit this list's rows in a form you declare and save yourself (adminform.go).
	// Nil keeps the list read-only.
	Form *PageForm `json:"form,omitempty"`
	// Edits names one of YOUR content types (the manifest's content_types) whose items this page's Form edits — a
	// shop's products page edits its product content type, the item that gives each product its address, search
	// and sitemap entry (v0.31.0). Core then offers that type nowhere else: it is not its own row in the sidebar
	// (its taxonomies move into your section), and every way into one of its items — the content list, "Add
	// new", the search — opens this form instead, a new row for "Add new" and the item's CONTENT id as the row id
	// for an item. So your form loads a row by its own id OR by the content id it mirrors. Needs Form with Edit.
	Edits string `json:"edits,omitempty"`

	// --- kind: "report" ---

	// Metrics are a report page's headline numbers, TYPED: each names a key of your AdminReportResult.Summary
	// and says how to show it. Summary alone is a map of whatever you put in it, so a screen can only print it
	// as text — a total in cents reads "12900". Declared here, the panel and the Nilda app show money as money.
	Metrics []ReportMetric `json:"metrics,omitempty"`

	// --- kind: "calendar" ---

	// RowsPage is the key of one of YOUR "list" pages: each event's ID is a row id of that page, opening
	// an event offers that page's row actions and form, and its label is what the grid names as the rows
	// the events open. Core refuses a calendar page whose rows_page is not a list page of your manifest.
	RowsPage string `json:"rows_page,omitempty"`
	// DefaultView is the grid a calendar page opens on: "day", "week" or "month"; empty is "week".
	DefaultView string `json:"default_view,omitempty"`

	// --- any kind ---

	// Mobile says how this page appears in the Nilda app on the owner's phone. Optional: every page of every
	// installed plugin appears there without it, drawn generically from what is declared above.
	Mobile *PageMobile `json:"mobile,omitempty"`
}

// THE NILDA APP. The owner's phone shows every installed plugin by itself — a plugin needs no app code and
// waits for no app release (mobile/docs/BUILD_PLAN_V1.md, Unit A). Core resolves what you declare into the
// app's own blocks, so the hints below only make that drawing better: a money column shown as money, a row
// laid out as a title and a line under it, a status shown as a coloured badge. Words that may grow with
// Nilda — a column type, a metric format, a badge tone, an icon — are never refused at install: one this
// Nilda does not know is drawn as plain text or the generic icon, so a plugin built for a newer Nilda still
// installs on an older one, and `nilda plugin check` names the unknown word to you.

// Column types a list page or a report may declare. A type Core does not know is drawn as text.
const (
	ColumnText     = "text"
	ColumnNumber   = "number"
	ColumnDate     = "date"
	ColumnDatetime = "datetime"
	ColumnBoolean  = "boolean"
	// ColumnMoney is an integer in the currency's MINOR units — 1290 is €12.90, 500 is ¥500. Name the currency
	// on the column (ListColumn.Currency or ListColumn.CurrencyColumn).
	ColumnMoney = "money"
	// ColumnBadge is a short status the screen draws as a coloured badge; ListColumn.Badges gives each value
	// its tone.
	ColumnBadge = "badge"
	// ColumnPercent is the number itself, not a fraction: 20 is 20 % (v0.32.0).
	ColumnPercent = "percent"
	// ColumnLink is a report's cell that opens somewhere: a ReportLink (v0.42.0, reportcells.go).
	ColumnLink = "link"
	// ColumnAction is a report's cell that is a button: the key of one of the page's Actions, or "" for none
	// (v0.42.0, reportcells.go).
	ColumnAction = "action"
)

// ColumnTypes returns every column type Core draws, sorted. ColumnLink and ColumnAction are not among them: they
// are a report's cells alone, which a list page's table column and the Nilda app's row never hold.
func ColumnTypes() []string {
	out := []string{ColumnText, ColumnNumber, ColumnDate, ColumnDatetime, ColumnBoolean, ColumnMoney, ColumnBadge, ColumnPercent}
	sort.Strings(out)
	return out
}

// Badge tones. A tone is a meaning, not a colour — the app picks the colour for light and dark — and a value
// a badge column holds with no tone declared is drawn grey.
const (
	BadgeGreen = "green" // done, paid, active
	BadgeGold  = "gold"  // waiting on the owner: to pack, to answer
	BadgeBlue  = "blue"  // under way: shipped, in progress
	BadgeWarn  = "warn"  // needs attention: failed, disputed
	BadgeGrey  = "grey"  // over: refunded, cancelled, archived
)

// BadgeTones returns every badge tone, sorted.
func BadgeTones() []string {
	out := []string{BadgeGreen, BadgeGold, BadgeBlue, BadgeWarn, BadgeGrey}
	sort.Strings(out)
	return out
}

// Metric formats. A format Core does not know is drawn as text.
const (
	MetricNumber  = "number"  // the default
	MetricMoney   = "money"   // an integer in minor units, like ColumnMoney; name the currency
	MetricPercent = "percent" // the number itself, not a fraction: 12.5 is 12.5 %
	MetricText    = "text"
)

// MetricFormats returns every metric format, sorted.
func MetricFormats() []string {
	out := []string{MetricNumber, MetricMoney, MetricPercent, MetricText}
	sort.Strings(out)
	return out
}

// ReportMetric is one headline number of a report page.
type ReportMetric struct {
	// Key is a key of your AdminReportResult.Summary.
	Key   string `json:"key"`
	Label string `json:"label"`
	// Format is one of the Metric* constants; empty is MetricNumber.
	Format string `json:"format,omitempty"`
	// A MetricMoney names its currency once (Currency: "EUR") or names the Summary key that holds its ISO 4217
	// code (CurrencyKey). Exactly one.
	Currency    string `json:"currency,omitempty"`
	CurrencyKey string `json:"currency_key,omitempty"`
}

// PageMobile is how one page appears in the Nilda app.
type PageMobile struct {
	// Hide keeps the page off the phone — a page that only makes sense beside a large screen. Prefer leaving
	// it shown: every page Core knows is drawn on the phone, and one an older app cannot draw becomes a card
	// saying it needs a newer app.
	Hide bool `json:"hide,omitempty"`
	// Row lays out each row of a list page as the phone shows it. Without it the app shows the first columns.
	Row *MobileRow `json:"row,omitempty"`
	// Pin lets the owner pin a row of this list page to a message in the site's chat ("Ask in Chat about this
	// order"); the assistant then reads that row, as the owner may see it. Needs a table with a primary key.
	Pin bool `json:"pin,omitempty"`
	// Pick makes this pin page a level of the owner app's step picker: its groups, the photo its rows show,
	// the tools a pin of it brings the assistant, and the action chips offered after a pick. Needs Pin.
	Pick *PagePick `json:"pick,omitempty"`
}

// MobileRow names, by column key, what a list row shows on the phone. Every name is one of the page's
// declared columns.
type MobileRow struct {
	Title string `json:"title"`
	// Subtitle are at most two columns, shown under the title joined by " · ".
	Subtitle []string `json:"subtitle,omitempty"`
	// Trailing is shown at the row's end — usually a money column.
	Trailing string `json:"trailing,omitempty"`
	// Badge is a column of type ColumnBadge, shown under Trailing.
	Badge string `json:"badge,omitempty"`
}

// PluginMobile is the plugin-level `mobile` block of plugin.json.
type PluginMobile struct {
	// Icon is one of MobileIcons(): the app ships the icons, so a plugin names one rather than sending a picture.
	Icon string `json:"icon,omitempty"`
	// Headline are at most three numbers the app shows on the plugin's row and on top of its screen — "14
	// orders today" — each a metric of one of your report pages.
	Headline []HeadlineMetric `json:"headline,omitempty"`
	// Label is what the plugin DOES in two or three plain words — "Shop", "Card payments", "Bookings" — the row
	// the owner app's step picker shows at its first level. Translated through your translations. Optional:
	// without it the picker shows your Name.
	Label string `json:"label,omitempty"`
}

// PagePick is how one pin page appears in the owner app's step picker (v0.35.0).
type PagePick struct {
	// GroupBy splits the page's rows into groups the picker lists under the page.
	GroupBy *PickGroupBy `json:"group_by,omitempty"`
	// Photo is a column of the page's table holding a Core media id: the row's photo in the picker.
	Photo string `json:"photo,omitempty"`
	// Tools are at most MaxPickTools of YOUR abilities (their names, without your plugin's prefix) that a pin of
	// this page brings the assistant before it searches. Core adds its own generic ones.
	Tools []string `json:"tools,omitempty"`
	// Actions are at most MaxPickActions chips offered after a pick.
	Actions []PickAction `json:"actions,omitempty"`
}

// PickGroupBy names ONE way to group: a column, or a taxonomy through the column holding each row's content id.
type PickGroupBy struct {
	Column        string `json:"column,omitempty"`
	Taxonomy      string `json:"taxonomy,omitempty"`
	ContentColumn string `json:"content_column,omitempty"`
}

// PickAction is one chip. It does at most one of: change Field, press RowAction, run Ability. With none of
// them it only writes its Sentence for the owner to finish.
type PickAction struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Field is a field of the page's form (with "edit": true) that Core changes across a pick.
	Field string `json:"field,omitempty"`
	// SetTo is the value the chip always sets ("Draft" for Hide); without it the owner types the value.
	SetTo any `json:"set_to,omitempty"`
	// Ops are how a typed value may change a money or number field: PickOpSet, PickOpAdd, PickOpPercent.
	// Default [PickOpSet].
	Ops []string `json:"ops,omitempty"`
	// CurrencyField is the form field holding a money field's ISO 4217 code, unless the field declares its currency.
	CurrencyField string `json:"currency_field,omitempty"`
	RowAction     string `json:"row_action,omitempty"`
	Ability       string `json:"ability,omitempty"`
	// Sentence is what the chip writes in the chat box: {title}, {now} (only inside one "( … )"), {blank}.
	Sentence string `json:"sentence"`
	// Tone PickToneWarning draws the chip in the warning colour and never first.
	Tone string `json:"tone,omitempty"`
	// Effect says what visitors will see change, on the confirm card ("Visitors no longer see it in the shop").
	Effect string `json:"effect,omitempty"`
}

const (
	PickOpSet       = "set"
	PickOpAdd       = "add"
	PickOpPercent   = "percent"
	PickToneWarning = "warning"
	MaxPickActions  = 4
	MaxPickTools    = 12
)

// HeadlineMetric points at one declared ReportMetric.
type HeadlineMetric struct {
	Page   string `json:"page"`   // a report page's key
	Metric string `json:"metric"` // one of that page's Metrics keys
}

// MobileIcons returns the icons the Nilda app ships for a plugin, sorted.
func MobileIcons() []string {
	out := []string{"bell", "box", "calendar", "card", "chart", "chat", "file", "form", "gift", "globe", "image",
		"lock", "mail", "music", "people", "puzzle", "shop", "star", "tag", "ticket", "truck", "video"}
	sort.Strings(out)
	return out
}

// AdminPageKind values.
const (
	// AdminPageSettings is a form: Core renders the fields, validates what is typed, stores it, and hands
	// the values to your plugin at Init.
	AdminPageSettings = "settings"
	// AdminPageList shows rows from one of your own declared tables.
	AdminPageList = "list"
	// AdminPageReport shows rows YOU compute and hand back fresh on every open — see AdminReportHook.
	AdminPageReport = "report"
	// AdminPageCalendar shows dated rows YOU compute (v0.33.0), drawn on a day/week/month grid; each event
	// opens a row of RowsPage, with that page's row actions — see AdminCalendarHook.
	AdminPageCalendar = "calendar"
)

// ListColumn is one column of a list page. Key names a column of the page's table; Type is how to RENDER it
// (one of the Column* constants; empty is text) and never changes what is fetched.
type ListColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type,omitempty"`
	// A ColumnMoney names its currency once (Currency: "EUR") or names the column holding each row's ISO 4217
	// code (CurrencyColumn: "currency"; on a list page, a column of the page's table). Exactly one.
	Currency       string `json:"currency,omitempty"`
	CurrencyColumn string `json:"currency_column,omitempty"`
	// Badges belong to a ColumnBadge: each value the column may hold → its tone (Badge* constants).
	Badges map[string]string `json:"badges,omitempty"`
	// Labels say what each value the column holds READS as (v0.32.0): a code you store ("fixed_amount", "shipment")
	// → the words the owner reads ("Fixed amount", "When it ships"), translated through your translations like any
	// label. A value with none is shown as stored. For a text or badge column.
	Labels map[string]string `json:"labels,omitempty"`
	// TypeBy and Types draw the column per ROW (v0.32.0): TypeBy names another column of the row, and Types maps
	// its value to the type this cell is drawn as — a discount's value is money when its kind is "fixed_amount" and
	// a percentage when it is "percentage". A value Types does not name draws as Type.
	TypeBy string            `json:"type_by,omitempty"`
	Types  map[string]string `json:"types,omitempty"`
	// Reference names another of your list pages whose row this column holds the id of (v0.32.0): a shipment's
	// order_id is drawn as that order's reference — the other page's first column — and opens it, never a bare id.
	Reference string `json:"reference,omitempty"`
}

// RowAction is one button on a row of a list page.
//
// Pressing it calls your `admin.action` hook with the row's primary key. Core never writes your table
// itself — see the note on AdminPage.Actions.
type RowAction struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Confirm is the question asked first. Set it for anything the owner cannot undo. At most 300 characters:
	// Core asks it in its own sheet, which names your plugin and quotes you.
	Confirm string `json:"confirm,omitempty"`
	// ShownWhen draws the button only on the rows that fit it (v0.38.0): "Approve" on a request, not on a
	// booking that is already confirmed. Without it the button shows on every row, and pressing it where it does
	// not fit is the owner's only way to find out. It is a convenience of the screen, not a lock: the hook still
	// checks the row, because a press can arrive from a row that changed a second ago, or from the assistant.
	ShownWhen *RowCondition `json:"shown_when,omitempty"`
	// AlwaysAsk makes the assistant ask the person before every press of this button, whatever a connector was
	// granted (v0.41.0) — for a button that moves money or lets data out, as the ability that does the same is
	// declared (Ability.AlwaysAsk). A person's own press in the panel is not asked twice: Confirm already asks them.
	AlwaysAsk bool `json:"always_ask,omitempty"`
	// Effect is what a press does in the world, in the vocabulary an Ability and a SettingField declare. Declare
	// EffectNone for a button that changes nothing a person must be asked about — a look-up, a resend of the owner's
	// own copy — and the assistant may press it on a connected app's grant. Every other button, and one that declares
	// nothing, is asked of the person before EVERY press the assistant makes, whatever the app was granted: Core cannot
	// tell a Refund from a Resend. EffectDeletePermanent is a person's own act, never the assistant's. A person's own
	// press in the panel is not asked twice: Confirm already asks them. Its JSON carries always_ask beside every effect
	// but EffectNone (v0.99.0), so every Core that reads always_ask knows it; you need not set AlwaysAsk too.
	Effect Effect `json:"effect,omitempty"`
	// Permission is the key of one of your manifest's `permissions` a person needs to press this button (v0.70.0).
	// Empty: only those who may configure the whole plugin — the page's own permission does not open its buttons.
	Permission string `json:"permission,omitempty"`
	// Undo is how a press is taken back on Core's AI changes ledger, or why it cannot be (v0.85.0, actionundo.go), in
	// the vocabulary an ability declares (AbilityUndo): By an ability of this plugin that Core calls with the press's
	// AdminActionResult.Undo arguments, with an optional read Check; Bin when the press moved the row to the site's
	// recycle bin; or NoUndo with a reason and an optional Compensation. Declare it at Init too (InitResult.AdminPages)
	// — Serve holds each press's answer to it — and in plugin.json (nildatest.ManifestAdminUndo holds the two equal).
	// A button whose Effect is EffectNone changes nothing to take back, and one that is a person's own act
	// (EffectDeletePermanent) is never pressed by the assistant: neither declares one. The zero value declares
	// nothing: Core says "undo it in the plugin", as before.
	Undo AbilityUndo `json:"undo,omitzero"`
}

// Validate reports whether Core accepts the button's Effect (v0.85.0) — Core's validateRowActionEffect, rule for rule: an
// effect Core knows; not "none" beside AlwaysAsk, which contradicts itself (none lets a connected app's grant press it);
// not panel_card or panel_secret_card, Core's own cards for its admin panel (v0.94.0); and not credential, sign_in or
// secret_on_card, which name a value a person types — a button carries none, so declare it on the settings or form
// field instead. It checks the effect and nothing else, so a button that declares none always
// passes. Core refuses these on a list or report page; the SDK refuses them on every page, since a button elsewhere is
// never pressed. MarshalJSON calls it, so a plugin.json written from Go cannot carry such an effect.
func (a RowAction) Validate() error {
	switch e := a.Effect; {
	case e == "":
	case !e.Known():
		return fmt.Errorf("nilda: row action %q declares the effect %q, which Core does not know — use one of %v",
			a.Key, e, Effects())
	case e == EffectNone && a.AlwaysAsk:
		return fmt.Errorf("nilda: row action %q is \"none\", which lets a connected app's grant press it, while "+
			"AlwaysAsk says the person is asked every time — drop one of them", a.Key)
	case coresPanelCard(e):
		return fmt.Errorf("nilda: row action %q declares the effect %q, which is Core's own card for its admin panel "+
			"and not one a plugin declares — declare the effect of what the button does", a.Key, e)
	case e == EffectCredential || e == EffectSignIn || e == EffectSecretOnCard:
		return fmt.Errorf("nilda: row action %q declares the effect %q, which names a value a person types — a "+
			"button carries none; declare it on the settings or form field instead", a.Key, e)
	}
	return nil
}

// checkRowActions holds every row button of the Init's admin pages (InitResult.AdminPages) to Validate, naming the page,
// so an author meets the refusal at Init. Core refuses these on a list or report page; the SDK refuses them on every
// page, since a button elsewhere is never pressed.
func checkRowActions(pages []AdminPage) error {
	for _, p := range pages {
		for _, a := range p.Actions {
			if err := a.Validate(); err != nil {
				return fmt.Errorf("admin page %q: %w", p.Key, err)
			}
		}
	}
	return nil
}

// MarshalJSON writes the button as plugin.json declares it, refusing what Validate refuses, with always_ask set beside
// every effect but EffectNone — when Core asks the person before a press (v0.99.0). A button that declares no effect is
// written as it is.
func (a RowAction) MarshalJSON() ([]byte, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	type plain RowAction // without this method
	p := plain(a)
	p.AlwaysAsk = a.AlwaysAsk || (a.Effect != "" && a.Effect != EffectNone)
	return encodeWire(p)
}

// RowCondition is a test on one cell of a row. Column is a column of the page's table; a null cell reads as the
// empty string, so In: [""] means "nothing there" and NotIn: [""] means "something there". Exactly one of In and
// NotIn is set.
type RowCondition struct {
	Column string   `json:"column"`
	In     []string `json:"in,omitempty"`
	NotIn  []string `json:"not_in,omitempty"`
}

// Filter kinds a list page may declare.
const (
	// FilterChoice narrows the rows to one value of Column; the owner picks from Choices.
	FilterChoice = "choice"
	// FilterPeriod narrows the rows to those whose Column (a date or a timestamp) falls in a stretch of days the
	// owner picks from Periods, counted in the site's own time zone.
	FilterPeriod = "period"
)

// The stretches of days a FilterPeriod offers, in the site's time zone. A week runs Monday to Sunday.
const (
	PeriodToday     = "today"
	PeriodTomorrow  = "tomorrow"
	PeriodYesterday = "yesterday"
	PeriodThisWeek  = "this_week"
	PeriodNextWeek  = "next_week"
	PeriodLastWeek  = "last_week"
	PeriodThisMonth = "this_month"
	PeriodNextMonth = "next_month"
	PeriodLastMonth = "last_month"
	PeriodNext30    = "next_30_days"
	PeriodLast30    = "last_30_days"
)

// FilterPeriods returns every period a FilterPeriod may offer, in the order a screen lists them.
func FilterPeriods() []string {
	return []string{PeriodToday, PeriodTomorrow, PeriodYesterday, PeriodThisWeek, PeriodNextWeek, PeriodLastWeek,
		PeriodThisMonth, PeriodNextMonth, PeriodLastMonth, PeriodNext30, PeriodLast30}
}

// MaxListFilters is how many filters one list page may declare.
const MaxListFilters = 4

// ListFilter is one drop-down above a list page's rows (v0.38.0).
type ListFilter struct {
	// Key names the filter in the screen's address and in Core's request; lowercase, stable, unique on the page.
	Key string `json:"key"`
	// Label is what the drop-down is called ("Status", "Day"); translated through your translations.
	Label string `json:"label"`
	// Column is a column of the page's table: for FilterChoice the one whose value is matched, for FilterPeriod a
	// date or timestamp column.
	Column string `json:"column"`
	// Kind is FilterChoice (the default) or FilterPeriod.
	Kind string `json:"kind,omitempty"`
	// Choices are the values a FilterChoice offers, as the column stores them; the owner reads each as the
	// column's Labels say. At least one, at most 20.
	Choices []string `json:"choices,omitempty"`
	// AlsoColumn is a FilterPeriod's second date column: a row matches when EITHER falls in the period — a
	// booking's start time, or a stay's arrival day.
	AlsoColumn string `json:"also_column,omitempty"`
	// Periods are the periods a FilterPeriod offers, in this order; empty offers them all.
	Periods []string `json:"periods,omitempty"`
}

// AdminActionHook is the hook Core calls when somebody presses a row action.
//
// SUBSCRIBE IT. There is no interface to imply it — DispatchAdminAction takes a function, not a provider
// — so `admin.action` has to be in your InitResult.Hooks or Core answers "plugin is not subscribed to
// hook admin.action" and every button on your list does nothing:
//
//	return nilda.InitResult{Hooks: []string{nilda.AdminActionHook}}, nil
//
// The grant is `admin_page`, the same one that buys the page. It is not `hooks`.
const AdminActionHook = "admin.action"

// AdminAction is one press of a row action: which page, which button, and which row.
//
// The id is the row's PRIMARY KEY, as text, from your own table. Nilda read it out of the row it showed;
// it never invents one and never sends you a row you did not declare a page for.
//
// Who pressed it is CallOf(ctx).ActorUserID, the person's Core user id (v0.62.0; "" from an older Core) — keep it
// on what the action changed ("refunded by"). Who MAY press it is Core's to decide: a person holding `plugin.manage`
// or your plugin's own `plugin.<key>.configure`.
type AdminAction struct {
	Page   string `json:"page"`
	Action string `json:"action"`
	ID     string `json:"id"`
}

// AdminActionResult is what the owner is told. `Message` is the field the admin reads — anything else you
// return is ignored, and an empty message shows "Done".
//
// Worth being exact about, because the failure is silent: an action that returns `{"result":"refunded"}`
// runs perfectly and the person who pressed the button sees "Done", with no way to learn what happened.
// Say what happened.
//
// The admin resolves Message through your manifest's `translations`, exactly as it does your page labels —
// so answer with a FIXED sentence ("Refunded") and translate it there, and the owner reads it in their own
// language. A sentence built per call ("Refunded order ord_42") matches no translation and is shown as you
// wrote it: keep the variable part out of it — the row the owner pressed the button on already says which.
type AdminActionResult struct {
	Message string `json:"message,omitempty"`
	// Reveal is a value the owner must copy NOW and will never be shown again — a new API key whose fingerprint alone
	// you keep. The admin draws it in a dialog that stays until the owner closes it, with a copy button, instead of
	// the message's short-lived notice; it is never translated, and Core keeps it out of its logs. Shown whole or not
	// at all: one longer than MaxAdminRevealLen characters, or holding a character a person cannot copy (a line
	// break, a control or bidi mark), is dropped — a cut key does not work. Empty: a message as before. From v0.50.0.
	Reveal string `json:"reveal,omitempty"`
	// Undo is this press's way back (v0.85.0), when its RowAction declares one that a press answers: with By, the
	// inverse's Args, the Target the press changed and — with a Check — the Version it left; with Bin, the Target alone,
	// naming the bin entry as Core.Trash took it (its kind and id). Nil: this press changed nothing that needs one.
	// Serve takes off one the declaration does not call for or that breaks it, and logs why: the press still worked,
	// and Core records it with no way back.
	Undo *WayBack `json:"undo,omitempty"`
}

// MaxAdminRevealLen bounds AdminActionResult.Reveal: Core drops a longer one, never cuts it.
const MaxAdminRevealLen = 512

// DispatchAdminAction routes a row-action press to your handler and shapes the reply Nilda expects.
//
//	func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
//		if out, handled, err := nilda.DispatchAdminAction(ctx, hook, payload, p.onAction); handled {
//			return out, err
//		}
//		// … your own hooks
//	}
//
//	func (p *Plugin) onAction(ctx context.Context, a nilda.AdminAction) (nilda.AdminActionResult, error) {
//		switch a.Action {
//		case "refund":
//			// A fixed sentence, translated in plugin.json — see AdminActionResult.
//			return nilda.AdminActionResult{Message: "Refunded"}, p.refund(ctx, a.ID)
//		}
//		return nilda.AdminActionResult{}, errors.New("This action is not available")
//	}
//
// An error you return reaches the owner as the reason the action did not run — its first 300 characters,
// through plugin.json's translations like Message — so make it a fixed sentence they can act on. An error that
// carries a call's raw text ("rpc error: code = …", a Core call's or another plugin's, wrapped or not) is never
// shown to a person: Core says you gave no reason, or, when that text says the call's answer was lost
// (DeadlineExceeded, Unavailable, Canceled, Internal), that it cannot tell whether the action ran. So refuse in
// your own words when you know nothing happened, and let a lost call's error through when you do not. It is your
// answer, not a failure: refusing an action, however often, never counts toward switching the plugin off.
// Serve sends every error your handler returns to Core as that answer (gRPC Unknown), whatever it wraps — a
// Core call's error included. Running out of time, crashing, or panicking is not an answer, and does count.
// handled=false means the hook was not a row action, so a plugin with hooks of its own passes it on rather
// than failing it.
func DispatchAdminAction(ctx context.Context, hook string, payload []byte, fn func(context.Context, AdminAction) (AdminActionResult, error)) (out []byte, handled bool, err error) {
	if hook != AdminActionHook {
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: a row action was pressed and this plugin registered no handler")
	}
	var a AdminAction
	if err := json.Unmarshal(payload, &a); err != nil {
		return nil, true, fmt.Errorf("nilda: admin.action payload: %w", err)
	}
	res, err := fn(ctx, a)
	if err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(res)
	return b, true, err
}

// AdminReportHook is the hook Core calls to fetch a "report" page's data, fresh, every time the page is
// opened or its filters change — the read equivalent of AdminActionHook.
//
// SUBSCRIBE IT, the same way and for the same reason:
//
//	return nilda.InitResult{Hooks: []string{nilda.AdminReportHook}}, nil
//
// The grant is `admin_page`, not `hooks`.
const AdminReportHook = "admin.report"

// AdminReportRequest is one open of a report page. Params is the CURRENT value of every field the page
// declared — its Fields work as filter inputs on a report page (see AdminPage.Fields), never stored
// settings, so there is nothing to read back from Init and everything arrives here instead. A field the
// owner left blank is simply absent from Params; default what an absent one means yourself, the same way
// you would default a missing argument to an ability.
type AdminReportRequest struct {
	Page   string            `json:"page"`
	Params map[string]string `json:"params,omitempty"`
}

// AdminReportResult is a report's answer: a table, in the SAME column vocabulary a "list" page's Columns
// already use (so Core draws both with the one component it already has), plus optional headline numbers
// shown above it — a total, a count, an average. Columns describes the shape; Rows is the data, one
// map per row keyed by each column's Key exactly the way a "list" page's own rows already are.
type AdminReportResult struct {
	Columns []ListColumn     `json:"columns"`
	Rows    []map[string]any `json:"rows"`
	Summary map[string]any   `json:"summary,omitempty"`
	// Notice is one sentence the admin shows above the report — chiefly what a zero means: "Back-in-stock requests
	// are switched off", so a 0 with nothing measuring does not read as a quiet shop (Core's lesson 13). A FIXED
	// sentence, translated through your manifest's translations like a label; at most MaxAdminNoticeLen characters.
	// From v0.50.0.
	Notice string `json:"notice,omitempty"`
	// Status (v0.79.0) is the report's one-line answer to "does this work", for a settings page that names this
	// report as its own Status (AdminPage.Status): Core draws it above that page's form. Nil: the settings page says
	// only that the plugin gave no status, with the link to this report.
	Status *ReportStatus `json:"status,omitempty"`
}

// ReportStatus is a report's one-line answer to "does this work" (v0.79.0) — the line a settings page whose Status names
// the report draws above its form. OK is drawn green, not OK red with Reason under it. Headline and Reason are FIXED
// sentences translated through your manifest's translations like a label; what a provider said in its own words goes in
// the report's rows, not here. Never put a credential, or any part of one, in either.
type ReportStatus struct {
	OK bool `json:"ok"`
	// Headline is the line itself: "Connected — test mode", "Not connected". One line, at most
	// MaxReportStatusHeadlineLen characters.
	Headline string `json:"headline"`
	// Reason says, when OK is false, why and what to do: "No key is set. Paste your restricted key below." At most
	// MaxAdminNoticeLen characters. Only a status that is not OK has one.
	Reason string `json:"reason,omitempty"`
}

// MaxReportStatusHeadlineLen bounds ReportStatus.Headline, as a label is bounded.
const MaxReportStatusHeadlineLen = MaxManifestLabelLen

// Validate checks the status as Core draws it: a headline on one line within its bound, and a reason within its own,
// on a status that is not OK.
func (s ReportStatus) Validate() error {
	if strings.TrimSpace(s.Headline) == "" {
		return fmt.Errorf("nilda: a report status needs a headline — it is the line the owner reads above the settings")
	}
	if strings.ContainsAny(s.Headline, "\r\n") {
		return fmt.Errorf("nilda: a report status's headline is one line")
	}
	if n := len([]rune(s.Headline)); n > MaxReportStatusHeadlineLen {
		return fmt.Errorf("nilda: a report status's headline is %d characters, longer than %d", n, MaxReportStatusHeadlineLen)
	}
	if s.Reason != "" && s.OK {
		return fmt.Errorf("nilda: only a status that is not OK has a reason")
	}
	if n := len([]rune(s.Reason)); n > MaxAdminNoticeLen {
		return fmt.Errorf("nilda: a report status's reason is %d characters, longer than %d", n, MaxAdminNoticeLen)
	}
	return nil
}

// ValidateStatus checks the page's Status against the pages of the same manifest, as Core does at install: only a
// settings page names one, and it names a report page among pages. A page with no Status passes.
func (p AdminPage) ValidateStatus(pages []AdminPage) error {
	if p.Status == "" {
		return nil
	}
	if p.Kind != AdminPageSettings {
		return fmt.Errorf("nilda: page %q: only a settings page has a status report — a %s page shows its own answer", p.Key, p.Kind)
	}
	for _, other := range pages {
		if other.Key == p.Status && other.Kind == AdminPageReport {
			return nil
		}
	}
	return fmt.Errorf("nilda: page %q: its status %q is not a report page of this manifest", p.Key, p.Status)
}

// MaxAdminNoticeLen bounds AdminReportResult.Notice: Core cuts a longer one.
const MaxAdminNoticeLen = 300

// DispatchAdminReport routes a report-page open to your handler, the same shape DispatchAdminAction uses:
//
//	func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
//		if out, handled, err := nilda.DispatchAdminReport(ctx, hook, payload, p.onReport); handled {
//			return out, err
//		}
//		// … your own hooks
//	}
//
//	func (p *Plugin) onReport(ctx context.Context, req nilda.AdminReportRequest) (nilda.AdminReportResult, error) {
//		from, to := req.Params["from"], req.Params["to"]
//		rows, total := p.salesBetween(ctx, from, to)
//		return nilda.AdminReportResult{
//			Columns: []nilda.ListColumn{{Key: "day", Label: "Day"}, {Key: "total", Label: "Revenue", Type: "number"}},
//			Rows:    rows,
//			Summary: map[string]any{"total_revenue": total},
//		}, nil
//	}
//
// handled=false means the hook was not a report open, so a plugin with hooks of its own passes it on.
func DispatchAdminReport(ctx context.Context, hook string, payload []byte, fn func(context.Context, AdminReportRequest) (AdminReportResult, error)) (out []byte, handled bool, err error) {
	if hook != AdminReportHook {
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: a report page was opened and this plugin registered no handler")
	}
	var req AdminReportRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, true, fmt.Errorf("nilda: admin.report payload: %w", err)
	}
	res, err := fn(ctx, req)
	if err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(res)
	return b, true, err
}

// AdminCalendarHook is the hook Core calls to fetch a "calendar" page's events for the range it is
// drawing, fresh, every time the page is opened or its filters change — the dated counterpart of
// AdminReportHook.
//
// SUBSCRIBE IT, the same way and for the same reason:
//
//	return nilda.InitResult{Hooks: []string{nilda.AdminCalendarHook}}, nil
//
// The grant is `admin_page`, not `hooks`.
const AdminCalendarHook = "admin.calendar"

// AdminCalendarRequest is one open of a calendar page: the range Core is drawing and the CURRENT value of
// every field the page declared. From is inclusive and To exclusive, both RFC 3339 instants; Core asks at
// most 42 days at a time. Params works exactly as on a report page (see AdminPage.Fields): a field the
// owner left blank is simply absent from it, and default what an absent one means yourself.
type AdminCalendarRequest struct {
	Page   string            `json:"page"`
	From   string            `json:"from"`             // RFC 3339 instant, inclusive
	To     string            `json:"to"`               // RFC 3339 instant, exclusive; Core asks at most 42 calendar days
	Params map[string]string `json:"params,omitempty"` // the page's Fields as filters, as on a report page
}

// AdminCalendarResult is a calendar's answer: the events to draw in the range, optional shades behind
// them, and whether you had to leave events out. Core caps a reply at 2000 events, 500 shades and
// 512 KiB, and strings pass through PlainText like every other label you send.
type AdminCalendarResult struct {
	Events    []CalendarEvent `json:"events"`
	Shaded    []CalendarShade `json:"shaded,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

// CalendarEvent is one event on the grid — timed (Start and End) or a bar over whole days (StartDate and
// EndDate, exclusive); an event with neither is dropped. ID is a row id of the page's RowsPage: opening
// the event shows that row's sheet, with that page's row actions and its form when the page has one.
type CalendarEvent struct {
	ID        string `json:"id"` // a row id of RowsPage
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle,omitempty"`
	Start     string `json:"start,omitempty"` // RFC 3339: a timed event …
	End       string `json:"end,omitempty"`
	StartDate string `json:"start_date,omitempty"` // … or "2006-01-02" days, EndDate exclusive: a bar over days
	EndDate   string `json:"end_date,omitempty"`
	Lane      string `json:"lane,omitempty"` // the day view's column: "Table 4"
	Tone      string `json:"tone,omitempty"` // a Badge* tone
}

// CalendarShade is a stretch shaded behind the events — the hours you take bookings, a closed day.
type CalendarShade struct {
	Start     string `json:"start,omitempty"`
	End       string `json:"end,omitempty"`
	StartDate string `json:"start_date,omitempty"`
	EndDate   string `json:"end_date,omitempty"`
	Label     string `json:"label,omitempty"`
	Lane      string `json:"lane,omitempty"`
}

// DispatchAdminCalendar routes a calendar-page open to your handler, the same shape DispatchAdminReport
// uses:
//
//	func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
//		if out, handled, err := nilda.DispatchAdminCalendar(ctx, hook, payload, p.onCalendar); handled {
//			return out, err
//		}
//		// … your own hooks
//	}
//
//	func (p *Plugin) onCalendar(ctx context.Context, req nilda.AdminCalendarRequest) (nilda.AdminCalendarResult, error) {
//		events, shades, more := p.between(ctx, req.From, req.To)
//		return nilda.AdminCalendarResult{Events: events, Shaded: shades, Truncated: more}, nil
//	}
//
// handled=false means the hook was not a calendar open, so a plugin with hooks of its own passes it on.
func DispatchAdminCalendar(ctx context.Context, hook string, payload []byte,
	fn func(context.Context, AdminCalendarRequest) (AdminCalendarResult, error)) (out []byte, handled bool, err error) {
	if hook != AdminCalendarHook {
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: a calendar page was opened and this plugin registered no handler")
	}
	var req AdminCalendarRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, true, fmt.Errorf("nilda: admin.calendar payload: %w", err)
	}
	res, err := fn(ctx, req)
	if err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(res)
	return b, true, err
}

// Setting returns one of this plugin's stored settings, as a string.
//
// Values arrive at Init and do not change while the process runs: Core RESTARTS a plugin when its settings
// are saved, so a running plugin never holds a key the owner has already replaced. That is why there is no
// watch API here — there is nothing to watch.
//
// It reads TEXT: text, textarea, url, email, phone, select, radio and color fields. Core sends a switch as true or false
// and a number as a number, never as the word, so Setting answers "" for both whatever the owner chose: comparing it with
// "true" reads every switch as off. Read a switch with SettingBool and a number with SettingNumber. When Init is done,
// Serve logs a warning for each switch or number that was read with Setting and never with its own reader.
func (c *Core) Setting(key string) string {
	if c == nil {
		return ""
	}
	switch v := c.settings[key].(type) {
	case string:
		return v
	case bool, float64, int:
		c.reads.text(key)
	}
	return ""
}

// settingReads is which switches and numbers a plugin read while its Init ran: with Setting (asText), and with
// SettingBool or SettingNumber (asItself). Serve gives one to the Core it hands to Init and ends it when Init is done;
// any other Core, a test's included, has none and notes nothing.
type settingReads struct {
	asText, asItself sync.Map // by key
	done             atomic.Bool
}

func (r *settingReads) text(key string) {
	if r != nil && !r.done.Load() {
		r.asText.Store(key, true)
	}
}

func (r *settingReads) itself(key string) {
	if r != nil && !r.done.Load() {
		r.asItself.Store(key, true)
	}
}

// warnMisreadSettings says which switches and numbers were read with Setting alone, once Init has read the settings. A
// plugin that asks Setting first and then the right reader — one helper for fields of every type — reads the owner's
// choice, and hears nothing. The values are not logged.
func (c *Core) warnMisreadSettings() {
	if c.reads == nil {
		return
	}
	c.reads.done.Store(true)
	for _, key := range slices.Sorted(maps.Keys(c.settings)) {
		if _, text := c.reads.asText.Load(key); !text {
			continue
		}
		if _, right := c.reads.asItself.Load(key); right {
			continue
		}
		is, reader := "a switch", "SettingBool"
		if _, isSwitch := c.settings[key].(bool); !isSwitch {
			is, reader = "a number", "SettingNumber"
		}
		c.Log().Warn("a setting that is not text was read with Setting, which answers \"\" for it whatever the owner chose",
			"setting", key, "it_is", is, "read_it_with", reader)
	}
}

// SettingBool returns a boolean setting.
func (c *Core) SettingBool(key string) bool {
	if c == nil {
		return false
	}
	switch v := c.settings[key].(type) {
	case bool:
		c.reads.itself(key)
		return v
	case string:
		return v == "true" || v == "1"
	}
	return false
}

// SettingNumber returns a numeric setting. JSON numbers arrive as float64, so this is the one accessor that
// has to look at more than one type.
func (c *Core) SettingNumber(key string) float64 {
	if c == nil {
		return 0
	}
	switch v := c.settings[key].(type) {
	case float64:
		c.reads.itself(key)
		return v
	case int:
		c.reads.itself(key)
		return float64(v)
	}
	return 0
}

// HasSetting reports whether a setting holds a non-empty value. Use it before doing work that cannot
// succeed without one — "no API key configured yet" is a state to handle, not an error to log every minute.
func (c *Core) HasSetting(key string) bool {
	if c == nil {
		return false
	}
	switch v := c.settings[key].(type) {
	case nil:
		return false
	case string:
		return v != ""
	default:
		return true
	}
}

// ListRowState declares the cells and buttons a list page's rows take from your admin.list.rows hook (v0.59.0).
type ListRowState struct {
	// Columns are cells you compute per row, drawn after the page's Columns in this order, in the same vocabulary
	// (Type, Badges, Labels, Currency). Each Key is NOT a column of Table — it may not equal one — and they cannot
	// be searched, sorted or filtered. CurrencyColumn, TypeBy and Reference are not allowed here. At most
	// MaxRowStateColumns.
	Columns []ListColumn `json:"columns,omitempty"`
	// Actions makes your answer decide which of the page's Actions each row offers: a row's Actions list is the
	// buttons it shows (an empty list: none). A row your answer leaves out shows its buttons as without RowState.
	// A row action's ShownWhen still applies on top.
	Actions bool `json:"actions,omitempty"`
}

// MaxRowStateColumns bounds ListRowState.Columns.
const MaxRowStateColumns = 4

// AdminListRowsHook is the hook Core calls for a list page with RowState (v0.59.0). Subscribe it like
// AdminActionHook; the grant is `admin_page`.
const AdminListRowsHook = "admin.list.rows"

// AdminListRowsRequest names the page and the primary keys (as text) of the rows Core is about to draw.
type AdminListRowsRequest struct {
	Page string   `json:"page"`
	IDs  []string `json:"ids"`
}

// AdminListRowsResult answers by row id. An id Core did not send is ignored; a cell key not in RowState.Columns,
// or an action key not in the page's Actions, is dropped.
type AdminListRowsResult struct {
	Rows map[string]AdminListRow `json:"rows"`
}

// AdminListRow is one row's state. Actions has NO omitempty on purpose: [] means "no buttons", while nil is sent
// as null and Core reads null as "no opinion" (the row shows its buttons as without RowState).
type AdminListRow struct {
	Cells   map[string]any `json:"cells,omitempty"`
	Actions []string       `json:"actions"`
}

// DispatchAdminListRows routes the admin.list.rows hook to your handler and shapes the reply Nilda expects, the
// way DispatchAdminAction does; handled=false means the hook was another one.
func DispatchAdminListRows(ctx context.Context, hook string, payload []byte, fn func(context.Context, AdminListRowsRequest) (AdminListRowsResult, error)) (out []byte, handled bool, err error) {
	if hook != AdminListRowsHook {
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: a list page asked for its rows' state and this plugin registered no handler")
	}
	var r AdminListRowsRequest
	if err := json.Unmarshal(payload, &r); err != nil {
		return nil, true, fmt.Errorf("nilda: admin.list.rows payload: %w", err)
	}
	res, err := fn(ctx, r)
	if err != nil {
		return nil, true, err
	}
	b, err := json.Marshal(res)
	return b, true, err
}
