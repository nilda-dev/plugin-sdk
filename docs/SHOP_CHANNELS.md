# shop.channels/v1 — sales made on somebody else's site (EXPERIMENTAL)

The shop's door D7. A merchant sells the shop's goods on a marketplace (Amazon, eBay, …); the plugin that connects it
`uses` this contract, the shop `provides` it. Marketplace orders come into the shop as ordinary orders to ship, and the
shop says how many of each item it can sell, so the marketplace offers no more. Go: `shopchannels.go`; test kit:
`nildatest.ChannelShop`. Only the site's shop, the plugin holding `commerce`, may provide it; Core refuses any other at install.

## 1. The marketplace holds the money and the buyer

- Only **paid** orders are recorded. The shop books the money as taken by the marketplace.
- The shop keeps **no email** of the buyer (`ship_to.email` must be empty) and mails them nothing.
- The shop's own refund, cancel and edit tools refuse such an order: what happens to its money happens on the
  marketplace, and the plugin records it here.
- A plugin starting a cancellation or a refund on the owner's behalf does it at the marketplace first, then records
  what the marketplace did.

## 2. The methods

| Method | Kind | What |
|---|---|---|
| `stock.get` | read | absolute sellable quantity per SKU |
| `stock.hold` / `stock.release` | write | set aside units of a marketplace's pending order, so no other channel sells them; a new hold of the same order replaces the earlier one |
| `order.record` | write, final | a paid marketplace order, once per (channel, external id) |
| `order.get` | read | the order as the shop has it: lines, parcels and tracking to tell the marketplace |
| `order.ship` | write, final | a parcel the marketplace says left |
| `order.cancel` | write, final | units cancelled before they left, and the money given back: they go back on sale |
| `order.refund` | write, final | money given back for goods that left, or goodwill: no stock moves |
| `order.notice` | write, final | the buyer asked to cancel, or a person must look: a note and an alert |
| `buyers.forget` | write, final | the plugin is disconnected or removed, or a marketplace asked for one buyer's data to go (`external_ids`): buyers of the sent and cancelled orders are removed now (`kept` counts those still held) |

Every write follows `WRITE_COMMANDS.md`: a "no" is the answer's `refused` (`ChannelRefusals()`), never an error. The
client methods make the idempotency key from what the write is for, and the shop also keeps one order per marketplace
order and one cancellation, refund and parcel per ref for as long as it keeps the order — past Core's own key cache.

## 3. Stock

`stock.get` answers how many can be sold **now**: on the shelf and not promised to any order, held back or damaged. It is
an absolute figure: push it to the marketplace as it is (less a buffer the owner may set), never as a change. To keep
pushes in order, one run at a time reads and pushes a SKU; a later read is never older than an earlier one.

**The order of a run matters.** Read the marketplace's new orders, record or hold them, then `stock.get`, then push. A
figure read before a marketplace sale reached the shop offers that unit a second time. An order the shop refused
(`unknown_item`, say) is still sold: the plugin takes its units off what it pushes until it is recorded. Offer nothing
above 0 when the new orders could not be read.

- `known` false: the shop has no item with that SKU that a marketplace can sell (also a deleted one). Offer 0.
- `counted` false: the shop sells it without counting. `quantity` says nothing.
- An item on backorder is offered no more than what is there.

`order.record` takes the units even past what is there: the marketplace sold them. The shop then raises an alert, and the
merchant gets more or cancels on the marketplace.

## 4. Tax

`tax_collected_by` says who pays the sale's tax to the state:

- `seller`: every amount **includes** the tax. The shop works it out with its own tax table for the delivery address,
  as for a sale of its own, and counts it in its tax reports and invoices. Except for a delivery in the United States or
  Puerto Rico: the buyer's total is fixed and no tax can be added, so the shop books none and tells the owner that the
  sales tax was not collected.
- `channel` (a marketplace facilitator, the EU's deemed supplier, IOSS through the marketplace): every amount is
  **without** that tax. `channel_tax_minor` and `tax_scheme` are kept with the order. The shop charges none on it and
  issues no invoice for it.

One rule is enough for the plugin: an amount the merchant never receives is never in a price.

**Who issues the invoice.** With `seller`, some marketplaces issue the invoices and credit notes to the buyer for the
merchant (Amazon's VAT calculation service is one). Two invoices for one sale can make the merchant owe its VAT twice, so
the merchant says so per account and the plugin sends `invoiced_by_channel`. The shop then issues no invoice, correction
or credit note for that order, and still counts the sale and its refunds in its tax reports, once each: only the document
is the marketplace's. It holds for the order as it was recorded.

A shop from before this field ignores it and invoices. So `stock.get` answers `leaves_invoices_to_channel`, and while it
is false a plugin records no order it was told to mark: the order waits, its units still off what is offered.
`stock.get` takes 1 to 200 SKUs: ask with any SKU of the order — the field is answered also for one the shop does not
know. `order.get` does not say how an order was recorded; the shop's order page does.

**Money back, once.** A marketplace that tells a cancellation's money with it: `order.cancel` with `amount_minor` (or
none, for what the units cost). One that tells it as a refund of its own: `order.cancel` with `amount_minor` 0, and
`order.refund` when the refund comes — its lines, if it names any, with quantity 0, as those units are called off already.

**Currency.** The shop keeps an order in the currency the marketplace gives; it converts nothing. **Test orders**
(`test`) take stock like any other and count in no money report.

## 5. Personal data

`personal_data_days` asks the shop to remove the buyer's name, street and phone that many days after delivery (or
sending, or cancellation). Marketplaces set such limits (Amazon's Data Protection Policy, for one); the plugin holds the
number as an editable setting, pre-filled with its source. An invoice the law requires keeps its own copy.

A marketplace whose permission ends also asks for its data to go (Amazon's policy 1.7: within 30 days of a seller
removing the connector's access): the plugin calls `buyers.forget` for that channel when its merchant disconnects it and
when it winds down to be removed. An order still to be sent keeps its buyer until it is.
The answer's `kept` counts the orders that still hold their buyer: still to be sent, or removed by the shop's next run.

The plugin keeps no buyer's address: it reads what it must from the marketplace and hands it to `order.record`.

## 6. What the plugin holds to

1. Map the marketplace's listing to the shop's SKU; a `unknown_item` refusal is shown to the owner until they map it, and
   the order is recorded on a later run.
2. Record a parcel back to the marketplace once (`order.get`'s `parcels`; one with `parcel_ref` came from the
   marketplace and is not told back).
3. Before cancelling at the marketplace for the owner, read `order.get`: a unit that left is refunded, not cancelled.
4. Before removing itself, offer 0 of every item on the marketplace and call `buyers.forget`.

## 7. Testing

```go
shop := nildatest.NewChannelShop("EUR")
shop.AddItem("TEE", 5)
desk := nildatest.NewServices()
desk.Provider("ecommerce", shop)
core, _, srv := desk.Core("my_plugin", nilda.ContractShopChannels)
a, _ := core.API().Services().RecordChannelOrder(ctx, order)
shop.Ship(a.RecordID, "DHL", "JD014") // the owner sends it
```
