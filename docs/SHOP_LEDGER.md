# The shop's money movements — for a plugin that keeps books (`shop.ledger/v1`)

Status: EXPERIMENTAL (`WRITE_COMMANDS.md` §5). Go: `shopledger.go`; test kit: `nildatest.ShopLedger`. Its other half is
`shop.invoices/v1` (`SHOP_INVOICES.md`): the documents say what was sold and what VAT it carries, this contract says what the
money did.

## 1. A fact is a thing that happened

The shop's own ledger answers how an order's money stands, so it rewrites its rows. Books cannot be kept from that. A fact is
one movement on its own day, and what undoes it is another fact:

| `kind` | `direction` | when |
|---|---|---|
| `payment` | in | money for an order arrived, online or recorded by hand, or a gift card or store credit paid |
| `payment_returned` | out | a payment that had succeeded did not stand |
| `refund` | out | money went back to the buyer |
| `refund_returned` | in | the bank sent that refund back |
| `dispute_withdrawn` | out | a bank took disputed money, or a chargeback was recorded by hand |
| `dispute_returned` | in | it gave the money back |
| `voucher_issued` | out | the owner gave a gift card or store credit that no order sold |
| `voucher_adjusted` | in or out | what is owed on it changed in a way nothing else says: topped up, taken off, its order charged back or given back after part of it was spent (`refund_id`), switched on again |
| `voucher_expired` | in | its last day passed with money owed on it |

`amount_minor` is never negative; `direction` says which way: `in`, the shop has more or owes less; `out`, it has less or
owes more. The list of kinds is closed: `Validate` refuses one it does not know, because a plugin that books money must stop
there, not skip it.

A gift card SOLD on an order is on that order's invoice (`gift_card` lines) and its sale is no fact here. Spending one is the
`payment` of the order it paid, `gateway` `gift_card`, `gateway_reference` the card's id; a refund onto it the same.

**What books owe on cards.** The documents' `gift_card` lines, less what cards paid, plus what was refunded onto them, plus the
voucher facts, `out` added and `in` taken off. When a card lapses or its order ends that comes to nothing, however the order
ended: the shop compares it with what the card can still pay and tells the difference as one fact. On a card that is live and was
never settled a difference stays to be seen: it is a document's to put right. A sale the shop has issued no invoice for is in no
book yet.

**An amount a bank changes** is told as the old amount returned and the new one withdrawn. **One withdrawal shown as two
disputes** is told as a `dispute_returned` with `carried_by`, the other dispute's id: nothing came back, the other one stands.

**The day.** `moved_at` is when the shop LEARNED of it; a processor's own booking can be days apart. `day` is that moment's day
in the calendar the shop numbers its documents by, Central European time: use it as it is. A card's last day that passed, and a
difference that came to light with a late document, are of the day the shop FOUND them, so a day you read as complete gets no
fact afterwards. `moved_at_estimated` is a movement from before the shop kept such moments: the nearest it still knows.

## 2. What never changes, and what may

A fact told once keeps its `fact_id`, `sequence`, `kind`, days, amount, currency, direction, `gateway` and `instrument` for
good, and is never removed. After the shop's records period an order is anonymised, not deleted: its facts stay, naming an order that names
nobody. So a closed period's sums only change when a fact with an older day is told later, and that fact has a NEW sequence.

`invoice_number`, `credit_note_number`, `correction_number` and `no_credit_note` are looked up when you ask. Empty means not
issued yet: a refund is usually told before its credit note exists. Read the fact again when you book it.

**Unless the fact says `no_invoice`**: then no invoice, credit note or correction of the shop's will ever settle this
order's money, and those three numbers stay empty for good.

| `no_invoice` | what it means | how to book it |
|---|---|---|
| `marketplace_invoices` | a marketplace issues the sale's invoices | from the shop's entries (`shop.invoices/v1` `with_marketplace_entries`); `books_number` is the entry this money settles, "" until it is written |
| `marketplace_collected_tax` | the marketplace collected and owes the sale's tax | the fact's amount is already without that tax; the shop owes none: revenue without VAT, on an account the merchant's tax adviser confirms |

`marketplace_order_id` is the marketplace's own number of the order, so that the real invoice can be found. A code you do
not know may come later: book nothing on a guess.

## 3. Sequences

They are given after the movement is committed, by one writer, in rising order. A row somebody is changing at that moment is
left for the next run and then gets a HIGHER sequence than movements after it. So sequence is the order the shop told them in,
not the order they happened in; `moved_at` is that. What it promises: once you have read up to N, nothing at or below N will
ever appear. Numbers may have gaps.

Movements are numbered within about ten minutes; the past of a large shop takes hours the first time. There is no event.

## 4. The reads

- `facts.read` `{"after_sequence"}`: every fact after it. Keep the last `sequence` you handled.
- `facts.list` `{"from", "to"}`: the facts whose `day` is in the period, both days included, in rising sequence. Go on with
  `after_sequence` while `more` is true.
- `facts.totals` `{"from", "to"}`: the period counted and summed per currency, kind and gateway, worked out apart from the
  pages. `SumShopLedger` of what you read must be the same; if it is not, read again.

A page holds at most 100 facts.

**`complete`.** False means some movements have no sequence yet: a shop that has just been updated is numbering its past, a
bounded number at a time, or money moved minutes ago. Do not close a period on an answer that is not complete. It stays false while the shop holds a movement
it cannot tell at all, an old row with no currency say: the shop logs which, and the rest is told all the same.

On `facts.list` and `facts.totals` it is about the period asked for: a payment of this minute does not hold up last month. On
`facts.read` it is about every movement.

## 5. What a fact says of whom

It names orders, documents, cards and processors by id, never a buyer. `gateway_reference` is a processor's id, a card's or a
dispute's; what the owner typed when they recorded a payment by hand is not told, because it may name the payer. A voucher is
named by its id, never its code; `voucher_id` is the order line's when it sold several cards.

`fee_minor`, `payout_id` and `payout_at` are for processors that tell the shop what they kept and when they paid out. Absent
is NOT KNOWN, never none; none tells it today.
