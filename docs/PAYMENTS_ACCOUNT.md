# The merchant's own money at the gateway — `payments.account/v1`

**Experimental.** A payment plugin **provides** it; **only the site's shop calls it** (commerce CM-24). It reads: the
gateway's balance, its latest payouts to the merchant's bank and its payout schedule, asked at the gateway at the moment of the call. No method
moves money, asks for a payout or changes a payout schedule, and none may be added to this contract.

## Decision (2026-12-27)

1. A contract of its own, not a method of `payments/v1`: those ride Core's money hooks, which Core calls; this one the shop asks.
2. One method, `read`, asked of every provider at once. Fallback `skip`: nothing is kept and no old figure is shown.
3. Every figure the gateway did not say is **absent**, never zero. A part that could not be read says why in a `state`.
4. The shop draws it; the assistant asks the shop (`agent: none`), whose own permission decides who reads it.
5. Only a payment gateway may provide it and only the shop may call it: Core refuses any other manifest.
6. A Nilda that does not know the contract refuses a manifest naming it, so a plugin adopting it raises its Core floor.

**Before a Core raises its SDK pin** to a tag that carries this contract, it must already have core#1457: the two rules
of item 5. Without them any plugin with `service_consumer` could read the merchant's balance from the day of the pin.

## Threat model

| # | Threat | What holds it |
|---|---|---|
| T1 | A read becomes a way to move money | One method, a read; the answer holds figures only, and the request holds nothing |
| T2 | Another plugin reads the balance | Core lets only the plugin holding `commerce` call it; the owner approves that plugin |
| T3 | A plugin that is no gateway shows made-up figures | Core lets only a `payment_gateway` plugin provide it; the shop names the provider beside its figures |
| T4 | Staff who should not see the money see it | The shop's own permission, never `reports.view`, which the Marketing role holds |
| T5 | Bank details leak | The answer has a bank's name and last four digits and no field for more; the schema bounds `last4` to four |
| T6 | The figures are kept or copied | Fallback `skip` (Core keeps no answer); the shop stores nothing and makes no signed download link |
| T7 | A missing figure reads as "nothing owed to you" | Absent is not zero (no `0` default); `reserves_reported: false` says money held back may be missing |
| T8 | The gateway's key is widened | Reading needs a read permission only; a missing one is `permission_missing` and breaks nothing else |
| T9 | A gateway's error text carries an address or a number | `why` is the provider plugin's own sentence, bounded to 300 characters, never the gateway's raw body |

## Who answers

| Field | Meaning |
|---|---|
| `connected`, `test_mode` | whether the plugin holds a usable key, and whether it is a test key |
| `balance.state`, `payouts.state` | `read`, `permission_missing`, `key_rejected`, `refused`, `unavailable`, `not_connected` |
| `balance.balances[]` | per currency: `available_minor`, `pending_minor`, `held_minor`, `total_minor`, `set_aside_minor`, `set_aside_pending_minor`, `cards_minor`, each only if the gateway said it; never added up |
| `balance.reserves_reported` | whether `held_minor` comes from the gateway's own report of money held back |
| `payouts.list[]` | amount, currency, `status`, `created_on`, `expected_on`, `automatic`, `bank_name`, `bank_last4`; `more` when there are older ones. A positive amount goes towards the merchant's bank, a negative one was taken from it |
| `payouts.since_days` | set when the list reaches back only that far |
| `schedule` | how often the gateway pays out on its own: `interval` `manual`, `daily`, `weekly` (with `weekdays`) or `monthly` (with `month_days`). Absent when the gateway did not say; nothing is then drawn about it |

`read_at` is when the provider asked the gateway; a gateway's own figures can be older, and `note` says so.
