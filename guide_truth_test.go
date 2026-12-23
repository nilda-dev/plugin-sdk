package nilda

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// M78 (2026-09-23 plugin hunt): the numbers and names the guides give an author, held to the Core source
// they describe — the time budgets, the batch cap, the translation and field-choice bounds, the storefront
// widgets, and which name is an event rather than a hook. Each was stale or missing, and each read true.
func TestTheGuidesNumbersAndNamesAreCores(t *testing.T) {
	core := func(parts ...string) string { return coreSource(t, parts...) }
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	guide := flat(readText(t, "docs/PLUGIN_SDK.md"))
	plugins := flat(readText(t, "docs/PLUGINS.md"))
	has := func(src, file, want string) {
		t.Helper()
		if !strings.Contains(src, want) {
			t.Errorf("core's %s no longer has %q — re-read what the guides say about it", file, want)
		}
	}
	says := func(doc, name, want string) {
		t.Helper()
		if !strings.Contains(doc, want) {
			t.Errorf("%s does not say %q", name, want)
		}
	}

	// The budgets a hook runs inside.
	has(core("pkg", "config", "config.go"), "pkg/config/config.go", `parseDuration("PLUGIN_CALL_TIMEOUT", 5*time.Second)`)
	budget := core("internal", "plugin", "pagebudget", "pagebudget.go")
	has(budget, "internal/plugin/pagebudget/pagebudget.go", "const PublicPage = 1500 * time.Millisecond")
	has(budget, "internal/plugin/pagebudget/pagebudget.go", "const ExtensionPoint = 10 * time.Second")
	// "Every subscriber of one hook shares ten seconds" is true only while the hook fan-outs spend ExtensionPoint:
	// the budget is dispatchBudget, it is set from ExtensionPoint, and each fan-out — a filter and an action in
	// hooks.go — opens it. An event has none: it is stored and delivered to each subscriber on its own (D10).
	hooks := core("internal", "plugin", "hooks.go")
	has(hooks, "internal/plugin/hooks.go", "var dispatchBudget = pagebudget.ExtensionPoint")
	// Each fan-out by its own function, so a third one that is true to the guide passes and one moved elsewhere
	// does not (a count held two per file, whichever two they were).
	events := core("internal", "plugin", "events.go")
	for _, fn := range []struct{ file, src, decl string }{
		{"hooks.go", hooks, "func (d *Dispatcher) Filter(ctx context.Context, hook string, payload []byte) []byte {"},
		{"hooks.go", hooks, "func (d *Dispatcher) Action(ctx context.Context, hook string, payload []byte) {"},
	} {
		start := strings.Index(fn.src, fn.decl)
		if start < 0 {
			t.Errorf("core's internal/plugin/%s no longer declares %q — repoint this guard", fn.file, fn.decl)
			continue
		}
		body := fn.src[start:]
		if end := strings.Index(body, "\n}\n"); end >= 0 {
			body = body[:end]
		}
		if !strings.Contains(body, "context.WithTimeout(ctx, dispatchBudget)") {
			t.Errorf("core's %s no longer opens dispatchBudget — re-read the guide's ten seconds for every subscriber "+
				"of one hook", fn.decl)
		}
	}
	// And an event's two entry points store it rather than call anybody (eventdelivery.go's publish).
	for _, decl := range []string{
		"func (d *Dispatcher) OnEvent(ctx context.Context, eventType string, data map[string]any) {",
		"func (d *Dispatcher) EmitFromPlugin(ctx context.Context, fromKey, eventType string, dataJSON []byte) error {",
	} {
		body := from(t, events, decl, "core's internal/plugin/events.go")
		if end := strings.Index(body, "\n}\n"); end >= 0 {
			body = body[:end]
		}
		if !strings.Contains(body, "d.publish(ctx, ce,") {
			t.Errorf("core's %s no longer stores the event for its subscribers — re-read the guide's \"An event is kept until it is delivered\"", decl)
		}
	}
	// And the two calls the guide says get more than PLUGIN_CALL_TIMEOUT — each wired from the operator's
	// setting to the call that spends it.
	host := core("internal", "plugin", "host.go")
	has(host, "internal/plugin/host.go", "initCtx, cancel := context.WithTimeout(ctx, r.host.cfg.InitTimeout)")
	has(host, "internal/plugin/host.go", "context.WithTimeout(ctx, hookBudget(hook, h.cfg.CallTimeout))")
	has(core("cmd", "server", "main.go"), "cmd/server/main.go", "InitTimeout: a.cfg.PluginInitTimeout,")
	has(core("pkg", "config", "config.go"), "pkg/config/config.go", `parseDuration("PLUGIN_INIT_TIMEOUT", 30*time.Second)`)
	says(guide, "PLUGIN_SDK.md", "`Init` has `PLUGIN_INIT_TIMEOUT` (30 seconds by default)")
	gateway := regexp.MustCompile(`const PaymentHookBudget = ([0-9]+) \* time\.Second`).FindStringSubmatch(core("internal", "plugin", "payments.go"))
	if gateway == nil {
		t.Fatal("core's internal/plugin/payments.go no longer declares PaymentHookBudget in seconds — repoint this guard")
	}
	says(guide, "PLUGIN_SDK.md", "a payment gateway's four hooks (describe, start, refund, sync) have at most "+gateway[1]+" seconds or `PLUGIN_CALL_TIMEOUT`, whichever is longer — less when the request that asked has less left")
	says(guide, "PLUGIN_SDK.md", "`PLUGIN_CALL_TIMEOUT` (5 seconds by default); every subscriber of one hook shares ten seconds (an event is delivered to each subscriber on its own, a call each attempt)")
	says(guide, "PLUGIN_SDK.md", "shares 1.5 seconds")
	says(plugins, "PLUGINS.md", "5 s a call (PLUGIN_CALL_TIMEOUT), 10 s for every subscriber of one hook together, 1.5 s for everything one public page asks of plugins")

	// The batch cap.
	has(core("pkg", "config", "config.go"), "pkg/config/config.go", `parseInt32("API_BATCH_MAX", 50)`)
	says(guide, "PLUGIN_SDK.md", "up to 50 a request (Core's API_BATCH_MAX)")

	// Translation bounds.
	manifest := core("internal", "plugin", "schema_manifest.go")
	// Core's f6609f820 (2026-10-30): one string's bound is the longest text a page declares — its help — and is
	// counted in characters (it was 400, counted with len(), so in bytes). A language's strings were 1500 until Core raised
	// them to 3000 on 2026-11-21.
	for _, c := range []string{"maxTranslationLocales = 12", "maxTranslationStrings = 3000", "maxTranslationLen     = maxDeclaredHelpLen",
		"maxDeclaredHelpLen = 500", "maxTranslationLocaleBytes = 768 << 10", "maxTranslationBytes = 3 << 20"} {
		has(manifest, "internal/plugin/schema_manifest.go", c)
	}
	has(manifest, "internal/plugin/schema_manifest.go",
		"if utf8.RuneCountInString(src) > maxTranslationLen || utf8.RuneCountInString(translated) > maxTranslationLen {")
	// …while a language's and the whole block's bounds are still len() of the bytes, and an admin receives one language.
	has(manifest, "internal/plugin/schema_manifest.go", "size += len(src) + len(translated)")
	has(coreSource(t, "internal", "plugin", "adminpages.go"), "internal/plugin/adminpages.go",
		"sec.Translations = map[string]map[string]string{locale: table}")
	says(guide, "PLUGIN_SDK.md", "12 languages, 3000 strings each, 500 characters a string, source")
	says(guide, "PLUGIN_SDK.md", "768 KiB a language, and 3 MiB for all of them together as stored")
	says(guide, "PLUGIN_SDK.md", "The string bound is counted in characters, not bytes")

	// A field type's choices.
	fields := core("internal", "plugin", "fields.go")
	for _, c := range []string{"maxChoicesBytes       = 1 << 20", "maxFieldChoices       = 2000", "maxChoiceLen          = 200"} {
		has(fields, "internal/plugin/fields.go", c)
	}
	says(guide, "PLUGIN_SDK.md", "Nilda keeps the first 2,000 and cuts each value and label to 200 characters")
	says(guide, "PLUGIN_SDK.md", "an answer over 1 MiB is refused, not trimmed")

	// The storefront widgets: exactly the labels Core registers, each named once.
	widgets := core("internal", "pagebuilder", "commercewidgets.go")
	var labels []string
	for _, m := range regexp.MustCompile(`Type: "[a-z_]+", Label: "([^"]+)", Category: "(?:dynamic|navigation|commerce)"`).FindAllStringSubmatch(widgets, -1) {
		labels = append(labels, m[1])
	}
	for _, m := range regexp.MustCompile(`registerCommerce(?:Product|Members)?Shell\("[a-z_]+", "([^"]+)"`).FindAllStringSubmatch(widgets, -1) {
		labels = append(labels, m[1])
	}
	if len(labels) != 9 {
		t.Fatalf("core registers %d storefront widgets (%v); the guide says nine — count them again", len(labels), labels)
	}
	list := regexp.MustCompile(`Nilda ships nine storefront widgets — ([^—]+) — and no commerce code at all`).FindStringSubmatch(guide)
	if list == nil {
		t.Fatal("PLUGIN_SDK.md no longer lists the storefront widgets in the sentence this guard reads")
	}
	named := map[string]int{}
	for _, n := range strings.Split(list[1], ",") {
		named[strings.TrimSpace(n)]++
	}
	for _, l := range labels {
		if named[l] != 1 {
			t.Errorf("the guide names Core's widget %q %d times, want once: %q", l, named[l], list[1])
		}
		delete(named, l)
	}
	for extra := range named {
		t.Errorf("the guide names a storefront widget Core does not register: %q", extra)
	}

	// The class a theme styles the product grid by is the one Core's Products widget renders — the class, not the
	// whole template, so a markup change that keeps it does not fail here. Said in the guide and in commerce.go.
	has(widgets, "internal/pagebuilder/commercewidgets.go", `class="pb-product-loop `)
	says(guide, "PLUGIN_SDK.md", "a theme that styles `.pb-product-loop` styles yours")
	says(flat(strings.ReplaceAll(readText(t, "commerce.go"), "\n//", "\n")), "commerce.go", "A theme that styles `.pb-product-loop` styles yours.")

	// The widget field vocabulary's size, as the guide writes it, is FieldTypes()'s.
	says(guide, "PLUGIN_SDK.md", "`WidgetField.Type` accepts **"+strconv.Itoa(len(FieldTypes()))+" types**")

	// content.published is an EVENT: the admin_page example receives it as one.
	has(core("internal", "events", "events.go"), "internal/events/events.go", `ContentPublished   Type = "content.published"`)
	if strings.Contains(core("internal", "plugin", "hookcatalog.go"), `"content.published"`) {
		t.Error("core's hook catalogue names content.published — the admin_page example's comment says it is not a hook")
	}
	says(guide, "PLUGIN_SDK.md", `return nilda.InitResult{Events: []string{"content.published"}}, nil`)
	if strings.Contains(guide, `Hooks: []string{"content.published"}`) {
		t.Error("PLUGIN_SDK.md subscribes to content.published as a hook, which Core never sends")
	}
}
