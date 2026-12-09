package nilda

import (
	"fmt"
	"sort"
)

// Effect is WHAT A CALL DOES IN THE WORLD that its risk class cannot say: money moving, a credential, the place the
// site's mail or money goes, paid credit spent, something deleted for good, a role handed out, mail to customers,
// many things at once, something made public, the terms a business holds its customers to, an address outside the site
// reached, a plugin's code taken off the site, what no bin or undo brings back. The class says how dangerous the action
// is to the site's content; the effect says what a person must be asked before the assistant does it.
//
// It is Core's one vocabulary for that (Core's module.ToolEffect, its agent-control unit A0): Core's own tools
// declare one, and so does an ability (Ability.Effect) and a settings field (SettingField.Effect). Core holds each
// effect to one rule, the same at every door — the panel's chat, a connected AI app, a build, an automation. A guard
// in this package holds the words, which of them ask (AlwaysAsks) and the whole rule each obliges to Core's own (core's
// internal/module/effect.go).
//
// Declare the TRUEST effect. Empty means none declared: the class gates the call as before. An effect this Core does
// not know is asked before every call (it fails closed); Serve refuses one at Init, so a typo is caught at your
// keyboard.
type Effect string

// The vocabulary, as Core spells it.
const (
	// EffectNone: none of the below — the class's own gate is the whole answer.
	EffectNone Effect = "none"
	// EffectMoney: a refund, a capture, a void, a payout. Asked before every call.
	EffectMoney Effect = "money"
	// EffectCredential: an API key, a secret, a password. A person's to change, never a tool's. Asked before every
	// call.
	EffectCredential Effect = "credential"
	// EffectSignIn: a setting that decides who can sign in — an identity provider's issuer, a client id, a preset, the
	// scopes or groups claim. A person's to change, never a tool's, like a credential, but the field is NOT secret: its
	// value stays visible, and the assistant can read it and never set it. Asked before every call.
	EffectSignIn Effect = "sign_in"
	// EffectRedirect: where money, mail, data or sign-ins go — a payout account, a webhook, a mail relay. Asked
	// before every call.
	EffectRedirect Effect = "redirect"
	// EffectSpend: spends the owner's AI credit or a paid provider. A build asks before running it.
	EffectSpend Effect = "spend"
	// EffectDeletePermanent: gone for good, no recycle bin brings it back. A person's own act, like a credential: the
	// assistant and connected apps never delete for good (the owner's rule; what they remove goes to the recycle bin), so
	// Core refuses an ability, a settings field or a form field with it at every door and names your admin screen, where
	// the person does it. Keep such an action on a screen; offer the assistant a bin-backed delete instead where one fits.
	EffectDeletePermanent Effect = "delete_permanent"
	// EffectRole: hands somebody powers — a role, an invite, who may sign in. Asked before every call.
	EffectRole Effect = "role"
	// EffectOutboundMail: mail to customers or visitors. Asked before every call.
	EffectOutboundMail Effect = "outbound_mail"
	// EffectBulk: many items in one call. Asked before every call.
	EffectBulk Effect = "bulk"
	// EffectPublish: makes something visible to the public. The class's own preview and confirm are the question.
	EffectPublish Effect = "publish"
	// EffectPolicy: what the business holds its customers to — the terms they accept, the privacy notice at a form,
	// whether it takes bookings or orders online at all (v0.78.0). Saving one publishes it, but no connector's grant
	// answers it: asked before every call. Declare it rather than EffectPublish for such a setting; AlwaysAsk beside
	// EffectPublish is refused. A Core before it refuses the plugin at install, as it does any effect it does not know.
	EffectPolicy Effect = "policy"
	// EffectOutward: fetches from or sends to an address outside the site. A build asks before running it.
	EffectOutward Effect = "outward"
	// EffectUninstall: takes a plugin's code off the site, or puts it back from the recycle bin (Core's own uninstall
	// and its restore, 2026-12-07). It stops at once what that plugin serves — its pages, a checkout, a sign-in — and
	// drops the credentials it was given, which no undo brings back; putting it back installs code. Asked before every
	// call, as money is; never a step of a build or an automation. A Core before it refuses the plugin at install, as it
	// does any effect it does not know.
	EffectUninstall Effect = "uninstall"
	// EffectUnrecoverable: takes what no recycle bin and no undo brings back — fewer backups kept, a shorter retention
	// window the next cleanup then enforces, a plugin uploaded from a file uninstalled (Core's, 2026-12-08). The
	// assistant PREPARES it and only a PERSON'S TAP applies it, on a card that shows exactly what goes (in the Nilda app
	// and the panel's notifications, or the panel chat's own card). Never a connected app's question: a connection that
	// answers its own questions could say yes to it with nobody there. Asked before every call too, so no grant answers
	// it, and never a step of a build or an automation. Unlike EffectDeletePermanent the assistant may prepare it: the
	// person reads the card and taps, rather than redoing the change by hand on your screen. A Core before it refuses
	// the plugin at install, as it does any effect it does not know.
	EffectUnrecoverable Effect = "unrecoverable"
)

// effectRule is what an effect obliges every door to do — Core's module.Rule, field for field.
type effectRule struct {
	humanOnly bool // a person's own act: no tool performs it
	onCard    bool // the assistant prepares it and only a person's tap on a card applies it; never a connection's question
	alwaysAsk bool // the person is asked before every call; never a step of a build or an automation
	asksInRun bool // a build asks before running it
	billed    bool // counted as charged
}

// effectRules is Core's rule table (module.effectRules), row by row; TestTheEffectRulesAreCores holds it there.
var effectRules = map[Effect]effectRule{
	EffectNone:            {},
	EffectPublish:         {},
	EffectPolicy:          {alwaysAsk: true},
	EffectMoney:           {alwaysAsk: true},
	EffectRedirect:        {alwaysAsk: true},
	EffectDeletePermanent: {humanOnly: true, alwaysAsk: true},
	EffectRole:            {alwaysAsk: true},
	EffectOutboundMail:    {alwaysAsk: true},
	EffectBulk:            {alwaysAsk: true},
	EffectCredential:      {humanOnly: true, alwaysAsk: true},
	EffectSignIn:          {humanOnly: true, alwaysAsk: true},
	EffectSpend:           {asksInRun: true, billed: true},
	EffectOutward:         {asksInRun: true},
	EffectUninstall:       {alwaysAsk: true},
	EffectUnrecoverable:   {alwaysAsk: true, onCard: true},
}

// ruleOf is the rule e obliges, as Core's RuleOf: nothing for an undeclared effect, Core's failClosed for one outside
// the vocabulary.
func ruleOf(e Effect) effectRule {
	if e == "" {
		return effectRule{}
	}
	if r, ok := effectRules[e]; ok {
		return r
	}
	return effectRule{alwaysAsk: true, asksInRun: true}
}

// abilityRule is the rule Core holds an ability to: an ability that declares no effect runs in another process that may
// call anything, so Core reads it as outward (its agent/abilities.go).
func abilityRule(a Ability) effectRule {
	if a.Effect == "" {
		return ruleOf(EffectOutward)
	}
	return ruleOf(a.Effect)
}

// loses names every obligation r has that to lacks, in Core's words (module Rule.Loses): a rule that asks every time,
// or is a person's, is never in a run, so it keeps the question before one; a person's own act keeps a person's tap on
// a card, and being charged, as no tool performs it.
func (r effectRule) loses(to effectRule) []string {
	neverInARun := to.alwaysAsk || to.humanOnly
	var out []string
	for _, o := range []struct {
		had, has bool
		words    string
	}{
		{r.humanOnly, to.humanOnly, "a person's own act"},
		{r.onCard, to.onCard || to.humanOnly, "applied only by a person's tap on a card"},
		{r.alwaysAsk, to.alwaysAsk, "asks before every call"},
		{r.asksInRun, to.asksInRun || neverInARun, "asks before a build runs it"},
		{r.billed, to.billed || to.humanOnly, "is counted as charged"},
	} {
		if o.had && !o.has {
			out = append(out, o.words)
		}
	}
	return out
}

// AlwaysAsks reports whether Core asks the person before EVERY call with this effect, whatever a connector was
// granted — Core's rule for it. An empty effect obliges nothing; an effect outside the vocabulary asks (fail closed).
//
// The SDK writes it as `always_ask` beside `effect` (on the wire, and in plugin.json through
// nildatest.ManifestAbilities and SettingField's JSON), so a Core that reads only always_ask asks all the same. The
// reverse is refused: AlwaysAsk set beside an effect that does not ask contradicts it, and Core holds the effect.
func (e Effect) AlwaysAsks() bool { return ruleOf(e).alwaysAsk }

// Known reports whether e is in Core's vocabulary.
func (e Effect) Known() bool {
	_, ok := effectRules[e]
	return ok
}

// Effects lists the vocabulary, sorted.
func Effects() []Effect {
	out := make([]Effect, 0, len(effectRules))
	for e := range effectRules {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// abilityAlwaysAsks is what an ability's always_ask says to Core: the author's own AlwaysAsk, or its effect's rule.
func abilityAlwaysAsks(a Ability) bool { return a.AlwaysAsk || a.Effect.AlwaysAsks() }

// checkAbilityEffects refuses an effect Core does not know — Core would ask before every call of it, and nobody would
// know why — and AlwaysAsk beside an effect whose rule does not ask, which Core refuses as a contradiction.
func checkAbilityEffects(list []Ability) error {
	for _, a := range list {
		if err := checkEffect("ability", a.Name, a.Effect, a.AlwaysAsk); err != nil {
			return err
		}
	}
	return nil
}

// checkEffect is one declaration's effect against Core's rules: known, and not contradicted by always_ask. The
// manifest's effect is Core's authority (its A0b), so always_ask true beside an effect that does not ask is an error
// there, not a louder effect.
func checkEffect(what, name string, e Effect, alwaysAsk bool) error {
	switch {
	case e == "":
		return nil
	case !e.Known():
		return fmt.Errorf("%s %q declares the effect %q, which Core does not know — use one of %v", what, name, e, Effects())
	case alwaysAsk && !e.AlwaysAsks():
		return fmt.Errorf("%s %q sets AlwaysAsk beside the effect %q, whose rule does not ask — declare the effect "+
			"that says why it asks (money, redirect, outbound_mail, …) and drop AlwaysAsk", what, name, e)
	}
	return nil
}
