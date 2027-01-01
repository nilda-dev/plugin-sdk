# The shop's issued documents — for a plugin that sends or books them (`shop.invoices/v1`)

Status: EXPERIMENTAL (`WRITE_COMMANDS.md` §5). The second half of the shop's door D1. Go: `shopinvoices.go`; test kit:
`nildatest.ShopInvoices`.

## 1. What it is for

A shop issues an invoice, credits it and corrects it, each once, each never changed. A plugin that sends electronic
invoices (EN 16931) and one that books them (DATEV, BMD, Xero) need the same thing: the document's figures as data, with
the VAT category of each line decided once, by the shop. A plugin RENDERS or BOOKS these figures. It never works one out
again.

## 2. The three documents, and how their amounts add up

| `kind` | what it is | its amounts |
|---|---|---|
| `invoice` | the order's one invoice | positive |
| `credit_note` | money given back; `amends` names the invoice, `refund_id` the refund | NEGATIVE |
| `correction` | the invoice after the order was edited; `amends` names the invoice, `basis_number` an earlier correction it starts from | the DIFFERENCE, up or down; `corrected` is the invoice as it now stands, each line also says `was_` and `now_` |

The sum of an order's documents is what the order was charged in the end.

### A deposit's documents (v0.98.0, only `with_deposits`)

In the EU the VAT on a payment on account is owed when the money comes, on what came (Directive 2006/112/EC Art. 65), and some of these
payments need an invoice of their own (Art. 220(1)(4)). A shop that sells on deposit issues it then:

| `kind` | what it is | its amounts |
|---|---|---|
| `deposit` | an invoice for a payment on account, before the goods; `supply_date` is the day the money came (Art. 226(7)) | positive, paid |
| `deposit_credit` | what went back of it before the order's invoice; `amends` names the deposit invoice, `refund_id` the refund (none for a payment that never arrived) | NEGATIVE |

`payment_id` on both is the payment (`payments[].id`) the deposit's invoice is for.

The order's `invoice` states the WHOLE sale, and `deposits` the deposit invoices it takes off, each with its VAT per rate, its credit notes off
already. So:

- **what the order was charged** is the sum of the three kinds above, as before. A deposit's two are not part of it;
- **when its VAT is owed**: add `TaxDue()` up over every document, the deposit's included: `tax_totals`, less those of `deposits`. Each part of a
  sale is there once, in the period of its document. `TaxDue()` may be below zero: where goods were called off and their deposit was not given back
  yet, the invoice takes off more than it charges.

**A plugin that sends electronic invoices must ask, or it sends a wrong document.** Without `with_deposits` the order's electronic invoice states the
whole VAT and takes nothing off, while the deposit's invoice, which the buyer has, states a part of the same VAT. It sends both: the deposit's
document as it is, and the order's invoice with the deposits taken off, in the way its format has for it.

**Nothing of this is told to a reader that did not ask.** `invoice.get`, `invoices.list`, `invoices.totals` and `issued.read` each take
`with_deposits`. Without it no such document is answered (`invoice.get` finds none) and an invoice carries no `deposits`: a plugin written before
v0.98.0 refuses a page with a kind it does not know. It books what was charged rightly, and the VAT of a deposit when the goods go: too late, where
deposits are taxed when they are paid. A plugin that starts to ask has read past the ones issued before, and reads them once more.

A shop before v0.98.0 ignores `with_deposits` and answers as if nobody asked. But it REFUSES `kinds` that names `deposit` or `deposit_credit`, as any
kind it does not know: leave `kinds` empty and keep the ones you want, to ask any shop.

A line's `net_minor`, `tax_minor` and `gross_minor` are exact. `unit_net_minor` is rounded: never multiply it to get the
net. Discounts are already inside each line. A credit note's line has `quantity` 0 when it credits money and no whole unit.

## 3. What each line is

`kind`: `goods`, `shipping`, `fee`, `gift_card` (a voucher sold: money owed until it is spent, never turnover), `tip`.
`service` tells a download from posted goods; delivery and fees follow what the order held.

`tax_category` is EN 16931's code (UNTDID 5305); `tax_reason` says why, and is what a bookkeeper's tax key is chosen by:

| `tax_reason` | category | when |
|---|---|---|
| `charged` | S | the shop's own member state's VAT |
| `charged_destination` | S | the buyer's member state's VAT (`taxed_in`), the One-Stop Shop's |
| `zero_rate` | Z | nothing is charged and no other reason applies |
| `buyer_exempt` | E | the owner made this buyer exempt (`buyer.tax_exempt_reason`) |
| `seller_exempt` | E | the seller has no VAT number and says why in `exemption_note` |
| `intra_community` | K | goods to a business in another member state |
| `reverse_charge` | AE | a service to a business in another member state |
| `export` | G | goods that left the EU |
| `service_outside_eu` | O | a service to a customer outside the EU |
| `multi_purpose_card` | O | a gift card sold (Directive (EU) 2016/1065) |

`reverse_charge` and `intra_community` are never domestic: the shop gives neither to a buyer whose VAT number is of the
seller's own country. One document may hold both, a download beside posted goods, so choose the account by line or by
`tax_totals` row, never by `reverse_charged`.

`tax_totals` is the lines summed per category, reason and rate (`SumInvoiceTax`).

`issue_date` is a day in the one calendar the shop numbers its documents by, Central European time, whatever the site's own
time zone: the year in the number, the day on the PDF and this field always agree. Use it as it is; never work it out from
`issued_at`.

`prepaid_minor` is what of a document's total was settled when it was issued, in the total's own sign: on an invoice the money that
was in, and what a gift card or store credit was held for; on a credit note what had been given back already. What the document
asks for is its total less that; `paid_at_issue` says it asks for nothing. A part of the total the shop waived is not left to pay, so
it stands in the sum too: book `payments` as money received, never `prepaid_minor`. It is kept with the document and never changes. A
correction states a difference and settles nothing itself.

A document from before the shop kept that sum is answered from what its ledger still shows of that moment, so an old order whose gift
card was released since may say 0 on its invoice and its credit note though something was settled then.

Money that is only authorised is not settled and never counts. An order whose payment is held has no invoice until the money
is captured, so no invoice asks for money a hold already covers. Where part of a hold is captured, the invoice has a sum open that
nobody is to pay.

**`asked_minor` is what the shop asks the buyer for on this document now**, when you read it: on an invoice at most the total less
`prepaid_minor`, on a correction at most what it adds, 0 on one that takes off and on a credit note. It is 0 once it was paid, while the
payment service holds the money (the shop takes it itself), while a payment waits for the owner to say whether it was real, once the order is over, for goods that came back unpaid, and once all its
money went back with nothing at the buyer's. An invoice and its corrections TOGETHER ask for what the buyer owes on the order: the
invoice first, up to what is left of it, then its corrections in the order they were issued. Never ask a buyer for more, and book no
claim from a sum that is open but not asked for.

They ask for LESS than the buyer owes in one case: the owner says that a payment an invoice counted never arrived. What the invoice
stated does not change (`prepaid_minor`, `paid_at_issue`), so it cannot ask for that money again, though the shop does; an invoice
issued as paid then asks for 0. `payments` no longer names that payment. An accounting plugin sees the claim there, not in `asked_minor`.

`due_date` and `pay_to` are what the document said when it was issued: they do not change, and do not say
that anything is still owed.

`payments` is the ORDER's money as the ledger has it when you ask, not part of the document: an order paid with a gift card
and a card has two rows, and a later refund appears there too.

## 4. The events

`ecommerce.invoice.issued`, `ecommerce.credit_note.issued` and `ecommerce.invoice.corrected`, each once, after the document
is committed. The data is a `ShopInvoiceEvent`; decode it with `DecodeShopInvoiceEvent`. It carries no name, address, VAT
number or routing: `buyer_business` lets you skip a consumer's document without reading it. Drop a repeat by `event_id`.

A deposit's are `ecommerce.deposit_invoice.issued` and `ecommerce.deposit_credit.issued` (`ShopDepositEventTypes`), for a plugin that asks
`with_deposits`.

They are NOT part of `shop.events/v1`'s `events.read`: a plugin built on an earlier SDK refuses a page holding an event it
does not know. Their catch-up is `issued.read`.

## 5. The reads

Each takes `with_deposits` (section 2).

- `invoice.get` `{"invoice_id"}` or `{"number"}`. `with_contact: true` adds the buyer's email, which no document prints: ask
  only when you must reach them.
- `invoices.list` `{"issued_from", "issued_to"}`, days in the shop's own calendar, both included; `kinds`, `only_business`,
  `limit` at most 50. Go on with `after` = `next` until `next` is empty: A PAGE MAY BE SHORTER THAN ITS LIMIT. A range that
  ends today can still grow.
- `invoices.totals` `{"issued_from", "issued_to"}`: how many documents the days hold and what they add up to (net, VAT, total), one
  row per kind and currency. The shop adds them up apart from the reads: compare `SumShopInvoices` of what you exported with it,
  and an export that is short shows. It names nobody.
- `issued.read` `{"after_sequence"}`: every document after it, in the order they were committed, the ones issued before your
  plugin was installed too. Keep the last `sequence` you handled. `with_contact: true` adds each buyer's email, as
  `invoice.get` does: how a privacy request finds one person among the documents you hold, in one pass instead of a call per
  document. `""` for an order that was anonymised or a document that forgot its buyer.

The answers are personal data. A plugin that keeps any of it declares it in `processing`, and keeps it no longer than
`keep_until`. After the shop's records period the buyer is only a country.

## 6. Where the electronic copy stands: `einvoice_status.set`

A write command (`WRITE_COMMANDS.md`), append-only and final: the status of a legal document is evidence. It never changes
the document.

**Write `pending` BEFORE you send, and send only when the answer is not refused.** A document that is pending, sent,
delivered or accepted refuses another `pending` (`not_next`), and one another plugin holds refuses with `other_plugin`, so
one document leaves once, whoever sends it. `EInvoiceMayFollow` is the rule:

| after | may come |
|---|---|
| nothing | `pending`, `exported`, `failed` |
| `pending` | `sent`, `delivered`, `accepted`, `rejected`, `failed`, `cancelled` |
| `sent` | `delivered`, `accepted`, `rejected`, `failed` |
| `delivered` | `accepted`, `rejected` |
| `accepted` | nothing |
| `rejected`, `failed`, `cancelled`, `exported` | `pending`, `exported` |

`rejected` and `failed` say why in `reason`, one plain line the owner reads: put no person's data in it. The shop emits
`ecommerce.invoice.einvoice_status` for each.

## 7. A sale the marketplace invoices: the shop's entry

Where a marketplace issues a sale's invoices for the merchant (`shop.channels/v1` `invoiced_by_channel`), the shop issues
none. It keeps the sale's figures all the same — its tax reports read them — as its ENTRY of the marketplace's document:
`issued_by` names the marketplace, `marketplace_order_id` is its number of the order, `number` is the shop's own (a series
of its own, e.g. `MP-INV-…`), and the buyer is a country and a state, with no name.

- **Only for books.** An entry is answered only to a request `with_marketplace_entries` (`invoice.get`, `invoices.totals`,
  `issued.read`). `invoices.list` never answers one, no event names one, and `einvoice_status.set` refuses it
  (`no_document`). Never send an entry to anybody as an invoice.
- `issued.read` answers `marketplace_entries: true` when the shop understood; a shop from before ignores the field and
  answers none. Its totals and its documents are only comparable when both are asked the same way.
- A plugin that starts to ask has read past the entries written before: it reads once more from the first and drops what
  it holds by `invoice_id`.
- A sale whose tax the marketplace collected has no entry at all: the shop owes no VAT on it (`shop.ledger/v1`
  `no_invoice`).
