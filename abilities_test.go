package nilda

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestObjectSchemaBuildsAValidJSONSchemaObject(t *testing.T) {
	raw := ObjectSchema(map[string]any{
		"title": map[string]any{"type": "string"},
		"price": map[string]any{"type": "number"},
	}, "title")

	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	// Core REFUSES an ability whose schema is not an object, so this is the shape that decides whether a
	// plugin's ability appears at all.
	if got["type"] != "object" {
		t.Fatalf(`type = %v, want "object"`, got["type"])
	}
	props, ok := got["properties"].(map[string]any)
	if !ok || len(props) != 2 {
		t.Fatalf("properties lost: %v", got["properties"])
	}
	req, ok := got["required"].([]any)
	if !ok || len(req) != 1 || req[0] != "title" {
		t.Fatalf("required lost: %v", got["required"])
	}
}

func TestObjectSchemaWithNoPropertiesIsStillAnObject(t *testing.T) {
	var got map[string]any
	if err := json.Unmarshal(ObjectSchema(nil), &got); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if got["type"] != "object" {
		t.Fatal("an argument-less ability must still declare an object schema")
	}
	if _, ok := got["properties"]; !ok {
		t.Fatal("properties must be present, even when empty")
	}
}

// The point of Ability.Run: declaring an ability and then forgetting to route its hook would be a plugin
// that advertises an action and fails every time an agent tries it.
func TestDeclaredRunIsDispatchedWithoutTheAuthorRoutingIt(t *testing.T) {
	var gotArgs string
	runners := abilityRunners([]Ability{{
		Name: "create_product",
		Run: func(_ context.Context, args json.RawMessage) (any, error) {
			gotArgs = string(args)
			return map[string]any{"id": "p1"}, nil
		},
	}})

	out, handled, err := dispatchAbility(context.Background(), runners,
		AbilityHook("create_product"), []byte(`{"title":"Mug"}`))
	if !handled {
		t.Fatal("an ability hook must be handled by the SDK, not passed through")
	}
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if gotArgs != `{"title":"Mug"}` {
		t.Fatalf("arguments were not passed through: %q", gotArgs)
	}
	if !strings.Contains(string(out), `"id":"p1"`) {
		t.Fatalf("result was not returned: %s", out)
	}
}

// Everything that is NOT an ability must still reach the author's own HandleHook.
func TestOrdinaryHooksArePassedThrough(t *testing.T) {
	_, handled, err := dispatchAbility(context.Background(), abilityRunners(nil), "content.saved", []byte(`{}`))
	if handled || err != nil {
		t.Fatalf("an ordinary hook must pass through untouched (handled=%v err=%v)", handled, err)
	}
}

// An `ability:` hook the author did not give a Run to falls THROUGH to their HandleHook. That is the
// documented way to handle abilities yourself, it is the only reason `AbilityHook` is exported, and it is
// what makes `Ability.Run` genuinely optional.
//
// This asserted the opposite until 2026-08-06 — handled=true with "no runner for ability" — which made the
// documented pattern fail at runtime with an error naming the author's own ability. The reserved-namespace
// worry it was written for cannot happen: Core dispatches `ability:<name>` only for abilities this plugin
// declared at Init, so the only names that arrive are the author's.
func TestAnAbilityWithNoRunReachesTheAuthorsHandleHook(t *testing.T) {
	out, handled, err := dispatchAbility(context.Background(), abilityRunners(nil), AbilityHook("manual"), nil)
	if handled {
		t.Fatal("an ability declared without a Run must reach the author's HandleHook")
	}
	if err != nil || out != nil {
		t.Fatalf("a fall-through answers nothing: out=%s err=%v", out, err)
	}
}

// An ability that returns nothing is a success, not an empty response the agent has to guess about.
func TestNilResultBecomesAnExplicitOK(t *testing.T) {
	runners := abilityRunners([]Ability{{
		Name: "reindex",
		Run:  func(context.Context, json.RawMessage) (any, error) { return nil, nil },
	}})
	out, handled, err := dispatchAbility(context.Background(), runners, AbilityHook("reindex"), nil)
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	if string(out) != `{"ok":true}` {
		t.Fatalf("got %s, want an explicit ok", out)
	}
}

// An ability with no Run is a legitimate choice — the author handles it in HandleHook — so it must not be
// indexed as a runner.
func TestAbilityWithoutRunIsNotIndexed(t *testing.T) {
	runners := abilityRunners([]Ability{{Name: "manual"}})
	if _, ok := runners["manual"]; ok {
		t.Fatal("an ability with no Run must not be registered as a runner")
	}
}

// M5 (2026-09-23 plugin hunt): two abilities with one name. Core offered the agent the FIRST declaration while
// the runner map kept the LAST one's Run, so the model read one action and a different one ran. Serve now
// refuses the duplicate at Init; the runner map agrees with Core in case anything ever bypasses that.
func TestTwoAbilitiesWithOneNameAreRefused(t *testing.T) {
	first := func(context.Context, json.RawMessage) (any, error) { return "first", nil }
	second := func(context.Context, json.RawMessage) (any, error) { return "second", nil }
	list := []Ability{{Name: "refund", Run: first}, {Name: "report"}, {Name: "refund", Run: second}}
	if err := duplicateAbility(list); err == nil || !strings.Contains(err.Error(), `"refund"`) {
		t.Fatalf("a duplicated ability name was not refused by name: %v", err)
	}
	if err := duplicateAbility(list[:2]); err != nil {
		t.Fatalf("distinct names were refused: %v", err)
	}
	got, err := abilityRunners(list)["refund"](context.Background(), nil)
	if err != nil || got != "first" {
		t.Fatalf("the runner for a duplicated name is %v — Core offers the FIRST declaration, so it must run", got)
	}
	// And the Init that Core calls is the one that refuses it. pluginServer.Init needs a live broker, so the
	// call site is read rather than driven.
	src, err := os.ReadFile("serve.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "duplicateAbility(res.Abilities)") {
		t.Fatal("serve.go's Init no longer refuses duplicated ability names")
	}
}

// M3 (2026-09-23 plugin hunt): the SDK's Class vocabulary is Core's, name for name. `analyze` was added to
// Core's risk classes and never to this list, so an author had no constant for it and a typo'd string became
// the most restricted class without a word.
//
// Both sides are READ, never typed here: Core's from its catalog.go, the SDK's from every constant of type
// Class this package declares. A hand-written SDK list would agree with itself — a class added to the SDK
// alone, or to Core alone and to this test, would pass.
// "On a hosted site without the AI-execution plan, the site's assistant runs only `read` abilities", and every class on a
// self-hosted install — held to Core's gate: every tool enter()s through enterSpec and its policyGate, which refuses a
// class that mutates() unless AIExecuteOpen (self-hosted, or the plan on a hosted site; D-96), and
// mutates() is every class ranked above read; a plugin's ability is run through enter() like a Core tool.
func TestTheGuideSaysAHostedSiteWithoutThePlanRunsOnlyReadAbilities(t *testing.T) {
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	guard := flat(coreSource(t, "internal", "agent", "guardrails.go"))
	for _, want := range []string{
		// enter hands the spec it found to enterSpec (Core's C4 split it out for find_tools over MCP), and enterSpec
		// is where the policy gate refuses.
		"return owner, s.enterSpec(ctx, spec)",
		"if r, blocked := s.policyGate(ctx, pol, spec); blocked { return r }",
		// Core now lets a PERSON's press of Undo through the line (aichanges.go's withPersonsUndo): they put back by hand what an
		// agent did. That is not the assistant running an ability — the mark is set by RunUndo alone, on an unexported
		// key, and the inverse it runs is one of Core's own tools (toolCreates), never a plugin's.
		// And a canvas edit (canvasedit.go, D-113: the builder's AI bar is free): a Core verb that declares
		// module.Tool.CanvasEdit, called from the page builder on the panel's transport. Only the module-tool wrapper
		// marks it — held below — so a plugin's ability never carries the mark.
		// The line itself is planStops, asked by the gate and by a level card before a person is sent one (Core 4ef880c7e).
		"if planStops(ctx, spec.Class) { r := aiExecuteRefusal(toolName, spec.Class, inApp) return &r, true }",
		"func planStops(ctx context.Context, class Class) bool { return class.mutates() && !license.AIExecuteOpen() && !isPersonsUndo(ctx) && !isCanvasEdit(ctx) }",
	} {
		if !strings.Contains(guard, want) {
			t.Errorf("core's guardrails.go no longer has %q — re-read the guide's hosted-site sentence", want)
		}
	}
	// The mark is a person's: set by undoSession (RunUndo's inverse, UndoHolds' check, UndoCost's reading) and by undoing
	// (a person's revert of a build, creationbin.go), and by both only where no agent's policy is in force. A revert is
	// reached from the Ledger's own route or through site_build_revert, which the line above stops like any change.
	// Since Core's B4b a plugin's declared inverse is run this way too: a person's press of Undo runs it on a hosted site
	// without the plan, and the guide says so.
	// invokeForCore runs the inverse through InvokeForChat, so enter() and its policy gate decide it like any tool call.
	changes := flat(coreSource(t, "internal", "agent", "aichanges.go"))
	if strings.Count(changes, "withPersonsUndo(") != 2 ||
		strings.Count(changes, "undoSession(") != 4 ||
		!strings.Contains(changes, "func (s *Service) undoSession(ctx context.Context, record bool) (context.Context, bool) {") ||
		!strings.Contains(changes, "if pol, agents := policyFrom(ctx); agents {") ||
		!strings.Contains(changes, "ctx = withPersonsUndo(withPanelSession(ctx, user, string(ClassAccess)))") ||
		!strings.Contains(changes, "ctx, ok := s.undoSession(ctx, opt.Record)") ||
		// UndoHolds only asks: a stored check, the creation's state or the value the change left.
		!strings.Contains(changes, "ctx, signedIn := s.undoSession(ctx, false) switch { case call.Check == nil: case !signedIn: return false case call.Check.Creation != nil: gone, refusal, err := s.creationStillHolds(ctx, call.Check.Creation, opt) return err == nil && (gone || refusal == nil) default: return opt.Older || s.undoStillHolds(ctx, call.Check) }") ||
		// …or asks the tool's own comparison, a read of one of Core's own tools: its StillAsLeft (2026-12-22) or, under later
		// changes, its UndoNow (2026-12-24). Both only read (module.Tool says so of each), and neither runs the inverse.
		!strings.Contains(changes, "t, v, may := s.askableInverse(ctx, call.Tool) if !may { return true }") ||
		!strings.Contains(changes, "holds, err = t.StillAsLeft(module.WithLedgerUndo(ctx), v, onlyStagedWas(call.Args, opt.Fields))") ||
		!strings.Contains(changes, "now, err = t.UndoNow(module.WithLedgerUndo(ctx), v, call.Args) holds = len(now) == 0") ||
		// UndoCost only reads what the inverse would cost, before the yes.
		!strings.Contains(changes, "ctx, _ = s.undoSession(ctx, false) return s.undoCost(ctx, call) }") ||
		!strings.Contains(changes, "doc, err := s.invokeForCore(run, call.Tool, call.Args)") ||
		!strings.Contains(flat(coreSource(t, "internal", "agent", "plannedsource.go")),
			"return decodePlannedResult(s.InvokeForChat(withCoreReading(ctx), tool, args))") {
		t.Error("core's way past the AI-execution line is no longer a person's Undo alone — re-read the guide's hosted-site sentence")
	}
	bin := flat(coreSource(t, "internal", "agent", "creationbin.go"))
	if strings.Count(bin, "withPersonsUndo(") != 1 || strings.Count(bin, "undoSession(") != 1 ||
		!strings.Contains(bin, "func undoing(ctx context.Context) context.Context { if _, agents := policyFrom(ctx); !agents { ctx = withPersonsUndo(ctx) } return module.WithLedgerUndo(ctx) }") ||
		// RemoveCreation takes a kind and an id, never a tool's name: what runs is the kind's own delete.
		!strings.Contains(bin, "func (p PlannedSource) RemoveCreation(ctx context.Context, kind, ref string) (string, error) {") ||
		!strings.Contains(bin, "door, err := revertDoor(kind)") {
		t.Error("core's revert of a build opens more than a person's Undo — re-read the guide's hosted-site sentence")
	}
	// Core's undoover.go opens the same session twice more (UndoOver, UndoStanding): both only read and preview what an undo would
	// find, and run no inverse. Counted over the whole package, so a door in any other file cannot appear unread.
	over := flat(coreSource(t, "internal", "agent", "undoover.go"))
	if strings.Count(over, "undoSession(") != 2 ||
		!strings.Contains(over, "func (s *Service) UndoOver(ctx context.Context, raw json.RawMessage, later []json.RawMessage) aichanges.Found {") ||
		!strings.Contains(over, "func (s *Service) UndoStanding(ctx context.Context, raw json.RawMessage) (aichanges.Standing, bool) {") ||
		strings.Contains(over, "runInverse(") {
		t.Error("core's undoover.go opens the undo session for more than reading what stands there — re-read the guide's hosted-site sentence")
	}
	// The canvas mark's one setter is the module-tool wrapper (Core's own verbs, from their CanvasEdit declaration): its
	// declaration and that one call are the only two mentions in Core's agent package, and the ability runner is not one.
	if !strings.Contains(flat(coreSource(t, "internal", "agent", "moduletools.go")), "ctx = withCanvasEdit(ctx, t, args)") ||
		!strings.Contains(flat(coreSource(t, "internal", "agent", "canvasedit.go")),
			"func withCanvasEdit(ctx context.Context, t module.Tool, args json.RawMessage) context.Context {") ||
		strings.Contains(coreSource(t, "internal", "agent", "abilities.go"), "withCanvasEdit(") {
		t.Error("core's canvas-edit mark is no longer set by the module-tool wrapper alone — re-read the guide's hosted-site sentence")
	}
	agentDir := filepath.Join("..", "core", "internal", "agent")
	entries, err := os.ReadDir(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	marks, undoDoors, undoMarks := 0, 0, 0
	for _, e := range entries {
		if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			src := coreSource(t, "internal", "agent", n)
			marks += strings.Count(src, "withCanvasEdit(")
			undoDoors += strings.Count(src, "undoSession(")
			undoMarks += strings.Count(src, "withPersonsUndo(")
		}
	}
	if undoDoors != 7 || undoMarks != 3 {
		t.Errorf("core's agent package mentions undoSession( %d times and withPersonsUndo( %d times, want 7 and 3 — "+
			"re-read the guide's hosted-site sentence", undoDoors, undoMarks)
	}
	if marks != 2 {
		t.Errorf("core's agent package mentions withCanvasEdit( %d times, want its declaration and the module-tool "+
			"wrapper's one call — re-read the guide's hosted-site sentence", marks)
	}
	if lic := flat(coreSource(t, "internal", "license", "license.go")); !strings.Contains(lic,
		"func AIExecuteOpen() bool { return !authz.Hosted() || IsProUnlocked(FeatureAIExecute) }") {
		t.Error("core's AIExecuteOpen is no longer \"self-hosted, or the plan on a hosted site\" — re-read the guide's sentence")
	}
	if !strings.Contains(flat(coreSource(t, "internal", "agent", "catalog.go")), "return ok && r > classRank[ClassRead]") {
		t.Error("core's mutates() is no longer every class above read — re-read the guide's free-install sentence")
	}
	if !strings.Contains(flat(coreSource(t, "internal", "agent", "abilities.go")), "owner, ref := svc.enter(ctx, name)") {
		t.Error("core no longer runs a plugin's ability through enter() — re-read the guide's free-install sentence")
	}
	guide := flat(readText(t, "docs/PLUGIN_SDK.md"))
	for _, want := range []string{
		"**On a hosted site without the AI-execution plan, the site's assistant runs only `read` abilities.**",
		"A self-hosted install brings its own AI key and client, so there every class runs (Core's D-96).",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("PLUGIN_SDK.md no longer says %q, which core's guardrails make true", want)
		}
	}
}

func TestTheClassesAreCores(t *testing.T) {
	raw := coreSource(t, "internal", "agent", "catalog.go")
	decl := regexp.MustCompile(`(?m)^\s*Class\w+\s+Class\s*=\s*"([a-z]+)"`)
	var core []string
	for _, m := range decl.FindAllStringSubmatch(raw, -1) {
		core = append(core, m[1])
	}
	if len(core) < 5 {
		t.Fatalf("found %d classes in core's catalog.go — the parse is broken, repoint this guard", len(core))
	}
	sdk := declaredClasses(t)
	if len(sdk) < 5 {
		t.Fatalf("found %d Class constants in this package — the parse is broken, repoint this guard", len(sdk))
	}
	if strings.Join(core, ",") != strings.Join(sdk, ",") {
		t.Fatalf("core's risk classes are %v; the SDK declares %v", core, sdk)
	}
	// And the guide's class table lists exactly them, in the same order — it is where an author picks one.
	var table []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z]+)` \\| ").FindAllStringSubmatch(
		mdSection(t, "docs/PLUGIN_SDK.md", "### Telling the AI agent what you can do"), -1) {
		table = append(table, m[1])
	}
	if strings.Join(table, ",") != strings.Join(sdk, ",") {
		t.Errorf("PLUGIN_SDK.md's class table lists %v; the classes are %v", table, sdk)
	}
}

// declaredClasses is the value of every constant of type Class in this package's non-test source, in
// declaration order — the vocabulary as an author can import it.
func declaredClasses(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	var out []string
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", f, err)
		}
		// A class is declared either typed (`ClassRead Class = "read"`) or by conversion (`ClassRead = Class("read")`,
		// no type on the spec) — the second form used to be skipped in silence, so an SDK-only class declared that
		// way passed "the SDK's classes are Core's".
		isClassConversion := func(v ast.Expr) bool {
			call, ok := v.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return false
			}
			fn, ok := call.Fun.(*ast.Ident)
			return ok && fn.Name == "Class"
		}
		for _, d := range file.Decls {
			gen, ok := d.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				typed := false
				if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "Class" {
					typed = true
				}
				converted := vs.Type == nil && len(vs.Values) > 0
				for _, v := range vs.Values {
					converted = converted && isClassConversion(v)
				}
				if !typed && !converted {
					continue
				}
				for _, v := range vs.Values {
					if isClassConversion(v) {
						v = v.(*ast.CallExpr).Args[0]
					}
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s declares a Class that is not a string literal — teach this guard", f)
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// ALWAYS ASK (v0.40.0, commerce DR-15): an ability that moves money or lets data out of the site is declared so, and the
// flag reaches Core in the Init answer — Core then asks the person before every call, whatever a connector was granted.
func TestAnAlwaysAskAbilityTravelsToCore(t *testing.T) {
	out := abilitiesToContract([]Ability{
		{Name: "refund_order", Label: "Refund", Description: "Give the money back.", Class: ClassDestructive, AlwaysAsk: true},
		{Name: "list_orders", Label: "Orders", Description: "List them.", Class: ClassRead},
	})
	if len(out) != 2 || !out[0].GetAlwaysAsk() || out[1].GetAlwaysAsk() {
		t.Fatalf("the Init answer's abilities: %+v", out)
	}
	if out[0].GetClass() != "destructive" || out[0].GetName() != "refund_order" {
		t.Errorf("the rest of the declaration did not travel: %+v", out[0])
	}
	src, err := os.ReadFile("serve.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "abilitiesToContract(res.Abilities)") {
		t.Fatal("serve.go's Init no longer sends the abilities through abilitiesToContract")
	}
}

// ADR-7(a) of booking's import plan (card T56b): an ability may name the callers Core may call it for, and the list
// reaches Core in the Init answer, as AlwaysAsk does — Core keeps one that names neither ai nor mcp out of every list
// a model reads.
func TestAnAbilitysCallersTravelToCore(t *testing.T) {
	out := abilitiesToContract([]Ability{
		{Name: "import_apply", Label: "Import", Description: "Apply one chunk.", Class: ClassDestructive,
			Callers: []string{CallerKindImporter}},
		{Name: "list_orders", Label: "Orders", Description: "List them.", Class: ClassRead},
	})
	if len(out) != 2 || strings.Join(out[0].GetCallers(), ",") != "importer" || len(out[1].GetCallers()) != 0 {
		t.Fatalf("the Init answer's abilities: %+v", out)
	}
}

// A kind the SDK does not know, or one named twice, stops Init: a typo ("importr") would otherwise be an ability no
// caller reaches, with no error anywhere.
func TestAnAbilityNamingAnUnknownCallerStopsInit(t *testing.T) {
	s := &pluginServer{handler: &recordingHandler{}}
	for _, bad := range [][]string{{"importr"}, {CallerKindImporter, CallerKindImporter}, {""}, {"AI"}} {
		_, err := s.wire(InitResult{Abilities: []Ability{{Name: "import_apply", Callers: bad}}})
		if err == nil || !strings.Contains(err.Error(), "import_apply") {
			t.Errorf("callers %q: Init went on (%v)", bad, err)
		}
	}
	ok := []string{CallerKindImporter, CallerKindOwnerUI, CallerKindAI, CallerKindMCP, CallerKindSiteBuild}
	if _, err := s.wire(InitResult{Abilities: []Ability{{Name: "import_apply", Callers: ok}, {Name: "plain"}}}); err != nil {
		t.Errorf("the five kinds were refused: %v", err)
	}
}
