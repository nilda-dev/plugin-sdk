package nilda

import (
	"encoding/json"
	"fmt"
	"strings"
)

// A ROW ACTION'S, A BULK ACTION'S AND A FORM'S WAY BACK (v0.85.0; Nilda's D-120 C: everything the assistant does can be
// taken back).
//
// The site's assistant reaches a plugin through more than its abilities: it presses a list page's row buttons
// (plugin_row_action), starts its bulk actions (plugin_bulk_action) and saves its forms (plugin_form_save). Each such
// change lands on Core's AI changes ledger, and until now each said "undo it in the plugin". They declare their way
// back in the vocabulary an ability does (abilityundo.go), in the same two halves:
//
//   - THE DECLARATION, in plugin.json (Core reads it there) and at Init (InitResult.AdminPages, which Serve reads):
//     RowAction.Undo and BulkAction.Undo are an AbilityUndo; PageForm.Undo is a FormUndo.
//   - THE WAY BACK FROM ONE CALL, in that call's answer: AdminActionResult.Undo, AdminBulkActionResult.Undo and
//     AdminFormResult.Undo, a *WayBack.
//
// Serve holds both halves as it holds an ability's: Init refuses a declaration Core could not take (checkAdminUndo,
// the rules of checkAbilityUndo applied to the action as the change), and an answer's way back that its declaration
// does not call for, or that breaks it, is taken off before Core sees it — the press, run or save happened, so it
// still succeeds, and Core records it with no way back. A plugin whose Init returns no AdminPages declares nothing to
// Serve, so every answer's way back is taken off.

// FormUndo is how a form's save is taken back on Core's AI changes ledger (PageForm.Undo). The zero value declares
// nothing.
//
// plugin.json writes it as one object: {"resave": true} for an edit Core takes back itself, "create" for a new row's
// way back, and the edit's own way back flattened beside them ("by", "check", "no_undo", "compensation"):
//
//	"undo": {"resave": true, "create": {"by": "delete_product"}}
type FormUndo struct {
	// Resave takes an EDIT back by saving the row's previous values again, through your own admin.form.save, with the
	// version the row had before — so a later edit is a Conflict your save already answers, never overwritten. Core
	// keeps the values and the version itself; the save's answer carries no Undo. Not on a form with a file, gallery
	// or secret field (FormFile, FormGallery, Secret — what a save cannot simply write again), nor on one with a card
	// filled per row (FormSection.Extra), whose fields Init cannot see and which may hold a file; nor beside the edit's
	// own AbilityUndo. Needs PageForm.Edit.
	Resave bool `json:"resave,omitempty"`
	// Create is a NEW row's way back: By an ability of this plugin that removes the row (to the site's bin, as every
	// deletion the assistant can reach does), whose arguments the save's answer carries (AdminFormResult.Undo) — or
	// NoUndo with a reason. Not Bin: a save that creates a row moves nothing to the bin. Needs PageForm.Create.
	Create AbilityUndo `json:"create,omitempty"`
	// AbilityUndo is an EDIT's way back when Resave is false: By an ability with each save's arguments, with an
	// optional read Check, or NoUndo. Not Bin. Needs PageForm.Edit.
	AbilityUndo
}

// formUndoJSON is FormUndo as plugin.json writes it, the edit's keys flattened beside resave and create.
type formUndoJSON struct {
	Resave bool             `json:"resave,omitempty"`
	Create *abilityUndoJSON `json:"create,omitempty"`
	abilityUndoJSON
}

// MarshalJSON writes the declaration as plugin.json declares it (AbilityUndo's own method would otherwise stand in for
// FormUndo's, being promoted from the embedded field).
func (u FormUndo) MarshalJSON() ([]byte, error) {
	j := formUndoJSON{Resave: u.Resave, abilityUndoJSON: abilityUndoJSON(u.AbilityUndo)}
	if u.Create.declared() {
		c := abilityUndoJSON(u.Create)
		j.Create = &c
	}
	return json.Marshal(j)
}

// UnmarshalJSON reads what MarshalJSON writes.
func (u *FormUndo) UnmarshalJSON(b []byte) error {
	var j formUndoJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*u = FormUndo{Resave: j.Resave, AbilityUndo: AbilityUndo(j.abilityUndoJSON)}
	if j.Create != nil {
		u.Create = AbilityUndo(*j.Create)
	}
	return nil
}

// declared reports whether u says anything.
func (u FormUndo) declared() bool { return u != FormUndo{} }

// actionRule is the rule Core holds a row, bulk or form change to: its effect's, and an outward one for a change that
// declares none — it runs in another process that may call anything (the rule an ability with no effect gets).
func actionRule(e Effect) effectRule { return abilityRule(Ability{Effect: e}) }

// checkAdminUndo refuses a row action's, bulk action's or form's way back Core could not take, by the rules an
// ability's is held to (checkUndo) with the action as the change, and those only an action has: a button that changes
// nothing (EffectNone) or that only a person presses declares none, a bulk run is not taken back from the bin, a form
// declares only what it does (an edit's way back needs Edit, a new row's Create), and Resave cannot write a file, a
// gallery or a secret again — nor a form with an extra card (FormSection.Extra), whose fields only a load answers.
func checkAdminUndo(pages []AdminPage, abilities []Ability) error {
	other := undoAbilities(abilities)
	for _, p := range pages {
		for _, a := range p.Actions {
			if !a.Undo.declared() {
				continue
			}
			subject := fmt.Sprintf("row action %q of page %q", a.Key, p.Key)
			switch {
			case a.Effect == EffectNone:
				return fmt.Errorf("%s declares the effect none: a press changes nothing to take back — declare no Undo",
					subject)
			case ruleOf(a.Effect).humanOnly:
				return fmt.Errorf("%s is a person's own act (effect %q): the assistant never presses it, so Core's AI "+
					"changes ledger never records it — declare no Undo", subject, a.Effect)
			}
			if err := checkUndo(subject, a.Effect, actionRule(a.Effect), a.Undo, other); err != nil {
				return err
			}
		}
		for _, b := range p.BulkActions {
			if !b.Undo.declared() {
				continue
			}
			subject := fmt.Sprintf("bulk action %q of page %q", b.Key, p.Key)
			if b.Undo.Bin {
				return fmt.Errorf("%s says its run went to the bin (Bin): a run bins many rows and a way back names "+
					"one — declare By, an ability that takes back the whole run by its run id", subject)
			}
			if err := checkUndo(subject, "", actionRule(""), b.Undo, other); err != nil {
				return err
			}
		}
		if p.Form == nil || !p.Form.Undo.declared() {
			continue
		}
		if err := checkFormUndo(p.Key, *p.Form, other); err != nil {
			return err
		}
	}
	return nil
}

// checkFormUndo is one form's way back: an edit's (Resave, or the embedded AbilityUndo) and a new row's (Create).
func checkFormUndo(page string, f PageForm, other undoNamer) error {
	subject := fmt.Sprintf("the form of page %q", page)
	u := f.Undo
	edit := u.AbilityUndo
	if (u.Resave || edit.declared()) && !f.Edit {
		return fmt.Errorf("%s declares how an edit is taken back, and edits no row (Edit is false)", subject)
	}
	if u.Create.declared() && !f.Create {
		return fmt.Errorf("%s declares how a new row is taken back (Create), and creates no row (Create is false)",
			subject)
	}
	switch {
	case u.Resave && edit.declared():
		return fmt.Errorf("%s takes an edit back by saving it again (Resave) and by another way (%s) — choose one",
			subject, describeUndo(edit))
	case u.Resave && hasExtraCard(f):
		return fmt.Errorf("%s takes an edit back by saving the previous values again (Resave), and has a card you "+
			"fill per row (FormSection.Extra) whose fields Init cannot see — one may be a file, which a save cannot "+
			"simply write again; declare By, an ability that puts the edit back", subject)
	case u.Resave:
		if key, what := unresavable(f.Fields); key != "" {
			return fmt.Errorf("%s takes an edit back by saving the previous values again (Resave), and its field %q "+
				"is %s, which a save cannot simply write again — declare By, an ability that puts the edit back",
				subject, key, what)
		}
	case edit.Bin:
		return fmt.Errorf("%s says an edit went to the bin (Bin): a save changes a row and moves none to the bin — "+
			"declare Resave or By", subject)
	case edit.declared():
		if err := checkUndo(subject+"'s edit", "", actionRule(""), edit, other); err != nil {
			return err
		}
	}
	if !u.Create.declared() {
		return nil
	}
	if u.Create.Bin {
		return fmt.Errorf("%s says a new row went to the bin (create.bin): a save that creates a row moves none to "+
			"the bin — declare create.by, the ability that removes the row", subject)
	}
	return checkUndo(subject+"'s new row", "", actionRule(""), u.Create, other)
}

// hasExtraCard reports whether f declares a card its load fills per row (FormSection.Extra).
func hasExtraCard(f PageForm) bool {
	for _, s := range f.Sections {
		if s.Extra {
			return true
		}
	}
	return false
}

// unresavable names the first field (a repeater's sub-field included, as "variants.file") that Resave could not write
// again, and what it is; "" when there is none.
func unresavable(fields []FormField) (key, what string) {
	for _, f := range fields {
		switch {
		case f.Secret:
			return f.Key, "a secret, loaded empty and never read back"
		case f.Type == FormFile:
			return f.Key, "a file"
		case f.Type == FormGallery:
			return f.Key, "a gallery"
		}
		if k, w := unresavable(f.Fields); k != "" {
			return f.Key + "." + k, w
		}
	}
	return "", ""
}

// describeUndo names what a declaration says, for a refusal.
func describeUndo(u AbilityUndo) string {
	switch {
	case u.By != "":
		return fmt.Sprintf("by %q", u.By)
	case u.NoUndo != "":
		return fmt.Sprintf("no_undo %q", u.NoUndo)
	case u.Bin:
		return "bin"
	}
	return "a check or a compensation alone"
}

// adminWayBacks are the admin pages' declarations Serve holds each answer's way back to: row actions and bulk actions
// by page and key, forms by page. The first declaration of a page or an action wins, as Core reads the manifest.
type adminWayBacks struct {
	rows  map[[2]string]AbilityUndo
	bulk  map[[2]string]AbilityUndo
	forms map[string]FormUndo
}

// declaredAdminWayBacks indexes what the Init's admin pages declare.
func declaredAdminWayBacks(pages []AdminPage) adminWayBacks {
	w := adminWayBacks{rows: map[[2]string]AbilityUndo{}, bulk: map[[2]string]AbilityUndo{}, forms: map[string]FormUndo{}}
	for _, p := range pages {
		for _, a := range p.Actions {
			if _, seen := w.rows[[2]string{p.Key, a.Key}]; !seen {
				w.rows[[2]string{p.Key, a.Key}] = a.Undo
			}
		}
		for _, b := range p.BulkActions {
			if _, seen := w.bulk[[2]string{p.Key, b.Key}]; !seen {
				w.bulk[[2]string{p.Key, b.Key}] = b.Undo
			}
		}
		if _, seen := w.forms[p.Key]; !seen && p.Form != nil {
			w.forms[p.Key] = p.Form.Undo
		}
	}
	return w
}

// keep holds an admin hook's answer to its declaration: a row press's, a bulk batch's and a form save's way back must
// be one its declaration calls for and must fit it; a form load's is always taken off (a load changes nothing), and so
// is a save's that saved nothing (Errors or Conflict). Any other hook's answer is returned as it is.
func (w adminWayBacks) keep(hook string, payload []byte, args argSchemas, out []byte) []byte {
	var check func(json.RawMessage) error
	switch hook {
	case AdminActionHook:
		var a AdminAction
		_ = json.Unmarshal(payload, &a)
		decl := w.rows[[2]string{a.Page, a.Action}]
		check = func(raw json.RawMessage) error {
			return checkDeclaredWayBack(fmt.Sprintf("row action %q of page %q", a.Action, a.Page), decl, args, raw)
		}
	case AdminBulkActionHook:
		var b AdminBulkAction
		_ = json.Unmarshal(payload, &b)
		decl := w.bulk[[2]string{b.Page, b.Action}]
		check = func(raw json.RawMessage) error {
			return checkDeclaredWayBack(fmt.Sprintf("bulk action %q of page %q", b.Action, b.Page), decl, args, raw)
		}
	case AdminFormLoadHook:
		check = func(json.RawMessage) error {
			return fmt.Errorf("a form's load changes nothing, so it has no way back")
		}
	case AdminFormSaveHook:
		var req AdminFormRequest
		_ = json.Unmarshal(payload, &req)
		form := w.forms[req.Page]
		subject, decl := fmt.Sprintf("the form of page %q's edit", req.Page), form.AbilityUndo
		if req.ID == "" {
			subject, decl = fmt.Sprintf("the form of page %q's new row", req.Page), form.Create
		} else if form.Resave {
			decl = AbilityUndo{} // Core keeps the previous values itself
		}
		check = func(raw json.RawMessage) error {
			if savedNothing(out) {
				return fmt.Errorf("the save answered errors or a conflict and saved nothing, so it has no way back")
			}
			return checkDeclaredWayBack(subject, decl, args, raw)
		}
	default:
		return out
	}
	return keepWayBack(hook, out, check)
}

// checkDeclaredWayBack is one answer's way back against its action's declaration: one the declaration calls for (By or
// Bin), fitting it.
func checkDeclaredWayBack(subject string, decl AbilityUndo, args argSchemas, raw json.RawMessage) error {
	if !decl.carriesWayBack() {
		return fmt.Errorf("%s declares no inverse (By) or bin (Bin) at Init (InitResult.AdminPages), so its answer "+
			"carries no way back", subject)
	}
	return checkWayBack(decl, args, raw)
}

// savedNothing reports whether a form save's answer says it saved nothing: errors, or a conflict.
func savedNothing(out []byte) bool {
	var res struct {
		Errors   []json.RawMessage `json:"errors"`
		Conflict json.RawMessage   `json:"conflict"`
	}
	if json.Unmarshal(out, &res) != nil {
		return false
	}
	c := strings.TrimSpace(string(res.Conflict))
	return len(res.Errors) > 0 || (c != "" && c != "null")
}

// UndoWarnings names every change a plugin offers the site's assistant that declares no way back (v0.85.0): an ability
// that changes something (not read or analyze), a row action that changes something (not EffectNone), a bulk action,
// and a form that creates or edits rows without a create or edit way back. A person's own acts (EffectCredential,
// EffectSignIn, EffectDeletePermanent) are left out — the assistant never performs them. These are warnings, never
// errors: Core says "undo it in the plugin" of such a change, as it always has. NoUndo is a declaration, so a change
// that declares there is no way back is not warned about. Serve logs them at Init in one line, and
// nildatest.ManifestAdminUndo writes them to the test log.
func UndoWarnings(abilities []Ability, pages []AdminPage) []string {
	var out []string
	for _, a := range abilities {
		if !changesNothing(a.Class) && !abilityRule(a).humanOnly && !a.Undo.declared() {
			out = append(out, fmt.Sprintf("ability %q changes something and declares no Undo", a.Name))
		}
	}
	for _, p := range pages {
		for _, a := range p.Actions {
			if a.Effect != EffectNone && !ruleOf(a.Effect).humanOnly && !a.Undo.declared() {
				out = append(out, fmt.Sprintf("row action %q of page %q changes something and declares no Undo",
					a.Key, p.Key))
			}
		}
		for _, b := range p.BulkActions {
			if !b.Undo.declared() {
				out = append(out, fmt.Sprintf("bulk action %q of page %q changes rows and declares no Undo",
					b.Key, p.Key))
			}
		}
		if f := p.Form; f != nil {
			if f.Edit && !f.Undo.Resave && !f.Undo.AbilityUndo.declared() {
				out = append(out, fmt.Sprintf("the form of page %q edits rows and declares no way back for an edit "+
					"(undo.resave or undo.by)", p.Key))
			}
			if f.Create && !f.Undo.Create.declared() {
				out = append(out, fmt.Sprintf("the form of page %q creates rows and declares no way back for a new "+
					"row (undo.create)", p.Key))
			}
		}
	}
	return out
}
