package nildatest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// ManifestAdminUndo holds the ways back plugin.json's admin pages declare — each row action's, bulk action's and
// form's "undo" (v0.85.0) — to the ones your Init returns in InitResult.AdminPages, as ManifestAbilities holds the
// abilities. Core reads the manifest; Serve holds each answer to what Init declared; the two must say the same, or a
// press Core offers to undo carries a way back Serve took off.
//
//	func TestPluginJSONDeclaresTheWaysBack(t *testing.T) {
//		nildatest.ManifestAdminUndo(t, "plugin.json", (&Shop{}).adminPages())
//	}
//
// The test fails while the two disagree; run it once with NILDA_WRITE_MANIFEST=1 and it writes each "undo" in place —
// adding, changing or removing that one key of a page's action, bulk action or form — and leaves the rest of the file
// as it was. A page or an action that declares a way back at Init and is not in plugin.json is not written: declare it
// there first. It logs nilda.UndoWarnings for the pages (never failing on one): the changes that declare no way back.
func ManifestAdminUndo(t testing.TB, manifestPath string, pages []nilda.AdminPage) {
	t.Helper()
	for _, w := range nilda.UndoWarnings(nil, pages) {
		t.Logf("%s: warning: %s", manifestPath, w)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read %s: %v", manifestPath, err)
	}
	want, err := undoDeclarations(pages)
	if err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	have, places, err := manifestUndoDeclarations(raw)
	if err != nil {
		t.Fatalf("%s: %v", manifestPath, err)
	}
	var diff []undoAt
	var missing, diffNames []string
	for _, at := range undoPaths(want, have) {
		if want[at] == have[at] {
			continue
		}
		if !places[at] {
			missing = append(missing, at.String())
			continue
		}
		diff = append(diff, at)
		diffNames = append(diffNames, at.String())
	}
	if len(missing) > 0 {
		t.Fatalf("%s: Init declares a way back for %s, which plugin.json does not declare at all — add it there",
			manifestPath, strings.Join(missing, ", "))
	}
	if len(diff) == 0 {
		return
	}
	if os.Getenv(WriteManifestEnv) == "" {
		t.Fatalf("%s does not declare the ways back Init returns (%s differ) — run this test with %s=1 to write them",
			manifestPath, strings.Join(diffNames, ", "), WriteManifestEnv)
	}
	for _, at := range diff {
		if raw, err = withUndo(raw, at, want[at]); err != nil {
			t.Fatalf("%s: %s: %v", manifestPath, at, err)
		}
	}
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", manifestPath, err)
	}
	t.Logf("wrote the ways back of %s into %s", strings.Join(diffNames, ", "), manifestPath)
}

// undoAt names one declaration by its parts — a page's key, which list ("actions", "bulk_actions", or "form" for the
// page's form) and the action's key ("" for a form) — never by a joined string, so a key holding a "/" names its own
// action and no other.
type undoAt struct {
	Page, List, Key string
}

// String reads "<page>/actions/<key>", "<page>/bulk_actions/<key>" or "<page>/form", for a failure's words.
func (at undoAt) String() string {
	if at.List == "form" {
		return at.Page + "/form"
	}
	return at.Page + "/" + at.List + "/" + at.Key
}

// undoDeclarations are the declared ways back of pages, by path, as plugin.json writes each; a declaration of nothing
// is left out. The first page and the first action of a key win, as Core reads the manifest.
func undoDeclarations(pages []nilda.AdminPage) (map[undoAt]string, error) {
	out := map[undoAt]string{}
	put := func(at undoAt, v any, declared bool) error {
		if _, seen := out[at]; seen || !declared {
			return nil
		}
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		out[at] = string(b)
		return nil
	}
	for _, p := range pages {
		for _, a := range p.Actions {
			if err := put(undoAt{p.Key, "actions", a.Key}, a.Undo, a.Undo != (nilda.AbilityUndo{})); err != nil {
				return nil, err
			}
		}
		for _, b := range p.BulkActions {
			if err := put(undoAt{p.Key, "bulk_actions", b.Key}, b.Undo, b.Undo != (nilda.AbilityUndo{})); err != nil {
				return nil, err
			}
		}
		if p.Form != nil {
			if err := put(undoAt{p.Key, "form", ""}, p.Form.Undo, p.Form.Undo != (nilda.FormUndo{})); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// manifestUndoDeclarations reads plugin.json's admin pages' ways back by path (canonical JSON), and every path that
// exists there whether or not it declares one.
func manifestUndoDeclarations(raw []byte) (decl map[undoAt]string, places map[undoAt]bool, err error) {
	start, end, err := keySpan(raw, "admin_pages")
	if err != nil || start < 0 {
		return map[undoAt]string{}, map[undoAt]bool{}, err
	}
	var pages []struct {
		Key     string `json:"key"`
		Actions []struct {
			Key  string            `json:"key"`
			Undo nilda.AbilityUndo `json:"undo"`
		} `json:"actions"`
		BulkActions []struct {
			Key  string            `json:"key"`
			Undo nilda.AbilityUndo `json:"undo"`
		} `json:"bulk_actions"`
		Form *struct {
			Undo nilda.FormUndo `json:"undo"`
		} `json:"form"`
	}
	if err := json.Unmarshal(raw[start:end], &pages); err != nil {
		return nil, nil, fmt.Errorf("\"admin_pages\" is not a list of pages: %w", err)
	}
	var lists []nilda.AdminPage
	places = map[undoAt]bool{}
	for _, p := range pages {
		page := nilda.AdminPage{Key: p.Key}
		for _, a := range p.Actions {
			page.Actions = append(page.Actions, nilda.RowAction{Key: a.Key, Undo: a.Undo})
			places[undoAt{p.Key, "actions", a.Key}] = true
		}
		for _, b := range p.BulkActions {
			page.BulkActions = append(page.BulkActions, nilda.BulkAction{Key: b.Key, Undo: b.Undo})
			places[undoAt{p.Key, "bulk_actions", b.Key}] = true
		}
		if p.Form != nil {
			page.Form = &nilda.PageForm{Undo: p.Form.Undo}
			places[undoAt{p.Key, "form", ""}] = true
		}
		lists = append(lists, page)
	}
	decl, err = undoDeclarations(lists)
	return decl, places, err
}

// undoPaths is every path either side declares, sorted.
func undoPaths(a, b map[undoAt]string) []undoAt {
	seen := map[undoAt]bool{}
	var out []undoAt
	for _, m := range []map[undoAt]string{a, b} {
		for at := range m {
			if !seen[at] {
				seen[at] = true
				out = append(out, at)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// withUndo writes one declaration's "undo" in place — val as plugin.json writes it, or "" to take the key away.
func withUndo(raw []byte, at undoAt, val string) ([]byte, error) {
	start, end, err := keySpan(raw, "admin_pages")
	if err != nil || start < 0 {
		return nil, fmt.Errorf("plugin.json has no admin_pages")
	}
	page, err := elementWithKey(raw, start, end, at.Page)
	if err != nil {
		return nil, err
	}
	var target [2]int
	switch at.List {
	case "form":
		if target, err = memberValue(raw, page, "form"); err != nil {
			return nil, err
		}
	case "actions", "bulk_actions":
		list, err := memberValue(raw, page, at.List)
		if err != nil {
			return nil, err
		}
		if target, err = elementWithKey(raw, list[0], list[1], at.Key); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("no list %q on a page", at.List)
	}
	return setMember(raw, target, "undo", val)
}

// member is one key of an object: where its key starts and its value's span, in the whole file.
type member struct {
	key                        string
	keyStart, valStart, valEnd int
}

// members lists the members of the object at raw[span[0]:span[1]].
func members(raw []byte, span [2]int) ([]member, error) {
	obj := raw[span[0]:span[1]]
	dec := json.NewDecoder(bytes.NewReader(obj))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("not a JSON object")
	}
	var out []member
	for dec.More() {
		before := int(dec.InputOffset())
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		keyStart := before + bytes.IndexByte(obj[before:], '"')
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		key, _ := tok.(string)
		out = append(out, member{key: key, keyStart: span[0] + keyStart, valStart: span[0] + end - len(v),
			valEnd: span[0] + end})
	}
	return out, nil
}

// memberValue is the span of one member's value of the object at span.
func memberValue(raw []byte, span [2]int, key string) ([2]int, error) {
	ms, err := members(raw, span)
	if err != nil {
		return [2]int{}, err
	}
	for _, m := range ms {
		if m.key == key {
			return [2]int{m.valStart, m.valEnd}, nil
		}
	}
	return [2]int{}, fmt.Errorf("no %q there", key)
}

// elementWithKey is the span of the element of the array at raw[start:end] whose "key" is key.
func elementWithKey(raw []byte, start, end int, key string) ([2]int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw[start:end]))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return [2]int{}, fmt.Errorf("not a list")
	}
	for dec.More() {
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return [2]int{}, err
		}
		var k struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(v, &k) == nil && k.Key == key {
			e := start + int(dec.InputOffset())
			return [2]int{e - len(v), e}, nil
		}
	}
	return [2]int{}, fmt.Errorf("nothing with the key %q", key)
}

// setMember puts val as key's value in the object at span (adding the key after its last member, on a line of its own
// when the object spreads over lines), or takes the key and its comma away when val is "".
func setMember(raw []byte, span [2]int, key, val string) ([]byte, error) {
	ms, err := members(raw, span)
	if err != nil {
		return nil, err
	}
	splice := func(from, to int, with string) []byte {
		return append(append(append([]byte{}, raw[:from]...), with...), raw[to:]...)
	}
	for i, m := range ms {
		if m.key != key {
			continue
		}
		switch {
		case val != "":
			return splice(m.valStart, m.valEnd, val), nil
		case i > 0:
			return splice(ms[i-1].valEnd, m.valEnd, ""), nil
		case len(ms) > 1:
			return splice(m.keyStart, ms[1].keyStart, ""), nil
		default:
			return splice(m.keyStart, m.valEnd, ""), nil
		}
	}
	if val == "" {
		return raw, nil
	}
	quoted, _ := json.Marshal(key)
	if len(ms) == 0 {
		return splice(span[0]+1, span[0]+1, string(quoted)+": "+val), nil
	}
	last := ms[len(ms)-1]
	sep := ", "
	if nl := bytes.LastIndexByte(raw[:last.keyStart], '\n'); nl >= span[0] {
		line := raw[nl+1 : last.keyStart]
		sep = ",\n" + string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
	}
	return splice(last.valEnd, last.valEnd, sep+string(quoted)+": "+val), nil
}
