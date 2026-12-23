# Customer groups, their prices and what only they may buy — `shop.groups/v1` (door D8)

Status: EXPERIMENTAL (`"status": "experimental"`, `WRITE_COMMANDS.md` §5). The shop's door D8 (plan 2026-11-05 §1J). Go:
`shopgroups.go`. Its sibling for pages is `page_access` (`pageaccess.go`; PLUGIN_SDK.md, "A page only some visitors may
read").

## 1. What it is for

A plugin that sells access — a club, a membership, a trade programme — writes who is in which group into the shop, and the
shop does the rest by its own rules: it prices a member's basket, shows them their price, and holds a members-only product
at every checkout. The plugin is never asked while a basket is priced and never prices one.

## 2. The three records

| write | undo | the record |
|---|---|---|
| `group.set` | `group.remove` | a **group**: its name, a percent off everything, its own price for named items |
| `member.set` | `member.end` | a **member**: a Core account in a group until `valid_until` |
| `access.set` | `access.remove` | a product's **lock**: `buy` (everybody sees it, only a member buys it) or `hidden` (only a member sees it) |

`groups.read` answers the groups and locks the caller wrote, as the shop holds them now, and the shop's currency. Every write is a write command:
keyed, kept with the plugin that wrote it, announced once committed (`ecommerce.customer_group.*`,
`ecommerce.product_access.*`), refused with a code of `nilda.GroupRefusals()`.

## 3. The rules the shop holds

- **One price, the lowest.** A group's own price for an item, else its percent off the price now. A buyer in several groups —
  a wholesale group among them — pays the lowest single price: reductions are never added together, and none raises a
  price. A gift card and an amount the buyer chooses take no group's price.
- **A member runs out by the clock.** `valid_until` is required and at most `MaxGroupMemberAhead` (31 days) ahead. A longer
  membership is written again before then. So the shop holds no membership without an end, and a plugin that is stopped,
  broken or removed never leaves one running.
- **A lock stays.** It is the shop's record, held at the basket and at every door that places an order. It stays when the
  plugin is gone; the owner opens it in the shop. A lock naming no group, or only groups that are gone, is closed to
  everybody.
- **A hidden product's page is private.** Its lists leave it out for everybody else, and its page in Core is a private one, so
  no search, feed or sitemap has it. `groups.read` names those pages (`page_ids`): a plugin granted `page_access` opens them
  to its members. With the plugin gone they stay private.
- **Who may not buy is told so.** A product locked with `buy` is drawn with `CommerceProduct.MembersOnly` in place of its
  button, linking `join_path`.
- **An account, never an address.** `customer_user_id` is Core's id for a signed-in account. A guest is in no group,
  whatever email they type.
- **The newest revision wins.** `revision` rises with every change of one member; one not above what the shop holds is
  refused `stale`, so a late retry never brings back a membership that was ended.

## 4. What a plugin does

- Write the state, not the change: a pass that sends each membership as it is now, under a key made from what it is for
  (`member:<id>:<revision>`), can run again after any failure.
- Renew every running member's `valid_until` well before it passes. A lease of a few days closes a stopped plugin's doors
  sooner; a longer one forgives a longer outage.
- On an uninstall's wind-down, leave the locks: opening what was for members is the owner's act, in the shop.
- Read `groups.read` now and then. A lock in `opened` was opened by the owner in the shop: leave it open and say so. One that
  is in neither `access` nor `opened` is missing — the shop's data was put back from before — so write it again. Absence never
  means open.
