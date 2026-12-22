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
| `voucher_adjusted` | in or out | its balance changed by something other than a purchase: topped up, taken off, closed because the order that bought it was given back (`refund_id`), opened again |
| `voucher_expired` | in | it ran out with money on it |

`amount_minor` is never negative; `direction` says which way: `in`, the shop has more or owes less; `out`, it has less or
owes more. The list of kinds is closed: `Validate` refuses one it does not know, because a plugin that books money must stop
there, not skip it.

A gift card SOLD on an order is on that order's invoice (`gift_card` lines) and is no fact here. Spending one is the `payment`
of the order it paid, `gateway` `gift_card`.

**An amount a bank changes** is told as the old amount returned and the new one withdrawn. **One withdrawal shown as two
disputes** is told as a `dispute_returned` with `carried_by`, the other dispute's id: nothing came back, the other one stands.

**The day.** `moved_at` is when the shop LEARNED of it; a processor's own booking can be days apart. `day` is that moment's day
in the calendar the shop numbers its documents by, Central European time: use it as it is. `moved_at_estimated` is a movement
from before the shop kept such moments: the nearest it still knows.

## 2. What never changes, and what may

A fact told once keeps its `fact_id`, `sequence`, `kind`, days, amount, currency and direction for good, and is never
removed. After the shop's records period an order is anonymised, not deleted: its facts stay, naming an order that names
nobody. So a closed period's sums only change when a fact with an older day is told later, and that fact has a NEW sequence.

`invoice_number`, `credit_note_number`, `correction_number` and `no_credit_note` are looked up when you ask. Empty means not
issued yet: a refund is usually told before its credit note exists. Read the fact again when you book it.

## 3. Sequences

They are given after the movement is committed, by one writer, in rising order. A row somebody is changing at that moment is
left for the next run and then gets a HIGHER sequence than movements after it. So sequence is the order the shop told them in,
not the order they happened in; `moved_at` is that. What it promises: once you have read up to N, nothing at or below N will
ever appear. Numbers may have gaps.

Movements are numbered within about ten minutes. There is no event.

## 4. The reads

- `facts.read` `{"after_sequence"}`: every fact after it. Keep the last `sequence` you handled.
- `facts.list` `{"from", "to"}`: the facts whose `day` is in the period, both days included, in rising sequence. Go on with
  `after_sequence` while `more` is true.
- `facts.totals` `{"from", "to"}`: the period counted and summed per currency, kind and gateway, worked out apart from the
  pages. `SumShopLedger` of what you read must be the same; if it is not, read again.

A page holds at most 100 facts.

**`complete`.** False means some movements have no sequence yet: a shop that has just been updated is numbering its past, a
bounded number at a time, or money moved minutes ago. Do not close a period on an answer that is not complete.

## 5. What a fact says of whom

It names orders, documents, cards and processors by id, never a buyer. `gateway_reference` may be what the owner typed when
they recorded a payment by hand, so treat it as text a person wrote. A voucher is named by its id, never its code.

`fee_minor`, `payout_id` and `payout_at` are for processors that tell the shop what they kept and when they paid out. Absent
is NOT KNOWN, never none; none tells it today.
