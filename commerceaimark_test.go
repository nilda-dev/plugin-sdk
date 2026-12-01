package nilda

import (
	"strings"
	"testing"
	"time"
)

// CM-82: a product whose words the site's assistant wrote carries the record to Core, which draws the AI mark from it
// (EU AI Act Art. 50(2)); a person's words carry nothing, and a record Core could not honestly print is refused here.
func TestAProductCarriesTheAIRecordOfItsWords(t *testing.T) {
	at := time.Date(2026, 11, 30, 9, 15, 0, 0, time.UTC)
	written := mug()
	written.AIGenerated = &CommerceAIRecord{Capability: "commerce.product_write", Model: "claude-x", At: at}

	for _, hook := range []string{HookCommerceProduct, HookCommerceProducts} {
		got, err := dispatchShop(t, oneProductShop{p: written}, hook, `{"id":"mug"}`)
		if err != nil {
			t.Fatalf("%s: a product with a whole AI record was refused: %v", hook, err)
		}
		want := `"ai_generated":{"capability":"commerce.product_write","model":"claude-x","at":"2026-11-30T09:15:00Z"}`
		if !strings.Contains(got, want) {
			t.Errorf("%s: the answer lacks %s:\n%s", hook, want, got)
		}
	}

	// The model is optional: a record that does not know it still marks the words.
	unknown := mug()
	unknown.AIGenerated = &CommerceAIRecord{Capability: "commerce.product_write", At: at}
	got, err := dispatchShop(t, oneProductShop{p: unknown}, HookCommerceProduct, `{"id":"mug"}`)
	if err != nil || !strings.Contains(got, `"ai_generated":{"capability":"commerce.product_write","at":"2026-11-30T09:15:00Z"}`) {
		t.Errorf("a record with no model did not travel as one (err %v):\n%s", err, got)
	}

	// A record that does not know when: valid, and the time is left off the wire rather than written as the year 1 —
	// Core's own record (aiprovenance.Record) keeps "at" omitzero.
	undated := mug()
	undated.AIGenerated = &CommerceAIRecord{Capability: "commerce.product_write", Model: "claude-x"}
	got, err = dispatchShop(t, oneProductShop{p: undated}, HookCommerceProduct, `{"id":"mug"}`)
	if err != nil {
		t.Fatalf("a record with no time was refused: %v", err)
	}
	if !strings.Contains(got, `"ai_generated":{"capability":"commerce.product_write","model":"claude-x"}`) || strings.Contains(got, "0001-01-01") {
		t.Errorf("a record with no time did not travel without its time:\n%s", got)
	}

	// A person's words: nil, and nothing on the wire — what an older plugin sends, so an older Core and a newer one
	// read the same unmarked product.
	got, err = dispatchShop(t, oneProductShop{p: mug()}, HookCommerceProduct, `{"id":"mug"}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "ai_generated") {
		t.Errorf("a person's words carried an AI record:\n%s", got)
	}

	bad := map[string]func(*CommerceAIRecord){
		"no capability":             func(r *CommerceAIRecord) { r.Capability = "" },
		"a capability with a space": func(r *CommerceAIRecord) { r.Capability = "product write" },
		"a capability past 64":      func(r *CommerceAIRecord) { r.Capability = strings.Repeat("c", MaxCommerceAICapability+1) },
		"a capability not ASCII":    func(r *CommerceAIRecord) { r.Capability = "écrire" },
		"a model on two lines":      func(r *CommerceAIRecord) { r.Model = "claude\nx" },
		"a model past 128":          func(r *CommerceAIRecord) { r.Model = strings.Repeat("m", MaxCommerceAIModel+1) },
		"a model padded":            func(r *CommerceAIRecord) { r.Model = " claude-x" },
		"a bidi override in a model": func(r *CommerceAIRecord) {
			r.Model = "claude\u202ex"
		},
	}
	for name, breakIt := range bad {
		p := mug()
		rec := *written.AIGenerated
		breakIt(&rec)
		p.AIGenerated = &rec
		if _, err := dispatchShop(t, oneProductShop{p: p}, HookCommerceProduct, `{"id":"mug"}`); err == nil {
			t.Errorf("%s: the product left the plugin", name)
		} else if !strings.Contains(err.Error(), "ai_generated") {
			t.Errorf("%s: refused without naming ai_generated: %v", name, err)
		}
	}
}
