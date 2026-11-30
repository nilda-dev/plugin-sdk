# Plugin SDK — post-launch backlog

Written 2026-11-30. What the SDK deliberately did not get before launch. Each row was read against `main` on that date.

| ID | What | Why it waits |
| --- | --- | --- |
| SDK-1 | **A confirm label for a plugin form** (review row SH-I7): a form that moves money or deletes should be able to say what its confirm button says. | Listed "after launch" in central `docs/reviews/production-handoff-2026-11-27.md`; needs a manifest field and a contract refresh. |
| SDK-2 | **Carrier credentials** (review row PL-I5): a shipping carrier plugin has no declared place for its account credentials (`shipping.go` carries rates, service points and tracking only). | Listed "after launch" in the same handoff. |
| SDK-3 | **`money: true` on a row action**: a plugin's list-row action that moves money must be marked so Core can ask for the confirmation a money action needs. | Same handoff; a manifest field plus a Core check. |
| SDK-4 | **Pin the plugin input-schema** (owner 2026-10-30): after launch, pin it. | The pin is a breaking move; do it before the marketplace opens to outside developers. |
| SDK-5 | **SDK v1 freeze** (owner 2026-10-30): no breaking changes after v1, when the marketplace opens to outside developers. | Not before that opening. |

Any of these changes the SDK contract: batch them, tag once, and refresh the contract copies in Core, the plugins and the
mobile golden in one pass.
