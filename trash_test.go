package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// trashWireExample is the bin's wire as docs/PLUGIN_SDK.md shows it and as Core reads it (core
// internal/plugintrash's TestTheTrashWireIsTheSDKsDocumentedOne holds the same text until Core pins the tag that
// carries this file): the body of PUT /plugin-trash/{kind}/{id}, and what the two hooks receive.
const trashWireExample = `{"put":{"name":"SUMMER10","expires_after_seconds":86400,"request_id":"req-1","restore_effect":"money"},"ref":{"kind":"discount","id":"d-1"}}`

func TestTheTrashWireIsTheDocumentedOne(t *testing.T) {
	var in struct {
		Put trashPut `json:"put"`
		Ref TrashRef `json:"ref"`
	}
	dec := json.NewDecoder(strings.NewReader(trashWireExample))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		t.Fatalf("the documented wire does not decode into the SDK's types: %v", err)
	}
	out, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != trashWireExample {
		t.Errorf("the SDK's types do not write the documented wire:\n got %s\nwant %s", out, trashWireExample)
	}
	doc := readText(t, "docs/PLUGIN_SDK.md")
	for _, line := range []string{"### The site's recycle bin (`trash`)", `nilda.DispatchTrash(ctx, hook, payload, p.restore, p.purge)`,
		"| `trash` |", `"kind": "discount"`} {
		if !strings.Contains(doc, line) {
			t.Errorf("docs/PLUGIN_SDK.md does not show %s", line)
		}
	}
}

func TestATrashItemCoreWouldRefuseIsRefusedHere(t *testing.T) {
	ok := TrashItem{Kind: "discount", ID: "d-1", Name: "SUMMER10"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a plain item was refused: %v", err)
	}
	for name, it := range map[string]TrashItem{
		"no kind":         {ID: "d-1", Name: "x"},
		"a dotted kind":   {Kind: "shop.discount", ID: "d-1", Name: "x"},
		"an upper kind":   {Kind: "Discount", ID: "d-1", Name: "x"},
		"no id":           {Kind: "discount", Name: "x"},
		"a slash in id":   {Kind: "discount", ID: "a/b", Name: "x"},
		"no name":         {Kind: "discount", ID: "d-1", Name: "  "},
		"a long name":     {Kind: "discount", ID: "d-1", Name: strings.Repeat("n", MaxTrashName+1)},
		"a minute's stay": {Kind: "discount", ID: "d-1", Name: "x", ExpiresAfter: time.Minute},
		"a longer stay":   {Kind: "discount", ID: "d-1", Name: "x", ExpiresAfter: TrashRetention + time.Hour},
		"a credential's":  {Kind: "discount", ID: "d-1", Name: "x", RestoreEffect: EffectCredential},
		"a card's":        {Kind: "discount", ID: "d-1", Name: "x", RestoreEffect: EffectEndpoint},
		"a build's":       {Kind: "discount", ID: "d-1", Name: "x", RestoreEffect: EffectOutward},
		"an unknown one":  {Kind: "discount", ID: "d-1", Name: "x", RestoreEffect: "prices"},
	} {
		if err := it.Validate(); err == nil {
			t.Errorf("%s: accepted %+v", name, it)
		}
	}
	if err := (TrashItem{Kind: "discount", ID: "d-1", Name: "x", ExpiresAfter: 7 * 24 * time.Hour}).Validate(); err != nil {
		t.Errorf("a week's stay was refused: %v", err)
	}
	for _, e := range append(TrashRestoreEffects(), "") {
		if err := (TrashItem{Kind: "discount", ID: "d-1", Name: "x", RestoreEffect: e}).Validate(); err != nil {
			t.Errorf("the restore effect %q was refused: %v", e, err)
		}
	}
}

// What Trash sends: a priced record's restore effect, and "none" for any other — always said, because Core reads a
// report that says nothing (an older SDK's) as one that cannot tell, and asks as money.
func TestTrashSendsAPricedRecordsRestoreEffect(t *testing.T) {
	for _, c := range []struct {
		effect Effect
		want   string
	}{{EffectMoney, `"restore_effect":"money"`}, {EffectRedirect, `"restore_effect":"redirect"`},
		{EffectNone, `"restore_effect":"none"`}, {"", `"restore_effect":"none"`}} {
		var got []byte
		core := coreAnswering(t, func(body []byte) { got = body })
		if err := core.Trash(context.Background(), TrashItem{Kind: "discount", ID: "d-1", Name: "SUMMER10", RestoreEffect: c.effect}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), c.want) {
			t.Errorf("%q: sent %s, want %s in it", c.effect, got, c.want)
		}
	}
}

func TestDispatchTrashRoutesBothHooksAndPassesARefusalOn(t *testing.T) {
	var restored, purged TrashRef
	refuse := errors.New("The code SUMMER10 is used by another discount now")
	restore := func(_ context.Context, r TrashRef) error {
		restored = r
		if r.ID == "taken" {
			return refuse
		}
		return nil
	}
	purge := func(_ context.Context, r TrashRef) error { purged = r; return nil }
	ctx := context.Background()

	out, handled, err := DispatchTrash(ctx, TrashRestoreHook, []byte(`{"kind":"discount","id":"d-1"}`), restore, purge)
	if !handled || err != nil || string(out) != "{}" || restored != (TrashRef{Kind: "discount", ID: "d-1"}) {
		t.Fatalf("restore: handled=%v err=%v out=%s got %+v", handled, err, out, restored)
	}
	if _, _, err := DispatchTrash(ctx, TrashRestoreHook, []byte(`{"kind":"discount","id":"taken"}`), restore, purge); !errors.Is(err, refuse) {
		t.Errorf("a refusal did not come back as the plugin's own words: %v", err)
	}
	if _, handled, err := DispatchTrash(ctx, TrashPurgeHook, []byte(`{"kind":"discount","id":"d-2"}`), restore, purge); !handled || err != nil || purged.ID != "d-2" {
		t.Errorf("purge: handled=%v err=%v got %+v", handled, err, purged)
	}
	if _, handled, _ := DispatchTrash(ctx, "admin.action", nil, restore, purge); handled {
		t.Error("another hook was taken as a bin hook")
	}
	if _, handled, err := DispatchTrash(ctx, TrashPurgeHook, []byte(`{}`), restore, nil); !handled || err == nil {
		t.Error("a purge with no handler was answered as done")
	}
}

// coreAnswering is a Core whose API is a server that hands each request's body to seen and answers 200.
func coreAnswering(t *testing.T, seen func([]byte)) *Core {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	return NewCoreForTest("shop", []string{"trash"}, nil, srv.URL, "nlda_test", []string{"manage:trash"})
}

// A restore's effect is the assistant's to ask: never a person's own act (no tool restores it), never a card's (the
// restore has none), never one only a build asks (a restore is never a build's step) — and every other effect the
// vocabulary has that asks, so the bin speaks the abilities' one list.
func TestTheRestoreEffectsAreTheAssistantsToAsk(t *testing.T) {
	allowed := map[Effect]bool{}
	for _, e := range TrashRestoreEffects() {
		allowed[e] = true
		r := ruleOf(e)
		if r.humanOnly || r.onCard || (r.asksInRun && !r.alwaysAsk) {
			t.Errorf("%q is a restore effect, but the assistant cannot ask for it on a restore", e)
		}
	}
	for e, r := range effectRules {
		if (r.alwaysAsk && !r.humanOnly && !r.onCard) != allowed[e] && e != EffectNone && e != EffectPublish {
			t.Errorf("%q: asks every time and is the assistant's (%v), but a restore effect: %v", e, r.alwaysAsk && !r.humanOnly && !r.onCard, allowed[e])
		}
	}
	if !allowed[EffectNone] || !allowed[EffectPublish] {
		t.Error("none and publish are restore effects")
	}
}
