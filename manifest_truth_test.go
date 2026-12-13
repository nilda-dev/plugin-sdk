package nilda

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// M64–M76 (2026-09-23 plugin hunt): what PLUGIN_SDK.md tells an author a manifest may declare — each number
// held to the constant core's validators use, and each "Core does X" to the line in core that does it — so a
// bound Core changes cannot leave a sentence here that an author, or their agent, builds against.
func TestTheManifestRulesTheDocsNameAreCores(t *testing.T) {
	read := func(parts ...string) string { return coreSource(t, append([]string{"internal"}, parts...)...) }
	// num reads `name = N` or `name = N << S` from one of core's files.
	num := func(src, file, name string) int {
		m := regexp.MustCompile(`\b` + name + `\s*=\s*([0-9]+)(?:\s*<<\s*([0-9]+))?\b`).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("core's %s no longer declares %s as a number — repoint this guard", file, name)
		}
		n, _ := strconv.Atoi(m[1])
		if m[2] != "" {
			s, _ := strconv.Atoi(m[2])
			n <<= s
		}
		return n
	}
	widgets := read("plugin", "widgets.go")
	network := read("plugin", "schema_network.go")
	formAction := read("plugin", "schema_formaction.go")
	tables := read("plugin", "schema_tables.go")
	taxonomies := read("plugin", "schema_taxonomies.go")
	contentTypes := read("plugin", "schema_contenttypes.go")
	n := func(src, file, name string) string { return strconv.Itoa(num(src, file, name)) }

	doc := strings.Join(strings.Fields(readText(t, "docs/PLUGIN_SDK.md")), " ")
	if b := num(widgets, "widgets.go", "maxWidgetDescribeBytes"); b != 1<<20 {
		t.Errorf("core bounds a describe answer at %d bytes; the docs say 1 MiB", b)
	}
	wants := []string{
		"at most " + n(widgets, "widgets.go", "maxWidgetFieldsTotal") + " fields — counted at every level",
		"at most " + n(widgets, "widgets.go", "maxWidgetChoices") + " choices and " + n(widgets, "widgets.go", "maxWidgetRows") + " rows in any one field",
		"external hosts the plugin may reach — at most " + n(network, "schema_network.go", "maxNetworkHosts"),
		"`form_action` lists at most " + n(formAction, "schema_formaction.go", "maxFormActionOrigins") + " https origins",
		n(tables, "schema_tables.go", "maxIndexesPerTable") + " indexes a table and " + n(tables, "schema_tables.go", "maxIndexColumns") + " columns an index",
		"at most " + n(contentTypes, "schema_contenttypes.go", "maxPluginContentTypes") + " content types of at most " +
			n(contentTypes, "schema_contenttypes.go", "maxPluginContentTypeFields") + " fields each, and " +
			n(taxonomies, "schema_taxonomies.go", "maxPluginTaxonomies") + " taxonomies, each attached to between 1 and " +
			n(taxonomies, "schema_taxonomies.go", "maxTaxonomyAppliesTo") + " content types",
	}
	for _, want := range wants {
		if !strings.Contains(doc, want) {
			t.Errorf("PLUGIN_SDK.md does not say %q, which is Core's bound", want)
		}
	}

	// Bounds written as a literal where Core checks them.
	for _, c := range []struct{ doc, core, file string }{
		{"at most 128 tables, 64 columns a table", "maxTablesPerPlugin = 128", "schema_tables.go"},
		{"a taxonomy key at most 60", "len(s) > 60", "schema_contenttypes.go"},
	} {
		src := map[string]string{"schema_tables.go": tables, "schema_contenttypes.go": contentTypes}[c.file]
		if !strings.Contains(src, c.core) || !strings.Contains(doc, c.doc) {
			t.Errorf("the docs' %q is not held by core's %s check %q", c.doc, c.file, c.core)
		}
	}
	if !strings.Contains(tables, "len(t.Columns) > 64") {
		t.Error("core's schema_tables.go no longer bounds a table's columns at 64 — re-read the docs' limit")
	}
	// A content type key is bounded by the content-type registry's own pattern, not the manifest's.
	m := regexp.MustCompile(`reTypeKey\s*=\s*regexp\.MustCompile\(` + "`" + `\^\[a-z\]\[a-z0-9_\]\{0,([0-9]+)\}\$` + "`").
		FindStringSubmatch(read("contenttype", "registry.go"))
	if m == nil {
		t.Fatal("core's contenttype reTypeKey is no longer `^[a-z][a-z0-9_]{0,N}$` — repoint this guard")
	}
	if max, _ := strconv.Atoi(m[1]); !strings.Contains(doc, "A content type key is at most "+strconv.Itoa(max+1)+" characters") {
		t.Errorf("the docs do not say a content type key is at most %d characters, which is the registry's bound", max+1)
	}
	// Every prefix the route paragraph names as Core's is one Core reserves.
	manifest := read("plugin", "schema_manifest.go")
	for _, p := range []string{"/api", "/admin", "/feed", "/themes", "/privacy", "/category"} {
		if !strings.Contains(manifest, `"`+p+`": true`) || !strings.Contains(doc, "`"+p+"`") {
			t.Errorf("the route paragraph names %s as Core's, and core's reservedRoutePrefixes does not reserve it", p)
		}
	}
	for _, name := range []string{"tableoid", "xmin", "cmin", "xmax", "cmax", "ctid"} {
		if !strings.Contains(tables, `"`+name+`": true`) || !strings.Contains(doc, "`"+name+"`") {
			t.Errorf("the system column %s is not both refused by core and named by the docs", name)
		}
	}

	// What the docs say Core DOES, held to the line that does it.
	for _, c := range []struct{ claim, file, line string }{
		{"Core refuses a manifest that declares `render.assets` without it", "plugin/schema_manifest.go", "seen[CapRenderAssets] && !hasRoute"},
		{"builds an index `CONCURRENTLY`", "plugin/tables.go", "INDEX CONCURRENTLY IF NOT EXISTS"},
		{"Core adds only the columns a table does not have yet", "plugin/tables.go", "c.PrimaryKey || have[c.Name]"},
		{"`1.09.0` is refused", "plugin/schema_semver.go", "len(p) > 1 && p[0] == '0'"},
		{"the owner is told which fields were ignored, by path at any depth", "plugin/handlers.go", `body["unknown_manifest_fields"]`},
		// The refusal's words, and — each — the call that makes it on the path the sentence names: the enable's
		// (conn) and the update's dry run (tx, inside CheckTables, held below). The words alone stayed green with
		// either call deleted.
		{"an update that marks a different column `primary_key` is refused before anything", "plugin/datastore.go", "neither an update nor a reinstall can change"},
		{"as is switching on a reinstall over the tables an earlier install left (the install itself succeeds; its first enable is refused)",
			"plugin/datastore.go", "if err := refusePrimaryKeyChange(ctx, conn, slug, t); err != nil {"},
		{"Core refuses one it answers on itself", "plugin/schema_manifest.go", `" is reserved by Core"`},
		// form_action (Core #1142): a gateway's only, and a new origin in an update is the owner's to approve again.
		{"`form_action` without `payment_gateway` is refused", "plugin/schema_manifest.go",
			"if len(m.FormAction) > 0 && !contains(m.Capabilities, CapPaymentGateway) {"},
		{"An update that adds an origin waits for the owner to approve it", "plugin/schema_updateaccess.go",
			"for _, o := range notIn(man.FormAction, old.FormAction) {"},
		// The language rule: the refusal in Validate, and the whole-segment comparison it asks. Since core's
		// c4e745bb1 (2026-09-29) Validate refuses through RoutePrefixReserved — the answer archtest holds to
		// Core's router — so the claim is held to the call AND to that function counting a language's code, and
		// to the refusal naming the language, which is what `nilda plugin check` shows the author.
		{"and any language's code (`/fa`, `/en`, `/pt`)", "plugin/schema_manifest.go", "case hasRoute && RoutePrefixReserved(m.RoutePrefix):"},
		{"and any language's code (`/fa`, `/en`, `/pt`)", "plugin/schema_manifest.go",
			`func RoutePrefixReserved(p string) bool { return reservedRoutePrefixes[p] || prefixLanguage(p) != "" }`},
		{"and any language's code (`/fa`, `/en`, `/pt`)", "plugin/schema_manifest.go",
			`if lang := prefixLanguage(m.RoutePrefix); lang != "" && !reservedRoutePrefixes[m.RoutePrefix] {`},
		{"The code is the WHOLE prefix, as the site matches it: `/my-account` or `/to-do` is yours", "plugin/schema_manifest.go",
			"if l, ok := i18n.Language(seg); ok && l.Code == seg {"},
		{"The " + n(tables, "schema_tables.go", "maxIndexesPerTable") + " counts every index Core builds on the table", "plugin/schema_tables.go", "len(tableIndexes(t)); n > maxIndexesPerTable"},
		{"and the one a list page's `order_by` adds", "plugin/schema_manifest.go", "range TablesWithListIndexes(m.Tables, m.AdminPages)"},
		// The refusal, not the line that fills the map it reads.
		{"no table the name Postgres gives another's primary key", "plugin/schema_tables.go", "if owner, clash := pkeyPaths[t.Name]; clash {"},
		{"A plain-number default must fit its column", "plugin/schema_tables.go", "return numberFits(def, typ)"},
		{"a plain number fits `int`, `bigint` and `numeric` within its range (below)", "plugin/schema_tables.go", "return numberFits(def, typ)"},
		// The range the guide writes out, and "rounded first": the int bounds and the round-half-away step.
		{"`int` holds −2,147,483,648 to 2,147,483,647, rounded first", "plugin/schema_tables.go",
			`case "int": lo, hi = big.NewInt(math.MinInt32), big.NewInt(math.MaxInt32)`},
		{"`int` holds −2,147,483,648 to 2,147,483,647, rounded first", "plugin/schema_tables.go",
			"if new(big.Int).Lsh(rem, 1).Cmp(r.Denom()) >= 0 { whole.Add(whole, big.NewInt(1)) }"},
	} {
		if !strings.Contains(doc, c.claim) {
			t.Errorf("PLUGIN_SDK.md no longer says %q", c.claim)
		}
		if !strings.Contains(strings.Join(strings.Fields(read(strings.Split(c.file, "/")...)), " "), c.line) {
			t.Errorf("core's %s no longer has %q, which the docs' %q describes", c.file, c.line, c.claim)
		}
	}

	// "An update whose new unique column or index would put two existing rows on one value … is refused before
	// anything changes" — held to the CALL in the update's dry run, not to the function existing: a
	// refuseSharedValues nothing calls refuses nothing, and this guard used to pass on the declaration alone.
	datastore := read("plugin", "datastore.go")
	start := strings.Index(datastore, "func (p *Provisioner) CheckTables(")
	if start < 0 {
		t.Fatal("core's datastore.go no longer declares Provisioner.CheckTables, the update's dry run — repoint this guard")
	}
	check := datastore[start:]
	end := strings.Index(check, "\n}\n")
	if end < 0 {
		t.Fatal("core's CheckTables no longer ends where this guard can find it — repoint this guard")
	}
	check = check[:end]
	if !strings.Contains(check, "if err := refuseSharedValues(ctx, tx, slug, t, cols); err != nil {") {
		t.Error("core's CheckTables no longer refuses a unique column or index the existing rows cannot take — " +
			"re-read the docs' \"would put two existing rows on one value\"")
	}
	if !strings.Contains(check, "if err := refusePrimaryKeyChange(ctx, tx, slug, t); err != nil {") {
		t.Error("core's CheckTables no longer refuses an update that moves a primary key — re-read the docs' " +
			"\"an update that marks a different column `primary_key` is refused before anything changes\"")
	}
	// …and the update runs that dry run: a CheckTables nothing calls refuses nothing.
	if !strings.Contains(read("plugin", "lifecycle.go"), "if err := m.svc.CheckTables(ctx, man.Key, TablesWithListIndexes(man.Tables, man.AdminPages)); err != nil {") {
		t.Error("core's update no longer runs CheckTables before it changes anything — re-read the docs' \"refused before anything changes\"")
	}
	if !strings.Contains(doc, "would put two existing rows on one value") {
		t.Error("PLUGIN_SDK.md no longer says an update \"would put two existing rows on one value\" is refused")
	}

	// The "/" editor commands a manifest may declare, and what install refuses of them.
	// The label bound itself lives in schema_validation.go since Core's checks became one problems list (2026-10-16).
	manifestSrc := read("plugin", "schema_manifest.go") + read("plugin", "schema_validation.go")
	for _, line := range []string{
		`tooMany("editor_commands", len(m.EditorCommands), maxEditorCommands, "editor commands")`,
		`tooLong("editor_commands["+strconv.Itoa(i)+"].label", c.Label)`,
		"if utf8.RuneCountInString(s) > maxDeclaredLabelLen {",
		// Core's f6609f820 (2026-10-30): valid JSON is not enough — `null`, a number or a bare list inserts nothing.
		"if !editorNodesShape(c.Content) {",
		"Nodes *[]json.RawMessage `json:\"nodes\"`",
		"return json.Unmarshal(raw, &c) == nil && c.Nodes != nil",
		`tooMany(where+".keywords", len(c.Keywords), maxCommandKeywords, "keywords")`,
		`tooLong(where+".keywords["+strconv.Itoa(k)+"]", kw)`,
	} {
		if !strings.Contains(manifestSrc, line) {
			t.Errorf("core's schema_manifest.go no longer has %q — re-read the docs' editor_commands section", line)
		}
	}
	for _, want := range []string{
		"Core refuses at install more than " + n(manifestSrc, "schema_manifest.go", "maxEditorCommands") + " commands",
		"one longer than " + n(manifestSrc, "schema_manifest.go", "maxDeclaredLabelLen") + " characters",
		"more than " + n(manifestSrc, "schema_manifest.go", "maxCommandKeywords") + " keywords",
		"a `content` that is not a JSON object with a `nodes` list",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("PLUGIN_SDK.md does not say %q, which is Core's bound", want)
		}
	}
}

// v0.43.0 (Core's M3 "The mail door"): the bounds the guide gives a plugin's "email_templates" are the ones Core's
// validator and mail store hold it to.
func TestTheMailTemplateBoundsTheDocsNameAreCores(t *testing.T) {
	schema := coreSource(t, "internal", "plugin", "schema_emailtemplates.go")
	check := coreSource(t, "internal", "email", "check.go")
	for _, c := range []struct{ src, core, doc string }{
		{schema, "maxEmailTemplates = 128", "at most 128 templates"},
		{schema, "maxEmailVariables = 64", "at most 64 variables a template"},
		{check, "MaxSubjectRunes = 200", "a subject at most 200 characters"},
		{check, "MaxBodyBytes    = 32 << 10", "a text or HTML part at most 32 KB"},
		{schema, "`^[a-z][a-z0-9_]{0,47}$`", "lowercase letters, digits and underscores, at most 48 characters"},
	} {
		doc := strings.Join(strings.Fields(readText(t, "docs/PLUGIN_SDK.md")), " ")
		if !strings.Contains(c.src, c.core) {
			t.Errorf("core no longer says %q — re-read the guide's mail template bounds", c.core)
		}
		if !strings.Contains(doc, c.doc) {
			t.Errorf("PLUGIN_SDK.md does not say %q, which is Core's bound", c.doc)
		}
	}
}

// v0.43.0 (Core's M3 card A9): the bound the guide gives a plugin's "emits" is the one Core's validator holds.
func TestTheEmitsBoundTheDocsNameIsCores(t *testing.T) {
	schema := coreSource(t, "internal", "plugin", "schema_emits.go")
	doc := strings.Join(strings.Fields(readText(t, "docs/PLUGIN_SDK.md")), " ")
	if !strings.Contains(schema, "maxEmitDecls = 128") {
		t.Error("core no longer bounds emits at 128 — re-read the guide")
	}
	if !strings.Contains(doc, "at most 128 events") {
		t.Error("PLUGIN_SDK.md does not say a plugin declares at most 128 events, which is Core's bound")
	}
}
