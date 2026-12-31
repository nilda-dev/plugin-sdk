package nilda

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// A CHOICE IS A VALUE, AND ITS LABEL IS WHAT A PERSON READS (v0.100.0, EXPERIMENTAL). Choices are what a select, radio or
// tags field stores and sends; `choice_labels` says, per value, the English words a person reads in its place. The value
// stays the value everywhere — stored, posted, sent by the assistant, named by shown_when and a default. A value without
// a label is shown as it is written. A label is translated through plugin.json's `translations` by its English, as a
// field's Label is.
//
// A Core from before this installs the plugin and ignores the key, showing what it showed before — but it looks a
// choice's translation up by the value, and its `nilda plugin check` refuses a key it does not know. A plugin that
// declares choice_labels raises its nilda_compat to the first Core that has them.

// checkChoiceLabels refuses, for a manifest, labels Core would refuse: one for a value that is no choice of the field, an
// empty one, one past the bound of a choice or holding a hidden character, and two choices that would read the same — a
// choice reads as its label, else as its value, so a label may not say another choice's words either.
func checkChoiceLabels(what, key string, choices []string, labels map[string]string) error {
	values := make([]string, 0, len(labels))
	for v := range labels {
		values = append(values, v)
	}
	sort.Strings(values) // the same field is refused for the same value every time
	for _, v := range values {
		label := strings.TrimSpace(labels[v])
		switch {
		case !slices.Contains(choices, v):
			return fmt.Errorf("nilda: %s %q has a label for %q, which is not one of its choices", what, key, v)
		case label == "":
			return fmt.Errorf("nilda: %s %q has an empty label for %q; leave it out to show the value", what, key, v)
		case utf8.RuneCountInString(labels[v]) > MaxManifestLabelLen:
			return fmt.Errorf("nilda: %s %q: the label of %q is %d characters; Core's bound is %d",
				what, key, v, utf8.RuneCountInString(labels[v]), MaxManifestLabelLen)
		case hiddenRune(labels[v]):
			return fmt.Errorf("nilda: %s %q: the label of %q holds a control, invisible or direction-changing character", what, key, v)
		}
		for _, other := range choices {
			reads := strings.TrimSpace(labels[other])
			if reads == "" {
				reads = other
			}
			if other != v && reads == label {
				return fmt.Errorf("nilda: %s %q: %q and %q would both read %q", what, key, v, other, label)
			}
		}
	}
	return nil
}
