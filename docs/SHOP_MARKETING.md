# The shop's marketing consent — for a plugin that sends or syncs marketing mail (`shop.marketing/v1`)

Status: EXPERIMENTAL (`"status": "experimental"`, `WRITE_COMMANDS.md` §5) from v0.90.0. Go: `shopmarketing.go` and, for
Core's suppression list, `marketingsuppressions.go`; test kit: `nildatest.ShopMarketing` and `nildatest.Suppressions`.

## 1. What it is for

The shop keeps each buyer's marketing consent with its proof (GDPR Art. 7(1)): when it was given, the sentence the person
saw and its version, where (the box at checkout, the person's own account page, or the owner writing down the person's
word), and — while double opt-in is on — the moment the person pressed the confirming link. Its own mails (a basket
reminder, a review request, the news) go only to a consent that counts.

A plugin that syncs a list to a mail provider (Brevo, Mailchimp) or sends campaigns itself needs exactly the people who
agreed, and must hear every withdrawal — and a withdrawal the person makes at the provider must reach the shop. This
contract is that door. Its rules are the shop's to apply, not a plugin's to promise.

## 2. The rules

1. **Only a person with a recorded consent is handed to a plugin as subscribed.** A tick waiting for its confirming click
   is `pending` — the shop never hands its address to a plugin (the click is what proves the address is the person's),
   and a plugin never mails or syncs it as subscribed. A withdrawal is handed only to a plugin that was handed the
   address before (it must stop mailing it; a plugin that never had it learns nothing). Every contact carries
   `consented_at` (and `confirmed_at` after a double opt-in click) and the `source` of its last change. The cursor moves
   past what is not handed over, so one contact never stops the list.
   The shop answers the door only while the owner has granted it Core's suppression list (`marketing_suppressions`):
   without it an unsubscribe by the site's link could not reach the consent, so the shop hands nobody over and answers
   an error saying why.
2. **An unsubscribe ANYWHERE withdraws marketing consent EVERYWHERE** (the site owner's decision of 2026-12-17):
   - the site's own unsubscribe link (Core's suppression list, §5) withdraws the shop's consent — the shop reads the list
     itself, so a site without any marketing plugin is consistent;
   - a withdrawal on the shop's own doors (My Account, the owner's `set_marketing_consent`) puts the address on Core's
     suppression list;
   - a provider's unsubscribe or spam complaint written back by a plugin with `consent.withdraw` does both.
3. **The later act wins; a tie goes to the withdrawal.** Moments are compared to the microsecond, and a reported `at`
   ahead of the shop's clock counts as now. A withdrawal reported with an `at` older than a consent the person
   gave afterwards changes nothing (`changed: false`, `state: subscribed`); one at the very same moment withdraws. A
   person who consents again by their own act after an unsubscribe on Core's list has that unsubscribe lifted
   (`Core.LiftMarketingSuppression`, §5) — never a bounce or a complaint, and never for a consent somebody else wrote
   down for them.
4. **No plugin can give a consent.** There is no subscribe method, and `consent.withdraw` is a FINAL write
   (`ContractWrite.Final`, `WRITE_COMMANDS.md` §2 rule 4): it has no undo. Only the person consents again: after a
   person's own withdrawal the owner's note of a yes is a request the person's own click must confirm.
5. **The shop notes every plugin it handed an address to** — by `contacts.list`, `contact.resolve` or `order.contact` —
   and names them in the person's access request (GDPR Art. 15(1)(c): the recipients).
6. **A privacy erasure reaches every plugin that received the address.** Core's privacy erasure (`privacy.erase`,
   `PLUGIN_SDK.md` "Answering privacy requests") is sent to every plugin granted `personal_data`. A plugin that receives
   addresses here MUST declare `personal_data` and erase them — in its own tables and at its provider — when asked. The
   shop does not erase a person on its own outside Core's request; its records retention deletes records past their
   period (old baskets, a withdrawn consent's proof), which is not a person's erasure.
7. **A hard bounce is deliverability, not a withdrawal.** The shop does not withdraw a consent for it; a plugin stops
   mailing the address (it is on Core's list).

## 3. The four methods

| method | request → answer | |
|---|---|---|
| `contacts.list` | `MarketingContactsRequest{after, limit ≤ 500}` → `MarketingContactsAnswer{contacts, next, more}` | the consents in the order they last changed, withdrawals too; keep `next` and ask again while `more` |
| `contact.resolve` | `MarketingResolveRequest{contact}` → `MarketingResolveAnswer{found, email, state, changed_at, sequence, locale}` | the address behind the opaque `contact` a consent event names; `found` false for an unknown or erased one |
| `consent.withdraw` | `MarketingWithdrawRequest{email, reason, provider, at?}` → `MarketingWithdrawAnswer{record_id, already, changed, state, refused?}` | reasons `provider_unsubscribe`, `provider_complaint`, `site_unsubscribe`; one per idempotency key; `unknown_contact` for an address the shop holds no consent record for |
| `order.contact` | `MarketingOrderContactRequest{order_id}` → `MarketingOrderContactAnswer{email, locale}` or `refused` | answered only while the buyer's consent is `subscribed`; else `no_marketing_consent`; an unknown order `not_found` |

A `MarketingContact` is `email`, `state` (`subscribed`, `pending`, `unsubscribed`), `changed_at`, `sequence` (the shop's
counter of consent changes: it rises with every change, may skip, never goes back), `consented_at`, `confirmed_at`,
`withdrawn_at`, `source` (`checkout`, `account`, `owner`, `site_unsubscribe`, `site_complaint`, `plugin:<key>` for a
plugin's withdrawal, or `lapsed` for a consent that ended without anybody's act), `text_version`, `locale` and
`customer_user_id`. No name and no postal address: a provider needs the address.

All four are kept from the assistant (`agent: none`): the owner reads and changes consent through the shop's own
abilities (`list_customers`, `set_marketing_consent`).

## 4. The consent event

The shop emits `ecommerce.marketing_consent_changed` (`EventMarketingConsentChanged`) for every change, whoever made it:
`MarketingConsentChanged{contact, state, source, sequence}`, decoded with `DecodeMarketingConsentChanged`. It NEVER
carries the address — `contact` is an opaque name the shop keys with its own secret, the same for one address every time —
because the event reaches every subscriber and every automation. A plugin of this contract resolves it with
`contact.resolve`; the larger `sequence` of two events about one contact is the newer. A shop older than v0.90.0's door
sends `sequence` 0.

## 5. Core's suppression list (`marketing_suppressions`)

Core keeps one suppression list for the site (an unsubscribe link, a hard bounce, a spam complaint, a privacy erasure).
With the `marketing_suppressions` capability, which the owner grants:

- `Core.MarketingSuppressions(ctx, after, limit ≤ 500)` → `MarketingSuppressionsPage{suppressions, next, more}`, oldest
  change first. Each `MarketingSuppression` is `email`, `reason` (`unsubscribe`, `hard_bounce`, `complaint`), `source`
  (`link`, `provider`, `withdrawn` — a withdrawal Core says no more about, a privacy erasure among them —, `plugin:<your
  key>` for your own, `plugin` for another plugin's), `at` (Core's own moment of the change), its `cursor`, and
  `lifted` when the change lifted the address's unsubscribe. `more: false` says nothing further is SETTLED yet, not that
  the list ends: a change still committing is never handed out before one that committed earlier, so a page may stop
  short of it. Keep `next` and read again later (a schedule does). A server that can only read (a standby) refuses the
  read with HTTP 503 rather than answer wrongly: nothing was read, read again later.
- `Core.SuppressMarketing(ctx, email, reason, at)` adds a withdrawal the plugin recorded. A plugin's report only ever
  stops MARKETING mail: a `complaint` from a plugin is kept as an `unsubscribe` (the answer's `reason` says what is
  kept), so no plugin can stop an address's password resets or receipts. Every withdrawal is a change of its own: it
  takes a new place in the list, moves the moment a later lift is compared with, and un-lifts a lift. A bounce or a
  complaint already there stays (`suppressed: false`).
- `Core.LiftMarketingSuppression(ctx, email, consentedAt)` lifts an `unsubscribe` whose LATEST withdrawal is strictly
  older than the person's new consent — never a bounce or a complaint, never for a consent later than
  Core's clock; a second lift of a lifted address answers `lifted: true` again and changes nothing. The entry stays on
  the list, marked `lifted`, as a change every reader sees. The list keeps each address's LATEST state, so a plugin
  that had not read the withdrawal yet reads only the lift — which tells it nothing to withdraw: it keeps to its own
  consent. A lift lets the site's marketing lane mail the address again; a
  plugin keeps mailing it only if its OWN consent says so. Core keeps who lifted it in its audit log, in the lift's own
  transaction, and a plugin lifts at most `MaxLiftsPerDay` (100) addresses in any 24 hours (429,
  `SuppressionLiftLimitCode` `lift_limit`: nothing was lifted, lift again later). An administrator still cannot lift a
  person's own unsubscribe, and unblocking a bounce or a complaint laid over a person's unsubscribe brings the
  unsubscribe back rather than deleting it.
- Core emits `email.suppressed` (`EventEmailSuppressed`) for every change: a `CoreEventData` whose `entity_id` is the
  change's cursor, with `reason`, `source` and `lifted` — never the address. The event's `source` is the same for every
  plugin: `plugin` for any plugin's change, your own included (only the list names your own key). Read the list after
  your cursor to learn which.

## 6. What a marketing plugin does

- Read `contacts.list` from your cursor on install, on a schedule and on each consent event; sync `subscribed` to the
  provider, remove `unsubscribed`, ignore `pending`.
- Read Core's list from your cursor; stop the provider mailing every address on it that is not `lifted`. For an
  `unsubscribe` or a `complaint` that is not `lifted` and whose `source` is `link`, `provider` or `withdrawn`, you may
  call `consent.withdraw` with `site_unsubscribe` and the entry's `at` (the shop reads the list itself and answers
  `changed: false` when it was first). Never relay an entry whose `source` is `plugin` (another plugin's report, the
  shop's own among them) or `plugin:<your key>` (your own `SuppressMarketing` read back): the shop reads Core's list
  itself and decides those entries there, and a relay would turn the shop's record of an owner's withdrawal into a
  withdrawal by the person. An entry's `at` is Core's own moment of the change (when Core wrote it), never the `at` a
  plugin sent.
- Report every unsubscribe and complaint the provider tells you with `consent.withdraw` and a key derived from the
  provider's own event. Put the address on Core's list with `SuppressMarketing` only when the answer leaves it
  withdrawn (`changed: true`, or `state: unsubscribed`) or the answer is `unknown_contact`. Never `SuppressMarketing`
  when the answer is `changed: false` with `state: subscribed`: the person consented again after the provider's event,
  and Core would write the stale report at its own later moment, which the shop and every plugin read as the latest
  act — the shop reads every entry on the list as a withdrawal, a late one included, on the side where no marketing
  mail is sent. Do not `SuppressMarketing` an address the shop handed you as `unsubscribed`: the shop tells Core's list
  itself.
- Declare `personal_data` and erase what you hold, there and at the provider, when Core asks (`privacy.erase`).
- Never treat `pending` as subscribed; never keep an address the shop did not hand you as subscribed.
