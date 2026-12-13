package siteimport

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// SNAPSHOT VERSION 6: a site's contact forms, a media file's description and parent item, a commenter's website.

func TestAFormCarriesWhatItAsksThroughTheCodec(t *testing.T) {
	site := Site{Forms: []SourceForm{{
		SourceID: "old.example#12", Hash: "1a2b3c4", Origin: "cf7", Title: "Contact",
		Fields: []SourceFormField{
			{Type: "text", Name: "your-name", Label: "Your name", Required: true},
			{Type: "select", Name: "topic", Label: "Topic", Choices: []string{"Sales", "Support"}},
			{Type: "consent", Name: "ok", Label: "I agree to the privacy policy", Required: true},
		},
		ConsentField: "ok", SubmitLabel: "Send", SuccessMessage: "Thanks!", RecipientDomain: "example.com",
	}}}
	var b bytes.Buffer
	if err := Encode(&b, &site); err != nil {
		t.Fatal(err)
	}
	var got Site
	if err := Decode(&b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Forms, site.Forms) {
		t.Fatalf("decoded %+v, want %+v", got.Forms, site.Forms)
	}
}

// A form's DELIVERY is never part of the model: no member may hold an address, a mail template or a header. The test names the
// shape so that a field added to it later is a decision somebody wrote down, not an accident.
func TestAFormHasNoPlaceForWhereItSends(t *testing.T) {
	var names []string
	for _, typ := range []reflect.Type{reflect.TypeOf(SourceForm{}), reflect.TypeOf(SourceFormField{})} {
		for i := range typ.NumField() {
			names = append(names, typ.Name()+"."+typ.Field(i).Name)
		}
	}
	want := []string{
		"SourceForm.SourceID", "SourceForm.Hash", "SourceForm.Origin", "SourceForm.Title", "SourceForm.Fields", "SourceForm.ConsentField",
		"SourceForm.SubmitLabel", "SourceForm.SuccessMessage", "SourceForm.RecipientDomain",
		"SourceFormField.Type", "SourceFormField.Name", "SourceFormField.Label", "SourceFormField.Required", "SourceFormField.Choices",
		"SourceFormField.Multiple", "SourceFormField.Placeholder",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("the form's shape is %v, want %v: a new member is reviewed for whether it carries where the form sends", names, want)
	}
}

func TestVersionSixMembersAreLeftOutWhenEmptySoOlderBytesStayTheSame(t *testing.T) {
	site := Site{
		Media: []MediaItem{{SourceID: "old.example#media:5", URL: "https://old.example/a.png"}},
		Items: []Item{{SourceID: "old.example#1", Type: "post", Comments: []Comment{{SourceID: "c1", Body: "hi"}}}},
	}
	var b bytes.Buffer
	if err := Encode(&b, &site); err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"forms"`, `"description"`, `"parent_source_id"`, `"author_url"`} {
		if strings.Contains(b.String(), member) {
			t.Errorf("an empty version 6 member was written (%s): %s", member, b.String())
		}
	}
}

func TestAMediaFileAndACommentCarryTheirVersionSixMembers(t *testing.T) {
	site := Site{
		Media: []MediaItem{{SourceID: "old.example#media:5", URL: "https://old.example/a.png", Description: "The harbour at dawn",
			ParentSourceID: "old.example#7"}},
		Items: []Item{{SourceID: "old.example#7", Type: "post", Comments: []Comment{{SourceID: "c1", Body: "hi",
			AuthorURL: "https://commenter.example/"}}}},
	}
	var b bytes.Buffer
	if err := Encode(&b, &site); err != nil {
		t.Fatal(err)
	}
	var got Site
	if err := Decode(&b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Media, site.Media) || !reflect.DeepEqual(got.Items, site.Items) {
		t.Fatalf("decoded %+v / %+v", got.Media, got.Items)
	}
}
