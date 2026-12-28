# tax.provider/v1 — an order's sales tax, worked out by a tax service (EXPERIMENTAL)

The shop's door D4. In the United States the tax depends on the street, the product and the day, so no table of rates holds
it. The plugin that connects a tax service on the merchant's own account `provides` this contract; the shop `uses` it. Go:
`taxprovider.go`; test kit: `nildatest.StubTax`. §6 is `shop.tax/v1`, what the shop sold where (`shoptax.go`,
`nildatest.ShopTax`). Any plugin may provide `tax.provider/v1`, and the owner chooses which one works; only the site's shop, the
plugin holding `commerce`, may call it. Core refuses any other caller at install.

## 1. The methods

| Method | When the shop calls it | What |
|---|---|---|
| `describe` | when the owner chooses a provider, and now and then | the service's name, the places it answers for, whether it can answer now |
| `quote` | when a basket sent to such a place is priced | the tax on each line, on the delivery and on each fee, by authority |
| `commit` | once the sale stands: all its money is in, or its goods left | records exactly the tax that was quoted and charged |
| `reverse` | once money went back | takes the refunded part off the record |

None is a tool of the site's assistant: it works through the shop's abilities and the plugin's.

**Only the United States.** `TaxProviderCountries()` is the list, and `Validate` refuses a provider that names another
country, and a quote for an address in one. VAT is the shop's own work: its table, the buyer's own rates, the reverse charge.

## 2. What the shop holds to

1. **It charges what it showed.** One answer is kept for one question (the same lines, amounts and address), so the review
   step and the order button name one tax. A changed answer is a changed total, which the buyer sees before pressing again.
2. **No answer is not a zero.** `unavailable`, `unsupported`, a plugin that is off or gone: the address is refused, as a
   US address with no rate is (`block`). Core switches a crashing plugin off, which looks like one that was removed; the
   shop therefore remembers which plugin the owner chose and never goes back to its table on its own.
3. **The question is asked outside its transaction**, so a slow service holds no row of the shop's.
4. **An order placed never changes.** Its taxes are copied onto it. A new rate, another provider or none changes no order.
5. **A record is asked for until it is answered**, with the same `key`, however long that takes.
6. **It sends no more than a tax needs**: the address, and what is bought by amount, quantity and tax class. No name, no
   email, no phone, no company, no product title. The request has no field for them.

## 3. What the provider holds to

1. **An answer the shop can charge by.** Every line, every fee and the delivery once; parts that add up to their item and
   items that add up to the total, in whole minor units. The SDK checks each answer before it leaves.
2. **Say no, never zero.** `address_invalid` when the service cannot place the address; `unsupported` when it will not
   answer for this basket at all; `unavailable` when it cannot now, a refused credential included. An error is your plugin
   failing, and Core counts it. `NotCollecting` is an answer: the merchant told the service of no registration there, so
   nothing is charged, and the shop tells the owner how much was sold there.
3. **Four seconds** for a quote (`TaxQuoteBudget`), tried once, and **twelve** for a record (`TaxRecordBudget`), asked again later. Past
   them the SDK answers `unavailable` for you, if your code heeds its context. An error from `commit` or `reverse` is read as "ask
   again" and never counts against the plugin: Core keeps one circuit for the contract, and a record that cannot be made must not keep
   a buyer from being quoted. A `message` may be your service's own words: the SDK makes one line of them and cuts it at 300 bytes.
4. **`key` is the record.** Asked again a day or a month later, find the first record and answer it. Keep your own table of
   keys and send the service's own idempotency key too: neither alone covers an answer lost on the way.
5. **A commit records and changes nothing.** `tax_minor` is the tax of the quote: when the quote says another, refuse it (`amounts`). The
   record holds that tax too, but for an exempt buyer on prices that include it (§4).
6. **One quote is one sale.** The shop commits a quote under one key only; a provider that sees it under a second may refuse it
   (`quote_gone`).
7. **`uncertain` when you do not know.** A service that may hold a record and will not say under which id is not a refusal
   you may word as "no": the merchant has to look.

## 4. Amounts

- Minor units are ISO 4217's (`MinorUnits`). Some services count some currencies otherwise: convert, or answer `unsupported`, or every
  figure is wrong a hundredfold. A tax more than ten times what its rate makes of the price is refused as such a mistake.
- `amount_minor` is a line's whole price after every discount. With `prices_include_tax` the tax is inside it, and the
  answer is that part of it; else it comes on top.
- `shipping_minor` is present, also at zero, whenever something is delivered: some states charge a flat fee for each
  delivery (`rate_percent` "0"). Where prices include tax, a tax cannot be more than the price it is in, so such a fee on a
  free delivery is `unsupported`.
- `not_taxed`: the merchant sells the item without tax everywhere. Its tax is zero; its sale still counts, so record it.
- `buyer_exempt`: with prices before tax every tax is zero. With prices that include it, answer what the prices hold; the
  shop takes it off them, and the record is an exempt sale of what is left: 20.00 that hold 1.82 are quoted 1.82, committed with
  `tax_minor` 182, and recorded as 18.18 without tax.
- `sold_at` is there for an order that is edited: the rules of the day it was sold. A service that cannot look that far
  back answers `unsupported`, never today's rules.
- A gift card is money, not a sale: the shop leaves it out of the quote.
- A reversal's amounts are positive, and as the record holds them: with the tax inside, or without it; for that exempt buyer 18.18
  and no tax.

## 5. When a record is refused

| `code` | meaning |
|---|---|
| `quote_gone` | the service no longer has the quote: it expired, or it is another account's |
| `amounts` | not what was quoted, or more than the record has left |
| `too_many` | the service takes no further reversal of this record |
| `unknown_record` | no such record |
| `uncertain` | it may be recorded: look before anything else |
| `other` | the message says |

A refusal is final: the shop asks no more, and shows it to the owner with the order. It never touches the order or the
buyer's money.

## 6. shop.tax/v1: what was sold where

A state asks a seller to register once their sales into it reach a line. `sales.by_region` gives a plugin that watches those
lines the shop's sales by region and month: how many, their money without tax and less what went back, and the part of both
that carried tax or was sold through a marketplace (`marketplace_orders`, `marketplace_sales_minor`: states differ on whether
those count, so a report shows them apart). Sums only; at most 36 months at once; a sale whose address names no region is listed under `""`, never
left out. `sales_minor` and `tax_minor` are less what went back, and `refunded_minor` is what did, so a report can count gross sales where a
state's rule does. The shop does not know of sales made elsewhere, of a warehouse or an office, nor what a state counts as a sale: the
report that uses these sums says so. Only the site's shop may provide it; Core refuses any other at install.

A plugin that `uses` it is also one the shop is asked about when it leaves (PLUGIN_SDK.md, obligations): that is how the
shop learns of an uninstall, as opposed to a crash.

## 7. Testing

```go
tax := nildatest.NewStubTax(map[string]string{"WA": "10.25"})
desk := nildatest.NewServices()
desk.Provider("stubtax", tax)
core, _, srv := desk.Core("ecommerce", nilda.ContractTaxProvider)
tax.LoseAnswers = 1 // the next record is made and its answer lost
tax.Down = true     // the service is out
amount, held := tax.Held() // what the merchant would file
```
