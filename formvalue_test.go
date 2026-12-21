package nilda

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"math"
	"reflect"
	"strings"
	"testing"
)

const testMediaID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"

func bound(n float64) *float64 { return &n }

// What each field type takes, and the shape and the words the caller gets back.
func TestCheckFormValueHoldsAValueToItsField(t *testing.T) {
	list := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = "x"
		}
		return out
	}
	for _, c := range []struct {
		name  string
		field FormField
		in    any
		want  any
		says  string // part of the refusal; "" fits
	}{
		{"nil fits every field", FormField{Type: SettingNumber}, nil, nil, ""},
		{"text", FormField{Type: SettingText}, "Flour", "Flour", ""},
		{"text at the bound, in characters", FormField{Type: SettingText}, strings.Repeat("آ", 2000), strings.Repeat("آ", 2000), ""},
		{"text past it", FormField{Type: SettingText}, strings.Repeat("آ", 2001), nil, "at most 2000 characters"},
		{"the field's own length narrows", FormField{Type: SettingText, MaxLength: 3}, "abcd", nil, "at most 3 characters"},
		{"…and never widens", FormField{Type: SettingText, MaxLength: 9000}, strings.Repeat("a", 2001), nil, "at most 2000 characters"},
		{"a long text", FormField{Type: SettingTextarea}, strings.Repeat("a", 20001), nil, "at most 20000 characters"},
		{"not text", FormField{Type: SettingText}, 3.0, nil, "must be text"},
		{"an address", FormField{Type: SettingEmail}, "a@example.com", "a@example.com", ""},
		{"an address with a name", FormField{Type: SettingEmail}, "A <a@example.com>", nil, "must be an email address"},
		{"an empty address", FormField{Type: SettingEmail}, "", "", ""},
		{"a script", FormField{Type: SettingURL}, "javascript:alert(1)", nil, "must be a web address"},
		{"a web address", FormField{Type: SettingURL}, "https://example.com/a", "https://example.com/a", ""},
		{"a number", FormField{Type: SettingNumber}, 1.5, 1.5, ""},
		{"a json.Number", FormField{Type: SettingNumber}, json.Number("1.5"), 1.5, ""},
		{"a number as text", FormField{Type: SettingNumber}, "1.5", nil, "must be a number"},
		{"not a number", FormField{Type: SettingNumber}, math.NaN(), nil, "must be a number"},
		{"money is whole cents", FormField{Type: FormMoney}, 2000.0, int64(2000), ""},
		{"money with a fraction", FormField{Type: FormMoney}, 19.99, nil, "whole number of cents"},
		{"past 2^53", FormField{Type: FormMoney, Min: bound(0)}, 1e19, nil, "is too large"},
		{"under Min", FormField{Type: FormMoney, Min: bound(0)}, -1.0, nil, "must be at least 0"},
		{"over Max", FormField{Type: SettingNumber, Max: bound(90)}, 90.5, nil, "must be at most 90"},
		{"a switch", FormField{Type: SettingBoolean}, false, false, ""},
		{"a switch as text", FormField{Type: SettingBoolean}, "false", nil, "must be on or off"},
		{"a choice", FormField{Type: SettingSelect, Choices: []string{"active"}}, "active", "active", ""},
		{"no such choice", FormField{Type: SettingSelect, Choices: []string{"active"}}, "live", nil, "one of the choices"},
		{"a date", FormField{Type: FormDate}, "2026-02-28", "2026-02-28", ""},
		{"no such day", FormField{Type: FormDate}, "2026-02-30", nil, "must be a date"},
		{"a time without a zone", FormField{Type: FormDateTime}, "2026-02-28T10:00:00", nil, "must be a date and time"},
		{"a picture", FormField{Type: FormImage}, testMediaID, testMediaID, ""},
		{"no picture", FormField{Type: FormImage}, "", "", ""},
		{"a picture by address", FormField{Type: FormImage}, "https://evil.example/x.png", nil, "must be a picture from Media"},
		{"a file by address", FormField{Type: FormFile}, "https://evil.example/x.exe", nil, "must be a file from Media"},
		{"tags from a decoded list", FormField{Type: FormTags}, []any{"a", "b"}, []string{"a", "b"}, ""},
		{"tags from a typed list", FormField{Type: FormTags}, []string{"a"}, []string{"a"}, ""},
		{"a tag not offered", FormField{Type: FormTags, Choices: []string{"a"}}, []any{"b"}, nil, "among the choices"},
		{"a long tag", FormField{Type: FormTags}, []any{strings.Repeat("a", 121)}, nil, "at most 120 characters"},
		{"a list that is not words", FormField{Type: FormTags}, []any{1.0}, nil, "a list of words"},
		{"a long list", FormField{Type: FormGallery}, list(101), nil, "at most 100 items"},
		{"a row", FormField{Type: FormReference}, "p-1", "p-1", ""},
		{"a row id past its bound", FormField{Type: FormReference}, strings.Repeat("a", 257), nil, "one of the rows offered"},
		{"several rows", FormField{Type: FormReference, Multiple: true}, []any{"p-1"}, []string{"p-1"}, ""},
		{"several rows, one past the bound", FormField{Type: FormReference, Multiple: true}, []any{strings.Repeat("a", 257)}, nil,
			"one of the rows offered"},
		{"too many repeater rows", FormField{Type: FormRepeater}, list(201), nil, "at most 200 rows"},
		{"a figure takes nothing", FormField{Type: FormStat}, "146", nil, "not a field this form can take"},
		{"an unknown type takes nothing", FormField{Type: "colour_wheel"}, "x", nil, "not a field this form can take"},
	} {
		got, says := CheckFormValue(c.field, c.in)
		if !reflect.DeepEqual(got, c.want) || (says == "") != (c.says == "") || !strings.Contains(says, c.says) {
			t.Errorf("%s: CheckFormValue = %#v, %q; want %#v and %q", c.name, got, says, c.want, c.says)
		}
	}
}

// Every type a form may declare that takes a value has a rule: a type added to the vocabulary and not to the rule
// would be refused at every door.
func TestEveryFormFieldTypeHasAValueRule(t *testing.T) {
	const none = "is not a field this form can take"
	for _, typ := range FormFieldTypes() {
		takes := typ != FormStat && typ != SettingMessage
		if _, says := CheckFormValue(FormField{Type: typ}, struct{}{}); (says != none) != takes {
			t.Errorf("a %s field answers %q; it takes a value: %v", typ, says, takes)
		}
	}
}

func TestEmptyFormValueIsWhatAnswersNothing(t *testing.T) {
	for _, v := range []any{nil, "", " \t\n", []any{}, []string{}} {
		if !EmptyFormValue(v) {
			t.Errorf("%#v answers something", v)
		}
	}
	for _, v := range []any{"a", 0.0, int64(0), false, []any{""}, []string{""}} {
		if EmptyFormValue(v) {
			t.Errorf("%#v answers nothing", v)
		}
	}
}

// ONE RULE, HELD TO CORE'S (plugin-commerce's security backlog row 341). Either Core's form door calls CheckFormValue,
// and there is nothing to compare, or it still has its own checkFormValue, and then the two are the same code: a change
// to either alone turns this red. The two bounds Core keeps for its other doors are compared whichever it is.
func TestTheFormValueRuleIsCores(t *testing.T) {
	where := []string{"internal", "plugin", "adminform.go"}
	core := coreSource(t, where...)
	door := funcSource(t, core, "checkFormValue", nil)
	switch {
	case strings.Contains(door, "return nilda.CheckFormValue("):
		if n := strings.Count(door, "\n"); n > 2 {
			t.Errorf("core's checkFormValue calls the SDK's rule and does more beside it:\n%s", door)
		}
		if !strings.Contains(funcSource(t, core, "checkFormValues", nil), "checkFormValue(f, v)") {
			t.Error("core's checkFormValues no longer holds each value to checkFormValue — repoint this guard")
		}
	default:
		ours := readText(t, "formvalue.go")
		for _, p := range []struct{ core, sdk string }{{"checkFormValue", "CheckFormValue"}, {"stringList", "formStringList"},
			{"emptyValue", "EmptyFormValue"}} {
			names := map[string]string{"contains": "slices.Contains", "uuidLiteral": "formMediaID", "datePattern": "formDatePattern",
				"stringList": "formStringList"}
			if a, b := funcSource(t, core, p.core, names), funcSource(t, ours, p.sdk, nil); a != b {
				t.Errorf("core's %s is not the SDK's %s any more: change them together\n--- core\n%s\n--- sdk\n%s", p.core, p.sdk, a, b)
			}
		}
		flat := strings.Join(strings.Fields(core), " ")
		for name, n := range map[string]string{"maxFormTextLen": fmt.Sprint(maxFormTextLen), "maxFormTextareaLen": fmt.Sprint(maxFormTextareaLen),
			"maxFormListItems": fmt.Sprint(maxFormListItems), "maxRepeaterRows": fmt.Sprint(maxRepeaterRows), "maxFormNumber": "1<<53 - 1"} {
			if !strings.Contains(flat, " "+name+" = "+n+" ") {
				t.Errorf("core's %s is not %s, the SDK's", name, n)
			}
		}
		if !strings.Contains(core, "datePattern = regexp.MustCompile(`"+formDatePattern.String()+"`)") {
			t.Error("core's date is not the SDK's")
		}
	}
	if rows := strings.Join(strings.Fields(coreSource(t, "internal", "plugin", "adminlist.go")), " "); !strings.Contains(rows,
		fmt.Sprintf(" maxRowIDLen = %d ", maxRowIDLen)) {
		t.Errorf("core bounds a row id at something other than %d bytes", maxRowIDLen)
	}
	if !strings.Contains(coreSource(t, "internal", "plugin", "schema_tables.go"),
		"uuidLiteral = regexp.MustCompile(`"+formMediaID.String()+"`)") {
		t.Error("core's media id is not the SDK's")
	}
}

// funcSource is one function's body as gofmt prints it, without comments, with the SDK's package name taken off and
// names replaced — so two copies of one rule compare equal whatever they call their helpers.
func funcSource(t *testing.T, src, name string, names map[string]string) string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "source.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != name {
			continue
		}
		delegates := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := x.X.(*ast.Ident); ok && pkg.Name == "nilda" && x.Sel.Name == "CheckFormValue" {
					delegates = true
				}
			case *ast.Ident:
				if to, ok := names[x.Name]; ok {
					x.Name = to
				}
			}
			return true
		})
		var b bytes.Buffer
		if err := printer.Fprint(&b, token.NewFileSet(), fn.Body); err != nil {
			t.Fatal(err)
		}
		if delegates {
			return b.String()
		}
		return strings.ReplaceAll(b.String(), "nilda.", "")
	}
	t.Fatalf("no func %s there any more — repoint this guard", name)
	return ""
}
