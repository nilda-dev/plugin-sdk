package nildatest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// WriteManifestEnv is the environment variable that makes ManifestAbilities write plugin.json instead of failing.
const WriteManifestEnv = "NILDA_WRITE_MANIFEST"

// manifestAbility is one ability as plugin.json declares it — the four fields the marketplace review reads and
// Core compares with what Init returns.
type manifestAbility struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Class       string `json:"class"`
	// AlwaysAsk: Core asks the person before every call (nilda.Ability.AlwaysAsk, v0.40.0).
	AlwaysAsk bool `json:"always_ask,omitempty"`
	// Callers: the caller kinds Core may call it for (nilda.Ability.Callers, v0.53.0).
	Callers []string `json:"callers,omitempty"`
	// Effect: what it does in the world, in Core's vocabulary (nilda.Ability.Effect, v0.65.0). AlwaysAsk is written
	// from it too when its rule asks, as the SDK sends it at Init.
	Effect string `json:"effect,omitempty"`
	// Undo: its way back on Core's AI changes ledger, or why it has none (nilda.Ability.Undo, v0.66.0, EXPERIMENTAL).
	Undo *manifestUndo `json:"undo,omitempty"`
	// Permission: the manifest permission the person the assistant acts for needs (nilda.Ability.Permission, v0.70.0).
	Permission string `json:"permission,omitempty"`
}

// manifestUndo is an ability's declared way back as plugin.json writes it.
type manifestUndo struct {
	By           string `json:"by,omitempty"`
	Check        string `json:"check,omitempty"`
	NoUndo       string `json:"no_undo,omitempty"`
	Compensation string `json:"compensation,omitempty"`
	Bin          bool   `json:"bin,omitempty"`
}

// undoOf is u as plugin.json declares it; nil when it declares nothing, so a manifest before v0.66.0 holds.
func undoOf(u nilda.AbilityUndo) *manifestUndo {
	if u == (nilda.AbilityUndo{}) {
		return nil
	}
	return &manifestUndo{By: u.By, Check: u.Check, NoUndo: string(u.NoUndo), Compensation: u.Compensation, Bin: u.Bin}
}

// sameUndo compares two declared ways back, none with none.
func sameUndo(a, b *manifestUndo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// same reports whether two declarations of one ability agree, field by field.
func (m manifestAbility) same(o manifestAbility) bool {
	return m.Name == o.Name && m.Label == o.Label && m.Description == o.Description && m.Class == o.Class &&
		m.AlwaysAsk == o.AlwaysAsk && slices.Equal(m.Callers, o.Callers) && m.Effect == o.Effect &&
		sameUndo(m.Undo, o.Undo) && m.Permission == o.Permission
}

// ManifestAbilities holds plugin.json's "abilities" to the abilities your Init returns.
//
// A plugin with the `abilities` capability declares each ability in plugin.json — its name, label, description and
// class — because the marketplace's review reads the package and never runs it, and a Core built on v0.11.0 offers
// the assistant only an ability declared there exactly as Init returns it. You do not type that list: call this
// from a test with the abilities your plugin returns, and run the test once with NILDA_WRITE_MANIFEST=1 to write
// them into plugin.json. Without it the test fails while the two disagree, so a changed description cannot ship
// with an old manifest.
//
//	func TestPluginJSONDeclaresTheAbilities(t *testing.T) {
//		nildatest.ManifestAbilities(t, "plugin.json", (&Shop{}).abilities())
//	}
//
// Writing replaces only the "abilities" value (or adds it before the closing brace), so the rest of the file keeps
// its order and spacing.
//
// It also holds the abilities to Core's budget, nilda.MaxManifestAbilityDefinitionBytes: their labels, descriptions
// and input schemas together, in bytes. There is no limit on how many abilities a plugin offers, only on how much
// they put in front of a model. Past the budget the test fails naming the size, with or without
// NILDA_WRITE_MANIFEST=1 — Core's install refuses the words, and Init reports the schemas.
func ManifestAbilities(t testing.TB, manifestPath string, abilities []nilda.Ability) {
	t.Helper()
	if size := abilityDefinitionBytes(abilities); size > nilda.MaxManifestAbilityDefinitionBytes {
		t.Fatalf("%s: the %d abilities' labels, descriptions and input schemas are %d bytes together, over Core's "+
			"%d-byte budget for one plugin (nilda.MaxManifestAbilityDefinitionBytes) — shorten the descriptions or "+
			"the input schemas", manifestPath, len(abilities), size, nilda.MaxManifestAbilityDefinitionBytes)
	}
	want := make([]manifestAbility, 0, len(abilities))
	for _, a := range abilities {
		want = append(want, manifestAbility{Name: a.Name, Label: a.Label, Description: a.Description, Class: string(a.Class),
			AlwaysAsk: a.AlwaysAsk || a.Effect.AlwaysAsks(), Callers: a.Callers, Effect: string(a.Effect),
			Undo: undoOf(a.Undo), Permission: a.Permission})
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s: %v", manifestPath, err)
	}
	start, end, err := keySpan(raw, "abilities")
	if err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	var have []manifestAbility
	if start >= 0 {
		if err := json.Unmarshal(raw[start:end], &have); err != nil {
			t.Fatalf("%s: \"abilities\" is not a list of abilities: %v", manifestPath, err)
		}
	}
	diff := abilityDiff(have, want)
	if diff == "" {
		return
	}
	if os.Getenv(WriteManifestEnv) == "" {
		t.Fatalf("%s does not declare the abilities Init returns (%s) — run this test with %s=1 to write them",
			manifestPath, diff, WriteManifestEnv)
	}
	out, err := withKey(raw, start, end, "abilities", want)
	if err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	if err := os.WriteFile(manifestPath, out, 0o644); err != nil {
		t.Fatalf("write %s: %v", manifestPath, err)
	}
	t.Logf("wrote %d abilities into %s (%s)", len(want), manifestPath, diff)
}

// abilityDefinitionBytes is what the abilities put in front of a model, as Core measures it (plugin/schema_abilities.go
// overAbilityBudget): the bytes of every label, description and input schema, as the schema goes over the wire.
func abilityDefinitionBytes(abilities []nilda.Ability) int {
	total := 0
	for _, a := range abilities {
		total += len(a.Label) + len(a.Description) + len(a.InputSchema)
	}
	return total
}

// keySpan finds the byte span of a top-level value ("abilities", "visitor_tools"), or -1, -1 when there is none.
func keySpan(raw []byte, key string) (start, end int, err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, 0, fmt.Errorf("not a JSON object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return 0, 0, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return 0, 0, err
		}
		if tok == key {
			end := int(dec.InputOffset())
			return end - len(v), end, nil
		}
	}
	return -1, -1, nil
}

// withKey puts the list in place of the key's old value, or adds the key before the object's closing brace.
func withKey(raw []byte, start, end int, key string, list any) ([]byte, error) {
	val, err := json.MarshalIndent(list, "  ", "  ")
	if err != nil {
		return nil, err
	}
	if start >= 0 {
		return append(append(append([]byte{}, raw[:start]...), val...), raw[end:]...), nil
	}
	closing := bytes.LastIndexByte(raw, '}')
	body := bytes.TrimRight(raw[:closing], " \t\r\n")
	sep := ","
	if bytes.HasSuffix(body, []byte("{")) {
		sep = ""
	}
	out := append([]byte{}, body...)
	out = append(out, []byte(sep+"\n  \""+key+"\": ")...)
	out = append(out, val...)
	out = append(out, '\n')
	return append(out, raw[closing:]...), nil
}

// abilityDiff says, shortly, how the declared list differs from the one Init returns; "" when they agree.
func abilityDiff(have, want []manifestAbility) string {
	byName := map[string]manifestAbility{}
	for _, h := range have {
		byName[h.Name] = h
	}
	var parts []string
	for _, w := range want {
		h, ok := byName[w.Name]
		switch {
		case !ok:
			parts = append(parts, w.Name+" is not declared")
		case !h.same(w):
			parts = append(parts, w.Name+" differs")
		}
		delete(byName, w.Name)
	}
	extra := make([]string, 0, len(byName))
	for name := range byName {
		extra = append(extra, name+" is declared but not returned")
	}
	sort.Strings(extra)
	parts = append(parts, extra...)
	if len(parts) == 0 && len(have) != len(want) {
		parts = append(parts, "a name is declared twice")
	}
	return strings.Join(parts, ", ")
}

// manifestVisitorTool is one visitor tool as plugin.json declares it — what the owner reads before granting
// `visitor_tools`, and what Core compares with Init.
type manifestVisitorTool struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Effect      string   `json:"effect"`
	Paths       []string `json:"paths,omitempty"`
}

// ManifestVisitorTools holds plugin.json's "visitor_tools" to the visitor tools your Init returns, as
// ManifestAbilities does for abilities: the test fails while the two disagree, and NILDA_WRITE_MANIFEST=1 writes
// the list.
//
//	func TestPluginJSONDeclaresTheVisitorTools(t *testing.T) {
//		nildatest.ManifestVisitorTools(t, "plugin.json", (&Shop{}).visitorTools())
//	}
func ManifestVisitorTools(t testing.TB, manifestPath string, tools []nilda.VisitorTool) {
	t.Helper()
	want := make([]manifestVisitorTool, 0, len(tools))
	for _, v := range tools {
		want = append(want, manifestVisitorTool{Name: v.Name, Description: v.Description, Effect: string(v.Effect), Paths: v.Paths})
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s: %v", manifestPath, err)
	}
	start, end, err := keySpan(raw, "visitor_tools")
	if err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	var have []manifestVisitorTool
	if start >= 0 {
		if err := json.Unmarshal(raw[start:end], &have); err != nil {
			t.Fatalf("%s: \"visitor_tools\" is not a list of visitor tools: %v", manifestPath, err)
		}
	}
	haveJSON, _ := json.Marshal(have)
	wantJSON, _ := json.Marshal(want)
	if bytes.Equal(haveJSON, wantJSON) {
		return
	}
	if os.Getenv(WriteManifestEnv) == "" {
		t.Fatalf("%s does not declare the visitor tools Init returns — run this test with %s=1 to write them",
			manifestPath, WriteManifestEnv)
	}
	out, err := withKey(raw, start, end, "visitor_tools", want)
	if err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	if err := os.WriteFile(manifestPath, out, 0o644); err != nil {
		t.Fatalf("write %s: %v", manifestPath, err)
	}
	t.Logf("wrote %d visitor tools into %s", len(want), manifestPath)
}
