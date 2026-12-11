package nildatest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nilda "github.com/nilda-dev/plugin-sdk"
)

// runUndo is ManifestAdminUndo with its failure caught, as run is ManifestAbilities.
func runUndo(tb testing.TB, path string, pages []nilda.AdminPage) (failed string) {
	f := &fakeT{TB: tb}
	defer func() {
		if r := recover(); r != nil && r != f {
			panic(r)
		}
		failed = f.failed
	}()
	ManifestAdminUndo(f, path, pages)
	return ""
}

// shopPagesJSON is a hand-written plugin.json whose pages declare no way back yet, laid out as an author lays it out.
const shopPagesJSON = `{
  "key": "shop",
  "admin_pages": [
    {
      "key": "products",
      "label": "Products",
      "kind": "list",
      "actions": [
        { "key": "reprice", "label": "Reprice" },
        {
          "key": "delete",
          "label": "Delete"
        }
      ],
      "bulk_actions": [
        { "key": "reprice", "label": "Reprice", "confirm": "Reprice them?" }
      ],
      "form": {
        "create": true,
        "edit": true,
        "fields": []
      }
    },
    { "key": "settings", "label": "Settings", "kind": "settings" }
  ]
}
`

func shopUndoPages() []nilda.AdminPage {
	return []nilda.AdminPage{{
		Key: "products",
		Actions: []nilda.RowAction{
			{Key: "reprice", Undo: nilda.AbilityUndo{By: "set_price", Check: "price_version"}},
			{Key: "delete", Undo: nilda.AbilityUndo{Bin: true}},
		},
		BulkActions: []nilda.BulkAction{{Key: "reprice", Undo: nilda.UndoBy("restore_prices")}},
		Form: &nilda.PageForm{Create: true, Edit: true,
			Undo: nilda.FormUndo{Resave: true, Create: nilda.UndoBy("delete_product")}},
	}, {Key: "settings"}}
}

// D-120 C: a row action's, a bulk action's and a form's way back is declared at Init and in plugin.json, and the two
// are held equal as an ability's are. Writing touches only the "undo" keys: everything else in the file stays as the
// author wrote it.
func TestManifestAdminUndoWritesThenHolds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.json")
	if err := os.WriteFile(path, []byte(shopPagesJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := shopUndoPages()
	if failed := runUndo(t, path, pages); !strings.Contains(failed, WriteManifestEnv) {
		t.Fatalf("a manifest with no ways back passed: %q", failed)
	}
	t.Setenv(WriteManifestEnv, "1")
	if failed := runUndo(t, path, pages); failed != "" {
		t.Fatalf("writing failed: %s", failed)
	}
	got, _ := os.ReadFile(path)
	for _, want := range []string{
		`{ "key": "reprice", "label": "Reprice", "undo": {"by":"set_price","check":"price_version"} }`,
		"\"label\": \"Delete\",\n          \"undo\": {\"bin\":true}\n",
		`"confirm": "Reprice them?", "undo": {"by":"restore_prices"} }`,
		"\"fields\": [],\n        \"undo\": {\"resave\":true,\"create\":{\"by\":\"delete_product\"}}\n",
		`{ "key": "settings", "label": "Settings", "kind": "settings" }`,
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("plugin.json has no %q:\n%s", want, got)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("the written plugin.json does not parse: %v\n%s", err, got)
	}
	t.Setenv(WriteManifestEnv, "")
	if failed := runUndo(t, path, pages); failed != "" {
		t.Fatalf("the written manifest does not hold: %s", failed)
	}

	// A changed declaration fails, naming it, and is rewritten in place.
	pages[0].Actions[1].Undo = nilda.NoUndo(nilda.UndoReasonPermanent, "")
	if failed := runUndo(t, path, pages); !strings.Contains(failed, "products/actions/delete") {
		t.Errorf("a changed way back passed: %q", failed)
	}
	// A declaration Init no longer makes fails too, and writing takes the key away — commas and all.
	pages[0].BulkActions[0].Undo = nilda.AbilityUndo{}
	pages[0].Form.Undo = nilda.FormUndo{}
	pages[0].Actions[0].Undo = nilda.AbilityUndo{}
	if failed := runUndo(t, path, pages); !strings.Contains(failed, "products/bulk_actions/reprice") ||
		!strings.Contains(failed, "products/form") {
		t.Errorf("a way back Init no longer declares passed: %q", failed)
	}
	t.Setenv(WriteManifestEnv, "1")
	if failed := runUndo(t, path, pages); failed != "" {
		t.Fatalf("rewriting failed: %s", failed)
	}
	got, _ = os.ReadFile(path)
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("the rewritten plugin.json does not parse: %v\n%s", err, got)
	}
	if n := strings.Count(string(got), `"undo"`); n != 1 || !strings.Contains(string(got), `"undo": {"no_undo":"permanent"}`) {
		t.Errorf("want one undo left, the delete's no_undo:\n%s", got)
	}
	t.Setenv(WriteManifestEnv, "")
	if failed := runUndo(t, path, pages); failed != "" {
		t.Fatalf("the rewritten manifest does not hold: %s", failed)
	}
}

// A way back declared for an action plugin.json does not have is not written: the page is the author's to declare.
func TestManifestAdminUndoRefusesToInventAnAction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.json")
	if err := os.WriteFile(path, []byte(shopPagesJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := shopUndoPages()
	pages[0].Actions = append(pages[0].Actions, nilda.RowAction{Key: "refund", Undo: nilda.UndoBy("charge")})
	t.Setenv(WriteManifestEnv, "1")
	if failed := runUndo(t, path, pages); !strings.Contains(failed, "products/actions/refund") ||
		!strings.Contains(failed, "does not declare at all") {
		t.Errorf("an action plugin.json does not have was not named: %q", failed)
	}
	if got, _ := os.ReadFile(path); string(got) != shopPagesJSON {
		t.Errorf("plugin.json was written although a declaration had nowhere to go:\n%s", got)
	}
}

// A key holding a "/" names its own action: the way back lands on that action, never on its page, and holds after.
func TestManifestAdminUndoKeysWithASlash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.json")
	const manifest = `{
  "key": "shop",
  "admin_pages": [
    { "key": "sales/eu", "label": "Sales", "kind": "list",
      "actions": [ { "key": "refund/full", "label": "Refund" }, { "key": "refund", "label": "Refund part" } ] }
  ]
}
`
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := []nilda.AdminPage{{Key: "sales/eu", Actions: []nilda.RowAction{
		{Key: "refund/full", Undo: nilda.NoUndo(nilda.UndoReasonOutside, "")}, {Key: "refund"}}}}
	if failed := runUndo(t, path, pages); !strings.Contains(failed, "sales/eu/actions/refund/full") {
		t.Fatalf("a missing way back on a slashed key was not named: %q", failed)
	}
	t.Setenv(WriteManifestEnv, "1")
	if failed := runUndo(t, path, pages); failed != "" {
		t.Fatalf("writing failed: %s", failed)
	}
	got, _ := os.ReadFile(path)
	var parsed struct {
		AdminPages []struct {
			Undo    json.RawMessage `json:"undo"`
			Actions []struct {
				Key  string          `json:"key"`
				Undo json.RawMessage `json:"undo"`
			} `json:"actions"`
		} `json:"admin_pages"`
	}
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("the written plugin.json does not parse: %v\n%s", err, got)
	}
	pg := parsed.AdminPages[0]
	if pg.Undo != nil || string(pg.Actions[0].Undo) != `{"no_undo":"outside"}` || pg.Actions[1].Undo != nil {
		t.Errorf("the way back did not land on refund/full alone:\n%s", got)
	}
	t.Setenv(WriteManifestEnv, "")
	if failed := runUndo(t, path, pages); failed != "" {
		t.Errorf("the written manifest does not hold: %s", failed)
	}
}

// Pages that declare nothing, and a manifest with no admin pages, agree.
func TestManifestAdminUndoWithNothingDeclared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.json")
	if err := os.WriteFile(path, []byte(`{"key":"shop"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if failed := runUndo(t, path, nil); failed != "" {
		t.Errorf("nothing against nothing failed: %s", failed)
	}
	if failed := runUndo(t, path, []nilda.AdminPage{{Key: "p", Actions: []nilda.RowAction{{Key: "a"}}}}); failed != "" {
		t.Errorf("a page that declares no way back failed: %s", failed)
	}
}

// An ability's bin is written into plugin.json beside its other ways back.
func TestManifestAbilitiesWritesTheBin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.json")
	if err := os.WriteFile(path, []byte("{\n  \"key\": \"shop\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := []nilda.Ability{{Name: "delete_product", Label: "Delete a product", Description: "Delete it.",
		Class: nilda.ClassDestructive, Undo: nilda.AbilityUndo{Bin: true}}}
	t.Setenv(WriteManifestEnv, "1")
	if failed := run(t, path, list); failed != "" {
		t.Fatalf("writing failed: %s", failed)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(strings.Join(strings.Fields(string(got)), " "), `"undo": { "bin": true }`) {
		t.Errorf("plugin.json has no bin:\n%s", got)
	}
	t.Setenv(WriteManifestEnv, "")
	list[0].Undo = nilda.UndoBy("restore_product")
	if failed := run(t, path, list); !strings.Contains(failed, "delete_product differs") {
		t.Errorf("a bin changed to an inverse passed: %q", failed)
	}
}
