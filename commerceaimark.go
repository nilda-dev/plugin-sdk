package nilda

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// THE AI MARK ON A PRODUCT'S WORDS (v0.80.0, EXPERIMENTAL until Core draws it).
//
// EU AI Act Art. 50(2) asks that text an AI system generated be marked, in a machine-readable form, as artificially
// generated. Core already marks its own pages whose words the site's assistant wrote. A storefront product widget is
// drawn by Core from a CommerceProduct, though, and before this field the product carried no word about who wrote it:
// a product whose title and description the assistant wrote was drawn on the public shop page unmarked. The shop knows
// (it keeps the record when the assistant writes); Core draws the page; this is the field between them.

// Bounds on a CommerceAIRecord, in characters: it is written into a page that is cached and shared.
const (
	// MaxCommerceAICapability bounds CommerceAIRecord.Capability.
	MaxCommerceAICapability = 64
	// MaxCommerceAIModel bounds CommerceAIRecord.Model.
	MaxCommerceAIModel = 128
)

// CommerceAIRecord says the words a product is drawn with — its title, excerpt and description, in the language they
// were answered in — were written by the site's assistant, not by a person. It is the same record Core keeps for its
// own AI-written content (Core's aiprovenance.Record, the same keys): which capability wrote them, the model when it
// is known, and when, when that is known.
//
// A CommerceProduct carries it as AIGenerated, and NIL MEANS A PERSON'S WORDS: there is nothing to mark. Send it only
// when you hold the record; never invent one, and never send one for words a person has since rewritten — the record
// goes with the words, not with the product. Core draws the mark from it in the form it uses for its own pages; you
// never format the mark yourself.
type CommerceAIRecord struct {
	// Capability is what wrote the words, as your record holds it (the capability or ability the assistant used) —
	// a short token of printable ASCII with no space, at most MaxCommerceAICapability characters.
	Capability string `json:"capability"`
	// Model is the AI model that wrote them, when your record knows it ("" when it does not) — one plain line of at
	// most MaxCommerceAIModel characters.
	Model string `json:"model,omitempty"`
	// At is when they were written, when your record knows it. The zero time is "not known" and is LEFT OFF THE WIRE —
	// never sent as the year 1 — exactly as Core writes its own record.
	At time.Time `json:"at,omitzero"`
}

// Validate checks a record before a product carrying it leaves your plugin; CommerceProduct.Validate calls it.
func (r CommerceAIRecord) Validate() error {
	if r.Capability == "" || utf8.RuneCountInString(r.Capability) > MaxCommerceAICapability {
		return fmt.Errorf("capability is 1 to %d characters", MaxCommerceAICapability)
	}
	for _, c := range r.Capability {
		if c <= ' ' || c > '~' {
			return fmt.Errorf("capability %q is a token of printable ASCII with no space", r.Capability)
		}
	}
	if !commerceLine(r.Model, MaxCommerceAIModel) || (r.Model != "" && strings.TrimSpace(r.Model) != r.Model) {
		return fmt.Errorf("model is one plain line of at most %d characters, with no space around it", MaxCommerceAIModel)
	}
	return nil
}
