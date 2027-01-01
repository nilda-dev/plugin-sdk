> **Not writing Go?** You do not have to. Nilda talks to plugins over gRPC, which is not a Go idea — see
> [ANY_LANGUAGE.md](ANY_LANGUAGE.md) for the whole contract: the handshake, AutoMTLS, the proto, and a
> working Python sketch. This guide is the Go SDK, which hides all of it.

# Nilda Plugin SDK

> The contract Core and every plugin share, and the surface a plugin author actually writes against.
>
> **Status:** built and shipping. Contract **v2** (`nilda.plugin.v2`, `ProtocolVersion = 2`).
>
> Every code example here is real: the types, methods and field names below exist in this module. The
> previous version of this document showed `nilda.ServeApp`, `core.Datastore.DB()`, `core.Routes.Mount()`
> and an `OnContentSaved` handler — none of which ever existed. Someone following it wrote code that did
> not compile. If you find a mismatch between this file and the code, the code is right and this file is a
> bug.

---

## 1. The shape of the system

A plugin is **its own binary, in its own process**. Core spawns it, and they speak gRPC over
`hashicorp/go-plugin`. One rule explains where everything lives:

> **gRPC is how Core calls the plugin. HTTP is how the plugin calls Core.**

```mermaid
flowchart LR
    subgraph core["Core process"]
        H["plugin host<br/>spawn · handshake · supervise"]
        API["/api/rest/v1<br/>REST + GraphQL"]
        EG["egress proxy"]
        PG[("Postgres")]
    end
    subgraph plug["Plugin process (its own binary)"]
        P["your Handler"]
    end
    EXT["api.stripe.com<br/>and friends"]

    H -- "gRPC: Init · hooks · events" --> P
    P -- "HTTP + scoped token: read & write everything" --> API
    P -- "gRPC: its own KV · emit events" --> H
    P -- "SQL (DML only): its schema + read-only views" --> PG
    P -- "declared hosts only, logged" --> EG
    EG --> EXT
```

Five doors, and each is capability-gated:

| Door | Transport | What it is for | Needs |
|---|---|---|---|
| Core → plugin | gRPC | `Init`, hooks, events (`Health` is defined and never called: a plugin is supervised by its process and its calls) | — |
| plugin → Core data | **HTTP** to `/api/rest/v1` | read *and write* content, media, taxonomy, menus | a write/read capability |
| plugin → Core state | gRPC | its own KV namespace, emitting events | `kv`, `events` |
| plugin → its tables (Core-owned) | SQL | real transactional data, joins against Core's published data | `datastore` |
| plugin → the internet | HTTP via Core's proxy | payment gateways, SMS, exchanges | a `network` declaration |

---

## 2. Writing a plugin

```go
package main

import (
	"context"

	nilda "github.com/nilda-dev/plugin-sdk"
)

type Shop struct{ core *nilda.Core }

func main() { nilda.Serve(&Shop{}) }

// Init runs once, after the handshake. Everything the plugin was granted arrives here.
func (s *Shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	s.core = core
	return nilda.InitResult{
		Hooks: []string{"content.saved"}, // requires `hooks`
		// requires `events`. Nilda's own shop plugin emits this when an order is paid, and Core lets
		// only the plugin holding `commerce` use the `ecommerce.*` names, so no other plugin can fake one.
		Events: []string{"ecommerce.order_paid"},
		Schedules: []nilda.Schedule{ // requires `schedule`
			{Name: "reminders", Cron: "0 9 * * *"},
		},
		// RouteAddr: addr,                // requires `route` — see §5
	}, nil
}

func (s *Shop) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	// Filter-style: return the payload, modified or not.
	return payload, nil
}

func (s *Shop) HandleEvent(ctx context.Context, eventType string, data []byte) error {
	return nil
}
```

`Handler` is those three methods. There is no `ServeApp` and no second plugin type — an "app" plugin is
just one that declared `route` and `datastore`.

---

## 3. Reading and writing Nilda's data

`core.API()` is an HTTP client already carrying this plugin's scoped token. It talks to the same surface
any external integration talks to, so there is one API to learn and one to maintain.

The base URL is Core's `/api/rest/v1` — the versioned contract of SPEC_73/74, and the only surface that
authenticates API tokens. The content type is part of the PATH.

**Failures worth branching on.** A 429 or a 5xx is retried for you with exponential backoff, honouring
`Retry-After`; a 4xx is not, because repeating it changes nothing. A `Retry-After` the call cannot wait out —
longer than ten seconds, or past your context's deadline — is not waited: you get the error at once.

**Your token is rate-limited like any API token.** Core allows `API_RATE_LIMIT_PER_TOKEN` requests in its
window — 1,000 an hour unless the operator set otherwise — and answers the next with 429 and a `Retry-After`
that can be most of the hour. The client does not wait that long inside your code: it returns the 429 at once,
with Core's figure in `APIError.RetryAfter`. Plan bulk work to fit (one `/batch` call carries 50 operations), and
**a job that writes much must pause for that long and go on** — neither fail the run nor skip the record.

```go
var apiErr *nilda.APIError
if errors.As(err, &apiErr) {
    switch {
    case apiErr.Forbidden(): // the manifest is missing a capability — a backoff will not fix it
    case apiErr.NotFound():
    case apiErr.Conflict():
    case apiErr.RateLimited():
    }
    log.Print(apiErr.Code) // Core's own error code, rather than matching on a sentence
}
```

**Writing in bulk?** A `POST` or `PATCH` is never retried automatically, because it may have succeeded
before the response was lost and repeating it would create a second row. Give each unit of work its own
key and it becomes safe:

```go
for _, row := range rows {
    if err := api.WithIdempotencyKey(row.ID).Post(ctx, "/content/product", row, nil); err != nil {
        return err
    }
}
```

An importer interrupted at row 312 can then be run again from the start — within 24 hours — without
producing 312 duplicates. Core keeps the FIRST result for each key and hands it back to every repeat of the
same request (marked `Idempotent-Replayed: true`), errors included, so a retry after a 5xx cannot write
twice. The same key on a different request is refused (422); a repeat while the first is still running is
refused (409); a request Core refused (4xx) gives its key back, and so does a 503 — "nothing changed, ask
again" — so the same key runs again. Keys belong to your plugin's identity, not
its token, so they survive a restart — under the same scopes: a repeat made with different ones (an update
changed what your plugin may do) is a different request, refused 422, never handed the first answer.

`WithMaxRetries` tunes the patience — a hook runs inside Core's budgets, so less is sometimes right. Each
call Core makes to you has `PLUGIN_CALL_TIMEOUT` (5 seconds by default); every subscriber of one hook
shares ten seconds (an event is delivered to each subscriber on its own, a call each attempt); and everything one public page asks of plugins — its widgets and its footer
scripts together — shares 1.5 seconds, past which the page renders without the rest. Two calls get more:
`Init` has `PLUGIN_INIT_TIMEOUT` (30 seconds by default), because a one-time data step runs there, and a
payment gateway's four hooks (describe, start, refund, sync) have at most 15 seconds or `PLUGIN_CALL_TIMEOUT`, whichever is longer — less
when the request that asked has less left, since `payment.start` and `payment.describe` run inside it
(PAYMENTS.md).

```go
api := s.core.API()

// Create — this is what no plugin could do before contract v2.
// A single resource comes back wrapped in a `data` envelope (SPEC_74).
var created struct {
	Data struct {
		ID       string `json:"id"`
		AuthorID string `json:"author_id"` // this plugin's service account
		Version  int    `json:"version"`   // 0 for a new item, one more for every edit
	} `json:"data"`
}
err := api.Post(ctx, "/content/product", map[string]any{
	"title":  "Blue Widget",
	"status": "draft",
	"values": map[string]any{"sku": "BW-1"},
}, &created)

// Query, with real filters and keyset pagination.
var page struct{ Data []map[string]any `json:"data"` }
err = api.Get(ctx, "/content/product", url.Values{"status": {"published"}}, &page)

// Edit, publish, delete. An edit names the version it was made against.
id := created.Data.ID
err = api.Patch(ctx, "/content/product/"+id, map[string]any{"title": "Blue Widget v2", "version": created.Data.Version}, nil)
err = api.Post(ctx, "/content/product/"+id+"/publish", nil, nil)
err = api.Delete(ctx, "/content/product/"+id)

// Many operations in one round trip — up to 50 a request (Core's API_BATCH_MAX), so an importer
// creates 500 products in ten.
err = api.Post(ctx, "/batch", batchOps, &batchResult)
```

**An edit names the version it read.** A content item starts at version 0 and every accepted `PATCH` adds 1; publishing,
filing it under terms and writing its layout do not. Send the `version` you last read (every content answer carries it).
When somebody edited the item since, Core answers 409 and changes nothing (`APIError.Conflict`): read the item again, decide
again, and send its new version. A `PATCH` without a `version` is held to version 0, so it works on an item nobody has edited
and is a 409 on every other. A `PATCH`'s `values` are merged key by key, and a new `body` leaves the `excerpt` as it was; send
`"excerpt": ""` for one made from the new body.

**A slug is one item's per language**, and `PageBySlug` answers in the site's default language: a page in another one is a 404
there, also under a slug nothing else has. Ask for it with its language, `api.Get(ctx, "/pages/"+slug, url.Values{"locale":
{"de"}}, &out)`.

**A translation** is `POST /content/{type}/{id}/translations/{lang}`: Core answers 201 with a draft copy in that language (the
title, slug, body, excerpt and values), an item of its own with its own version, linked to the first. A language that is none,
the item's own, or one it already has is a 422.

Other resources: `/media`, `/media/:id`, `/users/:id`, `/taxonomies`, `/taxonomies/:key/terms`,
`/terms/:id`, `/menus`, `/site`. GraphQL is at Core's `/api/graphql`.

A file goes into the media library with `api.UploadMedia` (needs `media.write`) — `POST /media` takes a
multipart upload, not JSON, so `api.Post` cannot send one:

```go
var up struct{ Data struct{ ID string `json:"id"` } `json:"data"` }
err = api.UploadMedia(ctx, "kettle.jpg", file, "A copper kettle", &up)
```

A file that is SOLD or handed over (a shop's download) goes in with `api.UploadPrivateMedia(ctx, name, file, &up)`
instead: Core's `POST /media` with `private=true` makes it private in the insert, so it never has a public address —
uploading it public and making it private afterwards leaves a moment in which it does. Only the site's own people and
its plugins open it (`api.MediaFile`).

**Check before you use it.** `core.API()` is `nil` when the manifest declared no capability that grants
API access (and `core.HasCapability("email")` answers the same question for any one capability — a mirror
of what Core enforces, never the enforcement):

```go
if !core.HasAPI() {
	return nilda.InitResult{}, fmt.Errorf("this plugin needs content.write — add it to the manifest")
}
```

A refusal comes back as `*nilda.APIError` carrying Core's own message, and `Forbidden()` marks the case
whose fix is a manifest change rather than a retry:

```go
var apiErr *nilda.APIError
if errors.As(err, &apiErr) && apiErr.Forbidden() {
	// the token lacks the scope — the manifest is missing a capability
}
```

### Real SQL, when HTTP is the wrong tool

**You declare your tables. Core creates them, and Core owns them.** The data is the site owner's, not
yours — so it outlives your plugin.

```json
"capabilities": ["datastore"],
"tables": [
  {
    "name": "orders",
    "columns": [
      {"name": "id",         "type": "uuid",        "primary_key": true, "default": "gen_random_uuid()"},
      {"name": "content_id", "type": "uuid",        "null": true},
      {"name": "qty",        "type": "int",         "default": "0"},
      {"name": "sku",        "type": "text",        "unique": true, "null": true},
      {"name": "created_at", "type": "timestamptz", "default": "now()"}
    ],
    "indexes": [{"columns": ["content_id"]}]
  }
]
```

Then query it, joined against read-only views over Core's **published** data, in one statement instead of
pulling every row over HTTP:

```sql
SELECT c.title, o.qty
FROM orders o                         -- your table, in your schema, created by Core
JOIN public.core_content c ON c.id = o.content_id
WHERE o.created_at > now() - interval '7 days'
```

**Bound your connections the moment you open them.** Your role is capped by Core at 20 connections, a statement
of at most a minute and a transaction idle at most a minute, and every connection you hold is one the database
server serves beside the site. `database/sql` opens without any limit while Core calls you up to sixteen times at
once, so an unbounded pool meets the cap under load and your own calls fail. `nilda.LimitDatastorePool` holds you to
`nilda.DatastoreMaxConns` (two):

```go
db, err := sql.Open("pgx", core.DatastoreDSN) // any Postgres driver; the SDK imports none
if err != nil {
	return nilda.InitResult{}, err
}
nilda.LimitDatastorePool(db)
```

Then three rules no setting keeps for you: pass the call's `ctx` to every query (`QueryContext`, `ExecContext`,
`BeginTx`), so a query never outlives the hook that asked; **never hold a transaction, or a connection, while you
call Core** (`core.API()`, `Services`, `Payments`) or anything else over the network — the call may need the
connection you are holding, and both then wait for a timeout; and build SQL with placeholders (`$1`) only — a table
or column chosen at run time comes from a fixed list in your code, never from a request.

**Your role has `SELECT`, `INSERT`, `UPDATE`, `DELETE` — and no DDL at all.** `CREATE TABLE` fails.
`DROP TABLE` fails. `ALTER` fails. Postgres refuses them; this is not a rule you are asked to respect.

Why it works this way: the schema used to be created `AUTHORIZATION <your role>`, which made it yours —
and so uninstalling a shop plugin ran `DROP SCHEMA CASCADE` and destroyed every order the shop had ever
taken. **Uninstalling a plugin must not delete the site's records.** Ownership was the bug.

What that means for you day to day:

- **Adding a column is additive and safe.** Declare it; the next enable adds it. Ship a `default` if you
  want `NOT NULL`, because a bare `NOT NULL` cannot be added to a populated table.
- **You cannot drop or retype a column, or move the primary key.** Nothing in the plugin path emits
  destructive DDL, and an update that marks a different column `primary_key` is refused before anything
  changes — as is switching on a reinstall over the tables an earlier install left (the install itself
  succeeds; its first enable is refused). Need a different shape? Declare a new
  table and move the rows with the DML you already have.
- **A new unique column or index must fit the rows already there.** An update whose new unique column or
  index would put two existing rows on one value — a new unique column whose `default` gives every row the
  same value, say — is refused before anything changes, naming the table.
- **The site keeps working while your tables change.** Core adds only the columns a table does not have
  yet, and builds an index `CONCURRENTLY`, after the table statements commit — so a new index on a
  populated table does not hold the site's writes to it while it builds.
- **Types are a fixed set**: `uuid`, `text`, `int`, `bigint`, `numeric`, `bool`, `timestamptz`, `date`,
  `jsonb`. Defaults are a fixed set too (`now()`, `gen_random_uuid()`, `'{}'::jsonb`, `true`, `0`, …) plus
  plain numbers and quoted strings. A declaration cannot express `DROP TABLE users`, which is the whole
  reason it is a declaration and not a `.sql` file you ship.
- **A default must fit its column**, by Postgres's own rule: a `text` column takes any default; `now()` fits
  `timestamptz` and `date`, `gen_random_uuid()` fits `uuid`, `true`/`false` fit `bool`, a plain number fits
  `int`, `bigint` and `numeric` within its range (below); a quoted string must be a value of the column's type (`'42'` on an `int`,
  `'yes'` on a `bool`). A quoted date or time is left to Postgres, which reads too many spellings of one to
  restate — a wrong one still fails when the table is built.
- **Limits**: at most 152 tables, 64 columns a table, 16 indexes a table and 32 columns an index (Postgres
  builds no wider). The 16 counts every index Core builds on the table — its unique columns, and the one a
  list page's `order_by` adds, as well as the ones you list. No column may take the name of a column Postgres
  keeps on every table (`tableoid`, `xmin`, `cmin`, `xmax`, `cmax`, `ctid`), and no table the name Postgres
  gives another's primary key (`orders_pkey` beside `orders`). A plain-number default must fit its column —
  `int` holds −2,147,483,648 to 2,147,483,647, rounded first — because Postgres builds the table either way
  and refuses every row that takes the default.
- **Index names are Core's**: `<table>_<columns>_idx` (`_uniq` for a unique one), so `gateway` indexing
  `txn_ref` and `gateway_txn` indexing `ref` would share a name, and so would an index and a table called
  what it would be called. Either is refused, naming both declarations — one of the two would otherwise
  never be built.
- **`nilda plugin check` validates the declaration locally** — types, defaults, limits, names — naming the
  exact table and column. The two rules that depend on what a site already holds — moving the primary key,
  and a new unique column or index the existing rows cannot take — need that site's tables, so they are
  checked when the update is applied there, before anything changes.

### Your own content types and taxonomies

A shop's products, a booking plugin's services and their categories are **Core content**, not rows in your
tables: they get an archive page, a slug, SEO and a sitemap entry for free, and they outlive your plugin.
Declare them, and Core creates them on every enable — additively, never deleting or retyping a field:

```json
"capabilities": ["content.write", "taxonomy.write"],
"content_types": [{"key": "shop_product", "label": "Products", "fields": [
  {"key": "price", "label": "Price", "type": "number"}
]}],
"taxonomies": [{"key": "shop_category", "label": "Categories", "hierarchical": true,
  "applies_to": ["shop_product"]}]
```

- **Namespaced by your plugin's key.** Every key starts with `<key>_`. A content type key is at most 40
  characters — the content-type registry's own bound — and a taxonomy key at most 60.
- **Bounded**: at most 8 content types of at most 48 fields each, and 8 taxonomies, each attached to between
  1 and 32 content types (`applies_to` is required: a taxonomy attached to nothing is a tree nobody can use).
- **A public address for a taxonomy: `taxonomy_archives`.** A declared taxonomy has no page of its own until you give
  it one URL segment, `"taxonomy_archives": {"shop_category": "product-category"}` (a shop's categories at
  WooCommerce's `/product-category/<slug>`). While your plugin runs, Core serves each term's archive at
  `/<prefix>/<slug>` — flat, the term's own slug, never its parents' path — and the sitemap, the breadcrumbs, the slug
  redirects and a shop term's chip link all read that address; when your plugin stops, the address goes with it. The
  prefix is one lowercase segment of letters and digits joined by single hyphens, at most 40 characters; Core refuses a
  key your `taxonomies` do not declare, one of its own archives (`category`, `tag`, `author`, `search`) or reserved roots,
  your own `route_prefix`, and one prefix for two taxonomies — and a prefix another running plugin holds costs your
  taxonomy its pages, never your start. A taxonomy without one keeps no public address (and is in no sitemap).
- **Owned by whoever created it.** A second plugin declaring a key you created is refused by name — and so
  is it after you are uninstalled, because the type and its items stay with the site: the refusal says to
  reinstall you, or to delete the type first. Where two plugins' keys overlap (`shop` and `shop_widgets`), a
  key under both belongs to the longer: `shop_widgets_gadget` is `shop_widgets`'s, whoever installed first.

#### The default page of your content type

A content type's own page is drawn by the site's theme, and a theme knows nothing about your product or your
service: with nothing else it draws your item the way it draws a blog post. Ship the page with the type — as
WooCommerce ships its Single Product template and a theme may replace it:

```json
"templates": [{"content_type": "shop_product", "name": "Product page", "tree": {"nodes": [
  {"id": "main", "kind": "section", "children": [{"id": "col", "kind": "column", "children": [
    {"id": "title", "kind": "widget", "widget": "product_field", "config": {"field": "title", "level": 1}},
    {"id": "price", "kind": "widget", "widget": "product_field", "config": {"field": "price"}},
    {"id": "buy", "kind": "widget", "widget": "add_to_cart", "config": {"variations": true}},
    {"id": "body", "kind": "widget", "widget": "post_content"}
  ]}]}
]}}]
```

- **Only your own types.** `content_type` names a type this manifest declares in `content_types`; a plugin names
  no other surface (not the header, not the posts' page, not another plugin's type). One template per type.
- **A page-builder layout**, the format a theme's `trees/<kind>.json` has — never HTML. It is checked by the
  builder's own rules at install: known widgets with settings they accept, nothing Pro-only (it must draw on a
  free site), at most 64 KiB, and the item placed (`post_content`, or a title, excerpt or featured image).
  Core's storefront widgets count as known before your plugin runs; a product widget with no product chosen
  draws the product the page is about.
- **A default, not a lock.** Core stores it on every enable and draws it for the type's pages; the active
  theme's own design of that page wins over it, and the owner's edit (in the page builder, or by asking the
  assistant) wins over both — Reset brings yours back. Switching your plugin off or removing it takes your
  template back; the owner's edits of it stay.

Views, not tables, on Core's side: `core_content`, `core_users`, `core_media`, `core_terms`,
`core_content_terms`. They carry published rows and public columns only — a view cannot apply per-viewer
visibility, so anything whose answer depends on *who is asking* goes through the API, which enforces it
properly. `core_content` also leaves out what the site hides from everyone — embargoed items and items past
their expiry — and has an `unlisted` column: an unlisted item is readable by its link, so it is there for your
joins, but leave it out of anything you list, as the site's own lists do. Your role cannot read Core's tables
and cannot reach another plugin's schema.

### What happens when a site owner removes your plugin

| | |
|---|---|
| Your process | stopped |
| Your login role | dropped — nothing can connect |
| Your tables and every row | **kept**, owned by Core |
| Your KV namespace | purged (no schema, no export path, nothing an operator could inspect) |
| Content you created in Core | kept, still attributed to your plugin |

The owner sees retained data listed with its real size and can delete it deliberately, by retyping the
plugin key. Reinstalling finds the tables still there.

---

## 4. Capabilities

Declared in the manifest, approved by the site owner at install, enforced by Core on every call.

| Capability | Grants |
|---|---|
| `content.read` / `content.write` | read / create, edit, publish, delete content of any type |
| `media.read` / `media.write` | read / upload and delete media; with `media.read`, answer Core's question which of the site's media your own records show — see "Which media you show" |
| `taxonomy.read` / `taxonomy.write` | read / manage terms |
| `menus.read` / `menus.write` | read / edit navigation |
| `users.read` | read user identity |
| `hooks` | receive hook callbacks |
| `events` | subscribe to events, and emit your own — see below for which names are yours |
| `datastore` | a dedicated Postgres schema, tables Core creates from your declaration, DML-only access |
| `kv` | a scoped key-value namespace for small state: a value is at most 64 KiB (a larger one answers `InvalidArgument`), and on every install one plugin holds at most 10,000 keys and 16 MiB (in Core's memory on a Lite install, beside Core's cache on Dragonfly, where writes racing each other at the very edge can pass it together) — a write past that answers `ResourceExhausted`, after expired keys are cleared (on Dragonfly by re-counting the namespace, at most once a minute for each plugin: a write refused within a minute of the last re-count is refused on the count as it stood), with no `google.rpc.RetryInfo` (a call past the kv rate limit carries one; waiting does not empty a full namespace); declare `datastore` for more |
| `marketing_suppressions` | read the site's email suppression list after a cursor, add a withdrawal your plugin recorded to it, and lift a person's own unsubscribe once that person consented again later — `Core.MarketingSuppressions`, `Core.SuppressMarketing`, `Core.LiftMarketingSuppression`; Core tells each change with `email.suppressed`, never with the address — see SHOP_MARKETING.md §5 (Core from the release built on the SDK version that carries `marketingsuppressions.go`) |
| `route` | a reverse-proxied URL prefix |
| `secrets` | keep your own secrets with Core — a sign-in token for a service the owner connects — encrypted, and still there after a restart; see "Keeping a secret" |
| `render.assets` | load its own scripts on public pages — see §4.1 |
| `widget` | contribute page-builder widgets — see §4.1 |
| `email` | send mail through the site's mailer (Core fixes the sender) |
| `schedule` | ask Core to run recurring work and call back |
| `abilities` | offer your actions to the site's AI agent — see §4.2 |
| `admin_page` | your own section of the admin sidebar: settings forms and list pages — see §5 |
| `field` | contribute a kind of field to content types and forms — see "Contributing a field type" |
| `auth_provider` | put a sign-in button on the login page — see §5 |
| `search_provider` | be the site's search engine — see §5 |
| `commerce` | be the site's shop: supply the products, prices and cart the storefront widgets draw — see §5 |
| `payment_gateway` | be one payment processor for the site — Stripe, PayPal, a bank — see "Taking payments" (Core from the release built on SDK v0.10.0) |
| `payment_session` | take payments through the site's gateways: an order, a deposit, a donation — see "Taking payments" (the same release) |
| `service_provider` | answer other plugins through Core's service desk, in the contracts the manifest `provides` — see "Answering and asking other plugins" (Core from the release built on SDK v0.14.0) |
| `service_consumer` | ask other plugins through Core's service desk, in the contracts the manifest `requires` or `uses` (the same release) |
| `visitor_tools` | let visitors' own AI agents read and submit through your public actions — see "What a visitor's own AI agent may do" (Core from the release built on SDK v0.18.0) |
| `site_files` | answer at `/agents.md` or `/.well-known/<name>` at the site's root — see "Files at the site's root" (the same release) |
| `personal_data` | answer the site's privacy requests about the people in your own tables: hand over and erase a person's records by email — see "Answering privacy requests" (Core from the release built on the SDK version that carries `privacy.go`) |
| `page_access` | open a private page to the visitors you name, one at a time — see "A page only some visitors may read" (Core from the release built on SDK v0.96.0) |
| `import` | bring a site over from another platform: Core's import door `/plugin-import` tells you what earlier imports already made on this site (a page, a term, a file, by the old site's id), so a re-run makes nothing twice. Plugin-only; the owner sees it at install. Needs a Core that knows the `import` capability |
| `trash` | put what you delete into the site's one recycle bin: Core lists it with its own items, asks you to bring one back, and tells you when one is gone for good — see "The site's recycle bin" (Core from the release built on the SDK version that carries `trash.go`) |
| `site_audit.read` | read one snapshot of Core's own checks over the published pages (SEO, meta, speed, broken links, accessibility, AI readiness): `POST /api/rest/v1/site-audit/runs` starts a run (one at a time; a second start answers the running id), `GET /api/rest/v1/site-audit/runs/{id}` answers running or the snapshot — `api.StartSiteAudit(ctx)` and `api.SiteAuditRun(ctx, id)`. Read-only (Core from the release that grants it) |
| `render.pdf` | turn self-contained HTML (at most 5 MiB, images as `data:` URIs) into a PDF through Core's browser: `POST /api/rest/v1/render/pdf` — `api.RenderPDF(ctx, html)`. The tab fetches nothing but `data:`, JavaScript is off, it stops at 30 s and a page cap; with no browser configured Core refuses (the same release) |

That is the whole list. Every entry is dispatched by Core and has a surface in this SDK; there is nothing
to declare that does nothing. `admin.pages` and `payments` used to appear here and were removed in v0.3.0
— neither was ever implemented in Core, so a plugin could be granted them and receive nothing. Declaring
either one now fails validation.

**Payments are a Core contract, and every gateway is its own plugin** (Nilda's D-84, 2026-09-23). A gateway
declares `payment_gateway`; whatever takes the money declares `payment_session` and talks only to Core, which
owns every payment and sends it to the gateway the payer chose. Plugins never call each other. The two
capabilities arrive with plugin-sdk v0.10.0 and the Core release built on it — an older Core refuses a
manifest that declares either. To take one payment from one page with no plugin at all — an ebook, a
donation — the site owner drops a PayPal button widget in the page builder (Core's Stripe button was retired on
2026-10-10; a card payment goes through a gateway plugin). The names `payment`
and `payments` stay refused, so the retired meaning cannot come back by accident.

A write capability applies to **every** content type, not a declared subset. What keeps that honest is
attribution, not narrowing: a plugin acts as its own visible service account, so everything it creates or
edits is recorded as its work.

**An event you emit is named for you.** `events` lets a plugin emit, and Core checks the NAME: yours start
with your key — `shop` emits `shop.order_paid`, which `core.PluginKey + ".order_paid"` builds — or with a
namespace a capability you hold owns: `commerce.*` and `ecommerce.*` belong to the site's shop, the plugin
holding `commerce`, whoever wrote it (`ecommerce.*` is the spelling Nilda's own shop plugin shipped its
order events under). A name with no namespace — no dot, or nothing on one side of it (`.paid`, `shop.`) — is refused with `InvalidArgument`; any
other name that is not yours with `PermissionDenied`, and Core's own names (`content.*`, `form.*`,
`comment.*`, …) are refused to every plugin, even one keyed `content`. The reason is the subscriber: a
plugin listening for an order event has nothing but the name to tell it who sent it, so a name anyone
could use would let one plugin announce an order nobody paid. `nildatest` refuses the same names — all but
Core's own, which it cannot know — so a wrong one fails your tests first.

**An event is kept until it is delivered.** `Emit` returns once Core has stored the event for every
subscriber, before any has run. Core delivers it to each one separately and, when one cannot take it — it is
restarting, it timed out, its `HandleEvent` returned an error — tries again for about three days, then tells
the site's admins, whose assistant can send it again once the plugin works. So **return an error from
`HandleEvent` only to mean "not now"**, and return nil for an event you have handled or choose to ignore.
Every attempt carries the same id (`nilda.EventOf(ctx).ID`): an id you have seen is a repeat to drop.

**Events are not ordered.** A retried event can arrive after one emitted later, so two events emitted a
moment apart can reach a subscriber the other way round. Carry what a subscriber needs to decide in the event
itself — a status, a version — rather than relying on which arrived last.

### 4.1 Putting something on a public page

Two capabilities let a plugin reach a page a visitor loads. Both have typed interfaces — implement one and
you never see a hook name or a byte slice.

**`widget` — page-builder widgets.** Implement `nilda.WidgetProvider`:

```go
func (s *Shop) Widgets() []nilda.WidgetDef {
	return []nilda.WidgetDef{{
		Type:  "product-grid", // Core namespaces it as "<your key>.product-grid"
		Label: "Product grid",
		Fields: []nilda.WidgetField{
			{Key: "count", Label: "How many", Type: nilda.FieldNumber, Required: true},
		},
	}}
}

func (s *Shop) RenderWidget(ctx context.Context, req nilda.WidgetRenderRequest) (string, error) {
	return "<ul>…</ul>", nil
}
```

`RenderWidget`'s output is **sanitized** by Core with its component policy: `<script>`, `<iframe>`, `on*`
handlers, `javascript:` URLs and the `style` attribute are removed; `class` and `data-*` are **kept**, so the
theme can style your markup and your script can find it. Anything that runs belongs in a script served from
your own route, not in this string.
Note what `WidgetRenderRequest` does *not* carry — no user, no session. Rendered pages are cached, so a
widget that varied by viewer would serve one visitor's output to the next.

**Calling the site's shop from your widget (v0.74.0).** `req.Shop` is the active shop plugin's `nilda.CommerceEndpoints`
as Core kept them (same-origin paths under the shop's own route), or nil when the site has no shop. A widget of any
plugin — a lookbook, a bundle builder — reads `req.Shop.AddToCart`, `req.Shop.Cart` and `req.Shop.LookQuote` from it,
puts the ones it needs on its markup as `data-*` attributes (HTML-escaped), and its script calls them from the visitor's
browser. `req.Shop.Basket` (v0.75.0) is the basket as data — `{"lines": [{"sku", "qty"}]}` — which a script asks after
its adds to see what is in (an add can be refused, a tab closed half-way) and to know whether the basket holds only the
look, the one case where a look quote's saving is the checkout's (`nilda.BasketAnswer.HoldsOnly` is that rule). Never hard-code another plugin's path (`/shop/...`): it is that plugin's private choice, and another shop serves
another one. An empty path is a door that shop does not serve: draw nothing that needs it. Needs the Core release that
sends it; an older Core sends none, which reads as no shop.

**`render.assets` — your own script on every page.** Implement `nilda.AssetProvider`:

```go
func (s *Shop) FooterScripts(ctx context.Context, req nilda.RenderAssetsRequest) []nilda.ScriptAsset {
	if req.PageKind == "notfound" {
		return nil
	}
	return []nilda.ScriptAsset{{Src: "/shop/cart.js", Defer: true}}
}
```

A **path**, never markup — Core builds the `<script>` tag itself. `Src` must be root-relative,
same-origin, and under your own declared route prefix, so this capability needs `route` as well — Core
refuses a manifest that declares `render.assets` without it, because a plugin that serves no paths owns
none. An absolute URL or someone else's prefix is dropped — the page renders without it, and Core's log
names the path it rejected.

**Being a link destination (`link.targets`).** A button, a menu item, a call to action or the site's
assistant can lead into what you offer, and the person building the page picks it from a list instead of
typing a URL. Implement `nilda.LinkTargetProvider`:

```go
func (b *Booking) LinkTargets(ctx context.Context, req nilda.LinkTargetsRequest) ([]nilda.LinkTarget, error) {
	min, max := 1.0, 50.0
	return []nilda.LinkTarget{{
		Key:   "book",        // stable within your plugin
		Label: "Book",        // what the picker shows
		Group: "Booking",     // an optional heading in the picker
		Path:  "/booking/go", // under your own route prefix
		Params: []nilda.LinkParam{
			{Key: "setup", Label: "What to book", Type: nilda.LinkParamSelect,
				Choices: []nilda.LinkChoice{{Value: "dinner", Label: "Dinner"}}},
			{Key: "party", Label: "Guests", Type: nilda.LinkParamNumber, Min: &min, Max: &max},
		},
	}}, nil
}
```

The picker writes your `Path` plus the chosen params as a query string — `/booking/go?setup=dinner&party=4` —
and that is all that is ever stored: a plain path on the site. A link to a plugin that is later removed 404s
like a link to any deleted page, and nothing has to be rewritten.

`req.Locale` is the language of the person picking the link; translate your labels through your own
plugin.json translations when you can. What Core keeps: **at most 20 targets a plugin, 4 params and 100
choices in one target**, a key (and a param key) matching `^[a-z][a-z0-9_]{1,30}$`, and a path at or under
your route prefix holding no `?`, `#`, `//` or `..` and only the characters `[A-Za-z0-9/_.~-]`, a non-empty
label, no two targets (or two params of one target) with the same key, a number whose `Min` is not above its
`Max`, and a select with at least one choice whose values are only `[A-Za-z0-9_.-]`, at most 64 long (an empty
value is allowed) — anything past a bound is dropped and logged on Core's side, and never offered to a person. `nilda.LinkTarget.Validate(prefix)` applies the same rules, so you can
hear them in your own log at Init: `t.Validate(core.RoutePrefix)`.

The hook is subscribed for you, like the widgets: implementing `LinkTargetProvider` subscribes
`nilda.LinkTargetsHook` (`"link.targets"`, which needs `route` — the paths are your own) and `Serve` answers
it. An author who handles `link.targets` by hand lists the hook themselves and routes it with
`nilda.DispatchLinkTargets`.

Core delivers only a hook a plugin subscribed to, for these as for every other. You do not list them in
`InitResult`, because `Serve` does it for you: implementing `AssetProvider` subscribes `render.assets`, and
implementing `WidgetProvider` subscribes `widget.describe` and `widget.render`. A plugin that handles the
widget hooks by hand in `HandleHook`, without implementing `WidgetProvider`, has to list them itself.

Core's limits, published as `nilda.MaxWidgetsPerPlugin` (20), `nilda.MaxWidgetHTMLBytes` (64 KiB) and
`nilda.MaxAssetsPerPlugin` (5). Past a count, the excess is dropped and logged on Core's side.

What one `widget.describe` answer — your `Widgets()` list — may carry is bounded too: 1 MiB for the whole answer, and in one widget
at most 200 fields — counted at every level, a repeater's sub-fields included — with at most 200 choices and
50 rows in any one field. A widget past a bound is not offered at all (logged on Core's side, like the rest),
and an answer past 1 MiB offers none.

A render over `MaxWidgetHTMLBytes` is treated like an error from `RenderWidget`: nothing on a visitor's page,
and on the editor's canvas a box saying the widget could not be shown, so an author is not sent to fill in
settings that were never the problem.

**Limits on a widget's values, its own render cap, and `widget.check` (v0.73.0).** All three are optional; a
widget that declares none of them is the widget it was, byte for byte.

- A field may declare how its value is held, with Core's own validation names: `MaxLength` (characters, `max_length`) and `Pattern`
  (a Go RE2 regexp, `pattern`, matched **unanchored** — write `^…$` to hold the whole value) on `FieldText`,
  `FieldTextarea` and `FieldEmail`; `MinItems` and `MaxItems` (`min_items`, `max_items`) on a repeater's rows,
  a gallery, a multiselect and a checkbox. Zero is unset. Each is non-negative, `MinItems` is not above a set
  `MaxItems`, `MaxLength` is at most `nilda.MaxWidgetFieldLengthCeiling` (100,000), the counts at most
  `nilda.MaxWidgetFieldItemsCeiling` (1,000), and a pattern compiles and is at most
  `nilda.MaxWidgetFieldPatternLen` (500 bytes); a limit on any other type is refused, because Core would store it
  and never apply it.
- **A pattern costs its program times its text (v0.75.0), and Core holds it to that.** Go's regexp is linear in
  the text *times* the compiled program, so a short pattern can still be slow: `(?:\w|\s|\d){1000}z` is 19 bytes
  and about a thousand instructions. A field with a `Pattern` needs a `MaxLength`; the pattern's program (as
  `regexp/syntax` compiles it, Perl flags, simplified) is at most `nilda.MaxWidgetFieldPatternInsts` (2,000)
  instructions; and instructions × `MaxLength` is at most `nilda.MaxWidgetFieldPatternWork` (1,000,000). These are
  Core's own numbers: a widget past them is one Core drops from the describe answer, so the SDK refuses it at Init
  with the field, the count and the `max_length` that would fit.
- A widget may set its own render cap, `WidgetDef.MaxHTMLBytes` (`max_html_bytes`): 0 is `MaxWidgetHTMLBytes`,
  the most is `nilda.MaxWidgetHTMLBytesCeiling` (256 KiB). A Core older than the one that reads it holds every
  widget to 64 KiB.
- Core reads them (from core #608): an older Core ignores them and holds every widget to 64 KiB, so keep checking
  a value in `RenderWidget` if your plugin must run on one.
- `WidgetDef.Validate()` checks those declarations (and nothing else). `Serve` refuses Init for a plugin whose
  widgets fail it, naming the widget and the field; `nildatest.Widgets(t, provider)` fails your test earlier.

```go
fields := []nilda.WidgetField{
	{Key: "title", Label: "Title", Type: nilda.FieldText, MaxLength: 80, Pattern: `^\S`},
	{Key: "rows", Label: "Rows", Type: nilda.FieldRepeater, MinItems: 1, MaxItems: 12, Fields: rowFields},
}
```

A widget provider that can look at its placed widgets' settings implements `nilda.WidgetChecker`; `Serve`
subscribes `nilda.HookWidgetCheck` (`"widget.check"`, under `widget`) for it and answers. Core sends a
`nilda.WidgetCheckRequest` (`type`, `config`, `locale`) and shows the answer's `nilda.WidgetWarning`s — `path`
(a key, a row as `rows[2].title`, empty for the whole widget), `code` (`^[a-z][a-z0-9_]{0,63}$`) and `message` —
where it checks a page: `widget_set`, `layout_check`, `publish_check`. A warning never stops a save or a publish.
At most `nilda.MaxWidgetCheckWarnings` (50) warnings, a message of 1 to `nilda.MaxWidgetCheckMessageLen` (300)
characters, a path of at most `nilda.MaxWidgetCheckPathLen` (200); `nilda.ValidateWidgetWarnings` holds an answer
to them, and an answer past them reaches Core as a failed check, not as warnings. **A message and a path are plain
text, never markup**: no control character (a newline, a tab, an escape) and no bidi embedding, override or isolate
(U+202A–U+202E, U+2066–U+2069) — the SDK refuses them. Core must escape both wherever it shows them and run
`nilda.ValidateWidgetWarnings` on the answer again itself: the plugin is the untrusted side of this seam.
`nildatest.CheckWidget(t, checker, req)` asks the way Core does and fails on an error or a refused answer.

```go
func (s *Shop) CheckWidget(ctx context.Context, req nilda.WidgetCheckRequest) ([]nilda.WidgetWarning, error) {
	if rows, _ := req.Config["rows"].([]any); len(rows) == 0 {
		return []nilda.WidgetWarning{{Path: "rows", Code: "empty", Message: "Add at least one row."}}, nil
	}
	return nil, nil
}
```

---

## 5. Manifest

```json
{
  "key": "shop",
  "name": "Shop",
  "version": "1.0.0",
  "sdk_version": "0.3.0",
  "nilda_compat": ">=0.1.0",
  "capabilities": ["content.write", "media.write", "datastore", "route", "hooks"],
  "route_prefix": "/shop",
  "network": ["api.stripe.com", "*.twilio.com"]
}
```

No `os` or `arch` in a Go plugin's manifest — see §5.1 for why.

**There is no `signature` field.** It used to live here, over the binary alone — which meant the signature
did not cover the manifest, and the manifest is the thing a site owner approves. A package could have
`content.write` and `network: ["evil.example"]` added in transit and still verify. The signature now lives
in a separate file BESIDE the package, over the package's own bytes — and the manifest is inside those
bytes, so it is covered. See §5.1.

An unknown field is REFUSED by `nilda plugin check`: `"capabilties"` is a typo you want to hear about at
your keyboard, not a plugin that installs with no capabilities and fails at runtime for reasons nobody
traces back to a spelling. An INSTALL tolerates one, so a package built for a newer Nilda still installs on
an older one with what that version understands — and the owner is told which fields were ignored, by path
at any depth (`tables[].columns[].collation`), beside the install's success.

`version` is semver without leading zeros: `1.09.0` is refused, because it would compare equal to `1.9.0`
and an update to either could be turned away as not newer. An update must be strictly newer than what is
installed.

### 5.1 The package

`nilda plugin build` writes one archive per platform, `dist/<key>_<os>_<arch>.nplug`, holding exactly two
entries — Core's installer refuses any other:

```
plugin.json     your manifest, byte for byte as you wrote it
bin/plugin      the executable
```

When you build with `--sign-key`, the publisher signature is written BESIDE the archive as
`dist/<key>_<os>_<arch>.nplug.sig`, over the archive file's own bytes. Editing the manifest, swapping the
binary or renaming an entry changes those bytes, so all of them break it — and neither side needs a digest
scheme the other must reproduce. A `signature` entry INSIDE the archive is refused at install: a signature
cannot cover the file that contains it.

```sh
nilda plugin build . --sign-key ./signing.key     # a file holding the base64 Ed25519 private key
```

`--sign-key` names a FILE holding the key, base64, rather than taking the key as a flag value, because a
private key passed on the command line lands in your shell history and in the process list. The
alternative is `NILDA_SIGN_KEY`, which holds the base64 key ITSELF, not a path to it (the file wins when
both are set). Without either, `build` writes unsigned packages and says so. Unsigned packages are fine
locally AND for the marketplace: `publish` uploads only the `.nplug`, and Central signs what its reviewer
approves — over the listing, the version and the bytes — so an install trusts the marketplace's signature,
not yours. Your signature matters to a site that installs your file by UPLOAD under a signed-uploads policy.

**Leave `os` and `arch` out of a Go plugin's manifest.** Core reads the platform out of the binary's own
build information and refuses, at install, a binary built for another platform than the server's, with a
message naming both — instead of letting it fail later as an exec error about a bad executable format. A
DECLARED platform is checked against the binary as well, and a mismatch is refused as a package that
describes something other than what would run. `nilda plugin build` copies one manifest into every
platform's package, so a manifest declaring `"os": "linux", "arch": "amd64"` makes the darwin and arm64
packages uninstallable. The two fields matter only for a binary with no Go build information — a plugin in
another language (ANY_LANGUAGE.md); a Go binary built with `-ldflags='-s -w'` keeps it, since stripping removes
symbols and debug data, not the build information: a site in sideload mode then falls back to what
the manifest declares, and the marketplace refuses the package, because it cannot tell what it would be
distributing.

`network` is the list of external hosts the plugin may reach — at most 32. The owner reads it at install
beside the capabilities — and on the plugin's row afterwards — and Core routes outbound traffic through a
proxy that enforces it and writes every attempt to the server's log. A wildcard covers one level (`*.twilio.com`
matches `api.twilio.com`, not `a.b.twilio.com`); a bare `*` is refused, and so is a wildcard over a public
suffix — `*.com`, `*.co.uk`, `*.github.io` — because those reach every site anybody registers there. Core's
own API is always reachable and never declared.

**Any client that honours `HTTPS_PROXY` is identified**: the proxy address Core hands your process carries
your plugin's key, so a bare `http.Client{}`, a wrapped transport or a plugin in another language is known
to the proxy by it. The SDK's client is the one already set up for it:

```go
client := nilda.HTTPClient(30 * time.Second)  // carries the plugin's identity
res, err := client.Get("https://api.stripe.com/v1/charges")
```

**Connections are bounded.** A plugin holds at most 64 connections through the proxy at once — the next one
is refused with a 503 rather than queued — and a tunnel nothing crosses, in either direction, for 10 minutes
is closed. A pooled client stays far inside both; a plugin that opens a connection per request and never
closes it does not.

**Forms your widget replaces (`form_replacements`).** A booking-request form in the site's template — a
visitor fills in a date, a party size, a name, and the site mails it — can become your widget when your
plugin arrives, with no page edit. Declare which forms, by slug, and which of YOUR widgets replaces them
(`nilda.FormReplacement`):

```json
"form_replacements": [
  { "form_slugs": ["ask-for-a-table", "ask-for-an-appointment"], "widget": "booking",
    "config": { "heading": "", "intro": "" } }
]
```

At most 4 entries, at most 8 slugs each, a slug matching `^[a-z0-9][a-z0-9-]{1,58}$`, and `widget` is one of
your own widget types — the declaration needs the `widget` capability. Core acts on it each time your plugin
is switched on, and when a whole-site template is applied while it runs (for the pages that apply made): it
copies each matching page, swaps the form for your widget, and offers the result as a release named after your
plugin for the owner to review and publish. The live page, its working version and its live tree are untouched
until they do; on a plan without releases nothing is created, and the owner is told to add the widget by hand.
The offer is made to a person who may publish; a plugin that was already on asks nothing. The hosted build,
where Core writes a new site's pages itself, does not read your declaration: it places only Nilda's own
booking widget.

### Core's bounds on a manifest (`MaxManifest…`, v0.50.0)

Core refuses a WHOLE manifest at install for any one bound crossed — a 2,001-character ability description takes
every page, table and ability down with it — and `nilda plugin check` refuses it on your machine. The SDK exports
each bound Core states as a number, so your own test can hold your plugin.json to them and hear about a crossed one
at your keyboard rather than at an install:

```go
func TestTheAbilitiesFitCoresBounds(t *testing.T) {
	var m struct {
		Abilities []struct{ Name, Label, Description string } `json:"abilities"`
	}
	raw, _ := os.ReadFile("plugin.json")
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	words := 0
	for _, a := range m.Abilities {
		words += len(a.Label) + len(a.Description)
		if n := utf8.RuneCountInString(a.Description); n > nilda.MaxManifestAbilityDescriptionLen {
			t.Errorf("%s: a description of %d characters", a.Name, n)
		}
	}
	if words > nilda.MaxManifestAbilityDefinitionBytes {
		t.Errorf("the abilities' labels and descriptions are %d bytes, Core takes at most %d", words,
			nilda.MaxManifestAbilityDefinitionBytes)
	}
}
```

They are numbers, not a validator: which field each bound applies to, and every rule that is not a size, is Core's
validation, and `nilda plugin check` is the one that runs it. Each constant is Core's own number AND Core's unit,
held to Core's source by `TestTheManifestBoundsAreCores`. **Count in the unit the table says**: a count is entries of
a list or a map; characters are Unicode characters, so a Persian or Arabic text has as many as an English one of the
same letters (`utf8.RuneCountInString`, never `len`); bytes are UTF-8 bytes (`len`), where a Persian or Arabic letter
takes two. A key or a name whose shape Core holds to a pattern (a page's key, a content type's, a limit's name, a
locale code) is not here — the pattern is the rule, and `nilda plugin check` says it.

| Constant | Bound | What it bounds |
|---|---|---|
| `MaxManifestAdminPages` | 60 | admin_pages |
| `MaxManifestPageFields` | 48 | a settings page's fields |
| `MaxManifestReportParams` | 20 | a report or calendar page's fields (its filters) |
| `MaxManifestListColumns` | 20 | a list page's columns, and its search columns, each |
| `MaxManifestRowActions` | 8 | a list page's row actions |
| `MaxManifestListFilters` | 4 | a list page's filters |
| `MaxManifestFilterChoices` | 20 | a choice filter's values |
| `MaxManifestFilterChoiceLen` | 120 characters | one of a choice filter's values |
| `MaxManifestConditionValues` | 20 | a row action's shown_when, its in and its not_in each |
| `MaxManifestSettingChoices` | 100 | a field's choices, on a settings page and in a form |
| `MaxManifestSettingDefaultBytes` | 4 KiB | a setting's default, written as JSON |
| `MaxManifestLabelLen` | 120 characters | the plugin's name and every label, placeholder, unit, choice, group, icon, title and keyword it declares |
| `MaxManifestHelpLen` | 500 characters | every help text |
| `MaxManifestFormFields` | 80 | a form's fields, a repeater's own counted |
| `MaxManifestFormSections` | 12 | a form's sections |
| `MaxManifestRepeaterFields` | 16 | one repeater's own fields |
| `MaxManifestDescriptionLen` | 300 characters | the plugin's description, a mail's and an emitted field's |
| `MaxManifestConfirmLen` | 300 characters | a row action's confirm, the question before it acts |
| `MaxManifestMetrics` | 8 | a report page's metrics |
| `MaxManifestBadges` | 40 | a column's badges, its labels and its types, each |
| `MaxManifestRowSubtitle` | 2 | the columns a page's mobile.row.subtitle names |
| `MaxManifestHeadline` | 3 | mobile.headline |
| `MaxManifestMobileLabelLen` | 40 characters | mobile.label |
| `MaxManifestPickActions` | 4 | a page's mobile.pick actions |
| `MaxManifestPickActionLabelLen` | 24 characters | a mobile.pick action's label |
| `MaxManifestPickTools` | 12 | the tools a mobile.pick names |
| `MaxManifestPickSentenceLen` | 120 characters | the sentence a mobile.pick chip writes in the chat box |
| `MaxManifestPickEffectLen` | 160 characters | a mobile.pick action's effect, what visitors will see change |
| `MaxManifestTranslationLocales` | 12 | the languages translations declares |
| `MaxManifestTranslationStrings` | 3,000 | one language's strings |
| `MaxManifestTranslationLen` | 500 characters | one string, its source and its translation each |
| `MaxManifestTranslationLocaleBytes` | 768 KiB | one language's sources and translations together |
| `MaxManifestTranslationBytes` | 3 MiB | every source and translation of every language together |
| `MaxManifestEditorCommands` | 24 | editor_commands |
| `MaxManifestCommandKeywords` | 16 | one editor command's keywords |
| `MaxManifestEditorCommandContentBytes` | 32 KiB | one editor command's content |
| `MaxManifestFieldTypes` | 12 | the field types fields declares |
| `MaxManifestAuthProviders` | 4 | auth_providers |
| `MaxManifestWebhookPaths` | 8 | webhook_paths |
| `MaxManifestWebhookPathLen` | 128 bytes | one of webhook_paths |
| `MaxManifestFormReplacements` | 4 | form_replacements |
| `MaxManifestFormSlugs` | 8 | one form replacement's form_slugs |
| `MaxManifestSearchNameLen` | 40 characters | search.name, the engine's name |
| `MaxManifestAbilityDefinitionBytes` | 1 MiB | every ability's label, description and input schema together — not a count: a plugin offers as many abilities as it has (Core's D4, v0.65.0). The install refuses the labels and descriptions over it; a running plugin whose schemas take it over is reported, not cut. `nildatest.ManifestAbilities` holds all three to it |
| `MaxManifestAbilityDescriptionLen` | 2,000 characters | an ability's description |
| `MaxManifestVisitorTools` | 16 | visitor_tools |
| `MaxManifestVisitorToolDescriptionLen` | 1,000 characters | a visitor tool's description |
| `MaxManifestVisitorToolPaths` | 8 | a visitor tool's paths |
| `MaxManifestVisitorToolPathLen` | 200 bytes | one of a visitor tool's paths |
| `MaxManifestSiteFiles` | 8 | site_files |
| `MaxManifestTables` | 152 | tables |
| `MaxManifestTableColumns` | 64 | one table's columns |
| `MaxManifestTableNameLen` | 48 bytes | a table's name and a column's (the name is lowercase ASCII) |
| `MaxManifestIndexesPerTable` | 16 | one table's indexes, counting its unique columns and the index a list page's order_by adds |
| `MaxManifestIndexColumns` | 32 | one index's columns |
| `MaxManifestEmailTemplates` | 128 | email_templates |
| `MaxManifestEmailVariables` | 64 | one template's variables |
| `MaxManifestEmailSampleBytes` | 16 KiB | one variable's sample, written as JSON |
| `MaxManifestEmailLocales` | 64 | the languages one template's defaults are written in |
| `MaxManifestEmailSubjectLen` | 200 characters | a default's subject |
| `MaxManifestEmailBodyBytes` | 32 KiB | a default's text, and its HTML, each |
| `MaxManifestEmits` | 128 | emits |
| `MaxManifestEmitFields` | 64 | one event's fields |
| `MaxManifestEmitTypeLen` | 96 bytes | an event's type (the type is lowercase ASCII) |
| `MaxManifestNotifications` | 16 | notifications |
| `MaxManifestNoticeTitleLen` | 120 characters | a notice's title, before its {field}s are filled |
| `MaxManifestNoticeBodyLen` | 200 characters | a notice's body, before its {field}s are filled |
| `MaxManifestProcessing` | 32 | processing |
| `MaxManifestProcessingTextLen` | 400 characters | a processing entry's what, recipient and retention, each |
| `MaxManifestNetworkHosts` | 32 | network |
| `MaxManifestFormActionOrigins` | 8 | form_action |
| `MaxManifestContracts` | 32 | provides, requires and uses, each |
| `MaxManifestRecommends` | 8 | recommends |
| `MaxManifestRecommendationWhyLen` | 200 characters | a recommendation's why |
| `MaxManifestPlanLimits` | 16 | limits |
| `MaxManifestPlanLimitLabelLen` | 80 characters | a limit's label |
| `MaxManifestContentTypes` | 8 | content_types |
| `MaxManifestContentTypeFields` | 48 | a content type's fields, and a field's sub-fields |
| `MaxManifestContentTypeGroups` | 16 | a content type's groups |
| `MaxManifestTaxonomies` | 8 | taxonomies |
| `MaxManifestTaxonomyKeyLen` | 60 bytes | a taxonomy's key (the key is lowercase ASCII) |
| `MaxManifestTaxonomyAppliesTo` | 32 | the content types one taxonomy applies_to |
| `MaxManifestTemplates` | 8 | templates, one per content type |
| `MaxManifestTemplateBytes` | 64 KiB | one template's tree, as JSON |
| `MaxManifestLegalNoticeLen` | 12,000 characters | legal_notice |
| `MaxManifestAccountNameLen` | 80 characters | account.name |
| `MaxManifestAccountHostLen` | 253 bytes | account.host (a host name is ASCII) |
| `MaxManifestBytes` | 8 MiB | plugin.json itself, in the package |

### What you do with personal data (`processing`)

A site's privacy notice must say what is done with a visitor's data, who receives it and how long it is kept (GDPR
Art. 13). Core knows its own and names a payment gateway's processor and a carrier plugin's carrier; for anything else
your plugin does, say it in `plugin.json` (Core from the release after SDK v0.23.0):

```json
"processing": [
  { "what": "a shopper's email address and the sentence they agreed to, to email them once when an item is back",
    "recipient": "this site only", "retention": "30 days after the email was sent or the request stopped" }
]
```

`what` and `recipient` are required — `recipient` is "this site only" or the outside party by name — and `retention`
says how long or by what rule; at most 16 entries, a sentence each. The owner reads them at install and on the plugin's
row, and while the plugin is active every entry is a row of the site's privacy record (`legal_requirements`,
`legal_notice`), in your words. Core cannot check them: write what the code does.

### Telling the site's owner (`notifications`)

Your events reach other plugins (`events`); the owner hears of them only if you say which. Declare them in plugin.json,
and Core turns each one you emit into a notice: the panel's bell, the Nilda app's Activity, and a push for the kinds an
owner acts on at once. Core writes the words from your declaration — never from your process — in the reader's language:

```json
"notifications": [
  {"event": "ecommerce.order_placed", "kind": "order", "title": "New order {ref} · {total}",
   "page": "orders", "row": "order_id"}
],
"translations": {"de": {"New order {ref} · {total}": "Neue Bestellung {ref} · {total}"}}
```

- `event` is a name you may emit (your key's namespace, or a capability's); `events` is required.
- `kind` is `order`, `booking` or `payment` (a push unless the owner turns it off), or `message`, `comment`, `stock`,
  `subscriber`, `other` (no push until the owner turns it on). It is also the app's filter.
- `title` (120 characters) and `body` (200) are English with `{field}` taken from the event's data — a string, number
  or yes/no; translate them in `translations`, keyed by this English text, like every label.
- `page` is one of your list pages, `row` the event field holding the row's id there, and `action` one of that page's
  row actions, offered as the one tap in Activity.

Who hears: the people who may act on your plugin (its admin section's permission and `plugin.manage`). A notice keeps
only the values its words name, without control or direction characters, and the lock screen says only the kind and
your plugin's name ("New order — From Shop"): a customer's name or address never reaches it. At most 30 notices a
minute; past that your event still reaches its subscribers.

### "/" commands in the content editor (`editor_commands`)

A plugin can add entries to the content editor's "/" menu. Like tables, they are DECLARED — there is no
code to ship into the editor, and no capability to ask for:

```json
"editor_commands": [{
  "key": "product_card", "label": "Product card", "group": "Shop", "keywords": ["product", "buy"],
  "content": {"nodes": [{"type": "paragraph"}]}
}]
```

`content` is what the command inserts: serialized editor nodes, the shape the editor's own clipboard uses.
`group`, `icon` and `keywords` are optional; the key is namespaced with your plugin's key, so two plugins
can both declare `callout`. Core refuses at install more than 24 commands, a `key` that is not a lowercase
identifier or is declared twice, an empty `label` or one longer than 120 characters (a `group`, an `icon`
and each keyword too), more than 16 keywords, and a `content` that is
not a JSON object with a `nodes` list (`null`, a number or a bare list is valid JSON and inserts nothing) — it does
not check the nodes themselves, so try a command on a test site before you ship it. Only an active plugin's commands are in the menu: disable the plugin and they go with it.

### Recurring work (`schedule`)

Return schedules from `Init` and Core calls back through `HandleHook`:

```go
func (s *Shop) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	if hook == nilda.ScheduleHook("reminders") {
		return payload, s.sendReminders(ctx)
	}
	return payload, nil
}
```

Your process is resident, so you *could* run your own ticker — but a Core-owned schedule is visible to the
site owner, survives a restart, does not double-fire when the plugin is relaunched, and is torn down by an
uninstall. A timer inside your process is none of those things.

A schedule that hangs fails its call and counts toward the same failure budget as a slow content hook.

### Telling the AI agent what you can do (`abilities`)

A hook is the site calling you. An **ability** is the reverse: you telling the site's AI agent that an
action exists, so that when the owner types "add these fifty products" the model has something to call.

Without one, the only actions in the world are the ones Core itself ships. Your plugin can know perfectly
well how to register a product; the agent cannot see that the action exists.

```go
func (s *Shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	return nilda.InitResult{
		Abilities: []nilda.Ability{{
			Name:        "create_product",
			Label:       "Create a product",
			Description: "Add a product to the shop. Use when the owner asks to list something for sale.",
			Class:       nilda.ClassWrite,
			InputSchema: nilda.ObjectSchema(map[string]any{
				"title": map[string]any{"type": "string", "description": "The product name."},
				"price": map[string]any{"type": "number"},
			}, "title", "price"),
			Run: s.createProduct,
		}},
	}, nil
}
```

Core turns that into an agent tool named `shop.create_product` — namespaced under your plugin key, so two
plugins can both offer `create_product` without colliding.

**Write the description for the model, not for a colleague.** It is the only thing the agent reads when
deciding whether yours is the right tool for what the owner asked. "Adds a product" is a tool that never
gets called; the version above says *when* to use it.

**Describe, never sell.** The marketplace review refuses a description that ranks your plugin, steers the
assistant toward it ("always use this", "instead of other plugins"), upsells ("upgrade to Pro"), or carries a
link. The assistant chooses tools for the owner, not for you.

**Declare them in `plugin.json` too — the SDK writes the list.** The review reads your package and never runs it,
so each ability's `name`, `label`, `description` and `class` is also written in the manifest's `abilities`, and a
Core built on v0.11.0 offers the assistant only an ability declared there exactly as `Init` returns it. One that is
missing or whose words differ is not offered, and the plugin's start line names it. Do not type the list:

```go
func TestPluginJSONDeclaresTheAbilities(t *testing.T) {
	nildatest.ManifestAbilities(t, "plugin.json", (&Shop{}).abilities())
}
```

Run it once with `NILDA_WRITE_MANIFEST=1 go test -run PluginJSON .` and it writes the list into `plugin.json`,
leaving the rest of the file as it was; from then on it fails whenever `Init` and the manifest disagree.

**Say what you changed, row by row (`nilda.AbilityChange`).** An ability that changes something may answer, beside
its own result, a field `changes` — each row a `Label`, the `Before` and the `After`, plain text — and Core shows the
rows under the assistant's answer in the Nilda app and the panel: "Price €12.00 → €13.00". The model still reads your
whole answer. At most ten rows, a row with no label is dropped, `Before` empty for something new:

```go
return struct {
	Product string                `json:"product"`
	Changes []nilda.AbilityChange `json:"changes"`
}{id, []nilda.AbilityChange{{Label: "Price", Before: "€12.00", After: "€13.00"}}}, nil
```

**An ability that changes the site asks the person first.** `write` and every class above it take Core's own two
steps: the first call answers with a preview — your plugin's name, the ability's label and the arguments — and runs
nothing; the person's yes runs exactly the arguments they saw. Your plugin is called once, after the yes, and never
sees the confirmation token. `read`, `analyze` and `additive` run on the first call.

**Money and data leaving the site always ask (`AlwaysAsk`, v0.40.0).** A connector the owner granted a risk level
runs every ability at or below it without asking again — that is what the grant means. For the few actions no grant
should answer — a refund, store credit, a gift card, marking an order paid, an export, a webhook to an outside
address — set `AlwaysAsk: true` (and `"always_ask": true` in plugin.json; `nildatest.ManifestAbilities` writes it):
Core asks the person before every call, whatever the class and whatever a connector was granted. In the panel's chat
and the app the person answers Core's card; over MCP the client asks them (elicitation); a connection that can do
neither is refused. Keep it for these: an ability that asks every time for nothing teaches people to tap yes unread.

**The same act on an admin screen asks too (v0.41.0).** The assistant can press a list page's buttons, save its forms
and change its settings (Core's generic admin tools), so a Refund button is a second door to what `refund_order`
does. Mark such a button `RowAction.AlwaysAsk`, such a form `PageForm.AlwaysAsk` and such a setting
`SettingField.AlwaysAsk` (`"always_ask": true` in plugin.json): Core asks the person before the assistant presses or
saves it, whatever a connector was granted; a person's own press in the panel is not asked twice. And
`CallOf(ctx).ViaAssistant` says when the assistant asked for a hook call, so your own limits (a daily refund count,
say) hold on the screen's door as they do on the ability's.

**A row button asks unless it says it need not (`RowAction.Effect`).** Since Core's U5 (2026-12-02) every button the
assistant presses asks the person first, whatever a connected app was granted, unless the button declares
`Effect: EffectNone` (`"effect": "none"` in plugin.json) — a look-up, a resend of the owner's own copy. Core cannot
tell a Refund from a Resend, so a button that declares nothing asks; so does every other effect, `EffectOutward`,
`EffectPublish` and `EffectSpend` included, and `EffectDeletePermanent` is a person's own act. Declare `none` only
where nobody would want to be asked. The SDK writes `always_ask` beside every effect but `none` when a `RowAction`
marshals (v0.99.0), as it does for a setting: Core reads a button's effect from 0.9.14 on and `always_ask` since
before that. In a `plugin.json` written by hand, write both. A button never declares `EffectCredential`, `EffectSignIn` or
`EffectSecretOnCard`: each names a value a person types, and a button carries none, so declare it on the settings or
form field instead. Nor does it declare `EffectPanelCard` or `EffectPanelSecretCard`, Core's own cards for its admin
panel (v0.94.0), `none` beside `AlwaysAsk`, or an effect Core does not know. Core refuses these
on a list or report page. The SDK refuses them on every page, since a button elsewhere is never pressed:
`RowAction.Validate` says so (v0.85.0), a `RowAction` that breaks it does not marshal, and `Init` refuses one among
`InitResult.AdminPages`, naming its page.
A button that changes something says how a press is taken back with `RowAction.Undo` (v0.85.0) — see "Take
back a press, a run or a save too" below.

**Say what it does: `Effect` (v0.65.0).** `AlwaysAsk` says *that* the person is asked; an effect says *why*, in the
one vocabulary Core's own tools use, and Core holds each effect to one rule at every door — the panel's chat, a
connected AI app, a build, an automation. Set `Ability.Effect` (`"effect"` in plugin.json; `nildatest.ManifestAbilities`
writes it) and `SettingField.Effect` to one of `nilda.Effects()`:

| Effect | What it is | Asked before every call |
|---|---|---|
| `EffectMoney` | a refund, a capture, a void, a payout | yes |
| `EffectCredential` | an API key, a secret, a password — a person's to change, never a tool's | yes |
| `EffectSignIn` | a setting that decides who can sign in (identity provider issuer, client id, preset, scopes/groups claim) — a person's to change, never a tool's, but the field is not secret: its value stays visible | yes |
| `EffectRedirect` | where money, mail, data or sign-ins go: a payout account, a webhook, a mail relay | yes |
| `EffectDeletePermanent` | gone for good, no recycle bin brings it back — a person's to do, on your screen, never a tool's: the assistant and connected apps never delete for good | yes |
| `EffectRole` | hands somebody powers: a role, an invite, who may sign in | yes |
| `EffectOutboundMail` | mail to customers or visitors | yes |
| `EffectBulk` | many items in one call | yes |
| `EffectCatalogue` | what buyers see or can buy on the live store — a product, a variant, its stock, its options, its words — moving no money (v0.92.0; the owner's 2026-12-18 rule, after Shopify's Sidekick — a Core before it refuses the plugin at install). Only the assistant's and a connected app's call is asked, in words that name no money: a person's own save on your screen is not, and a build or an automation the person approved runs it | yes, the assistant's call |
| `EffectPolicy` | what the business holds its customers to: the terms they accept, a privacy notice, whether it takes bookings or orders online at all (v0.78.0; a Core before it refuses the plugin at install) | yes |
| `EffectUninstall` | takes a plugin's code off the site, or puts it back from the recycle bin (v0.85.0; Core's 2026-12-07 rule — a Core before it refuses the plugin at install, as it does any effect it does not know) | yes |
| `EffectUnrecoverable` | takes what no recycle bin or undo brings back; the assistant prepares it and only a person's tap on a card applies it, never a connection's own answer and never a build (v0.85.0; Core's 2026-12-08 rule — a Core before it refuses the plugin at install) | yes, on a card |
| `EffectEndpoint` | an address the server itself connects to and hands its own credentials; applied only by a person's tap on a card (v0.85.0; Core's security review of 2026-12-08 — a Core before it refuses the plugin at install) | yes, on a card |
| `EffectSecretOnCard` | Core's reading of a call that leaves a secret for the person to type on the card (Core's D1 as amended 2026-12-10) — **never declared**: `Serve` refuses it on an ability, and a field with it does not marshal (v0.85.0) | yes, on a card |
| `EffectPanelCard`, `EffectPanelSecretCard` | Core's own acts confirmed only by a person's tap on a card in the site's admin panel, such as its licence, its updates or an account's password (Core's D-120 A) — **never declared**: Core refuses them at install, `Serve` refuses them on an ability or a button, and a field or a button with one does not marshal (v0.94.0). Declare the effect of what the call does | yes, on a card |
| `EffectSpend` | spends the owner's AI credit or a paid provider (a build asks before running it) | no |
| `EffectOutward` | fetches from or sends to an address outside the site (a build asks before running it) | no |
| `EffectPublish` | makes something visible to the public (the class's own preview is the question) | no |
| `EffectNone` | none of these: the class's own gate is the whole answer | no |

`Effect.AlwaysAsks()` answers the last column, held to Core's rule table, and `Effect.AssistantOnly()` says when that
question is the assistant's alone (`EffectCatalogue`): declare it on a form field and the assistant's save asks while the
person's own save on the screen does not; a money field beside it keeps asking both. Declare `EffectMoney` only where a
buyer pays more or less — Core's question for it says money moves. "On a card" is Core's `OnCard` rule: an
inverse of such a change (`Undo`) must be applied on a card too. The SDK writes `always_ask` beside the
effect — at Init and in plugin.json — whenever the effect asks, so a Core that reads only `always_ask` (one before
Core's unit A0b) still asks; you need not set `AlwaysAsk` as well. The effect is Core's authority, so `AlwaysAsk`
beside an effect that does not ask (`none`, `publish`, `spend`, `outward`) is a contradiction Core refuses — and so
does the SDK, at Init and when a `SettingField` marshals. An effect Core does not know is asked every call there (it
fails closed), so `Serve` refuses one at Init and a `SettingField` with one does not marshal. Empty is undeclared: the class gates the call as before. `nilda plugin
check` accepts `"effect"` from a Core that reads it (Core's A0b); an older one names it as an unknown field.

**Say how to take it back: `Undo` (v0.66.0, EXPERIMENTAL until Core reads it — Core's B4b).** Core keeps every change
the site's assistant or a connected AI app made on its AI changes ledger ("What did the AI do?"), and a person takes one
back — or a whole command — in one press. A Core tool says how; a plugin's ability has said nothing, so its line reads
"no recorded way back; undo it in the plugin". Two halves fix that:

- **The declaration**, at `Init` and in plugin.json (`"undo"`; `nildatest.ManifestAbilities` writes it):
  `Undo: nilda.UndoBy("delete_product")` names the ability of your plugin that takes the change back — this one, for a
  change that is its own inverse. Write the struct to add a check,
  `nilda.AbilityUndo{By: "set_price", Check: "price_version"}`: a `read` ability Core calls with `{"kind", "id"}` before the inverse runs, whose answer's
  `"version"` must still be the one the change left — so an Undo never overwrites a later edit. Its `InputSchema` is
  exactly that object (both strings, both required), and the version is a JSON string compared for equality. Or
  `Undo: nilda.NoUndo(nilda.UndoReasonSent, "send_correction")`: there is none, why, and — `""` for none — the ability
  that makes up for it. Or `nilda.AbilityUndo{Bin: true}` (v0.85.0): the call moved a record to the site's bin with
  `core.Trash`, and Core takes it back by restoring that entry; the result names it by `Target` alone (see the bin,
  below).
- **The way back from one call**, in that call's result: a field `undo` holding a `nilda.WayBack` — the inverse's
  `Args`, the `Target` the call changed (`nilda.UndoTarget{Kind, ID}`, required: the ledger's object, by which Core
  finds the later changes an Undo would overwrite) and, with a check, the `Version` it left. A result with no `undo`
  changed nothing that needs one.

```go
abilities := []nilda.Ability{
	{Name: "create_product", Class: nilda.ClassWrite, Undo: nilda.UndoBy("delete_product"), Run: s.createProduct},
	{Name: "delete_product", Class: nilda.ClassDestructive, Run: s.deleteProduct},
}

// in createProduct, once the product exists:
return struct {
	ID   string         `json:"id"`
	Undo *nilda.WayBack `json:"undo,omitempty"`
}{id, &nilda.WayBack{Args: map[string]any{"id": id}, Target: nilda.UndoTarget{Kind: "product", ID: id}}}, nil
```

The arguments ride in the result, not in a function the declaration carries, because only the call knows them: a
creation's inverse needs the id it created, a price change's needs the price it replaced — which `Run` read in order to
change it, and which neither the input nor any later look can recover. `Run` holds all three, and Core, which writes the
ledger line, cannot call a Go function.

`Init` refuses a way back Core could not take, naming the ability: an inverse, check or compensation this plugin does
not declare; one whose effect is a person's own act (`EffectCredential`, `EffectSignIn`); one an Undo's door does not reach — an Undo
is pressed in the panel and by a connected app, so the inverse names no `Callers`, or both `CallerKindAI` and
`CallerKindMCP`; an inverse of class `read` or `analyze`, which changes nothing; **an inverse that obliges less than
the change** — Core's rule for its effect may be stricter, never weaker: a person's act, asked every call, asked before
a build runs it, counted as charged (an ability with no `Effect` is outward to Core, so a build asks before running
it, and its inverse must ask too); a money change (`EffectMoney`) whose inverse is not money; a check that is not
`read`, or whose schema takes more or less than the target; `By` and `NoUndo` together, or a compensation beside `By`;
and any `Undo` on a `read` or `analyze` ability. A reason is a
`nilda.UndoReason`, one of `nilda.UndoReasons()` (`UndoReason.Known()` asks), which Core says in the reader's language:

| Reason | Why there is no way back |
|---|---|
| `UndoReasonSent` | something left the site — mail, a message, a webhook |
| `UndoReasonOutside` | made at a service outside the site that offers no way to take it back |
| `UndoReasonPermanent` | removed for good |
| `UndoReasonQueued` | handed to your background work, which runs apart from the command that asked |
| `UndoReasonInPlugin` | take it back in your plugin's screens (what Core says today) |

A call's `undo` is held too, before Core sees it: arguments that are not an object or that the inverse's `InputSchema`
refuses, a missing or half target, a version with no check to compare it, or a check with no version. Such a
way back is taken off the answer and logged — the change happened, so the call still succeeds, and Core records it as
having no way back rather than one that would fail when pressed. An ability with no declared inverse and no bin
(`AbilityUndo.Bin`, v0.85.0, whose way back is held the same way) is never touched:
an `undo` field of its own is its own. Absent `Undo` is every ability before v0.66.0; a Core before B4b ignores the
declaration, reads the result's `undo` as part of your answer, and `nilda plugin check` names `"undo"` as an unknown
field.

**What Core does with it (B4b, not landed).** The SDK's checks are the author's early warning, not Core's guarantee:
another language's plugin, or a plugin that skips `Serve`, sends what it likes. So Core re-validates all of it on its
side; takes the inverse's tool from the declaration's `by` (the manifest and Init), never from a result; namespaces
the target's kind per plugin (`<plugin key>.<kind>`), so one plugin's `product` is never another's; shows the person
the stored arguments before an inverse that asks every time (a money one) runs; bounds the arguments it stores, as it
bounds every ledger entry's; and keeps the result's `undo` out of what the model reads.

**Take back a press, a run or a save too: row actions, bulk actions and forms (v0.85.0).** The assistant does more
with your plugin than call its abilities: it presses your list pages' row buttons (`plugin_row_action`), starts their
bulk actions (`plugin_bulk_action`) and saves their forms (`plugin_form_save`). Each of those lands on the same AI
changes ledger, and each declares its way back in the same vocabulary, in the same two halves:

- **The declaration**, in plugin.json — Core reads it there — and at `Init`, in `nilda.InitResult.AdminPages`, which
  `Serve` reads (nothing of it goes to Core over the wire): `RowAction.Undo` and `BulkAction.Undo` are a
  `nilda.AbilityUndo`; `PageForm.Undo` is a `nilda.FormUndo`. `nildatest.ManifestAdminUndo` holds the two equal and,
  with `NILDA_WRITE_MANIFEST=1`, writes each `"undo"` into plugin.json in place, touching nothing else:

```go
func TestPluginJSONDeclaresTheWaysBack(t *testing.T) {
	nildatest.ManifestAdminUndo(t, "plugin.json", (&Shop{}).adminPages())
}
```

- **The way back from one call**, in that call's answer: `AdminActionResult.Undo`, `AdminBulkActionResult.Undo` and
  `AdminFormResult.Undo`, each a `*nilda.WayBack` — `nil` when the call changed nothing that needs one.

`Init` holds an action's declaration to the rules an ability's is held to, with the press, the run or the save as the
change: the inverse, the check and the compensation are abilities of **this** plugin (`InitResult.Abilities`), none a
person's own act, each reached by both doors an Undo is pressed at; the inverse changes something and obliges at least
what the action's own `Effect` does — **an action with no `Effect` counts as outward** (a build asks before running it),
and a money button's inverse is money; the check is a `read` taking exactly `{"kind", "id"}`; `By` and `NoUndo` exclude
each other, a compensation rides only with `NoUndo` and a check only with `By`; a reason is one of
`nilda.UndoReasons()`. And what only an action has: a button whose `Effect` is `EffectNone` changes nothing and declares
no way back, and `EffectDeletePermanent` — like any person's own act — stays a person's: no way back is declared, and
the assistant still cannot press it.

A call's way back is held as an ability's is, and to Core's bounds: `Args` a JSON object of at most
`nilda.MaxWayBackArgsBytes` (Core's `MaxDetailBytes`, 16 KiB) that the inverse's `InputSchema` accepts; `Target.Kind`
at most `nilda.MaxUndoKindBytes` (64), `Target.ID` at most `nilda.MaxUndoIDBytes` (256), `Version` at most
`nilda.MaxUndoVersionBytes` (256), none with a control character (an ability's way back too, from v0.85.0). `Serve` takes
off — and logs — a way back whose declaration does not call for one (it says nothing, or `NoUndo`, or the page was not in
`InitResult.AdminPages`), one that breaks the declaration, one on a form's load, and one on a save that saved nothing
(`Errors` or `Conflict`). The press, run or save still succeeds; Core records it with no way back.

*A row action undone by an ability, with a check.* "Discount 20%" is taken back by setting the old price again — the
price only the press knew — and only while the product is still as the press left it:

```json
{ "key": "discount", "label": "Discount 20%", "effect": "outward",
  "undo": { "by": "set_price", "check": "price_version" } }
```

```go
func (s *Shop) onAction(ctx context.Context, a nilda.AdminAction) (nilda.AdminActionResult, error) {
	old, version, err := s.discount(ctx, a.ID, 20)
	if err != nil {
		return nilda.AdminActionResult{}, err
	}
	return nilda.AdminActionResult{Message: "Discounted", Undo: &nilda.WayBack{
		Args:    map[string]any{"id": a.ID, "price_minor": old},
		Target:  nilda.UndoTarget{Kind: "product", ID: a.ID},
		Version: version, // what price_version answers until somebody changes the product again
	}}, nil
}
```

*A bulk action undone by its run id.* Core keeps the way back of the **latest** batch that answers one, so each batch's
`Args` must take back every batch of the run so far — name the run, never the batch's ids:

```json
{ "key": "reprice", "label": "Change prices", "confirm": "Change the price of these products?",
  "undo": { "by": "restore_prices" } }
```

```go
func (s *Shop) onBulk(ctx context.Context, b nilda.AdminBulkAction) (nilda.AdminBulkActionResult, error) {
	run := b.Run
	if run == "" {
		run = s.newPriceRun(ctx) // the run's record keeps every price it replaced, batch after batch
	}
	if err := s.reprice(ctx, run, b.IDs, b.Values); err != nil {
		return nilda.AdminBulkActionResult{}, err
	}
	return nilda.AdminBulkActionResult{Run: run, Undo: &nilda.WayBack{
		Args:   map[string]any{"run": run}, // restore_prices puts back every row the run changed so far
		Target: nilda.UndoTarget{Kind: "price_run", ID: run},
	}}, nil
}
```

*A form re-saved.* An edit is taken back by saving the row's previous values again, through your own
`admin.form.save`, with the version the row had before — so a later edit is a `Conflict` your save already answers.
Core keeps the values and the version itself: the save answers no `Undo`. A new row is taken back by the ability that
removes it (to the bin), and the save that created it names it:

```json
"form": { "create": true, "edit": true, "fields": [ { "key": "name", "label": "Name", "type": "text" } ],
  "undo": { "resave": true, "create": { "by": "delete_product" } } }
```

```go
return nilda.AdminFormResult{ID: id, Values: saved, Version: version, Undo: &nilda.WayBack{
	Args:   map[string]any{"id": id},
	Target: nilda.UndoTarget{Kind: "product", ID: id},
}}, nil // for a new row only: an edit of a resave form answers no Undo
```

`Resave` is refused on a form with a file, gallery or secret field (`FormFile`, `FormGallery`, `Secret` — a repeater's
too): a save cannot simply write those again. It is refused on a form with a card you fill per row
(`FormSection.Extra`) as well: `Init` cannot see that card's fields, and one may be a file. Declare `By` there instead (`"undo": {"by": "restore_product"}`, the
edit's keys flattened beside `resave` and `create`). An edit's way back needs `Edit`, a new row's `Create`.

*The bin.* A "Delete" button that moved the row to the site's recycle bin with `core.Trash` declares `Bin` (`AbilityUndo.Bin`; an ability may too), and Core takes it back by restoring that bin entry — your `TrashRestoreHook` runs,
with its own checks. The answer names the entry by `Target` alone, the `TrashItem`'s kind and id: no `Args`, no
`Version`. Core finds the entry by your plugin's key, that kind and that id, and never takes an entry's id from a plugin:

```json
{ "key": "delete", "label": "Delete", "effect": "outward", "undo": { "bin": true } }
```

```go
if err := core.Trash(ctx, nilda.TrashItem{Kind: "discount", ID: a.ID, Name: code}); err != nil {
	s.unmarkDeleted(ctx, a.ID)
	return nilda.AdminActionResult{}, err
}
return nilda.AdminActionResult{Message: "Moved to the bin",
	Undo: &nilda.WayBack{Target: nilda.UndoTarget{Kind: "discount", ID: a.ID}}}, nil
```

`Bin` excludes `By`, `NoUndo`, `Check` and `Compensation`. A bulk action cannot declare it (a run bins many rows, a way
back names one: restore the run with `By`), nor can a form.

*No way back, and what makes up for it.* "Send the invoice" cannot be called back; say so, and name the ability that
sends a correction — Core offers it where the Undo would be:

```json
{ "key": "send_invoice", "label": "Send invoice", "effect": "outbound_mail",
  "undo": { "no_undo": "sent", "compensation": "send_correction" } }
```

```go
nilda.RowAction{Key: "send_invoice", Label: "Send invoice", Effect: nilda.EffectOutboundMail,
	Undo: nilda.NoUndo(nilda.UndoReasonSent, "send_correction")}
```

The answer carries no `Undo`; one it carried would be taken off.

**What declares nothing is warned about, never refused.** `nilda.UndoWarnings(abilities, pages)` names every change the
assistant can make that declares no way back — an ability that changes something, a row action whose effect is not
`none`, a bulk action, a form that edits or creates rows — leaving out a person's own acts and what declares `NoUndo`.
`Serve` logs them in one line at Init, and `nildatest.ManifestAdminUndo` writes them to the test log; Core's ledger says
"undo it in the plugin" of each, as it always has. An older Core ignores every `"undo"` here, and `nilda plugin check`
names it as an unknown field.

**A door no model may open (`Callers`, `CallerKind`, v0.53.0).** Some actions take what no model may hold — an
import of the owner's guest list from another tool, which Core's importer hands over and the assistant never sees.
Declare such an ability `Callers: []string{nilda.CallerKindImporter}` (`"callers": ["importer"]` in plugin.json;
`nildatest.ManifestAbilities` writes it): an ability whose `Callers` names neither `nilda.CallerKindAI` nor
`nilda.CallerKindMCP` is in no tool list a model reads, and Core refuses a call to it from a kind it does not name.
Empty `Callers` is every ability before: the assistant's and connected AI apps'. Then check the kind in `Run` as well,
because an older Core does not know the field — `nilda.CallerKind(ctx)` answers which door Core took the call through
(`ai`, `mcp`, `importer`, `owner_ui`, `site_build`) and `false` when Core did not say, so a door fails closed on
`false`:

```go
kind, ok := nilda.CallerKind(ctx)
if !ok || kind != nilda.CallerKindImporter {
	return nil, errors.New("this action takes calls from Core's importer only")
}
```

Core sets the kind on the hook call's wire message from its own code — never from your arguments, which are what a
model wrote; do not read a kind from them.

**Core's site build is a kind of its own (`site_build`, v0.84.1).** The build that makes a new site's starting content
calls a plugin's abilities — the shop's draft products, its sample products, its pages — and before v0.84.1 it called
as `ai`, so a plugin could not tell it from the assistant, and anything it let the build do the assistant could do too.
Now Core sends `nilda.CallerKindSiteBuild` for the build and never for an agent door. The build's words are a model's,
so `ViaAssistant` is true on its calls and its arguments are held to your schema: hold it to the assistant's limits,
and let it do what the assistant may not only when the kind is `site_build` — an older Core sends the build as `ai`,
and such a call gets the assistant's answer. Init refuses a kind Core does not send (`"importr"`) or one named twice.

**A call of its own, or a step (`RunKind`, v0.94.0).** The caller kind names the door, not whether anybody was asked: a
step of a build or of an automation rule comes through the same door as the assistant's own call. Core says which it is
in `CallOf(ctx).RunKind`, read with `nilda.RunKind(ctx)`:

| `nilda.RunKind(ctx)` | What it says |
|---|---|
| `RunKindCall` (`call`) | the call stands on its own: a person's own press or save, or the assistant's or a connected app's call put through Core's gate now. For an ability whose effect always asks (`Effect.AlwaysAsks`), Core asked about this call and was answered yes (over `mcp` the connected app puts the question to the person, and Core takes its answer); an ordinary change may have run on the connected app's level, with no question |
| `RunKindBuild` (`build`) | a step of a build, or Core's own code calling for a new site (its site build, its setup checklist). Nobody was asked at this call |
| `RunKindAutomation` (`automation`) | a step of an automation rule, fired by an event. Nobody was asked at this call |
| not told (`ok` is false) | an older Core, one of Core's own hooks, a service-desk call, a visitor's call, Core's importer, a batch of a bulk run the assistant carries on after the call that was asked, or a save of its change across picked rows. Read it as "not asked" |

`build` and `automation` do not say a person approved the run: a connected app's level can answer for an ordinary plan
or rule. Do not write "approved by" from them. Like the caller kind, the run kind is set by Core's own code and never
read from the arguments, and it changes nothing Core does. It is there for a plugin whose own rule depends on the
difference, or that writes in its history whether a person was asked.

**Declare the truest `Class`, not the most convenient one.** The class is what Core's guardrails run on:
each connector has a risk ceiling the owner sets, and an ability above it is refused before your plugin is
ever reached. A lower class does not make your action safer — it makes it reachable by connectors the
owner meant to keep on a short leash. A class Core does not recognise is treated as the *most* restricted
one, so a typo costs an owner one permission click rather than an unguarded action.

| Class | For |
|---|---|
| `read` | returns information, changes nothing |
| `analyze` | audits the owner's own site — grades it, lists its problems; changes nothing |
| `additive` | produces a draft or suggestion; nothing goes live |
| `write` | edits live data |
| `publish` | makes something public, or takes it down |
| `structural` | changes the shape of the data model |
| `destructive` | deletes, or acts in bulk |
| `access` | roles, permissions, credentials |
| `infra` | maintenance, caches, backups, the install itself |

**On a hosted site without the AI-execution plan, the site's assistant runs only `read` abilities.** Every class
above `read` — `analyze` included, since an audit costs a model call — is what that plan sells the assistant doing, and
is refused there before your plugin is reached. A self-hosted install brings its own AI key and client, so there every
class runs (Core's D-96). So `read` versus `analyze` decides whether your ability runs on a hosted site without the plan:
declare `read` only when that is the truth. A person's own press of Undo is not the assistant: it runs the inverse you
declared for a change, there too.

**Who may run it is Core's decision, not yours.** The class says how risky the action is; it does not say
which *person* may ask for it. Core runs an ability only for someone who holds `plugin.manage`, or
`plugin.<key>.configure` — the per-plugin permission your own admin section (`admin_page`) is gated on. An
Editor who holds `content.edit` and nothing of yours is refused, and the site's chat does not offer them the
action at all. You declare nothing for this: it is the same list your admin screens use, so a button your
screen refuses someone is an action the chat refuses them too. **Who that person was** is
`nilda.CallOf(ctx).ActorUserID` (v0.62.0): their Core user id — who asked the site's assistant, holds the connected
AI app's grant, pressed your row action or saved your form, ran Core's importer — set by Core from the session and
never from the arguments, so a model cannot write it. It is an id and nothing more: no name, no address. Keep it on
what the action changed ("refunded by"). It is empty on Core's own hooks, on a service-desk call, on a visitor's
call and from an older Core; beside it `CallOf` reads the request's id, a service-desk call's contract, asking
plugin and idempotency key, whether the assistant asked (`ViaAssistant`, v0.41.0) and which door Core took the call
through (`CallerKind`, v0.53.0), and whether the call stands on its own or is a step of a build or a rule (`RunKind`,
v0.94.0).

`InputSchema` is required and must be a JSON Schema **object** — an agent that cannot see the shape of
your input will call you with the wrong thing. `ObjectSchema` builds one so you do not hand-write JSON.

**It is also held.** `Serve` compiles each ability's and each visitor tool's `InputSchema` at `Init`, and a call
whose arguments do not match it — a wrong type, a value past a declared `maximum`, a missing required property — is
refused as your answer before `Run` or your `HandleHook` sees it: every visitor tool's call, and an ability's when a
model wrote the arguments (`CallerKind` `ai` or `mcp`; Core's importer and a person's own press build theirs in
Core's own code and are not held). The refusal says where and which rule, never the
value. A call with no arguments is checked as `{}`. A schema the SDK cannot compile (an external `$ref`) is logged at
`Init` and its calls pass unchecked, so a plugin that loaded before still loads.

Set `Run` and the SDK dispatches for you. Leave it nil and the call arrives at your `HandleHook` under
`nilda.AbilityHook("create_product")`; `ability:` is a reserved hook namespace either way.

`abilities` is its **own** capability, separate from `hooks`. Receiving a callback when content changes and
letting a model decide to run one of your actions with no human in the loop are different powers, and the
owner granting the second should be agreeing to exactly that. It appears on their consent screen as
"Offer its actions to an AI agent, which can then run them on your behalf".

**What the assistant cannot reach yet is Core's, not yours** (`nildatest.AssistantHoles`, v0.65.0). Every surface a
manifest declares reaches the site's assistant — in the panel's chat and over MCP — through a tool: your abilities
as themselves, your pages through their kind's tools, and so on. A surface Core does not reach yet is named with
the unit of Core's plan that closes it. **Today there is none**: the last two, an `account` block (whether the
owner's account at your service is connected) and `editor_commands` (the "/" commands), were closed by Core's C3
(core #437), so on a Core built since then `AssistantHoles` answers an empty list. `nilda plugin check` lists such
holes as Core's, never as yours; no install is refused for them and there is nothing to change in your plugin.
`nildatest.AssistantHoles(raw)` answers the same list from your plugin.json's bytes — each hole's surface
(`Where`, as `"manifest.account"`), the `Unit` that closes it and the `Gap` in the owner's words — so your own
documentation, or a test, can say them; a key that is null, `""`, `false` or `0` is unset, as Core reads it. It is
held to Core's own check of every first-party manifest, so when a unit lands the hole leaves the list.

### What a visitor's own AI agent may do (`visitor_tools`)

An ability acts for the site's OWNER. A visitor tool acts for whoever is looking at the page — an anonymous
stranger, or the assistant that stranger pointed at the site: "find me a linen shirt in M under €60 here".

```go
return nilda.InitResult{VisitorTools: []nilda.VisitorTool{{
	Name:        "search_products",
	Description: "Search this shop's products by words; each comes with its price, sizes and page.",
	Effect:      nilda.VisitorRead,
	InputSchema: nilda.ObjectSchema(map[string]any{"query": map[string]any{"type": "string"}}, "query"),
	Paths:       []string{"/shop"},
	Run:         s.searchForAVisitor, // func(ctx context.Context, call nilda.VisitorCall) (any, error)
}}}, nil
```

Core publishes each one beside its own public tools — in the page through WebMCP (`navigator.modelContext`),
and on the site's public MCP endpoint for an agent with no browser — as `<plugin-key>.<name>`, under the same
owner switch for the whole surface and the same per-address rate limit. `Paths` are the prefixes it is offered
on (`/shop` covers `/shop/product/mug`); empty is every page.

**Two effects, and no third.** `Effect` is a `nilda.VisitorEffect`: `nilda.VisitorRead` answers from what the public pages show; `nilda.VisitorSubmit`
hands the site what a form on the page would. There is no write, publish or delete for an anonymous caller,
because a visitor has none. Core cannot see inside `Run`, so keeping that ceiling is yours, and the way to keep
it is reuse: call the code your public route calls, behind the same checks, and return what that page would
show.

`Run` gets a `nilda.VisitorCall` — the arguments, the page path, and `VisitorKey`, Core's daily hash of the caller's
address (limit by it; the raw `IP` is still sent for a limiter that has not moved to the key) — and
no identity, on purpose: the tool acts for nobody, and one that answered a signed-in caller differently would
grow a private surface on a public endpoint. The address is for your anti-abuse checks, never to vary the
answer. Leave `Run` nil and the call reaches `HandleHook` under `nilda.VisitorToolHook(name)`, the
`VisitorCall` JSON as its payload.

When the tool says no ("that size is sold out"), return `nilda.RefuseVisitor(code, message)`: the message is what
the agent reads, and the code — a short lowercase word such as `out_of_stock` — reaches it beside the words, through
Core, so it can act without parsing English (from v0.84.0; an older Core passes the words alone). It is a
`nilda.VisitorRefusal{Code, Message}`, and an error type of your own can stand for one by answering `errors.As` with it;
`nilda.VisitorRefusalCode(err)` reads the code back, as Core does and a test can. Any other error is the site failing,
and a stranger is told only that it could not answer just now.

Requires the `visitor_tools` capability, and each tool declared in `plugin.json`'s `"visitor_tools"` (name,
description, effect, paths) exactly as Init returns it — Core offers only those. Do not type the list:
`nildatest.ManifestVisitorTools(t, "plugin.json", tools)` holds it and writes it with
`NILDA_WRITE_MANIFEST=1`. The owner's consent screen shows "Let visitors' own AI agents use its public
actions — search, look up, or send what its public forms send".

### Files at the site's root (`site_files`)

Some standards put a file at the origin's root, where no plugin prefix reaches: a protocol's discovery
document (`/.well-known/ucp`, `/.well-known/acp.json`) or an agents' guide (`/agents.md`). Declare the ones you
answer:

```json
"capabilities": ["route", "site_files"],
"site_files": ["/.well-known/ucp", "/agents.md"]
```

Core sends a GET or HEAD for exactly those paths to your resident server, at the same path — register them on
your own mux beside your prefix — and nothing else: another method is refused, and the request carries no
identity, as a `webhook_paths` call does not. A file is `/agents.md` or `/.well-known/<name>`; Core keeps the
names it answers itself or that guard the site (`mcp`, `oauth-*`, `openid-configuration`, `acme-challenge`,
`security.txt`, `change-password`, the app-link files, `http-message-signatures-directory`), and two plugins cannot hold one file — the second
install is refused and says which plugin has it. Requires `route`. The consent screen shows "Answer at these
addresses at the root of your site", with the list.

### Sending mail (`email`)

```go
err := core.SendEmail(ctx, buyer.Email, "Your order", body)
```

The recipient and the words are yours; the SENDER is Core's. That is deliberate — a plugin can address mail
but never forge who it is from — and it means you need no SMTP credentials of your own, and the owner
configures mail once for the site rather than again for every plugin.

When you know the recipient's language, say it: `core.SendLocalizedEmail(ctx, to, subject, body, "fa")` sends
the same mail marked with that language and its direction (`lang`, `dir`) — right to left for Persian or
Arabic, the way Core marks its own mail — where `SendEmail` sends it with no direction at all, which a mail
client shows left to right. An empty language is `SendEmail`.

**Receipts are not newsletters.** `SendEmail` and `SendLocalizedEmail` send MARKETING mail: it carries the site's
unsubscribe link and is withheld from anybody who used it. A message the recipient needs because of something
they did — an order confirmation, a payment receipt, a download link, a return — is
`core.SendTransactionalEmail(ctx, to, subject, text, html, lang)`: the urgent lane, no unsubscribe footer, and
delivered to a recipient who unsubscribed from marketing too (a buyer who left a newsletter still gets the receipt
for what they bought; only a hard bounce or a complaint stops it). `html` is an optional HTML part beside the text:
Core keeps paragraphs, headings, lists, links, images and emphasis and drops everything else, so you can show a
picture — an image the law asks you to show, a product photo — but never run anything. Never send a newsletter or a
reminder this way.

**A mail that was not sent is never `nil` (v0.39.0).** For a transactional mail, `nil` means Core handed it to the mail
provider; every refusal is an error, and two helpers tell the kinds apart. `nilda.MailAddressBlocked(err)` is an address
that bounced or complained: nothing will ever be sent there, so stop mailing it and tell the owner. `nilda.MailDeferred(err)`
is a mail Core did not send NOW — the site's email paused by the platform, its daily allowance spent, or your plugin over
its sending rate — with how long to wait (`retryAfter`, 0 when Core named no time). Never treat a deferred mail as delivered:
a gift card whose code was "mailed" but never was is switched on for a buyer who has no code. Ask again later, and say so
where the owner looks. A marketing mail (`SendEmail`, `SendLocalizedEmail`) is queued by Core: `nil` means Core has it and
will retry. In tests, set `host.EmailRefusal` to `nildatest.MailBlockedError()` or `nildatest.MailDeferredError(time.Hour)`
and the fake refuses exactly as Core does, recording nothing. Needs the Core release built on it; an older Core answers a
refusal as a plain error, and `MailDeferred` reads the per-plugin rate limit either way.

### Mail the owner can edit (`email_templates`, v0.43.0)

A mail your plugin assembles from strings is a mail the site's owner cannot read before a buyer does, cannot change,
cannot switch off and never sees in the site's look. Declare each mail you send in plugin.json instead, and Core keeps
it in the same store as its own mail — the Email screen and the assistant edit it — and sends it in the site's layout:

```json
"email_templates": [
  {
    "key": "order_confirmation",
    "recipient": "person",
    "lane": "transactional",
    "required": true,
    "title": "Order confirmation",
    "description": "Sent to the buyer when an order is placed.",
    "variables": [
      {"name": "order_number", "required": true, "sample": "1042"},
      {"name": "lines", "kind": "list"},
      {"name": "contract", "kind": "html", "required": true}
    ],
    "defaults": {
      "en": {"subject": "Order {{ order_number }}",
             "text": "Thank you for order {{ order_number }}.\n{% for line in lines %}{{ line.qty }} × {{ line.name }}\n{% endfor %}\n{{ contract }}",
             "html": "<p>Thank you for order {{ order_number }}.</p>{{ contract }}"},
      "de": {"subject": "Bestellung {{ order_number }}", "text": "Danke für Ihre Bestellung {{ order_number }}.\n{{ contract }}"}
    }
  }
]
```

Each entry is an `EmailTemplateDecl`; its `variables` are `EmailVariable`s and each language's words an
`EmailTemplateText`. Needs the `email` capability. Core stores the key as `<plugin key>.<key>`, so it is yours alone
— lowercase letters, digits and underscores, at most 48 characters, and never reused for another mail once
published (a key a newer version drops is deleted, or kept as retired when the owner had edited it, and a later
version naming it again is refused). Bounds: at most 128 templates, at most 64 variables a template, a subject at
most 200 characters, a text or HTML part at most 32 KB, and English (`en`) in every template — the language the
others fall back to.

- **`recipient`** is `person` (the default: the buyer, the member), `owner` (an alert to the site's owner) or `other`;
  the Email screen groups by it.
- **`lane`** is `transactional` (the default: a receipt, the urgent lane, no unsubscribe line) or `marketing` (the
  unsubscribe line, held back from anybody who unsubscribed). The lane is the template's, never the sender's.
- **`required`** keeps the owner from switching the mail off — a legal acknowledgement, a withdrawal confirmation.
  A marketing mail is never required.
- **The words are Core's Liquid**: `{{ order_number }}`, `{{ line.name }}`, `{% for line in lines %}…{% endfor %}`,
  `{% if note %}…{% endif %}`. Every value is escaped where it is printed. A default may read only the declared
  variables and must read every `required` one; an owner's edit that drops a required variable is refused in words.
- **`html` is optional.** Without it Core writes the text as paragraphs (a blank line starts one, a line break stays,
  an `https://` address becomes a link) inside the site's mail layout, with the subject as its headline — the right
  shape for an owner alert. A variable of kind `html` is passed as `{"html": "…", "text": "…"}`: the HTML part prints
  the `html` half, kept to Core's mail allow-list (paragraphs, headings, lists, tables, links, images), and the text
  part and the subject print the `text` half.
- **A button** is `<a class="nilda-button" href="{{ pay_link }}">Pay now</a>` in the HTML part: the layout draws it in
  the site's accent colour, full width on a phone, with its address written out under it.
- **An update** refreshes every language's default; the live words follow only while the owner has not edited them.
  Uninstalling keeps the templates while the plugin's data is kept, and purging the data removes them.

**Sending one.** `core.SendTemplatedEmail(ctx, nilda.TemplatedEmail{...})` names the template, the recipient and the
data; Core renders the owner's words in the site's layout and answers as `SendTransactionalEmail` does:

```go
err := core.SendTemplatedEmail(ctx, nilda.TemplatedEmail{
	Key: "order_confirmation", To: order.Email, Locale: order.Locale, Ref: "order:" + order.Number,
	IdempotencyKey: "order:" + order.Number + ":confirmation",
	Data: map[string]any{"order_number": order.Number, "contract": map[string]any{"html": terms, "text": termsText}},
})
switch {
case errors.Is(err, nilda.ErrTemplateOff): // not sent: switched off by the owner — not a failure
case nilda.MailAddressBlocked(err):        // the address takes no mail
case err != nil:                           // deferred or failed: keep it and try again
}
```

A `TemplatedEmail` reaches only your own templates. `Locale` is the reader's language when you know it (the buyer's);
leave it empty for a mail to the site's owner and Core uses the owner's own language on the site, then the site's mail
language, then English — and of the languages the template is written in, the closest (`de-AT` reads `de`). `Ref`
names what the mail is about in Core's email log, and the same `IdempotencyKey` within 24 hours sends once.
`ReplyTo` is used when the owner set none on the template. The owner's copies (BCC) are added by Core.

In tests, load your declarations into the fake and assert the real words:

```go
core, host := nildatest.New("shop", "email")
host.UseEmailTemplates(nildatest.ManifestEmailTemplates(t, "plugin.json"))
// … run the code that sends …
mail := host.Emails()[0] // Key, Ref, Locale, Data, and Subject/Body/HTML rendered from your default
```

`host.SwitchOffTemplate(key)` makes the fake answer `ErrTemplateOff` for one template, as Core does when the owner
switches it off. The fake reads the same Liquid subset; Core's engine stays the authority on a site.

### Events the site can listen for (`emits`, v0.43.0)

An event your plugin emits reaches the plugins that subscribe to it. Declare it in plugin.json's `emits` and it also
joins Core's own catalogue: the owner can start an automation on it and an outside system can subscribe a webhook to
it, signed and retried as Core's own events are.

```json
"emits": [
  {"type": "nilda_shop.order_paid", "title": "Order paid",
   "fields": [{"name": "order_number", "description": "the order's number"}, {"name": "total"}]}
]
```

Each entry is an `EventDecl` with its payload's `EventField`s. Needs the `events` capability; at most 128 events, each a
type your plugin may emit (your key's namespace, or a capability's such as `ecommerce.*`), once, with a title the owner
reads after your plugin's name ("Shop: Order paid"). The payload an automation or a webhook receives is your event's
fields plus `event_id` and `plugin`, which you cannot redefine. A disabled plugin's events leave the catalogue with it,
and an event you emit without declaring it stays between the plugins.

### Serving your own pages (`route`)

```go
func (s *Shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	addr, err := nilda.StartHTTP(s.router())  // your own http.Handler
	if err != nil {
		return nilda.InitResult{}, err
	}
	return nilda.InitResult{RouteAddr: addr}, nil
}
```

Core reverse-proxies `/shop/*` to it, so a storefront serves itself without a round trip through Core per
request. `route_prefix` is one root segment, and Core refuses one it answers on itself — `/api`, `/admin`,
`/feed`, `/themes`, `/privacy`, `/category` and the rest — and any language's code (`/fa`, `/en`, `/pt`),
because a site serves each language it is published in under its code; `nilda plugin check` names it. The
code is the WHOLE prefix, as the site matches it: `/my-account` or `/to-do` is yours, though `my` and `to`
are languages.

**Who is asking.** `nilda.CurrentUser(r)` reads the person behind a request your server received — a
`nilda.Viewer` with their Core user id and display name, and `ok == false` for an anonymous visitor, which is
most storefront traffic and not an error:

```go
func (s *Shop) orders(w http.ResponseWriter, r *http.Request) {
	viewer, ok := nilda.CurrentUser(r)
	if !ok {
		http.Error(w, "sign in to see your orders", http.StatusUnauthorized)
		return
	}
	// viewer.UserID is a Core user id — key your per-customer rows to it.
	s.writeOrders(w, viewer.UserID)
}
```

Core's proxy is the only way traffic reaches your server, and it strips every inbound `X-Nilda-*` header
before setting its own, so a visitor cannot claim to be somebody by sending one. What you get is an id and a
name — never a token or a session you could replay against Core. On a `webhook_paths` endpoint you get
nothing, always: a machine's call carries no one's identity, which is what makes exempting it from CSRF safe.

**Only the proxy gets in (`GuardRoute`).** Your server listens on loopback, and loopback is not private: any
process on the machine can dial it — another plugin included, since plugins run as the same operating-system
user — and send `X-Nilda-User` naming anybody without ever passing the proxy. So Core makes a secret for every
launch, sends it at `Init`, and puts it on every request it forwards (`nilda.RouteKeyHeader`). `nilda.StartHTTP`
wraps your handler in `nilda.GuardRoute`, which answers 403 to a request without that exact key — compared in
constant time — and removes the header before your handler runs. Serving with your own `http.Server`? Wrap its
handler yourself:

```go
srv := &http.Server{Handler: nilda.GuardRoute(mux), ReadHeaderTimeout: 10 * time.Second}
```

A Core that sends no key is an older one; every request then passes, as before.

**Bodies are bounded, and so is a response's time.** `StartHTTP` cuts a request body at
`nilda.DefaultMaxRequestBody` (32 MiB; a read past it fails with `*http.MaxBytesError`) and a response at
`nilda.DefaultHTTPWriteTimeout` (60 seconds). A route that takes larger uploads, or one that streams for longer,
says so with `nilda.StartHTTPWith`:

```go
addr, err := nilda.StartHTTPWith(s.router(), nilda.HTTPOptions{MaxBodyBytes: 200 << 20})
```

One handler that streams a long download — a paid file to a buyer on a slow line — lifts the deadline for its own
response only, with `http.NewResponseController(w).SetWriteDeadline(time.Time{})`, and reads the file with
`core.API().MediaFile(r.Context(), id)`, which has no total timeout of its own: the visitor leaving is what ends it, or
Core sending nothing for a minute (`nilda.ErrMediaStalled`). To let a cut download go on where it stopped, pass the
visitor's `Range` on with `OpenMediaFile` ("A media file", below).

### Where a visitor is, the tax tables and the seller (`VisitorCountry`, `Reference`)

**The visitor's country.** `nilda.VisitorCountry(r)` reads the country Core placed a request in from its internet
address — ISO 3166-1 alpha-2, the country and never the address, with any client-sent value stripped. It is one item of
the evidence EU VAT law accepts for where a buyer of a digital service is (Regulation 282/2011 Art. 24f(b)); keep it
with the sale.

**The visitor's language.** `nilda.VisitorLocale(r)` (from v0.43.0) is the language the visitor is reading — always
one of the site's languages: the page address's (`/fr/…`), else the first of the browser's preferences the site is
published in, else the site's default. Core strips a client-sent value. Write an order in it and pass it as
`TemplatedEmail.Locale`, so the buyer's mail arrives in the language they bought in.

**A key to limit by.** `nilda.VisitorKey(r)` (from v0.23.0) is an opaque key for the request's internet address — a
keyed hash Core makes of the whole IPv4 address or an IPv6 address's /64, changing every UTC day, never the address.
Limit a public write by it (a form that mails whoever it is given); it identifies nobody. "" from an older Core.

**Whether a price must include tax.** `nilda.ShowsPricesIncludingTax(r)` (from v0.50.0) is Core's answer to "must a
consumer price on this site be shown including tax" (EU Directive 98/6/EC), on the shop's own routes — the answer the
commerce hooks' queries carry as `CommerceQuery.ShowPricesIncludingTax`, so a page the shop draws itself (its cart, its
offer cards) reads a price the way its widgets do. Core decides it from the business's country and sends it only to
the plugin granted `commerce`, stripping a client-sent value. false from an older Core and where net prices are allowed.

**The EU's VAT rates.** `core.API().Reference().EUVATRates(ctx, day)` returns an `EUVATRateSet`: every member state's
rates applying on that day (Brussels time), each an `EUVATRate` in basis points, read by Nilda Central from the European
Commission's Taxes in Europe Database and kept by Core through an outage. `set.Standard("FR")` is a member state's
nationwide standard rate; `set.Reduced("AT", "FOODSTUFFS")` its reduced rates for a TEDB category. No capability is
needed — it is public reference data — but the Commission's database is not the legal reference (the Official Journal
is), so a shop shows the set's `Source` and `CheckedAt` where a rate decides a price.

**The tax table beyond the EU** (from v0.34.0). `core.API().Reference().TaxTable(ctx, day)` returns a `TaxTable`: the
reference rows Nilda Central keeps for the places beyond the EU that apply on that day (Brussels time) — VAT and GST
rates, the lines at which a seller based elsewhere must register, low-value import lines, and notes where a country taxes
sales another way (the United States: no federal VAT; state sales tax is the merchant's). Each `TaxReferenceRow` has a
stable `Key` (`"GB:rate:standard"`, `"CA-QC:rate:qst"`), a `Kind` (`TaxRowRate`, `TaxRowThreshold`, `TaxRowImportRegime`,
`TaxRowRegistration`, `TaxRowNotice`), the country and subdivision, a `Label`, the days it applies, and the official
`SourceURL` with the day it was read — Central refuses a row without them. Read a row's value with `row.Rate()` (a
`TaxRateValue`: the percent, the `Scheme` it is charged under, priority and compounding), `row.Threshold()`
(`TaxThresholdValue`), `row.ImportRegime()` (`TaxImportRegimeValue`), `row.Registration()` (`TaxRegistrationValue`) or
`row.Notice()` (`TaxNoticeValue`); each answers false for a row of another kind, and a kind your plugin does not know is
skipped. `Next` (a `TaxReferenceNext`) is a value announced for the next day; `table.Of("CA")` is one country's rows.
`Version` changes exactly when a row does. The rows are a starting point the merchant checks, not tax advice: copy them
where the owner sees and can change them, and charge a country's rates only where the owner says they are registered for
the row's `Scheme`. Needs the Core release built on it; an older Core answers 404.

**The ECB's euro reference rates** (from v0.39.0). `core.API().Reference().ExchangeRates(ctx, at)` returns an
`ExchangeRateSet`: the European Central Bank's rates in force at an instant — the newest set published at or before it,
so a weekend reads the working day before — each as units of the currency per 1 EUR, a decimal string (`Rates["USD"]`
is `"1.1253"`), with the `Day` and `PublishedAt` (16:00 Central European Time), and the `Source` and `FetchedAt` where Core
read it. `set.Rate("USD", "PLN")` is how many zloty one dollar buys through the euro, an exact `*big.Rat` — round once,
at the amount, never the rate; it is `false` when either currency has no rate, and 1 for a currency to itself. It is what
an invoice in a currency other than the seller's national one states its VAT in the seller's currency at (Directive
2006/112/EC Art. 91(2), 230), at the tax point's instant. No capability is needed. Core holds the answer by the hour and
keeps the last one through an outage; with no Central, or none held, the call is an error — say so on the invoice's
blockers rather than guess a rate. Needs the Core release built on it; an older Core answers 404.

**HMRC's monthly rates** (from v0.98.0). `core.API().Reference().HMRCRates(ctx, at)` returns an `HMRCRateSet`: the period
rates HMRC publishes for the month `at` falls in, in the UK's time, which a seller may use to state UK VAT in sterling on a
price in another currency (VAT Notice 700, 7.6) — each as units of the currency per 1 GBP, a decimal string, with the
`Month`, its `From` and `To`, and the `Source`, `SourceURL` and `FetchedAt` where Nilda Central read it. `set.Rate("EUR", "GBP")` is how many pounds
one euro is, an exact `*big.Rat`. A month whose rates are not held is `ErrHMRCRatesNotHeld` (an older Core too): no other
month's rates and no other source's stand in for them, so a plugin says what it cannot do. Ask with an instant of next
month to know in time; it is held about a week before it begins. Any other error is an outage. Show `Attribution` with a
link to `LicenceURL` wherever the rates are shown. In a test, `nildatest`'s `SetHMRCRates` sets one month at a time.

**The seller.** `core.API().Reference().Seller(ctx)` returns a `Seller`: who sells on the site — name, legal form,
register, VAT ID, contact and address — read from its imprint, the supplier an invoice must name (Directive 2006/112/EC
Art. 226(5)). Read it when the invoice is made and do not keep a copy, so an invoice and the published imprint never
disagree; a field the owner left empty is "", and a shop says what is missing rather than invoicing without it.

**The privacy policy** (v0.42.0). `core.API().Reference().PrivacyPolicy(ctx)` returns a `PrivacyPolicy`: `published`
and `path` — Core's own written policy at `/privacy`, or a published page at the slug `privacy` — or `published: false`
with no path when the site has neither. `nildatest.NewReference()` answers it and `Seller` with what a test sets
(`SetPrivacyPolicy`, `SetSeller`).

### Your own section of the admin (`admin_page`)

Declare it in `plugin.json`:

```json
{
  "capabilities": ["admin_page", "events"],
  "admin_pages": [{
    "key": "settings",
    "label": "Settings",
    "kind": "settings",
    "help": "Connect your Kavenegar account so the site can send SMS.",
    "fields": [
      { "key": "api_key",  "label": "API key",  "type": "text", "secret": true, "required": true,
        "help": "Find this under Account \u2192 API in your Kavenegar panel." },
      { "key": "sender",   "label": "Sender number", "type": "text" },
      { "key": "per_page", "label": "Messages per batch", "type": "number", "default": 50 }
    ]
  }]
}
```

The site owner gets a row in the sidebar named after your plugin, with `Settings` inside it. You read what
they typed:

```go
func (p *SMS) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	if !core.HasSetting("api_key") {
		core.Log().Info("no Kavenegar key configured yet; not sending anything")
		return nilda.InitResult{}, nil
	}
	p.client = kavenegar.New(core.Setting("api_key"), core.Setting("sender"))
	p.perBatch = int(core.SettingNumber("per_page"))
	// content.published is an EVENT (delivered with `events`), not a hook: named under Hooks it was never sent.
	return nilda.InitResult{Events: []string{"content.published"}}, nil
}
```

`Setting` reads text, `SettingNumber` a number, `SettingBool` a checkbox, and `HasSetting` whether a value
arrived that is not empty text. That is "the owner filled it in" for a text or `secret` field only: Core
sends every non-secret field of your settings pages at Init with a value of its type (a secret only once
the owner has typed one), so a number or checkbox field arrives as
your declared `default`, or as `0` / `false`, and `HasSetting` is true for it on a fresh install. A text
field with a `default` is likewise never empty. Ask `HasSetting` about the text and secret fields your
plugin cannot work without.

**`Setting` answers `""` for a checkbox and for a number**, whatever the owner chose: Core sends `true`, never the word
`"true"`, so `core.Setting("enabled") == "true"` is off for ever. From v0.98.0 the SDK logs a warning
when `Init` is done for each one read with `Setting` alone: it names the setting and the reader to use, never the value. Test it with the values Core really sends:
`nildatest.ManifestSettings` (v0.98.0) reads your `plugin.json`, adds the declared defaults, and fails the test for a key
no settings page declares or a value of the wrong type.

```go
func TestTheOwnerSwitchesItOn(t *testing.T) {
	core, _ := nildatest.New("my-gateway")
	nildatest.ManifestSettings(t, core, "plugin.json", map[string]any{"keep_methods": true})
	if !core.SettingBool("keep_methods") {
		t.Fatal("the switch is on, and the plugin reads it as off")
	}
}
```

Show your own rows with a `list` page:

```json
{
  "key": "orders",
  "label": "Orders",
  "kind": "list",
  "table": "orders",
  "columns": [
    { "key": "reference", "label": "Order" },
    { "key": "total",     "label": "Total",  "type": "number" },
    { "key": "status",    "label": "Status" },
    { "key": "created_at","label": "Placed", "type": "datetime" }
  ],
  "order_by": "created_at",
  "order": "desc",
  "search": ["reference", "status"],
  "actions": [{ "key": "refund", "label": "Refund", "confirm": "The money goes back to the customer." }]
}
```

`table` must be one of YOUR declared tables — Core created it and owns it, so a list page can only ever show
storage the owner already approved at install.

`detail` (v0.35.0) is a second value for rows whose first column can repeat. Where this page's rows are picked or
named elsewhere — a form's reference field, a list column with `reference` — Core shows `name · detail`, so two classes
both titled "Yoga flow" read as "Yoga flow · yoga-flow" and "Yoga flow · yoga-flow-2". It is the key of a text column of
`table` other than the first of `columns`; it need not be one of the displayed columns, and a row with no value there
shows its name alone. Only a `list` page may set it.

**It is read-only, and that is deliberate.** If Core let an administrator edit that row, it would set
`status = 'refunded'` with no refund happening, no email going out and no stock coming back — your logic
bypassed by your own admin screen. So Core shows the row and you change it. Pressing an action calls your
`admin.action` hook — and Core calls only a hook your Init SUBSCRIBED to. No interface implies this one,
so list it yourself; its grant is `admin_page`, not `hooks`. Leave it out and every button on the page
answers "plugin is not subscribed to hook admin.action":

```go
func (p *Shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	p.core = core
	return nilda.InitResult{Hooks: []string{nilda.AdminActionHook}}, nil
}

func (p *Shop) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	if out, handled, err := nilda.DispatchAdminAction(ctx, hook, payload, p.onAction); handled {
		return out, err
	}
	// … your own hooks
	return nil, nil
}

func (p *Shop) onAction(ctx context.Context, a nilda.AdminAction) (nilda.AdminActionResult, error) {
	switch a.Action {
	case "refund":
		if err := p.refund(ctx, a.ID); err != nil { // your logic: the gateway, the email, the stock
			return nilda.AdminActionResult{}, err // the owner is told this, so write it for them
		}
		// A FIXED sentence, translated in plugin.json's `translations` like your labels. "Refunded €12"
		// built per press matches no translation and reaches every owner in English; the row already says
		// which order it was.
		return nilda.AdminActionResult{Message: "Refunded"}, nil
	}
	// A refusal is a fixed sentence too: the owner reads it through the same translations.
	return nilda.AdminActionResult{}, errors.New("This action is not available")
}
```

An error from `onAction` is your answer, not a failure — even one that wraps a Core call's error, like
`p.refund`'s above: `Serve` sends every error a handler returns as the plugin's answer, and only running out
of time, crashing or panicking counts toward switching the plugin off.

**`Message` is the field the admin shows, and it is the only one.** An action that returns
`{"result":"refunded"}` runs perfectly and the person who pressed the button is told "Done" — which is why
the reply is a typed struct now rather than a map you fill in from memory. A button that gives no sign it
did anything is worse than no button. The admin looks `Message` up in your `translations`, as it does your
page labels, so answer with a fixed sentence and translate it there.

**A value the owner must copy now goes in `Reveal`** (v0.50.0). A new API key whose fingerprint alone you keep is
shown once: answer `nilda.AdminActionResult{Message: "A new key is ready", Reveal: key}`, and the admin draws it in a
dialog that stays until the owner closes it, with a copy button — a message's notice closes on its own after a few
seconds, and a key gone with it is a key nobody can give the platform. `Reveal` is never translated and Core keeps it out
of its logs; it is shown whole or not at all — one longer than `nilda.MaxAdminRevealLen` characters, or with a character
nobody can copy (a line break, a control or bidi mark), is dropped, since a cut key does not work.

**An action whose answer never comes back may still have run.** When your answer does not arrive — the call
budget (`PLUGIN_CALL_TIMEOUT`) ran out, your process stopped mid-call, or your handler panicked (the SDK sends a
panic as `Internal`, and once a call has reached you every status but the error your handler returned counts) — Core
cannot tell "never started" from "finished, answer lost", so it tells
the owner exactly that — check the row before pressing again — instead of a failure that reads as "nothing
happened". Make every action safe to press twice: a refund reads the row's state before it moves money.

**An answer that only passes on a lost call is not a refusal.** Core says "not known" too when your error carries
`rpc error: code = DeadlineExceeded` (or `Unavailable`, `Canceled`, `Internal`), as a refund asked of another plugin
reads when the time ran out after the money moved. Let such an error through (wrapped with `%w` is fine), and refuse in
your own words only when you know that nothing happened. No raw `rpc error: code = …` text is ever shown to a person:
with another code Core says you did not run the action and gave no reason, so answer with your own sentence. Core reads
an ability's, a bulk run's and a form save's answer the same way.

**A list page is always in a stable order.** Core sorts by your `order_by`, then by the table's primary key,
so paging never shows a row twice or skips one; and if no index of yours covers `order_by`, Core creates one
with your tables.

**A `report` page is answered, not stored.** Its fields are filter inputs; each open calls your hook with a
`nilda.AdminReportRequest` (every filter's current value in `Params`, a blank one simply absent), and you
answer a `nilda.AdminReportResult` — columns in the same vocabulary a list page uses, the rows, and optional
headline numbers above them. Subscribe it the way actions are subscribed — `nilda.AdminReportHook` in
`InitResult.Hooks`, under the same `admin_page` grant — and route it the way actions are routed, with
`nilda.DispatchAdminReport(ctx, hook, payload, p.onReport)`. A plugin with all three kinds of page lists all
three hooks: `Hooks: []string{nilda.AdminActionHook, nilda.AdminReportHook, nilda.AdminCalendarHook}`.

**A zero says whether anything is measuring** (v0.50.0). `AdminReportResult.Notice` is one fixed sentence the
admin shows above the report, translated through your `translations`: "Back-in-stock requests are switched off" beside
a count of 0, so the owner can tell a quiet shop from a switched-off feature. At most `nilda.MaxAdminNoticeLen`
characters.

**A report row can link and act** (v0.42.0). Two column types are a report's alone: `nilda.ColumnLink`
(`"link"`), whose cell is a `nilda.ReportLink` — `{label, page}` one of your own declared pages, `{label, screen}`
one of Core's screens from the fixed list `nilda.ReportScreens()` (`payments`, `plugins`, `menus`, `pages`,
`settings`, `privacy`, `email`), or `{label, install}` one of your manifest's `recommends` by its capability or
contract, which Core draws as the marketplace's plugins for it with an Install button — and `nilda.ColumnAction`
(`"action"`), whose cell is the key of one of the page's own `actions`, or `""` for no button on that row. A report
page may declare `actions` (at most 8, like a list page; `shown_when` stays a list page's); a press calls your
`admin.action` hook with `page` = the report's key and `id` = the row's `"key"` cell (`nilda.ReportRowKey`), and Core
opens the report again after it ran. A link Core cannot follow — an unknown screen, a page you do not declare, an
install of nothing you recommend — is drawn as its label alone, and an action cell naming an undeclared action draws
no button. `AdminReportResult.Validate(page)` checks both in your tests.

**Opened after install, until set up** (v0.42.0). `"setup_page"` at the top of plugin.json names one of your
`report` pages — the checklist of what is left. Core opens it after your plugin is installed or switched on, and
Core's onboarding list shows "Finish setting up <your plugin> (x of y)" from your answer to `nilda.SetupStatusHook`
(`"setup.status"`, under the `admin_page` grant): a `nilda.SetupStatus` of `done`, `total` (at most 50) and
`completed`, routed with `nilda.DispatchSetupStatus(ctx, hook, payload, p.setupStatus)`, which answers every step
done as completed. The row goes when you say completed. An older Core ignores the key.

**What goes well with your plugin** (v0.42.0). `"recommends"` at the top of plugin.json lists at most 8
`nilda.Recommendation`s, each naming exactly one `capability` (`"payment_gateway"`) or `contract`
(`"shipping.carrier/v1"`) another plugin would bring, with `why` — the line the owner reads ("Take card payments").
Core refuses a capability it does not know and one your own plugin already satisfies, and shows the rest as "Goes
well with" under the install result and on your row in Plugins: the marketplace's plugins for each with an Install
button, "installed and switched off — Switch on" for one already there, and nothing once one is on.
`nilda.ValidateRecommendations` holds the list to Core's shape in your tests. Advice, never a requirement.

**The same line on a page** (v0.46.0). A `list` or `settings` page may declare `"install"`: the capability or
contract of one entry of your `recommends` (`"install": "payment_gateway"` on a shop's Payments page,
`"install": "shipping.carrier/v1"` on its Shipping page). Core draws that recommendation's line — the marketplace's
plugins with an Install button, or "installed and switched off — Switch on" — at the top of the page, for a person
who may install plugins, until one is switched on, and then nothing. It must name one of your own `recommends`; Core
refuses anything else, and a report or calendar page that sets it (a report has the `{label, install}` cell above).
The page works with or without it. An older Core ignores the key.

**A settings page shows whether it works** (v0.79.0). A `settings` page may declare `"status"`: the key of one of your
own `report` pages — `"status": "connection"` on a gateway's Settings. Core asks that report when the page opens and
draws its answer's `status` above the form, a `nilda.ReportStatus`: `ok` (green or red), `headline` — one line, at most
`nilda.MaxReportStatusHeadlineLen` characters ("Connected — test mode") — and, when not ok, `reason` — why and what to
do, at most `nilda.MaxAdminNoticeLen` characters — with a link to the full report. A "Check connection" button asks the
report again without saving, and a successful Save asks again by itself, after the plugin restarted with the new
values. Both words are fixed sentences translated through your `translations`; never put a credential, or any part of
one, in either. A report without a `status` makes the page say only that the plugin gave none, beside the link. Core
refuses a `status` that is not one of your report pages, and the key on any other kind of page;
`page.ValidateStatus(pages)` and `AdminReportResult.Validate(page)` hold both rules in your tests. An older Core ignores
the key.

**A `calendar` page is answered too** (v0.33.0). It is `"kind": "calendar"` with `"rows_page"` — the key of
one of your own `list` pages: each event's id is a row id of that page, and its label is what the grid names
— and `"default_view"`: `"day"`, `"week"` or `"month"` (empty is week). Its fields are filters, exactly as a
report's. Each open calls your hook with a `nilda.AdminCalendarRequest` — the page, the range Core is
drawing as `from` (inclusive) and `to` (exclusive), both RFC 3339 instants and at most 42 calendar days, and every
filter's current value in `Params` — and you answer a `nilda.AdminCalendarResult`: `events`, each a
`nilda.CalendarEvent` — a timed event (`start`/`end`) or a bar over days (`start_date`, `end_date`
exclusive) with a `title`, optional `subtitle`, a day-view `lane` ("Table 4") and a Badge `tone`; optional
`shaded` stretches, each a `nilda.CalendarShade`; and `truncated` when you left events out. Core caps a
reply at 2000 events, 500 shades and 512 KiB, cleans every string, and drops an event with neither a start
nor a start_date. Subscribe `nilda.AdminCalendarHook` under the same `admin_page` grant and route it with
`nilda.DispatchAdminCalendar(ctx, hook, payload, p.onCalendar)`. A Nilda older than this release drops a
page whose kind it does not know — your other pages stay.

The shapes a manifest declares here are Go types too — `nilda.AdminPage`, `nilda.SettingField`,
`nilda.ListColumn`, `nilda.RowAction` — and their comments are the reference for every field.

**A row's buttons can fit the row, and a list can be filtered** (v0.38.0). A list page draws every action on every
row unless one says when: `shown_when` on a `nilda.RowAction` is a `nilda.RowCondition` — a `column` of the page's
table and the values it must hold (`in`) or must not (`not_in`); a null cell reads as `""`, so `"in": [""]` means
"nothing there". "Approve" shows on a request and not on a confirmed booking; "End the dispute hold" shows only where
a hold is set. It is a convenience of the screen and not a lock — your `admin.action` hook still checks the row,
because the assistant presses the same buttons and a row may have changed a second ago.

**Row state: a status the table cannot say** (v0.59.0). A row's status is often worked out from other tables, so no
column holds it. Declare `row_state` on a list page and subscribe `admin.list.rows` (`nilda.AdminListRowsHook`, grant
`admin_page`): Core asks it once per page of rows (at most 50 ids) through `nilda.DispatchAdminListRows` and draws
`columns` as extra cells after the page's own, and, with `"actions": true`, only the row actions you name per row.
The Go types are `nilda.ListRowState`, `nilda.AdminListRowsRequest`, `nilda.AdminListRowsResult` and `nilda.AdminListRow` (its `Actions` is sent as `[]` or `null`, never omitted). `"actions": []` means no buttons; leaving a row out (or `null`) means "no opinion". It is a convenience of the screen,
not a lock, and an older Core draws the page as before.

```json
{ "key": "orders", "kind": "list", "table": "orders", "columns": [ … ], "actions": [ … ],
  "row_state": { "columns": [ { "key": "status", "label": "Status", "type": "badge" } ], "actions": true } }
```

```json
{"page":"orders","ids":["5b0c","9e21"]}
{"rows":{"5b0c":{"cells":{"status":"processing"},"actions":["capture","cancel"]},"9e21":{"actions":[]}}}
```

```json
{ "key": "bookings", "kind": "list", "table": "nb_bookings", "columns": [ … ],
  "actions": [ { "key": "approve", "label": "Approve", "shown_when": { "column": "status", "in": ["requested"] } } ],
  "filters": [
    { "key": "status", "label": "Status", "column": "status", "choices": ["requested", "confirmed", "cancelled"] },
    { "key": "day", "label": "Day", "kind": "period", "column": "starts_at", "also_column": "arrival" } ] }
```

`filters` (a `nilda.ListFilter`, at most `nilda.MaxListFilters`) put drop-downs above the rows. A `choice` filter
(the default) matches one stored value of its `column` — the owner reads each as the column's `labels` say. A `period`
filter matches a date or timestamp `column` against a stretch of days counted in the site's own time zone; the
periods are `nilda.FilterPeriods()` (today, tomorrow, this/next/last week and month, the next and last 30 days), a
subset of them can be named in `periods`, and with `also_column` a row matches when either column falls in it — a
booking's start time or a stay's arrival day. Core builds the query from the declaration and binds what the owner
picked, so nothing they choose becomes SQL; an older Core ignores both keys and draws every button and no filter.

**A list page can also create and edit its rows — in a form you declare and save yourself** (`form`, v0.28.0,
`adminform.go`). The list stays read-only to Core: what the owner types goes to YOUR `admin.form.save` hook, and
nothing is written until you answer. Declare the form on the list page:

```json
{ "key": "products", "kind": "list", "table": "products", "columns": [ … ],
  "form": {
    "create": true, "edit": true, "create_label": "New product",
    "sections": [ { "key": "main", "label": "Product" },
                  { "key": "status", "label": "Status", "side": true },
                  { "key": "google", "label": "For Google", "folded": true } ],
    "fields": [
      { "key": "title", "label": "Title", "type": "text", "section": "main", "required": true },
      { "key": "price", "label": "Price", "type": "money", "section": "main", "required": true },
      { "key": "on_sale", "label": "Sale", "type": "boolean", "section": "main" },
      { "key": "sale_ends", "label": "Ends", "type": "datetime", "section": "main",
        "shown_when": { "field": "on_sale", "equals": true } },
      { "key": "photos", "label": "Photos", "type": "gallery", "section": "main" },
      { "key": "sizes", "label": "Sizes", "type": "repeater", "section": "main",
        "fields": [ { "key": "name", "label": "Size", "type": "text" },
                    { "key": "price", "label": "Price", "type": "money" } ] },
      { "key": "status", "label": "Status", "type": "radio", "section": "status", "choices": ["published", "draft"] }
    ] } }
```

The types are the settings ones, plus `date`, `datetime`, `image`, `file`, `gallery` and `repeater` from the widget
vocabulary, plus `money` (minor units on the wire), `tags`, `reference` (rows of another of your list pages) and
`stat` (a figure you fill) — `nilda.FormFieldTypes()`. Subscribe `nilda.AdminFormLoadHook` and
`nilda.AdminFormSaveHook` and route both with `nilda.DispatchAdminForm(ctx, hook, payload, p.loadForm, p.saveForm)`:

- **load** gets the row's id ("" for New) and answers its `Values`, a `Title` and a `Version`;
- **save** gets every field's value and the `Version` the load gave, and answers the row as saved — or `Errors`,
  field by field (`"sizes.1.price"` for a repeater row), and nothing saved; `Warnings` are said and do not stop it;
  a save started before somebody else's change answers `Conflict` (the row as it is now, who changed it) and saves
  nothing, so the owner chooses instead of a change being lost.

Core checks the plain things first — a required field left empty, a number that is not one (or past 2^53), a
choice not offered, a field you did not declare — and never sends you those. **The same form is drawn in the panel
and in the Nilda app, and the site's assistant gets it too** (Core's `plugin_form` and `plugin_form_save` tools,
over MCP as well): it saves through your same hook, after the owner's yes, so whatever the owner can change on the
screen, the assistant can — and your check answers both. Delete stays a row action, with its confirm.

**Another door of yours to the same save holds a value to the same rule** (`nilda.CheckFormValue`, v0.94.0). An ability
that edits what a form edits has no Core form in front of it. Give each value and its `FormField` to
`nilda.CheckFormValue(field, v)`, the rule Core's form door applies — type, bounds, length, choices, format, a picture
being a Media id: it answers the value as your save hook gets it (whole cents, a `[]string`), or the sentence to put in a
`FormError`. An empty value fits, so refuse one the field requires with `nilda.EmptyFormValue(v)`; read-only fields,
conditions and each field of a repeater's rows are yours to check. Do not copy the rule: a copy does not see Core change.

**A form whose save moves money says so** (`save_label`, `confirm`, v0.76.0). `"save_label": "Refund 3 items"` is the
Save button's words (empty reads "Save"); `"confirm"` is a sentence the person confirms before the save runs (empty:
no question of yours — on an `always_ask` form Core shows its own warning first and yours beside it). `save_label` is
at most `nilda.MaxManifestLabelLen` characters and `confirm` at most `nilda.MaxManifestHelpLen`, neither with a
control, invisible or direction-changing character; `PageForm.Validate` says so in your test, and a `PageForm` that
breaks it does not marshal. An older Core ignores both keys and draws a plain Save.

**An always-ask form can ask only for what a save changes** (`ask`, v0.77.0). A form that sets `"always_ask": true` asks
before every save. `"ask": "changed_fields"` (the one value, `nilda.AskChangedFields`; only beside `always_ask`) narrows
that: the form asks only when a field the save changes declares an effect that asks, and a field that declares none counts
as money. A mail-only tick you marked `"none"` then saves unasked. Leave `ask` out and nothing changes. `PageForm.Validate`
refuses any other value, and `ask` on a form without `always_ask`. An older Core ignores the key and asks before every save.
Only a field that takes a value declares an `effect`: never a `stat` or a `message`, which are only shown, nor a
`repeater` itself, whose value is its rows — its own fields declare theirs, and Core asks for a repeater by them. Core
refuses the whole manifest for one ("only a field that takes a value has an effect — a repeater's own fields declare
theirs"); `PageForm.Validate` and `FormField`'s marshalling refuse it too (v0.92.0).

What the assistant's save means for your hook:

- **It sends the fields it changes; Core fills in the rest** with the values your load answers, so your save still
  gets every writable field. A repeater is sent whole: a row missing from it is a row taken away.
- **It is `destructive`**, as a row action is: a save may take rows away or issue money, so a connector trusted only
  to write cannot run one, and the owner is asked first.
- **The same save is made once.** A save repeated within ten minutes — the same values at the same version, or the
  same `Idempotency-Key` from the panel or the app — is answered as the first. Make your version change whenever
  what you store changes (a gift card's balance, not only its note), so a repeat after that is a conflict.
- **`"secret": true`** on a text or long-text field (licence keys pasted in) is a person's to type, on your screen:
  the assistant's save that gives one a value — a repeater row's included — is refused, naming the field and your
  screen, before anything is staged (Core #446). Load such a field empty.

The Go types are `nilda.PageForm` (the block), `nilda.FormSection`, `nilda.FormField` and `nilda.FieldCondition`
(`shown_when`, `required_when`) for the declaration; `nilda.AdminFormRequest` and `nilda.AdminFormResult` for the two
hooks, with `nilda.FormError` (one field's error or warning) and `nilda.FormConflict` (the row as somebody else left
it).

**Groups and icons in the sidebar** (`group`, v0.32.0). A plugin with many pages names each page's `group` — a
shop's `"Sales"`, `"Catalog"`, `"Marketing"`, `"Reports"`, `"Settings"` — and Core draws your section in those kinds,
each under its heading, rather than as one long list; pages of a group sit together in the order you declare them.
Each page's `icon` is drawn beside it: name it in the market's common words (Lucide's — `receipt`, `package`,
`percent`, `gift`, `truck`, `file-text`, `star`, `undo-2`, `shield-alert`, `bar-chart`, `list-checks`, `activity`,
`settings`); a name Core does not draw falls back to the generic plug.

**A form that edits your own content type** (`edits`, v0.31.0). A plugin whose rows each have a Core content item —
a shop's products, each with its own address, search entry and sitemap line — names that content type on the list
page whose form edits them: `"edits": "my_plugin_product"`. Core then offers the type nowhere else. It is not its
own row in the sidebar (its taxonomies — the product categories — move into your section), and every way into one
of its items opens your form: the content list and "Add new" open your list and a new row, and an item opens your
form with **the item's content id as the row id** — so your load finds a row by its own id or by the content id it
mirrors. Without it the owner meets the same product twice: once in your form with its price and photos, and once
as a plain page with neither.

**What Core refuses at install** (and `nilda plugin check` on your machine):

- `admin_pages` without the `admin_page` capability, and the capability without a page.
- One field key on two settings pages. Your settings reach you as ONE map keyed by field key
  (`core.Setting("api_key")`), so the second page would silently hand you the first page's value.
- A `form` on a page that is not a `list`, a form that neither creates nor edits, a field type outside
  `nilda.FormFieldTypes()`, a `repeater` inside a `repeater`, a `reference` to a page that is not one of your
  lists, a `shown_when` naming no field of the form, or more than 80 fields, 12 sections or 16 fields in a repeater;
  a label, help, placeholder, unit or choice holding an invisible or direction-changing character (the zero-width
  joiners Persian and Arabic spell with aside); `secret` on anything but a text or long-text field, or with a default.
- `edits` naming a content type this manifest does not declare, on a page with no form that edits, or one type
  edited by two pages.
- More than 60 pages, 48 fields on a settings page, 20 filters on a report page, 20 columns or 20 search
  columns on a list page, 8 row actions, 4 filters on a list page, or 100 choices on a field; or a name or label longer than 120
  characters — and so is a placeholder, a choice or a page's icon — or help longer than 500 characters,
  or a row action's `confirm` longer than 300.
  A Core from before the bound was sixty takes 40 pages and refuses the whole plugin over that: past 40, name the first
  release that takes sixty in `nilda_compat` and as the version's required Core on the marketplace.

#### In the Nilda app

The site owner's phone app shows every installed plugin by itself, with no code of yours and no app release:
Core turns your pages into the app's own screens. Without a word from you, a settings page becomes a form,
a list page a list, a report its numbers and rows, and a plugin with no page a card with its name. A few
optional hints make that drawing right:

```json
{
  "description": "Sell from your site.",
  "mobile": { "icon": "shop", "headline": [{ "page": "sales", "metric": "revenue" }] },
  "admin_pages": [{
    "key": "orders", "label": "Orders", "kind": "list", "table": "orders",
    "columns": [
      { "key": "reference",   "label": "Order" },
      { "key": "customer",    "label": "Customer" },
      { "key": "total_minor", "label": "Total",  "type": "money", "currency_column": "currency" },
      { "key": "status",      "label": "Status", "type": "badge",
        "badges": { "paid": "green", "to_pack": "gold", "shipped": "blue", "refunded": "grey" } }
    ],
    "mobile": { "row": { "title": "reference", "subtitle": ["customer"], "trailing": "total_minor", "badge": "status" },
                "pin": true }
  }, {
    "key": "sales", "label": "Sales", "kind": "report",
    "metrics": [{ "key": "revenue", "label": "Revenue", "format": "money", "currency": "EUR" },
                { "key": "orders",  "label": "Orders" }]
  }]
}
```

- `money` is an integer in the currency's minor units (`1290` is €12.90), with the currency named once
  (`currency`) or taken from a column of the row (`currency_column`) — exactly one. Without it a total reads
  "1290" on every screen.
- `badge` draws a short status as a coloured badge; `badges` gives each value a tone: `green` (done),
  `gold` (waiting on the owner), `blue` (under way), `warn` (needs attention), `grey` (over). A value with no
  tone is grey.
- `labels` say what each stored value reads as — `{ "fixed_amount": "Fixed amount", "shipment": "When it ships" }` —
  on a text or badge column (v0.32.0), translated through your translations. Without them the owner reads your code.
- `reference` names another of your list pages whose row id the column holds (v0.32.0): `{ "key": "order_id",
  "label": "Order", "reference": "orders" }` draws the order's own first column ("NLD-1042") and links to it, where a
  bare id read as a uuid.
- `type_by` and `types` draw a cell by its row (v0.32.0): `{ "key": "value", "type": "number", "type_by": "value_type",
  "types": { "fixed_amount": "money", "percentage": "percent" }, "currency_column": "currency" }` — a discount's value
  is €5.00 for one kind and 20 % for the other. `percent` is a column type too: the number itself, 20 is 20 %.
- `metrics` type a report's `Summary` keys, with the formats `number` (the default), `money`, `percent` (the
  number itself: 12.5 is 12.5 %) and `text`; `headline` shows at most 3 of them on your plugin's row and at the top of
  its screen. The panel draws them too, by their labels, so declare every key your Summary carries.
- `row` lays a list row out as a title, at most two columns under it, a trailing value and a badge — each one
  of the page's columns. `pin` lets the owner pin a row to a message in the site's chat ("Ask in Chat about
  this order"); the assistant then reads that row as the owner may see it.
- `hide` keeps a page off the phone. Prefer leaving it: a page an older app cannot draw already becomes a card
  saying it needs a newer app.
- `description` is one sentence, at most 300 characters; `icon` is one of `nilda.MobileIcons()`.

In Go these are `nilda.PluginMobile` (with `nilda.HeadlineMetric`), a page's `nilda.PageMobile` (with
`nilda.MobileRow`) and `nilda.ReportMetric`; the words are `nilda.ColumnTypes()`, `nilda.BadgeTones()` and
`nilda.MetricFormats()`.

Words that may grow with Nilda — a column type, a metric format, a badge tone, an icon — are never refused at
install: one this Nilda does not know is drawn as text, grey or the generic icon, so your plugin still installs
on an older Nilda. What is refused is a hint that can be drawn on no Nilda: money with no currency, a row naming
a column the page does not show, a pin on a table with no primary key, a headline pointing at a metric no
report declares, metrics on a page that is not a report.

**See it before an owner does.** `nilda plugin check` says how each page reaches the phone — Full (drawn with
your hints), Basic (drawn from what is declared: a list without `row` shows its first column as the title and the
next two under it; a report without `metrics` shows its rows and nothing of its summary), Hidden, or Not shown,
with the reason — and what would make it read better: an amount column drawn as a plain number, a choice of
`"yes"`/`"no"` that is a switch (`"type": "boolean"`), choices written as codes (`auto_capture`), no icon. Three
things the marketplace does not list, because the app shows plain text inside Nilda's own screens: a row action
that cannot be taken back (`delete`, `refund`, `cancel`…) with no `confirm`; a web address in a column (`url`,
`link`) or in a sentence you declare, which the owner can read and not open; a field asking for a password (ask
for the key or token the service issues, or use the `account` block below). `nilda plugin check --mobile` also
draws the phone in the terminal and prints what the app receives. In your own tests the same drawing is a golden:

```go
func TestThePhone(t *testing.T) {
	nildatest.MobilePreview(t, "plugin.json", "testdata/phone.txt") // NILDA_WRITE_PREVIEW=1 writes it
}
```

#### The step picker (`mobile.pick`)

The owner app's step picker reaches your rows in steps: your plugin (its `mobile.label`), then a pin page
(`pin: true`), then the page's groups, then the row the owner types to find. A pin page opts in with `pick`:

```json
"mobile": {
  "row": {"title": "title", "subtitle": ["type"], "trailing": "updated_at", "badge": "status"},
  "pin": true,
  "pick": {
    "group_by": {"taxonomy": "nilda_ecommerce_category", "content_column": "content_id"},
    "photo": "image_media_id",
    "tools": ["list_products", "set_stock", "set_product_categories", "get_product_categories", "delete_product"],
    "actions": [
      {"key": "price", "label": "Price", "field": "price", "ops": ["set", "add", "percent"], "currency_field": "currency",
       "sentence": "Change the price of {title} (now {now}) to {blank}"},
      {"key": "sale_price", "label": "Sale price", "field": "sale_price", "ops": ["set", "add", "percent"], "currency_field": "currency",
       "sentence": "Change the sale price of {title} (now {now}) to {blank}"},
      {"key": "stock", "label": "Stock", "field": "stock", "ops": ["set", "add"],
       "sentence": "Change the stock of {title} (now {now}) to {blank}"},
      {"key": "hide", "label": "Hide", "field": "status", "set_to": "Draft", "tone": "warning",
       "sentence": "Hide {title} from the shop", "effect": "Visitors no longer see it in the shop; you can still edit it."}
    ]
  }
}
```

- `label` is at most 40 characters and holds no invisible character: two or three words for what the plugin does.
- `pick` belongs only to a `list` page.
- `pick` needs `pin: true`, because a page offers its rows to pick only when they can be pinned.
- `group_by` names exactly one of a `column` and a `taxonomy`.
- A `column` is a column of the page's table.
- That column is a text, whole-number (`int`, `bigint`) or true/false column, the only kinds the picker groups by.
- A `taxonomy` is one of the plugin's taxonomies that applies to the content type the page `edits`.
- With a taxonomy, `content_column` names a text or `uuid` column of the table holding each row's content id.
- `photo` names a text or `uuid` column of the table holding a media id.
- `tools` names at most twelve tools, because a pin brings a short list and the rest are found by search.
- Each tool is one of the plugin's abilities and is listed once.
- `actions` declares at most four chips, because the phone shows four and "Something else".
- Each action's `key` is a short lowercase word, used once per page.
- Each action's `label` is required, at most 24 characters, with no invisible characters.
- An action does one thing — a field, a row action or an ability — or none, and then only writes its sentence.
- A field action needs this page's form with `"edit": true`.
- The field is a top-level field of that form.
- The field is money, number, text, select, radio, boolean or date: a `<type>` field cannot be changed across a pick.
- The field is neither read-only nor secret.
- `set_to` is a value the field takes — one of the choices, a true/false, a number of zero or more, or a string —
  and it belongs to a field action.
- `ops` are `set`, `add` and `percent`; `add` and `percent` change a money or number field; a chip with `set_to`
  takes no op.
- A money field's action names the form field holding its ISO 4217 code (`currency_field`), unless the field
  declares its currency.
- `row_action` is one of the page's row actions.
- `ability` is one of the plugin's abilities.
- `sentence` is required, at most 120 characters, and uses only `{title}`, `{now}` and `{blank}`.
- `{now}` is the field's value now: only a field action has one, inside one "( … )", and every `{now}` sits in it.
- A field action that takes a value puts `{blank}` where the person types it; one with `set_to` takes none.
- `effect` says what visitors will see change, at most 160 characters with no invisible characters.
- A translation of `sentence` follows the same three rules as the sentence itself.

`tone` is vocabulary: any short lowercase word installs, but only `warning` draws the chip differently — and never
first.

In Go these are a page's `nilda.PageMobile.Pick` (`*nilda.PagePick`, with `nilda.PickGroupBy` and
`nilda.PickAction`) and the plugin's `nilda.PluginMobile.Label`; the limits and words are `nilda.MaxPickActions`,
`nilda.MaxPickTools`, `nilda.PickOpSet`, `nilda.PickOpAdd`, `nilda.PickOpPercent` and `nilda.PickToneWarning`.

#### The owner's account elsewhere

When your plugin works on the owner's OWN account at another service — their Higgsfield credits, their Google
Merchant Center, their Instagram business page — declare it, and the owner gets a **Connect** button with the
account's status on your plugin's screen in the admin and in the Nilda app:

```json
{ "account": { "name": "Higgsfield", "host": "higgsfield.ai" } }
```

and implement `nilda.AccountHandler` — four methods; `Serve` subscribes and answers the hooks for you:

```go
func (p *Plugin) AccountStart(ctx context.Context, in nilda.AccountStart) (nilda.AccountStartResult, error) {
	// Register in.RedirectURI with the service if you must, make a PKCE pair and a state, keep the verifier
	// under the state for ten minutes, and say where the browser goes.
	return nilda.AccountStartResult{AuthorizeURL: authorizeURL, State: state}, nil
}

func (p *Plugin) AccountFinish(ctx context.Context, in nilda.AccountFinish) (nilda.AccountStatus, error) {
	// in.Error when the owner pressed Cancel; else trade in.Code (with the verifier kept under in.State) for
	// tokens, keep them with SetSecret, and say how the account stands.
}

func (p *Plugin) AccountStatus(ctx context.Context) (nilda.AccountStatus, error)  // from what you keep
func (p *Plugin) AccountDisconnect(ctx context.Context) error                     // drop the tokens
```

Core runs the road, not your plugin: the link is made only when the owner presses Connect, is opened by that press
at once, works once and for two minutes, and opens Core's own route; Core sends the browser only to https on your
`host` (or a subdomain), binds the sign-in to the browser that opened it with a cookie, and refuses a return from
any other browser — so a link copied after it was opened, or a sign-in finished elsewhere, connects nobody's
account. Your `host` is shown to the owner at install and may not be a public suffix (`pages.dev`); an update that
moves it asks the owner again. Core passes on the service's `iss` (RFC 9207) as `AccountFinish.Iss`: refuse one that is not
your sign-in server's issuer, and a missing one when its metadata says it always sends it. You never make a link, and nothing you show in a row or a report should be one.
`nilda.PluginAccount`, `nilda.AccountStart`, `nilda.AccountStartResult`, `nilda.AccountFinish` and
`nilda.AccountStatus` are the types; `nilda.DispatchAccount` routes the hooks for a plugin that does it by hand.

### Acting on many rows at once (`bulk_actions`, v0.70.0, EXPERIMENTAL)

A list page may declare `bulk_actions` beside its row `actions` (`nilda.BulkAction`: key, label, a `confirm` asked
once for the run — required: Core refuses a bulk action without one — `fields` the owner answers first in the form vocabulary, `always_ask`, `permission`). Core draws a box
on every row and "all rows matching this view" — the page's search and filters as they stand — resolves the chosen
rows ITSELF from your declared table (an id you receive is always a primary key of it; at most
`nilda.MaxBulkSelection` a run), and calls your `admin.bulk_action` hook (`nilda.AdminBulkActionHook`, subscribe it)
with `nilda.AdminBulkAction` batches of at most `nilda.MaxBulkBatch` ids, typed `values`, the batch's number, the run's
total and `last`. Answer `nilda.AdminBulkActionResult`: `rows` (`nilda.BulkRowResult`, an id left out is done; `failed`
or `skipped` with a fixed sentence), `run` (your own name for the run, sent back on its later batches — a preview's id),
`message` and `open` (`nilda.BulkOpen`, a row of one of your list pages the owner opens when it ends). An error fails
the whole batch and stops the run. `nilda.DispatchAdminBulkAction` routes the hook. The assistant reaches the same door
through Core's `plugin_bulk_action` tool; when an ability of yours already does the same over many rows, make both call
one function. A run says how it is taken back with `BulkAction.Undo` and each batch's `AdminBulkActionResult.Undo`
(v0.85.0): an ability that restores the whole run by its `run` id — see "Take back a press, a run or a save too".

### Staff permissions and suggested roles (`permissions`, `role_presets`, v0.70.0, EXPERIMENTAL)

Roles live in Core alone. Your manifest declares the parts of your plugin a role can be given — `permissions`
(`nilda.PermissionDecl`: key such as `orders.refund`, label, help; at most `nilda.MaxManifestPermissions`) — and
`role_presets` (`nilda.RolePreset`: a suggested role and its permissions; at most `nilda.MaxManifestRolePresets`), which
Core's Roles screen offers as "New role from preset". Each admin page (`permission`: who may open it), row and bulk action
(who may press it), form (`form.permission`: who may save it) and ability (`abilities[].permission`, `Ability.Permission`:
who may have the assistant run it) names the one it needs. Core registers each as `plugin.<key>.<permission>`;
`plugin.<key>.configure` and `plugin.manage` still open everything, and an entry with no `permission` stays theirs alone.
The assistant acting for a person is held to that person's permissions. You never check a permission yourself:
`CallOf(ctx).ActorUserID` is attribution only.

### A form card you fill per row (`FormSection.Extra`, v0.70.0, EXPERIMENTAL)

One section of a form may be `extra`: its fields are not declared in the manifest but answered by your form load as
`AdminFormResult.Fields` (each naming that section) — fields the owner defined (custom product fields), at most
`nilda.MaxExtraFormFields`; values only, a picture or a file being one Media id. Core holds them to the form vocabulary and checks a save against the fields the load
answered, never against what the browser sends.

### Contributing a field type (`field`)

Declare the type; Nilda renders it with one of its own controls (`base`), stores the value in that
control's shape, and asks you only what it cannot know:

```json
"capabilities": ["field"],
"fields": [{
  "key": "iban", "label": "IBAN", "base": "text", "validates": true,
  "help": "An international bank account number."
}]
```

An editor building a content type or a form finds `IBAN` among the field types; what is stored is
`<your key>.iban`. Two questions can reach you, each only if you declared it — and they are not
independent: `validates` alone is fine, but `choices` without `validates` is refused at install, because
Core has no list of your options to check a saved value against, so only your `Validate` can say a value is
one of them:

- **`"choices": true`** — a picker's options (the base must be a choice type). `Choices` answers
  `[]nilda.FieldChoice` (a value and a label) for a `nilda.FieldChoicesRequest`, which names the field, its
  options and the reader's language (`Locale`). Nilda keeps the first 2,000 and cuts each value and label to
  200 characters — but it reads your answer whole first, and an answer over 1 MiB is refused, not trimmed.
- **`"validates": true`** — a check on save. `Validate` gets a `nilda.FieldValidateRequest` (the field, the
  value, its options, the language) and returns `""` to accept or a sentence the EDITOR reads — "must be
  six digits" beats "invalid". It runs on every save of every item using your type, and one save's plugin
  checks share ten seconds, so keep it fast and local.

```go
type iban struct{}

func (iban) Choices(context.Context, *nilda.Core, nilda.FieldChoicesRequest) ([]nilda.FieldChoice, error) {
	return nil, nil // not a choice type: Nilda never asks
}

func (iban) Validate(ctx context.Context, core *nilda.Core, req nilda.FieldValidateRequest) string {
	if s, _ := req.Value.(string); !validIBAN(s) {
		return "this is not a valid IBAN"
	}
	return ""
}

func main() { nilda.ServeField(iban{}) }
```

`ServeField` serves a plugin whose whole job is field types — a `nilda.FieldProvider` — and builds the wire
answers (`nilda.FieldChoicesResponse`, `nilda.FieldValidateResponse`) for you.

### Being the site's search engine (`search_provider`)

Nilda ships Postgres full-text on every install and Meilisearch for sites that outgrow it. Your plugin can
be a third — Typesense, Elasticsearch, a vector index — and once the owner grants the capability, the
site's search box, the theme's search API and the admin's own search all run through you.

Declare it:

```json
{
  "capabilities": ["search_provider"],
  "search": { "name": "Typesense" }
}
```

The name is what an operator sees when they ask what is answering search, so give it the one a person
would say out loud. Only ONE plugin per install may provide search — two would each hold half an index and
neither would know it, so Nilda refuses the second at install rather than at the first empty result page.

Implement the engine:

```go
type engine struct{ client *typesense.Client }

func (e *engine) Configure(ctx context.Context) error { /* create/settle the index; idempotent */ return nil }
func (e *engine) Index(ctx context.Context, docs []nilda.SearchDoc) error { /* upsert by ID */ return nil }
func (e *engine) Remove(ctx context.Context, ids []string) error { return nil }
func (e *engine) Truncate(ctx context.Context) error { return nil }
func (e *engine) Healthy(ctx context.Context) bool { return true }

func (e *engine) Query(ctx context.Context, q nilda.SearchQuery) (nilda.SearchResults, error) {
	// q.Statuses / q.PublicOnly / q.AuthorID are the VISIBILITY. Filter on them.
	return nilda.SearchResults{Hits: []nilda.SearchHit{{ID: "…", Score: 1}}, Total: 1}, nil
}

func main() { nilda.ServeSearchProvider(&engine{}) }
```

`engine` is a `nilda.SearchProvider`. Each `Serve*` in this chapter — `ServeSearchProvider`,
`ServeCommerce`, `ServeField`, `ServeAuthProvider` — is for a plugin with that ONE job. A plugin with
several (a shop that is also its own search engine, or has hooks of its own) serves one handler with
`nilda.Serve` and hands each hook to the router for its role — `nilda.DispatchSearchHook`,
`nilda.DispatchCommerceHook`, `nilda.DispatchFieldHook`, `nilda.DispatchAuthHook` — each of which answers
`handled == false` for a hook that is not its, so the next one, or your own code, gets it.

Routing is half of it; the other half is the SUBSCRIPTION, because Core delivers only a hook your Init
listed. `Serve` lists a provider's hooks for you only when the Handler ITSELF implements that interface —
`p` below is the `Commerce`, so the commerce hooks are listed; `p.search` is a separate value `Serve`
never sees, so its six hooks go in `InitResult.Hooks` by hand:

```go
func (p *Shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	p.core = core
	return nilda.InitResult{Hooks: []string{
		nilda.HookSearchConfigure, nilda.HookSearchIndex, nilda.HookSearchRemove,
		nilda.HookSearchTruncate, nilda.HookSearchQuery, nilda.HookSearchHealthy,
	}}, nil
}

func (p *Shop) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	if out, handled, err := nilda.DispatchCommerceHook(ctx, p.core, p, hook, payload); handled {
		return out, err
	}
	if out, handled, err := nilda.DispatchSearchHook(ctx, p.core, p.search, hook, payload); handled {
		return out, err
	}
	return nil, nil // … your own hooks
}
```

**Three things worth knowing before you write it.**

**You cannot take the site's search down.** Postgres stays wired as the fallback. If your `Query` returns
an error, or your process is restarting, Nilda answers the same search from Postgres and marks the result
degraded. Deploy whenever you like.

**Nilda resolves what you return, so return ids and ranking — not content.** The ids you hand back are
looked up in Nilda's own database under the same visibility, and every field the page DISPLAYS — title,
excerpt, type, author, date — comes from that row. An id the searcher may not see is dropped. A title you
invent is never shown. What survives from you is which items matched, in what order, and a highlight
snippet (rendered as text, never as markup).

That is not a reason to skip filtering. A result Nilda drops is a result the visitor does not get, so a
provider that ignores `q.Statuses` returns a page of nothing. Filter properly; the resolve step is a
backstop against a bug, not a substitute for the work.

**Index what decides visibility.** Each `SearchDoc` carries `Status`, `Unlisted` and `EmbargoUntil` — an
item can be published and still invisible, because it is unlisted or its publish date has not arrived.
Store them, so a `PublicOnly` query can be answered inside your engine instead of over the wire.

### Answering privacy requests (`personal_data`)

The site owner is the controller of what your plugin keeps about a person — a guest's bookings, a waiting list, a
blocklist — and Nilda is their processor, bound to help them answer that person (GDPR Art. 28(3)(e)). Core's Privacy
screen hands a person their data (Art. 15, 20) and erases it (Art. 17) for everything Core keeps. It cannot read your
tables, because it cannot know which column is a person, and it never guesses. So you answer for them:

```json
{ "capabilities": ["datastore", "personal_data"] }
```

The owner approves `personal_data` at install like any other capability: it means "this plugin is sent the address of
somebody who asks the site about their data". Implement `nilda.PersonalDataHolder` on your Handler and `Serve`
subscribes and answers both hooks — `privacy.export` and `privacy.erase`, each within `PrivacyHookBudget`
(15 seconds):

```go
func (p *Plugin) ExportPersonalData(ctx context.Context, req nilda.PrivacyRequest) (nilda.PrivacyExport, error) {
	// req.Emails are trimmed and lower-cased; match your rows the same way (nilda.NormalizePrivacyEmail).
	// req.Phones are in nilda.NormalizePrivacyPhone form; match with req.AskedPhone (below, "Asked by phone").
	return nilda.PrivacyExport{Records: []nilda.PrivacyRecord{{Kind: "booking", ID: "b-1042",
		Email: "guest@example.com", Data: map[string]any{"name": "Lena Gruber"}}}}, nil
}

func (p *Plugin) ErasePersonalData(ctx context.Context, req nilda.PrivacyRequest) (nilda.PrivacyErasure, error) {
	return nilda.PrivacyErasure{Erased: 1,
		Kept: []nilda.PrivacyKept{{Kind: "booking", ID: "b-0977", Basis: nilda.PrivacyBasisLegalObligation,
			Fields: []string{"amount", "currency", "paid_at"}, Note: "BAO §132: seven years"}},
		Held: []nilda.PrivacyHeld{{Kind: "booking", ID: "b-1050", Basis: nilda.PrivacyBasisLegalClaims,
			Note: "a chargeback is open"}}}, nil
}
```

On the wire (a plugin in another language reads and writes exactly this):

```json
{ "emails": ["guest@example.com"], "request_id": "0b6a1d7e-3f7e-4a43-9d1c-2a1a7f0c9e11" }

{ "records": [ { "kind": "booking", "id": "b-1042", "email": "guest@example.com",
                 "data": { "name": "Lena Gruber", "starts_at": "2026-11-02T18:00:00Z" } } ] }

{ "erased": 1,
  "kept": [ { "kind": "booking", "id": "b-0977",
              "fields": ["amount", "currency", "paid_at", "reference", "payment_status", "provider_reference"],
              "basis": "legal_obligation", "note": "BAO §132: seven years" } ],
  "held": [ { "kind": "booking", "id": "b-1050", "basis": "legal_claims", "note": "a chargeback is open" } ] }
```

The rules Core holds you to, and that `PrivacyExport.Validate` and `PrivacyErasure.Validate` (which `Serve` runs on
your answer before sending it) hold you to first:

- **Every record names the one request contact it matched** — the address (`PrivacyRecord.Email`) or the phone
  (`PrivacyRecord.Phone`), exactly one of the two. One record about an address or a phone Core did not ask about
  refuses your WHOLE answer: it is somebody else's data on its way into a stranger's archive.
- **An erasure says why for everything it did not erase.** `Kept` is a record you anonymised and kept part of because
  a law makes you (`PrivacyBasisLegalObligation`, Art. 17(3)(b) — the accounting facts of a payment: amount, currency,
  date, reference, status, the processor's reference); the fields you name there must no longer identify the person.
  `Held` is a record you did not erase at all because an open dispute keeps it (`PrivacyBasisLegalClaims`,
  Art. 17(3)(e)). Nothing else is a reason.
- **Core checks.** After `privacy.erase` it asks `privacy.export` again with the same request: anything still found
  that you did not declare held is reported to the owner as NOT erased. A kept record is anonymised, so it is no
  longer found by the address.
- **Erasing twice changes nothing more.** The owner may press the button again.
- **What you kept about an address Core did not ask about is counted, never named** (`Linked`, v0.93.0). Your
  plugin may link other addresses to the person — one the site's owner merged into their record
  (`PrivacyLinkMerged`), one their own account typed for a record (`PrivacyLinkTypedByAccount`) — and an erasure of the
  person may have to keep something about one on a lawful basis: the entry for the site's unsubscribe list that a shop
  keeps until the list has taken it. That is no record of the request (no export returns it, and `Kept` and `Held` name
  only records Core asked about), so say it as `PrivacyLinked{Kind, Link, Count, Basis, Note}`: what, how it is linked,
  how many, why, until when. It names no address on purpose — the answer is kept in the site's privacy log, and an
  address the person did not ask about written there would be a new copy of what was just erased; the record stays in
  your tables, where the owner reads it. At most `MaxPrivacyLinked` (32) entries, each kind, link and basis once. A
  Core that does not know the field ignores it, so you may send it to any Core; Core shows it to the owner beside the
  erasure's kept and held records once it reads it.

  ```json
  { "erased": 3, "linked": [ { "kind": "marketing_unsubscribe_pending", "link": "merged", "count": 2,
                               "basis": "legal_obligation", "note": "until the site's unsubscribe list has taken it" } ] }
  ```
- **A kind and a note say what and why, never whose** (v0.94.0). Both are your own words, shown to the owner and kept in
  the site's privacy log, so the person's contact written there is a new copy of what was just erased. A `kind` or `note`
  of a kept, held or linked record that reads as one refuses your WHOLE answer, saying which record and what it reads as:
  - an email address, anybody's — a masked one (`g***@example.com`) and an authority's too: name the authority instead;
  - a phone number of 7 to 15 digits written as one: `+43 660 1234567`, `0043…`, `0660 1234567`, `06601234567`,
    `(555) 123-4567`, `555-123-4567`, any after a word such as "Tel.", and `612 345 678` after one that says whose ("for", "Contact:"), in
    the digits of any script;
  - a street address with its house number: `12 Main Street`, `Hauptstraße 12`, `12 rue de la Paix`, `Calle Mayor, 12`,
    `Am Hof 5, 1010 Wien`, `خیابان ولیعصر، پلاک ۱۲`, `شارع الملك فهد 12`.

  Dates, counts, amounts, ranges, legal citations (`BAO §132`, `Regulation (EU) 2016/679`), IBANs and record numbers pass:
  `2026-01-02`, `€1,234,567.00`, `order 1000045678`, `INV-2026-000123`. Write what a number is right before it, in a word
  the rule knows ("order", "invoice", "contract", "tracking", …, any ending in "-nummer" but a phone's own, "Rufnummer") or as "#", and
  the number in one piece or with hyphens: a bare `0123456789` reads as a phone, and so does `order 0123 456 789`. The rule catches a clear contact, not every one — a name, a town alone, a
  street with an unusual name or bare digits with nothing beside them pass — so it is a net, not a licence: write your
  notes as fixed sentences and put no field of the record in them. A record's `id` and a kept record's `fields` are not
  read by it: never key a record by a person's address.
- At most `MaxPrivacyRecords` (5,000) records per answer; a kind is at most 64 characters, an id 128, a note 500.
- A handler error is your answer "I could not": the owner is told this plugin did not answer, and it does not count
  toward switching you off.

Core sends only addresses it is entitled to send: a signed-in person's own **verified** addresses (their access
request, or an operator erasing their account), or the one address an operator holding `privacy.manage` typed for a
guest with no account. Never keep them for anything else. If your manifest declares `processing`, say there that you
answer these requests. A blocklist kept as hashes is found the same way: hash the address you are sent and look it up.

**Asked by phone.** A guest who booked with a phone number and no address is found by `PrivacyRequest.Phones`. Only an
operator holding `privacy.manage` types a phone — a phone is never verified the way a signed-in person's address is, so
Core never sends one for a person's own request — and Core sends each in its one normal form,
`nilda.NormalizePrivacyPhone`: the digits — of any script, so `۰۹۱۲…` typed on a Persian keyboard and `٠٩١٢…` on an
Arabic one are the same number as `0912…` — a leading `00` dropped, 6 to 20 digits or nothing. Match your rows by that
form (`req.AskedPhone(row.Phone)`), **never by a suffix, a prefix or a fuzzy match**: an erasure that matched another
guest cannot be taken back. The rule does not guess a country, so `+43 660 1234567` and `0660 1234567` are two numbers;
Core's screen takes several and tells the operator to type both forms. A record found by phone names that phone
(`PrivacyRecord.Phone`) and no address:

```json
{ "phones": ["436601234567"], "request_id": "5c2e7a10-8d4b-4f6e-a1c3-9b7d2e4f6a80" }

{ "records": [ { "kind": "booking", "id": "b-1107", "phone": "436601234567",
                 "data": { "name": "Lena Gruber", "phone": "+43 660 1234567" } } ] }
```

A Core older than phones sends no `phones`, and a plugin older than them ignores the key: additive both ways.

Routing by hand (a Handler that already answers other hooks itself): `nilda.DispatchPrivacyHook` answers
`handled == false` for any other hook; it hands your holder the phones in their normal form and drops an entry that
is no phone at all. Test the whole round with `nildatest.CheckPersonalDataHolder`, and by phone with
`nildatest.CheckPersonalDataHolderByPhone`.

### Being the site's shop (`commerce`)

Nilda ships nine storefront widgets — Products, Product Field, Product Categories, Cart Count, Add To
Cart, Cart, Checkout, My Account, Product Reviews — and no commerce code at all. Your plugin supplies the
products, the prices and the cart, checkout, account and reviews URLs; the widgets stay Nilda's.

**Why the widgets are not yours, and why that is in your interest.** The obvious design is for a shop
plugin to ship its own thirty widgets. That is what WooCommerce does, and it produces a world where a site
that switches shops loses every page it built, no theme can style a product grid because it does not know
what the grid is called, and a new shop has to write thirty widgets before it can compete on the one thing
that matters. So the vocabulary lives in Nilda, once, and you supply the data: a site migrating to your
plugin keeps its pages, a theme that styles `.pb-product-loop` styles yours, and you implement one
interface instead of a widget library.

Declare it:

```json
{
  "capabilities": ["commerce", "route", "events"],
  "route_prefix": "/shop"
}
```

`events` is not optional for a shop — see "Tell Nilda when your catalogue changes" below.

Only ONE plugin per install may be the shop — two would each answer half the catalogue and neither would
know it, so Nilda refuses the second at install rather than at the first missing product.

Implement it:

```go
type shop struct {
	core      *nilda.Core // kept from Init: how the shop Emits that its catalogue changed (below)
	catalogue map[string]nilda.CommerceProduct
}

// A shop is a Handler as well as a Commerce, because it must EMIT, and Emit is a method of the *Core only Init
// hands out. Serve answers the commerce hooks for any Handler that is also a Commerce.
func (s *shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	s.core = core
	addr, err := nilda.StartHTTP(s) // the cart and checkout, on your route
	if err != nil {
		return nilda.InitResult{}, err
	}
	return nilda.InitResult{RouteAddr: addr}, nil
}
func (s *shop) HandleHook(ctx context.Context, hook string, p []byte) ([]byte, error) { return nil, nil }
func (s *shop) HandleEvent(ctx context.Context, event string, p []byte) error        { return nil }

func (s *shop) Products(ctx context.Context, q nilda.CommerceQuery) ([]nilda.CommerceProduct, error) {
	// q.Term / q.Search / q.Sort / q.Featured are what an AUTHOR chose in a panel.
	// q.Limit / q.Offset page it: answer at most Limit products, starting Offset in. They are the widget's
	// page, not a suggestion — a shop that ignores them sends its whole catalogue to every grid.
	// q.ShowPricesIncludingTax is how the price must READ on this site — see "Price" below.
	return []nilda.CommerceProduct{{
		ID: "sku-1", Title: "Kettle", URL: "/shop/kettle", Image: "/media/kettle.jpg",
		Price: "£49.00", OldPrice: "£59.00", InStock: true, Badge: "Sale",
	}}, nil
}

// One product by id. The bool is "found" — return false and the single-product widget renders nothing,
// rather than an empty card.
func (s *shop) Product(ctx context.Context, id string) (nilda.CommerceProduct, bool) {
	p, ok := s.catalogue[id]
	return p, ok
}

func (s *shop) Endpoints(ctx context.Context) nilda.CommerceEndpoints {
	return nilda.CommerceEndpoints{Cart: "/shop/cart", AddToCart: "/shop/add", Checkout: "/shop/checkout"}
}

// The paths Endpoints names, served on your route (route_prefix "/shop") by the StartHTTP in Init; without
// this method the storefront's cart buttons have nothing to call.
func (s *shop) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/shop/cart", "/shop/add", "/shop/checkout":
		// … the shopper's basket, keyed by their own session cookie …
	default:
		http.NotFound(w, r)
	}
}

func main() { nilda.Serve(&shop{}) }
```

`nilda.ServeCommerce(c)` does the same for a bare `Commerce` that is not a Handler — and so never receives a
`*Core`, which means it can never Emit. Use it only for a catalogue nothing outside Core ever changes.

**Three things worth knowing before you write it.**

**Price is a string you have already formatted, symbol and all.** Nilda never parses it, compares it or
adds it up, and there is no money arithmetic anywhere in Core. Currency, rounding and locale are decisions
your shop owns and gets right; a Nilda that formatted money would be wrong for every shop with a rule nobody
anticipated. Whether a consumer price INCLUDES tax is not yours to decide, though: it is a legal question
about where the site operates, Core answers it, and every query carries the answer
(`q.ShowPricesIncludingTax`, and `nilda.ShowPricesIncludingTax(ctx)` inside `Product`). When it is true,
the strings you send are gross. The same reasoning removes the stock COUNT: you send `InStock`, because
"3 left" has a stock-accounting model behind it and a shop that reserves at checkout answers it
differently from one that does not.

**The cart cannot be rendered on the server, and that is not about you.** Public pages are cached per URL
and shared between visitors, so a server-rendered cart would serve one shopper's basket to everybody.
Nilda renders shells that call your endpoints from the browser. That constraint would apply just as much
to a widget living inside your plugin, so nothing is lost by the widgets being Nilda's.

**Your endpoints must be same-origin rooted paths.** A shell posts a shopper's basket to whatever you name,
so Nilda drops anything that is not a path on this site — an absolute URL, a protocol-relative one
(`//host`, `/\host`) — and logs which endpoint it dropped. That is the whole check: Core does not look at
which prefix a path is under, so put them under your own `route_prefix`, the only paths that reach your
server — a path under another prefix is kept, and goes wherever that prefix goes.

**Counting is optional.** Implement `CountProducts` (the `nilda.CommerceCounter` interface, beside
`nilda.Commerce`'s three methods) and a catalogue that pages says "showing 1–12 of 240"; skip it, or return
`ok=false`, and it loses that line rather than printing a wrong total. The query you count has no `Limit` or
`Offset` — the total is about the whole result.

**A signed-in buyer may see their own prices — by group (v0.27.0).** Implement `PriceGroup(ctx, userID)` (the
`nilda.CommercePriceGroups` interface) and answer a short name of your own for the price group a signed-in visitor is
in — `"b2b:<group id>"` for a wholesale buyer — or `""` for the public price. Nilda asks once per page a signed-in
visitor opens; for a named group it asks for products with `q.Viewer` set (`nilda.CommerceViewerOf(ctx)` inside
`Product`), keeps the pages it draws for that group apart from everyone else's, and serves them to nobody outside it —
the way Adobe Commerce varies its page cache by customer group and Shopware by its context hash. **Price them by the
group and nothing else**: one rendered page is shown to every member of the group, so a price that depended on the
one person (a quote only they accepted) would reach the next member. `nilda.ValidPriceGroup` is the name rule — at
most `nilda.MaxPriceGroupLength` printable ASCII characters, no space; a name outside it fails the call, and an error
is the public price, never a guess. `nilda.CommerceViewer` is what arrives: the user id, to look the group's terms up,
and the group.

**In the market a visitor chose (v0.99.0, EXPERIMENTAL).** A shop that sells at other prices in some countries names those
markets on `nilda.CommerceEndpoints` (`Markets`, `MainCurrency`, `Market`). Core offers them, and draws every page for the one a
visitor chose: `q.Market` on a query, `nilda.CommerceMarketOf(ctx)` inside `Product` and `ProductForContent`. Nobody is put in
one they did not choose. `nilda.CommerceMarket` is one (`nilda.ValidCommerceMarketKey` is its key's rule), and
`nilda.CommerceMarketAnswer` is what your `Market` endpoint tells a visitor's browser. COMMERCE.md, "Markets", has the whole
contract.

**In the page's language (v0.69.0, EXPERIMENTAL).** Every commerce hook carries the language the page is drawn in —
`q.Locale` on a query, `nilda.CommerceLocaleOf(ctx)` inside `Product` and `ProductForContent` — as a lowercase language
code, one of the site's published languages. Answer titles, descriptions, choice names and category names in it where
your catalogue holds them and in your own language where it does not; a choice's `Key` stays your own, so what comes
back on add-to-cart is answered in the page's language and keyed by yours. Core keeps one page per address and
language, so the answer is still cacheable. An older Core sends none: answer in your own language.

**Search as the shopper types (v0.69.0, EXPERIMENTAL).** Name `SearchSuggest` in `Endpoints` — a GET on your route taking
`?q=` and `&limit=` — and answer `nilda.CommerceSearchAnswer` as JSON: the products the words match, each a
`nilda.CommerceSearchHit` priced for the visitor (its picture, price, struck price, badge), the whole searches the words
complete to, and `Corrected`, the search you ran instead when a word was a typo of a word of your catalogue. Core's search
box scoped to your products asks it beside its own search, so a site without a typo-tolerant search engine still forgives
"candel". `CommerceSearchAnswer.Validate` holds the bounds (`nilda.MaxCommerceSearchSuggestions`,
`nilda.MaxCommerceSearchHits`, `nilda.MaxCommerceSearchText`); answer `Cache-Control: no-store`.

**A look's price before any basket (v0.74.0, EXPERIMENTAL).** Name `LookQuote` in `Endpoints` — a POST on your route
taking a `nilda.LookQuoteRequest` as JSON (1 to `nilda.MaxLookQuoteLines` `nilda.LookQuoteLine`s, each a variant's SKU and
1 to `nilda.MaxLookQuoteQty` of it, no SKU twice; read it with `nilda.DecodeLookQuoteRequest`, at most
`nilda.MaxLookQuoteBody` bytes) — and answer what those lines cost as a basket of their own: a `nilda.LookQuoteAnswer`
with each `nilda.LookQuoteAnswerLine` at the visitor's price (`unit_minor`, `line_minor`, and an availability: one of the
catalogue's words, or `nilda.AvailabilityShort` when you hold fewer than asked), your automatic discounts on that set
(`nilda.LookQuoteDiscount`, at most `nilda.MaxLookQuoteDiscounts`, a label of at most `nilda.MaxLookQuoteLabel`
characters), the subtotal and the total — `LookQuoteAnswer.Validate` holds that the total is the subtotal less the
discounts and nothing is negative, `ValidateFor` that it prices exactly the lines asked. Refuse with a
`nilda.LookQuoteRefusal` under its `Status()`: `nilda.LookQuoteUnavailable`, `nilda.LookQuoteChoiceRequired`,
`nilda.LookQuoteMixedCurrency` (409), `nilda.LookQuoteBadRequest` (400), `nilda.LookQuoteTooManyRequests` (429),
`nilda.LookQuoteError` (500). It changes nothing (no basket line, no cookie), and is answered `Cache-Control: no-store`.
The widget that asks it is often another plugin's, which reads the path from `WidgetRenderRequest.Shop` and calls it
from the visitor's browser, so your basket cookie and the visitor's sign-in go with it. **The answer is plain text**: a
caller draws the SKU and the labels as text and formats the amounts itself. **The lines are priced alone**: a visitor
whose basket holds other things may be charged differently at the checkout, so a caller shows a saving only when the
basket holds nothing else. `nildatest.LookQuote` asks your route as such a widget does and fails your test on a broken
answer.

**The visitor's basket as data (v0.75.0, EXPERIMENTAL).** Name `Basket` in `Endpoints` — a GET on your route answering
the visitor's basket as JSON, `Cache-Control: no-store`, same-origin from their browser (your basket cookie and their
sign-in go with it), changing nothing. The answer is a `nilda.BasketAnswer`: an object whose `lines` is an array — `[]`
for an empty basket, never `null` — of `nilda.BasketLine`s, each a variant's `sku` and its `qty`, at most
`nilda.MaxBasketLines` (100) lines of 1 to `nilda.MaxBasketLineQty` (9,999) units; a SKU may stand on two lines (a
one-time line and a subscription line). **Spell the keys `sku` and `qty` exactly**: the reader is a browser's script,
and JavaScript does not forgive `"SKU"`, which is what Go writes for an untagged field. Keys beside them (a title, a
price, a subtotal) are yours. `Cart` is the HTML to draw; `Basket` is what a widget reads — another plugin's lookbook or
bundle builder, finding the path on `WidgetRenderRequest.Shop` — to **reconcile its adds** (after posting a look's
pieces to `AddToCart`, which are in and how many) and to **know whether the basket holds only a look**: a look quote
prices its lines as a basket of their own, so its saving is shown only while `BasketAnswer.HoldsOnly(look)` — every line
one of the look's SKUs, each at the look's quantity. `nilda.DecodeBasketAnswer` reads an answer as such a script does
(at most `nilda.MaxBasketBody` bytes, the keys as spelled) and `nildatest.Basket` asks your route and fails your test on
an answer a browser could not read, or one not marked `no-store`. Needs the Core release that keeps it among your doors;
an older Core drops it, and a widget then finds no basket door.

**Which product a page is (v0.39.0).** Implement `ProductForContent(ctx, contentID)` (the `nilda.CommerceProductPages`
interface; the hook is `nilda.HookCommerceProductForContent`, `"commerce.product_for_content"`, which `Serve` subscribes
only for a shop that implements it) and a product widget placed on a product's own page with no product chosen draws that
product: Core asks once per page it renders, with the page's content id, and you answer the same product, priced the same
way, that `Product(ctx, sku)` gives. `found=false` is a page that is no product's, and the widget draws nothing; an empty
content id is not asked. A product the author named still wins. Needs the Core release built on it; an older Core never
asks, and the widget draws nothing there, as before.

**A product carries its categories and its choices.** `Terms` are `nilda.CommerceTerm`s — a label and the
archive URL its chip links to; `Variations` are `nilda.CommerceVariation`s — one axis a shopper answers before
the item can be added ("Size" and its options, as strings). A per-combination price stays in your pricing
rules: Core asks the question and hands the answer back to your add-to-cart endpoint.

**And its photos.** `Image` is the main photo a tile shows; `Images` are `nilda.CommerceImage`s — every photo, in the
order the product page's gallery shows them. Give a photo's `MediaID` when it is in the site's media library and
Core draws it at every size the library keeps, with its alt text; give it a `Selection` (`{"Colour": "Black"}`) and
picking that choice turns the gallery to it — the gallery never changes the shopper's choice.

**And whether it is a pre-order (v0.30.0).** An item sold before it exists carries a `nilda.CommercePreOrder` in
`PreOrder`: `ShipsBy` ("Ships by 15 March 2027") and `Note` (how it is paid), both formatted by you in the shop's
language. Core's add-to-cart button then says "Pre-order" and draws both beneath it — the date is what a buyer must be
told before paying. Set `InStock` too: a pre-order is bought whatever the stock.

**And who wrote its words (v0.80.0, EXPERIMENTAL until Core draws it; CM-82).** EU AI Act Art. 50(2) asks that text an
AI system generated be marked as such, machine-readably. When the site's assistant wrote the product's title, excerpt or
description, answer its record in `AIGenerated` — a `nilda.CommerceAIRecord`: the `Capability` that wrote them (a token,
at most `nilda.MaxCommerceAICapability` characters), the `Model` when your record knows it (at most
`nilda.MaxCommerceAIModel`), and `At`, when, if known (a zero time is left off the wire) — the keys of Core's own
record. Core draws the mark from it on every tile and page it draws the product on,
in the same form as on its own AI-written pages; you never format the mark. **Nil is a person's words**, and the
default: send a record only when you hold one, for the words you are answering — a translation answered in
`CommerceQuery.Locale` carries the translation's own record, and words a person has since rewritten carry none.
`CommerceProduct.Validate` checks it (`CommerceAIRecord.Validate`); an older Core ignores it.

**And what the storefront draws beyond a tile (v0.58.0, commerce plan 1C; [COMMERCE.md](COMMERCE.md) §8).** All optional,
all checked by `CommerceProduct.Validate` before a product leaves your plugin: `PriceFrom` (Core prints "From" before
`Price`), `UnitPrice` (`"€12.40 / kg"`, beside every price Core draws), `PriceNote` (v0.81.0, `"incl. VAT, plus delivery"`, beside
every price Core draws), `StockNote` (`"Only 3 left"`), `Choices` — every
combination of `Variations` as a `nilda.CommerceChoice` (its `Selection`, SKU, prices, stock, photo and facts; at most
`nilda.MaxCommerceChoices`), for the product page to follow the shopper's choice — and `Facts`, a `nilda.CommerceFacts` of
machine values Core writes into the page's structured data and never draws: a decimal `Amount` and its ISO 4217
`Currency`, an `Availability` from `nilda.SchemaAvailabilities()`, a `Condition` from `nilda.SchemaConditions()`, a GTIN
with a correct check digit, an MPN and a brand. A product answering `Variations` on a grid is a product that needs a
choice: its tile links to its page instead of adding. `CommerceQuery.Sort` gains `best-selling` and `rating`.

**And its purchase options (v0.69.0, EXPERIMENTAL; [COMMERCE.md](COMMERCE.md) §8).** A product sold on subscription
plans answers them on its page as `Plans`, each a `nilda.CommercePlan` (its id, name, rhythm, terms in deliveries, how to
cancel, and your own prices for this viewer, a `LaterPrice` when the discount ends); a choice names the plans it is offered
on at its prices as `nilda.CommerceChoicePlan`s in `CommerceChoice.Plans`. Core's add-to-cart offers them beside the
one-time purchase and posts the chosen id back as `selling_plan`; refuse one you no longer offer with 409
`{"code":"plan_unavailable"}`. At most `nilda.MaxCommercePlans`, none on a pre-order.

**Filters and facets (v0.58.0, EXPERIMENTAL).** `CommerceQuery.Filters` is a `nilda.CommerceFilters` — price bounds,
option values per axis, brands, a minimum rating, in stock, category slugs — checked by `CommerceFilters.Validate`;
honour it in `Products` and `CountProducts` alike. Implement `Facets(ctx, q, want)` (the `nilda.CommerceFacets` interface;
the hook is `nilda.HookCommerceFacets`, `"commerce.facets"`, which `Serve` subscribes only for a shop that implements it)
and Core's product filter asks which filters to offer: answer a `nilda.CommerceFacet` per key of `want` you can — a key is
`nilda.CommerceFacetKey(kind, axis)` — each with its `nilda.CommerceFacetValue`s and their DISJUNCTIVE counts, or a price
range. `nildatest.Storefront` asks your shop as Core does, and its `CheckFacetCounts` holds your counts to your own count.

**Tell Nilda when your catalogue changes — this one is not optional.** Nilda caches a rendered page for an
hour and drops it when something it depends on changes, but your catalogue is the one dependency it cannot
see: a merchant fixing a price in YOUR admin touches nothing in Nilda, so the storefront keeps the old price
for the rest of the hour and the merchant reports that saving is broken. Emit the event after a price edit,
a stock movement, a publish or unpublish, and once at the end of an import:

```go
core.Emit(ctx, nilda.EventCommerceCatalogChanged, nil)
```

There is no payload — Nilda answers by dropping every page that drew any of your catalogue. It needs the
`events` capability (without it the call is refused with `PermissionDenied`), and Nilda accepts it only from
the plugin that is the shop — any other plugin's call is refused — because a purge any plugin could trigger
is a cache stampede one bad plugin away.

**The buyer's account lives inside the owner's page** ([COMMERCE.md](COMMERCE.md), v0.44.0). The My Account
widget is a members area: a link in your account fragment marked `data-pb-nav` (`nilda.AccountNavAttr`) is
followed in place, with the view kept in the page's address as `?shop=<your query>`; a members-only view answers
a signed-out visitor with `nilda.CommerceSignInRequired(w)` and Core draws its own sign-in panel in the mount;
your markup wears the classes in `nilda.AccountVocabulary`, which the owner styles from the page builder; and
`nilda.EventUserEmailVerified` tells you when a person has proved their address.

### An AI agent that proved who it is (`AgentOf`, `VisitorCall.Agent`)

An AI agent can sign its requests with a key its operator publishes (Web Bot Auth — ChatGPT's agent and Google's do).
Core checks the signature and tells you who it is and what the site's owner lets it do: `nilda.AgentOf(r)` on your
resident server, and `call.Agent` in a visitor tool — an `Agent` with its `Operator` ("chatgpt.com") and its
`AgentTier`: `nilda.AgentBrowse` (read, build a basket, get a quote — the default) or `nilda.AgentBuy` (the owner lets
it pay for its buyer). An agent the owner blocked never reaches you; an unsigned request, or a signature that does not
check, is an ordinary visitor (`ok` false, `Agent` nil). Core strips any value a client sends. From the Core release
built on v0.20.0.

Only an `AgentBuy` agent may complete an order with a delegated payment token — a `nilda.PaymentCredential` (see
"Taking payments" and `docs/PAYMENTS.md` §5). A gateway that charges one implements `nilda.CredentialPayer` and lists
the type on its method's `CredentialTypes`.

**One list decides who may pay.** A plugin that serves an agent platform by an API key rather than a signature (an ACP
adapter), or a shop handed an agent's name by another plugin, asks Core: `core.API().AgentTier(ctx, "chatgpt.com")`
answers what the owner set on SEO → Shopping agents — `AgentBrowse` (also for an operator never named), `AgentBuy`, or
`AgentBlocked`, which such a plugin refuses itself (Core refuses a blocked agent only when it signs). Never keep a "may
pay" switch of your own beside it. From the Core release built on v0.23.0.

### Taking payments (`payment_gateway`, `payment_session`)

**[PAYMENTS.md](PAYMENTS.md) is the whole contract** — read it before writing either side. In one paragraph:
Core owns every payment. A consumer asks for one, Core asks the gateway the payer chose to start it, the
gateway answers with its processor's page, and the outcome arrives later — from the processor's webhook to
the gateway, from the gateway to Core, from Core to the consumer, which Core keeps telling until it answers.
`_examples/gateway` is a whole gateway to copy, with its tests.

A **gateway** is a Handler that is also a `nilda.PaymentGateway`, served with `nilda.ServePaymentGateway`,
whose parameter type, `PaymentGatewayPlugin`, is both. Its three methods take and return plain Go values:
`DescribePayments(ctx)` lists `nilda.PaymentMethod`s, `StartPayment(ctx, nilda.PaymentSession)` answers a
`nilda.PaymentStartResult`, and `RefundPayment(ctx, nilda.PaymentRefund, nilda.PaymentSession)` a
`nilda.PaymentRefundResult`. From its webhook it reports through `core.API().Payments()`: `Resolve` with a
`nilda.PaymentResolution`, `Reject` with a `nilda.PaymentRejection`, `MarkPending`, `Confirm`,
`ResolveRefund`, `RejectRefund`. A resolution may name what the payer paid with (`Instrument`, one of the
`nilda.Instrument…` constants: card, sepa_debit, bank_transfer, wallet, other); the session keeps it with `ResolvedAt`,
the moment it first resolved (v0.39.0). A resolution or a hold (`PaymentAuthorization`) may carry the processor's risk verdict
(`Risk`, a `nilda.PaymentRisk`: `Level` one of `nilda.RiskNormal`, `RiskElevated`, `RiskHighest`, `RiskNotAssessed`,
`RiskUnknown` — Stripe Radar's words — an optional `Score` 0 to 100 and the processor's `Reason`); Core keeps the first
one reported on the session (`PaymentSession.Risk`) and a consumer reads it there (v0.58.0, EXPERIMENTAL, commerce plan
10.3; PAYMENTS.md §4 "The processor's risk verdict").

A **consumer** implements `nilda.PaymentConsumer` — `ConfirmPayment(ctx, nilda.PaymentSession)` answering a
`nilda.PaymentConfirmResult`, `PaymentUpdated(ctx, nilda.PaymentSession)` and
`RefundUpdated(ctx, nilda.PaymentRefund, nilda.PaymentSession)` — and calls `Methods` (a list of
`nilda.PaymentOption`), `CreateSession` (with `nilda.PaymentSessionParams` — since v0.58.0 optionally its item lines, `nilda.PaymentLine`s with a
`nilda.PaymentBreakdown`, which must add up to the amount exactly; `docs/PAYMENTS.md` §5 "Item lines"), `GetSession`, `CreateRefund`
(with `nilda.PaymentRefundParams`) and `GetRefund` on the same `nilda.Payments` client.
A refund Core refuses for being larger than the payment can still give back (422) carries the numbers it decided on:
`nilda.RefundRefusalOf(err)` (v0.69.0, EXPERIMENTAL) answers a `nilda.RefundRefusal` — its `Reason`
(`nilda.RefundRefusalExceedsPaid`, or `nilda.RefundRefusalLostChargeback` when the payer's bank already returned part
through a lost chargeback), `PaidMinor`, `ChargedBackMinor`, `RefundedMinor`, `RefundableMinor` and `Currency`. Decide
what is still owed to the payer from those, never from the sentence, which says only "part"; `ok` is false on an
older Core, which sends no numbers — then say nothing is decided yet rather than guess.
`Readiness(ctx, currency)` (v0.42.0) says why a site cannot take a payment yet — a `nilda.PaymentsReadiness` of
every installed gateway as a `nilda.PaymentGatewayState` (`key`, `name`, `enabled`), how many switched-on methods
take the currency (`methods_on`) and whether any of them is a test method (`test`); `nildatest.Payments.SwitchGateway`
switches a gateway off in a test.

The hooks' JSON is Go types too, for a plugin that handles a hook by hand or reads the wire:
`nilda.PaymentDescribeResponse`, `nilda.PaymentStartRequest`, `nilda.PaymentRefundRequest`,
`nilda.PaymentConfirmRequest`, `nilda.PaymentSessionUpdate` and `nilda.PaymentRefundUpdate` — each request
wraps the session (and refund) your method receives, and `nilda.PaymentDescribeResponse` wraps the methods
`DescribePayments` answers with.

Serve subscribes and ANSWERS both interfaces' hooks — through `nilda.DispatchPaymentGatewayHook`, which
checks what goes in and what comes out, and `nilda.DispatchPaymentConsumerHook`, which decodes and encodes
— so nothing is listed in InitResult and nothing is routed in HandleHook. One state machine decides every move (`nilda.PaymentCanMove`,
`nilda.RefundCanMove`), and amounts are ISO 4217 minor units, converted with `nilda.MinorUnits`,
`nilda.ParseMinor` and `nilda.FormatMinor`:

```go
minor, err := nilda.ParseMinor("12.34", "EUR") // 1234; ¥1,500 is 1500, 1.250 KWD is 1250
```

**v0.10.4 adds** (PAYMENTS.md §3–§5): what a method can do as a list, `PaymentMethod.Supports`, read with
`nilda.SupportsOf` and `nilda.Supports` and copied onto the session; the payer's `nilda.PaymentAddress` and a
fulfilment hint on the session; disputes — a gateway reports a `nilda.PaymentDisputeReport` with `ReportDispute`,
both sides read a `nilda.PaymentDispute` with `ListDisputes` and `GetDispute`, its status moves by
`nilda.DisputeCanMove` and ends when `nilda.DisputeFinal` says so, and a consumer that implements
`nilda.PaymentDisputeConsumer` hears a `nilda.PaymentDisputeUpdate`; a refund undone at the processor
(`ReverseRefund`) and one made there (`ReportExternalRefund` with a `nilda.PaymentExternalRefund`) — whose answer
may be `PaymentRefund.Unmatched()` (`failure_code` `nilda.FailureUnmatched`): money Core kept for the owner, not a
refund of the payment; a gateway that
implements `nilda.PaymentSyncer` answers `payment.sync` (a `nilda.PaymentSyncRequest`), the pull path for a
missed webhook; a gateway's own secrets kept by Core (`SetSecret`, `GetSecret`); and `core.SiteURL`, the site's
public address. Serve subscribes the two optional interfaces' hooks only when your handler implements them.

**v0.30.0 adds a method kept for later** (PAYMENTS.md §5): a consumer sends `PaymentSessionParams.Save`, a
`nilda.PaymentMandate` — what the payer agreed to — on a method that lists `nilda.SupportSaveForLater`; the gateway
reports the kept method with the resolution, a `nilda.PaymentSaved`; the session carries `SavedMethod`, which the
consumer reads as a `nilda.SavedPaymentMethod` (`GetSavedMethod`), charges with the payer absent (`ChargeSaved`,
with `nilda.PaymentChargeParams`) and forgets (`ForgetSavedMethod`). A gateway that keeps methods implements
`nilda.SavedMethodPayer`: the token arrives inside the start request as a `nilda.PaymentSavedToken`, and the release
as a `nilda.PaymentForgetRequest` (`payment.saved.forget`). A charge the payer's bank wants them present for is
rejected with `authentication_required`.

**Door D5 (EXPERIMENTAL) names the renewal** (PAYMENTS.md §5, item 4): a charge carries `Agreement` and `Cycle`, and
Core charges one cycle once — a second is 409 while the first is paid or deciding; a refused cycle may be asked again.
The payer may pay a cycle on-session too (v0.69.0, item 5): `PaymentSessionParams.Agreement` and `Cycle` hold it the
same way; a Core too old to hold it answers `nilda.ErrCycleNotHeld`, and the payer is not sent to that session. **The card updater** (v0.69.0, item 6): a gateway reports a kept method its processor changed with
`Payments.ReportMethodUpdated` (a `nilda.PaymentMethodUpdate` → `nilda.PaymentMethodUpdateResult`), and a consumer that
implements `nilda.SavedMethodWatcher` hears it as a `nilda.PaymentSavedUpdate` (`payment.saved.updated`).

**v0.58.0 adds holding the money, then taking it** (PAYMENTS.md §4–§5): a consumer sends
`PaymentSessionParams.Capture` `nilda.CaptureManual` on a method that lists `nilda.SupportManualCapture`; the gateway
reports the hold, a `nilda.PaymentAuthorization`, with `Authorize`, and the session is `nilda.PaymentAuthorized`; the
consumer takes it with `Capture` (one capture, at most what is held) or lets it go with `Void` (`nilda.PaymentFailVoided`).
A gateway that holds implements `nilda.PaymentCapturer`: Core asks it under the session's lock with a
`nilda.PaymentCaptureRequest` (`payment.capture`, answered with a `nilda.PaymentCaptureResult`) or a
`nilda.PaymentVoidRequest` (`payment.void`, a `nilda.PaymentVoidResult`), whose idempotency key it passes to the
processor unchanged.

**v0.58.0 also builds commerce's door D5** (PAYMENTS.md §4–§5, "Door D5's decisions"): a charge of a kept method says which
kind of merchant-initiated charge it is — `PaymentSession.OffSession`, `nilda.OffSessionRecurring` or
`nilda.OffSessionUnscheduled`, which Core sets from what the mandate is for by `nilda.OffSessionOf` (an update names the
kept method it replaces, `PaymentMandate.Replaces`, and takes its kind) — for the gateway to tell its processor (Stripe's
`off_session`). And, EXPERIMENTAL, a card taken in person: a method listing `nilda.SupportCardPresent`
lists its card readers (`PaymentMethod.Readers`, each a `nilda.PaymentReader`, passed to consumers on
`PaymentOption.Readers`); a till starts a session with `PaymentSessionParams.Reader` and no return address, the gateway
answers it pending, and the till's cancel is `Void`; a payment left waiting is looked up and voided by Core after its
deadline (five minutes, or the gateway's up to thirty). Such a gateway implements `nilda.PaymentCapturer`.

**The next version adds, EXPERIMENTAL, one charge the payer starts** (PAYMENTS.md, "A method kept for later", 6): a mandate of purpose
`nilda.MandatePostPurchase` (one charge, within `PaymentMandate.WindowMinutes`, at most `nilda.MaxMandateWindow`) on a method that lists
`nilda.SupportPresentCharge`; its charge says `PaymentSession.PayerPresent`, and `SavedPaymentMethod.ChargeableUntil` when
the window ends. In a test, `nildatest.Payments.EndWindows` does what Core's own job does. And **`nilda.MandateTrial`** (`trial`):
one charge the consumer starts, after the payer kept goods sent to them on trial, under a pre-order's rules.

**v0.58.0 also adds, EXPERIMENTAL, express wallet buttons** (commerce plan 10.2; PAYMENTS.md §4 "Express wallet buttons",
§5 "Express checkout and re-pricing"): a method says how its buttons are drawn, `PaymentMethod.Express` — a
`nilda.PaymentExpress` of a kind (`nilda.ExpressToken`, Stripe's sheet and its token; `nilda.ExpressOrder`, PayPal's order
from the press), the script on the gateway's own route, the processor's origins by directive (`nilda.PaymentExpressOrigins`)
and a PUBLIC configuration that refuses anything shaped or named like a secret — passed to consumers on
`PaymentOption.Express`. A start may answer `redirected` with a `nilda.ClientAction` (`PaymentStartResult.ClientAction`,
kept on `PaymentSession.ClientAction` while redirected; it never prints) instead of, or beside, a page; a wallet's token is a
credential of type `nilda.CredentialStripeConfirmationToken`; and a consumer re-prices an open session before its payer
approves with `Payments.Reprice` (a `nilda.PaymentReprice` with its `nilda.PaymentShippingOption`s), which Core asks of a
gateway that implements `nilda.PaymentRepricer` and whose method lists `nilda.SupportReprice` — `nilda.HookPaymentReprice`,
a `nilda.PaymentRepriceRequest` answered by a `nilda.PaymentRepriceResult`. `nildatest.Payments.Reprice` and
`nildatest.StubGateway`'s `RepricePayment` (`RepriceResult`, `RepriceErr`, `Repriced`) are the kit's side. Core serves the
re-price, its hook and the session's client action from the Core of plan 10.2's step X2b.

**v0.58.0 also adds payment marks** (commerce plan 1C, ST15; PAYMENTS.md §4 "What else a gateway may do"): a method names the acceptance marks it shows,
`PaymentMethod.Marks` — each one of `nilda.PaymentMarks()` (`nilda.PaymentMarkVisa` … `nilda.PaymentMarkCashOnDelivery`),
checked with `nilda.ValidPaymentMark`, none twice; a describe naming any other is refused. Core passes them to consumers on
`PaymentOption.Marks`, and a shop names the marks of everything its checkout takes on `CommerceEndpoints.PaymentMarks`
(COMMERCE.md §8), which is all Core's payment-marks strip draws.

**A bot check the storefront shows for a shop (v0.98.0, experimental).** A shop names one on
`CommerceEndpoints.Challenge` — one of `nilda.Challenges()`: `nilda.ChallengeTurnstile`, `nilda.ChallengeHCaptcha` or
`nilda.ChallengeFriendlyCaptcha`, never an address (COMMERCE.md, "A bot check").

**v0.10.5 adds** a test-mode hint (PAYMENTS.md §3): a gateway holding its processor's test keys sets
`PaymentMethod.TestHint` beside `Test` — how a payer pays in test mode, by language — and a consumer shows
`PaymentOption.TestHint` beside the method, in its own language with `nilda.TestHintFor` (English when the gateway
wrote none in it).

**v0.91.0 adds** why a processor declined (PAYMENTS.md §3, "FailureReason"): a gateway that reports `declined` may add
`FailureReason`, one of the closed set `nilda.PaymentFailureReasons()` lists (`insufficient_funds`, `card_expired`, …),
on `PaymentRejection` and `PaymentStartResult`; Core keeps it on `PaymentSession.FailureReason`. A consumer words the
code and the reason for the payer from its own translation files; `FailureMessage` is the processor's own words, for
the owner. Never a reason for a fraud verdict.

**v0.85.0 adds** (EXPERIMENTAL until Core serves it; PAYMENTS.md §3): a gateway closes one of its disputes that another
of its disputes on the same payment carries with `SupersedeDispute`, so one money movement is not counted lost twice;
the superseded one names the other in `PaymentDispute.SupersededBy`, and `nilda.DisputeCarriesMoney` says which
disputes may carry another's money.

`nildatest.Payments` is Core's side in memory, `nildatest.StubGateway` a gateway to test a consumer with, and
`nildatest.Webhook` delivers a request the way Core's proxy delivers a webhook — PAYMENTS.md shows each.

### Where a gateway's pages send the payer (`form_action`)

A gateway whose processor takes the payer to its hosted checkout by a `<form>` POST, rather than a link, declares that
page's origin (Core from #1142):

```json
"capabilities": ["payment_gateway"],
"form_action": ["https://checkout.example.com"]
```

Core writes each origin into the `form-action` directive of the Content-Security-Policy on the site's pages while the
gateway is switched on, so a site with no such gateway lets a form post nowhere but itself. It is not `network`:
`network` is where your plugin's own process may call, `form_action` where a visitor's browser may be sent, and the
two are usually different hosts (an API host and a checkout page).

`form_action` lists at most 8 https origins (`MaxManifestFormActionOrigins`), and each must be exactly one plain origin
as a browser compares it, or the manifest is refused at install, at load and by `nilda plugin check`:

- `https://` and a host, nothing else: no port, no path (not even `/`), no query, fragment or user;
- the host in lower case and in the form a browser sends it (punycode, `xn--…`, for an international name), with only
  `a`–`z`, `0`–`9`, `.` and `-`;
- no space, quote, `;`, `,`, `*` or backslash — nothing that could add a second source or a keyword to the directive;
- a public name under a registered domain: not an IP address in any spelling, not `localhost`, not a single label or
  a reserved suffix such as `.local`, and not a public suffix itself (`https://co.uk`, where anyone registers a name);
- no origin twice.

`form_action` without `payment_gateway` is refused. An update that adds an origin waits for the owner to approve it,
like a new capability or network host: it is a new place a visitor's form may be sent from every page, and the owner
sees an international host in its Unicode form beside the punycode. An origin an update drops needs no approval.

### Keeping a secret (`secrets`)

Some credentials are not something the owner types. An OAuth login hands your plugin a refresh token that **changes
every time you use it**; a processor shows a signing secret once. They have to be written by the plugin, and they
have to still be there after a restart. `kv` is the wrong home: on a Lite install it lives in Core's memory and a
restart loses it, leaving the owner to reconnect an account by hand. (A value the owner types on your admin page
with `secret: true` needs none of this: Core already keeps those and hands them to you at `Init`.)

```go
sec := core.API().Secrets() // needs the `secrets` capability

err := sec.Set(ctx, "refresh_token", newToken) // replaces the value there
tok, found, err := sec.Get(ctx, "refresh_token") // found is false when none was set
removed, err := sec.Delete(ctx, "refresh_token") // false, not an error, when there was nothing
```

Core stores each value encrypted, hands it back to the plugin that wrote it and to nobody else — not another plugin,
not the owner's screens, not the assistant — and writes the *name* (never the value) to the audit trail. The plugin is
named by its token, not by the request, so there is no way to ask for someone else's. A name is 1–64 lowercase
letters, digits or underscores, a value 1–4096 bytes, and a plugin keeps at most 32 names. **Replacing a name you
already keep is always allowed**, so a plugin at the limit can still rotate its token. An uninstall removes them all:
a credential must not pass to whatever is installed under the same key next.

Rotate carefully. A refresh token that rotates is spent the moment the provider answers, so write the new one
**before** you use it for anything else; if two requests refresh at once, the loser holds a dead token. Take your own
lock around "read, refresh, write". `nildatest.NewSecrets()` is a fake of these routes that answers as Core does
(403 without the capability, 422 for a bad name or value, 404 for an unset name, the limit of 32):

```go
sec := nildatest.NewSecrets()
core, _, srv := sec.Core("higgsfield", "secrets", "route")
defer srv.Close()
// ... exercise the plugin ...
got, _ := sec.Get("higgsfield", "refresh_token") // what Core would be holding
```

This is plugin-sdk v0.11.0 and needs a Core built on it; an older Core refuses the `secrets` capability at install.

### A page only some visitors may read (`page_access`, EXPERIMENTAL)

A page's own status decides who reads it. A PRIVATE page is in no list, search, feed, sitemap or API answer, and for a
visitor it is not there. With `page_access` your plugin may OPEN one private page to one visitor for one request
(`pageaccess.go`): implement `nilda.PageGate` and Serve subscribes `page.access` and answers it.

```go
func (p *plugin) PageAccess(ctx context.Context, req nilda.PageAccessRequest) (nilda.PageAccessAnswer, error)
```

`req` names the page (`ContentID`), the signed-in account (`UserID`, from the session, `""` for nobody signed in) and the
page's language. Answer the zero value for a page that is not yours; `Gated` and `Allowed` to open it; `Gated` alone, with
an optional `Notice` (a title, a sentence, one button to a path of this site), to say it is for members. The notice is plain
text Core draws; the page's own title and words are never in it.

The answer is a `PageAccessAnswer`, its notice a `PageAccessNotice` (bounds `MaxPageNoticeTitle`, `MaxPageNoticeText`,
`MaxPageNoticeLabel`). A HandleHook that routes by hand calls `DispatchPageAccess`, which checks the answer as Core does.

**It can only open.** Core never asks about a published page, so no plugin can close one, and with no answer — stopped,
failed, removed, too slow — the page stays private. An opened page is kept out of every shared cache.

### Live obligations, and winding them down (door D11, EXPERIMENTAL)

A plugin can hold promises to people other than the owner — subscriptions that renew, points a buyer earned, listings
live on a marketplace, slots somebody booked. Switching it off or uninstalling it would break them silently, so Core
asks first. Implement `nilda.ObligationsHolder` on your Handler and `Serve` subscribes both hooks and answers them
(they are admitted by `datastore` — a plugin that keeps records of its own, durably — never by `hooks`; Core sends nothing
from the site); a `HandleHook` that routes by hand calls `nilda.DispatchObligations`:

```go
func (p *Plugin) Obligations(ctx context.Context, req nilda.ObligationsRequest) ([]nilda.Obligation, error)
func (p *Plugin) WindDown(ctx context.Context, req nilda.WindDownRequest) (nilda.WindDownResult, error)
```

The request types are `nilda.ObligationsRequest` (the owner's `Locale`) and `nilda.WindDownRequest` (its `Reason`,
`nilda.WindDownUninstall` or `nilda.WindDownDisable`); the list hook answers a `nilda.ObligationsAnswer`, the wind-down a
`nilda.WindDownResult`.

- **`obligations.list`** — answer every kind you hold at least one of (`nilda.Obligation`: a kind, a count, a sentence
  of what they are, a sentence of what winding them down does, and the money they stand for if any), in the language
  the request names. An empty list means you hold none; if you could not count, return an error — Core then says you
  did not answer, never that nothing is owed. Core shows the answer before a switch-off and before an uninstall, and to
  the site's assistant (`plugin_obligations`).
- **`obligations.wind_down`** — settle them: stop what would happen next (no renewal charged, no points earned) and tell
  the people concerned through Core's mail door, then answer what is still live (`Remaining`, each saying why). Called
  again, change nothing more and mail nobody twice. Core calls it before an uninstall whenever you answered an
  obligation — the uninstall is refused while it fails or leaves something live — and before a switch-off only when the
  owner chose to wind down: a plain switch-off is the owner's kill switch, and may be undone a minute later.

**On another plugin's behalf.** If you provide a service contract, you may hold obligations for the plugins that use
it — the renewal orders a subscriptions plugin asked the shop for, the credit a loyalty plugin issued through it. When
such a plugin is switched off or uninstalled, Core asks you too, with `For` naming it: answer only what you hold for it,
and wind down only that. The leaving plugin may be dead; what you hold for it is still named and settled. `For` is ""
when the question is about you.

Both have 15 seconds: queue the mails, do not wait for them. Your error is your answer, never a failure that counts
toward switching you off. Before an uninstall the owner is also offered the export of your stored data, so the records
stay theirs.

### The site's recycle bin (`trash`)

Everything the site's assistant can delete goes to a bin it cannot empty — the owner's rule, and Core keeps **one**
bin for the whole site: pages, media, popups, menu rows, and your records. Keep your row (mark it deleted in your own
tables and hide it from your lists), then tell Core it is in the bin. Core lists it beside its own items, with the name
you give, for the earlier of the stay you ask (`ExpiresAfter`) and the site's own bin period. That period is the
person's setting, and the site may keep entries indefinitely — by default nothing leaves Nilda's bin until a person
empties it (D-120) — so an entry you ask no stay for may outlive any number of days you plan around.

```go
// after your own write marked the discount deleted
err := core.Trash(ctx, nilda.TrashItem{Kind: "discount", ID: d.ID, Name: d.Code}) // needs the `trash` capability
if err != nil {
	p.unmarkDeleted(ctx, d.ID) // never leave a row your lists hide and the bin does not list
	return err
}
```

**If `Trash` fails, undo your mark.** A row your own lists hide and the bin does not list is a row nobody can bring
back. Clear the mark on an error — or call `Trash` again before you answer; the same kind and id twice is one entry —
and never tell anybody it was deleted.

**Say what putting it back does (`RestoreEffect`, v0.91.0).** A record that prices something — a discount or its
code, a product or a variant with its price, a fee, a tax rate, a shipping rate, a price group — changes what buyers
pay the moment it is back, and so does a record a price depends on: a collection a discount is limited to, the box a
carrier's rate is quoted for. Say so, and the assistant's `trash_restore` asks the person before EVERY such restore, as
it asks before a money ability, whatever the connection's level:

```go
err := core.Trash(ctx, nilda.TrashItem{Kind: "discount", ID: d.ID, Name: d.Code, RestoreEffect: nilda.EffectMoney})
```

It is the abilities' own vocabulary (one list): say of a record what the ability that made it says. A webhook says
where data goes, `nilda.EffectRedirect`, and its restore asks every time as `register_webhook` does; a store policy the
public reads again says `nilda.EffectPublish`, and its restore is a publish call, as `set_store_policy` is: refused
above the connection's level and never a build's step. Any
other record leaves it empty (or `nilda.EffectNone`): its restore asks at the connection's level, as a write.
`nilda.TrashRestoreEffects()` lists what it may be: none, publish, and every effect that asks before each call and that
the assistant carries out itself — never a person's own act (a credential, a sign-in, a delete for good), never a
card's, never one only a build asks. A person's own "Put back" on the bin is their decision and is never asked again. A
Core older than the one that reads it keeps the entry and asks for it as for any other, so declare it whatever Core
you run on. The Core that reads it asks as money for every entry that cannot say: one binned before it could, and one a
plugin built on an older SDK reports (`Trash` always sends the field, `"none"` for none). A later report never makes a
restore ask less.

Core then calls you, never anybody else, about that item — subscribe both hooks (the grant is `trash`, not `hooks`):

```go
return nilda.InitResult{Hooks: []string{nilda.TrashRestoreHook, nilda.TrashPurgeHook}}, nil
```

```go
func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	if out, handled, err := nilda.DispatchTrash(ctx, hook, payload, p.restore, p.purge); handled {
		return out, err
	}
	// … your own hooks
}
```

Both hooks receive the item's kind and id, as a `TrashRef`:

```json
{ "kind": "discount", "id": "d-1" }
```

- **`trash.restore`** — somebody pressed "Put back" on the bin, or the assistant's `trash_restore` was confirmed. Re-run
  your own checks (a code another discount uses now, a slot that is taken) and bring the row back, or refuse with an
  error: its first 300 characters reach that person as the reason, so write a sentence they can act on. A refusal is
  your answer, never a failure, and the entry stays in the bin.
- **`trash.purge`** — a person pressed "Delete for good" or emptied the bin, or the entry's stay ended. Delete the row then,
  idempotently (a row already gone answers nil). An error keeps the entry, and the next nightly sweep asks again.

**Only a person deletes for good.** No assistant tool, no MCP tool and no ability reaches the purge, and your API
token has no route to it either. Your key comes from your token, so you cannot report, restore or purge another
plugin's items. While your plugin is uninstalled its items wait in the bin — nothing is deleted until you are back to do
it, or the owner deletes your kept data, which takes your bin entries with it.

`ExpiresAfter` asks for a stay of your own, an hour to 30 days (`nilda.TrashRetention`); the entry then stays for the
earlier of it and the site's bin period, and zero leaves it to the site's period, which may be indefinite. Reporting the same kind and id again
refreshes its entry rather than listing it twice. What the law requires deleted at once is **not** binned — a privacy
erasure, a back-in-stock request withdrawn. If a record you binned leaves the bin by your own act (that erasure, or your
own screen putting it back), call `core.Untrash(ctx, kind, id)` so the bin stops offering it; Untrash never deletes
anything. On the wire, `Trash` is `PUT /api/rest/v1/plugin-trash/{kind}/{id}` with `{"name": "SUMMER10",
"expires_after_seconds": 86400, "request_id": "…", "restore_effect": "money"}` — the request id is the hook call you are
handling (`CallOf`), which Core uses to record who deleted it and whether the assistant asked; `restore_effect` is
`"none"` for none, and a body without it is read as money — and `Untrash` is `DELETE` on the same path.

`nildatest.NewTrash()` is a fake of the bin's routes that answers as Core does (403 without the capability, 422 for an
item Core would refuse) and drives your hooks the way Core does:

```go
bin := nildatest.NewTrash()
core, _, srv := bin.Core("shop", "trash", "admin_page")
defer srv.Close()
// ... delete a discount through your own code ...
items := bin.Items("shop")                                     // what the site's bin would list
err := bin.Restore(ctx, "shop", plugin.HandleHook, items[0]) // your refusal, in your words, or nil
err = bin.Purge(ctx, "shop", plugin.HandleHook, items[0])
```

This is in plugin-sdk v0.46.0 and later and needs a Core that knows the `trash` capability; an older Core refuses it at
install.

### Which media you show (`media.usage`)

Core keeps a where-used index of the site's media — which page, post, setting or template shows which picture — and it
reads Core's own records, never yours. A shop that keeps its product photos as Core media ids in its own tables was
invisible to it: the library's delete, "make private", focus point and alt text (and the assistant's `media_delete`,
`media_set_private`, `media_set_focus` and `media_alt_set`) treated a photo a live product shows as unused. So Core asks
you. Subscribe the hook (the grant is `media.read`, not `hooks`) and route it with `DispatchMediaUsage`:

```go
return nilda.InitResult{Hooks: []string{nilda.MediaUsageHook}}, nil
```

```go
func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
	if out, handled, err := nilda.DispatchMediaUsage(ctx, hook, payload, p.mediaUsage); handled {
		return out, err
	}
	// … your own hooks
}

func (p *Plugin) mediaUsage(ctx context.Context, req nilda.MediaUsageRequest) (nilda.MediaUsageResult, error) {
	var res nilda.MediaUsageResult
	for _, pr := range p.productsShowing(ctx, req.MediaIDs) { // your own tables
		res.Uses = append(res.Uses, nilda.MediaUse{MediaID: pr.PhotoID, Kind: "product", ID: pr.ID, Name: pr.Title, Live: pr.OnSale})
	}
	return res, nil
}
```

Before it changes pictures, Core sends their ids — at most `nilda.MaxMediaUsageIDs` (100) a call — as a
`MediaUsageRequest`, and reads back a `MediaUsageResult`, one `MediaUse` per record of yours that shows one of them:

```json
{ "media_ids": ["0b5c…", "7e21…"] }
```

```json
{ "uses": [{ "media_id": "0b5c…", "kind": "product", "id": "p-7", "name": "Vase", "live": true }] }
```

- **Any use makes the picture in use.** Core refuses to delete it or make it private, as it does for a picture one of its
  own pages shows, and names the use. A draft is a use too: deleting its photo would break it the day it goes live.
- **A live use** (`live`: visitors see it now — a product on sale) also makes Core ask the owner before a re-crop (a new
  focus point) or a new alt text changes what that place shows. A use that is not live is not asked about for those.
- **Not answering fails closed.** A plugin that subscribed and then errors, times out or crashes makes Core refuse the
  change and name the plugin: "I could not ask" is not "nothing uses it". Answer from your own tables, quickly, and
  return an error only when you truly cannot tell. A picture you do not use you leave out; `{"uses": []}` is "none of
  these".

`DispatchMediaUsage` refuses a request of more than 100 ids, drops any use whose `media_id` was not asked (you answer for
your own records, never claim another plugin's or Core's media), and cuts each `name` to `nilda.MaxMediaUseNameBytes`
(200 bytes) at a character boundary. Core asks only a plugin that lists `nilda.MediaUsageHook` in `InitResult.Hooks` and
holds `media.read`. This is in plugin-sdk v0.86.0 and later and needs a Core that asks it; an older Core never
calls the hook and its where-used index still misses your records.

### What the site's plan allows you (`limits`, `PlanLimit`)

On Nilda Cloud a plan sets numbers as well as features — Free has 5 pages, Basic 2 languages. A plugin of Nilda's own
company can have numbers of its own that a plan sets: a shop's products, a calendar's resources. Declare each one in
plugin.json, and read it back from the site's plan with `PlanLimit`; **your plugin enforces it**, the way Core
enforces its own.

```json
"limits": [
  { "name": "products", "label": "Products", "unit": "count" }
]
```

```go
limit, limited, err := core.API().PlanLimit(ctx, "products") // no capability needed
if err == nil && limited && productCount >= limit {
    return errors.New("this site's plan includes " + strconv.FormatInt(limit, 10) + " products, and they are all in use")
}
```

A name is a lowercase letter, then up to 47 lowercase letters, digits or underscores; a label 1–80 characters; a unit
`count` or `words`. The marketplace reads them out of your package at submission and refuses a package that declares
one twice or with no label. On Nilda Cloud's Plans screen the operator sets each one per plan — only for a plan that
includes your plugin — under `<your plugin key>.<name>`, and the site's licence carries it. **`limited` false is no
limit**: a self-hosted site, a plan that sets none, and a Core older than v0.11.0 (which answers the route 404, read as
no limit) all answer it, so a plugin built on this release runs unchanged everywhere. Core names the plugin from its
token, never from the request, so you can only read your own.

This is plugin-sdk v0.11.0.

### Reading your licence and going live (`Licence`, `BindLicence`)

**EXPERIMENTAL** until the shop's live gate ships green on it; the names may still change.

A plugin of Nilda's own company can sell a paid edition — a shop's live checkout. The licence for it reaches the site
only inside the site's signed licence, under your plugin's slug (its key with `_` written `-`), and Core judges it: the
signature, the domain, a revocation, a clock set back, the dates. `Licence` reads your own entry — Core names you from
your token, never from the request — and needs no capability:

```go
lic, err := core.API().Licence(ctx) // GET /plugin-licence
if err != nil || !lic.TakesRealMoney() {
    // test mode only: a licence that could not be read is never read as licensed
}
```

| `lic.State` (`LicenceState`) | When | `TakesRealMoney()` |
|---|---|---|
| `LicenceNone` | the site holds no licence for you, or it cannot be believed, or Core is older than the route | no |
| `LicenceTrial` / `LicenceActive` | before `PaidUntil` (or with no end), with / without `Trial` | yes |
| `LicenceGrace` | from `PaidUntil` until `LiveUntil` — still live while the owner renews | yes |
| `LicenceLapsed` | from `LiveUntil` on | no |

`LicenceStates()` lists them; a state this release does not know takes no money. **The dates count too, on your
process's clock:** a trial, active or grace licence takes no money from its `LiveUntil` on (from `PaidUntil` when Core
gave no `LiveUntil`) — the state is Core's judgement when you read it, and a licence kept from `Init` outlives it, so
read it again rather than keep one. `Source` is `plan` (a Nilda Cloud
plan that includes the plugin), `purchase` or `trial`; `PaidUntil` and `LiveUntil` are the zero `time.Time` when there
is no end; `Quantity` is how many were bought for an edition sold per location (0 otherwise). **A Core older than the
route answers 404, read as `LicenceNone` with no error**, so a plugin built on this release runs unchanged there and
simply holds no licence. **Any other error answers `LicenceNone` AND the error**, so a gate that only checks
`TakesRealMoney()` already fails closed.

A SELF-HOSTED site going live asks for the licence the owner's nilda.dev account bought — on the owner's press of "go
live", never on its own:

```go
res, err := core.API().BindLicence(ctx) // POST /plugin-licence/bind
switch {
case err != nil:
    // the call did not complete (nilda.dev did not answer, an older Core): not bound — say so, let them try again
case res.Bound:
    // the site holds it now; res.Licence is what Licence() reads from here on
default:
    // res.Reason, one of BindReasons(), says why — in your words, in the site's language
}
```

| `res.Reason` | Meaning |
|---|---|
| `BindReasonNoneFree` (`none_free`) | every licence the account bought is held by another of its sites (freed on nilda.dev), or none was bought |
| `BindReasonNotConnected` (`not_connected`) | the site is not connected to a nilda.dev account |
| `BindReasonHosted` (`hosted`) | a Nilda Cloud site — its plugin licences arrive with its own licence; nothing is asked |
| `BindReasonNoSiteLicenceLeft` (`no_site_licence_left`) | every Nilda Plus licence of the account is held by its other sites |
| `BindReasonAddressNotActivatable` (`address_not_activatable`) | the site's address is a development or private one |
| `BindReasonAccountBlocked` (`account_blocked`) | the account is blocked and its sites run free |

`BindResult.Reason` is set exactly when `Bound` is false. Asking again from the site that holds the licence changes
nothing; Core audits every bind. Both calls are nil-safe like the rest of `*API`. The routes, names, states and reasons
are Core's (`internal/pluginlimits/licence.go`, `internal/license/pluginlicence.go`, SPEC_99 §6.2) and
`licence_test.go` holds them to Core's source.

In a test, `nildatest.NewLicence()` is the site's side: `Set` the licence Core would judge, `BindGrants` /
`BindRefuses(reason)` / `BindFails` what a bind answers (refused `none_free` until you say), `Binds()` how many reached
Core, `Licence()` what the site holds now.

This is plugin-sdk v0.58.0 and needs Core with the plugin-licence routes (core #227).

### Contributing a way to sign in (`auth_provider`)

Declare the method in `plugin.json`:

```json
{
  "capabilities": ["auth_provider", "admin_page"],
  "admin_pages": [{
    "key": "connection", "label": "Connection", "kind": "settings",
    "fields": [
      { "key": "issuer",        "label": "Issuer URL", "type": "text", "required": true },
      { "key": "client_id",     "label": "Client ID",  "type": "text", "required": true },
      { "key": "client_secret", "label": "Client secret", "type": "text", "secret": true }
    ]
  }],
  "auth_providers": [{
    "key": "sso", "label": "Single sign-on", "flow": "oidc",
    "issuer_setting": "connection.issuer",
    "client_id_setting": "connection.client_id",
    "groups_claim": "groups"
  }]
}
```

**`issuer_setting` and `client_id_setting` are required on the `oidc` flow, and it is worth being clear
about why.** Core verifies the ID token itself, so it needs the issuer and the audience — and taking either
from your ANSWER would mean the party being verified chose its own verifier. Taking them from your
admin-page settings is different in kind: those values live in Core's settings store and only an
administrator can write them. **You declare where the owner types it; the owner supplies what.** Name a
field that does not exist and the plugin is refused at install, with the field named.

And write three methods. The SDK's OIDC client does discovery, the authorization URL and the code exchange,
so what is left is the part that is genuinely yours — a `nilda.AuthProvider`:

```go
func main() { nilda.ServeAuthProvider(&Plugin{}) }

type Plugin struct{ client *nilda.OIDCClient }

func (p *Plugin) Describe(ctx context.Context, core *nilda.Core) []nilda.AuthProviderStatus {
	p.client = nilda.NewOIDCClient(core.Setting("issuer"), core.Setting("client_id"), core.Setting("client_secret"))
	ready, why := p.client.Ready(ctx)
	return []nilda.AuthProviderStatus{{Key: "sso", Ready: ready, UnreadyReason: why}}
}

func (p *Plugin) Start(ctx context.Context, core *nilda.Core, req nilda.AuthStartRequest) (string, error) {
	return p.client.AuthorizeURL(ctx, req)
}

func (p *Plugin) Complete(ctx context.Context, core *nilda.Core, req nilda.AuthCompleteRequest) (nilda.AuthAssertion, error) {
	return p.client.Exchange(ctx, req) // returns the RAW id_token; Core verifies it
}
```

**You return an assertion. Core decides what follows.** You never mint a session, never name a Nilda user,
never set a role, and never check the `state`: `auth.start` hands you the one Core minted, to put in the
authorization URL, and Core checks it when the browser comes back — `auth.complete` does not carry it. The
reason is arithmetic rather than distrust: a plugin that
could say "this person is the owner" would be a takeover primitive guarded by one capability string.

**On the `oidc` flow you hand over the identity provider's own signed token**, and Core verifies it against
the keys that provider publishes — signature, issuer, audience, expiry, and the nonce Core minted. Do not
parse it yourself and do not copy claims out of it into the assertion's attribute fields: a claim you copied
is a claim Core would have to take your word for, and handing over the token is precisely so it does not
have to. You could not forge it if you wanted to, which is a better property than a promise.

**`flow: "oauth2"` is for a provider with no ID token** — GitHub is the usual example. You return the
attributes you fetched, Core cannot check them, and a new site therefore trusts them for nothing: that
provider signs in somebody who has already linked it by hand from their account page, and nobody else. The
site owner raises that deliberately, per plugin, after reading what it means.

**`Describe` is how an unconfigured plugin stays honest.** Answer `Ready: false` with a reason written for
the SITE OWNER and your button does not appear at all — a button that always fails reads to a visitor as
"this site is broken", not "this plugin has no API key yet". Pair it with an `admin_page` so there is
somewhere to type the issuer and the client secret.

**Your provider's name is not yours to choose.** Core namespaces your provider key with your plugin key, so
two plugins can both offer "sso" and neither can read the other's identities — and no plugin can name itself
`google` and inherit the accounts somebody already linked.

**Where you may send a browser is bounded.** On `oidc` it is whatever host the issuer's own discovery
document names as its authorization endpoint; on `oauth2` it is your manifest's `network` list. Anything
else is refused and the person lands back on the login page. The start endpoint is public and
unauthenticated, so an unchecked answer would be an open redirect wearing the site's domain.

**The issuer is https.** `NewOIDCClient` refuses an issuer, a token endpoint or an authorization endpoint that is not
`https://` — the token endpoint receives the client secret, the code and the PKCE verifier — except on a loopback host
(`localhost`, `127.0.0.1`, `::1`), for a provider on your own machine and for tests. `Ready` says so to the owner.

**Reaching your identity provider.** On the `oidc` flow, declare no host in `network` for it: Nilda's egress
proxy allows the host of the issuer URL the site owner typed in the setting `issuer_setting` names — you
cannot name it in advance, because it is different at every company that installs you. That is the issuer's
host and nothing more, so a provider whose token endpoint lives on another host needs that host in
`network`. On `oauth2` there is no issuer setting, and every host the plugin calls is a `network` entry.

**Serving a route?** Register your handlers with `core.Route("/thing")`, not the bare path. Nilda proxies
your declared prefix and forwards the WHOLE path, so a handler at `"/thing"` never sees a request for
`"/sso/thing"`. And if a MACHINE posts to it — an identity provider's logout notice, a payment callback —
declare it in `webhook_paths`, or Nilda refuses it with 403 for want of a CSRF token no external system can
send. On a declared webhook path Nilda tells you nothing about who called: that is what makes exempting it
safe, and it means those handlers must not depend on the caller's identity.

**Making your own outbound calls?** The egress proxy allows a host only if YOUR manifest declared it, so it
has to know who is calling — and Core tells it: the proxy address it puts in `HTTPS_PROXY` carries your
plugin key as its user name, so any client that takes its proxy from the environment, a bare
`&http.Client{}` included, is identified on every request and on the CONNECT that opens a TLS tunnel.
`nilda.HTTPClient(...)` and `nilda.NewTransport(...)` add the key as a header as well, and `HTTPClient` sets
a timeout; `NewOIDCClient` uses them. A request that names no plugin at all — a client pointed at the proxy
by hand with neither that user name nor the header — is answered `407 Proxy Authentication Required` with a
Basic challenge, so a client that sends proxy credentials only when challenged sends the key then.

### Signing somebody out when your directory says they are gone

```go
// on your own route, after validating the provider's back-channel logout token
n, err := core.RevokeIdentity(ctx, "sso", claims.Subject, "back-channel logout from "+claims.Issuer)
```

You cannot sign anybody IN through this door — that is the whole shape above. You can sign somebody OUT,
and the asymmetry is deliberate: **never mint, may revoke.** Creating authority has to be Core's; destroying
it is safe to delegate, because the worst a hostile plugin does with it is log people out.

It is also what makes SSO mean what it promises. Somebody leaves the company, the directory disables them,
and your logout endpoint hears about it — this is how their session here ends in the same second rather than
at whatever hour it happened to expire. Nothing that only runs at sign-in can do that.

`provider` is your LOCAL key; Core namespaces it, so you can only ever revoke identities you own. Zero
sessions ended is not an error — the person may simply not have been signed in.

### Changing your storage between versions

Your schema evolves without you. Declare the new column in `plugin.json` and it arrives on update —
additively and idempotently, with an existing row picking up the declared default. Same for a new table and
a new index. You write no DDL, and you could not if you wanted to: Core owns the schema, which is what stops
a plugin from dropping the site owner's orders.

What Core cannot decide for you is the DATA. That is what these are for:

```go
func (p *Shop) Init(ctx context.Context, core *nilda.Core) (nilda.InitResult, error) {
	if core.IsFirstRun() {
		p.seedDefaultCategories(ctx) // first ever start — not on an upgrade, or it overwrites their edits
	}
	if core.UpgradedFrom("1.0.0", "1.0.1") {
		p.fillPriceNumFromPrice(ctx) // once, against the shape those versions actually had
	}
	return nilda.InitResult{}, nil
}
```

`IsFirstRun` is also true on a **reinstall** — an uninstall keeps your tables and every row, and the new install
starts from no version — so seed with `INSERT … ON CONFLICT DO NOTHING`, never by overwriting.

`UpgradedFrom` is exact-match on purpose rather than a range: a data step is written against a specific
shape, and "anything before 1.1" quietly includes versions that never existed and shapes you never shipped.
For work that is safe to repeat and cheap to check — re-registering a webhook with a provider, warming a
cache — `core.IsUpgrade(currentVersion)` is true on any start that follows a different version.

**It runs once, nearly — write it so a second run changes nothing.** Core records your version only after
your Init RETURNS, so a plugin the supervisor restarts after a crash is told it is running the version it
already initialised at. If your Init fails, the record is not written and the step runs again next time —
which is the direction you want, because half-finished is the one state you cannot detect from inside. And
if your Init succeeded but Core could not write the record, the plugin stays up and the step runs again on
its next start, over data it already moved: "fill `price_num` where it is still empty" survives that,
"multiply every price by 100" does not.

**What you cannot do:** drop a column, retype one, drop a table. Declare a new table, move the rows with the
DML you already have, and stop writing to the old one.

### Your strings in your users' languages

Core translates its own chrome — the sidebar, the buttons, the dates, the empty states — and it cannot
translate yours. Ship them yourself, keyed by the English you declared:

```json
{
  "translations": {
    "fa": {
      "Orders": "سفارش‌ها",
      "Order": "شماره",
      "Customer": "مشتری",
      "Refund": "بازپرداخت",
      "The money goes back to the customer.": "پول به مشتری برمی‌گردد."
    },
    "de": { "Orders": "Bestellungen", "Refund": "Erstatten" }
  }
}
```

Keyed by the SOURCE TEXT, which is how the admin's own catalogue works: a string you did not translate falls
back to what you wrote — never to a blank, never to a key — and one entry covers that string everywhere it
appears (a page label, a column heading, a button, a field's help).

It applies to every string in your section: the plugin's name in the sidebar, page labels and help, field
labels, placeholders, help and choice labels, column headings, action labels and their confirmations.

What it never touches is a KEY. Your action still arrives as `refund` whatever language the owner reads it
in, the stored value of a choice is still the declared one, and your section's place in the sidebar is keyed
by your plugin key — so a translated name cannot scatter somebody's arrangement.

Bounded, because an admin's browser receives its own language's table with your section on every admin page load
(Core sends that one language, never the others): 12 languages, 3000 strings each, 500 characters a string, source
or translation — 768 KiB a language, and 3 MiB for all of them together as stored. The string bound is counted in
characters, not bytes: it is the longest text a page declares (a field's `help`), so whatever fits there fits its
translation, a Persian or Arabic one as much as an English one. The 768 KiB and the 3 MiB (four times the largest plugin measured, Core #455) are counted in bytes,
where a Persian or Arabic letter takes two. Past any of those the package is refused at install rather than quietly truncated.

### Words you draw or send yourself: `translations/<lang>.json` (v0.91.0)

`translations` above is how CORE translates your admin. What your plugin draws or sends itself — a storefront, a
checkout's answer, a payer's page, a mail's default words — it translates itself, and every plugin does it the same
way: one JSON file per language beside plugin.json, keyed by NAME, never by sentence.

```
translations/en.json   {"checkout.payment_declined": "Your payment was declined.", "admin.orders": "Orders"}
translations/de.json   {"checkout.payment_declined": "Ihre Zahlung wurde abgelehnt.", "admin.orders": "Bestellungen"}
```

```go
//go:embed translations/*.json
var translationFiles embed.FS

var words = nilda.MustLoadWords(translationFiles, nilda.WordsDir)

func declined(locale string) string { return words.T(locale, "checkout.payment_declined", nil) }
```

- **A key is a name**: lowercase words joined by dots (`checkout.payment_declined`), at most 128 characters. Go names
  only keys; the sentences live in the files. en.json is the source: every key starts there, and every other language is
  held to it. Rewording the English never orphans its translations, and a translator edits files only. A file's name is
  a lowercase language tag (`de`, `pt-br`, `es-419`, `zh-hant`); at most `nilda.MaxWordsLanguages` files, English and
  regional files included.
- **`words.T(locale, key, args)`** reads the exact language (`zh-hant-tw`), then each shorter tag (`zh-hant`, `zh`),
  then the next tag of a browser's list (`it-CH, de;q=0.9` reads German when there is no Italian; a tag it refuses,
  `q=0`, is skipped), then English, then the key itself — never blank. It takes a tag in any case (`pt-BR`, `de_AT`). `{name}` holes are filled from `args` in
  one pass (a nil value as nothing); a mail's Liquid (`{{ name }}`, `{% if %}`) is left as written.
  **`words.Language(locale)`** is the language a page for that locale is in — the first of those languages whose file
  holds every key English has, else English. Put it in `<html lang>`, so a screen reader reads English words as English
  when the payer's language has no file, or only a few words of its own.
- **Holes have one shape per namespace.** A word you draw holds `{name}` (lowercase letters, digits, underscores); a
  mail's words hold Core's Liquid only (`{{ order_number }}`), since Core's mail prints `{name}` as written; an admin
  label holds no hole at all, since Core looks it up by its exact English. Any other brace (`{orderRef}`, `{ ref }`) is
  no hole and the check below names it — except CSS inside a mail's `<style>` block.
- **`"admin."` keys are what Core draws for you.** plugin.json's `translations` block is GENERATED from them alone,
  keyed by the English as Core looks a label up (`words.ManifestTranslations`), for the base languages Core reads labels
  by (`de`, not `de-at`: a regional file's admin words need their base file, or they never reach plugin.json).
  plugin.json shows that English (a page's label), or your Go writes it as `words.English("admin.…")` (a notice Core
  translates). Reword an admin label in en.json and plugin.json together: Core matches the two by that text. A text Core
  would refuse there — past 500 characters, or with a hidden character such as a direction mark or a soft hyphen (a
  joiner inside a Persian word is fine) — is an error. Every other key's words never reach plugin.json, so a storefront
  word can differ from an admin label with the same English ("Open" the button, "Open" the status).
- **`"mail.<template>.subject"`, `.text` and `.html`** are a declared mail's default words, generated into its
  `email_templates` entry (`words.EmailDefaults`); Core's Liquid (`{{ order_number }}`) is copied untouched. A subject is
  at most 200 characters.
- **`words.InEveryLanguage(key)`** is a key in every language, for a field of the contract that is itself a
  per-language map (`PaymentMethod.TestHint`).
- **Build a sentence per case, never a code into a sentence.** "This payment is already {status}" writes `resolved`
  onto a Persian page; `"checkout.already." + status`, one whole sentence per status, does not. A key built at run time
  is listed by its prefix in `DynamicPrefixes`, below — `_examples/gateway` does exactly this.
- **Plural forms are not in this version.** A language holds the keys English holds, no more; say a count the way
  every language can ("Items: {count}").
- **Hold them with one test**: `nildatest.CheckWords(t, nildatest.WordsCheck{})` fails on
  - a key missing in any of the six languages Nilda ships (`nilda.ShippedLanguages()`); and in EVERY file it loads, a
    key English lacks, a translation equal to the English (`SameAsEnglish` lets a brand pass: `"shop.brand"` in every
    language, `"de:shop.cart"` in German only; a text that is only holes and tags needs no listing), a placeholder lost,
    a brace that is no hole or a hole of the wrong namespace, a mail subject past 200 characters;
  - a key Go names that en.json lacks — a literal, or a constant declared at the top of a file of the same package
    (never a variable, never a name a function declares, its parameters included) — at `T`, `English`,
    `InEveryLanguage`, `HasKey` and each wrapper of yours named in `KeyFuncs` (`{"say": 1}`: the key is `say`'s second
    argument, counted from 0). With `WordsVars` empty a call of those names counts on any receiver, so
    `cfg.HasKey("database.url")` reads as a key; set `WordsVars: []string{"words"}` and only calls on that variable
    (`words.T`, `p.words.T`) count;
  - dead words: a key no Go string literal equals (a constant counts), unless it is under one of `DynamicPrefixes`; an
    admin key whose English plugin.json does not show and no Go literal names; a mail key whose template plugin.json
    does not declare;
  - a mail whose subject and text the words own and whose `html` in plugin.json they do not: that html is older
    words every HTML mail client shows — add `mail.<template>.html`, or remove the html by hand;
  - a plugin.json whose `translations` or mail `defaults` are not what the files generate. `NILDA_UPDATE_WORDS=1`
    writes each generated entry where it is, or after the last of its object, in the file's own indentation and line
    ends — the order of your entries, every other byte and a mail's fields the SDK does not know all stay, so one
    changed label is one changed line. It never deletes an entry: one the files do not generate fails the check, naming
    it, unless its language is in `KeepTranslations` with a reason — `"en"` for raw choice values mapped to their
    English labels, `"*"` while a plugin moves its labels into the files in slices (a kept entry whose English plugin.json
    no longer shows and no Go literal holds is logged, so it is found once the language is no longer kept);
  - Core's bounds on the block (twelve languages, an empty one counted; 3,000 strings, 768 KiB each; 3 MiB in all), and a
    member named twice in one object anywhere in plugin.json (Core reads the last; the check cannot tell which you meant);
  - a string or rune literal in non-test Go holding Arabic-script letters — the cell of a translation hardcoded in Go
    (`ScriptAllowed` names a file that may, with its reason: a language's own name in a picker).

  `_examples/gateway` is a plugin that does all of it.
- The rest of `*nilda.Words` (the type `nilda.Words`): `Exact(lang, key)` reads one language with no fallback,
  `HasKey`, `Keys`, `KeysIn(lang)` and `Languages` list what is there. `nilda.LoadWords` is `MustLoadWords` answering
  the error instead of panicking; `nilda.ValidWordsKey` is a key's shape; `nilda.WordsPlaceholders` is a text's holes,
  as the check compares them.

**This differs from Core's own catalogues by design.** Core keys its catalogues by the English sentence; a plugin keys by
name. plugin.json's `translations` stays keyed by English because that is how Core looks a label up — and the part the
files generate is never written by hand. **What no scan can tell** is English a buyer reads from English the model or the
owner reads: an ability's description, a log line and an error for the owner stay English in Go, and nothing mechanical
can say that a sentence written into a buyer's page in Go should have been a key; nor can it follow a key through a
variable into a function `KeyFuncs` does not name. Those are the author's.

**You ship no JavaScript into the admin.** You declare; Core draws the controls. Every other CMS extends its
admin by injecting code — a WordPress plugin enqueues a script, a Strapi plugin ships React — and pays for it
with a panel a bad plugin can break, in a page that holds an administrator's session. A Nilda plugin is a
separate process behind gRPC with no route to the browser at all, and the admin's CSP refuses third-party
script. The trade is honest: you can build what `SettingFieldTypes()` expresses and nothing else. If you need
a canvas, serve it from your own `route` and link to it.

**A `secret` field is Core's to keep.** It is encrypted at rest, never sent to the browser, never exported,
never logged. The screen learns only that a value is configured. YOU get the plaintext at Init, which is the
right way round — the process calling the gateway needs the key, the browser never does. Do not store
credentials in your own tables: encryption is not your job, and if two hundred authors each solve it, some
number of them store a live payment key in plain text on somebody else's site.

**Settings arrive at Init and never change under you.** Core RESTARTS your plugin when they are saved, so you
can never be holding a credential the owner has already replaced. There is nothing to watch and no reload
callback to write.

**Who saves them.** A person who may configure your plugin, on your section of the admin — or the site's
assistant (`plugin_settings_set`), for a person who may configure your plugin and only after they approved the
change. Both go through the same save, so the same rules hold: only the fields you declared, a required field
never emptied, each field's own type. **A secret is a person's to type.** The assistant's call that gives a `secret`
field a value is refused, naming the field and your settings screen, which the assistant tells the person to open;
Core reads such a call as a credential, a person's own act, so no build, automation or connector grant runs it either.
A blank secret is not a value: a blank one keeps the value stored, as the screen's untouched box does. Instead of a value, the
call may name the field in `secrets_on_card` (the owner's D1 as amended 2026-12-10: the card is that person's screen).
Core then stages the change on a hand-off card that carries an input for each named secret, and only the person's tap
applies it, with what they typed, through the same save. The model never supplies the value and never reads it. That
reading of a call is Core's `secret_on_card` effect (`nilda.EffectSecretOnCard`), which a plugin never declares. A
value for a field whose effect is `delete_permanent` is refused the same way as a secret's, naming your screen:
deleting for good is a person's act. And a value
shaped like a known secret key, typed into a field that is not `secret`, is refused on either door, naming the field
and never the value — a plain field's value is shown back. A secret is never read back or repeated (Core #446).

**What the assistant reads.** `plugin_settings` shows the assistant — and so the AI provider behind it — every
field's current value, except a `secret` one, which it names and says only whether it is set. So `secret` is the
line between "a person may see it" and "the model sees it": a webhook URL with a token in it, or any other
credential, in a plain text field reaches the model. Mark it `secret`. A field with `Effect: nilda.EffectCredential` **must** be `secret` — the SDK refuses to marshal it
otherwise, as Core refuses the install. `FormField.Effect` follows the same rules (Core reads it in a follow-up unit). `Effect: nilda.EffectSignIn` has no such rule: a sign-in setting (an issuer, a client id) is a person's to change but its value stays visible to the assistant.

**Not configured is the first state every integration is in.** `HasSetting` before you do work that cannot
succeed without a value — a plugin that fails to start until it is configured cannot be configured, because
its section is only served while it is active.

### Saying something (`Log`)

No capability, no setup. Write `slog`, the standard library's logger:

```go
nilda.Log().Warn("upstream rejected the upload", "status", 502, "url", u)
// or, from a handler that already holds core:
core.Log().Info("indexed a page", "took_ms", 12)
```

The line arrives in **Core's** log on the site owner's server, at the level you chose, with your fields
intact, named after your plugin — filtered by the same level the rest of the site is. That is the whole
point: your plugin runs on machines you will never have access to, so the site owner reading their log is
how you find out what went wrong.

Do not use `fmt.Println`. **Stdout carries the go-plugin handshake**: a line printed before `Serve` has
written it — in `main`, in a package's `init` — is read as part of the handshake and the plugin does not
load. After the handshake go-plugin sends your stdout to Core over its stdio stream, and Core discards it:
it does not break anything, it goes nowhere. Anything you print to stderr without going through `Log()`
still reaches Core, but as an opaque line at debug, with no level and no fields.

Nothing is filtered inside your process, deliberately: Core applies the site's configured level. If both
ends filtered, an owner turning the level up to debug your plugin would still see nothing.

**A payment's tokens never reach the line.** `nilda.PaymentCredential`, `nilda.PaymentSaved`,
`nilda.PaymentSavedToken`, `nilda.PaymentForgetRequest` and `nilda.ClientAction` print as `[redacted]` through `fmt`,
and the logger writes them the same way at any depth — `core.Log().Debug("start", "req", in)` with a whole
`nilda.PaymentStartRequest` keeps the session's fields and drops the card's token and the client secret. Anything
else you log is written as it is: a token of your own (a processor's API key, a refresh token) is yours to leave out.

**Neither does your datastore password.** `core.DatastoreDSN` holds your Postgres role's password, and a `*nilda.Core`
printed or logged whole — `core.Log().Info("init", "core", core)`, `fmt.Printf("%+v", core)` — writes it as
`[redacted]`: `Core` has a `String`, a `GoString`, a `Format` that answers every verb with them, a `LogValue` (a group
of its plain fields) and a `MarshalJSON` of the same fields. The role, the host and the database stay readable; your
settings, your API token and the host connection are never written. The field itself is unchanged — `sql.Open` reads it
as before.
The same holds for `*nilda.API` (its token) and `*nilda.OIDCClient` (its client secret): each prints and logs as its
address, id and scopes, the secret `[redacted]`.

### What Core says about the call you are handling (`CallOf`, `EventOf`)

Beside a hook's name and payload, Core can say which request led to the call — and, for a call relayed by its
service desk from another plugin, the contract, the asking plugin and the caller's idempotency key:

```go
// Inside HandleHook, an ability's Run, or a provider method the SDK calls for a hook:
call := nilda.CallOf(ctx)
nilda.Log().Info("rating a parcel", "request_id", call.RequestID, "for", call.Caller)
// call.IdempotencyKey: a call repeated with the same key must have the effect of one.
```

`CallOf` returns a `CallInfo`. An event carries its CloudEvents 1.0 context the same way — `nilda.EventOf(ctx)`
inside `HandleEvent` returns an `EventInfo`: `ID`
(unique per event, and kept by a redelivery, so an id you have seen is a repeat to drop), `Source` (set by Core,
`/core` or `/plugins/<key>` — an emitter cannot claim another's), `Time`, `Subject` and `DataSchema`.

Every field is empty from a Core that does not fill it, and Core's own hooks carry no `Contract` or `Caller`. A
provider that must know which plugin asked — a shop deciding whether to trust an agent named in a checkout — reads
`Caller`. In a test that drives a provider method directly, `nilda.WithCallInfo(ctx, nilda.CallInfo{…})` sets what
`CallOf` answers (nildatest's service desk does it for you) — `nilda.CallInfo{CallerKind: nilda.CallerKindImporter}`
is what `CallerKind` then answers — and `Services.SetAgentTier` sets what `AgentTier` answers.
Neither says who the PERSON was (see abilities, above). Log `RequestID` beside your own lines: one search in the
owner's log then finds both halves of a failure.

**What you send back names the call too** (`CallHeader`, v0.56.0). Pass the call's `ctx` on, and every request
`core.API()` makes with it carries the call's `RequestID` on the header `CallHeader` (`X-Nilda-Call`), and every
`core.Emit` the same id in the event's gRPC metadata (key `x-nilda-call`: an HTTP header cannot mark an event, which
travels over gRPC). Core reads it to keep quiet what a plugin does while serving one of Core's own calls — an
importer writing a catalogue through your abilities does not set off the reactions an owner's own edit would. Nothing
to do but keep the `ctx`: a request made with `context.Background()`, or after the call returned, names nothing and is
treated as any other. It is a label, not a secret (like `X-Nilda-Plugin`), and is sent on every scheme. A Core that
does not read it ignores both.

### What Core sends you: its events, the storefront's wire, a kept-data export (v0.49.0)

**Core's own events.** Subscribe by name (the `events` capability, at `Init`): `nilda.EventContentCreated`,
`EventContentUpdated`, `EventContentPublished`, `EventContentUnpublished`, `EventContentTrashed`,
`EventContentRestored`, `EventContentDeleted`, `EventContentImported`, `EventFormSubmitted`, `EventFormSubscribe`,
`EventUserEmailVerified` and `EventUserErased` — the push half of a privacy erasure, whose subject is the erased
account: take out what you keep per account there instead of asking Core about every account on a schedule. Decode
the data into `nilda.CoreEventData` (`EntityID`, `EntityKind`, `OccurredAt`, and a content event's `Type` and `Slug`);
`EventOf(ctx).Subject` is the `EntityID` too. `docs/EVENTS.md` has the table.

**The storefront's wire.** Core's add-to-cart button POSTs a `nilda.AddToCartRequest` to your `AddToCart` endpoint:
the product, the quantity when the widget offers one, the variation answers, and the visit's `nilda.FirstTouch` (the
referring host, the landing path, the `utm_*` tags) while the visitor allows analytics. Answer a sold-out choice
with `nilda.CommerceOutOfStock(w, message)` (409, `{"code":"out_of_stock"}`), which opens the row's back-in-stock form;
send the shopper elsewhere from a fragment's form with the `nilda.CommerceRedirectHeader` header.

**A kept-data export.** Uninstalling a plugin keeps its schema, and the Plugins screen exports it as one JSON file. A
successor that takes such a file in decodes it as a `nilda.SchemaExport` of `nilda.TableExport`s: refuse it when
`Truncated` is set or `Skipped` names a table, read each row by `Columns`, and each value by its column's `Types`
entry (a uuid is its 16 bytes as an array, a time RFC 3339 text, a jsonb column its JSON value).

### Capability names and your admin's addresses (v0.49.0)

Each capability a manifest may declare has its constant — `nilda.CapKV`, `CapTrash`, `CapVisitorTools`,
`CapServiceConsumer`, … one per name Core registers — for `core.HasCapability(nilda.CapTrash)` and
`nildatest.New(key, nilda.CapKV, …)`. A mail to the owner links the page it is about with
`nilda.AdminPageURL(origin, pluginKey, page)`, or one record's form with `nilda.AdminFormURL(origin, pluginKey, page, id)`
(an empty id: the form for a new one).

### A content item's body, a page's layout, a locale's direction (v0.50.0)

**A body is a Lexical document.** Core refuses any other shape on a content write. Write plain words as one with
`nilda.TextBody(text)` (a paragraph per blank-line block, right to left when the words are), read a body back as plain
text with `nilda.BodyText(body)` (a heading, a list item, a quote each its own block; bold and links read as their
words), and check one before a write, or in a test, with `nilda.CheckBody(body)` — Core's own rule (`ErrNotABody`).

Words that come as HTML — an old shop's product description, a feed's article — become a body with
`nilda.HTMLBody(html, picture)` (v0.71.0): headings, paragraphs and line breaks, bold, italic, underline, strikethrough,
code, links (http, https, mailto, tel or a path on the site), bullet and numbered lists, quotes, code blocks, rules, tables
and pictures, in the node vocabulary Core's editor and renderer use. Text is only ever text on a text node. `picture`
answers each `nilda.HTMLImage` (its `Src`, `Alt` and `Class` — WordPress names its library file there, `wp-image-<id>`)
with the address of Core's own copy, or false: a body never names a file Core does not hold. What it could not carry comes
back in `nilda.HTMLBodyLeft` — the pictures not placed, and the kinds of markup left (`embed`, `form`, `script`,
`shortcode`) — for the plugin to tell its owner.

**A page's layout is a `nilda.LayoutTree`** — sections (`nilda.LayoutSection`) holding columns (`LayoutColumn`)
holding widgets (`LayoutWidget`), each a `nilda.LayoutNode` with its `ID`, `Widget` key and `Config`. The shop's widget
keys are constants — `nilda.WidgetProductLoop`, `WidgetCart`, `WidgetCheckout`, `WidgetAccount`, `WidgetAddToCart`,
`WidgetProductField`, `WidgetProductGallery`, `WidgetProductReviews`, `WidgetProductTerms`, `WidgetCartCount`,
`WidgetExpressCheckout` (the wallet buttons, v0.58.0) — beside
`WidgetButton` and `WidgetPostContent`; Core's `docs/WIDGET_REGISTRY.json` lists every widget and the fields its config
takes. A manifest's `templates[].tree` is the same tree.

**A locale's direction** is `nilda.LocaleDirection(locale)`, "rtl" or "ltr", read off the script the language is
written in as Core decides it — for a mail, a page or a PDF your plugin lays out itself.

### Core's resources, typed (v0.50.0)

Core's own REST resources have typed methods on `*nilda.API`, so a plugin reads and writes them without copying Core's
JSON. Each answers Core's `{"data": …}` unwrapped into structs carrying only fields Core's handlers really return
(`coreapi_test.go` holds every route, scope and field name to Core's source); a refusal is an `*nilda.APIError` as from
`JSON`. The capability each needs is the one whose scope Core checks on that route:

| Method | Route | Capability |
|---|---|---|
| `User(ctx, id)` → `nilda.User`; `Users(ctx, nilda.UserQuery{Role, Status, Limit, Offset})` → newest first | `GET /users/{id}`, `GET /users` | `users.read` |
| `Site(ctx)` → `nilda.Site` (`BaseURL`, `Locale`, `Timezone`, …) | `GET /site` | none |
| `PageBySlug(ctx, slug, contentType)` → `nilda.PublishedPage` (its `HeadMeta`, a `nilda.HeadMeta`, carries the `Canonical`) | `GET /pages/{slug}?type=` | none — published items only |
| `Breadcrumbs(ctx, contentID)` → `[]nilda.Crumb`, home first, the item last | `GET /breadcrumbs/{id}` | none |
| `ContentTerms(ctx, contentType, id)` → `map[string][]nilda.Term` by taxonomy key | `GET /content/{type}/{id}/terms` | `taxonomy.read` |
| `SetContentTerms(ctx, contentType, id, taxonomy, termIDs)` | `PUT /content/{type}/{id}/terms` | `taxonomy.write` |
| `TaxonomyTerms(ctx, taxonomy, nilda.Paging{Limit, Offset})` → `[]nilda.Term` by name | `GET /taxonomies/{key}/terms` | `taxonomy.read` |
| `CreateTerm(ctx, taxonomy, nilda.NewTerm{Name, Slug, ParentID, Description, …})` → `nilda.Term` | `POST /taxonomies/{key}/terms` | `taxonomy.write` |
| `TermContent(ctx, termID, nilda.TermContentQuery{Limit, Offset, IncludeChildren})` → `[]nilda.ContentRef`, total | `GET /terms/{id}/content` | `taxonomy.read` — published items only |
| `TermContents(ctx, termIDs, nilda.TermContentQuery{…})` → `map[string]nilda.TermContentPage` (`Total`, `Items`) by term id — each term's page, in one call per 100 ids | `GET /terms/content?ids=` | `taxonomy.read` — published items only; an unknown term is absent |
| `TermContentIDs(ctx, termID, nilda.TermContentIDsQuery{…})` → `nilda.TermContentIDs` (`IDs`, `Total`) — every id in one call, at most `MaxTermContentIDs` | `GET /terms/{id}/content-ids` | `taxonomy.read` — published items only; a Core without the route answers 404 |
| `Menus(ctx)` → `[]nilda.Menu`; `Menu(ctx, id)` → `nilda.MenuTree` (`Menu`, `Items []nilda.MenuItem`, nested) | `GET /menus`, `GET /menus/{id}` | `menus.read` |
| `CreateMenu(ctx, name, location)` → `nilda.Menu` | `POST /menus` | `menus.write` |
| `AddMenuItem(ctx, menuID, nilda.NewMenuItem{Type, Label, URL, ContentID, TermID, ParentID, …})` → `nilda.MenuItem` | `POST /menus/{id}/items` | `menus.write` |
| `HoldingPages(ctx, widget)` → `[]nilda.HoldingPage`, published first, at most 50 (30 asks a minute) | `GET /layouts/holding?widget=` | `content.read` |
| `SetLayout(ctx, contentType, id, tree, basedOn)` → `nilda.LayoutWrite` | `PUT /content/{type}/{id}/layout` | `content.write` |
| `PublishContent(ctx, contentType, id)` → `nilda.PublishResult` | `POST /content/{type}/{id}/publish` | `content.write` |
| `Media(ctx, id)` → `nilda.MediaItem`; `MediaFile(ctx, id)` → `*nilda.MediaBytes`, the bytes open with Core's headers; `OpenMediaFile(ctx, id, nilda.MediaOpen{…})` → the same, with a visitor's `Range` passed on | `GET /media/{id}`, then `GET /media/{id}/file` | `media.read` |
| `SetMediaPrivate(ctx, id, private)` → `nilda.MediaItem` | `PATCH /media/{id}` | `media.write` |
| `StartSiteAudit(ctx)` → `nilda.SiteAuditRun`; `SiteAuditRun(ctx, id)` → `nilda.SiteAuditRun` | `POST /site-audit/runs`, `GET /site-audit/runs/{id}` | `site_audit.read` — one run at a time: a second start answers the running one, or the snapshot still fresh (`NextStartAfter`) |
| `RenderPDF(ctx, html)` → `[]byte`, the PDF | `POST /render/pdf` | `render.pdf` — one attempt, no retry; bounded by `ctx`, not the client's 30 s |

**A site-audit run** is `nilda.SiteAuditRun{ID, Status, Snapshot, NextStartAfter}`: `Status` is `running`, `failed` or `done`,
and a done run carries `Snapshot` (`nilda.SiteAuditSnapshot`: `Lang`, `Site` (`nilda.SiteAuditSite`), `Pages`
(`nilda.SiteAuditPages` of `nilda.SiteAuditPage`) and `Sections`, a map of area to `nilda.SiteAuditSection`, whose
`Findings` are `nilda.SiteAuditFinding`). Poll `SiteAuditRun` until it is no longer `running`. A broken-link finding's
`PageWhere` says, per page URL in `URLs`, where on that page the link sits — "in the page body", "in the page layout" or
"in the custom field <key>", in the snapshot's `Lang` — so a fix can go to the right place; it names the field, never its
value, and a page missing from it was scanned before Core kept the source. A section with `Collecting`
false, `Unchecked` above zero or a nil `ScannedAt` measured less than its zero suggests: do not read it as all clear.

**`SetContentTerms` is the merge Core's PUT does not do.** Core's `PUT /content/{type}/{id}/terms` replaces an item's
terms across EVERY taxonomy, so sending only your taxonomy's ids takes off the categories and tags a person gave the item
in Core's editor. `SetContentTerms` reads the item's terms first and sends the other taxonomies' back with yours.

**A taxonomy's key has two spellings.** Your manifest declares it with underscores (`acme_shop_brand`), and Core stores a
slug of it (`acme-shop-brand`): each run of underscores a hyphen. Every answer — `ContentTerms`' map, `/taxonomies` — says
the stored one. `SetContentTerms` takes either; a Core older than the release that carries "a taxonomy answers to its declared
key" finds the terms (`TaxonomyTerms`, `CreateTerm`) by the stored one only, so send that while you support such a Core.

**A menu's location** is one of `nilda.MenuLocationPrimary`, `MenuLocationFooter`, `MenuLocationMobile`,
`MenuLocationSocial` (Core's list; another saves and is drawn nowhere). An entry's `Type` is `nilda.MenuItemURL`,
`MenuItemContent`, `MenuItemTerm`, `MenuItemHome` or `MenuItemLabel`, and the field it names is required.

**A layout write** answers where it went: `nilda.LayoutWrittenToPage`, or `LayoutWrittenToWorkingVersion` for a live
page, whose working version holds it until it is published. Pass the answer's `LastEditedAt` as the next write's
`basedOn`, and a page somebody edited meanwhile is a 409 (`APIError.Conflict`) instead of a write over theirs.

**An account's status** is `nilda.UserStatusActive`, `UserStatusPending`, `UserStatusSuspended` or `UserStatusBanned`;
`EmailVerifiedAt` is nil until the account confirmed its address.

**Every field Core sends is carried.** A typed struct holds each field Core's handler writes, not a chosen few:
`TestTheTypedShapesCarryEverythingCoreSends` fails when Core adds one the SDK does not read. So `nilda.User` carries the
author profile (`Bio`, `AuthorSlug`, `ProfilePublic`, `JobTitle`, `Location`, `Pronouns`, `Website`) and
`AvatarMediaID`; `nilda.Term` and `NewTerm` an `ImageMediaID` (and `NewTerm` its `Meta`); `nilda.MenuItem` and
`NewMenuItem` a `Badge`, `Icon`, `IconActive`, `CSSClass` and `Locale` (and `NewMenuItem` `LabelOverride`);
`nilda.HoldingPage` `FrontPage` — pass over the home when you look for your widget's own page; and `nilda.MediaItem`
its `Tags`, folder, focal point, `SrcSet`, `Blurhash`, `DominantColor`, the upload's size before Core's cap, and the
`Placeholder` and `DownloadOnly` flags, its own `Title`, `Caption` and `Description`, and its `Parent` (a
`nilda.MediaParent`: the content item it was uploaded to, its title blank where you may not read it or it is trashed). Not yet carried, each a nested shape of Core's that needs its own type: a menu
entry's `mega` panel and `visibility` rules, and a media item's `derivatives`, `credit` and `ai_generated` record. A
user's `social_links` is left out on purpose: Core sends it as base64.

**A media file.** `MediaFile` reads the item, then the original bytes through the API's own file route
(`GET /media/{id}/file`) with your token. What it answers is a `nilda.MediaBytes`: the open bytes (read, then `Close`),
the `Item`, the `ContentType` and `Size` Core served, and its `Disposition` — always `attachment` with the file's name.
A plugin that hands the file on to its own visitor (a paid download) copies those three headers.

**A download that can go on (`OpenMediaFile`, from v0.95.0).** A big file on a poor line is cut sooner or later, and a
browser asks for the rest with `Range` and `If-Range`. `OpenMediaFile` passes both on to Core, and `MediaFile` is it with
none:

```go
f, err := core.API().OpenMediaFile(r.Context(), id, nilda.MediaOpen{
	Range: r.Header.Get("Range"), IfRange: r.Header.Get("If-Range")})
var refused *nilda.APIError
if errors.As(err, &refused) && refused.Status == http.StatusRequestedRangeNotSatisfiable {
	w.Header().Set("Content-Range", refused.ContentRange) // "bytes */<size>": where the file ends
	w.WriteHeader(refused.Status)
	return
}
// … any other err; then:
defer f.Close()
_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
for name, v := range map[string]string{"Content-Type": f.ContentType, "Content-Disposition": f.Disposition,
	"ETag": f.ETag, "Accept-Ranges": f.AcceptRanges, "Content-Range": f.ContentRange} {
	if v != "" {
		w.Header().Set(name, v)
	}
}
if f.Size >= 0 {
	w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
}
w.WriteHeader(f.Status) // 200, or 206 for a part: never the one the request hoped for
_, err = io.Copy(w, f)
```

- **Answer `f.Status`, not the request.** Core serves one range; it answers a list of ranges, another unit, or an `If-Range`
  that names a file changed since with the WHOLE file. `f.Offset` is where the bytes start and `f.Total` the whole file's
  length, whichever part this is — what a plugin that counts downloads counts by.
- **What bounds the read** is your `ctx` (its deadline, or the visitor leaving), 30 seconds for the answer to start, and
  `MediaOpen.IdleTimeout`: how long Core may send nothing while you wait for a byte (`nilda.DefaultMediaIdleTimeout`, one
  minute; below 0 is none). Never a total. A visitor who reads slowly does not count against it. A silence fails the read
  with `nilda.ErrMediaStalled`, and what was read before is good.
- **A visitor who stops reading** is Core's to cut: its server drops a connection that takes nothing for a minute, and
  your `r.Context()` ends with it. A server you run without Core's proxy in front bounds its own writes.

**A file you sell is private.** A library file is public: anyone holding `/api/v1/media/{id}/file` opens it, no sign-in,
because that is how a page shows a picture. So before you deliver a file for money, `SetMediaPrivate(ctx, id, true)`:
Core then answers "not found" on the public address (every size of it), and only `MediaFile` (a plugin with
`media.read`) and staff in the library open it. Core refuses to make private a file a page, a post or a setting
shows — it would break them — with a 422 that names them; ask the owner to upload a copy for the sale.

**In a test**, `nildatest.NewSite()` serves all of these from memory as Core answers them — the full-replace PUT, the 403
for a scope your capabilities lack, the 422 for a body `nilda.CheckBody` refuses or a tree that is not one, the 409 for a
stale `basedOn` — plus the content routes a plugin makes its pages with (`POST/GET/PATCH/DELETE /content/{type}/{id}`,
`/publish` and `/translations/{lang}`), whose versions, statuses, excerpts and dates move as Core's do: a `PATCH` with a stale
`version`, or with none on an item edited before, is the 409 it is on a site. `AddPage` over an id the site has is somebody
else's edit of that item, so a test can hand your plugin a stale version: `p, _ := site.Page(id)`, change `p`, `site.AddPage(p)`.
`(*nildatest.Site).Core(key, grants...)` builds the Core; set it up with `SetSite`, `AddUser`, `RemoveUser`,
`AddPage` (a `nildatest.SitePage`), `AddTaxonomy`, `AddTerm`, `FileUnder`, `AddMenu`, `AddMenuItem`, `SetMediaFile`
and `FailNext(status)`, and read what your plugin did with `Page(id)`, `Layout(id)`, `Terms(id)` and
`MenuItems(location)`. Its `/reference` routes answer from its own `(*nildatest.Site).Reference()` — a `nildatest.Reference`, set
with `SetSeller`, `SetPrivacyPolicy`, `SetEUVATRates`, `SetExchangeRates`, `SetTaxTable` and `Down` — so a plugin that
reads both Core's resources and its reference data runs against one fake Core; a new site answers that it publishes no
imprint and no privacy policy, as Core does.

### Service contracts (`Contracts`, `ContractNamed`)

What one kind of plugin promises another through Core — a payment gateway to the shop today; a carrier, a
catalogue for a feed next — is a **contract**, shipped with this SDK as a file: `contracts/<name>/v<major>/contract.json`.
Each `ServiceContract` lists its methods, and each `ContractMethod` says who answers it (`provider`, or for a
method riding one of Core's hooks also `consumer`),
its time budget, whether an error from it is a failure or an answer (`retry_class`), what Core does when a provider
fails (`fallback`: `skip`, `block` or `cached`), whether a repeat is safe (`idempotent`), how the site's assistant may
use it (`agent`: a tool of class `read`, `write` or `destructive`, or `none` with the reason and the owner's other
door), and the JSON Schema (2020-12) of its request and answer.

```go
pay, _ := nilda.ContractNamed("payments/v1")
start, _ := pay.Method("start")
if err := start.ValidateOutput(answer); err != nil {
    nilda.Log().Warn("this answer would be refused", "error", err)
}
```

Core checks every request and every answer against the same file (`Contracts()` is what it reads), so a plugin in
any language is held to one shape. Within a major version a contract only grows: a schema never closes an object,
so a field one side adds is not refused by the other. `payments/v1` describes the payment hooks above, unchanged on
the wire; its methods are not tools, because the owner's doors onto payments are Core's own payment tools.

### Answering and asking other plugins (`provides`, `requires`, `uses`)

A method with no hook of Core's own is **relayed**: one plugin asks, Core checks, every plugin that provides the
contract answers, Core checks again. The two never call each other. `docs/SERVICES.md` is the whole story; in short:

```json
{ "capabilities": ["service_provider"], "provides": ["shipping.carrier/v1"] }
{ "capabilities": ["service_consumer"], "uses": ["shipping.carrier/v1"] }
```

- **`provides`** (with `service_provider`): implement `nilda.ServiceProvider` — `Serve` hands each call to your
  method already checked against the contract, and checks your answer before it leaves. Core subscribes you from the
  manifest; list no hook.
- **`requires`** (with `service_consumer`): your plugin cannot work without it. Core will not switch you on until an
  active plugin provides it, and will not switch off the last provider while you are on.
- **`uses`** (with `service_consumer`): you call it when a provider is there; until then the method's `fallback`
  answers. Installing never waits for either.

A consumer calls with `core.API().Services().Call(ctx, contract, method, input, nilda.ServiceCallOptions{})` and gets
every provider's answer, with the ones that missed named — a provider that timed out is a result, not an error.
Your token carries `use:<contract>` for each contract you require or use, and Core refuses any other with a 403.
An update that adds a contract waits for the owner's yes, like a new capability. In tests, `nildatest.NewServices()`
is the desk in memory, and `nilda.RegisterContractForTest` stands up a contract this SDK does not carry yet.

The names: a provider returns `ServiceMethod`s, most easily with `nilda.Serves(contract, method, fn)` for typed input
and output; an author routing by hand uses `DispatchServiceHook`, `ServiceHook` and `SplitServiceHook` (the hook is
`svc:<contract>.<method>`). A consumer's `Call` returns a `ServiceResult` — its `ServiceAnswer`s (`Decode` reads one)
and its `ServiceMiss`es. `ParseContract` reads and checks a contract file this SDK does not ship. A method a contract marks for
the assistant is the tool `ContractToolName(contract, method)` — `shipping.carrier.v1.rates`; a contract's
`AssistantTools` lists them.

**Write commands and experimental contracts** (v0.58.0, `docs/WRITE_COMMANDS.md`). A method by which a plugin changes a
record its provider keeps carries a `write` part — `ContractWrite{Record, Undo, Emits}` — and keeps the write rules: one
write per idempotency key for as long as the record lives, never skipped, its answer a `WriteAnswer` (`record_id`,
`already`), an undo method whose request is an `UndoInput` (`record_id`), the writing plugin kept on the record, and an
event once committed. A contract with `"status": "experimental"` (`ServiceContract.Experimental`, `ContractExperimental`,
`ContractStable`) is published but outside the v1 no-breaking promise until its first plugin ships green on it.

### Shipping carriers (`shipping.carrier/v1`)

The first contract on the desk: a carrier plugin — the merchant's own Sendcloud, Shippo or carrier account — and the
shop. `docs/SHIPPING.md` is the whole of it; `_examples/carrier` is a working one to copy.

- **A carrier** implements `Carrier` (`DescribeCarrier`, `Rates`, `CreateLabel`, `VoidLabel`) and, optionally,
  `CarrierTracker` and `CarrierDocuments`, and returns `CarrierMethods(c)` from `ServiceMethods`. The shapes:
  `CarrierDescription` of `CarrierService`s; `RatesRequest` (an origin and destination `ShipAddress`, `Parcel`s,
  optional `Customs` of `CustomsItem`s) answered by `RatesResult` of `CarrierRate`s; `LabelRequest` answered by
  `LabelResult` with `DocumentRef`s (`DocumentData` makes one from bytes); `VoidRequest` / `VoidResult`;
  `TrackRequest` / `TrackResult` of `TrackEvent`s; `DocumentsRequest` / `DocumentsResult`. Each has `Validate`.
- **The shop** calls `Services.ShippingRates` (every carrier's `CarrierRatesAnswer`, the ones that missed named),
  `CreateShippingLabel`, `VoidShippingLabel`, `TrackShipment` and `ShippingDocuments`.
- **A carrier's "no" is a result**: a status and a failure code (`CarrierNoService`, `CarrierUnavailable`, …), never an
  error; a `Rates` past its 4 seconds answers `unavailable` by itself.
- **A paperless return** (v0.58.0, EXPERIMENTAL): a `LabelRequest` with `Return` and `Paperless` asks a service listing
  `CarrierSupportPaperlessReturns` for a return the buyer needs no printer for; the label comes back with a
  `LabelResult.DropOffCode` to show at the drop-off point and/or a `return_qr` document. `LabelResult.ValidateFor(req)`
  refuses both on a label not asked as a return (`CarrierMethods` and `CreateShippingLabel` run it).
- **Service points** (v0.58.0, EXPERIMENTAL): a service listing `CarrierSupportServicePoints` delivers to a point the buyer
  chooses; its carrier implements `CarrierServicePoints` (`ServicePoints`: a `ServicePointsRequest` answered by a
  `ServicePointsResult` of `ServicePoint`s with `ServicePointHours`, at most `MaxServicePoints`, `DefaultServicePoints`
  when no limit is asked). The shop sets `RatesRequest.ServicePoints` to be offered rates with `NeedsServicePoint`, asks
  `Services.ShippingServicePoints` of that rate's carrier, and sends the choice as `LabelRequest.ServicePoint` (a
  `ChosenServicePoint`); a label that does not fit its service is `rejected`, `CarrierInvalidServicePoint`. Since v0.98.0
  (EXPERIMENTAL) `Customs` may say `IncotermDDP` and carry a `CustomsTaxNumber`; a service files them only when its
  `CarrierService.FilesDDP` and `FilesTaxNumber` say so, and a label on terms it does not file is never bought
  (`docs/SHIPPING.md`, Customs).

### Reading another platform's site (`site.reader/v1`, experimental)

A plugin that READS a platform — a WordPress export file or a live WordPress first, later Shopify, Wix, Squarespace — provides
`site.reader/v1` (`nilda.ContractSiteReader`; the full description is `docs/SITE_READER.md`). **Only Core's importer asks it**, one named
provider, fallback `block`; every method is agent class `none`. The plugin answers in pieces of the neutral model in package
`siteimport`; Core checks, caps and cleans every piece and does the writing.

- `sources` (`SiteReaderSourcesRequest` → `SiteReaderSourcesAnswer`: a `SiteReaderSource` per platform, each with its `SiteReaderField`s and
  `SiteReaderChoice`s) — what the owner fills in; Core draws it.
- `start` (`SiteReaderStartRequest` → `SiteReaderStartAnswer`) — begin one read; the same idempotency key returns the same read.
- `feed` (`SiteReaderFeedRequest` → `SiteReaderFeedAnswer`) — the uploaded file, in order, in chunks of at most `SiteReaderChunkMax`.
- `next` (`SiteReaderNextRequest` → `SiteReaderPiece`, with `SiteReaderProgress` and `SiteReaderLoss`es as codes with data) — the piece with
  this sequence number; a repeat returns the same piece; after a restart the error is `SiteReaderRestarted`, never "last".
- `cancel` (`SiteReaderCancelRequest` → `SiteReaderCancelAnswer`) — stop and drop what the plugin holds.

Bounds: `SiteReaderPieceMax`, `SiteReaderElementMax`, `SiteReaderIdleMinutes`; the snapshot version is `SiteReaderSnapshotVersion`; the kinds
are `SiteSourceFile`, `SiteSourceLive` and `SiteFieldText`, `SiteFieldURL`, `SiteFieldSecret`, `SiteFieldFile`, `SiteFieldChoice`.

### A plugin's own fields in the shop (`shop.attributes/v1`, `shop.attribute.values/v1`, experimental)

Door D2 (`docs/ATTRIBUTES.md` is the whole of it; `shopattributes.go`). A plugin that asks the buyer something at checkout
or on the product page, keeps a value on a product or a customer, or suggests addresses PROVIDES `shop.attributes/v1`
(`nilda.ContractShopAttributes`) and the shop draws, checks, keeps and copies the values into the order; the plugin reads
and writes its own through the shop's `shop.attribute.values/v1` (`nilda.ContractShopAttributeValues`), write commands on
door D0. Both experimental, every method agent class `none`.

- The plugin implements `AttributeProvider` (`DescribeAttributes` → an `AttributeDescription` of `AttributeField`s, each
  with `AttributeChoice`s), `AttributeValidator` when its description `validates` (`AttributeValidateRequest` of
  `AttributeBasketLine`s and `AttributeValue`s → `AttributeValidateAnswer` of `AttributeError`s; its `when_unanswered`,
  `AttributeBlock` or `AttributeAllow`, is what the shop does when it does not answer), and `AddressSuggester` when it
  suggests (`AddressSuggestRequest` → `AddressSuggestAnswer` of `AddressSuggestion`s; `AddressResolveRequest` →
  `AddressResolveAnswer`). `AttributeMethods` answers the contract and checks every answer; `Serve` finds it by itself.
- A field's type is one of `AttributeFieldTypes()` — form types every screen and the owner's app already draw; its label
  is per language, picked by `LabelIn`; `AttributeField.CheckValue` is the one rule for a value (an `AttributeValueError`
  with a code the shop words); `AttributeField.FormField` is it in the `PageForm` vocabulary; `AttributeInputName` names
  its input on the shop's pages.
- **A field filled in from the buyer's browser** (`AttributeField.Remembered`, v0.98.0; ATTRIBUTES.md §3a): once the visitor
  agreed on your page, `RememberAttribute` keeps the value in a first-party cookie named by `AttributeCookieName`, for at most
  `MaxAttributeRemembered`; the shop draws the checkout with what `RememberedAttribute` answers, where the buyer sees it and can
  clear it; `ForgetAttribute` takes it back.
- The shop implements `AttributeValuesProvider` (`AttributeValuesMethods`): `values.get` (`AttributeValuesRequest` of an
  `AttributeTarget` → `AttributeValuesAnswer`), `value.set` (`AttributeSetRequest`) and `value.undo` (`UndoInput`), each
  answering an `AttributeWriteAnswer` — the record, or `refused` with a code: a refusal is a result, never an error.
- The shop asks with `Services.AttributeFields` (an `AttributeFieldsAnswer` per plugin), `Services.ValidateAttributes`,
  `Services.SuggestAddresses` and `Services.ResolveAddress`, bounding its address proxy per visitor with an
  `AddressSuggestLimiter` (`NewAddressSuggestLimiter`, `ErrAddressSuggestLimited`); the plugin with
  `Services.AttributeValuesOf`, `Services.SetAttribute` and `Services.UndoAttribute`.
- Test against `nildatest.AttributeShop` (`NewAttributeShop`): it places orders by the shop's rules and keeps the
  snapshot, answers the write commands, and proxies addresses bounded.

### The shop's order events (`shop.events/v1`, experimental)

Door D1 (`docs/SHOP_EVENTS.md` is the whole of it; `shopevents.go`). The shop emits five events (`ShopEventTypes()`:
`EventShopOrderPlaced`, `EventShopOrderPaid`, `EventShopOrderCancelled`, `EventShopOrderRefunded`,
`EventShopOrderFulfilled`), each a `ShopOrderEvent` with its `event_id`, `sequence`, the order's money net of tax in its
currency, its `ShopEventLine`s and the visitor's `ConsentSnapshot` copied when the order was placed. Agent class `none`.

- A subscriber decodes with `DecodeShopOrderEvent`, asks `ConsentSnapshot.AdUserDataGranted()` /
  `AdStorageGranted()` before anything personal or advertising leaves (unknown is no; `NotToldConsent` is all unknown;
  the shop copies `VisitorConsent(r)` — Core's word on a write, source `ConsentFromCore` — at placement),
  and catches up with `Services.ShopEvents` (`ShopEventsRequest` → `ShopEventsAnswer`, `ValidateFor`).
- The shop implements `ShopEventsProvider`; `ShopEventsMethods` answers `events.read` and checks every page; `Serve`
  finds it by itself.
- `ad_identifiers.get`: the shop answers an order's buyer email HASHED by a network's rule (`HashEmailForAds`,
  `AdEmailSchemes()`: `AdEmailSHA256`, `AdEmailGoogle`) only when its consent says `ad_user_data` granted —
  `AdIdentifiersRequest` → `AdIdentifiersAnswer` (`Validate`), `AdIdentifiersProvider` / `AdIdentifiersMethods` for the
  shop, `Services.AdIdentifiers` for an ad plugin (SHOP_EVENTS.md §6). From v0.90.0 an allowed answer also carries the
  browser the order was placed from, unhashed — `client_user_agent`, `client_ip_address`, `event_source_url`, and with
  `ad_storage` granted too the networks' cookies `fbp`, `fbc`, `ttp`, `ttclid`, `epik` — held to their shapes by
  `ValidateAdBrowser` and kept by the shop at most `AdBrowserKept` (SHOP_EVENTS.md §7).
- Test against `nildatest.ShopEvents` (`NewShopEvents`): it records events as the shop would, delivers them to your
  `HandleEvent`, and answers the read.

### The shop's issued documents (`shop.invoices/v1`, experimental)

`docs/SHOP_INVOICES.md` is the whole of it (`shopinvoices.go`). For a plugin that sends the shop's invoices electronically
or books them. The shop emits one event per issued document (`ShopInvoiceEventTypes()`, one per kind: `ShopInvoiceEventOf`),
each a `ShopInvoiceEvent` with nobody's name in it: decode it with `DecodeShopInvoiceEvent` (the shop builds it with
`ShopInvoiceEventFor`). The shop implements `ShopInvoicesProvider`; `ShopInvoicesMethods` answers, and `Serve` finds it by
itself:

- `invoice.get`: `ShopInvoiceRequest` → `ShopInvoiceAnswer`, one `ShopInvoice`. Ask with `Services.ShopInvoice`.
- `invoices.list`: `ShopInvoicesRequest` → `ShopInvoicesAnswer`, the documents issued between two days. Ask with
  `Services.ShopInvoices` until `Next` is empty.
- `invoices.totals`: `ShopInvoicesTotalsRequest` → `ShopInvoicesTotalsAnswer`, what the documents of a period add up to, a
  `ShopInvoicesTotal` per kind and currency. Ask with `Services.ShopInvoicesTotals`; `SumShopInvoices` adds up what you read.
- `issued.read`: `ShopIssuedRequest` → `ShopIssuedAnswer`, the documents after a sequence, with the buyers'
  emails only `WithContact`. Ask with `Services.ShopInvoicesIssued`.
- `einvoice_status.set`: `EInvoiceStatusRequest` → `EInvoiceStatusAnswer`, where the electronic copy stands (`EInvoiceStatus`,
  one of `EInvoiceStates()`; what may follow what is `EInvoiceMayFollow`). Tell it with `Services.SetEInvoiceStatus`, always
  `pending` before sending.

A `ShopInvoice` has a `ShopInvoiceSeller` (with a `ShopInvoicePayTo` while it is unpaid), a `ShopInvoiceBuyer`, each with a
`ShopInvoiceAddress`, its `ShopInvoiceLine`s, a `ShopInvoiceTax` per category, reason and rate (`SumInvoiceTax`; a reason's
category is `TaxCategoryOf`), a `ShopInvoiceNationalVAT` when its currency is not the seller's own, the `ShopInvoiceAmends` it
is about, a `ShopInvoiceCorrected` on a correction, and the order's `ShopInvoicePayment`s. Test against
`nildatest.ShopInvoices` (`NewShopInvoices`).

**An invoice for a deposit** (v0.98.0) is answered only to a request `WithDeposits`: the kinds `deposit` and `deposit_credit`
(`ShopDepositKind`), and on the order's invoice a `ShopInvoiceDeposit` for each it takes off. Their events are
`ShopDepositEventTypes()`, apart from `ShopInvoiceEventTypes()`. A plugin that books or declares VAT asks, and adds up
`ShopInvoice.TaxDue()`: without it a deposit's VAT is booked when the goods go, not when the money came.

### An order's sales tax, worked out by a tax service (`tax.provider/v1` and `shop.tax/v1`, experimental)

`docs/TAX_PROVIDER.md` is the whole of it (`taxprovider.go`, `shoptax.go`). The plugin that connects a tax service implements
`TaxProvider`, for places in `TaxProviderCountries()`; `TaxProviderMethods` answers and `Serve` finds it by itself: `describe`
(`TaxProviderDescription` of `TaxPlace`s), `quote` (`TaxQuoteRequest` of `TaxQuoteLine`s and `TaxQuoteFee`s to a `TaxAddress` →
`TaxQuoteResult` of `TaxedItem`s, each of `TaxPart`s, within `TaxQuoteBudget`), `commit` (`TaxCommitRequest`) and `reverse`
(`TaxReverseRequest` of `TaxReversedItem`s), both answered with a `TaxRecordResult` whose refusal is one of
`TaxRecordCodes()`. The shop asks with `Services.TaxProviders` (a `TaxProviderAnswer` each), `Services.QuoteTax`,
`Services.CommitTax` and `Services.ReverseTax`: a provider that does not answer is `TaxUnavailable` or `TaxNotNow`, never a
zero. The other way, the shop implements `ShopTaxProvider` (`ShopTaxMethods`) and a plugin reads `Services.SalesByRegion`
(`RegionSalesRequest` → `RegionSalesAnswer` of `RegionSales`): sums by region and month, nothing of a buyer. Test against
`nildatest.StubTax` (`NewStubTax`) and `nildatest.ShopTax`.

### The shop's money movements (`shop.ledger/v1`, experimental)

`docs/SHOP_LEDGER.md` is the whole of it (`shopledger.go`). For a plugin that keeps books: every payment, refund, chargeback
and voucher movement as a `ShopLedgerFact` that never changes, on the day it happened. The shop implements
`ShopLedgerProvider`; `ShopLedgerMethods` answers, and `Serve` finds it by itself:

- `facts.read`: `ShopLedgerReadRequest` → `ShopLedgerFacts`, what came after a sequence. Ask with `Services.ShopLedger`.
- `facts.list`: `ShopLedgerListRequest` → `ShopLedgerFacts`, a period's. Ask with `Services.ShopLedgerPeriod` while `More` is
  true.
- `facts.totals`: `ShopLedgerTotalsRequest` → `ShopLedgerTotalsAnswer`. Ask with `Services.ShopLedgerSums` and compare with
  `SumShopLedger` of what you read: a `ShopLedgerTotal` per currency, kind and gateway, both in `SortShopLedgerTotals`' order.

`Complete` false means some movements are not told yet: do not close a period on it. `LedgerDirectionOf` is the way a kind goes.

### The shop's marketing consent (`shop.marketing/v1`, experimental)

`docs/SHOP_MARKETING.md` is the whole of it (`shopmarketing.go`). The shop implements `MarketingProvider`;
`MarketingMethods` answers `contacts.list` (`MarketingContactsRequest` → `MarketingContactsAnswer` of `MarketingContact`s,
each in one of `MarketingStates()`, paged by `MarketingCursor`), `contact.resolve` (`MarketingResolveRequest` →
`MarketingResolveAnswer`), `consent.withdraw` (`MarketingWithdrawRequest` with one of `MarketingWithdrawReasons()` →
`MarketingWithdrawAnswer`; a FINAL write: no undo) and `order.contact` (`MarketingOrderContactRequest` →
`MarketingOrderContactAnswer`). `Serve` finds it by itself. A marketing plugin asks with `Services.MarketingContacts`,
`Services.ResolveMarketingContact`, `Services.WithdrawMarketingConsent` (always with a key derived from what the withdrawal
is) and `Services.MarketingOrderContact`, and decodes the shop's consent event with `DecodeMarketingConsentChanged`
(`MarketingConsentChanged`). Test against `nildatest.ShopMarketing` (`NewShopMarketing`).

Beside it, Core's suppression list (`marketing_suppressions`, from v0.90.0; SHOP_MARKETING.md §5):
`Core.MarketingSuppressions` reads it after a cursor (`MarketingSuppressionsPage` of `MarketingSuppression`s, each with
one of `SuppressionReasons()`, `Lifted` when it lifts an unsubscribe), `Core.SuppressMarketing` adds to it (`SuppressResult`), and
`Core.LiftMarketingSuppression` lifts a person's own unsubscribe once they consented again later (`LiftResult`; at most
`MaxLiftsPerDay` in any 24 hours, past it HTTP 429 with `SuppressionLiftLimitCode`). Core
tells each change with `EventEmailSuppressed`, never with the address. Test against `nildatest.Suppressions`
(`NewSuppressions`).

### Lines somebody else makes and sends (`shop.fulfilment/v1`, experimental)

`docs/SHOP_FULFILMENT.md` is the whole of it (`shopfulfilment.go`). The shop implements `FulfilmentProvider`;
`FulfilmentMethods` answers `item.assign` (`FulfilmentAssignRequest`), `product.put` (`FulfilmentProduct` of
`FulfilmentVariant`s, each with its `FulfilmentMoney` cost → `FulfilmentProductAnswer` of `FulfilmentProductItem`s),
`handovers.list` (`FulfilmentListRequest` → `FulfilmentList` of `FulfilmentTask`s), `handover.get` (`FulfilmentGetRequest` →
`FulfilmentGetAnswer`, a `FulfilmentHandover` of `FulfilmentLine`s), `handover.report` (`FulfilmentReportRequest`, one of
`FulfilmentStates()`, with one of `FulfilmentCodes()` when it must say why; a FINAL write: no undo), `parcel.add`
(`FulfilmentParcel` of `FulfilmentParcelLine`s) and the undos `item.unassign`, `product.remove` and `parcel.void`; a write
answers a `FulfilmentWriteAnswer`, whose `Refused` is one of `FulfilmentRefusals()`. `Serve` finds it by itself. The plugin
that connects a supplier asks with `Services.AssignFulfilmentItem`, `UnassignFulfilmentItem`, `PutFulfilmentProduct`,
`RemoveFulfilmentProduct`, `FulfilmentHandovers`, `FulfilmentHandover`, `ReportFulfilment`, `AddFulfilmentParcel` and
`VoidFulfilmentParcel`, and decodes the shop's "look now" with `DecodeFulfilmentRequested` (`FulfilmentRequested`). Test
against `nildatest.FulfilmentShop` (`NewFulfilmentShop`).

### Sales made on a marketplace (`shop.channels/v1`, experimental)

`docs/SHOP_CHANNELS.md` is the whole of it (`shopchannels.go`). The shop implements `ChannelShop`; `ChannelMethods`
answers `stock.get` (`ChannelStockRequest` → `ChannelStockAnswer` of `ChannelStock`), `stock.hold` (`ChannelHoldRequest` of
`ChannelQuantity`s → `ChannelHoldAnswer`; its undo `stock.release`), `order.record` (`ChannelOrder` of `ChannelLine`s →
`ChannelOrderAnswer`), `order.get` (`ChannelOrderGetRequest` → `ChannelOrderGetAnswer`, a `ChannelOrderState` of
`ChannelOrderLine`s and `ChannelParcel`s), `order.ship` (`ChannelShipment`), `order.cancel` (`ChannelCancellation`),
`order.refund` (`ChannelRefund` of `ChannelRefundLine`s; `order.ship`, `order.cancel` and a parcel name units as
`ChannelParcelLine`s), `order.notice` (`ChannelNotice`) and `buyers.forget` (`ChannelForgetRequest` →
`ChannelForgetAnswer`, `Services.ForgetChannelBuyers`); `order.ship`, `order.cancel`, `order.refund`, `order.notice` and
`stock.release` answer a `ChannelWriteAnswer`, and a `Refused` is one of `ChannelRefusals()`. `Serve` finds it by itself. A marketplace plugin asks
with `Services.ChannelStock`, `HoldChannelStock`, `ReleaseChannelStock`, `RecordChannelOrder`, `ChannelOrderState`,
`ShipChannelOrder`, `CancelChannelOrder`, `RefundChannelOrder` and `NoteChannelOrder`; each makes its write's key itself.
`ship_to.email` is always empty. Test against `nildatest.ChannelShop` (`NewChannelShop`).

### Customer groups, member prices and members-only products (`shop.groups/v1`, experimental)

`docs/SHOP_GROUPS.md` is the whole of it (`shopgroups.go`). The shop implements `GroupsProvider`; `GroupsMethods` answers
the contract and Serve finds it. A memberships plugin writes with `Services.SetCustomerGroup`, `SetGroupMember` and
`SetProductAccess`, takes back with `RemoveCustomerGroup`, `EndGroupMember` and `RemoveProductAccess`, and reads what the
shop holds with `CustomerGroups`. A member always has an end (at most 31 days ahead, written again before then) and a lock
stays when the plugin is gone.

The requests are `GroupRequest` (with its `GroupPrice` rows, at most `MaxGroupPrices`, a name of at most `MaxGroupName`),
`GroupMemberRequest` (its `ValidUntil` at most `MaxGroupMemberAhead` ahead), `GroupMemberEndRequest` and
`ProductAccessRequest` (at most `MaxAccessGroup` groups); each write answers a `GroupWriteAnswer`, whose `Refused` is one of
`GroupRefusals()`. `CustomerGroups` asks with a `GroupsReadRequest` and answers a `GroupsReadAnswer` of `GroupHeld` and
`ProductAccessHeld`. On the storefront an item a viewer may see and not buy is drawn from its `CommerceMembersOnly`.

### What a rewards plugin gives a buyer (`shop.rewards/v1`, experimental)

`docs/SHOP_REWARDS.md` is the whole of it (`shoprewards.go`). The shop implements `RewardsProvider`; `RewardsMethods`
answers `credit.issue` (`RewardCreditRequest`), `credit.undo` and `discount.undo` (`UndoInput`), `discount.issue`
(`RewardDiscountRequest`) — each answering a `RewardWriteAnswer`, the record or `refused` with one of `RewardRefusals()` —
and `issued.get` (`RewardIssuedRequest` → `RewardIssuedAnswer` with a `RewardIssued`). A loyalty plugin asks with
`Services.IssueStoreCredit`, `Services.IssueRewardDiscount` and `Services.UndoReward`, always with a key derived from what
the reward is for. `ShopOrder.CustomerUserID` names the buyer's account.

### Priced options and buyer-chosen amounts (`shop.options/v1`, experimental, v0.89.0)

`docs/SHOP_OPTIONS.md` is the whole of it (`shopoptions.go`). An options plugin writes `OptionGroup`s (a `choice` group of
`OptionChoice`s with a price per unit and a least and most number of picks, or a `text` group) onto a product with
`Services.SetProductOptions` (an `OptionsSetRequest`), takes one back with `Services.UndoProductOptions` and reads its own
with `Services.ProductOptionsOf` (an `OptionsGetRequest` → `OptionsGetAnswer`); every write answers an
`OptionsWriteAnswer`, the record or `refused` with one of `OptionsRefusals()`. The shop implements `OptionsProvider`;
`OptionsMethods` answers it. The buyer's picks travel as `BasketChoices` (`AddToCartRequest.Choices`) and are read by the
one rule both sides run, `ProductOptions.Pick` over the product's `ProductOptionGroup`s, answering `PickedOptions` (each a
`PickedOption` of `PickedChoice`s) or an `*OptionPickError`; a refused add is answered with `CommerceChoiceRefusal`. A
widget draws an item's choices from `CommerceEndpoints.ItemOptions`: an `ItemOptionsAnswer` of `ShownOptionGroup`s and
`ShownOptionChoice`s, read with `DecodeItemOptionsAnswer`, and a `ShownChosenAmount`. A variant whose amount is the
buyer's carries a `ChosenAmount` (`DefaultChosenAmount`, `Check` → `*ChosenAmountError`); what a buyer typed is read with
`ParseBuyerAmount`, which refuses rather than rounds. The order keeps each line's picks as `OrderLineOption`s of
`OrderLineChoice`s on `ShopOrderLine.Options`; a choice may be picked several times up to its `MaxQty`, each unit
counted and priced. For checkout extras, D2's description offers items at checkout (`AttributeLineOffer`, with
`PresetsPercent` computed by `ChosenAmount.Percent`) and its validate request names the order it is for, the delivery
chosen (`AttributeDelivery`), each item's lines bought with choices (`AttributeChosenLine`) and the offer an item came
from (`OfferedBy`), and the subscription period it pays for (`OrderLineSubscription`, ORDERS.md). `nildatest.OptionsShop` is the shop in memory;
`nildatest.OptionsConformance` holds a shop's provider to the contract.

### Subscriptions sold and renewed by the shop (`shop.subscriptions/v1`, experimental)

`docs/SHOP_SUBSCRIPTIONS.md` is the whole of it (`shopsubscriptions.go`), doors D3 and D9. The shop implements
`SubscriptionsProvider`; `SubscriptionsMethods` answers `plan.set` (`SubscriptionPlanRequest` with a
`SubscriptionPricing` and its `SubscriptionCycles`), `plan.undo`, `renewal.undo` and `agreement.resume` (`UndoInput`), `agreement.stop`
(`SubscriptionStopRequest`) — each a `SubscriptionWriteAnswer` — `agreements.get` (`SubscriptionAgreementRequest` →
`SubscriptionAgreementAnswer`), `agreements.list` (`SubscriptionAgreementsRequest` → `SubscriptionAgreementsAnswer`), and
`renewal.place` (`SubscriptionRenewalRequest` with optional `SubscriptionRenewalLine`s → `SubscriptionRenewalAnswer`); and
`renewal.quote` (`SubscriptionQuoteRequest` → `SubscriptionQuoteAnswer`). An
agreement is a `SubscriptionAgreement` of `SubscriptionLine`s at the price locked at sign-up, its `SubscriptionMethod`'s
label (never its id) and its `SubscriptionCycle`s. A cycle's `LateMoney` (`SubscriptionLateMoney`, v0.99.0; nil when none) is money that arrived on its order after the order
was closed, whatever `Status` says: show it, or the buyer who paid an old page is told only "cancelled". `EventRenewalLateMoney`
says when to read it again. Refusals are `SubscriptionRefusals()`; events `SubscriptionEvents()`.
A subscriptions plugin places a cycle with `Services.PlaceRenewal`. A shop that also implements `SubscriptionLinksProvider` (v0.69.0)
answers the buyer's two links — `renewal.pay_link` (`SubscriptionPayLinkRequest`) and `method.update_link`
(`SubscriptionMethodLinkRequest`), each a `SubscriptionLinkAnswer` — which a subscriptions plugin asks with
`Services.RenewalPayLink` and `Services.MethodUpdateLink`. One that implements `SubscriptionAddressProvider` (v0.100.0) answers
`address.update_link` (`SubscriptionAddressLinkRequest`), where the buyer changes a running agreement's address; a plugin asks with
`Services.AddressUpdateLink`. What the buyer agreed a renewal may come to is `SubscriptionQuoteAnswer.BuyerAgreed`
(`SubscriptionBuyerAgreed`).

### Another plugin's section on the buyer's account page (`shop.account.sections/v1`, experimental)

`docs/SHOP_ACCOUNT_SECTIONS.md` is the whole of it (`shopaccountsections.go`). A plugin with a section implements
`AccountSectionsProvider`; `AccountSectionsMethods` answers `sections.describe` (an `AccountSectionsRequest` naming the site's account page) with an
`AccountSectionsAnswer` of
`AccountSection`s (key, label per language, its own path, a position hint), each held by `ValidAccountSectionPath`. The
section's own route reads the buyer from `CurrentUser` and answers with `WriteAccountSection` (or sets
`AccountSectionHeaders` itself); its links are `AccountSectionHref`, its id on the page `AccountSectionID`, and a mailed link that opens the account page at the section
`AccountSectionPageURL`. The shop reads
every provider's with `Services.AccountSections` (or `AccountSectionsFrom`) into an `AccountSectionsResult` of
`ProvidedAccountSection`s, each path held by `UnderRoutePrefix` to the `ServiceAnswer.RoutePrefix` Core stamped.
`nildatest.Services.RoutePrefix` gives a test provider its prefix.

### Core's doors for an import plugin (`/plugin-import`, v0.71.0)

A plugin holding `import` reaches Core's import doors through the typed client (`pluginimport.go`; Core's
`internal/pluginimport`), and nothing broader: `api.LookupImported(ctx, source, ids)` answers what an earlier import of the
site made of each id, one `ImportFound` per id in order (its `Kind` — content, term, media, menu or menu_item — and Core's
`TargetID`); `api.AddImportRedirects(ctx, rules)` writes `ImportRedirect`s (old path → a page of this site, 301) and answers an
`ImportRedirectResult` per rule — `Written` with the `ID` that takes it back, left as it was (already there, or an address the
site serves), or `Refused` (`from_not_local`, `to_not_local`: a redirect never leaves the site); `api.RemoveImportRedirects(ctx, removals)`
takes back `ImportRedirectRemoval`s only while each is still exactly the rule written; `api.ImportCheckpoint(ctx, reason)`
asks for the site's safety copy (`ImportSafetyCopy`) and an error means none was made — do not start. Each call carries 1
to `MaxImportBatch` ids or rules (a reason at most `MaxImportReason` characters), and an answer that is not one result per one
asked is `ErrImportAnswer`. `nildatest.NewImports()` fakes the doors as Core answers them — `Map` what an earlier import made,
`Serve` an address the site serves, then read `Redirects`, `Checkpoints` and `Lookups`, or `RefuseCheckpoints`; `Core` gives
a plugin its own Core over them, `Handler` serves them beside other fakes.

### An old shop written into the shop by an import plugin (`shop.import/v1`, experimental)

`docs/SHOP_IMPORT.md` is the whole of it (`shopimport.go`), door D10. The shop implements `ShopImportProvider`;
`ShopImportMethods` answers `settings.answer` (`ShopImportSettingsRequest` with the old shop's `ShopImportSettings` and
their `ShopImportConvert` → `ShopImportSettingsResult`, with the ECB's `ShopImportRate`), `records.put` (a `ShopImportBatch`
of ONE kind of `ShopImportRecord`s → a `ShopImportAnswer` of `ShopImportResult`s with their `ShopImportRefs`, holds and
`ShopImportLoss`es, and a `ShopImportDebug`), `records.list` (`ShopImportListRequest` → `ShopImportListAnswer` of
`ShopImportRow`s, each with its `ShopImportPair` of `ShopImportProductRef`s and `ShopImportSourceMoney`), `publish.plan`
(`ShopImportActRequest` → `ShopImportPlan` of `ShopImportCounts`, `ShopImportGroups` with `ShopImportSKUPair`s and
`ShopImportSaleSoon`s, and `ShopImportShopSettings`), `publish.prices` (→ `ShopImportPrices` of `ShopImportPriceRow`s),
`publish.apply` (`ShopImportApplyRequest` with the owner's `ShopImportChoices`) and `publish.undo`
(`ShopImportUndoRequest`), each answering a `ShopImportActPage` (an act's page names what it made live, `ShopImportLive`: kind, source id, public path). A record's data is its kind's, in the order
`ShopImportKinds` lists them: `ShopImportCategoryData`, `ShopImportTagData`, `ShopImportAttributeData` (with
`ShopImportAttributeTerm`s), `ShopImportProductData` (its `ShopImportPricing`, `ShopImportStock` and `ShopImportParcel`,
`ShopImportImage`s, `ShopImportAxis`es, `ShopImportChoice`s, `ShopImportDownload`s), `ShopImportVariantData`,
`ShopImportLinksData`, `ShopImportReviewData`, `ShopImportCouponData`; `ShopImportRecordOf` makes a record of one and
`ShopImportRecord.Decode` reads it back. The import plugin asks with `Services.ShopImportSettings`,
`Services.PutShopImportRecords`, `Services.ShopImportRecords`, `Services.PlanShopImport`, `Services.ShopImportPrices`,
`Services.ApplyShopImport` and `Services.UndoShopImport`.

`records.put`, `publish.apply` and `publish.undo` are IMPORT CALLS (`ContractMethod.Import`; the act since v0.71.0, so its
page edits are quiet as Core's own import publish is): each request carries an `ImportCall` (the job's id and planned
records; `ReadImportCall` reads and checks it), Core relays it only for a plugin holding `import`, under a marker of its own
that makes the shop's callbacks quiet, to one shop, never from a cache, up to `MaxImportInputBytes`. EVERY method of the
contract needs the grant (`ServiceContract.CallerCapability` `"import"`), and its objects are closed
(`ServiceContract.Closed`). Test with `nildatest.Services.ImportPlugin`, which grants `import` as the owner would; a plugin
made with `Core` is refused (`nildatest.ErrImportNotGranted`), as every call is while `Services.SetImportEnabled(false)`
(`nildatest.ErrImportOff`, Core's 409 `plugin_import_off`); an import call with two shops and none named is
`nildatest.ErrProviderNotNamed` (Core's 422 `provider_not_named`). A request whose object names one key twice is
`nildatest.ErrKeyGivenTwice` on every contract (Core's 422 `key_given_twice`, `at` the object's path: an exact repeat
anywhere, a repeat in another case inside a declared object, never two keys of a free-form map such as `sku_pairs`), asked
after the grant and before the schema. `ShopImportApplyRequest.Validate` refuses an act whose settings name no currency.

### The shop's catalogue (`shop.catalog/v1`)

The shop provides it; a channel plugin — a Google Merchant feed, a marketplace, an AI agent's catalogue — requires it
and reads the published products in a feed-grade shape. `docs/CATALOG.md` is the whole of it.

- **The shop** implements `CatalogProvider` (`DescribeCatalog`, `CatalogPage`, `CatalogProduct`) and returns
  `CatalogMethods(c)` — or nothing: `Serve` finds a `CatalogProvider` by itself, as it finds a `Carrier`. The shapes:
  `CatalogDescription` (the shop: name, address, currency, tax-inclusive prices, where it ships, the return window);
  `CatalogPageRequest` (a cursor, a limit of at most `CatalogPageMax`, `UpdatedSince` for deltas) answered by
  `CatalogPage` of `CatalogProduct`s, each with its `CatalogVariant`s (prices as numbers, availability —
  `AvailabilityInStock`, `AvailabilityOutOfStock`, `AvailabilityBackorder` — brand, GTIN, MPN, page, pictures; a
  product taken off sale since `UpdatedSince` comes back `Removed`); `CatalogProductRequest` answered by
  `CatalogProductResult`. Each has `Validate`. From v0.23.0 a variant on sale carries `ShownPriorPriceMinor`, the
  lowest price of the 30 days before the reduction — the only price a channel may strike through (Directive 98/6/EC
  Art. 6a) — goods sold by measure carry `UnitPricing`, a `CatalogUnitPricing` (quantity, measure, base, the
  unit price as paid; Art. 3(4)), and `PriceWithoutTax` marks a shown price that holds no VAT, for a channel that
  must show the price with VAT to leave out (Art. 2(a)).
- **A channel** declares `"requires": ["shop.catalog/v1"]` with `service_consumer` and calls
  `Services.CatalogDescription`, `Services.CatalogPage` and `Services.CatalogProduct` (contract `ContractShopCatalog`,
  methods `CatalogDescribe`, `CatalogProductsPage`, `CatalogProductGet`).

### Back-in-stock requests (the shop's own)

The shop takes them on its product page and keeps them itself: it sets `CommerceEndpoints.StockAlert` (and
`StockAlertConsent`, its sentence under the email box) while it takes requests, and Core's "notify me" form posts a
`StockAlertRequest` there (the SKUs, title, page, email and language, the `ConsentText` the form showed — to keep as the
record of what the shopper agreed to — and the `Requester`, the shop's `VisitorKey`, to limit requests by; `Validate`),
answered by a `StockAlertResult` (`StockAlertSubscribed`, `StockAlertAlready`, `StockAlertRefused`). The
`stock.alerts/v1` contract that handed them to a plugin of their own was removed in v0.47.0 (commerce DR-19).

### Express checkout (the shop's own endpoint, v0.58.0, EXPERIMENTAL)

The wallet buttons reach the shop's checkout through one endpoint of its own, `CommerceEndpoints.Express` (COMMERCE.md §6):
Core's express widget posts an `ExpressRequest` there — a step (`ExpressStepQuote`, `ExpressStepStart`,
`ExpressStepComplete`), what it buys (`ExpressFromCart`, or `ExpressFromProduct` with an `ExpressItem`), the wallet's
partial `WalletAddress` (country, region, city, postal code — never a street or a name), the chosen delivery option, the
press that keys the order (on every quote naming a session too), and with `complete` the `ExpressPayer`, the wallet's
credential or the session the start made, and the `ExpressTotal` the sheet showed the payer (`ShownTotal`, required with a
credential) — read with `DecodeExpressRequest`, which refuses an unknown field. The shop answers an `ExpressAnswer`: whether it
takes the basket by express, its total in minor units and in its own words, the sheet's `ExpressLine`s and delivery
options, the capture mode, the terms line beside the buttons, and after `start` or `complete` the session's status, its
client action and the order's page — or, when the shown total is not its re-quote, `Code` `ExpressTotalChanged` and the
new total, having charged nothing.

### Orders, and what a plugin delivers for them (`shop.orders/v1`, `shop.deliverables/v1`; from v0.24.0)

A plugin that delivers what an order bought — a licence key, a code, a ticket — reads the order from the shop and hands
back what it delivered. `docs/ORDERS.md` is the whole of it.

- **The shop** implements `OrdersProvider` (`ShopOrder`, asked with a `ShopOrderRequest` and answered by `ShopOrderResult` with a `ShopOrder` and its
  `ShopOrderLine`s; the `OrderStatus*` words) — `Serve` finds it by itself, or return `OrdersMethods(p)` — and declares
  `"provides": ["shop.orders/v1"]`; it declares
  `"uses": ["shop.deliverables/v1"]` and asks `Services.DeliveredSKUs` at checkout (those SKUs are digital content)
  and `Services.OrderDeliverables` on its thank-you page and in the buyer's account.
- **The delivering plugin** requires `shop.orders/v1` and calls `Services.ShopOrder`; it implements
  `DeliverablesProvider` (`DescribeDeliverables` → `DeliverablesDescription`, `OrderDeliverables` with a
  `DeliverablesRequest` → `DeliverablesResult` of `DeliveredItem`s, kind `DeliverableKey` or `DeliverableLink`) —
  `Serve` finds it by itself, or return `DeliverablesMethods(p)` (contracts `ContractShopOrders`,
  `ContractShopDeliverables`; methods `OrderGet`, `DeliverablesDescribe`, `DeliverablesOrderItems`).

### Retired in v0.47.0: offers, business buyers, back-in-stock and the shop's checkout for adapters

`shop.offers/v1`, `shop.buyers/v1`, `shop.checkout/v1` and `stock.alerts/v1` (from v0.22.0-v0.24.0) are gone with their types, their
`Services` methods and their documents. Offers, wholesale buyers and quotes, back-in-stock requests and the agentic checkout
(ACP, UCP) are the shop's own features now (commerce DR-19), so no plugin provides or consumes them. An order line still says which of the
shop's offers or quotes it was bought through (`ShopOrderLine.OfferID`, `ShopOrderLine.QuoteID`), and Core's
"notify me" form still sends the shop a `StockAlertRequest` (above).

---

### The merchant's own money at the gateway (`payments.account/v1`, experimental)

`docs/PAYMENTS_ACCOUNT.md` is the whole of it (`paymentsaccount.go`). A payment plugin implements
`PaymentsAccountProvider`, and `PaymentsAccountMethods` answers for it, a `PaymentsAccountReport` checked before it
leaves: its `PaymentsAccountBalance` (one `PaymentsBalanceLine` per currency) and its `PaymentsAccountPayouts` (a list of
`PaymentsPayout`), and, when the gateway says it, a `PaymentsPayoutSchedule`. The request, `PaymentsAccountRequest`, carries nothing. The site's shop asks every provider with
`Services.PaymentsAccounts`, which answers one `GatewayAccount` per gateway. Read only; an amount not said is absent.

## 6. What Core guarantees, and what it does not

**Fault isolation is real.** The plugin is a separate process: a crash, hang, panic or leak cannot take
Core with it. Memory, CPU and disk are capped and the supervisor kills and restarts on breach, disabling a
repeat offender. The child inherits none of Core's environment — no `DATABASE_URL`, no secrets — and holds
no handle to Core's memory or tables.

**It is not a security sandbox**, and the code says so where it is implemented. The child runs as the same
OS user as Core; nothing in-process stops a determined plugin opening a raw socket or reading a file. What
constrains a hostile plugin is the capability gate, the scoped token, the per-plugin database role, the
egress declaration — and, for real enforcement, deployment-level controls documented in Core's
`internal/plugin/egress.go`.

Two consequences an author can act on. Another plugin can dial your route's loopback port directly, skipping
Core's proxy: `StartHTTP` (and `GuardRoute` for a server of your own) refuses any request that does not carry the
route key Core sent this launch. And the egress proxy is the path a well-behaved client takes, not a wall: what
stops a process opening a socket of its own is the deployment's network rules, so never treat a host's absence from
your `network` list as a promise that nothing on the machine can reach it.

The distinction is stated plainly because the older word for it — "sandbox" — promised something that was
never built, and readers reasonably believed it.

---

## 7. Versioning

`plugin-sdk` is semver. The wire carries a protocol version, Terraform-style: a plugin built against an
incompatible protocol is **rejected at the handshake** with a clear error, never silently broken.

**The signature format is v2, and v1 is not accepted.** v1 signed a single blob and left the manifest
outside the signature. Keeping it acceptable would be a downgrade path — an attacker picks the weakest
format a verifier still honours — so it was removed rather than deprecated. Nothing had been published
under it, so this costs nobody anything.

**Protocol versions are negotiated.** Both sides announce every version they can speak and the handshake
settles on the highest they share (`SupportedProtocols`, go-plugin's `VersionedPlugins`). This is why a
future protocol 3 will not stop your plugin loading the day Core ships it — a Core that speaks 3 also
speaks 2. `nilda plugin check` compares your `sdk_version` against the protocol your Nilda speaks and says
which line of `go.mod` to change, rather than leaving it to surface as a handshake failure on someone
else's server.

**v1 → v2 is breaking.** v1's `HostService` carried five read methods — `ContentSite`,
`ContentPageBySlug`, `ContentList`, `UserByID`, `MediaByID` — and no way to write anything. Between them a
plugin could fetch one page by slug and page through one content type. Porting:

| v1 | v2 |
|---|---|
| `core.Site(ctx)` | `api.Get(ctx, "/site", nil, &out)` |
| `core.PageBySlug(ctx, s)` | `api.Get(ctx, "/pages/"+url.PathEscape(s), nil, &out)` — published items only; `url.Values{"type": {typeKey}}` narrows it to one type (a `slug` filter on `/content/:type` does not exist; it is ignored) |
| `core.ContentList(ctx, t, p, n)` | `api.Get(ctx, "/content/"+t, url.Values{…}, &out)` |
| `core.UserByID(ctx, id)` | `api.Get(ctx, "/users/"+id, nil, &out)` |
| `core.MediaByID(ctx, id)` | `api.Get(ctx, "/media/"+id, nil, &out)` |
| — | `api.Post` / `api.Patch` / `api.Delete`, `/batch`, media upload, GraphQL |

**A path with a `.` or `..` segment is refused before it is sent**, by every call on `*nilda.API` — the typed ones
and your own `Get`/`Post`/`Do` alike. `url.PathEscape` escapes neither dot, so an id that is `..` made
`"/media/"+url.PathEscape(id)` the route `/media/..`, which a server resolves to another one. The check reads each
segment decoded once, as Core's server will (`%2e%2e`, `..%2Fadmin` count); a dot inside a name (`a..b`) and an escaped
slash in a nested page's slug still go.

`KVGet/KVSet/KVDel/KVIncr` and `Emit` are unchanged.

---

## 8. The loop

```sh
nilda plugin new shop        # a directory that compiles, with a test that passes
cd shop
go test ./...                # no running Core needed

nilda plugin dev .           # rebuild + reload on every save
nilda plugin trigger content.saved --data '{"content_id":"…","type":"product"}'   # Core's own shape

nilda plugin check .         # the gates Core and the marketplace apply
nilda plugin build . --sign-key ./signing.key   # every platform, one .nplug each (+ .sig), into dist/
nilda plugin publish . --changelog "what changed" --can-do "Takes card payments through your own Stripe account"
```

**`dev`** watches, rebuilds for your machine, and reloads the plugin in the running Core. It needs a token
with `plugin.manage` (`--token`, or `NILDA_TOKEN`), because reloading means stopping and starting a plugin.
Install the plugin once by hand first; `dev` takes over after that.

**`trigger`** fires one hook — or, with `--event`, one event — at the running plugin, and prints what came
back. Hooks are filter-style, so the response is the thing you are testing. Without this, seeing a
content hook run meant creating real content, and seeing a scheduled callback run meant waiting for the
schedule. Core must have `PLUGIN_DEV_TOOLS=true`; it is off by default. It delivers only what your plugin
receives — a hook or event its Init subscribes to, under a capability it holds — exactly as Core delivers a
real one; anything else is refused with a sentence saying Core does not deliver it to your plugin.

**`build`** signs each package only when given a key (`--sign-key`, or `NILDA_SIGN_KEY` — §5.1); without
one it writes unsigned packages, which `publish` takes — the marketplace signs what it approves.

**`publish`** uploads the built packages and submits the version for review. It reads each artifact's
platform out of the binary inside it, so there are no slots to label and none to mislabel — and the
marketplace reads your capabilities and network hosts out of the manifest inside the package rather than
from anything the CLI typed into a JSON body, so what a reviewer approves is what a site installs. It publishes VERSIONS: the
listing itself — name, summary, screenshots, price — you create once on the web, because those are things you
want to see while setting them. `publish` finds that listing by its slug, which is your plugin key with `-` for
`_` (`stock_alerts` → `stock-alerts`); `--listing <id>` names one outright.

Every plugin version also says, in plain lines, what it does and what it does not: `--can-do "…"` (at least one,
at most eight, repeat the flag) and `--cannot-do "…"`. The start chat quotes these lines to a person choosing a
plugin and never guesses beyond them, so a line that sells or steers ("the best", "instead of", a link) is refused.

**Your `Log()` lines follow the site's `LOG_LEVEL`** (debug in development, info in production, by default),
because after the handshake they reach Core's own logger (§5, "Saying something"): a `Debug` line shows only
on a Core logging at debug. `PLUGIN_LOG_LEVEL` (default `warn`) is a different logger — go-plugin's own,
which carries what reaches your process's stderr outside that stream: a line written before `Serve`'s
handshake, a Go runtime crash's trace, go-plugin's messages about starting you. Set it to `debug` on Core
while developing, and a plugin that fails before it loads says why.

### Unit tests

`nildatest` is a working fake Core. Everything below runs with `go test` and nothing else.

```go
core, host := nildatest.New("shop", "hooks", "events", "email", "kv")
p := &Shop{core: core}

if _, err := p.HandleHook(ctx, "content.saved", payload); err != nil {
	t.Fatal(err)
}

host.Events()   // what the plugin emitted
host.Emails()   // what it asked Core to send
host.KV()       // what it wrote
```

It **enforces the capability behind every call your plugin makes into Core** — KV, emitting, email,
`RevokeIdentity` — the same deny-by-default way Core does, so a plugin that quietly relies on something its
manifest never declared fails here rather than on someone else's site. `host.Grant(...)` and
`host.Revoke(...)` let one test cover the before and the after. What it does NOT model is delivery in the
other direction: your test calls `HandleHook` and `HandleEvent` itself, so a hook your Init never
subscribed to, or one your grants do not admit, still reaches your code here — and Core would never send
it. Assert on what `Init` returns (its `Hooks` and `Events`) for that half. `host.Fail = err` covers the case nobody
writes: what your plugin does when Core is having a bad day — one that ignores a failed `SendEmail` loses a
customer's receipt with nothing recorded anywhere.

`nildatest.NewReference()` fakes every `/reference` read: `SetSeller`, `SetPrivacyPolicy`, and (v0.50.0)
`SetEUVATRates`, `SetExchangeRates`, `SetTaxTable`, and (v0.98.0) `SetHMRCRates`; a read nothing was set for is a 404, as with no Nilda Central;
`Down(path, status)` makes one fail as an outage would, and `Asked()` says which routes your plugin read.

For the API half, `nildatest.NewWithAPI(key, handler, grants...)` points `core.API()` at a test server you
control, so you can assert the requests your plugin makes and choose what comes back — a 403 from a missing
scope and a 500 from an outage are different bugs and a plugin should behave differently for each.

A request your resident server receives comes through Core's proxy, which strips every `X-Nilda-*` header a client
sent and sets its own. Put a test request in that shape with `nildatest.AsUser(r, nilda.Viewer{...})` (signed in),
`nildatest.AsAgent(r, nilda.Agent{...})` (an identified AI agent and its tier) and
`nildatest.FromVisitor(r, nildatest.Visitor{Country, Locale, Key, ShowPricesIncludingTax})`; `CurrentUser`, `AgentOf`,
`VisitorCountry`, `VisitorLocale`, `VisitorKey` and `ShowsPricesIncludingTax` read them back. (v0.49.0; `ShowPricesIncludingTax` v0.50.0.)

`nilda.NewCoreForTest` still exists for the rare case you want your own host, but prefer `nildatest`: passing
`nil` there gives you a `*Core` whose every host call panics on a nil pointer, and the panic names gRPC
internals rather than the missing dependency.

A worked example lives in `_examples/shop` — a plugin that writes content, keeps a counter on a schedule, and
mails its owner when the site's shop reports an order paid, with the tests to match — and `_examples/gateway`
is a whole payment gateway. **CI compiles and runs both.** The snippets on this page are not compiled: a test
checks that each Go block parses and that every `nilda.`, `nildatest.` and `core.` name it uses exists in
this module (`docs_compile_test.go`, `docs_truth_test.go`), so a renamed or invented identifier fails the
build — but a snippet can still have a type error. When one matters, the code under `_examples/` is the
version that is known to build.

---

## 9. Related

- **SPEC_98** (in Core, `docs/files/`) — the plugin runtime: host, capabilities, isolation, lifecycle.
- **SPEC_73/74** — the API this SDK's client calls.
- **SPEC_110** — marketplace distribution. **SPEC_115** — the pre-install security scan.
- **PLUGINS.md** — the plugin catalog.
- **PAYMENTS.md** — the payment contract, for a gateway and for whatever takes the money.
- **SPEC_114 / `theme-sdk`** — was a different thing entirely (headless client SDK); not this. That
  repository was deleted 2026-08-22 and the headless theme path is cancelled.

---

## Widget field vocabulary — the gap, and why it now blocks two other things (2026-08-03)

**Recorded from Core's `SPEC_121 §14.20` — and since BUILT: the next section is the vocabulary that shipped.
This one is kept as the record of why it had to exist.**

On 2026-08-03 this SDK already let a plugin contribute page-builder widgets: `WidgetDef`, `WidgetField`,
`HookWidgetDescribe`, `HookWidgetRender`, bounded by `MaxWidgetsPerPlugin` (20) and
`MaxWidgetHTMLBytes` (64 KB).

**The gap was the field vocabulary.** `WidgetField.Type` accepted seven kinds — `text`, `richtext`,
`number`, `boolean`, `link`, `image`, `select` — while Core's own widgets declared
`ConfigSchema []contenttype.FieldDef`, which is richer (repeaters, media references, relationships,
conditional fields, per-field validation rules). So a plugin could not express a control that Core's own
widgets used freely.

Until 2026-08-03 that was a fairness problem: plugin widgets were second-class, and an author hit the
ceiling on their first non-trivial widget. Two owner decisions turned it into a blocker:

1. **Nilda's widget panel covers the full third-party catalogue** (Core `SPEC_121 §14.17.2`, ~361
   capabilities). Many of those are repeater-driven — a testimonial carousel, a pricing table, an icon
   list are all "a list of items, each with fields". A plugin could not build one.
2. **The AI must be able to drive every widget by instruction** (Core `SPEC_121 §14.18`). The AI's
   instruction set IS the widget's declared schema. A plugin widget whose controls cannot be expressed in
   the shared vocabulary is a widget the AI cannot drive — so the gap would have produced a catalogue where
   some widgets answer the user and others silently do not.

### What shipped

- **`WidgetField` speaks Core's field vocabulary** — the next section. MIRRORED rather than shared: Core
  imports this module, and this module cannot import Core's `internal/contenttype`, so the list lives in
  `widgets.go` and Core's `internal/plugin/sdk_mirror_test.go` holds it to Core's registry in both
  directions — the drift a mirror invites fails Core's build instead of reaching an author.
- **Core publishes its widget registry.** `docs/WIDGET_REGISTRY.json` in Core is generated from the live
  registry by `internal/widgetdoc`, never by hand, and its `TestReferenceIsCurrent` fails when the file and
  the code disagree. Read it before writing a widget that duplicates one Core already has; the AI and a theme
  author read the same file. This SDK does not load it — it is for reading.
- **The limits held.** The per-plugin widget cap and the HTML byte cap are unchanged, and a widget's HTML is
  still sanitized by Core with its component policy (§4.1): `class` and `data-*` survive, anything that runs
  does not. A richer field type is a richer INPUT, never a route to raw markup.


## Widget field types — the full vocabulary (2026-08-03)

`WidgetField.Type` accepts **28 types**, not the seven it started with. The old list made a whole class of
widget impossible to write as a plugin: no repeater, so no list-shaped widget at all; no media beyond a
single image; no date, no colour, no icon. An author hitting that had no way to tell an unsupported type
from a misspelled one, because the failure is a field DROPPED silently on Core's side.

`FieldTypes()` returns the list. It is not documentation — Core walks it in a test
(`internal/plugin/sdk_mirror_test.go`) and fails if this module names a type Core would drop, **or** if Core
accepts one this module never names. The second direction is the one that mattered: it is how the vocabulary
fell eighteen types behind without anyone noticing, and it caught a type added the same day this was written.

Types Core has that plugins deliberately do NOT get are declared with a reason in that test rather than left
as an undeclared gap — `relationship`, `user` and `taxonomy_term` resolve against the site's own content and
a plugin cannot know what they point at; `flexible` because it picks between layouts a content type
defines, and a widget has none; `password` because a widget's config is stored in the layout tree, which is
not a secret store; `hidden` because a control the author cannot see is state, not configuration; `json`
because an arbitrary blob defeats the typed schema the seam exists to provide.

**Structural fields.** `FieldRepeater` and `FieldGroup` take sub-fields in `WidgetField.Fields`, which is
what makes a list-shaped widget expressible. Nesting is bounded at two levels **by Core**, not by asking
plugins to behave: a limit a supplier is trusted to respect is not a limit.

### A hidden form field (`hidden`, v0.59.0)

A `nilda.FormField` with `"hidden": true` is carried by the form and never drawn: Core posts it back on save exactly as
your load answered it (a repeater row's own id, a parent's id). It is checked like its type and may be `required`; it
cannot be `read_only` (that is never posted), `secret`, conditional or have a default, nor be a stat, message or
repeater. The assistant still reads and sends it. An older Core draws it as a normal box.
