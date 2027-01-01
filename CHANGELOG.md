# Changelog

What changed for a plugin author, per release. The Go API a release freezes is `surface.txt` (and
`nildatest/surface.txt`); the git log has the reasons in full. Versions before v0.10.0 are not written up
here.

How a release is cut (additive only, one tag per milestone, security and money fixes at once, an undated first
section means "unreleased") is `docs/RELEASE_TRAIN.md`; `release_train_test.go` holds the dating rule.

## v0.101.0 — 2027-01-02 (a marketplace may issue the invoices of its orders, and bookkeeping plugins can book those sales)

### Added

- **`ChannelOrder.InvoicedByChannel`** (`invoiced_by_channel` of `order.record`, optional; `shop.channels/v1`,
  EXPERIMENTAL): the marketplace issues this sale's invoices and credit notes for the merchant, so the shop issues none.
  Tax is worked out and booked as before.
- **`ChannelStockAnswer.LeavesInvoicesToChannel`** (`leaves_invoices_to_channel` of `stock.get`): the shop says it honours
  that. A shop from before answers false and would invoice all the same, so a plugin asks this first.
- **`nildatest.ChannelShop.AlwaysInvoices`**: the fake as such an earlier shop.
- **Bookkeeping for a sale the shop issues no invoice for** (`shop.invoices/v1`, `shop.ledger/v1`).
  `with_marketplace_entries` on `invoice.get`, `invoices.totals` and `issued.read` asks for the shop's entries of a
  marketplace's documents too (`ShopInvoice.IssuedBy`, `MarketplaceOrderID`); `issued.read` answers
  `marketplace_entries` so a plugin knows the shop understood. A ledger fact says `no_invoice` (`marketplace_invoices` or
  `marketplace_collected_tax`) when no invoice of the shop's will ever settle it, with `books_number` (the entry it
  settles) and `marketplace_order_id`. A plugin that asks for nothing new is answered as before.
- **`nildatest.ShopLedger.SettleBooks`**; `nildatest.ShopInvoices` answers entries only to who asks.

### Core reads some refusals differently

- A handler's error that carries a call's raw text (`rpc error: code = …`) is never shown to a person as the reason,
  and one saying the call's answer was lost is now read as "not known", not as a refusal. The docs say what to return.

## v0.100.0 — 2026-12-31 (a renewal is never placed dearer than the plugin allows; the address of a running subscription and what its buyer agreed to; a choice has the words a person reads; the market picker's key)

### Added

- **`SubscriptionRenewalRequest.MaxTotalMinor`** (`max_total_minor` of `renewal.place`, optional) and the refusal
  **`over_maximum`**: a price that changed between the quote and the placing is not charged unannounced. The refusal
  carries the total and currency the order would have had.
- **`SubscriptionRenewalAnswer.MaxTotalMinor`** says the bound back. A shop from before this ignores the bound and answers
  none: that is how a plugin knows.
- **`address.update_link`** in `shop.subscriptions/v1` (`SubscriptionAddressProvider`, `SubscriptionAddressLinkRequest`,
  `Services.AddressUpdateLink`; optional, EXPERIMENTAL): a link where the signed-in buyer changes the address a running
  agreement is sent or billed to. Core relays it once it is built with this version.
- **`SubscriptionQuoteAnswer.BuyerAgreed`** (`buyer_agreed {total_minor, at}` of `renewal.quote`, optional, EXPERIMENTAL): the
  total the buyer agreed to for one renewal since the sign-up, until a renewal placed after it stands or the address, items or
  delivery change without a new yes. It only lifts a plugin's price notice, and the plugin then places the cycle with
  `max_total_minor`; without it nothing changes.
- **`FormField.ChoiceLabels`** and **`SettingField.ChoiceLabels`** (`choice_labels`, optional, EXPERIMENTAL): what a
  person reads for a select, radio or tags value, in English, by the value; translated through `translations` like a
  label. The value is what is saved and sent. A label of no choice, an empty one, one past the bound of a choice, or two
  choices that would read the same (a choice reads as its label, else as its value) do not marshal. A Core from before
  this shows the value as before and its `plugin check` refuses the key: raise `nilda_compat` to the first Core that has
  it.
- **`BulkAction.MarshalJSON`** holds a bulk action's fields to the same rule.
- **`WidgetMarketPicker`** (`market_picker`): Core's "Country and Currency" block by name, for a plugin that writes a layout with it.
  It draws the markets a shop names (`CommerceEndpoints.Markets`, v0.99.0) and nothing where the shop names none.

## v0.99.0 — 2026-12-29 (one charge the payer starts after a purchase, and one after goods kept on trial; a row button's effect writes `always_ask` too; 32 contracts in a list; a shop that sells in several markets; a payment read by the key it was asked under)

### Added

- **`EventRenewalLateMoney`** (`ecommerce.renewal.late_money`, one of `SubscriptionEvents()`): sent when late money arrives
  on a cycle and when some of it is given back. Ids only. A plugin that subscribes to `SubscriptionEvents()` gets it on
  raising its pin and writing its `plugin.json` again.
- **`SubscriptionCycle.LateMoney`** (`late_money` in `shop.subscriptions/v1`): money that arrived on a cycle's order
  after the order was closed, in which currency, when, and how much of it was refunded since. `status` is unchanged.
  A shop fills it from its own release; until then, and when none arrived, it is absent.
- **`Payments.SessionByKey`** (`GET /payments/sessions?key=`): a consumer reads its own session by the key it asked
  under, for a create whose answer never came. A key of nobody's, another plugin's, and any key on a Core without the
  read are a 404. `nildatest.Payments` serves it. No new capability.
- **`MandatePostPurchase`** (`post_purchase`, EXPERIMENTAL; docs/PAYMENTS.md, "A method kept for later", 6): the payer agrees at
  the checkout that their method is kept for one offer, and one press on the page after the order charges it. The mandate says how
  long it stands (`PaymentMandate.WindowMinutes`, 1 to `MaxMandateWindow`); Core takes one charge, inside the window and the amount,
  asks for a charge whose answer was lost no more once the window ended, but has it looked up (`payment.sync`), and forgets the method then. The charge says `PaymentSession.PayerPresent`: it is customer-initiated, never
  `OffSession`. A decline or a bank that wants the payer ends it `rejected`; there is no page.
- **`SupportPresentCharge`** (`present_charge`): a method that can make that charge. Core refuses such a mandate anywhere else, so a
  gateway written before this one is never asked. A gateway that lists it implements `SavedMethodPayer`.
- **`MandateTrial`** (`trial`, EXPERIMENTAL; the same chapter, 7): one charge the consumer starts, after the payer kept goods sent to
  them on trial. A pre-order's rules (one charge, at most its amount, no interval, `unscheduled`, `save_for_later`), kept apart
  from it because the payer agreed to something else. `pre_order` is unchanged, and a gateway needs no change for it.
  **A Core must hold both agreements to their one charge (core#1456) before its SDK pin is raised to a tag that carries them.**
- **`SavedPaymentMethod.ChargeableUntil`**, and `nildatest.Payments.EndWindows`: Core's job that forgets a method past its window.
- **A shop may sell in several markets** (EXPERIMENTAL; `commercemarkets.go`; docs/COMMERCE.md, "Markets"):
  `CommerceEndpoints.Markets`, `MainCurrency` and `Market` name them, the main prices' currency and where a visitor chooses
  one; `CommerceQuery.Market` and `CommerceMarketOf` say which market a page is drawn for. `CommerceMarketCookie` holds the
  choice. A shop that names none is as before.
- **A shop says that some buyers have their own prices** (EXPERIMENTAL): `CommerceEndpoints.MemberPrices`. Core then lets no CDN
  keep a page of the site, as it does while there is a market. Left out is no, as before, and an older Core ignores it.

### Changed

- Forgetting a kept method no longer lets go of it at the processor while another one, not forgotten, holds the same token.
  Every gateway and consumer keeps working as written.
- **`nildatest.Payments` refuses a second charge of a pre-order through a card that replaced its card**, as Core does since core#1478:
  the old and the new card share the one charge. A test that charged both fails now, as the site would have refused it.
- **`RowAction` writes `always_ask` beside its `Effect`**, for every effect but `none`, as `SettingField` and an ability do. Core reads a button's
  effect from 0.9.14 on and `always_ask` since before that, so the manifest says the same to each; a Core that reads both asks once, as before. A button
  that declares `none`, or no effect, is written as it was.
  **What you do:** nothing in code. After raising the pin, write your `plugin.json` again; a test that holds it to your Go
  declarations is red until then. A manifest written by hand carries both words. No name was added or removed.
- **`MaxManifestContracts` is 32** (was 16), as Core's: the contracts a manifest names in each of `provides`, `requires` and `uses`. A Core
  without the change (0.9.36 and older) refuses the seventeenth.
  **What you do:** nothing, unless you name more than 16; then set `nilda_compat` to the first Core release after
  0.9.36, which takes them.
- **The documents say who may provide and call three of the shop's contracts**, as Core holds them: only the site's shop provides
  `shop.channels/v1` and `shop.tax/v1` and calls `tax.provider/v1`; any plugin may provide `tax.provider/v1`.

## v0.98.0 — 2026-12-28 (sixty admin pages; 152 tables; 32 uses of personal data; all the ids of a term in one call; a wait that does not fit is not waited; a door of the shop: an order's sales tax worked out by a tax service, `tax.provider/v1`, and what was sold where, `shop.tax/v1`; a door of the shop for sales made on a marketplace, `shop.channels/v1`; a checkout field a plugin remembered in the buyer's browser; three refusals that hold a subscription's renewal, `shop.subscriptions/v1`; what the merchant's account at a payment gateway holds and paid out, `payments.account/v1`; a shop may name the bot check its storefront shows, `CommerceEndpoints.Challenge`, and says when its answers change, `commerce.endpoints.changed`; who pays a parcel's import charges and the tax number it was sold under; a buyer's purchase order on an invoice; HMRC's exchange rates, `Reference().HMRCRates`; an invoice for a deposit, `shop.invoices/v1`, to a plugin that asks; a charge whose answer was lost is `pending`; a plugin delivers a product once the shop's owner lets it; a switch or a number read as text is named in the log, and `nildatest.ManifestSettings` tests a plugin with the values Core sends)

**A Core older than this version refuses, whole, a manifest that names one of the four new contracts** (`tax.provider/v1`, `shop.tax/v1`,
`shop.channels/v1`, `payments.account/v1`), at install and at update. A plugin that names one sets its `nilda_compat` to the first
Core release built with v0.98.0.

### Added

- **`API.TermContentIDs`** (`GET /terms/{id}/content-ids`, `taxonomy.read`): the ids of every published item under a term,
  at most `MaxTermContentIDs` (20,000), and the total. A Core without the route answers 404: page with `TermContent` there.
  `nildatest.Site` serves it.
- **`tax.provider/v1`** (EXPERIMENTAL; `taxprovider.go`; docs/TAX_PROVIDER.md; the shop's door D4): a plugin that connects a tax
  service on the merchant's own account works out an order's US sales tax (`quote`), records the sale once it stands (`commit`)
  and takes a refund off the record (`reverse`). `TaxProvider` and `TaxProviderMethods` for the plugin; `Services.TaxProviders`,
  `.QuoteTax`, `.CommitTax` and `.ReverseTax` for the shop; `nildatest.StubTax` to test against. Places in the United States only
  (`TaxProviderCountries`). No answer is never a zero, and the request has no field for a person.
- **`shop.tax/v1`** (EXPERIMENTAL; `shoptax.go`; docs/TAX_PROVIDER.md §6): `sales.by_region`, the shop's sales by region and month as
  sums, for a plugin that watches where a seller must register. `ShopTaxProvider` and `ShopTaxMethods` for the shop,
  `Services.SalesByRegion` for the plugin, `nildatest.ShopTax` to test against.
  Nothing uses either contract until the shop's release that does.
- **`shop.channels/v1`** (EXPERIMENTAL; `shopchannels.go`; docs/SHOP_CHANNELS.md; the shop's door D7): a plugin that sells the
  shop's goods on a marketplace asks how many of each item can be sold (`stock.get`), sets units aside for a pending order
  (`stock.hold`), records each paid marketplace order as an order to ship (`order.record`, once per marketplace order, with
  no buyer's email), reads its parcels (`order.get`), and records the parcels, cancellations and refunds the marketplace made; `buyers.forget` removes a disconnected channel's buyers, or those of the orders it names.
  `ChannelShop` and `ChannelMethods` for the shop; `Services.RecordChannelOrder` and its siblings for the plugin;
  `nildatest.ChannelShop` to test against. Nothing provides it until the shop's release that does.
- **`AttributeField.Remembered`** (EXPERIMENTAL; `shopattributecookie.go`; docs/ATTRIBUTES.md §3a): the shop fills a plugin's text field at
  checkout from a cookie that plugin set with the visitor's consent, so an affiliate's link opened today still names them in next
  week's order. The buyer sees the value and can clear it. `RememberAttribute`, `ForgetAttribute`, `RememberedAttribute`,
  `AttributeCookieName`, `MaxAttributeRemembered`. A shop that does not know the property draws the field empty, as before.
- **`tax_unavailable`, `sales_closed`, `age_restricted`** (`SubscriptionTaxUnavailable`, `SubscriptionSalesClosed`,
  `SubscriptionAgeRestricted`; docs/SHOP_SUBSCRIPTIONS.md): why a shop places no renewal when nothing is wrong with the
  agreement. Each holds the cycle: no charge, no dunning attempt, no failed-payment mail, asked again later, shown to
  the merchant. A shop answers them only from the release built on this one. A plugin built before it rejects the
  unknown code (`SubscriptionRenewalAnswer.Validate`), so `renewal.place` reads as an error: it too charges nothing and
  asks again. But on a retry of a declined charge such a plugin asks only until the date its failed-payment mail named,
  and then gives the subscription up: it can pause or end one that is only held. A site needs the subscriptions plugin
  that knows the codes before the shop that answers them.
- **`payments.account/v1`** (experimental; docs/PAYMENTS_ACCOUNT.md): a payment plugin says what the merchant's account at
  the gateway holds, what it paid out and, when the gateway says, how often it pays out (`PaymentsPayoutSchedule`); the site's shop asks. Read only. `PaymentsAccountProvider`,
  `Services.PaymentsAccounts`. Only the shop may call it and only a payment gateway may
  provide it, which Core enforces from core#1457 on.
- **`CommerceEndpoints.Challenge`** (EXPERIMENTAL; `challenge.go`; docs/COMMERCE.md): a shop may name the bot check its
  storefront shows — `ChallengeTurnstile`, `ChallengeHCaptcha` or `ChallengeFriendlyCaptcha`, never an address. A shop that
  names none is as before.
- `EventCommerceEndpointsChanged` (`commerce.endpoints.changed`, experimental): a shop emits it when a saved setting
  changes what `CommerceEndpoints` answers, such as the bot check; Core asks again only on this.
- **A parcel sent with its import charges paid, and the number its tax was charged under** (`shipping.carrier/v1`, EXPERIMENTAL;
  `shippingcustoms.go`; docs/SHIPPING.md). `Customs.Incoterm` may be `DDP` (`IncotermDAP`, `IncotermDDP`), and `Customs.TaxNumber`
  (`CustomsTaxNumber`: ioss, voec, vat or gst, its country, the number) goes with the declaration. A carrier says which service files
  them: `CarrierService.FilesDDP`, `FilesTaxNumber`. **No carrier drops either in silence**: `CarrierMethods` refuses the label of a
  service that does not say so (`rejected`, `unsupported`) and leaves out its rates, and `Services.CreateShippingLabel` asks `describe`
  first, so a plugin built before this is refused too (`ErrCarrierCustomsUnfiled`), with no label bought. `CarrierService.Unfiled` says
  why. A DAP declaration, or none, is what it was, with no call more. `nildatest.StubCarrier` has `DDP` and `TaxNumbers`.
- **`ShopInvoiceBuyer.PurchaseOrder`** (`shop.invoices/v1`, EXPERIMENTAL): the buyer's own number for the order (EN 16931's BT-13),
  beside `BuyerReference` (BT-10), which repeats it when the buyer has no reference of their own.
- **`Reference().HMRCRates(ctx, at)`** and `HMRCRateSet`: HMRC's exchange rates for the month an instant falls in, in the UK, for UK VAT on
  a price in another currency. A month that is not held is `ErrHMRCRatesNotHeld`, never another month's rates; an older Core answers the
  same. `nildatest.Reference` has `SetHMRCRates`. Needs the Core release built on it.
- **`shop.invoices/v1` tells of an invoice for a deposit, to a plugin that asks** (EXPERIMENTAL; docs/SHOP_INVOICES.md, section 2). `WithDeposits` on
  its four reads answers the kinds `InvoiceKindDeposit` and `InvoiceKindDepositCredit` (`ShopDepositKind`) and, on an order's invoice, `Deposits`: the
  deposit invoices it takes off, each a `ShopInvoiceDeposit` with its VAT per rate. `ShopInvoice.PaymentID` is the payment a deposit's invoice is for;
  `ShopInvoice.TaxDue` what a document itself makes owed. Two events,
  `EventDepositInvoiceIssued` and `EventDepositCreditIssued` (`ShopDepositEventTypes`); `ShopInvoiceEventTypes` stays the three it was. **A plugin that does
  not ask is answered as before**, no new kind and no new field. One that books or declares VAT should ask: in the EU a deposit's is owed when it is paid.
  `nildatest.ShopInvoices` holds the rule.
- **`nildatest.ManifestSettings`** (docs/PLUGIN_SDK.md, the settings section): puts into a test Core what Core would hand
  the plugin at Init, from `plugin.json` and the values an owner saved. It fails the test for a value Core never sends,
  such as the word `"true"` for a switch. `SetSettings` takes any value, as before.

### Changed

- **PAYMENTS: a charge whose answer you did not get is `pending`, never `rejected` with `provider_unavailable`** (docs/PAYMENTS.md): after a
  timeout, a dropped connection or a processor's 5xx, for a kept method (`StartPaymentWithSaved`) and for a delegated credential
  (`StartPaymentWithCredential`). The payer may have been charged, and a rejected charge is over for Core: its consumer may charge them
  again. The rule is said clearly now; no code of the SDK changed. **A payment plugin that answers otherwise must be corrected.**
- **A plugin that delivers orders waits for the shop owner's yes** (`shop.orders/v1`, docs/ORDERS.md), from the plugin-commerce release after
  1.55.0. Until the owner lets it deliver a product, `order.get` answers `paid: false` with the status unchanged and an empty `Email`.
  Keep the order, deliver nothing, write to nobody, and ask again at your next pass: no event announces the yes. Such a plugin is right
  with either version of the shop.
- **`shop.options/v1` and a field's check** (docs/SHOP_OPTIONS.md): `options.undo` may be refused `not_for_kind`, where the groups that would
  return stand on a product that takes none now. `attribute.validate` may be asked again with the same `order_id`, at most four times in one
  press, with other lines, and the last one counts: a plugin that holds a slot under that id replaces its hold.
- **A switch or a number read with `Core.Setting` alone is named in the log when Init is done**, with the reader to use
  (`SettingBool`, `SettingNumber`), never the value. `Setting` answers `""` for both, as it always did: two payment plugins
  compared a switch with `"true"` this way, and it stayed off whatever the owner chose. A plugin that also asks the right
  reader hears nothing.
- **`MaxManifestAdminPages` is 60; it was 40** (Core D-107, amended 2026-12-27). A Core released before that refuses a
  plugin with more than forty pages whole, at install and at update, and keeps the installed version running. So a plugin
  that goes past forty names the first Core release that takes sixty: in `nilda_compat`, and as the version's required Core
  on the marketplace (docs/PLUGIN_SDK.md, the admin_page section).
- **A plugin may declare 152 tables (was 128) and 32 uses of personal data (was 16)**, as Core: `MaxManifestTables`,
  `MaxManifestProcessing`. A Core older than this release refuses a manifest past the old numbers.
- **A `Retry-After` longer than a call can wait is no longer waited.** Past ten seconds, or past the context's deadline,
  `core.API()` returns the `*APIError` at once, where it slept up to ten seconds three times (thirty inside a hook Core
  stops after five). A wait that fits is waited as before. **A bulk job must now pause for `RetryAfter` and go on**
  where it relied on the client to sit out a refusal of 11 to 30 seconds.
- `APIError.RetryAfter` is the server's figure (at most 24 hours); it was cut to ten seconds.
- The comment on `TaxThresholdValue.Counts` names `small_consignments`, where it said `b2c_small_consignments`: compare with the new word.

## v0.97.0 — 2026-12-24 (a payment page its payer left can be ended, `end_session`)

### Added

- **`SupportEndSession`** (`end_session`; docs/PAYMENTS.md, "Ending a payment page"): a method whose payment page can be ended.
  `Payments.Void` then also takes a `redirected` session, and the gateway's `VoidPayment` answers for its page: `rejected` (nobody
  can pay there any more) and, for such a session alone, `pending` (the payer had finished; the money is the gateway's own report,
  so `resolved` is refused) or `redirected` (this page cannot be ended; the consumer hears 409). A gateway that lists it implements `PaymentCapturer`. Once a
  void was asked, `Payments.Confirm` is refused with 409, and once `Confirm` was asked the void is: an ended page is never captured.
  Every gateway written before keeps working: without the token the void is refused as it was. `nildatest.Payments` holds the rules.

## v0.96.0 — 2026-12-23 (doors of the shop: lines somebody else makes and sends, `shop.fulfilment/v1`, its issued documents, `shop.invoices/v1`, its money movements, `shop.ledger/v1`, and customer groups, member prices and members-only products, `shop.groups/v1`; a private page opened to one visitor, `page_access`; the subscription period an order line pays for)

### Added

- **`shop.fulfilment/v1`** (EXPERIMENTAL; `shopfulfilment.go`; docs/SHOP_FULFILMENT.md; the shop's door D6): a plugin that
  connects a supplier, a warehouse or a print-on-demand service says which of the shop's items it fulfils, reads the lines
  handed over to it, and reports what became of them, parcel by parcel. `FulfilmentProvider` and `FulfilmentMethods` for the
  shop; `Services.FulfilmentHandovers` and its siblings for the plugin; `nildatest.FulfilmentShop` to test against. Nothing
  provides it until the shop's release that does.
- **`shop.invoices/v1`** (EXPERIMENTAL, `docs/SHOP_INVOICES.md`, `shopinvoices.go`): the shop's invoices, credit notes and
  corrected invoices as data, for a plugin that sends them electronically or books them. `invoice.get`, `invoices.list` (by the
  day of issue), `invoices.totals` (what a period's documents add up to, the proof an export is whole), `issued.read` (after a sequence, the catch-up; `with_contact` adds the buyers' emails) and `einvoice_status.set` (where a document's electronic copy
  stands; a document is claimed before it is sent, so it is sent once). Three events, `ecommerce.invoice.issued`,
  `ecommerce.credit_note.issued` and `ecommerce.invoice.corrected`, with nobody's name in them. `nildatest.ShopInvoices` is the
  test kit. `asked_minor` is what the shop asks the buyer for on an invoice or a correction now, beside what it had open when it was
  issued. An invoice and its corrections together ask for what the buyer owes, so a consumer may no longer read a correction upward
  as a claim for its whole total.
- **`shop.ledger/v1`** (EXPERIMENTAL, `docs/SHOP_LEDGER.md`, `shopledger.go`): the shop's money movements as facts that never
  change, for a plugin that keeps books: payments, refunds, refunds a bank sent back, disputed money taken and given back, and
  gift cards and store credit that belong to no order's invoice. `facts.read` (after a sequence), `facts.list` (a period) and
  `facts.totals` (the period's sums, to prove a reader holds every fact); `complete` says when the shop's past is not numbered
  yet. `ShopLedgerProvider` and `ShopLedgerMethods` for the shop; `Services.ShopLedger`, `.ShopLedgerPeriod` and
  `.ShopLedgerSums` for the plugin; `nildatest.ShopLedger` is the test kit.
- **`shop.groups/v1`** (`shopgroups.go`, `docs/SHOP_GROUPS.md`; door D8, EXPERIMENTAL): a memberships plugin writes customer
  groups with their prices, their members until a moment, and locks on products only they may buy or see; the shop prices and
  locks by its own rules. `GroupsProvider`, `GroupsMethods`, and `Services.SetCustomerGroup`, `RemoveCustomerGroup`,
  `SetGroupMember`, `EndGroupMember`, `SetProductAccess`, `RemoveProductAccess`, `CustomerGroups`. A member's end is required
  and at most 31 days ahead, so a stopped plugin's memberships run out; its locks stay.
- **`CommerceProduct.MembersOnly`** (`CommerceMembersOnly`; COMMERCE.md §8, EXPERIMENTAL): an item its viewer may see and not
  buy, drawn as a line and a way to join in place of the button.
- **`ShopOrderLine.Subscription`** (`OrderLineSubscription`; ORDERS.md, EXPERIMENTAL): the subscription period a line pays for, on
  the first order and every renewal, so a plugin that gives access for a line gives it until then without owning the agreement.
- **`page_access`, `page.access`, `PageGate`** (`pageaccess.go`; PLUGIN_SDK.md, "A page only some visitors may read";
  EXPERIMENTAL): a plugin opens one PRIVATE page to one signed-in visitor, or says why not. It can only open: with no answer the
  page stays private. Reaches Core (the capability and the question) before a plugin can use it.

### Changed

- `nildatest.Site` takes a page to `private`, as Core does.
- **`nildatest.Site` keeps a content item's version, and refuses a stale one, as Core does. A test that was green may go
  red: the plugin was wrong on a real site.** Every item was at version 1 for ever and a `PATCH` was never refused.
  - An item starts at version 0 and every accepted `PATCH` adds 1. A `PATCH` whose `version` is not the item's is a 409, and
    nothing is written; one that sends no `version` is held to 0, so it is a 409 on any item edited before. Read the item, send
    its `version`, and on a 409 (`APIError.Conflict`) read it again. An `If-Match` that does not hold is a 412.
  - Answers carry `version`, `values`, `excerpt`, `published_at`, `scheduled_at`, `created_at` and `updated_at`, and `body` is
    `{}` for an item with none. What a plugin sends in `values`, `excerpt` and `locale` is kept, where it was dropped.
    `PageBySlug` answers the excerpt, the values and the date too, and only a page in the site's default language: one in
    another language is a 404 without `?locale=`, on a real site as well.
  - `POST /content/{type}/{id}/translations/{lang}` is served.
  - Refused with a 422, as by Core: an item with no title, a status Core has not or may not move to from the present one, and a
    `scheduled` one with no future `scheduled_at`. `pending` and `scheduled` are taken.
  - `DELETE /content/{type}/{id}` answers 204 with no body; a slug is unique per type and language.
  - `SitePage` has `Excerpt`, `Values`, `Version` and `PublishedAt`, and `AddPage` over an id the site has is somebody else's
    edit: one version on.
- The guide's first `PATCH` sends its `version`, and says what a 409 asks for. `form_replacements` and `FormReplacement` say
  what Core does with the declaration: an offer each time the plugin is switched on, and nothing in the hosted build.

## v0.95.0 — 2026-12-22 (a download that can go on where it stopped, `OpenMediaFile`; a renewal's quote names its day, `PeriodStart`)

### Added

- **`API.OpenMediaFile`, `MediaOpen`, `ErrMediaStalled`, `DefaultMediaIdleTimeout`**, `MediaBytes.Status`, `.ETag`,
  `.AcceptRanges`, `.ContentRange`, `.Offset` and `.Total`, and `APIError.ContentRange` (`mediastream.go`; PLUGIN_SDK.md,
  "A download that can go on"; plugin-commerce's security backlog row 29). `MediaFile` has had no total timeout since
  v0.62.0, but a plugin could not pass a visitor's `Range` on, so a cut download of a big file began again at the first
  byte. It now can, with `If-Range`, and is told which part it got; Core's file route has served ranges all along. A part
  whose `Content-Range` does not say which part it is, or not the length that came, is refused rather than handed on.
  Works on any Core that has the file route.
- **`SubscriptionQuoteRequest.PeriodStart`** (`period_start` in `renewal.quote`): the day of the renewal a reminder is about, as
  the subscriptions plugin will place it. The shop's delivery price can change from a day (plugin-commerce's
  `set_subscription_delivery_price`), and a pause or a skip moves a cycle's day where the shop cannot see it, so a reminder
  could name the old price. Optional: a shop that does not know it goes on counting the day itself.

### Changed

- **`MediaFile` stops waiting for a Core that went silent.** Only the caller's `ctx` bounded a read, so one with no deadline
  waited for ever when Core, or its storage, stopped sending midway. After 60 seconds with no byte the read now fails with
  `ErrMediaStalled`. The clock runs only while a read waits: a visitor on a slow line never meets it, however long their
  download takes.
- `nildatest.Site` serves a file as Core does: an `ETag`, one `Range` as 206, 416 with the length for one outside the file,
  and the whole file for an `If-Range` that names other bytes.
- **`SetContentTerms` takes the taxonomy's key as your manifest declares it.** Core answers an item's terms by the key it
  stores, a slug, so with the declared spelling nothing was ever taken off: the old terms were sent back as another
  taxonomy's. PLUGIN_SDK.md says the two spellings of a key ("A taxonomy's key has two spellings").
- `ShopOrder.Email` and ORDERS.md say who is given it: the shop answers the buyer's address only to a plugin that delivers a
  line of that order, and "" to any other. The shop has done so since 2026-11; the text said every plugin got it.


## v0.94.0 — 2026-12-22 (whether a call stands on its own or is a step, `RunKind`; one rule for a form's value, `CheckFormValue`; an erasure's words name nobody's contact; Core's panel cards, known and never declared)

### Added

- **`CallInfo.RunKind`, `RunKind(ctx)`, `RunKindCall`, `RunKindBuild`, `RunKindAutomation`** (contract
  `HookRequest.run_kind`, field 10; `callinfo.go`; PLUGIN_SDK.md, "A call of its own, or a step"; plugin-commerce's
  security backlog row 340). A step of a build or of an automation rule reached a plugin through the same caller kind as
  a call Core had just asked the person about, so a plugin could not tell "asked at this call" from "nobody was asked
  here". Core now says which. Set by Core's own code, never from the payload; empty from an older Core, on Core's own
  hooks, on a service-desk call, on the importer's and on the batches of a bulk run the assistant carries on, and to be
  read as "not asked". `build` and `automation` do not say a person approved the run. Additive, and it changes no
  decision: what a build or a rule may run is Core's gate, as before. Reaches three repositories: this one, Core (to set
  it) and the commerce plugin (to read it, once this is tagged).
- **`CheckFormValue`, `EmptyFormValue`** (`formvalue.go`; PLUGIN_SDK.md, "Another door of yours to the same save";
  plugin-commerce's security backlog row 341). The rule Core's form door holds a value to — type, bounds, length,
  choices, format, a Media id — for a plugin's own door to the same save, which had to keep a copy that a change in
  Core's never reached. `TestTheFormValueRuleIsCores` holds it equal to Core's source until Core's door calls it.
- **`EffectPanelCard` and `EffectPanelSecretCard`: Core's own cards for its admin panel, which a plugin may not declare**
  (`effect.go`; PLUGIN_SDK.md's effect table). Core confirms some of its own acts only by a person's tap on a card in
  the site's admin panel (its D-120 A), and refuses both words in a manifest at install. The SDK now knows them, so its
  vocabulary and rule table are Core's again (`Effects()` lists them, a rule has Core's `PanelOnly`), and refuses them
  where Core does: on an ability and a row button at `Init`, and when a `SettingField`, `FormField` or `RowAction`
  marshals. Nothing a plugin could install changes: the SDK refused both words before, as ones Core does not know.

### Changed

- **A kept, held or linked record's `kind` and `note` may not carry an email address, a phone number or a street address**
  (`privacycontact.go`; PLUGIN_SDK.md, "Answering privacy requests"). Both are the plugin's own free text, shown to the
  site's owner and kept in the site's privacy log, so a guest's contact in one is a new copy of what the erasure removed,
  and nothing refused it. `PrivacyErasure.Validate` now does, for the three alike, naming the record and what its text
  reads as and never repeating it: a clear email address, a phone number of 7 to 15 digits written as one, a house number
  with a street word (in the languages Nilda ships). Dates, counts, amounts, legal citations and record numbers pass, and
  so does every note the commerce and booking plugins send today. No exported name changes. A text the check
  cannot read passes: a panic in it is logged, never the plugin's. A plugin that writes a
  person's contact into a note must stop: `Serve` answers the erase with this error, and `nildatest.CheckPersonalDataHolder`
  fails on it. Reaches two repositories: this one and Core, whose `checkErasure` holds the same rule.

## v0.93.0 — 2026-12-20 (what an erasure kept about addresses it was not asked about, `PrivacyErasure.Linked`)

### Added

- **`PrivacyErasure.Linked`, `PrivacyLinked`, `PrivacyLinkMerged`, `PrivacyLinkTypedByAccount`, `MaxPrivacyLinked`**
  (`privacy.go`; PLUGIN_SDK.md, "Answering privacy requests"). An erasure's answer named only records Core asked about,
  so what it had to keep about an address it was NOT asked about — an address the site's owner merged into the erased
  customer, one the person's account typed, kept for the site's unsubscribe list until the list takes it — had no place,
  and the commerce plugin could only log a count (its CM-99). `Linked` counts it by kind, link and basis, with a note,
  and names no address: the answer goes into the site's privacy log, where an address nobody asked about would be a new
  copy of what was just erased. `Validate` holds the kind, a known link, a count of 1 to `MaxPrivacyRecords`, a basis
  Core knows, each kind, link and basis once, and at most 32 entries. Additive: left out when empty, so an answer
  without it is byte for byte the wire an older Core reads, and an older Core ignores it (it decodes into its own
  struct). `nildatest.CheckPersonalDataHolder` now also fails a second erase that keeps more `Linked` entries. Reaches
  three repositories: this one, Core (to show it to the owner beside the kept and held records) and the commerce
  plugin (to send it, only once this is tagged).

## v0.92.0 — 2026-12-18 (the catalogue effect, `EffectCatalogue`; an effect only on a field that takes a value; what a marketing plugin relays)

### Added

- **`EffectCatalogue`: what buyers see or can buy, asked of the assistant only** (`effect.go`; PLUGIN_SDK.md's effect
  table). The owner's rule of 2026-12-18, after Shopify's Sidekick, which drafts every change to a store for the
  merchant to review while the merchant's own edits save at once and their own automations run: a change to a product,
  a variant, its stock, its options or its words moves no money, so `EffectMoney` mislabelled it — Core's form question
  says "This moves money". Its rule (Core's `Rule.AssistantOnly`, a new column beside `AlwaysAsk`): the assistant's and
  a connected app's call is asked before every call, whatever the connection's level (`AlwaysAsks` is true), in words
  that name no money; a person's own save on the plugin's screen is not asked for it (`Effect.AssistantOnly`); a build
  or an automation the person approved may run it. `effectRule.loses` names the loosening — money → catalogue loses
  "asks the person on their own screen too, and never runs in a build or an automation" — so Core's update review shows
  it. A bin entry may say it too (`TrashRestoreEffects`). SDK-first: tagged before Core's release that knows
  `catalogue` (core `claude/effect-catalogue`, which pins this tag), so a Core before that one refuses a plugin
  declaring it at install (`aheadOfCore`: "effect catalogue", removed once Core's change is on its main).

### Changed

- **`shop.marketing/v1`: what a marketing plugin relays and suppresses** (docs/SHOP_MARKETING.md §6; doc only, no
  API change). A consumer relays through `consent.withdraw` only the entries of Core's list whose `source` is `link`,
  `provider` or `withdrawn`, never `plugin` or its own `plugin:<key>`; and puts a provider's report on Core's list with
  `SuppressMarketing` only when the shop's answer leaves the address withdrawn or does not know it — never after
  `changed: false` with `state: subscribed`, which Core would stamp at its own later moment and every reader would take
  for the latest act. The shop reads every entry on Core's list as a withdrawal, a late one included (the second review
  of the shop's provider, 2026-12-18).

- **Only a form field that takes a value declares an `effect`** (`adminform.go`; PLUGIN_SDK.md, "An always-ask form
  can ask only for what a save changes"). Core refuses the whole manifest for an effect on a `stat`, a `message` or a
  `repeater` itself — "only a field that takes a value has an effect — a repeater's own fields declare theirs" (core
  `internal/plugin/adminform.go`, validateForm); the shop met it on 2026-12-18, after door D3 had put `none` on two
  repeaters and three stats. `FormField`'s marshalling and `PageForm.Validate` now refuse it in Core's words, at the
  top of a form and in a repeater's row (naming the repeater). A repeater's own fields keep theirs, and Core asks for a
  repeater by them. A plugin.json written by hand is held by reading it back into a `PageForm` and calling `Validate`
  in a test. `TestTheValuelessEffectRuleIsCores` holds the rule and its sentence to Core's source.

## v0.91.0 — 2026-12-18 (a plugin's own words in files, `nilda.Words`; why a processor declined, `FailureReason`; a priced record's restore asks as money)

### Added

- **A plugin's own words, in one format every plugin uses: `translations/<lang>.json`** (`words.go`; PLUGIN_SDK.md,
  "Words you draw or send yourself"). The owner, 2026-12-17: the standard translation path, nothing hardcoded. One flat
  JSON file per language beside plugin.json, named by a lowercase tag (`de`, `pt-br`, `es-419`), keyed by NAME
  (`checkout.payment_declined`), en.json the source; `nilda.MustLoadWords(embedFS, nilda.WordsDir)` reads them,
  `words.T(locale, key, args)` answers the exact language, each shorter tag, the next tag of a browser's list, English
  or the key — never blank — and leaves a mail's Liquid as written; `words.Language(locale)` is the language a page is
  then in. `"admin."` keys alone generate plugin.json's `translations` block, keyed by the English as Core looks a
  label up, base languages only, refusing what Core refuses there (`ManifestTranslations`);
  `"mail.<template>.subject|text|html"` generate a mail's `defaults` (`EmailDefaults`); `InEveryLanguage` fills a
  per-language field such as `TestHint`; `Exact`, `HasKey`, `Keys`, `KeysIn` and `Languages` read what is there.
  `nildatest.CheckWords` holds them: a key missing in any of the six languages (`nilda.ShippedLanguages()`); in every
  file, a key English lacks, a translation equal to the English (`SameAsEnglish`, per key or per language), a lost
  placeholder, a brace that is no hole, a hole of the wrong namespace (`{name}` in a mail, Liquid outside one, any hole
  in an admin label), a mail subject past 200 characters; a key Go names that en.json lacks (a literal or a constant
  of the same package, at `T`, `English`, `InEveryLanguage`, `HasKey`, the plugin's own wrappers `KeyFuncs`, on the
  receivers `WordsVars` names); dead words (an admin key plugin.json does not show, a mail key of an undeclared mail); a
  stale plugin.json (`NILDA_UPDATE_WORDS=1` writes each generated entry where it is or after the last of its object, in
  the file's own indentation and line ends, and never deletes one; an entry the files do not generate fails unless its
  language is in `KeepTranslations`; a mail's html the words do not own beside a subject and text they do is named);
  Core's bounds on the block, counts, bytes and characters; a member named twice in one object of plugin.json; and a
  string or rune literal in non-test Go with Arabic-script letters — a translation hardcoded in Go. `_examples/gateway`'s payer page uses it, a whole sentence per payment status, its `lang` the
  language its words are in. The format differs from Core's own catalogues by design: Core keys by the English
  sentence, a plugin by name.
- **`TrashItem.RestoreEffect`, what putting a binned record back does** (`trash.go`; PLUGIN_SDK.md, "The site's
  recycle bin"). The owner's G15, 2026-12-17: a restore that brings back something priced asks as money. A plugin says
  `nilda.EffectMoney` when it bins a record that prices something — a discount or its code, a product or variant with
  its price, a fee, a tax rate, a shipping rate — and Core's assistant tool `trash_restore` then asks the person before
  every such restore, as for a money ability, whatever the connection's level. It is the abilities' own vocabulary: a
  webhook says redirect, a store policy publish, and the restore asks as that effect does; any other record says nothing
  (or `EffectNone`) and its restore asks at the connection's level, as before. `nilda.TrashRestoreEffects()` lists what
  it may be — none, publish, and every effect that asks each time and that the assistant carries out itself; `Validate`
  refuses any other. On the wire it is `restore_effect` on
  `PUT /plugin-trash/{kind}/{id}`, always sent (`"none"` for none): the Core that reads it reads a body without it — a
  plugin built on an older SDK — as money, what cannot say asks; an older Core ignores it.
  `nildatest.TrashEntry.RestoreEffect` shows what the fake bin kept.
- **`nilda.ShopTipOfferedBy`** (`"nilda_ecommerce.tip"`): the offer name of the tip the shop itself offers at its checkout
  — money, never goods — on a basket line, an order line and an event line, so a plugin counting goods leaves it out by
  the constant (ATTRIBUTES.md, SHOP_EVENTS.md, SHOP_OPTIONS.md).

- **`FailureReason`, why a processor declined, said so a payer can act on it** (`paymentreason.go`; PAYMENTS.md §3,
  "FailureReason"). A gateway that reports `declined` may add one of a closed set — `insufficient_funds`, `card_expired`,
  `incorrect_details`, `limit_exceeded`, `not_supported`, `authentication_failed`, `contact_bank`, `try_again_later`
  (`nilda.PaymentFailureReasons()`) — on `PaymentRejection` and `PaymentStartResult`; Core keeps it on
  `PaymentSession.FailureReason`. A reason beside any other code, or outside the set, is refused by the SDK on the
  gateway's side, so an author's mistake fails in their tests; a fraud verdict is never a reason. A consumer words code and reason for the payer from its own translation files;
  `FailureMessage` is the processor's own words, for the owner. Core never refuses a report for its reason: one it does
  not know is dropped and the decline kept; a Core pinning an earlier SDK ignores the field. `nildatest.Payments`
  carries it as Core does, and clears it whenever Core writes its own code.

## v0.90.0 — 2026-12-17 (the shop's marketing consent, `shop.marketing/v1`, EXPERIMENTAL; Core's suppression list for plugins; the browser beside an order's hashed email)

Additive. The site owner decided on 2026-12-17 that an unsubscribe anywhere withdraws marketing consent everywhere; an
email-marketing plugin and an ad plugin were blocked on two doors.

Added:

- `shop.marketing/v1` (EXPERIMENTAL, `docs/SHOP_MARKETING.md`, `shopmarketing.go`): `contacts.list`, `contact.resolve`,
  `consent.withdraw` and `order.contact` — the shop's consents with their moment and source, pending never subscribed,
  withdrawals written back from a provider, an order's buyer only while subscribed. `MarketingProvider` /
  `MarketingMethods` (found by `Serve`), the `Services` helpers, `MarketingConsentChanged` and
  `DecodeMarketingConsentChanged` for `ecommerce.marketing_consent_changed`, which gains `sequence`.
- `ContractWrite.Final`: a write that records a person's own act no plugin may reverse names no undo and says why
  (`WRITE_COMMANDS.md` §2 rule 4). `ParseContract` refuses a write with neither an undo nor a final, or with both.
- The capability `marketing_suppressions` (`CapMarketingSuppressions`) and `Core.MarketingSuppressions`,
  `Core.SuppressMarketing`, `Core.LiftMarketingSuppression` over Core's `/plugin-suppressions`; Core's event
  `email.suppressed` (`EventEmailSuppressed`), which never carries the address. Needs a Core with the door. A plugin's
  report only stops marketing mail; every withdrawal is a change; a lift keeps the entry, marked `Lifted`
  (`MarketingSuppression.Lifted`, `CoreEventData.Lifted`); sources `SuppressedByWithdrawal` and `SuppressedByPlugin`
  (the event names no plugin's key, the reader's own included; the list names the reader's own); a plugin lifts at most
  `MaxLiftsPerDay` in any 24 hours (HTTP 429, `SuppressionLiftLimitCode`); a lift of an address already lifted answers
  `Lifted` true and changes nothing, so a retry whose answer was lost reads as done; only an unsubscribe moves the
  moment a lift is compared with (a bounce or a complaint does not); a page's `More` false says nothing further is
  settled yet, never that the list ends; a Core that can only read refuses the read with HTTP 503.
- `AdIdentifiersAnswer` (`shop.events/v1`'s `ad_identifiers.get`) carries, on an allowed answer only, the browser the
  order was placed from: `client_user_agent`, `client_ip_address`, `event_source_url`, and `fbp`, `fbc`, `ttp`, `ttclid`,
  `epik` where `ad_storage` was granted too (`SHOP_EVENTS.md` §7); `ValidateAdBrowser`, `AdBrowserKept`. Past the hash's 48-hour window an
  allowed answer says `hash_expired` and carries the browser fields alone (kept seven days).
- nildatest: `ShopMarketing` (a fake shop of the new contract) and `Suppressions` (a fake of Core's list and its event).
## v0.89.0 — 2026-12-17 (door D3: priced options and buyer-chosen amounts, EXPERIMENTAL)

Additive. The shop's door D3 (`docs/SHOP_OPTIONS.md`): an options plugin writes priced option groups onto the shop's
products, the shop prices them inside its own pipeline and keeps them on the order line; and a variant's amount can be
the buyer's (pay what you want, a donation, a tip). The browser never sends a price.

Added:

- Contract `shop.options/v1` (`ContractShopOptions`, experimental): `options.set` / `options.undo` (write commands,
  record `product_options`, events `ecommerce.product_options.set` / `.undone`) and `options.get`. Types `OptionGroup`,
  `OptionChoice`, `OptionsSetRequest`, `OptionsGetRequest`, `OptionsGetAnswer`, `OptionsWriteAnswer`, refusals
  `OptionsRefusals()`; `OptionsProvider` / `OptionsMethods` (Serve finds the provider by itself); the plugin's
  `Services.SetProductOptions`, `UndoProductOptions`, `ProductOptionsOf`.
- The one rule for a buyer's picks: `ProductOptions.Pick` → `PickedOptions` (with `Key()` naming a line by its picks and
  `Choices()` to pick the same again) or an `*OptionPickError` (`required`, `too_few`, `too_many`, `not_a_choice`,
  `not_offered`, `too_short`, `too_long`, `type`).
- `BasketChoices` (option picks and `amount_minor`), carried by `AddToCartRequest.Choices`; the add refusals
  `CommerceChoicesNeededCode`, `CommerceChoiceRefusedCode`, `CommerceAmountRefusedCode` and `CommerceChoiceRefusal`.
- `CommerceEndpoints.ItemOptions` and its answer `ItemOptionsAnswer` (`ShownOptionGroup`, `ShownOptionChoice`,
  `ShownChosenAmount`, `DecodeItemOptionsAnswer`): what a widget draws, each price as the viewer pays it.
- `ChosenAmount` (`DefaultChosenAmount`, `Validate`, `Check` → `*ChosenAmountError`) and `ParseBuyerAmount`, which
  refuses rather than rounds.
- `ShopOrderLine.LineID`, `.Options` (`OrderLineOption`, `OrderLineChoice`), `.ChosenAmount`; `ShopEventLine.LineID`;
  `CatalogVariant.BuyerChoosesAmount` and `.HasOptions`.
- Door D2 for checkout extras: `AttributeDescription.Lines` (`AttributeLineOffer`, at most `MaxAttributeLines`): items
  the shop offers at checkout for a plugin; `AttributeValidateRequest.OrderID`: the id the order will have, for a hold
  (a delivery slot) a plugin keeps until the order is paid or called off.
- After the review by the options and checkout-extras plugins (round 2): a choice may be picked several times
  (`OptionChoice.MaxQty`, `MaxOptionChoiceQty`; a group's min and max count units; `PickedChoice.Qty`,
  `OrderLineChoice.Qty`), a text group holds up to 2000 characters (`OptionGroup.Long` draws it as a textarea),
  `OptionsGetAnswer.PricesIncludeTax`, `OrderLineOption.Plugin`; for D2, `AttributeLineOffer.PresetsPercent`
  (`MaxAttributeLinePresets`) with `ChosenAmount.Percent`, `AttributeValidateRequest.Delivery` (`AttributeDelivery`,
  `DeliveryShipping`, `DeliveryLocal`, `DeliveryPickup`, `DeliveryNone`), `AttributeBasketLine.Chosen`
  (`AttributeChosenLine`) and `.OfferedBy`; `ShopOrderLine.OfferedBy`, `ShopEventLine.OfferedBy`;
  `CatalogVariant.Unlisted`.
- nildatest: `OptionsShop` (the shop's side in memory: `AddProduct`, `AddGiftCard`, `SetChosenAmount`,
  `SetPricesIncludeTax`, `PriceLine`, `Events`) and `OptionsConformance`, the cases a shop's provider is held to
  (`OptionsShopUnderTest`), quantities and the wind-down's `groups: []` included.

Core: `CommerceEndpoints.ItemOptions` is ahead of Core (`aheadOfCore`); the contract file is relayed once Core builds
against this version.

## v0.88.0 — 2026-12-14 (the typed shapes carry every field Core sends)

Additive. The typed structs of Core's resources carried only the fields someone had copied, so a field Core added was
dropped without a word. `TestTheTypedShapesCarryEverythingCoreSends` (it replaces the site-audit-only
`TestTheSiteAuditShapesCarryEverythingCoreSends`) now holds every typed shape to every field Core's struct writes — or,
for an input, reads — with a short reasoned list of what is deliberately left out and a pending list that may only shrink.

Added:

- `User`: `UpdatedAt`, `Roles` (sent only where Core's admin list sends them), `AvatarMediaID`, and the author profile
  — `Bio`, `AuthorSlug`, `ProfilePublic`, `JobTitle`, `Location`, `Pronouns`, `Website`.
- `Term.ImageMediaID`; `NewTerm.ImageMediaID` and `NewTerm.Meta`.
- `MenuItem`: `Badge`, `Icon`, `IconActive`, `CSSClass`, `Locale`; `NewMenuItem` the same, and `LabelOverride`.
- `HoldingPage.FrontPage`: the page `/` serves, which a plugin looking for its widget's own page should pass over.
- `MediaItem`: `Tags`, `FolderID`, `FocalX`, `FocalY`, `SrcSet`, `Blurhash`, `DominantColor`, `SourceWidth`,
  `SourceHeight`, `SourceSize`, `Placeholder`, `DownloadOnly`, and the file's own words `Title`, `Caption` and
  `Description` (Core migration 0456).
- `MediaItem.Parent`, a new `MediaParent` (`ID`, `Title`, `Restricted`, `Trashed`): the content item the file was
  uploaded to, nil for none. Held to Core's `media.Parent` in both directions.

Not yet carried (pending, each a nested shape needing its own type): `MenuItem`/`NewMenuItem` `mega` and `visibility`;
`MediaItem` `derivatives`, `credit`, `ai_generated`. Left out on purpose: `User` `social_links`, which Core sends as
base64.

## v0.87.0 — 2026-12-13 (a gateway's form destinations, `form_action`; site import: an old site's forms — snapshot version 6)

Additive. Core #1142 added a manifest field, `form_action`: the https origins a payment gateway's pages send the payer
to by a `<form>` (its processor's hosted checkout). Core puts them in the `form-action` directive of the site's
Content-Security-Policy while the gateway is switched on.

Added:

- `MaxManifestFormActionOrigins` (8, a count): how many origins `form_action` may list. `TestTheManifestBoundsAreCores`
  holds it to Core's `maxFormActionOrigins`.
- PLUGIN_SDK.md §5, "Where a gateway's pages send the payer (`form_action`)": what an origin may be (one plain
  lower-case https origin; no port, path, query, user, space, quote, `;`, `,` or `*`; not an address, `localhost` or a
  public suffix; no duplicates), that only a `payment_gateway` may declare it, and that an update adding an origin
  waits for the owner's approval. The SDK has no manifest type of its own: Core and `nilda plugin check` validate it.
- PAYMENTS.md §4 "The manifest": a pointer to that section for a gateway whose checkout is a form POST.
- `SiteAuditFinding.PageWhere` (`page_where`, a map of page URL to sentence): where on each page a broken link sits —
  "in the page body", "in the page layout" or "in the custom field <key>", in the snapshot's language. Core #1151 sends
  it; the SDK dropped it until now. It names the field, never its value. `TestTheSiteAuditShapesCarryEverythingCoreSends`
  now holds every site-audit type to every field Core's struct writes, not only the other way round.

- Site import, **snapshot version 6** (`SiteReaderSnapshotVersion` 5 → 6; Core compares it for equality, so a reader and Core move to
  6 together). Every addition is optional and left out when empty, so a site without them writes the bytes version 5 wrote:
  - `Site.Forms` (`forms`), a list of `SourceForm`: an old site's contact form as what it ASKS — its fields (`SourceFormField`:
    type, name, label, required, choices, placeholder), its consent box (`consent_field`, a field of type `consent`), the send
    button's words and the sentence it shows once a message is sent. Where it SENT is never part of it: no address, no mail
    template, no header; `recipient_domain` holds the domain alone, for the report. `TestAFormHasNoPlaceForWhereItSends` pins the
    shape. A form's shortcode names it by `source_id` (the post id) or by `hash` (Contact Form 7 5.8+).
  - `MediaItem.Description` (`description`, the attachment's own text) and `MediaItem.ParentSourceID` (`parent_source_id`, the item
    the file was attached to).
  - `Comment.AuthorURL` (`author_url`, the commenter's website, as the source gives it).

## v0.86.0 — 2026-12-12 (Core asks a plugin which media it shows)

Additive. Core's where-used index reads Core's own records only, so a picture a plugin keeps by its Core media id —
a shop's product photo — looked unused, and the library's delete, "make private", focus point and alt text (the
assistant's `media_delete`, `media_set_private`, `media_set_focus`, `media_alt_set`) treated a photo a live product
shows as nothing's. Core now asks the plugin.

Added:

- `MediaUsageHook` (`media.usage`), admitted by the `media.read` grant, never by `hooks`: Core asks a plugin that
  subscribes it and holds `media.read` which of some media ids its own records use. Request `MediaUsageRequest`
  (`{"media_ids": [...]}`, at most `MaxMediaUsageIDs` = 100), answer `MediaUsageResult` (`{"uses": [...]}`), one
  `MediaUse` per record (`media_id`, `kind`, `id`, `name`, `live`). Any use makes the picture in use: Core refuses to
  delete it or make it private. A live use (visitors see it now) also makes Core ask the owner before a re-crop or a
  new alt text. A subscribed plugin that does not answer makes Core refuse the change and name it (fail closed).
- `DispatchMediaUsage(ctx, hook, payload, fn)`: routes the hook, refuses a request of more than 100 ids, drops any use
  of an id that was not asked, and cuts each name to `MaxMediaUseNameBytes` (200 bytes) at a character boundary.
- Needs a Core that asks it; until then Core never calls the hook (`coreahead_test.go` lists it as ahead of Core).

## v0.85.0 — 2026-12-11 (a row press, a bulk run and a form save can be taken back; a gateway supersedes its own dispute; in step with Core's main)

Additive. Nilda's D-120 C (2026-12-11): everything the assistant does can be taken back. Its presses of a plugin's row
buttons, its bulk runs and its form saves land on Core's AI changes ledger like its ability calls, and said "undo it in
the plugin"; they now declare their way back in the vocabulary an ability does (v0.66.0). And the SDK is back in
step with Core's main of 2026-12-11 (`e11d57e`). Five guards that read Core's source had failed beside it, though CI,
which clones this repository alone, skips them. Core removed nothing a plugin uses.

Added:

- `RowAction.Undo` and `BulkAction.Undo` (`undo`, an `AbilityUndo`), `PageForm.Undo` (`undo`, a `FormUndo`: `resave` —
  Core takes an edit back by saving the previous values again —, `create`, a new row's way back, and an edit's
  `by`/`check`/`no_undo`/`compensation` flattened beside them).
- `AbilityUndo.Bin` (`bin`): the change moved a record to the site's bin with `Core.Trash`, and Core takes it back by
  restoring that entry; the call's way back is its `Target` alone. On abilities too (Init carries `AbilityUndo.bin`,
  proto field 5). `AbilityUndo` and `FormUndo` marshal as plugin.json writes them (`MarshalJSON`/`UnmarshalJSON`).
- `AdminActionResult.Undo`, `AdminBulkActionResult.Undo` (Core keeps the latest batch's: name the run) and
  `AdminFormResult.Undo` (`undo`, a `*WayBack`).
- `InitResult.AdminPages`: the pages plugin.json declares, read by `Serve` alone — Init refuses a way back Core could not
  take (the rules of an ability's, with the action as the change; a button of effect `none` or a person's own act
  declares none; `resave` never over a file, gallery or secret field, nor on a form with a card filled per row,
  `FormSection.Extra`, whose fields Init cannot see), and each answer's `undo` the declaration does not
  call for, or that breaks it, is taken off before Core reads it.
- `MaxWayBackArgsBytes`, `MaxUndoKindBytes`, `MaxUndoIDBytes`, `MaxUndoVersionBytes`: Core's bounds on a way back, now
  held by `Serve` for abilities as well.
- `UndoWarnings(abilities, pages)`: what changes something and declares no way back — warnings, never errors; `Serve`
  logs them at Init.
- `nildatest.ManifestAdminUndo`: holds plugin.json's row, bulk and form ways back to Init's, and writes them with
  `NILDA_WRITE_MANIFEST=1`.
- `EffectUninstall`, `EffectUnrecoverable`, `EffectEndpoint` and `EffectSecretOnCard`: Core's four new effects, and
  their rules — each asks before every call. The last three are applied only by a person's tap on a card (Core's
  `OnCard`), and an inverse (`AbilityUndo.By`) of such a change must keep that. `EffectSecretOnCard` is Core's reading
  of a call, never a declaration: `Serve` refuses it on an ability, and a `SettingField` or `FormField` with it does not
  marshal, as Core refuses it at install.
- `Payments.SupersedeDispute(ctx, id, by)` (`POST /payments/disputes/{id}/supersede`, EXPERIMENTAL until Core serves
  it), `PaymentDispute.SupersededBy` (`superseded_by`) and `DisputeCarriesMoney`: a gateway closes its own dispute that
  another of its disputes on the same payment carries — one money movement its processor showed twice, such as PayPal's
  reversal of a capture and the claim that is its case (plugin-paypal P-33) — even after a verdict of lost, so the payment
  is not counted lost twice. Core refuses (409) a supersede that would make money vanish (one of a dispute with no
  amount, the whole payment, among them); once a dispute carries another's money, a report of it that still holds money
  is kept at no less than that, its verdict taken, and one in another currency is refused (409). Core answers 404 for a dispute that is not the gateway's. `nildatest.Payments` decides it as Core does; a superseded dispute takes no report that
  would change it there too.
- `RowAction.Validate` (and `MarshalJSON`, which calls it): a button's effect by Core's `validateRowActionEffect` —
  known, not `none` beside `always_ask`, and never `credential`, `sign_in` or `secret_on_card`, which name a value a
  person types. A `RowAction` that breaks it does not marshal, and `Init` refuses one among `InitResult.AdminPages`,
  naming its page. Core refuses these on a list or report page; the SDK refuses them on every page, since a button
  elsewhere is never pressed.

Fixed:

- `RowAction`, `SettingField`, `FormField` and `PageForm` marshal through the SDK's wire encoder, as the struct
  without the method does: `<`, `>` and `&` in their words are no longer written `\u003c`, `\u003e`, `\u0026` under an
  encoder that does not escape HTML, so a plugin.json written from Go holds byte for byte against Core's corpus.

Changed (the test kit):

- `nildatest.Payments.Decide` refuses a person's resolve of a payment still waiting at its card reader, after asking
  the gateway first (`payment.sync`), as Core's `Decide` does since its audit of 2026-12-04. If the look-up reports the
  money, the payment resolves on the gateway's word. A test that resolved a waiting reader's payment by hand now gets
  Core's refusal; report the payment from the gateway instead, or reject it.

### Documentation

- The site's bin: an entry stays for the earlier of the plugin's own stay (`TrashItem.ExpiresAfter`, at most
  `TrashRetention`) and the site's bin period — the person's setting, which may keep entries indefinitely (D-120). No
  change to `TrashItem.Validate`.
- "Who saves them": a secret setting may also be typed by the person on the assistant's hand-off card
  (`secrets_on_card`, Core's D1 as amended 2026-12-10), and a value for a `delete_permanent` field is refused naming
  your screen.
- The guards that hold the payment routes and the kit's `Decide` to Core read Core's new route group (the writes whose
  key the payment tables keep) and its new `decisionRefused`. The routes themselves did not change.
## v0.84.1 — 2026-12-11 (Core's site build is a caller kind of its own)

Additive, a security fix tagged at once (`docs/RELEASE_TRAIN.md`, rule 2), cut from v0.84.0 so a consumer can pin it
without the work waiting on `main` for v0.85.0.

Added:

- `CallerKindSiteBuild` (`site_build`): Core's site build calls a plugin's abilities as a kind of its own, where it
  called as `ai` before, so a plugin can tell the build from the site's assistant (plugin-commerce's security backlog
  row 338, item 1: the shop let the assistant publish products marked `sample` because the build, calling as the
  assistant, had to). `ViaAssistant` stays true on its calls and an ability's arguments from it are held to the
  schema as the assistant's are; `Callers` may name it. Let the build do what the assistant may not only when the kind
  is this one: an older Core sends the build as `ai`, and Core sends `site_build` only to a plugin whose manifest's
  `sdk_version` is v0.84.1 or later.

## v0.84.0 — 2026-12-09 (a visitor tool's refusal carries a code an agent can act on)

Additive. A visitor tool that said no reached Core only as words; an agent that wanted to know WHY had to read them.

Added:

- `RefuseVisitor(code, message)` and `VisitorRefusal{Code, Message}` (`visitorrefusal.go`): return it from
  `VisitorTool.Run` and the refusal goes to Core as before — the plugin's answer, `codes.Unknown`, its words — with its
  code beside them in an `ErrorInfo` of domain `VisitorRefusalDomain` (`visitor_tool.nilda.dev`). A code is a short
  lowercase word (`out_of_stock`, `cart_expired`); one of another shape is dropped and the words still go. A Core that
  does not read the code reads the words, as before.
- `VisitorRefusalCode(err)`: the code a refusal carried — Core's side, and a test's.

### Documentation

- `shop.events/v1`: `total_minor` and `refunded_minor` are defined, so a subscriber can tell what an order is worth now
  (`total_minor − refunded_minor`): refunded is every refund that succeeded, an edit's included, never a chargeback; the
  worth is what the order owes, at most the money taken less the refunds (while the order goes on, what it still owes
  counts as taken), so a refund of an instalment, a duplicate payment given back or an edit that lowered the order
  never reads as a full refund. No change to the types or to `Validate`.

## v0.83.0 — 2026-12-04 (an ad plugin's hashed email, only with the buyer's consent — door D1)

- THE BUYER'S HASHED EMAIL FOR AN AD NETWORK (door D1, `shopadidentifiers.go`, `SHOP_EVENTS.md` §6). EXPERIMENTAL, part of
  `shop.events/v1`: method `ad_identifiers.get` (`ShopAdIdentifiersGet`). The shop gives an ad plugin no address
  (shop.orders/v1 gives it only to a plugin that delivers a line); it answers one order's email HASHED by a network's rule,
  and only when the order's consent snapshot says `ad_user_data` granted. `AdIdentifiersRequest{OrderID, Scheme}` →
  `AdIdentifiersAnswer{Found, Allowed, HashedEmail}`, `Validate` on both (a hash without consent, or anything but 64
  lower-case hex, is refused). `HashEmailForAds(email, scheme)` and `AdEmailSchemes()` — `AdEmailSHA256` (trim, lower
  case) and `AdEmailGoogle` (Gmail's dots and +tag dropped as Google asks). `AdIdentifiersProvider` /
  `AdIdentifiersMethods` for the shop (Serve finds it), `Services.AdIdentifiers` for the plugin.
  `TestTheAdIdentifiersMethodIsDoorD1s` holds the shop's `shopadidentifiers.go` to it.

## v0.82.0 — 2026-12-03 (a row button says what a press does)

Additive. Core's U5 (2026-12-02): the assistant's press of a plugin's row button asks the person before every press,
whatever a connected app was granted, unless the button declares it need not.

Added:

- `RowAction.Effect` (`effect`): what a press does, in the vocabulary of `Ability.Effect`. `EffectNone` lets the
  assistant press it on a connected app's grant; a button that declares nothing, or any other effect, is asked of the
  person every time. An older Core ignores it (and lets an unmarked button run on the grant).


## v0.81.0 — 2026-12-01 (the price line beside every price)

Additive. A legal fix (Germany PAngV § 3, Austria ECG § 5(2); commerce shop-gap-table T-12): a consumer's price must say
whether it includes VAT and whether delivery comes on top, wherever it is shown. A shop could place that line only on its
own product page (an `Extra` key its template placed), so a grid's tile, a related or upsell tile and a search hit showed
the price alone; Core learns no shop's `Extra` keys, so the line needed a field of Core's own.

Added:

- `CommerceProduct.PriceNote` (`price_note`): the shop's line about tax and delivery ("incl. VAT, plus delivery"), in the
  call's language, which Core draws beside every price it draws for the product, as it draws `UnitPrice`. Empty draws
  nothing. One plain line of at most `MaxCommerceNote`; `CommerceProduct.Validate` holds it. An older Core ignores it.
- `CommerceSearchHit.PriceNote` (`price_note`): the same line beside a search hit's price; `CommerceSearchAnswer.Validate`
  holds it to the same rule.

## v0.80.0 — 2026-12-01 (a product says the assistant wrote its words)

Additive. A legal fix (EU AI Act Art. 50(2), commerce CM-82): Core marks its own AI-written pages, but a storefront
product widget is drawn from a `CommerceProduct`, which had no word about who wrote it, so a product whose title and
description the site's assistant wrote was drawn on the public shop page unmarked.

Added:

- `CommerceProduct.AIGenerated` (`ai_generated`): a `CommerceAIRecord` when the site's assistant wrote the words the
  product is answered with (a translation carries its own record); nil — the default, and what an older plugin sends — is
  a person's words. Core draws the mark from it in the form of its own AI-written pages. An older Core ignores it.
  EXPERIMENTAL until Core draws it.
- `CommerceAIRecord` (`capability`, `model`, `at` — the keys of Core's own record) and its `Validate`, which
  `CommerceProduct.Validate` calls: `capability` a token of at most `MaxCommerceAICapability` (64), `model` one plain
  line of at most `MaxCommerceAIModel` (128) or empty. `model` and `at` are optional; a zero `at` is left off the wire.

Changed:

- `EffectDeletePermanent` is a person's own act, as Core holds it (#91): Core refuses an ability, a settings field or a
  form field with it at every door and names your admin screen. Keep such an action on a screen; give the assistant a
  bin-backed delete instead.

## v0.79.0 — 2026-11-30 (a settings page shows whether it works)

Additive. A gateway's Settings showed fixed text: whether the key just saved works was on a separate report page the
owner had to find, and nothing said so after a Save.

Added:

- `AdminPage.Status` (`status`): on a settings page, the key of one of the plugin's own report pages. Core asks that
  report when the page opens, after a successful Save, and on a "Check connection" button, and draws its status above
  the form. An older Core ignores the key.
- `AdminReportResult.Status` (`status`) and `ReportStatus` (`ok`, `headline`, `reason`): the report's one-line answer,
  green or red, with a reason when not ok. `MaxReportStatusHeadlineLen` (120) bounds the headline; the reason is held to
  `MaxAdminNoticeLen` (300).
- `ReportStatus.Validate`, and `AdminReportResult.Validate(page)` now checks the status too.
- `AdminPage.ValidateStatus(pages)`: Core's install rule — only a settings page names a status, and it names a report
  page of the same manifest.

## v0.78.0 — 2026-11-30 (a gateway's decimal places per currency; a settings field can ask before an assistant changes it)

Additive. Two changes.

**A gateway states its processor's decimal places per currency.** A money fix (booking BACKLOG G4-digits): amounts are
ISO 4217 minor units, and a processor may take fewer decimal places than ISO gives (PayPal takes HUF and TWD in whole
units only), so a consumer computing a deposit could ask for an amount the processor refuses.

**The policy effect.** Core reads the word from its own vocabulary (core #822). A setting such as booking terms, a
privacy notice or "Take bookings online" publishes on save, but `EffectPublish` lets a connector's grant answer and
`AlwaysAsk` beside it is refused, so nothing made the assistant ask before changing one.

Added:

- `PaymentMethod.CurrencyDigits` and `PaymentOption.CurrencyDigits` (`currency_digits`): ISO code to the decimal places
  the processor takes, 0 up to the currency's ISO 4217 minor unit. Core passes the asked currency's entry on.
- `PaymentOption.DigitsFor(currency)`: the stated digits, or ISO 4217's when nothing was stated (an older Core or
  gateway), so a consumer can round to it unconditionally.
- The describe dispatch refuses a `currency_digits` key that is not an ISO 4217 code in capitals, or a count outside 0 to
  the currency's minor unit, as Core does. `nildatest.Payments` passes the entry on as Core does.
- `EffectPolicy` (`"policy"`): what the business holds its customers to. Asked before every call, like money; not a
  person's own act, so the field needs no `Secret` and its value stays readable. The SDK writes `always_ask` beside it.
  On a `SettingField`, a `FormField` or an `Ability`. A Core before core #822 refuses a plugin that declares it at
  install (an effect it does not know), so raise your `nilda_compat` with it.

## v0.77.0 — 2026-11-30 (an always-ask form can ask only for what a save changes)

Additive. Core already reads the key (core #804): the shop's forms that move money asked before every save, including a
save that only flips a mail tick.

Added:

- `PageForm.Ask` (`ask`) and `AskChangedFields` (`"changed_fields"`, the one value): narrows `always_ask` so the form asks
  only when a field the save changes declares an effect that asks (a field that declares none counts as money). Empty asks
  before every save, as before. An older Core ignores the key and asks before every save, the stricter reading.
- `PageForm.Validate` refuses any other value of `ask`, and `ask` on a form without `always_ask`, as Core's `validateForm`
  does; `MarshalJSON` therefore cannot write either.

## v0.76.0 — 2026-11-27 (a money form names its button and asks before it saves)

Additive. Core already reads both keys (core #709, SH-I7): a plugin form had one generic Save, and on a refund form
that Save moved money at once.

Added:

- `PageForm.SaveLabel` (`save_label`): the Save button's words — "Refund 3 items". Empty reads "Save", as before.
- `PageForm.Confirm` (`confirm`): a sentence the person confirms before the save runs. Empty: no question of the
  plugin's. On an `always_ask` form Core shows its own warning first and this sentence beside it.
- `PageForm.Validate`: Core's rule for the two, `save_label` at most `MaxManifestLabelLen` (120) characters and
  `confirm` at most `MaxManifestHelpLen` (500, Core holds it to a help text's bound), neither holding a control,
  invisible or direction-changing character (Core's `hiddenRune`; a Persian half-space is spelling and passes). A form
  that sets neither always passes.
- `PageForm.MarshalJSON`: refuses what `Validate` refuses, so a `plugin.json` written from Go cannot carry a value Core
  refuses at install. The list of invisible characters is held to Core's by `TestTheFormsHiddenCharacterRuleIsCores`.

## v0.75.0 — 2026-11-25 (the basket door, and a widget pattern's cost)

Additive, but for one rule Core already enforces: a widget field `Pattern` with no `MaxLength`, or one that costs too much,
now fails `WidgetDef.Validate` (and Init) — Core drops such a widget from the describe answer since core #608, so the SDK
says so when the plugin starts instead. SDK-first for the basket door: Core does not keep `basket` among a shop's
endpoints yet (on `aheadOfCore`), so until the Core release that mirrors it `req.Shop.Basket` is empty.

Added:

- `CommerceEndpoints.Basket` (`basket`, EXPERIMENTAL): a GET answering the visitor's basket as JSON, `{"lines":
  [{"sku", "qty"}, ...]}`, same-origin from the visitor's browser, `Cache-Control: no-store`, changing nothing. Modelled
  on the shop's own door (plugin-commerce's `GET /shop/api/cart`). A widget asks it to reconcile its adds and to know
  whether the basket holds only a look — the one case a look quote's saving is the checkout's.
- `BasketAnswer` / `BasketLine` with `Validate` (at most `MaxBasketLines` = 100 lines, a plain SKU of at most
  `MaxPaymentLineSKU` bytes, 1 to `MaxBasketLineQty` = 9,999 units; a SKU may stand on two lines) and
  `HoldsOnly(LookQuoteRequest)`; `DecodeBasketAnswer` (at most `MaxBasketBody` = 256 KiB, one object, `lines` an array,
  the keys `sku` and `qty` spelled exactly — a browser's script does not forgive Go's default `"SKU"` — the shop's other
  keys ignored).
- `nildatest.Basket`: asks a shop's route as a widget's script does and fails the test on an answer
  `DecodeBasketAnswer` refuses or one not marked `no-store`.
- `MaxWidgetFieldPatternInsts` (2,000) and `MaxWidgetFieldPatternWork` (1,000,000), Core's pattern-cost rule
  (`patternsCostLittle`): a pattern needs a `MaxLength`, compiles to at most 2,000 instructions, and instructions ×
  `MaxLength` is at most 1,000,000. Held to Core's constants by `TestTheWidgetFieldLimitsAreCores`.

Changed:

- `aheadOfCore` no longer lists the widget limits, `widget.check`, `look_quote` or the widget render's `shop`: Core has
  them (core #608–#616), so every guard holds them again. `basket` is on it until Core keeps it.

## v0.74.0 — 2026-11-25 (the look quote: CommerceEndpoints.LookQuote, and a widget learns the shop's doors)

Additive. SDK-first: Core does not keep `look_quote` among a shop's endpoints yet and sends no `shop` on a widget render
(both on `aheadOfCore`), so until the Core release that mirrors them a widget's `req.Shop` is nil — no shop — and no
widget asks a look quote.

Added:

- `CommerceEndpoints.LookQuote` (`look_quote`, EXPERIMENTAL): a POST taking `LookQuoteRequest` as JSON and answering
  `LookQuoteAnswer`, or `LookQuoteRefusal`, same-origin from the visitor's browser (the basket cookie goes with it),
  `Cache-Control: no-store`. What up to 12 of the shop's variants cost together as a basket of their own — each line at
  the visitor's price, the shop's automatic discounts on that set and the total — before anything is in the basket.
  Modelled on the shop's own door (plugin-commerce's `POST /shop/look/quote`). The answer is plain text, to be escaped;
  a caller shows a saving only when the visitor's basket holds nothing else.
- `LookQuoteRequest` / `LookQuoteLine` (1 to `MaxLookQuoteLines` = 12 lines, 1 to `MaxLookQuoteQty` = 10 of each, no SKU
  twice), `DecodeLookQuoteRequest` (at most `MaxLookQuoteBody` = 4 KiB, no unknown field, nothing after the object);
  `LookQuoteAnswer` / `LookQuoteAnswerLine` / `LookQuoteDiscount` with `Validate` (an ISO 4217 currency, the SDK's
  availability words, no negative figure, subtotal = the lines, total = subtotal − the discounts, at most
  `MaxLookQuoteDiscounts` = 20 discounts of at most `MaxLookQuoteLabel` = 200 characters of plain text) and
  `ValidateFor(request)`; `LookQuoteRefusal` with `Validate` and `Status`, and its codes `LookQuoteUnavailable`,
  `LookQuoteChoiceRequired`, `LookQuoteMixedCurrency` (409), `LookQuoteBadRequest` (400), `LookQuoteTooManyRequests`
  (429), `LookQuoteError` (500).
- `AvailabilityShort` (`short`): a look quote's line asking more units than the shop can sell now. Never in a catalogue
  feed.
- `WidgetRenderRequest.Shop` (`shop`): the active shop plugin's `CommerceEndpoints` as Core kept them, nil when no shop
  is active — so a widget of any plugin calls the shop's `AddToCart`, `Cart` and `LookQuote` instead of hard-coding a
  path that is the shop's private choice.
- `nildatest.LookQuote`: asks a shop's route as a widget's script does and fails the test on a request or an answer the
  types refuse, or an answer not marked `no-store`.
- `TestTheShopsDoorsAndTheWidgetsPageAreCores`: every key of `CommerceEndpoints` and `WidgetRenderRequest` is on Core's
  struct, or on `aheadOfCore`.

## v0.73.0 — 2026-11-24 (widget value limits, a widget's own render cap, widget.check)

Additive. A widget that declares none of it is the bytes it was, on the wire and in Core. SDK-first: Core does not read
the new keys yet and never asks `widget.check` (they are on `aheadOfCore`), so until the Core release that mirrors them the
limits are ignored, every widget renders under 64 KiB, and no warnings are shown.

Added:

- `WidgetField.MaxLength` (`max_length`) and `Pattern` (`pattern`, a Go RE2 regexp, matched unanchored) on `text`,
  `textarea` and `email`; `WidgetField.MinItems` / `MaxItems` (`min_items`, `max_items`) on a repeater's rows, a gallery,
  a multiselect and a checkbox — Core's own validation names, held to Core's source by `TestTheWidgetFieldLimitsAreCores`.
  Bounds: non-negative, `MinItems` not above a set `MaxItems`, `MaxWidgetFieldLengthCeiling` (100,000 characters),
  `MaxWidgetFieldItemsCeiling` (1,000), `MaxWidgetFieldPatternLen` (500 bytes), the pattern compiles.
- `WidgetDef.MaxHTMLBytes` (`max_html_bytes`): a widget's own render cap; 0 is `MaxWidgetHTMLBytes` (64 KiB), at most
  `MaxWidgetHTMLBytesCeiling` (256 KiB).
- `WidgetDef.Validate`, which checks those declarations only. `Serve` refuses Init for a plugin whose widgets fail it,
  naming the widget and the field.
- `HookWidgetCheck` (`widget.check`), `WidgetChecker`, `WidgetCheckRequest`, `WidgetWarning` (`path`, `code`, `message`),
  `ValidateWidgetWarnings` and its bounds `MaxWidgetCheckWarnings` (50), `MaxWidgetCheckMessageLen` (300 characters),
  `MaxWidgetCheckPathLen` (200 characters); a message or path holding a control or bidi character is refused. Both are
  plain text, which Core escapes and re-validates. `Serve` subscribes and answers it for a `WidgetProvider` that
  implements `WidgetChecker`; an answer past a bound is an error, not a list.
- `nildatest.Widgets` and `nildatest.CheckWidget`.

Security:

- `golang.org/x/net` v0.62.0 (was v0.60.0; `x/text` v0.43.0 and `x/sys` v0.49.0 come with it): GO-2026-6860, quadratic
  text-node coalescing in `x/net/html`, which `HTMLBody` reaches through `html.ParseFragment`. A plugin that pins this
  release builds with at least x/net v0.62.0 (Go's minimal version selection).

## v0.72.0 — 2026-11-21 (a language may declare 3,000 translation strings)

Mirrors Core (2026-11-21, owner: "if we need to raise it, raise it"): the shop was at 1,484 strings in each of its five
languages against 1,500. Nothing added to the surface; a bound relaxed, so a manifest that installed before still installs.

Changed:

- `MaxManifestTranslationStrings` is 3000 a language (was 1500). The byte bounds — `MaxManifestTranslationLocaleBytes`
  (768 KiB a language, what an admin reading in it downloads) and `MaxManifestTranslationBytes` (3 MiB in all, what Core
  stores) — and `MaxManifestTranslationLen` (500 characters) are unchanged, so a plugin at every bound costs what it did.
  Past 3000 Core refuses the manifest at install in the same words, naming 3000 (`translations.<lang>: declares more than
  3000 strings`). A Core older than the one that raised it still refuses past 1500: pin the Core release that carries it
  before you ship more than 1,500 strings in a language.

## v0.71.0 — 2026-11-19 (the shop import: shop.import/v1, its import calls, private uploads, HTMLBody, Core's import doors)

Additive, and EXPERIMENTAL: door D10, `shop.import/v1` (`docs/SHOP_IMPORT.md`, `shopimport.go`), phase A — the
catalogue, the owner's act and the read. The import plugin writes an old shop into the shop through it, in the shop's
neutral records; Core relays it from the release built on this version.

Added (the import):

- `ContractMethod.Import`: an IMPORT CALL. `ParseContract` holds it to answered by the provider, fallback `block`,
  idempotent, agent `none`, and a request requiring `import: {id, planned}` (`ImportCall`, `ReadImportCall`,
  `MaxImportCallID`, `MaxImportPlanned`). Core relays it only for a caller holding `import`, under its own marker
  `plugin:<caller>:<id>` (quiet callbacks, the job's own rate allowance), to one provider, never from a cache, up to
  `MaxImportInputBytes`.
- `shop.import/v1`: `settings.answer`, `records.put` (the import call; budget 15 s), `records.list` (agent `read`),
  `publish.plan`, `publish.prices`, `publish.apply`, `publish.undo`. `ShopImportProvider`, `ShopImportMethods`, the
  plugin's `Services.ShopImportSettings`, `Services.PutShopImportRecords`, `Services.ShopImportRecords`,
  `Services.PlanShopImport`, `Services.ShopImportPrices`, `Services.ApplyShopImport`, `Services.UndoShopImport`; the
  envelope `ShopImportBatch` of `ShopImportRecord`s (`ShopImportRecordOf`, `Decode`) with `ShopImportSettings` and
  `ShopImportConvert`; one data type per kind (`ShopImportKinds`: category, tag, attribute, product, variant, links,
  review, coupon); the answers' types; constants for the methods, kinds, platforms, outcomes, holds, statuses and money
  answers. The contract's schema bounds every field (lengths, patterns, values, list sizes) and checks each record's data
  by its batch's kind, so Core refuses a malformed batch before the shop is asked.
- A contract type's field may carry a `contract` tag (`len`, `items`, `props`, `pattern`, `enum`, `min`, `max`), which the
  contract file's schema is generated from. No earlier contract's file changed.
- `nildatest.Services.ImportPlugin` (Core for a plugin holding `import`), `nildatest.ErrImportNotGranted`, and
  `ServiceCallLog.ImportMarker` / `ImportPlanned`: the desk relays an import call as Core does.
- `ServiceContract.CallerCapability` (`"caller_capability"`): a capability every call of the contract needs, whatever the
  method — `shop.import/v1` requires `import` of every caller, not only of `records.put`; `ParseContract` refuses an import
  call in a contract that does not, and a capability no contract may require. `ServiceContract.Closed` (`"closed"`): every
  object of the contract's schemas is closed (`shop.import/v1`: encoding/json reads keys case-blind, so an open schema let
  `"KIND"` beside `"kind"` reach the provider); `ParseContract` refuses an open object in a closed contract, as it still
  refuses a closed one elsewhere. `Serves` checks a request against its method's schema itself before decoding it. (The
  security review of D10-a, F1 and F2.)
- `nildatest.Services.SetImportEnabled`, `nildatest.ErrImportOff` (Core's 409 `plugin_import_off`) and
  `nildatest.ErrProviderNotNamed` (Core's 422 `provider_not_named`); the desk checks an import contract's grant and switch
  before it reads the request, for every method (F8).
- The desk refuses, as Core does (review round 2, N3), a request whose object names one key twice: 422 `VALIDATION`
  with details reason `key_given_twice` and `at` the object's JSON path (`nildatest.ErrKeyGivenTwice`,
  `*nildatest.KeyGivenTwice`) — an exact repeat anywhere, and inside an object whose schema declares `properties` a
  repeat under Unicode simple case folding; the keys of a free-form map (`additionalProperties: {schema}`: `sku_pairs`,
  `tax_class_rates`) are the caller's data, so "abc" and "ABC" are two. The grant first, then the keys, then the schema.
- The neutral records as the shop needs them (D10 §1.4 amendments 8–11): `ShopImportPricing.TaxStatus` (`taxable`,
  `shipping_only`, `none`; empty is taxable) replaces `Taxable`, whose zero value sold an item untaxed; `ShopImportParcel.Virtual`
  (an item nothing is delivered for); `ShopImportSettingsResult.Currency` and `ShopImportShopSettings.Currency` may be empty (a
  shop that has chosen no currency yet, which is the one that may adopt the old one); `ShopImportApplyRequest.Validate`.
- `API.UploadPrivateMedia`: a file uploaded PRIVATE from the insert (Core's `POST /media` with `private=true`), for a file
  that is sold or handed over — an import plugin's copy of an old shop's download (D10 §1.2) — which never has a public
  address; UploadMedia then a PATCH to private left a moment in which it had one. A keyed private upload is another request
  than a public one of the same key and file. `nildatest.Site` takes `POST /media` as Core does (multipart `file`, `alt`,
  `private`; `write:media`).
- `HTMLBody`, `HTMLImage`, `HTMLBodyLeft`: HTML as a Core body — headings, paragraphs, inline formats, links, lists,
  quotes, code, rules, tables and pictures in Core's editor's node vocabulary, each picture's address the caller's (its
  copy in Core), what could not be carried named (pictures, `embed`, `form`, `script`, `shortcode`). An import plugin's
  product description kept only its paragraphs (`TextBody`); D10 §1.2 asks for the description as a Core document.
  `golang.org/x/net` is now a direct requirement (it was an indirect one through gRPC).
- `publish.apply` and `publish.undo` of `shop.import/v1` are import calls (`"import": true`), as `records.put` is:
  `ShopImportApplyRequest.Import` and `ShopImportUndoRequest.Import` (`ImportCall`, required) name the job — the same id as
  its batches — and the act's rows, so Core opens each page quietly, as its own import publish runs; the act's page edits
  fired a content.published webhook, automation and author notice for every product (D10 §1.4 amendment 17). The nildatest
  desk opens an import call with a fresh request id the provider sees (`CallOf(ctx).RequestID`, so its callbacks carry
  `CallHeader`), recorded as `ServiceCallLog.RequestID`.
- `ShopImportActPage.Live` (`ShopImportLive`: `kind` product | category, `source_id`, `path`; the contract's new
  pattern `sitepath`): each page of `publish.apply` names what it made live and its public path, so the import plugin can
  redirect the old shop's addresses (D10 §1.4 amendment 22). Additive: an answer without it is still a whole answer.
- Core's doors for an import plugin (`pluginimport.go`; core internal/pluginimport, S4 and S5), typed:
  `API.LookupImported` (the import map: `ImportFound`), `API.AddImportRedirects` / `API.RemoveImportRedirects`
  (`ImportRedirect`, `ImportRedirectResult`, `ImportRedirectRemoval`), `API.ImportCheckpoint` (`ImportSafetyCopy`),
  `MaxImportBatch`, `MaxImportReason`, `ErrImportAnswer` (an answer that is not one result per one asked). A plugin wrote the
  bodies by hand and tested them against a server of its own. `nildatest.NewImports` fakes the doors as Core answers them
  (`Imports.Map`, `Serve`, `Redirects`, `Checkpoints`, `Lookups`, `RefuseCheckpoints`, `Core`, `Handler`; `ImportRule`), and
  the fake's `import` capability carries `manage:import`.


## v0.70.0 — 2026-11-18 (bulk actions, staff permissions, a form card filled per row, the storefront's language and search)

Additive, and EXPERIMENTAL: bulk actions, staff permissions and a form card filled per row (commerce plan 11.5, 11.6
and the owner's custom product fields). Core reads them from the release that carries the `plugin_bulk_action` tool;
an older Core ignores them (and reports them among the keys it does not know) and the plugin's pages work as before.

Added:

- `AdminPage.BulkActions` (`BulkAction`: key, label, confirm — required, fields, always_ask, permission; `MaxPageBulkActions`,
  `MaxBulkActionFields`), the hook `admin.bulk_action` (`AdminBulkActionHook`, `AdminBulkAction`,
  `AdminBulkActionResult`, `BulkRowResult`, `BulkOpen`, `DispatchAdminBulkAction`) and the bounds `MaxBulkBatch` (50
  ids a call) and `MaxBulkSelection` (5000 rows a run) — `adminbulk.go`.
- `PermissionDecl` and `RolePreset` for the manifest's `permissions` and `role_presets` (`MaxManifestPermissions`,
  `MaxManifestRolePresets`), and `Permission` on `AdminPage`, `RowAction`, `PageForm`, `BulkAction` and `Ability` —
  `permissions.go`.
- `FormSection.Extra` and `AdminFormResult.Fields` (`MaxExtraFormFields`): one card of a form whose fields the plugin's
  load answers per row.

Also additive and EXPERIMENTAL: the storefront in the page's language and the shop's search suggestions (commerce plan
3.6 and 11.9). Core sends both from the release built on this version; an older Core sends no locale and never asks.

Added (language and search):

- `CommerceQuery.Locale` and `CommerceLocaleOf(ctx)`: the language the page is drawn in, on every commerce hook (the
  `locale` key of the products, product, product_for_content, count and facets payloads), lifted into the context for
  `Product` and `ProductForContent` as the viewer is. A value that is no lowercase language code is none.
- `CommerceEndpoints.SearchSuggest`: a GET answering `CommerceSearchAnswer` (`Query`, `Corrected`, `Suggestions`,
  `Products` of `CommerceSearchHit`), held by `CommerceSearchAnswer.Validate`; `MaxCommerceSearchSuggestions` (8),
  `MaxCommerceSearchHits` (20), `MaxCommerceSearchText` (100).


## v0.69.0 — 2026-11-18 (account-page sections, purchase options on the product page, renewal recovery, 128 events)

Additive, and EXPERIMENTAL: the subscriptions plugin's "a view in the buyer's My Account" and the loyalty plugin's points
tab (`docs/SHOP_ACCOUNT_SECTIONS.md`). Core relays it from the release built on this version, and stamps each answer's
route prefix from that release.

Added:

- `shop.account.sections/v1` (`shopaccountsections.go`), provided by a plugin with a section, used by the shop:
  `sections.describe` (`AccountSectionsRequest`, naming the site's account page) → `AccountSectionsAnswer` of `AccountSection` (key, label per language with English required, the
  plugin's own path under its route_prefix, a position hint). `AccountSectionsProvider`, `AccountSectionsMethods`, `AccountSectionPageURL`,
  `ValidAccountSectionPath`, `UnderRoutePrefix`, `AccountSectionID`, `AccountSectionHref`, `AccountSectionView`,
  `AccountSectionParam`, `WriteAccountSection`, `AccountSectionHeaders`, `MaxAccountSections`, `MaxAccountSectionLabel`,
  `MaxAccountSectionPath`, `MaxAccountSectionOrder`. The section is fetched by the buyer's browser from the plugin's own
  route through Core's proxy, so it answers for the account Core's session names; no request carries a user id.
- The shop's side: `Services.AccountSections`, `AccountSectionsFrom`, `AccountSectionsResult`, `ProvidedAccountSection`,
  `AccountSectionOutsideRoutes` — a provider naming a path outside its own route prefix loses its whole answer.
- `ServiceAnswer.RoutePrefix`: the answering plugin's route_prefix, stamped by Core (never the plugin's word).
- `nildatest.Services.RoutePrefix` gives a test provider the prefix the desk stamps.

Changed:

- `MaxManifestEmits` is 128 (was 32), as Core's `maxEmitDecls` now is: the bound only stops a runaway list; the
  shop reached 32 with an event still to declare.

Additive, and EXPERIMENTAL: the storefront half of door D3 (P02 subscriptions). Core's add-to-cart offers a product's
subscription plans beside the one-time purchase; Core reads them from the release built on this version, and an older
Core ignores them.

Added (purchase options):

- `CommerceProduct.Plans` (`[]CommercePlan`): a plan's `ID`, `Name`, `Interval`/`IntervalCount`, `SubscriptionCycles`
  (inline), `Cancel`, and the shop's own prices for the call's viewer — `Price`, `OldPrice`, `UnitPrice`, `LaterPrice`
  (exactly when `discount_cycles` is above 0). `CommerceChoice.Plans` (`[]CommerceChoicePlan`): the plans offered on one
  combination, at its prices. `MaxCommercePlans` (10), `MaxCommercePlanID`.
- `CommerceProduct.Validate` holds them: at most ten, none on a pre-order, distinct ids, a name, a rhythm and terms
  `plan.set` takes, a price, a later price exactly when the discount ends, a choice naming only the product's plans.
- The add-to-cart contract (docs/COMMERCE.md §8, "Purchase options"): the chosen plan arrives as `selling_plan`; a plan no
  longer offered on that SKU is refused 409 `{"code":"plan_unavailable"}`, never added without it.

Renewal recovery:

Additive, and EXPERIMENTAL: the subscriptions plugin's open items 2 and 4 (plugin-subscriptions docs/DOORS_NEEDED.md).

Added:

- The card updater: `Payments.ReportMethodUpdated` (a gateway reports a kept method its processor changed, by the token
  it was kept under: `PaymentMethodUpdate`, `PaymentMethodUpdateResult`, `MethodUpdatedByNetwork`), and
  `HookPaymentSavedUpdated` (`payment.saved.updated`) to a consumer implementing `SavedMethodWatcher`
  (`PaymentSavedUpdate`); `SavedPaymentMethod.UpdatedAt`. `nildatest.Payments` keeps it as Core does: once per
  processor event, never on a forgotten method, a token nobody kept `Matched: 0`; `Delivery.Saved`.
- `PaymentSessionParams.Agreement` and `Cycle`: the payer pays a renewal's cycle on-session, holding the cycle as a
  kept method's charge does (409 for the second); `ErrCycleNotHeld` when the Core reached does not echo the cycle back.
  `nildatest.Payments` holds it so, a late payment on an expired one included (the cycle's duplicate, as Core books it).
- `shop.subscriptions/v1`: `renewal.pay_link` and `method.update_link` (`SubscriptionLinksProvider`,
  `SubscriptionPayLinkRequest`, `SubscriptionMethodLinkRequest`, `SubscriptionLinkAnswer`, `Services.RenewalPayLink`,
  `Services.MethodUpdateLink`); refusals `no_renewal`, `renewal_closed`, `no_account`; `method_updated`'s `source`
  (`SubscriptionMethodByNetwork`, `SubscriptionMethodByBuyer`) and `renewal.failed`'s `by_buyer`.
- `RefundRefusalOf` (`RefundRefusal`, `RefundRefusalExceedsPaid`, `RefundRefusalLostChargeback`): the numbers Core
  decided on when it refused a refund past what the payment can still give back — paid, what a lost chargeback
  returned, refunded, still refundable. Its sentence says only that the bank returned "part"; a consumer telling its
  owner what is still owed to the payer reads these instead of guessing (false for an older Core, which sends none).
  `nildatest.Payments` answers it as Core does.


## v0.68.0 — 2026-11-17 (doors D5 and D11, shop.rewards/v1 and shop.subscriptions/v1, TermContents)


Additive, and EXPERIMENTAL: commerce plan 2026-11-05 §1J doors D5 and D11, for the subscriptions (P02) and loyalty (P08)
plugins. Core reads both from the release built on this version.

Added:

- `PaymentChargeParams.Agreement` and `Cycle`, echoed on `PaymentSession`: the renewal a charge of a kept method is for.
  Core keeps at most one charge per consumer, agreement and cycle that is paid or still deciding (409 for another); a
  refused or expired cycle may be charged again, and a late answer for a cycle paid meanwhile is booked with
  `PaymentSession.DuplicateOf` naming the charge holding the cycle — refunded once that charge resolves, and cleared
  (you are told again) when it ends without money instead. `MaxPaymentAgreement`, `MaxPaymentCycle`.
  `nildatest.Payments` holds the cycle as Core does: a late answer WITH MONEY for an expired charge, while another charge
  holds its cycle (paid or still deciding), is booked as that charge's duplicate; money on a rejected charge is refused
  409, and a late pending with no money too. When the holder ends without money its oldest duplicate whose money is
  staying is promoted; when it resolves, its duplicates' consumers are told again; a duplicate a refund or chargeback held
  back is settled again when that ends, and a held one a person accepts takes the free cycle. `Payments.ExpireByHand`
  expires a charge as only a row edited outside Core can be — the one way a test reaches a duplicate.
- `ObligationsListHook`, `ObligationsWindDownHook`, `Obligation`, `ObligationsRequest`, `ObligationsAnswer`,
  `WindDownRequest` (`WindDownUninstall`, `WindDownDisable`), `WindDownResult`, `ObligationsHolder` and
  `DispatchObligations`: a plugin's live obligations, named before a switch-off or an uninstall and wound down before
  the uninstall; `ObligationsRequest.For` names the plugin a provider of a contract it uses is asked on behalf of.
  `MaxObligations`, `MaxObligationKind`, `MaxObligationText`.

Also added, for the same two plugins — two contracts the shop provides, both `"status": "experimental"` (outside the v1 promise until their first
plugin ships green on them), each built on the write-command pattern (`WRITE_COMMANDS.md`):

- `shop.rewards/v1` (`shoprewards.go`, `docs/SHOP_REWARDS.md`): `credit.issue` / `credit.undo`, `discount.issue` /
  `discount.undo`, `issued.get` — store credit and single-use codes a loyalty plugin gives a buyer, honoured by the shop.
  `RewardsProvider`, `RewardsMethods`, `Services.IssueStoreCredit`, `Services.IssueRewardDiscount`, `Services.UndoReward`.
- `shop.subscriptions/v1` (`shopsubscriptions.go`, `docs/SHOP_SUBSCRIPTIONS.md`, doors D3 and D9): `plan.set` /
  `plan.undo`, `agreements.get`, `agreements.list`, `renewal.place` / `renewal.undo`, `agreement.stop` /
  `agreement.resume`, `renewal.quote`. `SubscriptionsProvider`, `SubscriptionsMethods`, `Services.PlaceRenewal`.
- `SubscriptionCycles` on `SubscriptionPlanRequest` and `SubscriptionAgreement` (`discount_cycles`, `min_cycles`,
  `max_cycles`, `MaxSubscriptionCycles`) and the refusal `past_max_cycles` (`SubscriptionPastMaxCycles`).
- Refusals from the money review: `limit` (`RewardLimit`), `charging` (`SubscriptionCharging`), `over_agreement`
  (`SubscriptionOverAgreement`), `delivery_unavailable` (`SubscriptionDeliveryUnavailable`), `account_refused` (`SubscriptionAccountRefused`).
- `RewardBinned` (`binned`) and `RewardIssued.PurgesAt`: issued.get's state for a code the owner deleted that is in the
  site's recycle bin until `purges_at` — still the buyer's, nothing to give back for it yet; `undone` now also means
  deleted for good.
- `ShopOrder.CustomerUserID` (shop.orders/v1, additive): Core's account id of the signed-in buyer.
- `Serve` finds a `RewardsProvider` and a `SubscriptionsProvider` by itself, as it finds the shop's other doors.

TermContents (many terms' items in one call):


Additive. Mirrors Core's `GET /api/rest/v1/terms/content` (core, 2026-11-17): a page that lists many terms — a
storefront's category facet — read each term with its own `TermContent`, one round trip and three Core queries per
term; 200 categories were 200 calls and 600 statements on a Cloud site's pool of five connections.

Added:

- `API.TermContents(ctx, termIDs, nilda.TermContentQuery)` → `map[string]nilda.TermContentPage` keyed by term id: for
  each term the page and total `TermContent` answers for it alone (`Limit`, `Offset` and `IncludeChildren` apply to
  each term). One call per `nilda.MaxTermsPerCall` (100) distinct ids, sent one after another; one query each in Core.
  A term Core does not have is absent; an id named twice is read once; no ids is no call. `taxonomy.read`.
- `nilda.TermContentPage` (`TermID`, `Total`, `Items []ContentRef`) and `nilda.MaxTermsPerCall`, Core's
  `taxonomy.MaxTermsPerBatch` (`coreapi_test.go` holds the two equal when Core is beside the SDK).
- nildatest: the fake site answers `GET /terms/content` as Core does — order kept, repeats folded, an unknown term
  absent, more than 100 ids or none a 422, `read:taxonomy` required — from the same list `GET /terms/{id}/content`
  pages.

An older Core answers `GET /terms/content` with 422 (it reads "content" as a term id): a plugin that must run on one
calls `TermContent` per term when `TermContents` answers `APIError.Validation`.

## v0.67.0 — 2026-11-16 (security: secrets redacted when printed, no redirect from the OIDC token endpoint, dot segments refused, an ended licence takes no money)

Additive: `String`, `GoString`, `Format`, `LogValue` (and `MarshalJSON` on `Core`) on `Core`, `API` and `OIDCClient`. Tagged at once under the release train's rule for security and money fixes.

Fixed (the 2026-11-16 hunt):

- `nilda.Core` no longer prints its datastore password. `core.Log().Info("x", "core", core)`, `%+v` and slog's own
  handlers wrote `DatastoreDSN` — the plugin's Postgres role and its password — in clear, and `%+v` the owner's
  settings and the API token with it. `Core` now has `String`, `GoString`, `Format`, `LogValue` and `MarshalJSON`,
  which show its plain fields and the DSN with its password `[redacted]`; the field itself is unchanged.
- `OIDCClient.Exchange` follows no redirect from the token endpoint. A 307 or 308 re-sent the POST — the client
  secret, the authorization code and the PKCE verifier — to the address in its `Location`; it is now an error naming
  the redirect. Discovery still follows one.
- `nilda.API` and `nilda.OIDCClient` no longer print their secrets: `%+v` wrote the API token and the client secret
  (unexported fields print too). Both have `String`, `GoString`, `Format` and `LogValue` that show the address, the id
  and the scopes, the secret `[redacted]`.
- Every call on `nilda.API` refuses a path with a `.` or `..` segment (plain, `%2e`-escaped, or beside an escaped
  slash) before it is sent. `url.PathEscape` escapes neither dot, so `User(ctx, "..")` asked for `/users/..` — the
  collection — and a write aimed at one row reached another route. A dot inside a name and a nested slug still go.
- `Licence.TakesRealMoney()` reads the dates as well as the state: from `LiveUntil` on (or `PaidUntil` when there is no
  `LiveUntil`) it answers false on the plugin's clock, whatever the state. A licence read at Init and kept went on
  taking real money after it had run out. Both zero is still "no end"; grace (past `PaidUntil`) still takes money.


## v0.66.0 — 2026-11-14 (plugin.json may be 8 MiB; translations may be 768 KiB a language, 3 MiB in all; nildatest: no assistant holes left after Core's C3; an ability's way back)

Additive: a bound grows, and a test helper follows Core. Mirrors Core #439 (C4b, manifest size) and #437 (C3). And unit
B4a of Core's agent-control plan, an ability's way back on the AI changes ledger, SDK-first: EXPERIMENTAL until Core
reads it (B4b).

Added:

- `Ability.Undo` (`nilda.AbilityUndo`: `By`, `Check`, `NoUndo`, `Compensation`), built with `nilda.UndoBy(ability)` or
  `nilda.NoUndo(reason, compensation)` — the ability of this plugin that takes the change back, the read that says
  whether the target is still as the change left it, or why there is no way back and what makes up for it. On the wire
  as `Ability.undo` (proto field 10, message `AbilityUndo`); in plugin.json as `"undo"`, written by
  `nildatest.ManifestAbilities`. Absent is every ability before: no recorded way back. EXPERIMENTAL.
- `nilda.WayBack` (`Args`, `Target`, `Version`) and `nilda.UndoTarget` (`Kind`, `ID`): one call's way back, carried in
  its result as the field `undo`. `Serve` holds it to the declaration — the inverse's input schema, a whole target
  (always), a version (a string compared for equality) exactly when a check is declared — and takes one that could not
  run off the answer, logged.
- `nilda.UndoReason` and its five keys, Core translates them: `UndoReasonSent`, `UndoReasonOutside`,
  `UndoReasonPermanent`, `UndoReasonQueued`, `UndoReasonInPlugin`; `nilda.UndoReasons()` and `UndoReason.Known()`.
- `Serve` refuses at Init a way back Core could not take: an inverse, check or compensation the plugin does not declare,
  a credential's (a person's own act), one an Undo's two doors do not both reach, an inverse that changes nothing
  (`read`, `analyze`) or obliges less than the change by Core's `Rule.Loses` (an undeclared effect counts as outward),
  a money change undone by something that is not money, a check that is not `read` or whose input schema is not exactly
  `{"kind", "id"}`, `By` beside `NoUndo` or beside a compensation, a reason outside the vocabulary, and any `Undo` on a
  `read` or `analyze` ability.

- `nilda.EffectSignIn` (`"sign_in"`), Core's new effect: a setting that decides who can sign in (identity provider issuer,
  client id, preset, scopes/groups claim). A person's own act and asked before every call, like `EffectCredential` — but
  allowed on any `SettingField`, secret or not: the value stays visible, the assistant can never set it. Only
  `EffectCredential` still needs `Secret: true`. Allowed on abilities; an Undo may not name it as an inverse, and
  nothing weaker may take its change back. Mirrors Core's `module.EffectSignIn`.
- `FormField.Effect` (manifest key `effect`), as `SettingField.Effect` on a form's field and a repeater's sub-field, held
  to the same rules when the field marshals: an effect Core does not know is refused, `EffectCredential` needs
  `Secret: true`, `EffectSignIn` is allowed on a field whose value stays visible. Core reads it in a follow-up unit; until
  then it ignores the key.

Changed:

- The translation bounds follow Core #455 (C4c): `MaxManifestTranslationLocaleBytes` is 768 KiB (was 192 KiB) and
  `MaxManifestTranslationBytes` is 3 MiB (was 1 MiB) — four times the largest plugin measured (commerce `fa`, 177,095 B a
  language, 748,993 B in all), the same headroom as the manifest bound. Strings (1,500) and length (500) are unchanged. A
  manifest within the new bounds needs the Core that has them.
- The guide says what Core #446 does with a secret (the owner's D1: a secret is a person's to type). The site's
  assistant can no longer write one: `plugin_settings_set` refuses a value for a `secret` settings field, naming the
  field and the plugin's settings screen (a blank one keeps the stored value), and `plugin_form_save` refuses one for a
  `secret` form field, a repeater row's included. A value shaped like a known secret key in a settings field that is
  not `secret` is refused on the screen and through the assistant alike. Nothing to change in a plugin; the guide had
  said the assistant could write a secret. The docs guard follows Core: the secret refusal on all three askers, the
  redaction through `settingsPage`, and the shaped-key check in `declaredValues`.
- A `SettingField` with `Effect: EffectCredential` that is not `Secret: true` no longer marshals: the SDK refuses it
  at build/check time, naming the field, instead of leaving Core to refuse the install (Core #438,
  `schema_abilities.go`). Without `secret` the assistant's `plugin_settings` would show the model the credential.
  A plugin that declared one must add `Secret: true`.
- `nildatest.AssistantHoles` answers an empty list for every manifest: Core's C3 gave the last two of its holes,
  `manifest.account` (the owner's account at the plugin's service) and `manifest.editor_commands` (the "/" commands),
  their tools, so every surface a manifest declares now reaches the site's assistant. A hole Core opens again is
  listed again.
- `nilda.MaxManifestBytes` is 8 MiB (was 2 MiB), Core's `maxManifestBytes`: the most plugin.json itself may weigh in
  the package. Sized by Core from the shop, whose plugin.json had reached 1,805,576 bytes of the old 2 MiB.


## v0.65.0 — 2026-11-13 (abilities: a size budget instead of a count, and their effects; nildatest: what the assistant cannot reach yet)

Core's agent-control C4 (owner decision D4, 2026-11-13): no ability count that forces work back to the panel (Core
#432). **Removes one constant** — the owner's decision (`SDK_ALLOW_SURFACE_REMOVAL=1`). And a test helper mirroring
Core #430 and #431 (the agent doors, `nilda plugin check`'s assistant check). And unit A0b of Core's agent-control
plan, the effect vocabulary (Core #433, `module.ToolEffect`, `module.RuleOf`), which needs a Core that reads `effect`.

Removed:

- `nilda.MaxManifestAbilities` (200). Core no longer counts a plugin's abilities; a plugin offers as many as it has.
  A test that compared `len(abilities)` with it holds the size below instead.

Added:

- `nilda.MaxManifestAbilityDefinitionBytes` (1 MiB): what one plugin's abilities put in front of a model — the bytes
  of their labels, descriptions and input schemas together. Core's install refuses a manifest whose labels and
  descriptions alone cross it; a running plugin whose schemas take it over is reported (the plugin's record,
  `plugins_installed`, the Plugins screen), never cut.
- `nildatest.AssistantHoles(raw []byte) ([]AssistantHole, error)` and `nildatest.AssistantHole` (`Where`, `Unit`,
  `Gap`): which of Core's own holes a plugin.json declares — the surfaces the site's assistant cannot operate yet, each
  with the unit of Core's plan that closes it. Today `manifest.account` and `manifest.editor_commands`, both C3. Held
  to Core's `internal/plugin/agentdoors.go` and to Core's assistant check of every first-party manifest. A key that is
  null, `""`, `false` or `0` is unset; an empty list or object is the surface, used.
- `nilda.Effect` and its eleven words, Core's own: `EffectNone`, `EffectMoney`, `EffectCredential`, `EffectRedirect`,
  `EffectSpend`, `EffectDeletePermanent`, `EffectRole`, `EffectOutboundMail`, `EffectBulk`, `EffectPublish`,
  `EffectOutward`; `nilda.Effects()`, `Effect.Known()` and `Effect.AlwaysAsks()` (Core's rule: is the person asked
  before every call). Held to Core's `internal/module/effect.go`, words and rule table.
- `Ability.Effect` — on the wire (`Ability.effect`, proto field 9) and in plugin.json (`"effect"`, written by
  `nildatest.ManifestAbilities`). `Serve` refuses an effect Core does not know at Init.
- `SettingField.Effect` (`"effect"` in plugin.json), and `SettingField.MarshalJSON`, which refuses an unknown effect.

Changed:

- `nildatest.ManifestAbilities` holds the abilities to that budget, schemas included, and fails naming the size and
  the limit — with or without `NILDA_WRITE_MANIFEST=1`, so an over-budget list is never written.
- `always_ask` is sent and written from the effect too: an ability's or a setting's `always_ask` is now `AlwaysAsk`
  OR `Effect.AlwaysAsks()`, so a Core that reads only `always_ask` (before Core's A0b) still asks for money, mail,
  bulk and the rest. `AlwaysAsk` stays, and stays readable by Core, for plugins built before effects. `AlwaysAsk`
  beside an effect that does not ask (`none`, `publish`, `spend`, `outward`) is refused — at Init for an ability,
  when it marshals for a setting — as Core refuses the contradiction in a manifest.


## v0.64.0 — 2026-11-13 (nildatest: Payments answers users from a Site)

Additive; test helper only.

Added:

- `nildatest.Payments.Site` (`*Site`). Set it and the fake Core `Payments.Core` hands out also answers `GET /users` and
  `GET /users/{id}` from that Site's accounts, under the plugin's own `users.read` grant, so a test needing both
  payments and the site's users runs on one fake. Nil (the default) is unchanged: only `/payments` is served.


## v0.63.0 — 2026-11-12 (payments: a refund Core kept as money no payment holds, a reversed refund no longer counts)

Core's payments security review (2026-11-12) changed what a gateway hears back about refunds. Additive; a money fix
(docs/RELEASE_TRAIN.md rule 2: tag at once).

Added:

- `nilda.FailureUnmatched` (`"unmatched"`) and `PaymentRefund.Unmatched()`. `ReportExternalRefund` may answer with a
  resolved refund whose `failure_code` is `"unmatched"`: NOT a refund of the payment, but money the processor gave back
  that Nilda holds on no payment (a payment after a refusal, a second payment of the order, more than was paid, or one
  beside refunds still pending at the bank). Nothing of the order changed and the consumer is not told; the owner
  settles it. Its id can be read with `GetRefund` and reported reversed with `ReverseRefund`. Before, a refund past
  what was paid was a 422.
- An external refund that passes the cap only because a Nilda refund is still being asked of its gateway is refused
  with 503: report it again shortly (fail the webhook); a 503 is never final.

Changed:

- `RefundedMinor` is what the session's resolved refunds gave back LESS ANY REVERSED: a reversed refund no longer
  counts, and the payment can be refunded again up to what was paid. Before, a reversal left the total unchanged.
- PAYMENTS.md: ONE STABLE PROCESSOR REFERENCE PER PAYMENT. A gateway reports a payment (Resolve, Authorize, a capture's
  answer) under one reference for its whole life — its stable payment id (Stripe: the PaymentIntent `pi_…`; never a
  Checkout Session `cs_…` for a paid payment, and never the PaymentIntent in one report and a charge in another).
  Core treats money on a paid payment under another reference as a second payment of the order, and a refund made at
  the processor while it is open is answered `Unmatched()` and kept for the owner.
- `nildatest.Payments` does all of the above as Core does: a reversal is taken off the refunded total, an external
  refund past what was paid or on a refused payment is kept unmatched (read and reversed by its gateway, never seen by
  the consumer), and one past the cap only because of a refund still `requested` is a 503.


## v0.62.0 — 2026-11-11 (security: only Core's proxy reaches a route, payment tokens never reach the log, arguments held to their schema, who acted)

The fixes of the SDK review of 2026-11-11. All additive; tag at once (docs/RELEASE_TRAIN.md rule 2: a security fix).

- ONLY CORE'S PROXY REACHES A ROUTE. The resident server listens on loopback, which every process on the machine can
  dial — another plugin included — with `X-Nilda-User` naming anybody, and `CurrentUser` believed it. Contract:
  `InitRequest.route_key` (field 14), a secret Core makes per launch and sends on every request it proxies, in
  `X-Nilda-Route-Key` (`RouteKeyHeader`). `StartHTTP` now wraps the handler in `GuardRoute`, which answers 403 to a
  request without that exact key (constant-time) and removes the header before the handler runs; wrap your own server
  in `GuardRoute`. A Core that sends no key changes nothing. NEEDS CORE: generate the key, send it at Init, set it on
  every proxied request and strip a client's copy.
- ROUTE BODIES ARE BOUNDED. `StartHTTP` cuts a request body at `DefaultMaxRequestBody` (32 MiB) and keeps its 60-second
  `DefaultHTTPWriteTimeout`; `StartHTTPWith(h, HTTPOptions{MaxBodyBytes, WriteTimeout})` chooses others. A handler
  that streams a long download lifts its own response's deadline (`http.NewResponseController(w).SetWriteDeadline`).
  A BEHAVIOUR CHANGE on rebuilding: a route that takes uploads over 32 MiB must now say so with `StartHTTPWith`.
  Call `StartHTTP` inside your Init (the route key arrives with it); `GuardRoute` around a handler `StartHTTP` already
  guards is harmless.
- A PAID DOWNLOAD IS NO LONGER CUT AT 30 SECONDS. `API.MediaFile` reads the bytes on a client with no total timeout;
  the caller's ctx bounds it. `http.Client.Timeout` covers the body, so a large file read slowly always stopped.
- PAYMENT TOKENS NEVER REACH THE LOG. `PaymentCredential`, `PaymentSaved`, `PaymentSavedToken`, `PaymentForgetRequest`
  and `ClientAction` printed `[redacted]` through fmt, but the logger writes JSON from the fields: logging a
  `PaymentStartRequest` wrote the saved card's token and the client secret in clear. The logger now writes each as its
  String at any depth and every other value as before.
- A CONTRACT REFUSAL NEVER QUOTES THE VALUE. `ContractMethod.ValidateInput` / `ValidateOutput` (and so `Services.Call`
  and `DispatchServiceHook`) said "type: <the value> has type …" — an owner's application password in a site.reader
  start, a buyer's address in a carrier's rates, into Core's log. They now say where and which rule, never the value.
- A VISITOR TOOL'S ARGUMENTS, AND AN ABILITY'S A MODEL WROTE, ARE HELD TO ITS `InputSchema`. Serve compiles each at Init
  and refuses a call that does not match, as the plugin's answer, before `Run` or `HandleHook` sees it: every visitor
  tool call, and an ability call whose `CallerKind` is `ai` or `mcp`. Core's importer and a person's own press are not
  held (Core's own code builds those bodies). No arguments is `{}`. A schema the SDK cannot compile is logged and its
  calls pass, as before. Core (from the release pinning v0.62.0) holds a visitor tool's arguments too, and like an
  ability's it refuses a top-level argument the schema does not name.
- THE DATASTORE POOL. `LimitDatastorePool(db)` holds a pool opened on `Core.DatastoreDSN` to `DatastoreMaxConns` (2);
  `database/sql` opens without a limit, and Core caps the plugin's role at 20 connections, so an unbounded pool fails
  its own calls under load. The guide says the rest: ctx on every query, no transaction held across a call to Core,
  placeholders only.
- `NormalizePrivacyPhone` reads every script's decimal digits (`۰۹۱۲…`, `٠٩١٢…` are `0912…`). It kept ASCII only, so a
  number typed on a Persian or Arabic keyboard normalised to "" and was never exported nor erased. Core normalises with
  this function, so it follows when its pin moves. A BEHAVIOUR CHANGE for a plugin that stores the normal form: a row
  stored from non-ASCII digits held "" and matches only once it is normalised again.
- `NewOIDCClient` refuses an issuer, a token endpoint or an authorization endpoint that is not https (a loopback host
  excepted, for tests): the token endpoint receives the client secret, the code and the PKCE verifier.
- WHO ACTED. `CallInfo.ActorUserID` (contract `HookRequest.actor_user_id`, field 9): the Core user id of the person a
  door acted for — who pressed a row action or saved a form, who asked the assistant or holds the connected AI app's
  grant, who ran Core's importer. Set by Core from the session, never from the payload; an id only. Empty on Core's
  own hooks, service-desk calls and visitors' calls. A plugin can now record who refunded an order.
- `VisitorCall.VisitorKey`: Core's daily, per-plugin hash of a visitor-tool caller's address, as `VisitorKey(r)` reads
  on a route. Limit by it instead of `IP`, which Core still sends until the plugins limiting by it have moved.
- Said where an author reads it: `Core.Trash` failing means undo your own mark; `IsFirstRun` is true on a reinstall too,
  so seed without overwriting; `AddressSuggestLimiter` is keyed by `VisitorKey`, not a cookie alone; `ShopOrder.Email`
  is for delivering the order, never for an ad network without the order's consent; what §6 of the guide means for a
  route and for egress.

## v0.61.0 — 2026-11-11 (the shop's order events with their money and the buyer's consent — the shop's door D1)

- THE SHOP'S ORDER EVENTS (door D1, the shop's plan 2026-11-05 §1J; `shopevents.go`, `docs/SHOP_EVENTS.md`). EXPERIMENTAL:
  contract `shop.events/v1` (`ContractShopEvents`, `"status": "experimental"`) — its shape may still change in a minor
  release until its first Nilda plugin ships green on it.
  - Five events in the shop's namespace (`ShopEventTypes()`): `EventShopOrderPlaced` `ecommerce.order.placed`,
    `EventShopOrderPaid` `ecommerce.order.paid`, `EventShopOrderCancelled` `ecommerce.order.cancelled`,
    `EventShopOrderRefunded` `ecommerce.order.refunded` (one per refund, `refund_minor` and each line's
    `quantity_refunded`), `EventShopOrderFulfilled` `ecommerce.order.fulfilled` (one per shipment, `fulfillment_id`). The
    shop's older `ecommerce.order_paid` and siblings are unchanged.
  - Their data is `ShopOrderEvent`: the shop's `event_id` (kept by every re-emission) and `sequence`, the order's id and
    reference, `occurred_at`, `currency`, `net_minor` (goods after discounts, tax and delivery excluded — the sum of the
    lines'), `shipping_minor`, `tax_minor`, `total_minor`, `refunded_minor`, `lines` (`ShopEventLine`: SKU, quantities so
    far, `net_minor`, `tax_minor`) and `consent`. No email, name or address. `Validate` holds it; `DecodeShopOrderEvent`
    is a subscriber's checked decode.
  - `ConsentSnapshot`: Consent Mode v2's four signals, each `ConsentGranted` / `ConsentDenied` / `ConsentUnknown`, with
    `Source` (`ConsentFromFirstTouch`, `ConsentNotTold`) and `RecordedAt`, copied onto the order at placement;
    `NotToldConsent(at)`; `AdUserDataGranted()` and `AdStorageGranted()` read unknown as no.
  - `events.read` (`ShopEventsRead`): `ShopEventsRequest{AfterSequence, Limit}` (at most `MaxShopEventsRead` = 100,
    `DefaultShopEventsRead` = 50) → `ShopEventsAnswer{Events, More}`, `ValidateFor` holding order and bounds.
    `ShopEventsProvider` / `ShopEventsMethods` for the shop (Serve finds it by itself), `Services.ShopEvents` for a
    subscriber. `TestTheShopEmitsTheEventsContract` holds the shop's `shopevents.go` and manifest to it.
  - `VisitorConsent(r) (ConsentSnapshot, bool)`: the visitor's recorded consent Core's proxy sends on a request that
    changes something (`X-Nilda-Visitor-Consent`, core `internal/plugin/visitorconsent.go`), source `ConsentFromCore`,
    every signal granted or denied (`Validate` refuses unknown from Core); ok false with no header or a malformed one.
  - `nildatest.NewShopEvents()`: a fake shop feed — `Record` (numbers and checks an event), `Deliver` (to a plugin's
    HandleEvent), `Events`, and `events.read` through a `Services` desk.

## v0.60.0 — 2026-11-10 (a request's `<`, `>` and `&` go on the wire as themselves; site import: an author's bio and link, a media item's upload date and an item's modified date — snapshot version 5)

This section holds two things that would have been two unreleased headings: the release train allows one (`release_train_test.go`), and
nothing between v0.59.0 and the next tag was tagged. The tag is the owner's.

- SNAPSHOT VERSION 5: `siteimport.Author` gains `Bio` and `Link` (`json:"bio,omitempty"`, `json:"link,omitempty"`), after `SourceID`.
  `SiteReaderSnapshotVersion` is 5. Core compares the number for EQUALITY (`readerjob.go`, `readersources.go`): a reader built against
  this SDK names 5 and a Core that reads only up to 4 refuses it as a whole, and a Core that reads 1 to 5 refuses a reader still
  naming 4 — so a plugin and a Core move to the same SDK tag together. Core's snapshot (the file a live read is kept in) reads
  versions 1 to 5; an author written before this field has no bio and no link. An author without them writes exactly the bytes
  version 4 wrote, so every golden that predates the field still reproduces. A reader sets `Bio` only when the source has a
  biography (WordPress REST `/users` `description`) and `Link` only when it has the author's own website (`url`); an export file has
  neither. Bound them: a bio of at most 2,000 characters, a link of at most 2,048 bytes, no control and no format characters (Unicode Cc and Cf: a right-to-left override or a zero-width space can make a bio or an address read as something it is not). No slug and no avatar
  (a guest author has no slug; the avatar is a file, which is a media read of its own).
- SNAPSHOT VERSION 5, a media file's upload date: `siteimport.MediaItem` gains `UploadedAt *time.Time` (`json:"uploaded_at,omitempty"`),
  after `Private`. The snapshot version stays 5 (this is the same unreleased version as the author's bio and link). A reader sets it
  from the source's own UTC date for the file (WordPress export `post_date_gmt` of the attachment, REST `date_gmt`) and leaves it nil
  when the source does not give a UTC one: a zone-less local date is not used, as the zone is a guess. A date before 1990 or more than
  a day ahead of the reader's clock is dropped. A file without a date writes exactly the bytes it wrote before, and a snapshot
  written before this field has no dates. Core dates a file it ADDS to the library; a file the library already holds (identical
  bytes) keeps the date it had. The post a file was attached to is still not carried (Nilda's library has no such link).
- EVERYTHING THE SDK SENDS CORE IS ENCODED WITHOUT HTML ESCAPING (`wire.go`). v0.58.0 did it for a provider's answer to a service
  hook; the plugin-side direction still used `json.Marshal`, so a request body (`API.JSON`, `API.Post` and the other helpers that
  encode a value) and a service call's input (`Services.Call`, also nested into the request) wrote each `<`, `>` and `&` as a
  six-byte escape, and Core's caps on a request, which count the bytes it reads, were reached at a fraction of the real size
  (a WordPress page body: about 1.8 bytes a byte, tag-dense HTML up to six). One encoder, `encodeWire`, now serves the answer, the
  request body and the call input: `json.Marshal`'s encoding (compact, sorted keys, a raw member compacted) with HTML escaping
  off, no trailing newline, U+2028/U+2029 still escaped. No exported name changes (`surface.txt` untouched). A body that is a
  `[]byte` or an `io.Reader` is the caller's own bytes and is not re-encoded.
- COMPATIBLE BOTH WAYS: `<` and `\u003c` are the same character to every JSON decoder, so an older Core reads a newer plugin's
  bytes and a newer Core reads an older plugin's with no change on either side; `wire_request_test.go` decodes both forms through
  whole-value, struct, number-preserving and token-by-token decoders and the SDK's own service-answer decode, and holds the sizes.
- SNAPSHOT VERSION 5, an item's modified date: `siteimport.Item` gains `ModifiedAt *time.Time` (`json:"modified_at,omitempty"`), after
  `Template`. The snapshot version stays 5 (the same unreleased version as the author's bio and link). A reader sets it from the source's
  own UTC date (WordPress export `post_modified_gmt`, REST `modified_gmt`) and leaves it nil when the source gives no UTC one: a zone-less
  `post_modified` / `modified` is not used, as the zone is a guess. A reader hands the date as it reads it; Core drops one before 1990 or
  more than a day ahead of its own clock, and raises one earlier than the item's publish date to that date. An item without a date writes exactly the bytes it wrote
  before, and a snapshot written before this field has no dates. Core keeps it beside the item's own edit time (`content.source_modified_at`)
  and tells a search engine it as the item's modified date until the owner first edits the item. The report's sentence for a lost modified
  date (`nc_modified_date`) is retired: the date is carried.

## v0.59.0 — 2026-11-10 (a list row's own state; a hidden form field; complete choices — commerce plan CONTRACT_GAPS_2026-11-10)

- `AdminPage.row_state` (`ListRowState`: `columns`, `actions`), the hook `admin.list.rows` (`AdminListRowsHook`,
  `AdminListRowsRequest/Result`, `AdminListRow`, `DispatchAdminListRows`) and `MaxRowStateColumns`: cells and buttons
  worked out per row. An older Core ignores it and draws the page as before.
- `FormField.hidden`: a value the form carries and nobody sees. An older Core ignores it and draws a normal box.
- `CommerceProduct.choices_complete`: `Choices` name every combination; `Validate` refuses it without choices. An older
  Core ignores it.

## v0.58.0 — 2026-11-06 (item lines on a payment — commerce plan 10.15; a plugin's own fields in the shop — the shop's door D2; write commands and experimental contracts — the shop's door D0; hold the money, then capture or void it — commerce plan 10.1; merchant-initiated charges and a card at a reader — the shop's door D5; express wallet buttons — commerce plan 10.2; the processor's risk verdict — commerce plan 10.3; paperless return labels — commerce plan 10.9b; service points — commerce plan 10.9; the storefront's release 1 — commerce plan 1C; a plugin's own licence — commerce 02-PRICING C4; a service answer's `<`, `>` and `&` unescaped on the wire — site import, option A)

- A PLUGIN'S OWN LICENCE (commerce 02-PRICING C4; `licence.go`, `docs/PLUGIN_SDK.md` "Reading your licence and going
  live"). EXPERIMENTAL until the shop's live gate ships green on it. `(*API).Licence(ctx)` reads the plugin's own paid
  edition from Core's `GET /plugin-licence` (core #227; SPEC_99 §6.2): `Licence{State, Source, PaidUntil, LiveUntil,
  Trial, Quantity}` — `LicenceState` `none` | `trial` | `active` | `grace` | `lapsed` (`LicenceStates()`), `Source` plan,
  purchase or trial, a zero time "no end" — and `TakesRealMoney()` (trial, active or grace). A Core older than the route
  (404) reads `LicenceNone` with no error; any other error reads `LicenceNone` AND the error, never licensed.
  `(*API).BindLicence(ctx)` asks Core's `POST /plugin-licence/bind` to bind the account's licence to a self-hosted site:
  `BindResult{Bound, Reason, Licence}`, `Reason` one of `BindReasons()` — `BindReasonNoneFree`, `BindReasonNotConnected`,
  `BindReasonHosted`, `BindReasonNoSiteLicenceLeft`, `BindReasonAddressNotActivatable`, `BindReasonAccountBlocked` — and
  a failed call an error, never bound. `Licence` marshals in Core's shape. Both nil-safe. `licence_test.go` holds the
  routes, JSON names, states and reasons to Core's source. `nildatest.NewLicence()`: a fake Core licence — `Set`,
  `BindGrants`, `BindRefuses`, `BindFails`, `Binds`, `Licence`, `Core`.

- THE STOREFRONT'S RELEASE 1 (commerce plan 1C; `commercestorefront.go`, `paymentmarks.go`, `docs/COMMERCE.md` §8). All
  optional and additive; a shop answering none of it draws what it drew before.
  - `CommerceProduct` gains `PriceFrom` (`"price_from"`: Core prints "From" before `Price`), `UnitPrice` (`"unit_price"`,
    "€12.40 / kg", beside every price Core draws), `StockNote` (`"stock_note"`, "Only 3 left"), `Choices`
    (`"choices"`, `CommerceChoice`: `selection`, `sku`, `price`, `old_price`, `unit_price`, `in_stock`, `stock_note`,
    `media_id`, `facts` — every combination of `Variations`, for the product page; at most `MaxCommerceChoices` = 250) and
    `Facts` (`"facts"`, `CommerceFacts`: `amount` a plain decimal, `currency` ISO 4217, `availability` from
    `SchemaAvailabilities()` — `SchemaInStock` … `SchemaOnlineOnly`, schema.org's words —, `condition` from
    `SchemaConditions()`, `gtin`, `mpn`, `brand`) — the machine values Core writes into structured data and never draws.
    `CommerceProduct.Validate` and `CommerceFacts.Validate` hold them (`MaxCommerceNote` = 200, `MaxCommerceFactText` =
    70, a GTIN of 8/12/13/14 digits with its GS1 check digit, an amount `ParseMinor` takes, one currency per product, a
    complete and distinct selection per choice, distinct SKUs of at most 127 bytes); `DispatchCommerceHook` runs it on every
    product it answers, so a product breaking a rule fails the call naming itself. Read 2026-11-06: Google's merchant
    listing and product variant structured data, Merchant Center's product data specification, Shopify's Liquid
    `product.variants` (250 unpaginated) and `price_varies`, WooCommerce's variation threshold.
  - `CommerceQuery.Sort` documents `best-selling` and `rating`. EXPERIMENTAL: `CommerceQuery.Filters` (`"filters"`,
    `CommerceFilters`: `price_min`, `price_max`, `options`, `brands`, `min_rating`, `in_stock`, `terms`), bounded by
    `CommerceFilters.Validate` (`MaxCommerceFilterAxes` 8, `MaxCommerceFilterValues` 20, `MaxCommerceFilterValueBytes` 128,
    `MaxCommerceRating` 5); a products, count or facets payload outside them is refused.
  - EXPERIMENTAL: the optional `CommerceFacets` (`Facets(ctx, q, want) ([]CommerceFacet, error)`) on hook
    `commerce.facets` (`HookCommerceFacets`; payload the query's fields and `want`, answer `{"facets": […]}`), `Serve` and
    `ServeCommerce` subscribing it only for a shop that implements it. `CommerceFacet` (`key`, `kind`, `label`, `options`,
    `min`, `max`), `CommerceFacetValue` (`value`, `label`, `count`), the kinds `CommerceFacetPrice`, `CommerceFacetOption`,
    `CommerceFacetBrand`, `CommerceFacetRating`, `CommerceFacetStock`, `CommerceFacetCategory`, `CommerceFacetKey`,
    `CommerceFacetInStock`, `MaxCommerceFacets` 16, `MaxCommerceFacetOptions` 60; counts are disjunctive.
  - PAYMENT MARKS: `PaymentMethod.Marks` and `PaymentOption.Marks` (`"marks"`), each one of `PaymentMarks()` (visa,
    mastercard, amex, maestro, paypal, klarna, apple-pay, google-pay, sepa, ideal, bancontact, eps, bank-transfer,
    cash-on-delivery; `PaymentMark…` constants, `ValidPaymentMark`), none twice — a describe naming any other is refused.
    The shop names the marks of everything its checkout takes — the options it offers and its own offline methods — on
    `CommerceEndpoints.PaymentMarks` (`"payment_marks"`), checked the same way; that list is all Core's strip draws.
  - `nildatest.Storefront` (`NewStorefront`): `Products`, `Product`, `Endpoints`, `Count`, `Facets` asked over the hooks'
    JSON as Core asks, and `CheckFacetCounts`, which holds every facet option's count to the shop's own `CountProducts`
    disjunctively. `nildatest.Payments` passes a method's marks on to its options.
  - Docs: `COMMERCE.md` §8 (a grid's `Variations` mean "needs a choice", `Cart?view=mini`, search hits through
    `ProductForContent`, every field above); `PLUGIN_SDK.md` documents the manifest's `taxonomy_archives` (Core has it).
  - SDK-first: Core mirrors the fields on its wire struct (`internal/plugin/commerce.go`, `payments.Method`/`Option`),
    asks `commerce.facets` and draws them in its next storefront step; an older Core drops them, and a shop may send them
    today.

- MAIL TEMPLATES: `MaxManifestEmailTemplates` 64 → 128 (Core D-111): Core lets a plugin declare 128 email templates, so a shop's legally required mails (the DSA review-report notices) fit beside its others; the 2 MB manifest bound still limits the total.

- PAYMENTS: ITEM LINES (commerce plan 10.15, "Stripe item lines"; `paymentlines.go`, `docs/PAYMENTS.md` §5 "Item lines").
  `PaymentSessionParams.Lines` (`"lines"`, `PaymentLine`s: `name`, `quantity`, `unit_amount_minor`, `total_minor`,
  `tax_minor`, `sku`, `url`, `image_url`, `fulfilment`) and `PaymentSessionParams.Breakdown` (`"breakdown"`,
  `PaymentBreakdown`: `shipping_minor`, `discount_minor`, `tax_minor`, `tax_included`) say what the payer is buying, for
  the processor's page to list. Optional. `Validate` holds them to the amount exactly — sum of totals + shipping −
  discount + tax unless included = `amount_minor`; each total is unit × quantity; nothing negative; the lines' tax within
  `tax_minor` — and to `MaxPaymentLines` (100, Stripe Checkout's payment-mode maximum), `MaxPaymentLineName` (127,
  PayPal's item name), `MaxPaymentLineSKU` (127), `MaxPaymentLineQuantity` (999,999), http(s) URLs. `PaymentSession.Lines`
  and `Breakdown` carry them to the gateway on `payment.start`; a re-price drops them. Read 2026-11-05: Stripe Checkout's
  `line_items` (no total in payment mode, one coupon, tax only by rate) and PayPal Orders v2's `items` and
  `amount.breakdown` (schema 2.36); PAYMENTS.md says how each gateway maps them and when it falls back to one line.
- `nildatest.Payments` keeps them, starts the gateway with them and drops them on a re-price; `StubGateway.Started`
  records the sessions it started (`TestTheItemLinesTravelToTheGatewayAndARepriceDropsThem`).
- Additive and SDK-first: Core keeps and relays them from its 10.15 step (`coreahead_test.go` lists the session's
  `lines` and `breakdown`); an older Core ignores the fields, so a consumer may send them today and the gateway sees none
  until then.

- THE SHOP: A PLUGIN'S OWN FIELDS, EXPERIMENTAL (the shop's door D2, plan 2026-11-05 §1J; `shopattributes.go`,
  `docs/ATTRIBUTES.md`, built on door D0). Two contracts, one per direction. `shop.attributes/v1`
  (`ContractShopAttributes`), PROVIDED by a plugin that owns fields or suggests addresses and used by the shop: `describe`
  (fallback `cached`) answers an `AttributeDescription` of `AttributeField`s — `key`, `target` (`AttributeOrder`,
  `AttributeLine`, `AttributeProduct`, `AttributeCustomer`), `type` (`AttributeFieldTypes()`: text, textarea, email,
  phone, url, number, boolean, select, radio, date — form types the screens and the owner's app already draw), `label`
  and `help` per language (`LabelIn`), `shown` (`AttributeShownCheckout`, `AttributeShownProductPage`,
  `AttributeShownProductForm`, `AttributeShownOrder`), `required`, `choices` (`AttributeChoice`), `min_length` /
  `max_length`, `min` / `max`, `min_date` / `max_date` (a date or `P<n>D`), `skus` — plus `validates` with its
  `when_unanswered` (`AttributeBlock`, `AttributeAllow`) and `address_suggestions`; `validate` (fallback `block`;
  `AttributeValidateRequest` → `AttributeValidateAnswer` of `AttributeError`s); `address.suggest` and `address.resolve`
  (fallback `skip`; `AddressSuggestRequest` → `AddressSuggestAnswer` of at most `MaxAddressSuggestions` = 5
  `AddressSuggestion`s; `AddressResolveRequest` → `AddressResolveAnswer`). `shop.attribute.values/v1`
  (`ContractShopAttributeValues`), PROVIDED by the shop: `values.get` (`AttributeValuesRequest` of an `AttributeTarget` →
  `AttributeValuesAnswer`), and the write commands `value.set` (`AttributeSetRequest`; record `attribute.value`, emits
  `EventAttributeSet`, `ecommerce.attribute_set`) and `value.undo` (`UndoInput`; emits `EventAttributeUndone`), each
  answering an `AttributeWriteAnswer` — the `WriteAnswer`, or `refused` with a code (a value's, `AttributeNotOffered`,
  `AttributeNoRecord`, `AttributeUnknownWrite`, `AttributeUndoneAlready`, `AttributeReplaced`): a refusal is a result,
  never an error, because Core's desk relays an error as the provider failing (blocked, retried, "unavailable").
- `AttributeField.CheckValue(raw, today)` is the one rule for a value (an `*AttributeValueError` with a code the shop
  words in the buyer's language); `AttributeField.Validate` / `AttributeDescription.Validate` the rules of a declaration;
  `AttributeField.FormField(locale)` the field in the `PageForm` vocabulary; `AttributeInputName` its input's name.
  `AttributeMethods` / `AttributeValuesMethods` answer the contracts and check every answer (`AttributeProvider`,
  `AttributeValidator`, `AddressSuggester`, `AttributeValuesProvider`; `Serve` finds them); the shop asks with
  `Services.AttributeFields`, `ValidateAttributes`, `SuggestAddresses`, `ResolveAddress`, the plugin with
  `Services.AttributeValuesOf`, `SetAttribute`, `UndoAttribute`. `AddressSuggestLimiter` bounds the shop's address proxy
  to `AddressSuggestPerMinute` (30) calls per visitor a minute (`ErrAddressSuggestLimited`).
- `nildatest.AttributeShop` (`NewAttributeShop`) is the shop's side, holding the rules: offered fields only, the one value
  rule, required fields, validate with each plugin's fallback, the snapshot into the order (`AttributeOrder`,
  `AttributeSnapshot`), the write commands with keys, attribution, undo and events (`ShopEvent`), the bounded proxy.
- Docs: `WRITE_COMMANDS.md` §7 — a write command's refusal is an answer, not an error; the shop emits under `ecommerce.*`.
- Additive: nothing changes for a plugin built before. Core relays both contracts as files (nothing to build there); the
  shop provides and uses them from its D2 step (plan row 10.5).

- SITE READER, EXPERIMENTAL (site-import stage 2, card K1; `sitereader.go`, `docs/SITE_READER.md`). The contract `site.reader/v1`: a plugin that
  reads another platform's site answers `sources`, `start`, `feed`, `next` and `cancel` with pieces of the `siteimport` model; only Core's
  importer asks, one named provider, fallback `block`, agent class `none`. Sequence numbers make a retry return the same piece; a restarted
  plugin answers `reader_restarted`; the owner's password is held in memory for the read only. Needs the next tag; Core's side is card K2.
- SITE MODEL, EXPERIMENTAL (site-import stage 2, card X0a; package `siteimport`). The neutral description of a site that a
  reader plugin hands to Core's importer — `Site` and its parts — and Core's streaming snapshot encoding (`Encode`, `Decode`), copied from
  Core's `internal/importer` with its json tags unchanged. The shape follows Core's snapshot version (4), not this module's. Core's nine golden
  sites are copied under `siteimport/testdata/golden` with their sha256 manifest, and every one must read and write back to the same bytes.
- A SERVICE ANSWER'S `<`, `>` AND `&` GO ON THE WIRE AS THEMSELVES (site import, owner's option A; `services.go`, `docs/SERVICES.md`,
  `docs/SITE_READER.md`). `DispatchServiceHook` (so `Serve`, and `nildatest`'s fake host) encoded a provider's answer with
  `json.Marshal`, which writes each `<`, `>` and `&` as a six-byte escape, also inside a `json.RawMessage`; Core measures
  `site.reader/v1`'s bounds (a piece, an element, the whole read) on the bytes it reads, so HTML-heavy content was cut at a
  fraction of its size. The answer is now `json.Marshal`'s encoding with HTML escaping off: compact, map keys sorted, a raw
  member compacted as it is (an escape the provider wrote stays as written), U+2028/U+2029 still escaped, decoding to the same
  values and checked against the contract as before. A consumer reads the same values. A reader plugin that encodes its piece's
  members escaped itself still sends (and rightly counts) six bytes each; the room is regained once it encodes and measures them
  unescaped. SITE_READER.md now also states a reader's refusal shape, `code: sentence`.
- REFUND REASON FOR FRAUD (commerce plan 10.3 F2/F3; `payment.go`). `RefundReasonFraudulent` (`"fraudulent"`): a refund whose reason is exactly this was given because the payment was fraud; a gateway that can tell its processor does (plugin-stripe 0.8.1 sends Stripe `reason=fraudulent`). Core landed the session's `risk` (core #181), so nothing is ahead of Core.

- IMPORT CAPABILITY (site-import S4; `capabilities.go`). `CapImport` (`import`): a plugin that brings a site over from another
  platform may use Core's `/api/rest/v1/plugin-import` door — first, a lookup of what earlier imports already made on this site
  (a page, a term, a file, by the old site's id) so a re-run makes nothing twice. Plugin-only, shown to the owner at install.
  Needs a Core that knows the capability; an older Core refuses a manifest that declares it.
- SHIPPING: SERVICE POINTS, EXPERIMENTAL (commerce plan 10.9, step S7; `shippingpoints.go`, `docs/SHIPPING.md` §3
  "Service points"). `shipping.carrier/v1` gains the method `service_points` (`CarrierServicePointsGet`, agent `read`,
  described EXPERIMENTAL): `ServicePointsRequest` (`service`, `country`, `postal_code`, `city`, `line1`, `latitude`,
  `longitude`, `limit` 1 to `MaxServicePoints` = 50, 0 for `DefaultServicePoints` = 10, `locale`; a country alone is
  refused) answered by `ServicePointsResult` (`points` nearest first, or a failure code; none is "nothing near") of
  `ServicePoint`s (`id`, `name`, `carrier`, `kind` — `ServicePointShop`/`Locker`/`PostOffice`/`Depot`, `parcel_shop`,
  `locker`, `post_office`, `depot` — `address`, `latitude`, `longitude`, `distance_meters`, `hours` of
  `ServicePointHours{day, opens, closes}`, `requires_post_number`). A carrier implements `CarrierServicePoints`; without
  it the method answers `unsupported`. `CarrierSupportServicePoints` (`"service_points"`) marks a service that delivers to
  a point; `CarrierRate.NeedsServicePoint` (`"needs_service_point"`) its rates, offered only to a shop that sets
  `RatesRequest.ServicePoints` (`"service_points"`); `RatesRequest.ServicePoint` and `LabelRequest.ServicePoint`
  (`ChosenServicePoint{id, post_number}`) carry the buyer's choice. A new failure code, `CarrierInvalidServicePoint`
  (`"invalid_service_point"`). `CarrierMethods` refuses a point service from a carrier that cannot list points, a point
  rate the shop did not ask for, a points answer past its limit, and answers a label for a point service with no point,
  or a point on a door service, `rejected` / `invalid_service_point` without asking the carrier to buy; a return label
  names no point. The shop calls `Services.ShippingServicePoints(ctx, provider, req)` — one carrier, the point rate's.
  Read 2026-11-05: Sendcloud's Service Points API v3 and its shipments' `to_service_point`; Shippo's API has no point
  search. `nildatest.StubCarrier.Points` lists points for its point services (`NeedsServicePoint` quotes) and
  `LabelsAsked` records label requests.
- Additive: a carrier built before is answered `unsupported` by `service_points`; a shop built before sets no
  `service_points` and is offered no point rate. Core relays the method once it is built on this release (its contract
  book reads this file); its agent tool is `shipping.carrier.v1.service_points`.

- SHIPPING: PAPERLESS RETURN LABELS, EXPERIMENTAL (commerce plan 10.9b; `shipping.go`, `docs/SHIPPING.md` §3 "Return
  labels, and paperless ones"). `LabelRequest.Paperless` (`"paperless"`, only with `Return` — `Validate` refuses it on an
  outbound label) asks a service listing `CarrierSupportPaperlessReturns` (`"paperless_returns"`) for a return the buyer
  drops off with a code instead of a printout; a carrier that cannot answers with a printed `return_label`, never a
  refusal. `LabelResult.DropOffCode` (`"drop_off_code"`, one plain line of 1 to 64 characters, on a `purchased` label only)
  is the code shown at the counter (ShipEngine's `handoff_code`); a QR to scan is a document of the new kind `"return_qr"`
  (`png` or `pdf`, never `zpl`) — Shippo's `qr_code_url` (`extra.qr_code_requested`, docs.goshippo.com
  spec/shippoapi/public-api.yaml, read 2026-11-05) and Sendcloud's labelless return (`delivery_option`
  `drop_off_labelless`, `functionalities.labelless`, sendcloud.dev/.openapi/v3/returns/openapi.yaml, read 2026-11-05).
  `LabelResult.ValidateFor(req)` refuses either on a label not asked as a return; `CarrierMethods` and
  `Services.CreateShippingLabel` run it. `nildatest.StubCarrier.Paperless` gives a `DROP-…` code and a `return_qr`, and the
  stub's return labels are now `return_label` documents.

- PAYMENTS: THE PROCESSOR'S RISK VERDICT, EXPERIMENTAL (commerce plan 10.3, step F1; `paymentrisk.go`, `docs/PAYMENTS.md`
  §4 "The processor's risk verdict", §5 "Reading the processor's risk verdict" and "Risk's decisions"). `PaymentRisk`
  (`{"level","score","reason"}`): `Level` one of `RiskNormal`, `RiskElevated`, `RiskHighest`, `RiskNotAssessed`,
  `RiskUnknown` (`"normal"`, `"elevated"`, `"highest"`, `"not_assessed"`, `"unknown"` — Stripe Radar's
  `outcome.risk_level`, docs.stripe.com/api/charges/object, read 2026-11-05), `Score *int` 0 to 100 (Stripe's
  `outcome.risk_score`; never beside not_assessed or unknown), `Reason` one plain line of at most 200 characters.
  `PaymentResolution.Risk` and `PaymentAuthorization.Risk` (`"risk"`) carry it from the gateway; their `Validate` — run
  by the client before it sends — refuses any other level, a score out of range or on a payment nobody assessed, and a
  reason that is not one plain line. `PaymentSession.Risk` (`"risk"`): Core keeps the FIRST verdict a hold or a
  resolution reports, never moves or clears it, keeps a late one and tells the consumer. Nil means the gateway did not
  say — not `not_assessed`.
- `nildatest.Payments` keeps it as Core will (`TestTheKitKeepsTheRiskOnTheSession`, `TestTheHoldCarriesTheRisk`).
- Additive and SDK-first: Core keeps it from plan 10.3's step F1 (`coreahead_test.go` lists the session's `risk`); an
  older Core ignores the field, so a gateway may send it today and nothing is kept until then.

- PAYMENTS AND THE SHOP: EXPRESS WALLET BUTTONS, EXPERIMENTAL (commerce plan 10.2, step X1; `paymentexpress.go`,
  `commerceexpress.go`, `docs/PAYMENTS.md` §4 "Express wallet buttons" and §5 "Express checkout and re-pricing",
  `docs/COMMERCE.md` §6). A method says how its buttons are drawn, `PaymentMethod.Express` (`PaymentExpress`: `Kind`
  `ExpressToken` — Stripe's Express Checkout Element, nothing at the processor until the payer confirms — or `ExpressOrder`
  — PayPal's buttons, the order exists from the press; `Script`, a path on the gateway's own route; `Origins`, a
  `PaymentExpressOrigins` of https hosts by CSP directive; `Config`, PUBLIC values), passed on `PaymentOption.Express`.
  `PaymentExpress.Validate`, run by `DispatchPaymentGatewayHook` on every describe answer, refuses a public config holding a
  value shaped like a secret (`sk_`, `rk_`, `whsec_`, `A21AA`, `-----BEGIN`, `Bearer `, `_secret_`, a JWT) or under a key
  named like one (`secret`, `password`, `passwd`, `private`, `token`, `signing`, `credential`) — PayPal's client secret has
  no shape, so its name is what is refused — and a token kind without a credential type, an order kind without `reprice`,
  express on a card-at-a-reader method, a script off the route, an origin that is not one https host.
- `PaymentStartResult.ClientAction` / `PaymentSession.ClientAction` (`ClientAction`, `"client_action"`): what the gateway's
  own script on the payer's page needs (a PaymentIntent's client secret for `stripe.handleNextAction`, a PayPal order id).
  A `redirected` answer carries a `redirect_url`, a `client_action` or both — never neither; a client action is only on a
  redirected answer, one line of visible ASCII up to 1,024 bytes, and prints `[client action redacted]`.
- `CredentialStripeConfirmationToken` (`"stripe.confirmation_token"`): the wallet's one-use token, sent as the session's
  `Credential` on the existing delegated-credential path (v0.20.0) — named like `stripe.shared_payment_token`.
- `Payments.Reprice(ctx, key, id, PaymentReprice{AmountMinor, ShippingOptions})` (`POST /payments/sessions/{id}/reprice`)
  and the gateway hook `HookPaymentReprice` (`payment.reprice`: `PaymentRepriceRequest` → `PaymentRepriceResult`) for a
  gateway that implements `PaymentRepricer`, on a method listing `SupportReprice` (`DispatchPaymentGatewayHook` refuses it
  otherwise; Serve subscribes it). Only before the payer approves: a session `created` or `redirected`, whose approval has
  not reached Core (`Confirm`), that no credential, kept method or reader started. At most ten `PaymentShippingOption`s,
  exactly one selected. `payments/v1` describes the method (experimental).
- The shop's side: `CommerceEndpoints.Express`, a POST on the shop's route taking an `ExpressRequest`
  (`ExpressStepQuote`/`Start`/`Complete`, `ExpressFromCart`/`ExpressFromProduct` with an `ExpressItem`, a partial
  `WalletAddress` — country, region, city, postal code, nothing else — the press, the session, the credential, the
  `ExpressPayer`) and answering an `ExpressAnswer` (with `ExpressLine`s); `DecodeExpressRequest` refuses an unknown field,
  so a street or a name in the partial address is refused, not dropped. It is the shop's own endpoint and not
  `shop.checkout/v1` (retired in v0.47.0, commerce DR-19): the basket's cookie reaches only the shop's route.
- `nildatest.Payments` holds the same rules — a re-price after `Confirm`, of a credential's session, through a method that
  cannot, refused; a refusal 409 and no answer 503 with nothing changed; a start's client action kept only while
  redirected — with `Payments.Reprice` for a gateway's test; `StubGateway` answers `payment.reprice` (`RepriceResult`,
  `RepriceErr`, `Repriced`).
- Additive and SDK-first: Core serves the hook, the route and the session's `client_action` from plan 10.2's step X2b, and
  draws the express widget from X2a. Core's X2b has them now, so the truth tests hold all three again
  (`coreahead_test.go` no longer skips them).
- EXPRESS, THE REVIEW OF X1: THE PAYER PAYS WHAT THE SHEET SHOWED, OR NOTHING. `ExpressRequest.ShownTotal`
  (`*ExpressTotal{AmountMinor, Currency}`, JSON `"shown_total":{"amount_minor","currency"}`) is the total the wallet's sheet
  showed the payer, sent with `complete` only: REQUIRED with a token kind's `credential`, optional with an order kind's
  `session`; `Validate` refuses it missing there, with `quote` or `start`, or not a positive amount in an ISO 4217
  currency. The shop re-quotes at the payer's final address and chosen `shipping_option` (which `complete` now carries)
  and on any difference answers `ExpressAnswer.Code` `ExpressTotalChanged` (`"code":"total_changed"`, HTTP 409) with the
  new total and nothing charged — `Validate` refuses such an answer with a `status`, `client_action`, `redirect_url` or
  `order_url`, unavailable, or with no message. Every quote naming a `session` carries the start's `press`, and `Validate`
  refuses one that does not: the shop re-prices only the session its start keyed by that press (`docs/COMMERCE.md` §6).
  Core's bridge forwards `shown_total` from its next X2a step (`coreahead_test.go` lists it).
- `WidgetExpressCheckout` (`"express_checkout"`): the key of Core's wallet-button widget (config `placement` — empty for a
  product's page, `cart`, `checkout` — `product_id`, `error_text`), so a shop's templates can place it; Core's X2a
  registers it as a shop widget and `TestTheWidgetKeysAreInCoresRegistry` holds the SDK's list to Core's.
- FIX: `Serve` now hands `payment.reprice` to a `PaymentRepricer`'s `RepricePayment`. It subscribed the hook and then left
  it to the author's `HandleHook`, so a PayPal-like gateway built on `Serve` failed every re-price.
- Docs: PAYMENTS.md §4 documents Core's page bridge as built — `window.nilda.express.gateways.<key> = {mount}`, the
  `nilda:express-gateway` event, the host `{element, config, locale, gateway, method, kind, quote, start, complete, done,
  available}`, the press minted per start or token kind's complete and reused by the bridge's retries
  (`TestTheExpressBridgeIsCores` holds it to Core's source) — and that Core opens a processor's origins on its public page
  responses only, while a gateway offers a switched-on express method and the shop has its Express endpoint.
- Docs: PayPal's stored-credential kind is said for a card only (`payment_type`, Orders v2 schema 2.36); a PayPal wallet's
  is not sent yet (plugin-paypal's open item P-13).

- PAYMENTS, DOOR D5 — WHICH KIND OF MERCHANT-INITIATED CHARGE (`paymentsaved.go`, `docs/PAYMENTS.md` §5 "A method kept for
  later" and "Door D5's decisions"). `PaymentSession.OffSession` (`"off_session"`): on every charge of a kept method
  (`ChargeSaved`) Core sets `OffSessionRecurring` (`"recurring"`) or `OffSessionUnscheduled` (`"unscheduled"`) from what
  the mandate is FOR — a subscription's charges recurring, a pre-order's unscheduled, an update's the kind of the agreement
  it replaces — `OffSessionOf(PaymentMandate, replaced string)` — and the gateway's `StartPaymentWithSaved` reads it to
  tell its processor (Stripe's `off_session` `recurring` / `one_off`). `""` on every session a payer is present for.
  `PaymentMandate.Replaces` (`"replaces"`): an update names the kept method whose agreement it replaces (one of the
  consumer's — Core answers 404 otherwise) and names an interval exactly when that agreement is a recurring one.
  `PaymentMandate.Validate` refuses, on a NEW mandate, a pre-order naming an interval, an update naming nothing it
  replaces and `Replaces` on anything else; a mandate Core kept before is read as it was kept (review 2026-11-05: the
  first cut read the interval, which the consumer writes, so a pre-order naming one claimed "recurring").
  The rest of the door was already here (v0.30.0): the consumer holds the kept method's id, Core the token; the charge is
  keyed and inside the mandate; a decline is a result. `nildatest` sets it, and `StubGateway.SavedSessions` records the
  sessions its kept-method charges were for.
- PAYMENTS, DOOR D5 — A CARD AT A READER, EXPERIMENTAL (`paymentinperson.go`, `docs/PAYMENTS.md` §4 "A card at a reader"):
  `SupportCardPresent` moves here and is defined. A method listing it lists its card readers, `PaymentMethod.Readers`
  (`"readers"`, `PaymentReader{ID, Label}`, 1 to 100, ids at most 255 bytes, labels 1 to 100 characters; none on any other
  method), passed on `PaymentOption.Readers`, and belongs to a `PaymentCapturer` (`DispatchPaymentGatewayHook` refuses it
  otherwise). `PaymentSessionParams.Reader` / `PaymentSession.Reader` (`"reader"`) make an in-person session: no return
  address, no `Save`, no `Credential`; Core refuses a reader the method does not list and an online session on a
  `card_present` method. The gateway answers its start `pending`; an answer with a page is closed `rejected`,
  `invalid_request`; a lost answer is held `pending` and looked up. `Payments.Void` also calls off a session still
  waiting at its reader (`pending`, not held for a person) — and, sent before the start answered (`created`), is recorded
  and handed to the reader once it answers, never a 409. A reader's payment has a deadline (the start answer's
  `ExpiresAt`, at most 30 minutes; five minutes when it names none): past it Core asks `payment.sync`, then voids it
  itself; a void unanswered eight times is left `pending` for a person, whose reject of a payment still waiting at its
  reader asks the void first. A gateway REJECTS a reader action that timed out at the processor. A report that ends a
  session drops a void asked of it (`void_requested` is never beside `resolved`), and a void is never asked of a session
  no longer voidable. A reader's id and label are one plain line: no control character, no bidirectional override or
  isolate (U+202A–U+202E, U+2066–U+2069). A kept method is never charged on a method that lists `card_present`.
  `nildatest.Payments.ExpireReader` runs Core's deadline for one reader's payment. Inside `payments/v1`, optional fields only an in-person
  gateway meets, and outside its no-breaking promise until a till built by Nilda ships green on them. `nildatest` holds
  the same rules.
- Additive: an older Core takes no in-person session (it reads no `reader`, so a session without a return address is
  refused there) and never sets `off_session`; a gateway built before ignores both. Needs the Core built on this release (its migration
  0378).

- PAYMENTS: AUTHORISE, THEN CAPTURE (`paymentcapture.go`, `docs/PAYMENTS.md` §4 "Holding the money" and §5 "Take the
  money later"). A session status `PaymentAuthorized` (`"authorized"`): the processor holds the money and has not taken
  it. The machine's new moves: created, redirected, pending and expired → authorized; authorized → pending, resolved,
  rejected (never expired — Core asks the gateway before it closes a lapsed hold). Core's machine is held to it by
  `TestCoresPaymentMachineIsTheSDKs` and Core's `TestTheMachineIsTheSDKs`.
- `PaymentSessionParams.Capture` (`"capture"`): `CaptureAutomatic` (the default, `""`) or `CaptureManual`, only on a
  method listing `SupportManualCapture` (`"manual_capture"`) and never for a session that only keeps a method.
  `PaymentSession` gains `Capture`, `AuthorizedMinor`, `AuthorizationExpiresAt`, `CaptureRequestedMinor` and
  `VoidRequested`; a captured session resolves at what was taken (its `AmountMinor` becomes it).
- The gateway's report `Payments.Authorize(ctx, id, PaymentAuthorization{AmountMinor, Currency, ProviderRef,
  ExpiresAt})` (`POST /payments/sessions/{id}/authorize`); the consumer's `Payments.Capture(ctx, key, id, amountMinor)`
  and `Payments.Void(ctx, key, id)` (`…/capture`, `…/void`). One capture per session, of at most what is held; the same
  amount again is the same capture, another is 409; a refund of an authorized session is 409. A 503 is a gateway that
  did not answer: Core keeps it asked and asks again with the same key.
- Gateway hooks `HookPaymentCapture` (`payment.capture`: `PaymentCaptureRequest` → `PaymentCaptureResult`) and
  `HookPaymentVoid` (`payment.void`: `PaymentVoidRequest` → `PaymentVoidResult`), asked under the session's lock with
  the idempotency key `CaptureKeyPrefix`/`VoidKeyPrefix` + the session's id. A gateway implements `PaymentCapturer`;
  Serve subscribes it, `DispatchPaymentGatewayHook` checks both directions and refuses a describe answer listing
  `manual_capture` from a gateway that is not one. `payments/v1` describes both methods.
- `PaymentFailVoided` (`"voided"`): Core's verdict for a hold the consumer let go; a gateway reporting it is refused.
- `nildatest.Payments` holds the same rules — a capture above the hold, a second capture of another amount, a refund
  before the capture and a capture or void of a session that holds nothing are refused; a lost answer is asked again by
  `Deliver` under the same key — and `ExpireHold` runs Core's expiry of one hold. `StubGateway` answers both hooks
  (`CaptureResult`, `CaptureErr`, `Captured`, `VoidResult`, `VoidErr`, `Voided`).
- A hold report's rules (Core's `Authorize`, `docs/PAYMENTS.md` §4 step 1): a deadline already past is kept as now, so
  the hold lapses at the next sweep (seven days when none is named, thirty at most, as before); the same hold reported
  again with another deadline keeps it — and the consumer hears it — while no capture or void was asked; a hold of
  another amount or currency is 422 on an `authorized` session too; once a capture or void was asked a hold report
  moves nothing (the same hold while `authorized`, 409 after — never a slow capture back to `authorized`); and a
  session held for a person (`amount_mismatch`) is 409, its reported amount kept. `nildatest` holds the same rules.
- A void whose answer was lost (Core's `Reject`, `docs/PAYMENTS.md` §4): a gateway's `cancelled` or `expired` on an
  `authorized` session whose void was asked ends it as the void's answer would — `rejected`, `voided`, the void no
  longer owed — so the consumer hears it was voided. `nildatest` holds the same rule.
- The reserved payment names shrink to `partial_capture` (multicapture, which the contract does not do).
- Additive: an older Core answers the three routes 404 and ignores `capture` — it takes the money at once — so read the
  session's `capture` back: one that does not say `manual` holds nothing. Needs the Core built on this release.


- `ServiceContract.Status` (`"status"`): `"experimental"` marks a published contract outside the v1 no-breaking promise
  until its first Nilda plugin ships green on it; empty or `"stable"` is inside it. `ServiceContract.Experimental()`,
  `ContractStable`, `ContractExperimental`. `ParseContract` refuses any other status.
- `ContractMethod.Write` (`"write"`, `ContractWrite{Record, Undo, Emits}`): a WRITE COMMAND — a method by which a plugin
  changes a record its provider keeps. `ParseContract` holds it to `docs/WRITE_COMMANDS.md` §2: idempotent, fallback
  `block`, never a read tool, never one of Core's hooks, its answer requiring `record_id` and `already`
  (`WriteAnswer`), an `undo` that is a write command of the same record kind whose request requires `record_id`
  (`UndoInput`), and the event it emits once committed.
- `docs/WRITE_COMMANDS.md`: the pattern every write any contract carries keeps — the idempotency key stored by the
  provider under a unique index for as long as the record lives, the writing plugin kept on the record, the undo, the
  event back, compensation instead of transactions across plugins.
- Additive: no contract shipped before carries either field, so each loads as before; an older Core that reads a
  contract file with them is built on an older SDK and never sees them.

## v0.57.0 — 2026-11-04 (privacy requests by phone)

- `PrivacyRequest.Phones` (`"phones"`, omitted when empty): numbers an operator holding `privacy.manage` typed for a
  guest who booked with a phone and no address. A phone is never verified, so Core sends one only from that operator.
  Each is in the one normal form `NormalizePrivacyPhone` writes — the ASCII digits, a leading `00` dropped, `""` below
  6 or above 20 digits (booking's blocklist rule, moved here so Core and every plugin compare alike). Exact on that form,
  never a suffix or a fuzzy match: an erasure that matched another guest cannot be taken back. It guesses no country, so
  `+43 660 1234567` and `0660 1234567` are two numbers and Core's screen asks for both. `DispatchPrivacyHook` hands a
  holder the normal forms and drops an entry that is no phone.
- `PrivacyRequest.AskedPhone(phone)`: the match, by that rule; `""` is never asked about.
- `PrivacyRecord.Phone` (`"phone"`): the request phone a record matched. A record names exactly one of `Email` or
  `Phone`, one the request asked about; `PrivacyExport.Validate` refuses a record naming neither, both, or an unasked
  one, and refuses the whole answer for it. `Email` is now omitted from the wire when empty — every valid answer before
  this one had an address, so none of them changes.
- `nildatest.CheckPersonalDataHolderByPhone(ctx, h, phone)`: the export, erase, export, erase round asked by phone.
- Additive both ways: an older Core sends no `phones` and an older plugin ignores them. Needs the Core that sends them.

## v0.56.0 — 2026-11-04 (Core quiets a plugin's own API calls and events made while serving an importer call)

- `CallHeader` (`"X-Nilda-Call"`): inside a hook call whose request Core named (`CallOf(ctx).RequestID`), every request
  the API client makes with that `ctx` — any verb, any scheme — carries the id on this header, and `Core.Emit` puts the
  same id in `EmitEvent`'s gRPC metadata under `x-nilda-call`. Outside a call, or in one Core did not name, neither is
  sent. Core uses it to keep quiet the callbacks a plugin makes while serving an importer call; it names a call only
  while that call is in flight. Nothing to change in a plugin that passes its call's `ctx` on. Needs the Core that
  reads it; an older Core ignores the header and the metadata.

## v0.55.0 — 2026-11-04 (a form can pick a file)

- `FormFile` (`"file"`, the widget vocabulary's `FieldFile`) is a form field type: one Core media id of any kind — the
  file a downloadable product sells, as WooCommerce's "Downloadable files" picks it. Core's picker for it offers the
  library's private files too. Needs the Core that draws it.

## v0.54.0 — 2026-11-04 (a file that is sold is private, and a plugin's whole admin can be translated)

- `MediaItem.Private` and `API.SetMediaPrivate(ctx, id, private)` (`PATCH /media/{id}`, `media.write`): a private
  media item is served to nobody on its public address (`/api/v1/media/{id}/file` answers "not found" for it, every
  size), so a file a plugin sells is not free to whoever learns its address. Core refuses to make private a file a page,
  a post or a setting shows, naming them (an `*APIError`, 422); upload a copy for the sale.
- `MediaFile` now reads the bytes through the API's own file route (`GET /media/{id}/file`, `media.read`) with the
  plugin's token, so it opens a private item too; it no longer fetches the item's `url`. The bytes are the original,
  always as a download (`Disposition` is `attachment` with the file's name). Needs the Core that serves the route.
- `nildatest.Site` serves both and refuses a private file on the public address; `SetMediaUsedOn(id, where…)` makes
  it answer as Core does for a file the site shows.
- The translation bounds follow Core's, which now sends an admin only its own language's table:
  `MaxManifestTranslationStrings` is 1500 a language (was 300), the new `MaxManifestTranslationLocaleBytes` is 192 KiB a
  language, and `MaxManifestTranslationBytes` is 1 MiB for all languages as stored (was 128 KiB, which every admin's
  browser used to receive). A manifest within the new bounds needs the Core that has them.

## v0.53.0 — 2026-11-03 (which door Core took a call through, and abilities no model is offered)

- `CallerKind(ctx)` and `CallInfo.CallerKind`: which door Core took the hook call through — `CallerKindAI` (the
  site's assistant: the panel's chat, the app's, Core's admin tools acting for it), `CallerKindMCP` (a connected AI
  app, or a connector's REST invoke), `CallerKindImporter` (Core's importer) or `CallerKindOwnerUI` (a person's own
  press) — and `false` when Core did not say: an older Core, or one of Core's own hooks. It is the new wire field
  `HookRequest.caller_kind`, set by Core's own code and never from the payload, so a model that writes an ability's
  arguments cannot write it (`TestTheCallerKindNeverComesFromTheArguments`). A kind names a door, never a person.
  `nilda.WithCallInfo(ctx, nilda.CallInfo{CallerKind: …})` sets it in a plugin's test.
- `Ability.Callers` (`"callers"` in plugin.json, written by `nildatest.ManifestAbilities`; the wire's
  `Ability.callers`): the caller kinds Core may call an ability for. Empty is every ability before. One that names
  neither `ai` nor `mcp` is in no tool list a model reads, and Core refuses it to a kind it does not name; Init
  refuses a kind Core does not send, or one named twice. Booking's import doors are the first (its plan's ADR-7: the
  guest list never passes through an AI). Both need the Core that reads them; check `CallerKind` in `Run` as well.

## v0.52.0 — 2026-11-03 (the v0.50.0 work below, tagged again; no change of its own)

## v0.51.0 — 2026-11-03 (the v0.50.0 work below, tagged again; no change of its own)

## v0.50.0 — 2026-11-03 (an action's one-time value, a report's notice, a body, a layout, a direction, Core's resources typed and faked, a route's gross prices, the manifest bounds)

- Core's manifest bounds, exported: `MaxManifestAdminPages`, `MaxManifestLabelLen`, `MaxManifestTranslationLen` and the
  rest of the 86 `MaxManifest…` constants (manifestbounds.go, the guide's table) — every count, length and size Core's
  manifest validation states as a number, each with its unit (a count, characters or bytes), held to Core's source and
  its unit by `TestTheManifestBoundsAreCores`, so a plugin's test holds its plugin.json to Core's numbers instead of
  copies (the shop's sixty had gone stale: a translation string was 400 bytes there and is 500 characters in Core).
- `AdminActionResult.Reveal` (and `MaxAdminRevealLen`): a value the owner must copy now — a new API key — drawn by the
  admin in a dialog that stays until closed, with a copy button, never translated and kept out of Core's logs.
- `AdminReportResult.Notice` (and `MaxAdminNoticeLen`): one sentence above a report, chiefly what a zero means
  ("requests are switched off"), translated like a label. Core's lesson 13; the shop's Reports page already used all
  eight of Core's metrics, so it had nowhere to say it.
- Both found by the shop's Unit 12 end review; Core draws them from the same release.
- `TextBody`, `BodyText`, `CheckBody` and `ErrNotABody`: a content item's body as the Lexical document Core stores and
  refuses any other shape of (`TestTheBodyRuleAndTheDirectionAreCores` holds `CheckBody` to Core's rule).
- `LayoutTree`, `LayoutNode`, `LayoutSection` / `LayoutColumn` / `LayoutWidget`, and `Widget…` keys for the shop's
  widgets beside `WidgetButton` and `WidgetPostContent` (held to Core's LayoutNode and widget registry).
- `LocaleDirection`: "rtl" or "ltr" from the language's script, Core's list of right-to-left scripts.
- `ShowsPricesIncludingTax(r)` and `nildatest.Visitor.ShowPricesIncludingTax`: whether a consumer price must include tax,
  as Core tells the shop's own routes (EU Directive 98/6/EC) — the hook queries' answer, for its cart page and offer cards.
- Core's resources, typed: methods on `*API` for the REST routes a plugin used through the untyped `Get`/`Post`/`JSON` —
  `User`, `Users` (`UserQuery`), `Site`, `PageBySlug` (`PublishedPage`, `HeadMeta`), `Breadcrumbs` (`Crumb`),
  `ContentTerms`, `SetContentTerms` (which keeps the item's other taxonomies, as Core's full-replace PUT does not),
  `TaxonomyTerms` (`Paging`), `CreateTerm` (`NewTerm`), `TermContent` (`TermContentQuery`, `ContentRef`), `Menus`,
  `Menu` (`MenuTree`), `CreateMenu`, `AddMenuItem` (`NewMenuItem`), `HoldingPages` (`HoldingPage`), `SetLayout`
  (`LayoutWrite`), `PublishContent` (`PublishResult`), `Media` (`MediaItem`) and `MediaFile`; with `Term`, `Menu`,
  `MenuItem`, `User`, `Site`, and the constants `MenuLocation…`, `MenuItem…`, `LayoutWrittenTo…` and `UserStatus…`.
  `TestTheTypedRoutesAreCoresOwn`, `TestTheTypedShapesAreCores` and `TestTheTypedConstantsAreCores` hold them to Core.
  `MediaFile` answers a `MediaBytes` — the open bytes with the item and the type, length and `Content-Disposition` Core
  served them with — so a plugin streaming a download needs no second read; Core's REST API has no file route, and the
  shop's `GET /media/{id}/file` on it was a 404 on every install.
  nildatest.NewSite: a stateful fake of the same routes (and the content routes) for a plugin's tests. Its `/reference` routes answer
  from its own `Reference()`, so one fake Core serves both.
- nildatest.Reference: `SetEUVATRates`, `SetExchangeRates`, `SetTaxTable`, `Down`, `Asked` — it answered two of the five
  reads, so a plugin's invoices and tax table needed fakes of its own.
- The guide says what today's Core does: a translation string is bounded at 500 characters, not 400 bytes; an
  `editor_commands` `content` must be an object with a `nodes` list; a row action whose handler panicked is "may have
  run", like a lost answer; and on Dragonfly a full kv namespace is re-counted at most once a minute before a refusal.
  nildatest's `Payments.Decide` refuses a note holding a NUL, as Core's does.
- Every payment `Validate` (session, refund, resolution, rejection, address, credential, dispute, external refund,
  charge), the idempotency key, and a gateway's describe, start and refund answers refuse a NUL character in their
  text, as Core does since its 2026-10-30 review: "text in a payment may not hold a NUL character". nildatest refuses
  one in a pending or refund-resolve report's `provider_ref` too. `TestTheNULRuleIsCores` holds each to Core's line.

## v0.49.0 — 2026-11-03 (what Core sends a plugin, typed)

- Core's own events by name: `EventContentCreated` … `EventContentImported`, `EventFormSubmitted`,
  `EventFormSubscribe`, `EventUserErased` (beside the existing `EventUserEmailVerified`), and `CoreEventData` for their
  data (`docs/EVENTS.md`, "Core's own events"). `TestCoreEventNamesAreCoresOwn` holds the list to Core's.
- The storefront's wire: `AddToCartRequest` and `FirstTouch` (what Core's add-to-cart button sends), `CommerceOutOfStock`
  and `CommerceOutOfStockCode` (the 409 that opens the back-in-stock form), `CommerceRedirectHeader` ("Nilda-Redirect").
  `TestTheStorefrontWireIsCoresScript` holds them to Core's script.
- `SchemaExport` and `TableExport`: a plugin's kept data as the Plugins screen exports it, for a successor that takes it
  in. `TestTheDataExportIsCoresShape` holds them to Core's.
- nildatest: `AsUser`, `AsAgent`, `FromVisitor` (and `Visitor`) put a test request in the shape Core's proxy sends.
- `Cap…` constants, one per capability Core registers (`TestTheCapabilitiesAreCoresOwn`, both ways), and
  `AdminPageURL` / `AdminFormURL`, where Core's admin draws a plugin's page and form (`TestTheAdminAddressesAreTheAdminsOwn`).
- Additive only. Found by the shop's Unit 12 end review: the shop spelled each of these by hand.

## v0.48.0 — 2026-10-27 (the default page of a plugin's own content type)

- Manifest `templates`: `[{content_type, name, tree}]` — the default single page of a content type the manifest
  declares, in the page builder's layout format (`docs/PLUGIN_SDK.md`, "The default page of your content type"; Core
  D-109). The active theme's own design and the owner's edit win over it; switching the plugin off takes it back.
  Manifest only: no Go API changes, so a plugin may declare it against any SDK version Core reads.

## v0.47.0 — 2026-10-26 (four retired contracts removed: offers, business buyers, back-in-stock, the shop's checkout for adapters)

- Removed `shop.offers/v1`, `shop.buyers/v1`, `stock.alerts/v1` and `shop.checkout/v1` — their contract files, their
  types (`Offer*`, `OffersProvider`, `BuyerTerms*`, `Quote*`, `BuyersProvider`, `StockAlertsDescription`,
  `StockAlertProvider`, `Checkout*`, `CheckoutProvider`), the `Services` methods that called them (`Offers`,
  `ConfirmOffers`, `BuyerTerms`, `RequestQuote`, `OpenQuote`, `StockAlertsDescription`, `SubscribeStockAlert`,
  `CheckoutDescription`, `CreateCheckout`, `UpdateCheckout`, `GetCheckout`, `CompleteCheckout`, `CancelCheckout`),
  `OffersMethods`, `BuyersMethods`, `StockAlertMethods`, `CheckoutMethods`, and `docs/OFFERS.md`, `docs/BUYERS.md`,
  `docs/STOCK_ALERTS.md`, `docs/CHECKOUT.md`. Offers, wholesale buyers and quotes, back-in-stock requests and the
  agentic checkout (ACP, UCP) are the shop's own features since commerce DR-19 (Unit 12): nothing provides or consumes
  these contracts any more, and dropping `shop.checkout/v1` also removes a provider that was handed every agent
  checkout's payment credential. Breaking for a plugin that used them; the retired plugins (plugin-offers, plugin-b2b,
  plugin-stock-alerts, plugin-acp, plugin-ucp) are not built any more. `TestContractsHaveNoRetiredOnes` keeps them gone.
- Kept: `StockAlertRequest`, `StockAlertResult` and their three statuses — what Core's "notify me" form sends the shop's
  `CommerceEndpoints.StockAlert` and reads back — and `CommerceEndpoints.StockAlert` / `StockAlertConsent`;
  `ShopOrderLine.OfferID` and `QuoteID` (the shop writes them).

## v0.46.0 — 2026-10-26 (an Install line at the top of a page; the site's one recycle bin for a plugin's own records)

- `AdminPage.Install`: on a `list` or `settings` page, the capability or contract of one of the manifest's `recommends`.
  Core draws its Install / Switch on line for it at the top of the page until something on the site brings it, for a
  person who may install plugins; a value that is not one of the plugin's recommends, or a report or calendar page that
  sets it, is refused (`docs/PLUGIN_SDK.md`, "The same line on a page"). An older Core ignores the key.
- The `trash` capability, `Core.Trash(ctx, TrashItem{Kind, ID, Name, ExpiresAfter})` and `Core.Untrash(ctx, kind, id)`:
  a plugin keeps a deleted row marked in its own tables and tells Core it is in the site's ONE recycle bin; Core lists
  it with its own items for 30 days (an hour to 30 days when asked) — Core D-108, commerce DR-22. On the wire
  `PUT`/`DELETE /api/rest/v1/plugin-trash/{kind}/{id}` under the plugin-only scope `manage:trash`.
- `TrashRestoreHook` (`trash.restore`) and `TrashPurgeHook` (`trash.purge`), admitted by `trash`, and
  `DispatchTrash(ctx, hook, payload, restore, purge)`: Core asks the owning plugin to bring an item back (a refusal is
  its answer, in its words) and tells it when one is gone for good — only a person's act or the 30 days, never an
  ability or an assistant tool. `TrashRef`, `TrashRetention`, `MinTrashRetention`, `MaxTrashKind`, `MaxTrashID`,
  `MaxTrashName`, `TrashItem.Validate`.
- `nildatest.NewTrash()`: a fake of the bin's routes (403 without `trash`, 422 for an item Core refuses) that drives
  the two hooks as Core does — `Items`, `Restore`, `Purge`, `TrashEntry`, `HookFunc`.

## v0.45.0 — 2026-10-26 (the buyer's profile inside the account)

- `AccountProfileSlot` (`data-pb-profile`): the element in an account view that Core's profile panel replaces —
  name, email, password, devices, my data, delete, all Core's own routes (`docs/COMMERCE.md` "The profile").
## v0.44.0 — 2026-10-25 (the buyer's account inside the site)

- `CommerceSignInRequired(w)` and `CommerceSignInHeader`: a members-only account view answers a signed-out visitor
  401 with `Nilda-Sign-In: required`, and Core's account shell draws Core's own sign-in panel in the mount, then asks
  for the same view again once the buyer is signed in (`docs/COMMERCE.md`).
- `AccountNavAttr` (`data-pb-nav`): a link in the account fragment Core's shell follows in place, the view kept in the
  page's address as `?shop=<query>` and forwarded to the endpoint on first render.
- `AccountVocabulary`: the classes a members area wears — the account widget's style parts, drawn by Core from the
  site's design tokens.
- `EventUserEmailVerified` (`user.email_verified`): a person confirmed their address (the confirmation link, or a
  sign-in provider that verified it); never sent for a sign-up that proved nothing.
- `nildatest.AsksForSignIn`: whether a response is the sign-in answer the shell listens for.

## v0.43.0 — 2026-10-25 (the mail door: mail a plugin declares and the owner edits; the visitor's language; events the site can listen for)

- `EmailTemplateDecl`, `EmailVariable`, `EmailTemplateText` and the manifest's `email_templates`: a plugin declares each
  mail it sends — words per language in Core's Liquid, recipient (`EmailToPerson`, `EmailToOwner`, `EmailToOther`),
  lane (`EmailTransactional`, `EmailMarketing`), required, variables (kinds `EmailText`, `EmailHTML`, `EmailURL`,
  `EmailNumber`, `EmailDate`, `EmailList`, `EmailObject`) — and Core keeps it as `<plugin key>.<key>` in its template
  store, where the owner and the assistant edit it. At most 64 templates; English required; a key is never reused.
- `Core.SendTemplatedEmail(ctx, TemplatedEmail{Key, To, Locale, Data, ReplyTo, Ref, IdempotencyKey})` and
  `ErrTemplateOff`: send a declared template by key; Core renders the owner's words in the site's mail layout, takes
  the lane from the template, adds the owner's copies, logs it with `Ref`, and sends the same idempotency key once in
  24 hours. A switched-off template answers `ErrTemplateOff` (not a failure). The contract gains
  `SendTemplatedEmail`.
- `nildatest`: `Host.UseEmailTemplates`, `ManifestEmailTemplates`, `Host.SwitchOffTemplate`; a templated mail is
  recorded with `Key`, `Ref`, `Locale`, `Data`, `ReplyTo`, `IdempotencyKey` and the default's words rendered.
- `VisitorLocale(r)`: the language the visitor is reading — always one of the site's languages, from the page's
  address or the browser's preference.
- `EventDecl`, `EventField` and the manifest's `emits`: a declared event joins Core's catalogue — automations start on
  it, webhooks subscribe to it ("Shop: Order paid"). At most 32. An undeclared event still reaches plugins only.

## v0.42.0 — 2026-10-24 (report rows that link and act; a setup page and what goes well with a plugin; why a site cannot take a payment yet; whether a site publishes a privacy policy)

- `ColumnLink` (`"link"`, a `ReportLink` cell: `{label, page}` an own declared page, `{label, screen}` one of
  `ReportScreens()`'s Core screens, `{label, install}` one of the manifest's `recommends`) and `ColumnAction`
  (`"action"`, a cell holding one of the page's declared action keys or `""`): a report row that says what to do
  next opens it or does it. A report page may declare `actions`; a press sends the row's `ReportRowKey` cell as the id.
  `AdminReportResult.Validate(page)` and `ReportLink.Validate` check both. `ColumnTypes()` does not grow: the two are a
  report's cells alone.
- `SetupStatusHook` (`"setup.status"`), `SetupStatus` (`Done`, `Total`, `Completed`), `MaxSetupSteps`,
  `DispatchSetupStatus`, and the manifest's `setup_page`: Core opens the plugin's setup report after install and shows
  "Finish setting up <plugin> (x of y)" in its onboarding list until the plugin says completed.
- `Recommendation` (`Capability` or `Contract`, and `Why`), `MaxRecommendations` (8), `MaxRecommendationWhy`,
  `ValidateRecommendations`, and the manifest's `recommends`: Core shows "Goes well with" with the marketplace's
  plugins for each and an Install button.
- `Payments.Readiness(ctx, currency)` and `PaymentsReadiness` (`Gateways` of `PaymentGatewayState{Key, Name,
  Enabled}`, `MethodsOn`, `Test`), `GET /payments/readiness`: "no gateway installed", "installed and switched off" and
  "none takes this currency" told apart. `nildatest` answers it, and `nildatest.Payments.SwitchGateway` switches a
  gateway off.
- `Reference().PrivacyPolicy(ctx)` and `PrivacyPolicy` (`Published`, `Path`), `GET /reference/privacy-policy`: whether the
  site publishes a privacy policy — Core's written one at `/privacy`, or a published page at the slug `privacy`.
  `nildatest.NewReference` (`SetSeller`, `SetPrivacyPolicy`, `Core`) answers it and `Seller`.
- Needs the Core release built on it; an older Core ignores `setup_page`, `recommends` and report `actions` and draws
  link and action cells as text, and answers `Readiness` and `PrivacyPolicy` 404. Additions only; `surface.txt` grows by 47,
  `nildatest/surface.txt` by 6.

## v0.41.0 — 2026-10-24 (an admin button, form or setting that always asks; Core says when the assistant asked)

- `RowAction.AlwaysAsk`, `PageForm.AlwaysAsk`, `SettingField.AlwaysAsk` (`always_ask` in plugin.json): the assistant
  asks the person before pressing such a button, saving such a form or changing such a setting, whatever a connector
  was granted — the screen is no longer a second door around an `AlwaysAsk` ability.
- `CallInfo.ViaAssistant` (`contract.HookRequest` field 7): true when the site's assistant asked for the hook call, so
  a plugin holds the assistant to its own limits on every door.

## v0.40.0 — 2026-10-24 (an ability that always asks; the test host refuses a refund that would pay twice)

- `Ability.AlwaysAsk` (and `always_ask` on the wire, `contract.Ability` field 7, and in plugin.json, which
  `nildatest.ManifestAbilities` writes): Core asks the person before every call of such an ability, whatever a connector
  was granted — for money moving and data leaving the site. Needs the Core release built on it; an older Core ignores
  the field and gates the ability by its class as before. Additions only; `surface.txt` grows by 1.

- `nildatest`'s payments refuse a refund while a chargeback on the session is open (409) and count a lost chargeback's
  amount as already given back (422 past the rest; one in another currency counts as the whole payment), as Core does
  since the release that keeps `PaymentSession.Instrument`. No new names; `surface.txt` does not change.

## v0.39.0 — 2026-10-24 (the ECB's euro rates, with exact cross rates; what a payment was paid with)

- `Reference().ExchangeRates(ctx, at)` and `ExchangeRateSet` (`Day`, `PublishedAt`, `Rates`, `Source`, `FetchedAt`): the
  European Central Bank's euro reference rates in force at an instant, from Nilda Central through Core, as decimal
  strings; `ExchangeRateSet.Rate(from, to)` is the exact cross rate through the euro (a `*big.Rat`). For an invoice in a
  currency other than the seller's national one, which states its VAT in the seller's currency (Directive 2006/112/EC
  Art. 91(2), 230). Needs the Core release built on it; an older Core answers 404. Additions only; `surface.txt` grows by 8.
- `MailAddressBlocked(err)` and `MailDeferred(err)` (with how long to wait): read why Core did not send a mail — an address
  that bounced or complained, or the site's email paused, its daily allowance spent, or this plugin over its sending rate.
  A transactional mail is never answered `nil` when it was not sent (it was, for the pause and the allowance, before: a shop
  switched a gift card on as mailed). `nildatest.Host.EmailRefusal`, `MailBlockedError()` and `MailDeferredError(retry)`: a
  test host that refuses exactly as Core does. `google.golang.org/genproto/googleapis/rpc` becomes a direct requirement.
  Needs the Core release built on it. Additions only; `surface.txt` grows by 2, `nildatest/surface.txt` by 3.
- `CommerceProductPages` (`ProductForContent`) and `HookCommerceProductForContent` (`"commerce.product_for_content"`): an
  optional extra of a shop — which product a content item, a product's own page, is — so a product widget on that page with
  no product chosen draws it. `Serve` subscribes the hook only for a shop that implements it. Needs the Core release built
  on it; an older Core never asks. Additions only; `surface.txt` grows by 3.

- `PaymentResolution.Instrument` (`"instrument"`) with `InstrumentCard`, `InstrumentSEPADebit`, `InstrumentBankTransfer`,
  `InstrumentWallet`, `InstrumentOther`, and `PaymentSession.Instrument` and `PaymentSession.ResolvedAt`: a gateway says what
  the payer paid with, and a session keeps it and the moment it first resolved. A shop reads them for how long the money can
  still be claimed back — a bank debit for eight weeks, a card for about four months. `Validate` refuses any other value; an
  older gateway sends none and stays valid. `nildatest` copies the instrument and stamps `ResolvedAt` once. Needs the Core
  release built on it. Additions only; `surface.txt` grows by 8 (three fields, five constants).

## v0.38.0 — 2026-10-23 (a row's buttons that fit it, and filters above the rows)

- `RowAction.ShownWhen` (`"shown_when"`) and `RowCondition` (`Column`, `In`, `NotIn`): a list page's button is drawn
  only on the rows whose cell fits — "Approve" on a request, "End the hold" on a held booking — instead of on every row,
  where pressing the wrong one was the owner's only way to learn it did not fit. A null cell reads as `""`. A
  convenience of the screen, not a lock: your hook still checks the row.
- `AdminPage.Filters` (`"filters"`) and `ListFilter` (`Key`, `Label`, `Column`, `Kind`, `Choices`, `AlsoColumn`,
  `Periods`): drop-downs above a list page's rows. `FilterChoice` matches one stored value of a column;
  `FilterPeriod` matches a date or timestamp column against a stretch of days in the site's time zone (`PeriodToday`
  … `PeriodLast30`, listed by `FilterPeriods()`), and with `AlsoColumn` matches when either column falls in it.
  `MaxListFilters` is four per page.
- Needs the Core release built on it; an older Core ignores both keys and draws every button and no filter, so a plugin
  built on this still installs there. Additions only; `surface.txt` grows by 29.

## v0.37.0 — 2026-10-22 (privacy requests about the people in a plugin's own tables)

- The `personal_data` capability and its two hooks, `HookPrivacyExport` (`"privacy.export"`) and `HookPrivacyErase`
  (`"privacy.erase"`), each within `PrivacyHookBudget` (15 s): a plugin that keeps data about people answers the site's
  access and erasure requests (GDPR Art. 15, 17, 20; Art. 28(3)(e)) by email (Core D-103). Implement
  `PersonalDataHolder` (`ExportPersonalData`, `ErasePersonalData`) and `Serve` subscribes and answers both;
  `DispatchPrivacyHook` routes them by hand.
- `PrivacyRequest` (`Emails`, `RequestID`, `Asked`), `NormalizePrivacyEmail`; `PrivacyExport` of `PrivacyRecord`s, each
  naming the address it matched — one about an address Core did not ask about refuses the whole answer
  (`PrivacyExport.Validate`); `PrivacyErasure` with `Erased`, `Kept` (`PrivacyKept`: anonymised, the fields kept and
  why) and `Held` (`PrivacyHeld`: not erased, and why), each on `PrivacyBasisLegalObligation` (Art. 17(3)(b): the
  accounting facts of a payment) or `PrivacyBasisLegalClaims` (Art. 17(3)(e): an open dispute)
  (`PrivacyErasure.Validate`); `MaxPrivacyRecords` (5,000) per answer.
- `nildatest.CheckPersonalDataHolder`: the round Core runs — export, erase, export again — and the rules the guide
  states (everything found is accounted for, a held record is one export returned, erasing twice changes nothing).
- Needs the Core release built on it; an older Core refuses `personal_data` as an unknown capability. Additions only;
  `surface.txt` grows by 39, `nildatest/surface.txt` by 1.

## v0.36.0 — 2026-10-22 (the step picker)

- `PluginMobile.Label` (`"label"` on a plugin's `mobile` block): what the plugin does in two or three plain words, the
  row the owner app's step picker shows at its first level, translated through your translations; without it the
  picker shows your `Name`.
- `PageMobile.Pick` (`"pick"` on a pin page): makes the page a level of the step picker; needs `pin: true`.
- `PagePick`: a pin page's `group_by`, `photo`, `tools` and `actions`.
- `PickGroupBy`: one way to group a page's rows, by a column or a taxonomy through the column holding each row's
  content id.
- `PickAction`: one chip offered after a pick — a field, a row action, an ability, or only a sentence.
- `PickOpSet`: a typed value sets the field.
- `PickOpAdd`: a typed value is added to a money or number field.
- `PickOpPercent`: a typed value changes a money or number field by a percentage.
- `PickToneWarning`: draws the chip in the warning colour, and never first.
- `MaxPickActions`: four chips per page.
- `MaxPickTools`: twelve tools a pin of the page may bring.

## v0.35.0 — 2026-10-21 (a second value for pickers)

- `AdminPage.Detail` (`"detail"`): on a `list` page, the key of a text column of its table that is shown after the
  name wherever the page's rows are picked (a form's reference field) or named (a list column with `Reference`) —
  "Yoga flow · yoga-flow-2" — so two rows whose first column reads the same can be told apart. No value there shows
  the name alone. It must be a column of `Table` other than the first of `Columns`, a text column, and only a
  `list` page may set it; it need not be among the displayed columns. Needs the Core release built on it; an older
  Core ignores the key and shows the name alone. Additions only; `surface.txt` grows by 1.

## v0.34.0 — 2026-10-19 (the tax table beyond the EU)

- `Reference().TaxTable(ctx, day)`: the reference rows Nilda Central keeps for the places beyond the EU, applying on a
  day (Brussels time) — a `TaxTable` of `TaxReferenceRow`s, each with a stable key, a kind (`TaxRowRate`,
  `TaxRowThreshold`, `TaxRowImportRegime`, `TaxRowRegistration`, `TaxRowNotice`), its country and subdivision, the days
  it applies, its official source and the day it was read, and a value announced for the next day (`TaxReferenceNext`).
  Read a row's value with `Rate` (`TaxRateValue`), `Threshold` (`TaxThresholdValue`), `ImportRegime`
  (`TaxImportRegimeValue`), `Registration` (`TaxRegistrationValue`) or `Notice` (`TaxNoticeValue`); `TaxTable.Of` is one
  country's rows. Needs the Core release that serves `/api/rest/v1/reference/tax-table`; an older Core answers 404.
  Additions only; `surface.txt` grows by 52.

## v0.33.0 — 2026-10-19 (calendar admin page; link targets; form replacements; widget preview flag)

- The `calendar` admin page kind: `AdminPageCalendar`, `AdminCalendarHook`, `AdminCalendarRequest` /
  `AdminCalendarResult`, `CalendarEvent`, `CalendarShade`, `DispatchAdminCalendar`; `AdminPage.RowsPage` and
  `DefaultView`. Needs the Core release built on it; an older Core drops the page.
- Link targets — where a site's links, menus and the assistant may lead into your plugin: `LinkTargetsHook`
  (`"link.targets"`), `LinkTargetsRequest`, `LinkTarget` / `LinkParam` / `LinkChoice` / `LinkTargetProvider`,
  `LinkParamSelect` / `LinkParamNumber`, `DispatchLinkTargets`, and `LinkTarget.Validate` for the same rules
  at Init. Needs the Core release built on it; an older Core never asks.
- `WidgetRenderRequest.Preview` (`"preview"`): true on the page builder's canvas and share-link previews of a
  draft, which a widget that records where it lives must skip. And `FormReplacement` — the manifest's
  `form_replacements`, the template forms one of your widgets replaces, at build time and on the plugin's
  first enable (a release the owner publishes).
- `LinkTarget.Validate` and `DispatchLinkTargets` now apply Core's full link-target rules: keys are trimmed,
  an empty label, a duplicate param key, a number with `Min` above `Max`, a select with no choice, a choice
  value outside `[A-Za-z0-9_.-]{0,64}` and a path character outside `[A-Za-z0-9/_.~-]` are refused, and the
  dispatch drops a duplicate target key and any target past the twentieth. `InitResult.Hooks` now says
  `link.targets` is admitted by `route`.

## v0.32.0 — 2026-10-18 (sidebar groups; columns that read as words)

- `ListColumn.Labels`: what each stored value reads as — `"labels": {"fixed_amount": "Fixed amount"}` — translated
  through your translations; the panel showed the stored code.
- `ListColumn.Reference`: the column holds a row id of another of your list pages, and is drawn as that row's first
  column, linked to it — a shipment's order reads "NLD-1042", not a uuid.
- `ListColumn.TypeBy` and `Types`: a cell drawn by its row — a discount's value is money for one kind and a
  percentage for another. `ColumnPercent` (`"percent"`) is new: the number itself, 20 is 20 %.

- `AdminPage.Group` (`"group"` on any page): the heading the page sits under in your section of the sidebar, so a
  plugin with many pages reads in a few kinds — a shop's Sales, Catalog, Marketing, Reports, Settings. Pages of one
  group sit together in the order declared; translated through your translations. The page `icon` is now drawn
  beside each page in the sidebar too; Core draws the market's common names (Lucide's: `receipt`, `package`,
  `percent`, `gift`, `truck`, `star`, `undo-2`, `shield-alert`, `bar-chart`, `list-checks`, `activity` …).

## v0.31.0 — 2026-10-17 (a form that edits your own content type)

- `AdminPage.Edits` (`"edits"` on a list page with a form): the content type whose items the form edits. Core shows
  that type nowhere else — no sidebar row of its own, its taxonomies in your section — and opens your form for every
  link to one of its items, with the item's content id as the row id. Core refuses at install an `edits` naming a
  type you do not declare, a page whose form does not edit, or a type two pages claim.

## v0.30.0 — 2026-10-17 (a payment method kept for later)

**A payer's method kept for later** (PAYMENTS.md §5): a subscription's next charge, a pre-order charged when it ships.
A consumer sends `PaymentSessionParams.Save`, a `PaymentMandate` — what the payer agreed to — on a method that lists
`SupportSaveForLater`; such a session may be for 0. The gateway reports the kept method with the resolution
(`PaymentResolution.Saved`, a `PaymentSaved`); the session carries `SavedMethod`. The consumer reads it
(`GetSavedMethod`, a `SavedPaymentMethod`), charges it with the payer absent (`ChargeSaved`, `PaymentChargeParams`;
the session carries `ChargedSaved`) and forgets it (`ForgetSavedMethod`). A gateway that keeps methods implements
`SavedMethodPayer`: its token arrives inside the start request (`PaymentStartRequest.Saved`, a `PaymentSavedToken`),
and the release as `payment.saved.forget` (`PaymentForgetRequest`). A sixth gateway failure code,
`authentication_required`: the payer's bank wants them present. Core holds every charge inside its mandate — at
most its amount (`MaxAmountMinor` for an amount a rule sets), a pre-order's one charge once, a subscription's no
sooner than its interval — and a charge whose answer was lost is held pending and asked again for the same session,
which a gateway makes idempotent by the session's id: never a second charge. `nildatest.Payments` keeps, charges and forgets methods
as Core does, with the same mandate checks (`SavedMethod`, `SavedToken`, `ChargeSaved`, `ForgetSavedMethod`, and `Now` to move a renewal's clock; `StubGateway.SavedStart`, `SavedCharged`, `Forgotten`).

**A pre-order on the product page** (`CommerceProduct.PreOrder`, `CommercePreOrder`): an item sold before it exists —
Core's add-to-cart button says "Pre-order" and draws the date it ships by and how it is paid beneath it, the facts a
buyer is owed before paying. A catalogue variant may be `AvailabilityPreOrder` (`preorder`), with the
`AvailabilityDate` it ships by (shop.catalog/v1, as Google's and schema.org's pre-order are). Additions only.

## v0.29.0 — 2026-10-17 (a product's photos)

**A product's photos** (`CommerceProduct.Images`, `CommerceImage`): every photo in the order the product page's gallery
shows them, each with its media-library id (Core draws it at every size it keeps) and the choice it shows
(`Selection`), so picking a colour turns the gallery to that colour's photo. `Image` stays the main photo a tile
shows. Additions only; `surface.txt` grows by 6.

## v0.28.1 — 2026-10-17 (a secret form field; renamed SKUs)

**A form field may be `secret`** (`FormField.Secret`): a text or long-text value written and never shown back —
licence keys pasted in — whose value the assistant's confirmation card leaves out, saying only how many lines.
**`commerce.sku_renamed`** (`EventCommerceSKURenamed`): the shop announces the SKUs its product form renamed, for a
plugin that keeps SKUs to rewrite its own (CATALOG.md, "When a code is renamed"). Docs: a save the assistant sends in
part reaches your hook whole, filled from your load; `plugin_form_save` is destructive and the same save is made once,
so make your version change with everything you store. Additions only; `surface.txt` grows by 2.

**`nildatest.MobilePreview` draws a list page's form** as the app lays it out — New above the list, a row opening in
its form with its actions under it — the same picture `nilda plugin check --mobile` draws. Docs: a form's side cards
follow the main ones on a phone; a money field naming no currency is in the form's own `currency` field; a hosted
site without the AI-execution plan runs only `read` abilities, a self-hosted one every class (Core's D-96). No change
to the Go API.

## v0.28.0 — 2026-10-17 (edit forms on a list page)

**A list page can create and edit its rows** (`adminform.go`; PLUGIN_SDK.md, "A list page can also create and edit
its rows"): `AdminPage.Form` declares a form — sections, fields in the settings vocabulary plus `date`, `datetime`,
`image`, `gallery`, `repeater`, `money`, `tags`, `reference` and `stat` (`FormFieldTypes`), `shown_when` and
`required_when` — that Core draws in the panel and the Nilda app and gives the site's assistant. Two new hooks,
`admin.form.load` and `admin.form.save` (`AdminFormLoadHook`, `AdminFormSaveHook`), routed by `DispatchAdminForm`;
the save answers the row as saved, or field errors and nothing saved, or a conflict. Additions only; `surface.txt`
grows by 72.

## v0.27.0 — 2026-10-16 (a signed-in buyer's own prices; telling the site's owner)

**Telling the site's owner** (`notifications` in plugin.json; PLUGIN_SDK.md, "Telling the site's owner"): declare which
of your events the owner hears of, and Core turns each emit into a notice in the panel, the Nilda app's Activity and
a push. A manifest field only — no Go API changes (Core v0.x with the field; an older Core ignores it).

**A signed-in buyer's own prices** (`commerce.go`; PLUGIN_SDK.md, "A signed-in buyer may see their own prices"): a
shop that implements `CommercePriceGroups.PriceGroup(ctx, userID)` names the price group a signed-in visitor is in, and
Core then asks for products with `CommerceQuery.Viewer` set (`CommerceViewerOf(ctx)` inside `Product`), keeping the
pages it draws for that group apart from everyone else's. Price by the group alone. A new optional hook,
`commerce.price_group`, subscribed by `Serve` only for a shop that implements it. Additions only; `surface.txt` grows
by 10.

## v0.26.0 — 2026-10-16 (what an ability changed; the phone in your tests)

`AbilityChange` (`abilities.go`): an ability that changes something may answer, beside its own result, `changes` —
label, before, after — and Core shows the rows under the assistant's answer in the Nilda app and the panel, "Price
€12.00 → €13.00". Plain text, at most ten rows, a row without a label dropped; the model still reads the whole answer.
Additions only; `surface.txt` grows by 4.

`nildatest.MobilePreview` (`nildatest/mobile.go`): draws your plugin as the Nilda app shows it — its row on the Apps
tab, its home, each page with how it reaches the phone — and holds the drawing to a golden file
(`NILDA_WRITE_PREVIEW=1` writes it). The drawing is the one `nilda plugin check --mobile` prints, held equal to Core's
by a test over the first-party plugins. `PageMobile.Hide`'s doc no longer promises a "do this on a computer" card
the app does not draw. `nildatest/surface.txt` grows by 2.

## v0.25.1 — 2026-10-16 (the sign-in server's `iss`)

`AccountFinish.Iss`: the `iss` the service sent back to Core's callback (RFC 9207), "" when none. Compare it with
the issuer you sent the browser to — refuse a mismatch, and a missing one when the server's metadata says
`authorization_response_iss_parameter_supported`. Additions only; `surface.txt` grows by 1.

## v0.25.0 — 2026-10-16 (the owner's account elsewhere; staff acting as the person)

**The owner's account elsewhere** (`account.go`; PLUGIN_SDK.md, "The owner's account elsewhere"). Declare
`"account": {"name", "host"}` in plugin.json and implement `AccountHandler` — `AccountStart`, `AccountFinish`,
`AccountStatus`, `AccountDisconnect` — and the owner gets a Connect button with the account's status in the admin and
in the Nilda app. Core makes the link only on that press, sends the browser only to https on your `host`, binds the
sign-in to the browser that started it, and hands you the code; you keep the tokens with `SetSecret`. `Serve`
subscribes and answers the four hooks (`account.start`, `account.finish`, `account.status`, `account.disconnect`) for a
Handler that implements the interface; `DispatchAccount` is for routing them by hand. Types: `PluginAccount`,
`AccountStart`, `AccountStartResult`, `AccountFinish`, `AccountStatus`. Additions only; `surface.txt` grows by 27.

**Staff acting as the person** (`viewer.go`). `Viewer.ImpersonatedBy` is the Core user id of a member of staff acting
AS the viewer through Core's impersonation (Core sends `X-Nilda-Impersonated-By`), "" for the person themself or an
older Core. Hold what must be the person's own act — a purchase, a payment method, deleting their data — and record
both ids on what you allow. Additions only; `surface.txt` grows by 1.

## v0.24.0 — 2026-10-15 (your plugin in the Nilda app; orders, deliveries, offers and business buyers)

Additions only: `surface.txt` grows by 229 entries in all, nothing removed; `nildatest/surface.txt` unchanged. The
Nilda app's part (46 of them): In `plugin.json`: a plugin-level `description` and
`mobile` (`icon`, `headline`), a page's `mobile` (`hide`, `row`, `pin`), a report page's `metrics`, and on a column the
types `money` (with `currency` or `currency_column`) and `badge` (with `badges`). In Go: `ReportMetric`, `PageMobile`,
`MobileRow`, `PluginMobile`, `HeadlineMetric`, the `Column*`, `Badge*` and `Metric*` words with `ColumnTypes`,
`BadgeTones`, `MetricFormats` and `MobileIcons`. A row action's `confirm` is now at most 300 characters. Every installed
plugin already appears in the owner's app without any of it; see PLUGIN_SDK.md, "In the Nilda app".

**Orders, and what a plugin delivers for them** (commerce unit 10, licence keys; `docs/ORDERS.md`). Two contracts:
`shop.orders/v1`, which the shop provides — `order.get`, an order's reference, status, buyer email and language,
currency and lines with their quantity refunded (`ShopOrderRequest`, `ShopOrderResult`, `ShopOrder`, `ShopOrderLine`, the
`OrderStatus*` words, `OrdersProvider`, `OrdersMethods`, `Services.ShopOrder`); and `shop.deliverables/v1`, which a
delivering plugin provides — `describe` (the SKUs it delivers, which the shop sells as digital content) and `order.items`
(`DeliverablesDescription`, `DeliverablesRequest`, `DeliverablesResult`, `DeliveredItem` with `DeliverableKey` and
`DeliverableLink`, `DeliverablesProvider`, `DeliverablesMethods`, `Services.DeliveredSKUs`, `Services.OrderDeliverables`).
`docs_truth_test` reads Core's plugin refusal as Core now writes it (`PlainText`).

**Offers at the cart, the checkout and after the purchase** (commerce unit 10, the conversion layer; `docs/OFFERS.md`):
`shop.offers/v1`, which an offers plugin provides — `offers.for` and `offers.confirm` (`OffersRequest`, `OfferLine`,
`OffersResult`, `Offer`, `OffersConfirmRequest`, `OffersConfirmResult`, the `OfferStage*` words, `OfferPercentMax`,
`OffersProvider`, `OffersMethods`, `Services.Offers`, `Services.ConfirmOffers`); `ShopOrderLine.OfferID`. A provider
that returns a nil list now answers an empty one, for `shop.orders/v1` and `shop.deliverables/v1` too.

**Business buyers** (commerce unit 10, the B2B starter; `docs/BUYERS.md`): `shop.buyers/v1`, which a B2B plugin
provides — `buyer.terms`, `quote.request` and `quote.open` (`BuyerTermsRequest`, `BuyerTerms`, `BuyerPrice`,
`BuyerMinimum`, `QuoteLine`, `QuoteRequestInput`, `QuoteRequestResult`, `QuoteOpenRequest`, `QuoteOpenResult`, `Quote`,
`BuyersProvider`, `BuyersMethods`, `Services.BuyerTerms`, `Services.RequestQuote`, `Services.OpenQuote`). A quote's price names its quote and quantity (`BuyerPrice.QuoteID`, `MaxQty`), and an order line the
quote it was bought at (`ShopOrderLine.QuoteID`). `Services.ConfirmOffers` returns an error when an offers plugin that
is there did not answer, never "the offer ended". A quote request may be refused with its reason (`QuoteRequestResult.Refused`).

## v0.23.0 — 2026-10-15 (one list decides which agent may pay; what a buyer and a shopper are told and kept)

Additions only (`surface.txt` grows by 35 entries, `nildatest/surface.txt` by 1; nothing removed). On the wire: Core's
`GET /api/rest/v1/agents/tier` and `X-Nilda-Visitor-Key` header; optional new fields on `shop.catalog/v1`, `shop.checkout/v1`
and `stock.alerts/v1` subscribe.

### Added

- **`API().AgentTier(ctx, operator)`** and **`AgentBlocked`**: what the site's owner lets an AI agent's operator do,
  from the one list on SEO → Shopping agents — for a plugin serving an agent platform by an API key, and for a shop
  told an agent's name by another plugin (commerce plan 13, B4–B5).
- **`WithCallInfo`**: sets what `CallOf` answers, for a test driving a provider method directly; nildatest's service
  desk now tells a provider which plugin asked, as Core does.
- **nildatest**: `Services.SetAgentTier`.
- **What an agent's buyer must be told** (commerce plan 13, D2–D3): `CheckoutState.PreContract` — a
  `CheckoutPreContract` with the `CheckoutSeller`, the withdrawal period, text and form, the terms, privacy and returns
  pages and the final button's words; `CheckoutState.DigitalConsentText` and
  `CheckoutCompleteRequest.DigitalConsentText`, the download waiver's sentence sent back word for word;
  `CheckoutDescription.ReturnsURL`; `CheckoutLine.Digital`, the line the waiver is about.
- **Channel prices as EU law has them** (E1, E5): `CatalogVariant.ShownPriorPriceMinor`, the 30-day lowest price a
  reduction is announced against, and `CatalogVariant.UnitPricing` (`CatalogUnitPricing`); `CatalogVariant.PriceWithoutTax`
  (E6), a shown price that holds no VAT, for a channel to leave out.

- **Back-in-stock requests that can be limited and proven** (commerce plan 13, C1–C2): `VisitorKey(r)`, an opaque daily
  key for a request's address; `StockAlertRequest.Requester` (it) and `StockAlertRequest.ConsentText` (the sentence the
  form showed); `CommerceEndpoints.StockAlertConsent`, the plugin's sentence for Core to draw under the email box.

- **`plugin.json`'s `processing`** (documented; Core reads it): what a plugin does with personal data, who receives it
  and how long it is kept, listed in the site's privacy record while the plugin is active (commerce plan 13, D4).

### Changed

- **`Services.StockAlertsDescription`**: a stock-alerts plugin that is installed and did not answer (a timeout, an
  error, an answer the contract refuses) is now an error naming it, not `ok == false` — "nobody collects" is said only
  when no plugin provides the contract (commerce plan 13, C7).

## v0.22.0 — 2026-10-15 (back-in-stock requests)

Additions only (`surface.txt` grows by 29 entries; nothing removed). On the wire: a new contract file,
`contracts/stock.alerts/v1/contract.json`, and `stock_alert` on the commerce endpoints answer — optional, so an older
Core ignores it and draws no form.

### Added

- **`stock.alerts/v1`** (docs/STOCK_ALERTS.md): a plugin keeps back-in-stock requests — `StockAlertProvider`
  (`DescribeStockAlerts`, `SubscribeStockAlert`; `Serve` finds it, `StockAlertMethods` names it), `StockAlertsDescription`,
  `StockAlertRequest` (`Validate`), `StockAlertResult` (`StockAlertSubscribed`, `StockAlertAlready`,
  `StockAlertRefused`); the shop asks `Services.StockAlertsDescription` and `Services.SubscribeStockAlert`.
- **`CommerceEndpoints.StockAlert`**: the shop's POST for a sold-out item's request; Core's add-to-cart widget draws
  "Notify me when available" while it is set.

## v0.21.0 — 2026-10-15 (the shop's checkout, driven by an agentic-commerce adapter)

Additions only (`surface.txt` grows by 140 entries; nothing removed). A new contract file,
`contracts/shop.checkout/v1/contract.json`; nothing else changes on the wire.

### Added

- **`shop.checkout/v1`** (docs/CHECKOUT.md): the shop's checkout for an ACP or UCP adapter — `describe`,
  `session.create`, `session.update`, `session.get`, `session.complete`, `session.cancel`. The shop implements
  `CheckoutProvider` (`Serve` finds it, `CheckoutMethods` names it); an adapter calls `Services.CheckoutDescription`,
  `CreateCheckout`, `UpdateCheckout`, `GetCheckout`, `CompleteCheckout` and `CancelCheckout` with the protocol
  request's idempotency key. Every answer is a `CheckoutResult` — a `CheckoutState` (statuses `CheckoutIncomplete`,
  `CheckoutReadyForPayment`, `CheckoutRequiresEscalation`, `CheckoutCompleted`, `CheckoutCanceled`) or a
  `CheckoutRefusal` an agent can read. Completing with a `PaymentCredential` is for an `Agent` of tier `AgentBuy` only.

## v0.20.0 — 2026-10-15 (an AI agent that proves who it is, and pays for its buyer)

Additions only (`surface.txt` grows by 21 entries, `nildatest/surface.txt` by 3; nothing removed). On the wire:
`VisitorCall.agent`, and `credential` on the payment session request and the start request, `credential_types` on a
payment method — each optional, so an older Core or gateway ignores them. `credential` and `credential_types` were
reserved names until now (docs/PAYMENTS.md §8).

### Added

- **Identified agents (Web Bot Auth)**: `Agent` (`Operator`, `Tier`), `AgentTier` (`AgentBrowse`, `AgentBuy`),
  `AgentOf(r)` on your resident server, and `VisitorCall.Agent` in a visitor tool. Core checks the signature; an agent
  the owner blocked never reaches you.
- **A delegated payment credential**: `PaymentCredential` (`Type`, `Token`, `Validate`; `String` never shows the
  token), `CredentialStripeSPT`, `PaymentMethod.CredentialTypes`, `PaymentOption.CredentialTypes`,
  `PaymentSessionParams.Credential`, `PaymentStartRequest.Credential`, and `CredentialPayer` — the gateway's half,
  charging the token on the spot. Core hands it over once and keeps nothing of it.
- **nildatest**: the payments kit carries the credential to the gateway and refuses it on a method that does not take
  its type; `StubGateway` charges one (`CredentialStart`, `Charged`).

## v0.19.0 — 2026-10-15 (prices as a buyer pays them, in the catalogue)

Additions only (`surface.txt` grows by 2 entries; nothing removed; no wire change). The `shop.catalog/v1` contract file
grows two optional fields — an object in the contract takes fields it does not name, so a Core on an older SDK still
accepts an answer carrying them.

### Added

- **`CatalogVariant.ShownPriceMinor` and `ShownSalePriceMinor`**: the regular and sale price as a buyer pays them, with
  the shop's own tax when its prices are entered without it — what Google and Meta list in the EU.

## v0.18.0 — 2026-10-15 (what a visitor's own AI agent may do; files at the site's root)

Additions only (`surface.txt` grows by 18 entries, `nildatest/surface.txt` by 1; nothing removed). One wire
addition: `InitResponse.visitor_tools` (field 6) and the `VisitorTool` message — a Core that predates it ignores the
field, so a plugin declaring visitor tools still loads there and offers none. Needs a Core that grants the new
capabilities `visitor_tools` and `site_files`.

### Added

- **Visitor tools**: `InitResult.VisitorTools`, `VisitorTool` (`Name`, `Description`, `Effect`, `InputSchema`, `Paths`,
  `Run`, `Validate`), `VisitorEffect` (`VisitorRead`, `VisitorSubmit` — nothing else), `VisitorCall` and
  `VisitorToolHook`. Core publishes each beside its own public tools (WebMCP and the public MCP) as
  `<plugin-key>.<name>`. Init refuses a tool Core would refuse, and two with one name.
- **`nildatest.ManifestVisitorTools`** holds plugin.json's `"visitor_tools"` to Init, as `ManifestAbilities` does.
- **`site_files`** in plugin.json (`/agents.md`, `/.well-known/<name>`): Core sends GET and HEAD for those paths to
  your resident server. No Go API; documented in `docs/PLUGIN_SDK.md`.

## v0.17.0 — 2026-10-15 (the shop's catalogue for channels)

Additions only (`surface.txt` grows by 71 entries; nothing removed; no wire change). A new contract file,
`contracts/shop.catalog/v1/contract.json`, which Core reads from the SDK it is built with: a Core built on an older SDK
refuses a manifest naming it. `docs/CATALOG.md` is the whole of it.

### Added

- **The catalogue contract**: `CatalogProvider` (`DescribeCatalog`, `CatalogPage`, `CatalogProduct`) and
  `CatalogMethods`; `Serve` finds a `CatalogProvider` by itself, as it finds a `Carrier` (a plugin may be both). The
  shapes `CatalogDescription`, `CatalogPageRequest` (`UpdatedSince` for deltas, at most `CatalogPageMax`),
  `CatalogPage`, `CatalogProduct` (`Removed` for a product taken off sale), `CatalogVariant` (prices as numbers,
  availability, GTIN, MPN), `CatalogProductRequest`, `CatalogProductResult`, each with `Validate`.
- **A channel's calls**: `Services.CatalogDescription`, `Services.CatalogPage`, `Services.CatalogProduct`.

## v0.16.0 — 2026-10-13 (where a visitor is, the EU's VAT rates and the seller)

Additions only (`surface.txt` grows by 35 entries; nothing removed; no wire change).

### Added

- **`VisitorCountry(r)`** — the country Core placed a request to your resident server in (the `X-Nilda-Visitor-Country`
  header Core asserts and a client cannot forge): ISO 3166-1 alpha-2, the evidence EU VAT law accepts for where a
  buyer of a digital service is.
- **`API().Reference().EUVATRates(ctx, day)`** — the EU member states' VAT rates on a day (`EUVATRateSet`,
  `EUVATRate`, `Standard`, `Reduced`), Nilda Central's copy of the Commission's TEDB. Needs a Core that serves
  `/reference/eu-vat-rates`.
- **`API().Reference().Seller(ctx)`** — who sells on the site, from its imprint (`Seller`: name, legal form, register,
  VAT ID, contact, address) — the supplier an invoice names. Needs a Core that serves `/reference/seller`.

## v0.15.0 — 2026-10-13 (shipping carriers)

Additions only (`surface.txt` grows by 207 entries, `nildatest/surface.txt` by 15; nothing removed; no wire change). A
new contract file, `contracts/shipping.carrier/v1/contract.json`, which Core reads from the SDK it is built with: a
Core built on an older SDK refuses a manifest naming it. `docs/SHIPPING.md` is the whole of it.

### Added

- **The carrier contract**: `Carrier` (`DescribeCarrier`, `Rates`, `CreateLabel`, `VoidLabel`) and the optional
  `CarrierTracker` and `CarrierDocuments`; `CarrierMethods` answers them, checking every request before the carrier
  sees it and every answer before it leaves; a `Rates` past `CarrierRatesBudget` (4 s) answers "unavailable". Serve
  answers a plugin that implements `Carrier` even when it wrote no `ServiceMethods`.
- **The shapes** — `CarrierDescription`, `CarrierService`, `RatesRequest`, `RatesResult`, `CarrierRate`,
  `ShipAddress`, `Parcel`, `Customs`, `CustomsItem`, `LabelRequest`, `LabelResult`, `DocumentRef` (`DocumentData`,
  `Bytes`), `VoidRequest`, `VoidResult`, `TrackRequest`, `TrackResult`, `TrackEvent`, `DocumentsRequest`,
  `DocumentsResult` — each with `Validate`, and the closed sets of statuses and failure codes.
- **The shop's calls**: `Services.ShippingRates`, `CreateShippingLabel` (the request's key travels as the idempotency
  key), `VoidShippingLabel`, `TrackShipment`, `ShippingDocuments`.
- **`ContractToolName`** and **`ServiceContract.AssistantTools`** — the published name of the assistant's tool for a
  contract method, written once for Core and its guards.
- **`nildatest.NewStubCarrier`** — a carrier in memory; **`_examples/carrier`** — a whole carrier plugin to copy.

### Changed

- A contract type may not carry a `[]byte`: its schema would refuse the base64 JSON sends (a guard holds it).

## v0.14.0 — 2026-10-13 (one plugin asking another through Core)

Additions only (`surface.txt` grows by 35 entries, `nildatest/surface.txt` by 15; nothing removed; no wire change —
a relayed call is an ordinary hook named `svc:<contract>.<method>`, carrying the fields v0.13.0 added). Needs a Core
built on this release: an older Core refuses `service_provider` and `service_consumer` at install, and answers the
route 404. `docs/SERVICES.md` is the whole story; `docs/EVENTS.md` writes down what v0.13.0's stored events promise.

### Added

- **`API.Services().Call(ctx, contract, method, input, ServiceCallOptions)`** — a consumer asks every active provider
  of a contract (or one, `Provider`) through Core's service desk, and gets a `ServiceResult`: each provider's
  `ServiceAnswer`, and a `ServiceMiss` with the reason for each that did not answer — a deadline is a result, not an
  error. The request is checked against the contract before it leaves and each answer after. `IdempotencyKey` makes a
  repeated call one call.
- **`ServiceProvider`** (`ServiceMethods() []ServiceMethod`) and **`Serves`** for typed methods — `Serve` routes each
  call to the method, checking the request first and the answer after. **`DispatchServiceHook`**, **`ServiceHook`**,
  **`SplitServiceHook`** and **`ServiceHookPrefix`** for an author routing by hand.
- **`ParseContract`** reads and checks a contract file; **`RegisterContractForTest`** makes one known to the process
  for a test (Core never sees it; not covered by the v1 promise).
- **`nildatest.NewServices()`** — the desk in memory: `Provider`, `StubService`, `Core` for a consumer, `Ask` for a
  provider's test, `Calls`.

### Changed

- A contract method Core relays (one with no `hook`) must be `answered_by: provider` — the desk asks providers on a
  consumer's behalf; `ParseContract` refuses anything else. No released contract had one.

## v0.13.0 — 2026-10-13 (who asked; events kept until delivered; contracts as data)

Additions only (`surface.txt` grows by 35 entries; nothing removed). The contract grows by `HookRequest` fields 3–6
(`request_id`, `contract`, `idempotency_key`, `caller`) and `EventRequest` fields 3–7 (`id`, `source`, `time`,
`subject`, `dataschema`), so an older Core leaves them empty.

### Added

- **`CallOf(ctx) CallInfo`** inside a hook: the request that led to the call, and for a call relayed from another
  plugin the contract, the asking plugin and its idempotency key. **`EventOf(ctx) EventInfo`** inside `HandleEvent`:
  the event's CloudEvents 1.0 context — `ID` (kept by a redelivery), `Source` (set by Core), `Time`, `Subject`,
  `DataSchema`.
- **Service contracts as data**: `contracts/<name>/v<major>/contract.json`, read with **`Contracts`** and
  **`ContractNamed`**; each **`ContractMethod`** says who answers it, its budget, retry class, fallback, idempotency,
  the assistant's class and the JSON Schema (2020-12) of its request and answer, checked with **`ValidateInput`** /
  **`ValidateOutput`**. The first file, `payments/v1`, describes the payment hooks unchanged.

### Changed (Core, from the release built on it)

- An event a plugin subscribes to is stored before it is delivered and retried for about three days; `Emit` returns
  once Core has stored it.

## v0.12.0 — 2026-10-12 (receipts are not newsletters)

Additions only (`surface.txt` grows by 1 entry, `nildatest/surface.txt` by 2; nothing removed). The contract grows by
two fields of `SendEmailRequest` (`html` = 5, `transactional` = 6), so an older Core ignores them and sends as before.

### Added

- **`Core.SendTransactionalEmail(ctx, to, subject, text, html, lang)`** — a message the recipient needs because of
  something they did (an order, a payment, a download, a return): Core's urgent lane, no unsubscribe footer, and
  delivered to a recipient who unsubscribed from marketing too. Before it, every plugin mail was marketing mail, so a
  buyer who had once unsubscribed got no order confirmation and no download link. `html` is an optional HTML part,
  kept to an allow-list of tags (images and links included, nothing that runs). `docs/PLUGIN_SDK.md` "Sending mail".
- **`nildatest.Email.HTML`** and **`nildatest.Email.Transactional`**, so a test can see which kind a plugin sent.

## v0.11.0 — 2026-10-11 (a place for a plugin's own secrets; what the plan allows a plugin; abilities in plugin.json)

Additions only (`surface.txt` grows by 6 entries, `nildatest/surface.txt` by 8; nothing removed). Needs a Core built
on this release: an older Core refuses the new `secrets` capability at install, and answers the new routes 404.

### Added

- **The `secrets` capability and `API.Secrets()`** — `Set`, `Get`, `Delete`: a plugin keeps its own credentials with
  Core, encrypted, surviving a restart, readable by that plugin alone (an OAuth refresh token that rotates on every
  use; a signing secret shown once). A name is 1–64 lowercase letters, digits or underscores, a value 1–4096 bytes,
  at most 32 names per plugin; replacing one is always allowed. An uninstall removes them all. `docs/PLUGIN_SDK.md`
  "Keeping a secret".
- **`nildatest.NewSecrets()`**, a fake of Core's `/plugin-secrets` routes that answers as Core does.
- **`API.PlanLimit(ctx, name)`** and the manifest's **`limits`** (`name`, `label`, `unit`): a plugin of Nilda's own
  declares numbers a Nilda Cloud plan sets for it — a shop's products — and reads the site's back to enforce them.
  `limited` false is no limit, and a Core older than this release answers 404, read as no limit.
  `docs/PLUGIN_SDK.md` "What the site's plan allows you".

- **The manifest's `abilities`** (`name`, `label`, `description`, `class`) and **`nildatest.ManifestAbilities`**, which
  writes them from what `Init` returns (`NILDA_WRITE_MANIFEST=1`, **`nildatest.WriteManifestEnv`**) and fails while
  the two disagree. **A Core built on this release offers the assistant only an ability declared there exactly**, so a
  plugin with the `abilities` capability regenerates its `plugin.json` before it runs on that Core; the marketplace
  review reads and checks the list (no ranking, steering, upselling or links). And on that Core an ability of class
  `write` or above **asks the person first** — Run is called once, after the yes. `docs/PLUGIN_SDK.md` "Telling the AI
  agent what you can do".

### Unchanged — and why that is the design

- `Payments.SetSecret` / `GetSecret` keep their route and their capability (`payment_gateway`). Core now answers them
  from the same store, so a gateway built on v0.10.4 needs no change.

## v0.10.5 — 2026-10-10 (a test-mode hint for the payer)

Additions only (`surface.txt` grows by 3 entries; nothing removed). Cut from v0.10.4 on its own branch
(`release/v0.10.x`), so it carries nothing of what `main` has added since.

### Added — payments

- **`PaymentMethod.TestHint` / `PaymentOption.TestHint`** (`test_hint`): how a payer pays in test mode with the
  method — the processor's test card or test login — by language (`"en"` always; fa, ar, de, es, fr as the
  gateway writes them). Set it with `Test`; Core passes it to consumers unchanged, and a shop shows it beside the
  method while `Test` is true. **`TestHintFor(hint, lang)`** picks the language, falling back to English. A Core
  built before this release drops the field: the consumer then shows no hint, as before.

## v0.10.4 — 2026-10-10 (the payment contract's second step)

Additions only (`surface.txt` grows by 96 entries, `nildatest/surface.txt` by 6; nothing removed). Needs a Core built
on this release for the new routes and hooks; an older Core answers the new routes 404 and never sends the new
hooks. `docs/PAYMENTS.md` has the whole of it.

### Added — payments

- **What a method can do is a list**: `PaymentMethod.Supports` / `PaymentOption.Supports` (`SupportRefund`,
  `SupportPartialRefund`, `SupportDisputes`, `SupportSync`), read with `SupportsOf` (a method that lists nothing is
  read as its `Refunds` bool says) and `Supports`. Core copies it onto `PaymentSession.Supports` when a payment is
  made and decides every refund by it — a gateway that stopped offering a method no longer makes its old payments
  unrefundable.
- **The payer's addresses and what is fulfilled**: `PaymentSessionParams` / `PaymentSession` gain `Fulfilment`,
  `BillingAddress`, `ShippingAddress` (`PaymentAddress`).
- **Disputes**: `PaymentDispute`, `PaymentDisputeReport`, the dispute machine (`DisputeCanMove`, `DisputeFinal`),
  `Payments.ReportDispute` / `ListDisputes` / `GetDispute`, and the optional `PaymentDisputeConsumer` hearing
  `payment.dispute.updated` (`PaymentDisputeUpdate`).
- **Refunds**: `Payments.ReverseRefund` (a refund undone at the processor stays resolved and gains
  `PaymentRefund.ReversedAt`) and `Payments.ReportExternalRefund` (a refund made in the processor's dashboard,
  `PaymentRefund.External`).
- **The pull path**: the optional `PaymentSyncer` answering `payment.sync` (`PaymentSyncRequest`).
- **A gateway's own secrets**: `Payments.SetSecret` / `GetSecret`, kept by Core, encrypted.
- **`Core.SiteURL`**: the site's public address, from `Init` (`InitRequest.site_url`, field 13). Core restarts a
  plugin with a route when it changes.

### Changed — documented, not breaking

- **A gateway's error on `payment.refund` is an answer**: "I do not know whether the processor paid it — ask again".
  Core keeps the refund requested and no longer counts the error toward switching the plugin off.
- `nildatest.Payments` decides a refund by the session's `Supports`, as Core does: a gateway that cannot describe
  itself no longer blocks a refund; one that is not running is still a 503.

### Reserved

`credential`, `credential_types` (delegated payment tokens, UCP/ACP) and the `supports` tokens `capture`,
`partial_capture`, `void`. `TestReservedPaymentNamesAreUnused` fails if anything takes them before they are built.

## v0.10.3 — 2026-10-08

No change to the Go API (`surface.txt` is untouched) and none to the wire contract. The module path is now
`github.com/nilda-dev/plugin-sdk`: the GitLab group is retired, and `v0.10.3` is the first tag that declares it.
Every earlier tag declares a GitLab path, so a plugin or Core must pin `v0.10.3` or later once it imports the new path.

## v0.10.2 — 2026-10-04

One addition to the Go API: `CommerceEndpoints.Reviews` (`surface.txt`).

### Added — commerce

- **`CommerceEndpoints.Reviews`**: a GET answering one product's reviews and review form as a fragment. Core's
  new Product Reviews widget asks it with `?sku=<product id>` and draws it inside the site's page; empty, the
  widget draws nothing.

### Documented — Core's storefront shell

- **Forms in your commerce fragments** (`commerce.go`): Core's shell sends a POST form found in its mount
  itself and draws your answer back in place (or into the `data-pb-fragment` around the form); send the shopper
  to a processor's page with the `Nilda-Redirect` header on a 200, not a 3xx. Core's CSRF check now accepts the
  browser's same-origin stamp, so these forms — and a plain form posted to your route — are no longer refused.

## v0.10.1 — 2026-09-25

One addition to the Go API: `nildatest.Payments.Decide` (`nildatest/surface.txt`). `surface.txt` is as in
v0.10.0. What a plugin can notice:

### Changed — the SDK

- **An error your handler returns reaches Core as your ANSWER, whatever it wraps.** `Serve` sends it as gRPC
  `Unknown`, the one code Core reads as the plugin answering — a row action's or an ability's refusal, a payment
  consumer's "tell me again". grpc-go sends the code of any gRPC status an error wraps, so a refusal wrapping a
  Core call's error (kv's `ResourceExhausted`, say) arrived as that code and counted toward switching the plugin
  off.
- **A panic in your code now counts as a failure.** It reaches Core as `Internal`; it used to arrive as a plain
  error, which Core read as your answer — a row action that panicked on every press was shown to the owner as
  your words and never counted.
- **`API.UploadMedia` with an Idempotency-Key sends the same bytes on every run** — its multipart boundary is
  derived from the key and everything the body carries, the file included. A keyed upload re-run after a crash
  was refused by Core as "a different request". (Derived from the key alone, as first shipped here, a file
  could carry the boundary and add form fields of its own; a file that contains its boundary is refused.)
- **The plugin's key no longer rides an https request's own headers.** `NewTransport` / `HTTPClient` put it on
  the CONNECT (which the egress proxy reads) and, for plain http, on the request; on https the request headers
  travel inside TLS to the provider, which learned the key.

### Changed — `nildatest.Payments`, following Core

- **`CreateRefund` answers `requested`, and `Deliver` asks the gateway.** Core asks a gateway about a refund from
  its delivery job, never inside the consumer's call; a test that read the gateway's answer straight from
  `CreateRefund` calls `Deliver` first.
- A refund whose gateway cannot be asked answers **503**, and a 503 gives its Idempotency-Key back (the same
  key runs again); the method's currencies are not checked again for a refund.
- A keyed request sent again while the first is still running answers **409**.
- A mismatched resolve writes no failure message (Core keeps the processor's amount for the owner), and the
  same mismatch reported twice changes nothing; a pending report on a pending session changes nothing; a
  processor's reference past 255 bytes is refused on a pending report and a refund resolve.
- **`Decide`** — a person settling a pending payment, as the owner does on Settings → Payments: a held mismatch
  resolved at the processor's amount (one in another currency refused), a rejection keeping `amount_mismatch`
  as its reason with the note as its message. A consumer can test the order it books at an amount it did not ask.
- As Core, now: the same key with another body while the first runs is **409** (it was 422); a panic under a
  key records a **500** instead of leaving the key "still being processed" for good; an over-refund while the
  gateway cannot be asked is **503** (it was 422); a start the gateway could not answer carries no failure
  message; a consumer's refusal in the confirm step is not written onto a payment settled meanwhile, and its
  reason is cut to 500 characters; a report's body is checked before its session is looked up (a malformed one
  is 422, never 404); a currency is compared as Core normalises it (`" eur"` is EUR).
- **The kv budget**: a `Host` refuses a write past 10,000 keys or 16 MiB — counted as Core counts them, the
  key under Core's namespace prefix plus the value — with `ResourceExhausted` and Core's words, after sweeping
  expired keys. It said it did not model this, and a plugin that filled its namespace passed its tests.

### Documentation

- `docs/PAYMENTS.md` says what Core does now: refunds are asked from a job; a consumer's "tell me again" error
  is not counted against the plugin; money reported on a refused payment is recorded for the owner (still
  409); a person accepting a mismatch resolves at the processor's amount; no readable site address refuses a
  payment; the 503 and in-flight 409 refusals.
- A shop that must emit its catalogue event is a Handler served with `Serve` (it keeps the `*Core` from Init);
  `ServeCommerce` never hands its `Commerce` one. The guide's walkthrough and `commerce.go` show that shape.
- The API token's rate limit (`API_RATE_LIMIT_PER_TOKEN`, 1,000 an hour by default) and what the client does
  when it runs out.
- The guides now say what Core does where they said otherwise: which hooks need a subscription (every one —
  `Serve` lists a provider's for you, and a row action or a report page is listed by hand), what
  `nilda plugin build` does with `os`/`arch` and the signing key, where a plugin's log lines go and at which
  level, that emitted events arrive in no fixed order, how the payment confirm step's errors divide into
  "ask again" and "final", and the broker and TLS details a plugin in another language needs.
- `_examples/shop` reads `content.saved` in the shape Core sends (`content_id`, `type`) and listens for
  `ecommerce.order_paid`, an event the site's shop really emits, instead of `order.paid`, which nothing
  sends.
- `CHANGELOG.md` (this file).
- After an independent review of the above, the guides say, where they said otherwise or nothing:
  - which code Core reads as your answer (`UNKNOWN`; ANY_LANGUAGE), and that a panic counts;
  - that a gateway's budget is AT MOST 15 seconds — `payment.start` and `payment.describe` keep the asking
    request's deadline;
  - that a lost `payment.start` answer usually means no charge, and what to do with one that happened;
  - that a second `Resolve` with another amount is a 409, not a no-op;
  - that the assistant reads every non-secret setting — `secret` is the line the model does not cross;
  - that a free install's assistant runs only `read` abilities;
  - that a row action is not told who pressed it;
  - the `content.*`, `schedule:` and `ability:` payloads for a plugin in another language;
  - never to put the plugin key on an https request's own headers;
  - that `Health` is never called; that a 503 gives its Idempotency-Key back; that `-ldflags='-s -w'` keeps a
    binary's build information; that a field type's `base` is a content field type, not a widget one;
  - how to read the Core-reading tests' skips, and that they fail when a file they read has moved.
- `_examples/shop` has a `plugin.json` declaring the settings page it reads and the capabilities it uses, held
  by its tests.

### Changed — what Core does, and the guides say so

- The `kv` row: one plugin's 10,000 keys and 16 MiB now hold on every install. Core used to keep them on a
  Lite install only, and keeps them on Dragonfly too now — a plugin there past either answers
  `ResourceExhausted`, where it used to be let through. (On Dragonfly, writes racing each other at the very edge
  can pass it together — by what one plugin writes at that instant, never more.)
- A call past Core's rate limit (email, emit, kv) answers `ResourceExhausted` **with a `google.rpc.RetryInfo`**
  saying when there is room again; a write to a full kv namespace answers the same code with none — retrying
  does not help there. The two could not be told apart before.
- `route_prefix`: Core now refuses `/category`, `/tag`, `/search` and any language's code (`/fa`, `/en`,
  `/pt`) — Core serves pages under each, after a plugin's route has had its turn, so a plugin holding one
  answered every category page or every Persian one. A plugin already installed under one of them keeps it
  until its next update. The code is the whole prefix: `/my-account` is not Burmese (Core refused it as such at
  first, reading only up to the hyphen).
- Tables: the 16-index cap counts every index Core builds (unique columns and a list page's `order_by`
  included); a table may not be named like another's primary key (`orders_pkey`); a plain-number default must
  fit its column's range; and switching on a reinstall over the tables an earlier install left cannot move a
  primary key, as an update already could not.

- **The site's assistant manages plugins now — never removes one** (Core's D-87): it can turn a plugin on,
  update it to the version the install ships, and read and change its settings (`plugin_settings_set`, for a
  person who may configure your plugin, after they approved it). The settings go through the same save as
  your admin section — declared fields only, a required field never emptied, a secret written and never read
  back — and your plugin restarts with them, as after any save.
- **A row action's error reaches the owner in your words** — its first 300 characters, through your
  `translations` like a success `Message`. It used to arrive as "internal error". An error you give a person
  (a row action, a report, an ability) no longer counts toward `PLUGIN_MAX_FAILURES`; a timeout or a crash on
  those calls still does, and a row action whose process stopped mid-call is "may have run", like a timeout.
- **An Idempotency-Key replays only under the same scopes.** A repeat made after an update changed your
  plugin's scopes is a different request (422), never the first answer.
- **The egress proxy challenges a request that names no plugin** (`407` with a Basic challenge) instead of
  refusing it as undeclared, and keeps no connection to the provider open after a plain (http) request.
- A hook, schedule, ability or event subscription your capabilities do not admit is logged at start — a hook by
  its name; schedules, abilities and events by the capability they need (they were dropped in silence).
- `admin_pages` and `editor_commands`: help past 500 characters, a placeholder, a choice, a page icon, a
  command's group, icon or keyword past 120, and more than 16 keywords are refused at install.
- `nilda plugin check` refuses a field Nilda does not know, as the guide said it did — only `build` did.
- `backup.*` is Core's event namespace too: a plugin emitting under it is refused.
- `POST /api/rest/v1/media` takes the media upload limit, not the general body limit.
- The guides say an ability is not told which person ran it (Core records that as a known limit).

## v0.10.0 — 2026-09-24

### Added

- **The payment contract (Nilda D-84).** Two capabilities: `payment_gateway` for a plugin that talks to a
  processor, `payment_session` for one that takes money. `PaymentGateway`, `PaymentConsumer`,
  `ServePaymentGateway`, the wire types, one state machine (`PaymentCanMove`, `RefundCanMove`), ISO 4217
  minor units (`MinorUnits`, `ParseMinor`, `FormatMinor`), and `core.API().Payments()` for the calls into
  Core. `Serve` subscribes and answers both interfaces' hooks. `nildatest.Payments`, `StubGateway` and
  `Webhook` test either side with nothing running. `docs/PAYMENTS.md` is the contract; `_examples/gateway`
  is a whole gateway. Needs a Core built on this release — an older Core refuses a manifest declaring
  either capability.
- `ClassAnalyze`, the risk class Core had and this module did not.
- `FieldChoicesRequest.Locale` and `FieldValidateRequest.Locale`: the language to answer a field question in.
- `API.UploadMedia`: `POST /media` takes a multipart upload, which `api.Post` cannot send.
- `nildatest.Host.Advance` (expire KV entries without sleeping) and `Host.SetSessionsPerIdentity`.
- `nildatest/surface.txt`: the test kit's exported names are frozen by a ledger, like the SDK's.

### Changed — behaviour a plugin can notice

- **OIDC extra scopes add to the defaults.** `NewOIDCClient`'s extra scopes are now requested alongside
  `openid email profile` rather than instead of them.
- **Two abilities with one name fail `Init`.** Core offered the agent the first declaration while the SDK
  ran the last one's `Run`; a duplicate name is now an error at startup.
- **A sub-second KV TTL expires.** `KVSet` with a TTL under one second used to be truncated to zero —
  "never expire"; it is now rounded up to one second.
- **`nildatest` refuses more of what Core refuses**: an event name that is not the plugin's (Core's C11
  rule, with Core's codes), a KV value past Core's 64 KiB, `SendEmail` and `RevokeIdentity` with empty
  required fields, and `KVIncr` on text with Core's code. A plugin that relied on the fake being lax fails
  its own tests now — as it would on a real install.
- `ServeCommerce` serves the storefront's cart routes when the `Commerce` is an `http.Handler`.
- The slog handler behind `Log()` follows slog's grouping rules.

### Deprecated

- `nildatest.SessionsPerIdentity`, a package variable shared by every test in a binary. Use
  `Host.SetSessionsPerIdentity`.
