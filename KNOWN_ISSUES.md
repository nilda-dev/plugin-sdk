# Known issues

Faults this repository knows about and has not fixed yet. Each entry names how it shows, why it happens, and the task
that fixes it. An entry is removed in the change that fixes it.

## KI-1: five Core-reading guards fail beside Core's current `main` (recorded 2026-12-11)

**How it shows.** With Core checked out beside this directory (`../core`, `main` at `e11d57e`, 2026-12-11),
`go test ./...` fails five guards. These guards read Core's source, so CI, which clones this repository alone, skips
them and stays green. They fail the same way on an untouched `main` of this repository, so the change that recorded
this entry (W10, the undo declarations, PR #102) did not cause them. Core moved ahead of the SDK.

| Guard | What Core changed |
|---|---|
| `TestTheEffectVocabularyIsCores` (`effect_test.go`) | Core's effect vocabulary (`internal/module/effect.go`) has four effects the SDK lacks: `unrecoverable` (takes what no bin or undo brings back; always asks, on the card), `uninstall` (takes a plugin's code off the site, or puts it back from the bin; always asks), `endpoint` (where the server connects and hands its own credentials; always asks, on the card) and `secret_on_card` (a secret the person types on the card; Core's reading of a call, never a plugin's declaration). |
| `TestTheEffectRulesAreCores` (`effect_test.go`) | Core's `effectRules` has 17 rows, the SDK's `effectRules` 13. Core's rule also has new columns (`OnCard`, `SecretOnCard`). |
| `TestThePaymentRoutesAreCores` (`payments_truth_test.go`) | Core registers no `POST /payments/sessions`, `POST /payments/sessions/:id/refunds` or `POST /payments/charges` where this guard looks. `PAYMENTS.md` documents these routes and the SDK's client sends them. |
| `TestTheKitsDecisionIsCores` (`payments_truth_test.go`) | Core's payment `Decide` and `decisionRefused` changed shape, so `nildatest`'s fake `Decide` must be re-read against them. |
| `TestTheAssistantSavesSettingsThroughTheSectionsOwnSave` (`docs_truth_test.go`) | Core's plugin settings tool no longer saves through `s.SaveAdminPage(ctx, man.Key, page.Key, in.Values)`, so the guide's "Who saves them" must be re-read. |

**What it means for a plugin today.** A plugin can declare none of the four new effects. That matters less than it
sounds, since `secret_on_card` is never a plugin's declaration. `checkUndo`'s inverse rule (`effectRule.loses`) knows
nothing of Core's `OnCard`.

**The fix is its own task.** That task syncs the SDK's effect vocabulary and rule table with Core (additive: new
`Effect` constants and rows, a rule column if a plugin can be held to it), repoints the payment-route and `Decide`
guards to where Core keeps them now and corrects `PAYMENTS.md` and `nildatest` if the routes changed, and re-reads the
settings-save sentence in the guide. It needs Core beside this directory and a run of
`go test -count=1 -v ./... | grep 'core is not checked out'` that prints nothing. Until then, a change here is checked
against Core by confirming that these five, and only these five, fail beside it.
