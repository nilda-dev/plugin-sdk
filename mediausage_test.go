package nilda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// mediaUsageWireExample is media.usage's wire as Core sends and reads it: the request, then the answer.
const mediaUsageWireExample = `{"request":{"media_ids":["m-1","m-2"]},` +
	`"answer":{"uses":[{"media_id":"m-1","kind":"product","id":"p-7","name":"Vase","live":true}]}}`

func TestTheMediaUsageWireIsTheDocumentedOne(t *testing.T) {
	var in struct {
		Request MediaUsageRequest `json:"request"`
		Answer  MediaUsageResult  `json:"answer"`
	}
	dec := json.NewDecoder(strings.NewReader(mediaUsageWireExample))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		t.Fatalf("the documented wire does not decode into the SDK's types: %v", err)
	}
	out, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != mediaUsageWireExample {
		t.Errorf("the SDK's types do not write the documented wire:\n got %s\nwant %s", out, mediaUsageWireExample)
	}
	if MediaUsageHook != "media.usage" || MaxMediaUsageIDs != 100 {
		t.Errorf("the hook's name or bound moved: %q, %d", MediaUsageHook, MaxMediaUsageIDs)
	}
	doc := readText(t, "docs/PLUGIN_SDK.md")
	for _, line := range []string{"### Which media you show (`media.usage`)",
		`nilda.DispatchMediaUsage(ctx, hook, payload, p.mediaUsage)`, `"media_ids"`, `"live": true`} {
		if !strings.Contains(doc, line) {
			t.Errorf("docs/PLUGIN_SDK.md does not show %s", line)
		}
	}
}

func TestDispatchMediaUsageAnswersTheAskedIDs(t *testing.T) {
	var got MediaUsageRequest
	fn := func(_ context.Context, r MediaUsageRequest) (MediaUsageResult, error) {
		got = r
		return MediaUsageResult{Uses: []MediaUse{
			{MediaID: "m-1", Kind: "product", ID: "p-7", Name: "Vase", Live: true},
			{MediaID: "m-2", Kind: "product", ID: "p-8", Name: "Jug (draft)"},
		}}, nil
	}
	out, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`{"media_ids":["m-1","m-2","m-3"]}`), fn)
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	if strings.Join(got.MediaIDs, ",") != "m-1,m-2,m-3" {
		t.Errorf("the handler was asked %v", got.MediaIDs)
	}
	want := `{"uses":[{"media_id":"m-1","kind":"product","id":"p-7","name":"Vase","live":true},` +
		`{"media_id":"m-2","kind":"product","id":"p-8","name":"Jug (draft)","live":false}]}`
	if string(out) != want {
		t.Errorf("answer\n got %s\nwant %s", out, want)
	}
}

func TestDispatchMediaUsageAnswersNoneAsAnEmptyList(t *testing.T) {
	none := func(context.Context, MediaUsageRequest) (MediaUsageResult, error) { return MediaUsageResult{}, nil }
	out, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`{"media_ids":["m-1"]}`), none)
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	if string(out) != `{"uses":[]}` {
		t.Errorf("no use answered %s, want {\"uses\":[]} (a null is not \"none of these\")", out)
	}
}

func TestDispatchMediaUsageLeavesOtherHooksAlone(t *testing.T) {
	called := false
	fn := func(context.Context, MediaUsageRequest) (MediaUsageResult, error) {
		called = true
		return MediaUsageResult{}, nil
	}
	for _, hook := range []string{"content.saved", TrashRestoreHook, "media.usage.extra", ""} {
		out, handled, err := DispatchMediaUsage(context.Background(), hook, []byte(`{"media_ids":["m-1"]}`), fn)
		if handled || out != nil || err != nil {
			t.Errorf("%q: handled=%v out=%s err=%v, want it passed on", hook, handled, out, err)
		}
	}
	if called {
		t.Error("the handler ran for a hook that is not media.usage")
	}
	if _, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`{}`), nil); !handled || err == nil {
		t.Errorf("no handler: handled=%v err=%v, want an error", handled, err)
	}
	if _, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`not json`), fn); !handled || err == nil {
		t.Errorf("a broken payload: handled=%v err=%v, want an error", handled, err)
	}
}

func TestDispatchMediaUsageRefusesMoreThanTheBound(t *testing.T) {
	ask := func(n int) []byte {
		ids := make([]string, n)
		for i := range ids {
			ids[i] = fmt.Sprintf("m-%d", i)
		}
		b, _ := json.Marshal(MediaUsageRequest{MediaIDs: ids})
		return b
	}
	called := false
	fn := func(context.Context, MediaUsageRequest) (MediaUsageResult, error) {
		called = true
		return MediaUsageResult{}, nil
	}
	if _, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, ask(MaxMediaUsageIDs), fn); !handled || err != nil {
		t.Fatalf("%d ids were refused: %v", MaxMediaUsageIDs, err)
	}
	called = false
	_, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, ask(MaxMediaUsageIDs+1), fn)
	if !handled || err == nil {
		t.Fatalf("%d ids: handled=%v err=%v, want a refusal", MaxMediaUsageIDs+1, handled, err)
	}
	if called {
		t.Error("the handler ran for a request over the bound")
	}
}

func TestDispatchMediaUsageDropsUsesOfIDsNotAsked(t *testing.T) {
	fn := func(context.Context, MediaUsageRequest) (MediaUsageResult, error) {
		return MediaUsageResult{Uses: []MediaUse{
			{MediaID: "someone-elses", Kind: "product", ID: "p-1", Name: "Not mine to claim", Live: true},
			{MediaID: "m-1", Kind: "product", ID: "p-7", Name: "Vase", Live: true},
			{MediaID: "", Kind: "product", ID: "p-2", Name: "No id"},
		}}, nil
	}
	out, _, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`{"media_ids":["m-1"]}`), fn)
	if err != nil {
		t.Fatal(err)
	}
	var res MediaUsageResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Uses) != 1 || res.Uses[0].MediaID != "m-1" {
		t.Errorf("kept %+v, want only the use of m-1", res.Uses)
	}
}

func TestDispatchMediaUsageCutsALongNameAtACharacter(t *testing.T) {
	long := strings.Repeat("a", MaxMediaUseNameBytes-1) + "é and more" // é is two bytes and straddles the bound
	fn := func(context.Context, MediaUsageRequest) (MediaUsageResult, error) {
		return MediaUsageResult{Uses: []MediaUse{
			{MediaID: "m-1", Kind: "product", ID: "p-1", Name: long},
			{MediaID: "m-1", Kind: "product", ID: "p-2", Name: "Vase"},
			{MediaID: "m-1", Kind: "product", ID: "p-3", Name: "bad \xff byte"},
		}}, nil
	}
	out, _, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`{"media_ids":["m-1"]}`), fn)
	if err != nil {
		t.Fatal(err)
	}
	var res MediaUsageResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Uses) != 3 {
		t.Fatalf("kept %d uses, want 3", len(res.Uses))
	}
	cut := res.Uses[0].Name
	if len(cut) > MaxMediaUseNameBytes || !utf8.ValidString(cut) || cut != strings.Repeat("a", MaxMediaUseNameBytes-1) {
		t.Errorf("a long name became %q (%d bytes), want it cut before the split character", cut, len(cut))
	}
	if res.Uses[1].Name != "Vase" {
		t.Errorf("a short name became %q", res.Uses[1].Name)
	}
	if !utf8.ValidString(res.Uses[2].Name) {
		t.Errorf("a name with a broken byte stayed broken: %q", res.Uses[2].Name)
	}
}

func TestDispatchMediaUsagePassesTheHandlersErrorOn(t *testing.T) {
	cannot := errors.New("the product table is unreachable")
	fn := func(context.Context, MediaUsageRequest) (MediaUsageResult, error) { return MediaUsageResult{}, cannot }
	out, handled, err := DispatchMediaUsage(context.Background(), MediaUsageHook, []byte(`{"media_ids":["m-1"]}`), fn)
	if !handled || !errors.Is(err, cannot) || out != nil {
		t.Errorf("handled=%v out=%s err=%v, want the handler's error so Core fails closed", handled, out, err)
	}
}
