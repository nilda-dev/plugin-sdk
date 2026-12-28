# Priced options and buyer-chosen amounts — `shop.options/v1` (door D3, EXPERIMENTAL)

Status: **DRAFT for review** (2026-12-17), experimental from its first release (`WRITE_COMMANDS.md` §5: the shape may still
change in a minor release until the first plugin built by Nilda ships green on it). The shop's door D3 ("pricing-pipeline
inputs: option price") of `plugin-commerce/docs/plans-2026-11-05/00-SPLIT.md`, and its rules for the buyer-chosen amount.
First consumers: `plugin-product-options` (P07: a restaurant's "extra cheese +2.00", a modifier group with min/max picks,
engraving +5.00) and `plugin-checkout-extras` (P10: a tip, a donation, gift wrapping, delivery slots). Built on door D0
(`WRITE_COMMANDS.md`) and next to door D2 (`ATTRIBUTES.md`).

## 0. The rules this door keeps

1. **The browser never sends a price.** It sends what the buyer CHOSE — which choices, the words typed, the amount picked
   for a line whose amount is the buyer's — and the shop prices it from its own rows, every time it prices the basket.
2. **The shop's one pipeline prices it** (`plugin-commerce/docs/mechanics/02-pricing-and-discounts.md`): an option's price
   is part of the line's unit price, so the line's tax class, a discount, a code, an offer and the order's total see it
   like any other money on the line. No plugin prices, charges or refunds.
3. **The order keeps a copy** of every choice and its price at the moment it was placed (door D11's snapshot rule): the
   order, its mails, its invoice, a refund by line, a return and an edit read the copy, never the plugin, and never the
   product as it is now.
4. **One currency per shop** (owner, 2026-12-17). Every amount here is in the shop's currency, in its minor unit; there
   is no per-market or per-currency option price.
5. **A choice that differs makes a line of its own.** Two pizzas of one SKU, one with extra cheese, are two basket lines
   and two order lines, each with its own quantity, price, refund and return. A line is named by its own id, never only
   by its SKU.

## 1. Option groups — what a plugin writes onto a product

An options plugin keeps its own screens (where the owner builds "Toppings") and WRITES the groups onto the product in the
shop, which stores them with the product and from then on draws, checks and prices them without asking the plugin.

| `OptionGroup` | rule |
|---|---|
| `key` | `^[a-z][a-z0-9_]{0,39}$`, unique among the caller's groups on the product; the shop keeps `<plugin key>.<key>` (the plugin key is Core's word, the caller that wrote, never the request's) |
| `kind` | `choice` (pick among `choices`) or `text` (the buyer types: an engraving, a name on a cake) |
| `label`, `help` | per language tag (`{"en": "Toppings", "de": "Beläge"}`), one plain line, at most 100 / 300 characters, at most 20 languages; `LabelIn` picks as in D2 |
| `min`, `max` | a `choice` group's least and most picked UNITS (a choice picked twice counts two): `0 ≤ min ≤ max ≤` the sum of its choices' `max_qty`, `max ≥ 1`; `max = 1` is one-of (a radio), `min = 1` makes the group required ("choose 3 sauces" with garlic twice is 3). A `text` group: `min` 0 (optional) or 1 (required), `max` 1 |
| `choices` | a `choice` group's, 1 to 50: `value` (`^[a-z0-9][a-z0-9_-]{0,39}$`, unique in the group), `label` per language, `price_minor` (one unit's, ≥ 0, at most `MaxOptionPriceMinor`), `max_qty` (how many units of it one line takes, 1 to 10, 0 read as 1: "double cheese" is 2), `default` (pre-ticked; at most `max` defaults) |
| `price_minor` | a `text` group's: what typing something costs (0: free); ignored for `choice` |
| `min_length`, `max_length`, `long` | a `text` group's characters, `1 ≤ max_length ≤ 2000`; `long` draws it as several lines (a gift message) — the words stay one plain text |
| `skus` | limits the group to these variants of the product (at most 100); empty is every variant |

At most 20 groups per product per plugin. Prices are entered **the way the shop's own prices are entered** — with the tax
included when the shop's prices include it (the EU default), without it otherwise — and are taxed at the line's tax class:
in the EU an ancillary supply shares the treatment of its principal one (CJEU C-349/96, Card Protection Plan). Something
that must carry its OWN tax class (gift wrapping sold beside food) is not an option: it is a line of its own (§6).

Not in v1, on purpose: negative prices (a cheaper version is a variant), a percentage price (it would move with sales and
member prices), a price per order line rather than per unit (it breaks a refund by line of part of a line), file uploads
(§8: a `text` group holding the plugin's own upload code, which the plugin checks at place order through D2's validate,
§6).

## 2. The contract — `shop.options/v1` (the shop provides, an options plugin requires)

| method | kind | what |
|---|---|---|
| `options.set` | write command; record `product_options`, undo `options.undo`, emits `ecommerce.product_options.set` | `OptionsSetRequest{sku, currency, groups}`: REPLACES the caller's groups on one product (`sku` is the product's or any of its variants'); `groups: []` takes them all off. Only the caller's groups move; another plugin's stay |
| `options.undo` | undo, emits `ecommerce.product_options.undone` | the groups the set replaced return; only by the plugin that wrote it, once, never past a later set of the same product (`replaced`). Refused `not_for_kind` where the groups that would return stand on a product that takes none now (put on a plan since, say) |
| `options.get` | read | `OptionsGetRequest{sku}` → `OptionsGetAnswer{found, product_sku, currency, prices_include_tax, groups}`: the caller's own groups on the product as the shop keeps them, each with `price_minor`; `currency` and `prices_include_tax` are answered whenever the product is found, groups or not, so a plugin's screen says whether to type prices with VAT or without |

Every write keeps `WRITE_COMMANDS.md`: a key derived from what the write is for (`"options-" + product SKU + "-" + the
plugin's own revision of it`), one record per (caller, method, key) for as long as the shop keeps it, `already: true` on a
repeat, the caller kept with the record ("added by Product options" on the owner's product screen), the event after the
commit. A **refusal is the answer** (`OptionsWriteAnswer.Refused`), never an error:

| code | when |
|---|---|
| `no_product` | no product or variant has that SKU |
| `wrong_currency` | `currency` is not the shop's |
| `malformed` | a group breaks §1 (`OptionsWriteAnswer.Problem` says which rule, for the plugin's log, never shown to a buyer) |
| `not_for_kind` | the product is a gift card (sold as money: nothing may be added to its price) or a bundle (priced by its pieces), or sold on a plan. A write of `groups: []` is never refused for the kind: a plugin winding down takes its groups off whatever the product became |
| `unknown_write`, `undone_already`, `replaced` | the undo's, as D2 |

A change of the groups does not move what a basket already holds silently: the next time the basket is priced each line's
choices are priced again, and a line whose price rose since it was shown refuses the checkout once (`price_changed`,
the rule every price change already follows); a line whose choice is gone refuses with `choices_changed` and the basket is
drawn again for the buyer to choose.

**Uninstall** (door D11): the groups a plugin wrote stay on the product until the plugin's wind-down takes them off with
`options.set` `groups: []` (its declared obligation), or the owner does on the product screen. Orders already placed keep
their copy whatever happens.

## 3. The buyer's choices on the wire — every door, one shape

What a buyer chose for one basket line, `BasketChoices`:

```json
{ "options": { "pizza_options.toppings": ["cheese", "olives"], "pizza_options.dedication": "Happy birthday Ana" },
  "amount_minor": 1250 }
```

- `options`: by `<plugin>.<group>`, an array of choice values for a `choice` group (one value for a one-of group; a value
  sent n times is n units of it, up to its `max_qty`), a string for a `text` group. A group the buyer left alone is left out (its defaults are NOT assumed — the widget sends what it
  drew as ticked).
- `amount_minor`: the amount picked for a line whose amount is the buyer's (§4), in minor units; never sent for any
  other line.
- Nothing else. A price, a total or a tax figure in the request is not read.

`AddToCartRequest` (the JSON Core's button and any plugin's widget POST to `CommerceEndpoints.AddToCart`) gains
`"choices": BasketChoices`. The shop's own JSON add-to-cart, a visitor's agent's `create_cart` lines and a draft order's
lines take the same object. The one rule both sides run is the SDK's: `OptionGroups.Pick(choices.Options)` answers the
`PickedOptions` (what the order line copies: each group's label, the choices' labels and prices, the words typed) and
their unit price, or an `*OptionPickError` with a code — `required`, `too_few`, `too_many`, `not_a_choice`,
`not_offered` (a group the product does not have, or one limited to other variants), `too_short`, `too_long`, `type`.
The shop writes the sentence in the buyer's language; the SDK holds no human words.

The refusals of an add, as JSON 409 `{"code", "message"}` beside the existing `out_of_stock`:

| code | the widget does |
|---|---|
| `choices_needed` | the item has a required group (or is the buyer's amount) and nothing was chosen: send the buyer to the product's choices (Core's own button, which draws no options, gets this) |
| `choice_refused` | a pick broke a rule; `message` is the sentence, `field` the group |
| `amount_refused` | §4's bounds; `message` says them in the buyer's money |

**Drawing the choices — `CommerceEndpoints.ItemOptions`** (GET `?sku=<product or variant SKU>`, same-origin from the
visitor's browser, `Cache-Control: no-store`): `ItemOptionsAnswer{sku, currency, groups[], amount}` — each group as §1 with
each price **as this viewer pays it** (`shown_price_minor`: with the shop's tax when its prices are entered without it),
labels in the visitor's language, and the item's buyer-chosen amount (§4) when it has one. A widget draws from this, never
from its own copy, so the price it shows is the price charged. A widget posts the picks with `AddToCart`; the basket line
the shop answers says the line's price.

Today Core's product widget draws no options (its `CommerceProduct` has no place for them), so an options plugin ships its
own product-page widget that draws `ItemOptions` and posts `AddToCart`; Core's own button meets `choices_needed`. Core may draw
them later from the same endpoint; nothing in the contract changes then.

## 4. The buyer-chosen amount — a product setting of the shop

Pay what you want, a donation, a tip: a line whose unit price the buyer chooses. It is a SETTING OF THE VARIANT in the shop
(the product form's "Buyer chooses the amount" card, and the owner's ability), not a plugin's write: the owner decides
what may be paid, a plugin only offers the line (§6).

| `ChosenAmount` | rule | default |
|---|---|---|
| `on` | the switch | off |
| `min_minor` | the least a buyer may pay, ≥ 1 | 100 (1.00) |
| `max_minor` | the most, ≥ `min_minor`, at most `MaxChosenAmountMinor` (1,000,000.00) | 100,000 (1,000.00) |
| `suggested_minor` | pre-filled, within the bounds and on the step; 0 is none | 0 |
| `presets_minor` | at most 6 buttons, each within the bounds and on the step, rising | `[]` |
| `step_minor` | the amount is a whole multiple of it; `min` and `max` are too | 1 (any cent) |
| `label` | per language: the heading the buyer reads ("Name your price", "Your donation", "Add a tip") | the shop's own words |

- The variant's price is not charged; the buyer's amount is the line's unit price, read the way the shop's prices are
  read (with tax when they include it) and taxed at the variant's tax class — a donation and a tip get their own tax class
  in the owner's tax table, the merchant's choice and responsibility (no tax figure in code).
- `ChosenAmount.Check(amount)` is the one rule (codes `too_small`, `too_large`, `off_step`); `ParseBuyerAmount(text, currency)`
  reads what a buyer typed ("12,50", "12.50") and REFUSES more decimals than the currency has — never rounded.
- The same item chosen at two amounts is two lines (rule 5). A quantity above 1 is allowed (two tickets at 15.00 each).
- **No discount takes money off it** — no code, no automatic discount, no member price, no offer, no plan (as a gift card):
  the buyer chose what to pay. It counts in the goods for a minimum order and a free-delivery threshold like any line.
- Not in v1: recurring buyer-chosen amounts (a subscription line is refused), a percentage of the basket as a preset (a
  widget may compute "10 %" from the basket and send it as an amount; the shop checks only the bounds).
- `shop.catalog/v1`'s `CatalogVariant` gains `buyer_chooses_amount` (and `has_options`) so a channel that cannot list a
  price the buyer sets (Google Merchant) leaves the variant out, and one that lists a price says it is a "from" price.
- The buyer pays what they typed, VAT in it: a buyer-chosen amount needs a shop whose prices include VAT (the EU default).
  The shop refuses to switch one on while its prices are entered without VAT, and refuses to switch to such prices while
  one is on — an amount with VAT added on top would be a price the buyer did not choose. A tip or donation not subject to
  VAT takes a tax class or status with no rate.

## 5. The order keeps what was chosen

Each order line copies `options` — an `OrderLineOption` per group: the group's key, the plugin that wrote it and its
label in the order's language, each choice's value, label, one unit's `price_minor` and `qty`, the words typed — and
`options_unit_minor` (their sum), and, for a buyer-chosen line, `chosen_amount: true`. Its `unit_price_minor` already
holds them, so:

- **refund by line / return**: a line is refunded at its own unit price (with its options), never at the variant's; part
  of a line is refunded per unit. A tip or any line an offer added is refunded alone by line; a FULL refund of the order
  refunds every line, the tip included (the owner refunds by line to keep it). The owner's line doors (`ship_order`,
  `create_return`, `buy_shipping_label`) name such a line by its `line_id` when its SKU is on two lines;
- **exchange and edit_order (v1)**: both REFUSE a line bought with choices, in words pointing to the refund by line — an
  edit cannot ask the buyer what they would choose, and a replacement is placed by SKU; an edit cannot add an item that
  needs a choice;
- **invoice and credit note**: each option is printed under its line with its price; the line's net and tax are the
  line's;
- **shop events** (`shop.events/v1`): a line's `net_minor` and `tax_minor` include its options; two lines of one SKU are two
  entries, each with its `line_id`;
- **`shop.orders/v1`** `order.get`: each `ShopOrderLine` gains `line_id`, `options` and `chosen_amount`, so P07 reads the
  engraving to make it and P10 the tip.

## 6. What P10 needs beside this, on door D2

- **A line the checkout offers** (gift wrapping, a tip): D2's `AttributeDescription` gains `lines`, each `{key, sku, label,
  help}`: the shop draws, at checkout, a tick for an item of a fixed price ("Gift wrap +3.00") or the amount picker of a
  buyer-chosen item (§4), and adds or takes out the line in the basket through its own add — priced, taxed, refunded and
  invoiced as any line. The item is the merchant's own product, made by the owner and named in the plugin's settings.
- **A product nobody browses to**: a product's `listed` switch (default on); off, it is sold only where something offers it
  (a checkout line, its own address) and never in a grid, the search, a feed, the sitemap or a related row.
- **A reservation tied to the order** (delivery slots: reserve at checkout, confirm on paid, release on expiry or cancel):
  D2's `AttributeValidateRequest` gains `order_id`, the id the order WILL have if it is placed. The plugin reserves the slot
  under it when it answers `validate`, confirms on `ecommerce.order.paid`, releases on `ecommerce.order.cancelled`, and
  releases a hold whose order never appeared (`shop.orders/v1` `order.get` → `found: false` after its grace, say 30 minutes):
  a validate is followed by an order only when nothing after it refuses the checkout.

**Added after the review by P07 and P10 (2026-12-17, round 2):**

- `AttributeLineOffer.presets_percent` (≤ 3, 1–100, rising): the shop draws a button per preset, computed from its goods
  figure — the basket's goods as the buyer sees them, after discounts, without delivery and without the lines a checkout
  offer added — by `ChosenAmount.Percent` (half-up to the minor unit, then half-up to the nearest step; outside the
  item's bounds not drawn); the amount box stays.
- `AttributeValidateRequest.delivery` (`AttributeDelivery{kind: shipping|local_delivery|pickup|none, method_id, zone_id,
  location_id, postcode}`): the delivery the checkout chose, the shop's own ids; nil while none is chosen.
- `AttributeBasketLine` stays one entry per SKU (`id` = the SKU, as a line field is kept by it) and gains `chosen[]`
  (`AttributeChosenLine{line_id, quantity, options}` — the options are the ASKED plugin's picks only) and `offered_by`
  (`<plugin>.<key>` of the offer that added it). A plugin whose description `validates` is asked when a basket line holds
  ITS picks, even without a D2 field — so a `text` group can carry the plugin's own code (an upload) that it checks.
- `offered_by` is kept on the order line and carried by `ShopOrderLine` and `ShopEventLine`, so a tip plugin reports its
  tips net of refunds without matching SKUs.
- The shop's OWN tip at its checkout (v0.91.0) is offered as `nilda_ecommerce.tip`, named `nilda.ShopTipOfferedBy`:
  money the buyer adds, never goods. A plugin counting a basket's goods (a slot's capacity, a gift's threshold) leaves
  a line of that name out — by the constant, never a copied string.
- `CatalogVariant.unlisted`: the owner's product switch "listed in the shop" (default on); off, the item is sold where
  something offers it and at its own address, never in a grid, a search, a collection, a related row, the feed or a
  visitor agent's search.
- `order_id`: each place-order attempt fixes its own id before the plugins are asked, so two validates of one basket may
  carry two ids — hold under each, upsert by it, and release a hold whose order never appears. The same `order_id` may be asked
  again within one press, at most four times (the basket changed while its tax was worked out), with other lines: the last one counts, and
  none is a new attempt of the buyer's. The order row is written
  BEFORE any payment page opens, so `shop.orders/v1` `order.get` finds an order waiting on a hosted payment; `found:
  false` after a grace (30 minutes) means it was never written and never will be.

Not on this door (later, the owner decides): open times per day for a time select (`choices.list`), a buyer mail the
shop sends on a plugin's template, a customised (mix-and-match) bundle in the shop.

## 7. Testing (`nildatest`)

`nildatest.OptionsShop` is the shop as an options plugin meets it: `options.set` / `undo` / `get` held to §2 (keys,
attribution, refusals as answers, `replaced`), `AddToCart` with `BasketChoices` held to §3, and `PlaceOrder` copying the
picks as §5. `TestTheShopKeepsTheOptionsDoor` (plugin-sdk, run beside `../plugin-commerce`) holds the shop's provider to the
same cases.

## 8. Open for review (chats 2 and 3)

1. P07: do you need a choice picked more than once in one group ("2 × extra shot")? Proposal: `max_each` per group, default 1.
2. P07: file uploads (a photo on a cake). Proposal: not on this door in v1 — the upload is Core media the plugin's widget
   makes, and the order line keeps its id as a `text` group's value the plugin checks; or a later `kind: file`.
3. P07: is "the plugin writes, the shop stores" right for you, or do you want the shop's product form to edit the groups
   too (then the owner's abilities are the shop's)? Proposal: the plugin's screens and abilities edit; the shop's product
   form SHOWS them, read-only, "added by …".
4. P10: tip presets as percentages of the basket — enough that your widget sends the computed amount?
5. P10: is `order_id` in `validate` enough for slot capacity, or do you need a `release` callback from the shop?
6. Both: anything an order line must show that §5 leaves out.

**Status 2026-12-17 (answers arrived late, then folded in):** 1 — yes, per choice: `max_qty`, units counted (§1, §3).
2 — no file kind; a `text` group carries the plugin's upload code, checked at place order through validate (§6).
3 — the plugin edits, the shop's product form shows them read-only ("Options other plugins added"). 4 — percentage
presets computed by the shop (§6). 5 — `order_id` is enough; its semantics in §6. 6 — an order line also says each
pick's `qty`, the writing plugin and `offered_by`. Two things the first version REFUSES in words instead of guessing:
`edit_order` of an order holding a line bought with choices (and adding an item that needs one), and an exchange of such
a line — each points to the refund by line. A buy-now link and a draft order refuse an item that needs a choice (the
buyer chooses on its page), and so do an agent's doors (`create_cart`, ACP, UCP), whose product answer says
`buyer_chooses_amount` / `has_options` per variant. An item whose buyer chooses is not put on a plan or made a bundle, as
options are refused on one. A buyer-chosen amount needs a shop whose prices include VAT (§4).

## 9. The market (read 2026-12-17)

- **WooCommerce Product Add-Ons** (woocommerce.com/document/product-add-ons): choice, checkbox, text, file and
  customer-defined-price fields; price types flat fee (per line), quantity based (per unit) and percentage; a negative price
  is a discount. Taken: choice and text groups, per-unit price. Not taken: per-line and percentage prices, negative prices.
- **Square Catalog modifier lists** (developer.squareup.com, CatalogModifierList, API 2025-05-21): `min_selected_modifiers`,
  `max_selected_modifiers`, text modifiers outside the min/max, `allow_quantities`. Taken: min/max picks per group, text
  apart. Asked: quantities per pick (§8.1).
- **Stripe pay what you want** (docs.stripe.com/payments/checkout/pay-what-you-want): `custom_unit_amount` with `preset`,
  `minimum`, `maximum`; not on recurring prices. Taken: the bounds and a suggestion, no recurring. Added: presets and a step.
- **Shopify**: no priced options in the core platform (apps, or Cart Transform on Plus); line item properties make separate
  lines. Taken: a different choice is a different line.
