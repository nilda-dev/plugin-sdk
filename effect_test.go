package nilda

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// sdkEffects is every constant of type Effect this package declares, read from its source — a hand-written list
// would agree with itself.
func sdkEffects(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(Effect\w+)\s+Effect = "([a-z_]+)"`).FindAllStringSubmatch(readText(t, "effect.go"), -1) {
		out[m[2]] = m[1]
	}
	if len(out) == 0 {
		t.Fatal("effect.go declares no Effect constants this test can read")
	}
	return out
}

// A0b (Core's agent-control plan, unit A0): the SDK's effect vocabulary is Core's, word for word — core's
// internal/module/effect.go ToolEffect — and each effect asks the person exactly when Core's one rule table
// (effectRules, read through RuleOf) says AlwaysAsk. Both sides are read, never typed here.
func TestTheEffectVocabularyIsCores(t *testing.T) {
	src := coreSource(t, "internal", "module", "effect.go")
	core := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(Effect\w+)\s+ToolEffect = "([a-z_]+)"`).FindAllStringSubmatch(src, -1) {
		core[m[2]] = m[1]
	}
	if len(core) == 0 {
		t.Fatal("core's effect.go declares no ToolEffect this guard can read — repoint it")
	}
	sdk := sdkEffects(t)
	for word, name := range core {
		if sdk[word] != name {
			t.Errorf("core's effect %q (%s) is %q in the SDK", word, name, sdk[word])
		}
	}
	for word := range sdk {
		if _, ok := core[word]; !ok && !coreLacks("effect "+word) { // SDK-first (coreahead_test.go)
			t.Errorf("the SDK's effect %q is not Core's", word)
		}
	}

	// The rule table: which effects ask before every call.
	table := src[strings.Index(src, "var effectRules = map[ToolEffect]Rule{"):]
	table = table[:strings.Index(table, "\n}\n")]
	asks := map[string]bool{}
	rows := regexp.MustCompile(`(?m)^\s*(Effect\w+):\s*\{([^}]*)\},`).FindAllStringSubmatch(table, -1)
	for _, m := range rows {
		asks[m[1]] = strings.Contains(m[2], "AlwaysAsk: true")
	}
	if len(rows) != len(core) {
		t.Fatalf("core's effectRules has %d rows this guard read, and %d effects — teach it the table's new shape", len(rows), len(core))
	}
	for word, name := range core {
		if got := Effect(word).AlwaysAsks(); got != asks[name] {
			t.Errorf("Effect(%q).AlwaysAsks() is %v, core's effectRules says AlwaysAsk %v", word, got, asks[name])
		}
	}
	// An effect outside the vocabulary fails closed, as Core's failClosed does; no effect obliges nothing.
	if !strings.Contains(src, "var failClosed = Rule{AlwaysAsk: true") {
		t.Error("core's failClosed no longer asks — re-read Effect.AlwaysAsks")
	}
	if !Effect("refundd").AlwaysAsks() || Effect("").AlwaysAsks() {
		t.Error("an unknown effect must ask (fail closed), an undeclared one must not")
	}
	if !strings.Contains(src, "if e == \"\" {\n\t\treturn Rule{}\n\t}") {
		t.Error("core's RuleOf no longer answers nothing for an undeclared effect — re-read Effect.AlwaysAsks")
	}
}

// An ability's effect reaches Core on the wire, and always_ask goes with it as the effect's rule says, so a Core that
// reads only always_ask (before A0b) still asks the person for money moving, mail going out, a bulk change.
func TestAnAbilitysEffectGoesToCore(t *testing.T) {
	got := abilitiesToContract([]Ability{
		{Name: "refund", Class: ClassWrite, Effect: EffectMoney},
		{Name: "publish_page", Class: ClassPublish, Effect: EffectPublish},
		{Name: "old", Class: ClassWrite, AlwaysAsk: true},
		{Name: "plain", Class: ClassRead},
	})
	want := []struct {
		effect string
		ask    bool
	}{{"money", true}, {"publish", false}, {"", true}, {"", false}}
	for i, w := range want {
		if got[i].GetEffect() != w.effect || got[i].GetAlwaysAsk() != w.ask {
			t.Errorf("%s: effect %q always_ask %v, want %q %v", got[i].GetName(), got[i].GetEffect(), got[i].GetAlwaysAsk(), w.effect, w.ask)
		}
	}
}

// A typo'd effect would be one Core asks for on every call (fail closed) with nobody knowing why; Init names it.
func TestInitRefusesAnEffectCoreDoesNotKnow(t *testing.T) {
	if err := checkAbilityEffects([]Ability{{Name: "refund", Effect: "refnd"}}); err == nil ||
		!strings.Contains(err.Error(), "refund") || !strings.Contains(err.Error(), "refnd") {
		t.Errorf("an unknown effect passed or was not named: %v", err)
	}
	if err := checkAbilityEffects([]Ability{{Name: "refund", Effect: EffectMoney}, {Name: "list"}}); err != nil {
		t.Errorf("known and empty effects refused: %v", err)
	}
	// A setting has no Init: its plugin.json is written from the struct, and an unknown effect does not marshal.
	if _, err := json.Marshal(AdminPage{Key: "s", Fields: []SettingField{{Key: "to", Effect: "redirectt"}}}); err == nil ||
		!strings.Contains(err.Error(), `"to"`) || !strings.Contains(err.Error(), "redirectt") {
		t.Errorf("an unknown setting effect marshalled or was not named: %v", err)
	}
}

// Effects lists the vocabulary, sorted, for a refusal that names the choices.
func TestEffectsListsTheVocabulary(t *testing.T) {
	var words []string
	for w := range sdkEffects(t) {
		words = append(words, w)
	}
	sort.Strings(words)
	var got []string
	for _, e := range Effects() {
		got = append(got, string(e))
	}
	if strings.Join(got, ",") != strings.Join(words, ",") {
		t.Errorf("Effects() is %v, the constants are %v", got, words)
	}
}

// A setting declares its effect in plugin.json, and always_ask is written beside it as the effect's rule says, so a
// Core before A0b — which reads only always_ask — still asks before the change.
func TestASettingsEffectIsWrittenWithItsAlwaysAsk(t *testing.T) {
	for _, c := range []struct {
		f    SettingField
		want []string
		not  []string
	}{
		{SettingField{Key: "alerts_to", Type: SettingText, Effect: EffectRedirect}, []string{`"effect":"redirect"`, `"always_ask":true`}, nil},
		{SettingField{Key: "title", Type: SettingText, Effect: EffectNone}, []string{`"effect":"none"`}, []string{"always_ask"}},
		{SettingField{Key: "old", Type: SettingText, AlwaysAsk: true}, []string{`"always_ask":true`}, []string{"effect"}},
		{SettingField{Key: "plain", Type: SettingText}, nil, []string{"effect", "always_ask"}},
	} {
		raw, err := json.Marshal(c.f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.want {
			if !strings.Contains(string(raw), w) {
				t.Errorf("%s: %s has no %s", c.f.Key, raw, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(string(raw), n) {
				t.Errorf("%s: %s says %s", c.f.Key, raw, n)
			}
		}
		var back SettingField
		if err := json.Unmarshal(raw, &back); err != nil || back.Effect != c.f.Effect || back.Key != c.f.Key {
			t.Errorf("%s: read back %+v (%v)", c.f.Key, back, err)
		}
	}
}

// AlwaysAsk and an effect must not contradict (Core A0b: the manifest's effect is the authority, and always_ask true
// beside an effect whose rule does not ask is a manifest error). The SDK says it at Init and when a setting marshals,
// rather than let Core refuse the install.
func TestAlwaysAskBesideAnEffectThatDoesNotAskIsRefused(t *testing.T) {
	for _, e := range []Effect{EffectNone, EffectPublish, EffectSpend, EffectOutward} {
		err := checkAbilityEffects([]Ability{{Name: "act", AlwaysAsk: true, Effect: e}})
		if err == nil || !strings.Contains(err.Error(), "act") || !strings.Contains(err.Error(), string(e)) {
			t.Errorf("AlwaysAsk beside %q passed or was not named: %v", e, err)
		}
		if _, err := json.Marshal(SettingField{Key: "to", AlwaysAsk: true, Effect: e}); err == nil {
			t.Errorf("a setting with always_ask beside %q marshalled", e)
		}
	}
	// Beside an effect that asks it says the same thing twice, which is allowed; alone it is the older word.
	if err := checkAbilityEffects([]Ability{{Name: "refund", AlwaysAsk: true, Effect: EffectMoney}, {Name: "old", AlwaysAsk: true}}); err != nil {
		t.Errorf("AlwaysAsk beside an asking effect, or alone, refused: %v", err)
	}
	if _, err := json.Marshal(SettingField{Key: "to", AlwaysAsk: true, Effect: EffectRedirect}); err != nil {
		t.Errorf("a setting with always_ask beside redirect refused: %v", err)
	}
}

// Core refuses, at install, a settings field whose effect is credential and which is not secret (core #438): the
// assistant would show the model a credential it names. The SDK says it when the field marshals instead.
func TestACredentialSettingMustBeSecret(t *testing.T) {
	_, err := json.Marshal(SettingField{Key: "api_key", Effect: EffectCredential})
	if err == nil || !strings.Contains(err.Error(), `"api_key"`) || !strings.Contains(err.Error(), "secret") {
		t.Errorf("a credential setting without secret marshalled or did not say why: %v", err)
	}
	if _, err := json.Marshal(AdminPage{Key: "s", Fields: []SettingField{{Key: "api_key", Effect: EffectCredential}}}); err == nil {
		t.Error("a page holding a credential setting without secret marshalled")
	}
	if _, err := json.Marshal(SettingField{Key: "api_key", Effect: EffectCredential, Secret: true}); err != nil {
		t.Errorf("a secret credential setting refused: %v", err)
	}
	if _, err := json.Marshal(SettingField{Key: "to", Effect: EffectRedirect}); err != nil {
		t.Errorf("a non-credential setting needing no secret refused: %v", err)
	}
}

// B4a review F1: an inverse is held to every obligation of the change it takes back, by Core's own rule (module
// Rule.Loses). So the SDK's whole rule table — a person's act, asked every call, asked before a run, charged — is Core's,
// row by row, and its loses reads as Core's does: the four obligations and the one shortcut (a rule that asks every
// time, or is a person's, is never in a run).
func TestTheEffectRulesAreCores(t *testing.T) {
	src := coreSource(t, "internal", "module", "effect.go")
	table := src[strings.Index(src, "var effectRules = map[ToolEffect]Rule{"):]
	table = table[:strings.Index(table, "\n}\n")]
	rows := regexp.MustCompile(`(?m)^\s*Effect(\w+):\s*\{([^}]*)\},`).FindAllStringSubmatch(table, -1)
	ahead := 0
	for _, e := range Effects() {
		if coreLacks("effect " + string(e)) { // SDK-first (coreahead_test.go)
			ahead++
		}
	}
	if len(rows) != len(Effects())-ahead {
		t.Fatalf("core's effectRules has %d rows this guard read, the SDK %d effects (%d ahead of Core)", len(rows), len(Effects()), ahead)
	}
	words := map[string]Effect{}
	for word, name := range sdkEffects(t) {
		words[strings.TrimPrefix(name, "Effect")] = Effect(word)
	}
	for _, m := range rows {
		e, ok := words[m[1]]
		if !ok {
			t.Errorf("core's effectRules row %s is no SDK effect", m[1])
			continue
		}
		want := effectRule{
			humanOnly: strings.Contains(m[2], "HumanOnly: true"), alwaysAsk: strings.Contains(m[2], "AlwaysAsk: true"),
			onCard: strings.Contains(m[2], "OnCard: true"), asksInRun: strings.Contains(m[2], "AsksInRun: true"),
			secretOnCard: strings.Contains(m[2], "SecretOnCard: true"), panelOnly: strings.Contains(m[2], "PanelOnly: true"), billed: strings.Contains(m[2], "Billed: true"),
			assistantOnly: strings.Contains(m[2], "AssistantOnly: true"),
		}
		// Every column of Core's Rule is one this guard reads: a new one fails here rather than read as false.
		for _, col := range regexp.MustCompile(`(\w+): true`).FindAllStringSubmatch(m[2], -1) {
			switch col[1] {
			case "HumanOnly", "AlwaysAsk", "OnCard", "AsksInRun", "SecretOnCard", "PanelOnly", "Billed", "AssistantOnly":
			default:
				t.Errorf("core's effectRules row %s sets %s, a column this guard does not read — teach effectRule it", m[1], col[1])
			}
		}
		if got := ruleOf(e); got != want {
			t.Errorf("ruleOf(%q) = %+v, core's effectRules says %+v", e, got, want)
		}
	}
	if !strings.Contains(src, "var failClosed = Rule{AlwaysAsk: true, AsksInRun: true}") ||
		ruleOf("refundd") != (effectRule{alwaysAsk: true, asksInRun: true}) {
		t.Error("an unknown effect's rule is not core's failClosed")
	}
	flat := strings.Join(strings.Fields(src), " ")
	lines := []string{
		"everywhere := func(x Rule) bool { return x.AlwaysAsk && !x.AssistantOnly }",
		"neverInARun := everywhere(to) || to.HumanOnly",
		`{r.HumanOnly, to.HumanOnly, "a person's own act"},`,
		`{r.PanelOnly, to.PanelOnly || to.HumanOnly, "confirmed only in this site's admin panel"},`,
		`{r.OnCard, to.OnCard || to.HumanOnly, "applied only by a person's tap on a card"},`,
		`{r.AlwaysAsk, to.AlwaysAsk, "asks before every call"},`,
		`{everywhere(r), neverInARun || !to.AlwaysAsk, "asks the person on their own screen too, and never runs in a build or an automation"},`,
		`{r.AsksInRun, to.AsksInRun || neverInARun || to.AssistantOnly, "asks before a build runs it"},`,
		`{r.Billed, to.Billed || to.HumanOnly, "is counted as charged"},`,
	}
	if coreLacks("effect catalogue") { // Core's Loses before Rule.AssistantOnly (coreahead_test.go)
		lines = []string{
			"neverInARun := to.AlwaysAsk || to.HumanOnly",
			`{r.HumanOnly, to.HumanOnly, "a person's own act"},`,
			`{r.OnCard, to.OnCard || to.HumanOnly, "applied only by a person's tap on a card"},`,
			`{r.AlwaysAsk, to.AlwaysAsk, "asks before every call"},`,
			`{r.AsksInRun, to.AsksInRun || neverInARun, "asks before a build runs it"},`,
			`{r.Billed, to.Billed || to.HumanOnly, "is counted as charged"},`,
		}
	}
	for _, line := range lines {
		if !strings.Contains(flat, line) {
			t.Errorf("core's Rule.Loses no longer says %q — re-read effectRule.loses", line)
		}
	}
	// Spot checks of loses itself against the cases Core's comment names: outward -> money loses nothing, spend ->
	// money drops the charge, spend -> credential loses nothing.
	if l := ruleOf(EffectOutward).loses(ruleOf(EffectMoney)); len(l) != 0 {
		t.Errorf("outward -> money loses %v", l)
	}
	if l := ruleOf(EffectSpend).loses(ruleOf(EffectMoney)); strings.Join(l, ",") != "is counted as charged" {
		t.Errorf("spend -> money loses %v", l)
	}
	if l := ruleOf(EffectSpend).loses(ruleOf(EffectCredential)); len(l) != 0 {
		t.Errorf("spend -> credential loses %v", l)
	}
	// An ability that declares no effect is outward to Core (its agent/abilities.go).
	if !strings.Contains(coreSource(t, "internal", "agent", "abilities.go"), "if a.Effect == \"\" {\n\t\ta.Effect = module.EffectOutward") ||
		abilityRule(Ability{}) != ruleOf(EffectOutward) {
		t.Error("an ability with no effect is not outward, as Core reads it")
	}
}

// sign_in: a person's own act like credential, but on a field whose value stays visible — the settings that decide who
// can sign in (issuer, client id, preset, scopes/groups claim). Core's module.EffectSignIn: HumanOnly, AlwaysAsk.
func TestSignInIsAPersonsOwnActOnAVisibleField(t *testing.T) {
	if EffectSignIn != "sign_in" {
		t.Fatalf("EffectSignIn = %q", EffectSignIn)
	}
	if !EffectSignIn.Known() || !EffectSignIn.AlwaysAsks() {
		t.Error("sign_in is unknown to the SDK or does not ask before every call")
	}
	if r := ruleOf(EffectSignIn); r != ruleOf(EffectCredential) || !r.humanOnly {
		t.Errorf("sign_in's rule = %+v, want credential's (human only, always asks)", r)
	}
	// Allowed on a non-secret field, and written with always_ask; credential still needs a secret.
	raw, err := json.Marshal(SettingField{Key: "oidc_issuer", Effect: EffectSignIn})
	if err != nil || !strings.Contains(string(raw), `"always_ask":true`) || !strings.Contains(string(raw), `"effect":"sign_in"`) {
		t.Errorf("a non-secret sign_in field = %s, %v", raw, err)
	}
	if _, err := json.Marshal(SettingField{Key: "oidc_secret", Effect: EffectSignIn, Secret: true}); err != nil {
		t.Errorf("a secret sign_in field refused: %v", err)
	}
	if _, err := json.Marshal(SettingField{Key: "k", Effect: EffectCredential}); err == nil {
		t.Error("a non-secret credential field marshalled")
	}
	// Allowed on an ability; AlwaysAsk beside it is the same thing twice.
	if err := checkAbilityEffects([]Ability{{Name: "set_issuer", Effect: EffectSignIn, AlwaysAsk: true}}); err != nil {
		t.Errorf("sign_in on an ability refused: %v", err)
	}
	// It ranks with credential: nothing weaker may take it back, and no Undo may name it as an inverse.
	if l := ruleOf(EffectSignIn).loses(ruleOf(EffectRedirect)); strings.Join(l, ",") != "a person's own act" {
		t.Errorf("sign_in -> redirect loses %v", l)
	}
	if l := ruleOf(EffectSpend).loses(ruleOf(EffectSignIn)); len(l) != 0 {
		t.Errorf("spend -> sign_in loses %v", l)
	}
}

// policy: what the business holds its customers to — booking terms, a privacy notice, whether it takes bookings online
// (Core's module.EffectPolicy, the owner's 2026-11-22 rule). Saving one publishes it, but unlike publish it asks before
// every call: the way a settings field asks a person before an assistant or a connected app changes it.
func TestPolicyAsksBeforeEveryCallOnAVisibleField(t *testing.T) {
	if EffectPolicy != "policy" {
		t.Fatalf("EffectPolicy = %q", EffectPolicy)
	}
	if !EffectPolicy.Known() || !EffectPolicy.AlwaysAsks() {
		t.Error("policy is unknown to the SDK or does not ask before every call")
	}
	if r := ruleOf(EffectPolicy); r != ruleOf(EffectMoney) || r.humanOnly {
		t.Errorf("policy's rule = %+v, want money's (always asks, not a person's own act)", r)
	}
	// A settings field and a form field marshal with always_ask written beside it, no secret needed; AlwaysAsk set too
	// is the same thing twice.
	for _, f := range []SettingField{{Key: "terms", Effect: EffectPolicy}, {Key: "accepting", Effect: EffectPolicy, AlwaysAsk: true}} {
		raw, err := json.Marshal(f)
		if err != nil || !strings.Contains(string(raw), `"always_ask":true`) || !strings.Contains(string(raw), `"effect":"policy"`) {
			t.Errorf("a policy settings field = %s, %v", raw, err)
		}
	}
	if raw, err := json.Marshal(FormField{Key: "terms", Label: "Terms", Type: "textarea", Effect: EffectPolicy}); err != nil ||
		!strings.Contains(string(raw), `"effect":"policy"`) {
		t.Errorf("a policy form field = %s, %v", raw, err)
	}
	if err := checkAbilityEffects([]Ability{{Name: "set_terms", Effect: EffectPolicy}}); err != nil {
		t.Errorf("policy on an ability refused: %v", err)
	}
	// What the field before it could not say: always_ask beside publish is still refused.
	if _, err := json.Marshal(SettingField{Key: "terms", Effect: EffectPublish, AlwaysAsk: true}); err == nil {
		t.Error("always_ask beside publish marshalled")
	}
	// Moving a field from policy back to publish loses the question; publish -> policy loses nothing.
	if l := ruleOf(EffectPolicy).loses(ruleOf(EffectPublish)); strings.Join(l, ",") != "asks before every call" {
		t.Errorf("policy -> publish loses %v", l)
	}
	if l := ruleOf(EffectPublish).loses(ruleOf(EffectPolicy)); len(l) != 0 {
		t.Errorf("publish -> policy loses %v", l)
	}
}

// A FormField declares an Effect as a SettingField does (manifest key `effect`), held to the same rules: an effect
// Core does not know does not marshal, credential needs Secret, sign_in is allowed on a value that stays visible.
func TestAFormFieldsEffectIsHeldToASettingFieldsRules(t *testing.T) {
	raw, err := json.Marshal(FormField{Key: "issuer", Label: "Issuer", Type: "text", Effect: EffectSignIn})
	if err != nil || !strings.Contains(string(raw), `"effect":"sign_in"`) {
		t.Errorf("a non-secret sign_in form field = %s, %v", raw, err)
	}
	if _, err := json.Marshal(FormField{Key: "k", Type: "text", Effect: EffectCredential, Secret: true}); err != nil {
		t.Errorf("a secret credential form field refused: %v", err)
	}
	if _, err := json.Marshal(FormField{Key: "to", Type: "text", Effect: EffectRedirect}); err != nil {
		t.Errorf("a non-credential form field refused: %v", err)
	}
	_, err = json.Marshal(FormField{Key: "api_key", Type: "text", Effect: EffectCredential})
	if err == nil || !strings.Contains(err.Error(), `"api_key"`) || !strings.Contains(err.Error(), "secret") {
		t.Errorf("a credential form field without secret marshalled or did not say why: %v", err)
	}
	if _, err := json.Marshal(FormField{Key: "x", Type: "text", Effect: "refundd"}); err == nil {
		t.Error("a form field with an effect Core does not know marshalled")
	}
	if raw, err := json.Marshal(FormField{Key: "x", Type: "text"}); err != nil || strings.Contains(string(raw), "effect") {
		t.Errorf("an undeclared effect is written: %s, %v", raw, err)
	}
	// A repeater's sub-field is held to the same rule, and so is a whole form.
	sub := FormField{Key: "rows", Type: "repeater", Fields: []FormField{{Key: "k", Type: "text", Effect: EffectCredential}}}
	if _, err := json.Marshal(sub); err == nil {
		t.Error("a credential repeater sub-field without secret marshalled")
	}
	if _, err := json.Marshal(PageForm{Fields: []FormField{{Key: "k", Type: "text", Effect: EffectCredential}}}); err == nil {
		t.Error("a form holding a credential field without secret marshalled")
	}
}

// delete_permanent: a person's own act, as Core holds it (module.EffectDeletePermanent: HumanOnly, AlwaysAsk) — the
// owner's rule that the assistant and connected apps never delete for good. Still written with always_ask, so a Core
// that reads only always_ask asks all the same.
func TestDeletingForGoodIsAPersonsOwnAct(t *testing.T) {
	if r := ruleOf(EffectDeletePermanent); r != ruleOf(EffectCredential) || !r.humanOnly {
		t.Errorf("delete_permanent's rule = %+v, want a person's own act that always asks", r)
	}
	raw, err := json.Marshal(SettingField{Key: "keep_months", Effect: EffectDeletePermanent})
	if err != nil || !strings.Contains(string(raw), `"always_ask":true`) {
		t.Errorf("a delete_permanent field = %s, %v", raw, err)
	}
}

// Core's D1 as amended 2026-12-10: secret_on_card is Core's reading of a call that leaves a secret to the person's card,
// never a plugin's declaration — Core's validateEffect refuses it at install, so the SDK refuses it at Init and when a
// field marshals. A card-only change is undone only by something a person's tap applies too (Core's Rule.Loses).
func TestSecretOnCardIsNeverDeclaredAndOnCardIsKeptByAnInverse(t *testing.T) {
	src := coreSource(t, "internal", "plugin", "schema_abilities.go")
	if !strings.Contains(src, "case e == module.EffectSecretOnCard:") {
		t.Error("core's validateEffect no longer refuses a declared secret_on_card — re-read checkEffect")
	}
	if err := checkAbilityEffects([]Ability{{Name: "set_key", Effect: EffectSecretOnCard}}); err == nil ||
		!strings.Contains(err.Error(), "set_key") || !strings.Contains(err.Error(), "does not declare") {
		t.Errorf("an ability declaring secret_on_card: %v", err)
	}
	if _, err := json.Marshal(SettingField{Key: "api_key", Secret: true, Effect: EffectSecretOnCard}); err == nil {
		t.Error("a setting declaring secret_on_card marshalled")
	}
	if _, err := json.Marshal(FormField{Key: "api_key", Secret: true, Effect: EffectSecretOnCard}); err == nil {
		t.Error("a form field declaring secret_on_card marshalled")
	}
	for _, e := range []Effect{EffectUninstall, EffectUnrecoverable, EffectEndpoint} {
		if err := checkAbilityEffects([]Ability{{Name: "act", Effect: e}}); err != nil {
			t.Errorf("an ability declaring %q: %v", e, err)
		}
		if !e.AlwaysAsks() {
			t.Errorf("%q does not ask before every call", e)
		}
	}
	if l := ruleOf(EffectUnrecoverable).loses(ruleOf(EffectMoney)); strings.Join(l, ",") != "applied only by a person's tap on a card" {
		t.Errorf("unrecoverable -> money loses %v", l)
	}
	if l := ruleOf(EffectEndpoint).loses(ruleOf(EffectUnrecoverable)); len(l) != 0 {
		t.Errorf("endpoint -> unrecoverable loses %v", l)
	}
	if l := ruleOf(EffectUnrecoverable).loses(ruleOf(EffectCredential)); len(l) != 0 {
		t.Errorf("unrecoverable -> credential (a person's act) loses %v", l)
	}
}

// Core's own cards for its admin panel (D-120 A) are words the SDK knows and no plugin declares: Core's validateEffect
// refuses both at install (review of core #1105), so the SDK refuses them on an ability, a settings field and a form
// field. An inverse of a panel card must be one too, or a person's own act (Core's Rule.Loses).
func TestCoresPanelCardsAreNeverDeclared(t *testing.T) {
	src := coreSource(t, "internal", "plugin", "schema_abilities.go")
	if !strings.Contains(src, "case e == module.EffectPanelCard || e == module.EffectPanelSecretCard:") {
		t.Error("core's validateEffect no longer refuses a declared panel card — re-read checkEffect")
	}
	for _, e := range []Effect{EffectPanelCard, EffectPanelSecretCard} {
		if !e.Known() || !e.AlwaysAsks() {
			t.Errorf("%q: known %v, asks %v", e, e.Known(), e.AlwaysAsks())
		}
		_, setting := json.Marshal(SettingField{Key: "act", Secret: true, Effect: e})
		_, field := json.Marshal(FormField{Key: "act", Type: "text", Secret: true, Effect: e})
		for where, err := range map[string]error{
			"an ability": checkAbilityEffects([]Ability{{Name: "act", Effect: e}}), "a setting": setting, "a form field": field,
		} {
			if err == nil || !strings.Contains(err.Error(), `"act"`) || !strings.Contains(err.Error(), "Core's own card") {
				t.Errorf("%s declaring %q: %v", where, e, err)
			}
		}
	}
	if l := ruleOf(EffectPanelCard).loses(ruleOf(EffectUnrecoverable)); strings.Join(l, ",") != "confirmed only in this site's admin panel" {
		t.Errorf("panel_card -> unrecoverable loses %v", l)
	}
	if l := ruleOf(EffectPanelCard).loses(ruleOf(EffectDeletePermanent)); len(l) != 0 {
		t.Errorf("panel_card -> delete_permanent (a person's act) loses %v", l)
	}
}

// A row button's effect is held by a button's rules (Core's validateRowActionEffect, U5): one Core knows; not "none"
// beside always_ask; not Core's own panel card; not a value a person types (credential, sign_in, secret_on_card). RowAction.Validate says what Core
// refuses on a list or report page — the SDK on every page, since a button elsewhere is never pressed — and a RowAction
// that breaks it does not marshal. Core's function is read so the two cannot drift.
func TestARowButtonsEffectIsHeldToCoresButtonRules(t *testing.T) {
	src := strings.Join(strings.Fields(coreSource(t, "internal", "plugin", "schema_manifest.go")), " ")
	fn := from(t, src, "func validateRowActionEffect(a RowActionSpec, where string, add func(field, msg string)) {",
		"core's schema_manifest.go")
	fn = upTo(t, fn, "func validateReportActions", "core's validateRowActionEffect")
	for _, rule := range []string{
		`case a.Effect == "":`,
		`case !module.KnownEffect(e):`,
		`case e == module.EffectNone && a.AlwaysAsk:`,
		`case e == module.EffectPanelCard || e == module.EffectPanelSecretCard:`,
		`case e == module.EffectCredential || e == module.EffectSignIn || e == module.EffectSecretOnCard:`,
	} {
		if !strings.Contains(fn, rule) {
			t.Errorf("core's validateRowActionEffect no longer says %q — re-read RowAction.Validate against it", rule)
		}
	}
	if n := strings.Count(fn, "case "); n != 5 {
		t.Errorf("core's validateRowActionEffect has %d cases, RowAction.Validate mirrors 5 — re-read it", n)
	}

	for why, a := range map[string]RowAction{
		"an unknown effect":  {Key: "a", Effect: "refundd"},
		"none beside asking": {Key: "a", Effect: EffectNone, AlwaysAsk: true},
		"a credential":       {Key: "a", Effect: EffectCredential},
		"who may sign in":    {Key: "a", Effect: EffectSignIn},
		"a secret on a card": {Key: "a", Effect: EffectSecretOnCard},
		"a panel card":       {Key: "a", Effect: EffectPanelCard},
		"a panel secret":     {Key: "a", Effect: EffectPanelSecretCard},
	} {
		if err := a.Validate(); err == nil || !strings.Contains(err.Error(), `"a"`) {
			t.Errorf("%s: Validate = %v", why, err)
		}
		if _, err := json.Marshal(a); err == nil {
			t.Errorf("%s: marshalled", why)
		}
		if _, err := json.Marshal(AdminPage{Key: "p", Actions: []RowAction{a}}); err == nil {
			t.Errorf("%s: a page holding it marshalled", why)
		}
	}
	for _, a := range []RowAction{
		{Key: "a"}, {Key: "a", AlwaysAsk: true}, {Key: "a", Effect: EffectNone},
		{Key: "a", Effect: EffectMoney, AlwaysAsk: true}, {Key: "a", Effect: EffectOutward, AlwaysAsk: true},
		{Key: "a", Effect: EffectDeletePermanent}, {Key: "a", Effect: EffectUnrecoverable},
	} {
		if err := a.Validate(); err != nil {
			t.Errorf("%+v refused: %v", a, err)
		}
	}
	// The JSON is the manifest's, unchanged by the method.
	if b, err := json.Marshal(RowAction{Key: "k", Label: "l", Effect: EffectNone}); err != nil ||
		string(b) != `{"key":"k","label":"l","effect":"none"}` {
		t.Errorf("a row action wrote %s, %v", b, err)
	}
}

// THE CATALOGUE EFFECT (v0.92.0; the owner's 2026-12-18 rule, after Shopify's Sidekick): what buyers see or can buy on
// the live store, and no money. The assistant's and a connection's call asks before every call (AlwaysAsks), and only
// theirs (AssistantOnly): a person's own save and a run the person approved do not. Moving money to it loses the
// question on the person's own screen and the bar on runs — a loosening Core's update review names — and nothing else.
func TestTheCatalogueEffectAsksTheAssistantOnly(t *testing.T) {
	if EffectCatalogue != "catalogue" || !EffectCatalogue.Known() {
		t.Fatalf("EffectCatalogue = %q, known %v", EffectCatalogue, EffectCatalogue.Known())
	}
	if !EffectCatalogue.AlwaysAsks() || !EffectCatalogue.AssistantOnly() {
		t.Errorf("catalogue asks every call %v, the assistant only %v", EffectCatalogue.AlwaysAsks(), EffectCatalogue.AssistantOnly())
	}
	for _, e := range Effects() {
		if e != EffectCatalogue && e.AssistantOnly() {
			t.Errorf("%q asks the assistant only: only catalogue does", e)
		}
	}
	for _, c := range []struct {
		from, to Effect
		want     string
	}{
		{EffectMoney, EffectCatalogue, "asks the person on their own screen too, and never runs in a build or an automation"},
		{EffectPolicy, EffectCatalogue, "asks the person on their own screen too, and never runs in a build or an automation"},
		{EffectCatalogue, EffectMoney, ""},
		{EffectCatalogue, EffectPublish, "asks before every call"},
		{EffectCatalogue, EffectNone, "asks before every call"},
		{EffectOutward, EffectCatalogue, ""},
		{EffectMoney, EffectPublish, "asks before every call"},
	} {
		if got := strings.Join(ruleOf(c.from).loses(ruleOf(c.to)), ","); got != c.want {
			t.Errorf("%s -> %s loses %q, want %q", c.from, c.to, got, c.want)
		}
	}
	if err := checkAbilityEffects([]Ability{{Name: "set_stock", Effect: EffectCatalogue}}); err != nil {
		t.Errorf("an ability declaring catalogue: %v", err)
	}
	if raw, err := json.Marshal(SettingField{Key: "badges", Effect: EffectCatalogue}); err != nil ||
		!strings.Contains(string(raw), `"effect":"catalogue"`) || !strings.Contains(string(raw), `"always_ask":true`) {
		t.Errorf("a setting with catalogue: %s %v", raw, err)
	}
	if raw, err := json.Marshal(FormField{Key: "title", Label: "Title", Type: "text", Effect: EffectCatalogue}); err != nil ||
		!strings.Contains(string(raw), `"effect":"catalogue"`) {
		t.Errorf("a form field with catalogue: %s %v", raw, err)
	}
	if !slices.Contains(TrashRestoreEffects(), EffectCatalogue) {
		t.Error("putting back a catalogue record cannot say catalogue")
	}
}
