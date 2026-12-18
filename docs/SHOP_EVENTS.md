# Shop events — the shop's orders, as they happen, with their money and the buyer's consent (door D1)

Status: EXPERIMENTAL (`"status": "experimental"`, `WRITE_COMMANDS.md` §5) from v0.61.0. The shop's door D1
(plan 2026-11-05 §1J). Go: `shopevents.go`; test kit: `nildatest.ShopEvents`.

## 1. What it is for

The shop's first events (`ecommerce.order_paid` and its siblings, `EVENTS.md`) carry an order's id: a plugin that delivers
something reads the order afterwards (`ORDERS.md`). A plugin that MEASURES — an ad network's conversions, an analytics feed,
a tax provider reversing its answer on a refund — needs the order as it was at that moment, each change once, in order,
and the consent the visitor gave. That is `shop.events/v1`.

## 2. The five events

| name (`nilda.Event…`) | emitted once | carries beside the common fields |
|---|---|---|
| `ecommerce.order.placed` (`EventShopOrderPlaced`) | when the order is committed | — |
| `ecommerce.order.paid` (`EventShopOrderPaid`) | when the money is in | — |
| `ecommerce.order.cancelled` (`EventShopOrderCancelled`) | when the order is called off | — |
| `ecommerce.order.refunded` (`EventShopOrderRefunded`) | per refund | `refund_minor`: what this refund returned; the lines' `quantity_refunded` so far |
| `ecommerce.order.fulfilled` (`EventShopOrderFulfilled`) | per shipment | `fulfillment_id`; the lines' `quantity_fulfilled` so far |

Every event's data is a `ShopOrderEvent`: `event_id` (the shop's — the same on every redelivery and every re-emission;
Core's CloudEvent id is per emission), `sequence` (rises with every event the shop records; it may skip a number, never
go back), `order_id`, `ref`, `occurred_at`, `currency`, `net_minor` (the goods after discounts, tax and delivery
excluded: the sum of the lines'), `shipping_minor`, `tax_minor`, `total_minor`, `refunded_minor`, `lines` (SKU,
quantities so far, `net_minor` and `tax_minor` each, and `offered_by` for a line a checkout offer added — the shop's own
tip is `nilda.ShopTipOfferedBy`, money the buyer chose to add, never goods) and `consent`. `refunded_minor` is every refund that
succeeded so far, an edit's included, never a chargeback (a dispute is not a refund, and no event of this contract carries
one). `total_minor` is `refunded_minor` plus what the order is WORTH now, so `total_minor − refunded_minor` is that worth
and refund ≤ refunded ≤ total always holds. The worth, never below 0: with nothing taken yet (unpaid, only held, cash on
delivery or a transfer awaited) what the order owes less what was refunded; otherwise what it owes, at most the money taken
less what was refunded — and while the order goes on, what it still owes (an instalment, an edit's difference, a
pre-order's balance) counts as money taken, so a refund of what was paid so far is no full refund. Money given back beyond the order (a duplicate payment, an
edit's difference paid twice) does not lower it; an edit that lowered a paid order is worth its new total whether its
refund is done or still on its way; a lost chargeback changes nothing. The worth reaches 0 only when the order owes
nothing, or it was called off or paid in full and everything taken was given back. Both figures are read together when the
event is recorded; the lines are the order's now.

No event carries the buyer's email, name or address, and no contract hands them to a plugin that only listens: `shop.orders/v1`'s `order.get` gives the buyer's email only to
a plugin that itself delivers a line of that order (something not posted: a key, a link), and never a name or a postal
address. An ad or analytics plugin that delivers nothing gets no address, whatever the consent says — only, for an order
whose consent says `ad_user_data` granted, the address HASHED by the shop through `ad_identifiers.get` (§6).

Decode with `nilda.DecodeShopOrderEvent(eventType, data)`: it refuses a payload that is not a whole event of this contract,
or one delivered under another name than its own. Subscribe with the `events` capability and the five names.

## 3. The consent snapshot

`consent` is copied onto the order WHEN IT IS PLACED and never rewritten: an event about a refund a month later says what
the visitor allowed when they bought. Its four signals are Google Consent Mode v2's — `ad_storage`, `ad_user_data`,
`ad_personalization`, `analytics_storage` — each `granted`, `denied` or `unknown`, with `source` and `recorded_at`.

- `unknown` is not a yes. `AdUserDataGranted()` is the one question to ask before a person's (hashed) data leaves for an
  ad network; `AdStorageGranted()` before advertising measurement.
- `source: core`: Core told the shop the visitor's recorded consent with the request that placed the order —
  `nilda.VisitorConsent(r)`, read from `X-Nilda-Visitor-Consent`, which Core's proxy sets on a request that changes
  something (not GET, HEAD or OPTIONS) and strips from any client. Every signal is `granted` or `denied`, mapped from
  Core's categories as the public page maps them for Google's tags; a visitor who never decided is `denied`.
- `source: first_touch`: Core did not tell (an older Core, a consent it could not read), and the basket carried the
  visit's first touch, which Core's page sends only after the visitor allowed analytics: `analytics_storage` is
  `granted`, the ad signals `unknown`.
- `source: not_told` (`NotToldConsent`): every signal `unknown` — an order placed before the snapshot existed, or by a
  door with no visitor's browser behind it (a visitor's agent).

## 4. Catching up: `events.read`

`ServiceCallOptions`-free read, answered by the one shop: `{"after_sequence": n, "limit": ≤100}` → `{"events": [...],
"more": bool}`, oldest first. A subscriber keeps the last sequence it handled; after a restart, a dead letter or on first
install it reads from there until `more` is false. `Services.ShopEvents` asks; `ShopEventsMethods` answers (Serve finds a
`ShopEventsProvider` by itself).

## 5. What a subscriber does

- Drop repeats by `event_id`, not by Core's CloudEvent id.
- Order by `sequence`; an event older than one handled for the same order is history, not news.
- Never treat `unknown` consent as granted. Never read the buyer's address book for an event the consent does not allow.

## 6. The buyer's hashed email for an ad network: `ad_identifiers.get`

An ad network matches a conversion to a person by their hashed email (Google Ads' enhanced conversions, Meta's
Conversions API). The shop never hands an ad plugin the address; it hashes it itself and answers the hash for ONE order,
and only when that order's consent snapshot says `ad_user_data` granted:

- request `{"order_id": "…", "scheme": "sha256" | "google"}` (`AdIdentifiersRequest`) → `{"found": bool, "allowed": bool,
  "hashed_email": "…"}` (`AdIdentifiersAnswer`). `allowed` false — denied, unknown, no email — carries nothing else.
- `sha256` (`AdEmailSHA256`): trimmed, lower case, SHA-256, lower-case hex. `google` (`AdEmailGoogle`): the same after
  Google's own step, a gmail.com or googlemail.com name without its dots and +tag. `HashEmailForAds` is the one rule.
- The shop implements `AdIdentifiersProvider` (`AdIdentifiersMethods`; Serve finds it); a plugin asks with
  `Services.AdIdentifiers`. `Validate` refuses an answer that carries a hash without consent, or anything but a hash.
- Ask it when you are about to send, never ahead: the consent rule is the shop's, and a plugin keeps neither the hash
  nor anything it was derived from.


## 7. The browser an order was placed from, beside the hash (from v0.90.0)

A network's server-side API matches a WEBSITE conversion by the browser it came from as well as by the hashed email:
Meta's Conversions API requires `client_user_agent` and `event_source_url` for a website event (and asks for the client
IP), TikTok's Events API requires `page.url` for a web event; both take their own first-party cookies. So an ALLOWED
`ad_identifiers.get` answer also carries, never hashed (the networks ask for them as they are), each empty when the shop
did not capture it:

| field | what | captured only when |
|---|---|---|
| `client_user_agent` | the browser's User-Agent | `ad_user_data` granted |
| `client_ip_address` | the visitor's address as CORE settled it (never a client's own `X-Forwarded-For`) | `ad_user_data` granted |
| `event_source_url` | the absolute address of the page the order was placed on, without query or fragment | `ad_user_data` granted |
| `fbp`, `fbc` | Meta's `_fbp` and `_fbc` cookies | `ad_user_data` AND `ad_storage` granted |
| `ttp`, `ttclid` | TikTok's `_ttp` cookie and click id | `ad_user_data` AND `ad_storage` granted |
| `epik` | Pinterest's `_epik` click id | `ad_user_data` AND `ad_storage` granted |

- The shop CAPTURES them in checkout's own transaction from the request that placed the order, and only with the consent
  Core told (`source: core`): with `ad_user_data` denied or unknown nothing is stored at all. Reading a network's cookie
  is reading a stored identifier (ePrivacy Art. 5(3)), so those need `ad_storage` as well.
- It keeps them at most `AdBrowserKept` (seven days: Meta refuses a website event older than that), deletes them with the
  order's personal data on a privacy erasure, and declares them in its processing.
- `ValidateAdBrowser` holds their shapes; `AdIdentifiersAnswer.Validate` refuses any of them on an answer that is not
  allowed.
- The hash is answered 48 hours after the order; the browser fields as long as the shop keeps them (seven days). Past the
  hash's window an allowed answer says `hash_expired: true` and carries the browser fields alone, so a late send is never
  read as the visitor saying no; `allowed` false is only ever the consent (or an order with no address left).
- Ask when you send, as for the hash; keep none of them after the network took the event.
