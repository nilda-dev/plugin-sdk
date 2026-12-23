# shop.fulfilment/v1 — some of an order's lines, made and sent by somebody else (EXPERIMENTAL)

The shop's door D6. A supplier, a warehouse or a print-on-demand service fulfils some of what a shop sells; the plugin
that connects it `uses` this contract, the shop `provides` it. An order may hold such lines beside the shop's own stock:
the shop ships its own as it always did, and knows of every parcel in one place. Go: `shopfulfilment.go`; test kit:
`nildatest.FulfilmentShop`.

## 1. The plugin comes for the work

The shop never calls a plugin with an order. It keeps the hand-overs; the plugin lists what wants something of it, reads
one, does it, and reports.

- A call between plugins may take 15 seconds, and making an order at a provider ONCE takes several calls to it.
- A plugin that was down reads the list and missed nothing. `ecommerce.fulfilment_requested` only says "look now".
- The buyer's address is read when it is about to be sent. No plugin keeps one.

## 2. The methods

| Method | Kind | What |
|---|---|---|
| `item.assign` | write, undo `item.unassign` | the plugin fulfils this item of the shop, called `item_ref` at its provider |
| `product.put` | write, undo `product.remove` | a product the provider makes, as a DRAFT without a price, already assigned |
| `handovers.list` | read | the plugin's hand-overs that want `submit` or `cancel`, oldest first |
| `handover.get` | read | one: its key, lines and, only while it wants `submit`, where the goods go |
| `handover.report` | write, final | what the provider said: `waiting`, `accepted`, `refused`, `cancelled`, `not_cancelled`, `attention` |
| `parcel.add` | write, undo `parcel.void` | a parcel has left: lines, carrier, tracking |

Every write follows `WRITE_COMMANDS.md`: a key derived from what it is for, and a "no" that is the answer's `refused`
(`FulfilmentRefusals()`), never an error. None is a tool of the site's assistant: it works through the shop's own
abilities and the plugin's.

## 3. What the shop holds to

1. **Only an order the shop would ship itself.** `submit` is listed, and `handover.get` shows an address, only while the
   order's money is in and nothing holds it: not a payment that is only authorised, an open dispute, a risk hold, a
   withdrawal, a pre-order before its day, a test order. It is asked again at every list and every get, not once, and it
   stands until a report says `accepted`: `waiting` and `attention` are not yet made. An order held meanwhile reads
   `nothing`, and `submit` again once it is let go. **`accepted` ends `submit` for good**, whatever is reported after it:
   an `attention` about an order in production does not ask for it a second time.
2. **Once.** The hand-over (one for an order, a plugin and a service) and its `key` are committed before a plugin can see them, and the key never changes. The same
   lines get a new hand-over only after `refused` or `cancelled`, and by a person's act.
3. **Nobody else's.** Core names the caller. A hand-over of another plugin's is `unknown_handover`, as one that does not
   exist.
4. **The assignment at the sale counts.** It is copied onto the order's line when the order is placed; changing it later
   moves no order already placed.
5. **One place for parcels.** `parcel.add` writes the shop's own shipment: its tracking, its mail to the buyer, its
   counts. Never more of a line than was handed over; a `reshipment` counts nothing twice. A parcel that left is recorded
   whatever has become of the order since: it is a fact.
6. **A refund never waits.** The buyer is refunded at once, and the hand-over then wants `cancel`. `not_cancelled` is
   shown to the owner and ends `cancel` for good. `cancelled` may still follow it, when the order was not made after all
   (a charge at the provider that failed): the shop takes it, and the lines go back to the owner as after any `cancelled`.
7. **Goods sent by post only.** A handed-over line cannot be picked up at the shop or delivered by it.
8. **One service, one hand-over.** An item is assigned with the plugin's `service` that makes it (a provider, an account, a
   warehouse). An order's lines of two services are two hand-overs, each with its own key, reports and parcels.
9. **What was handed over stays as it was.** While a hand-over is not over, the shop refuses an edit of its lines and of the
   order's delivery address, and says why: the plugin may be sending them at that moment. The owner has it cancelled first,
   and the changed order gets a new hand-over.
10. **Only the whole is called off by itself.** An order cancelled or refunded in full makes its hand-overs want `cancel`. A
   refund of part of a hand-over changes nothing at the provider, and the shop says so to the owner, who may have the whole
   hand-over cancelled and the rest handed over again.

## 4. What the plugin holds to

1. Send `key` as the provider order's own reference and look for it before making one. When an answer was lost, ask
   again with the same key.
2. `refused` and `cancelled` give the lines back to the owner, who may have them made again: say either only when the
   provider certainly has no order under way. When it is not known, say `attention`.
3. Read `handover.get` just before sending, and again just before releasing what the provider holds unmade: only `submit`
   says go. A payment disputed in between is found here and nowhere else. Keep the hand-over's id, its key and the
   provider's reference, never `to`.
4. What costs the merchant money at the provider is a money act of the plugin's own: it asks, unless the owner switched
   that off knowing each order is then charged without a question.
5. A buyer's data goes to the provider: name it in the manifest's `processing`.
6. Work on one hand-over one run at a time, in every process: a `cancelled` said by one run while another is still sending
   the order gives the lines back and has them made as well. After a run that stopped, look for the key again before saying
   either.

## 5. A product made at the provider

`product.put` makes a draft and updates the draft it made: the same `ref` is the same product. The merchant sets the
selling price and puts it on sale. From then on, and from the owner's first change of the draft, the answer is refused
(`on_sale`, `changed_by_owner`) and only the items' cost and availability followed. A `cost` in another currency than the
shop's is kept beside the item and never converted (`cost_kept` false). Pictures are the site's own media: upload them
first (`API.UploadMedia`); the shop fetches no address. A `sku` that another item has is answered with one the shop gave.

## 6. What the merchant must know

- **Customs and tax.** Goods a provider sends from another country may be an import for the buyer or for the merchant, and
  the place they are sent from may change which tax is owed. The shop's tax settings do not know where a provider prints
  or stores. `unit_value_minor` is the value for a customs declaration: what the buyer paid for one, without tax.
- **Delivery prices.** The shop's own zones price the delivery of a handed-over line; the provider's rates are not asked.
- **Returns.** The shop's return address is the merchant's. Whether the provider takes goods back is between the two.

## 7. Testing

```go
shop := nildatest.NewFulfilmentShop("EUR", "TEE")
desk := nildatest.NewServices()
desk.Provider("ecommerce", shop)
core, _, srv := desk.Core("my_plugin", nilda.ContractShopFulfilment)
id := shop.HandOver("my_plugin", address, nilda.FulfilmentLine{LineID: "a", SKU: "TEE", Title: "Tee", ItemRef: "501", Quantity: 2})
shop.CancelOrder(id) // it now wants cancel
```
