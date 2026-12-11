package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

// --- object ---

// objectEditor renders the fields of an object variable as a vertical
// scrollable list and forwards keystrokes to the focused field's sub-editor.
// The user navigates fields with ↑/↓ and edits them in place with the
// widget that matches the field's type (space toggles a bool, typing fills
// a string, +/- steps a number, etc.).
//
// For fields whose own type is a collection (object/map/list/set) pressing
// Enter drills into the sub-editor. Esc returns to the parent field list.
type objectEditor struct {
	v        *tfvars.Variable
	original cty.Value
	base     cty.Value
	fields   []objectFieldRow
	cursor   int

	// drilledIn is non-nil when the user has pressed Enter on a collection
	// field, delegating all input/view to that field's sub-editor. Esc
	// exits the drill-in and returns to the field list.
	drilledIn      Editor
	drilledInField int // index into fields
}

type objectFieldRow struct {
	Name     string
	Type     *tftypes.Type
	Optional bool
	// HasDefault and Default mirror the declared optional(T, default) on
	// the underlying type, so ResetFocused can rebuild the sub-editor with
	// the right starting value without re-parsing the type expression.
	HasDefault bool
	Default    cty.Value
	editor     Editor
	changed    bool
	reset      bool
}

func newObjectEditor(v *tfvars.Variable, current cty.Value) *objectEditor {
	if current == cty.NilVal && v.HasDefault {
		current = v.Default
	}
	oe := &objectEditor{v: v, original: current}
	if v.Type == nil {
		return oe
	}
	curMap := map[string]cty.Value{}
	source := current
	if source != cty.NilVal && source.IsNull() && v.HasDefault && !v.Nullable {
		source = v.Default
	}
	oe.base = source
	if source != cty.NilVal && source.IsKnown() && !source.IsNull() && (source.Type().IsObjectType() || source.Type().IsMapType()) {
		curMap = source.AsValueMap()
	}
	for _, name := range v.Type.AttrOrder {
		attr := v.Type.Attributes[name]
		row := objectFieldRow{
			Name:       name,
			Type:       attr.Type,
			Optional:   attr.Optional,
			HasDefault: attr.HasDefault,
			Default:    attr.Default,
		}
		fv := curMap[name]
		row.editor = newFieldEditor(name, attr.Type, attr.HasDefault, attr.Default, fv)
		oe.fields = append(oe.fields, row)
	}
	oe.applyFieldFocus() // only the field under the cursor shows a caret
	return oe
}

// newFieldEditor picks the widget for one object field. A nested `map(string)`
// gets the line form rather than the two-column grid: as one field among
// several the grid hides the keys behind a count and spends two columns on
// what are usually single words. See editor_maplines.go.
func newFieldEditor(name string, typ *tftypes.Type, hasDefault bool, def, current cty.Value) Editor {
	v := &tfvars.Variable{
		Name:       name,
		Type:       typ,
		HasDefault: hasDefault,
		Default:    def,
		// Optional attribute defaults apply to null as well as missing values.
		Nullable: false,
	}
	if typ != nil && typ.Kind == tftypes.KindMap && typ.Element != nil && typ.Element.Kind == tftypes.KindString {
		return newLineEditor(v, current)
	}
	if typ != nil && (typ.Kind == tftypes.KindList || typ.Kind == tftypes.KindSet) && typ.Element != nil && typ.Element.Kind == tftypes.KindNumber {
		return newNumberLineEditor(v, current)
	}
	return newEditor(v, current)
}

// ResetFocused restores the focused editable field to its declared default.
func (e *objectEditor) ResetFocused() { e.resetFocused() }

func (e *objectEditor) resetFocused() bool {
	if e.drilledIn != nil {
		if sub, ok := e.drilledIn.(interface{ resetFocused() bool }); ok {
			f := &e.fields[e.drilledInField]
			before := editorValue(f.editor)
			if sub.resetFocused() {
				if !sameEditorValue(before, editorValue(f.editor)) {
					f.changed, f.reset = true, false
				}
				return true
			}
		}
	}
	if e.cursor < 0 || e.cursor >= len(e.fields) {
		return false
	}
	f := &e.fields[e.cursor]
	if _, editable := f.editor.(EditorWithValue); !editable {
		return true
	}
	alreadyDefault := false
	if !f.changed {
		current := cty.NilVal
		if e.base != cty.NilVal && e.base.IsKnown() && !e.base.IsNull() && (e.base.Type().IsObjectType() || e.base.Type().IsMapType()) {
			current = e.base.AsValueMap()[f.Name]
		}
		alreadyDefault = current == cty.NilVal || (f.Optional && current.IsNull())
	}
	f.editor = newFieldEditor(f.Name, f.Type, f.HasDefault, f.Default, cty.NilVal)
	if !alreadyDefault {
		f.changed, f.reset = true, true
	}
	if e.drilledIn != nil {
		e.drilledIn = f.editor
	}
	e.applyFieldFocus()
	return true
}

func editorValue(ed Editor) cty.Value {
	if v, ok := ed.(EditorWithValue); ok {
		return v.CurrentValue()
	}
	return cty.NilVal
}

func sameEditorValue(a, b cty.Value) bool {
	if a == cty.NilVal || b == cty.NilVal {
		return a == cty.NilVal && b == cty.NilVal
	}
	return a.RawEquals(b)
}

// updateField records value changes, not caret or collection navigation.
func (e *objectEditor) updateField(i int, msg tea.Msg) tea.Cmd {
	f := &e.fields[i]
	before := editorValue(f.editor)
	ed, cmd := f.editor.Update(msg)
	f.editor = ed
	after := editorValue(ed)
	changed := !sameEditorValue(before, after)
	// A bool widget can explicitly select false even when its placeholder is false.
	if _, ok := ed.(*boolEditor); ok {
		if k, ok := msg.(tea.KeyMsg); ok {
			switch k.String() {
			case " ", "enter", "t", "y", "f", "n":
				changed = true
			}
		}
	}
	if changed {
		f.changed, f.reset = true, false
	}
	return cmd
}

// Update routes key events. When drilled into a collection field, all input
// is delegated to the sub-editor (Esc exits). Otherwise, arrow keys move the
// field cursor; Enter on a collection field drills in; everything else is
// forwarded to the focused scalar field's sub-editor.
func (e *objectEditor) Update(msg tea.Msg) (Editor, tea.Cmd) {
	// Reconcile caret visibility to the field cursor on every update, so
	// only the field the user is on ever shows a cursor (see applyFieldFocus).
	defer e.applyFieldFocus()
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return e, nil
	}

	// --- Drilled-in mode: delegate everything except Esc, which pops one
	// level (ADR-0023 §3). If the sub-editor is itself drilled deeper, let
	// it absorb the Esc; otherwise close this drill level.
	if e.drilledIn != nil {
		if k.Type == tea.KeyEscape {
			if tp, ok := e.drilledIn.(depthProvider); ok && !tp.AtTopLevel() {
				cmd := e.updateField(e.drilledInField, msg)
				e.drilledIn = e.fields[e.drilledInField].editor
				return e, cmd
			}
			e.drilledIn = nil
			return e, nil
		}
		cmd := e.updateField(e.drilledInField, msg)
		e.drilledIn = e.fields[e.drilledInField].editor
		return e, cmd
	}

	// --- Field-list jumps (Ctrl+Home/Ctrl+End). No bare-letter aliases: they
	// would shadow characters typed into a scalar field (ADR-0020 §3, as with
	// plain Home/End below).
	keyStr := k.String()
	switch {
	case keyStr == "ctrl+home":
		e.cursor = 0
		return e, nil
	case keyStr == "ctrl+end":
		e.cursor = len(e.fields) - 1
		if e.cursor < 0 {
			e.cursor = 0
		}
		return e, nil
	}

	switch k.Type {
	case tea.KeyUp:
		if e.cursor > 0 {
			e.cursor--
		}
		return e, nil
	case tea.KeyDown:
		if e.cursor < len(e.fields)-1 {
			e.cursor++
		}
		return e, nil
	case tea.KeyHome, tea.KeyEnd:
		// ADR-0020 §3: Home/End belong to the focused cell when one is
		// active. Field-list jumps move to g/G or Ctrl+Home/Ctrl+End
		// (handled above). Fall through to the sub-editor forwarding below
		// when the focused field has a caret; for collection fields (no
		// caret), still treat Home/End as field jumps.
		if !objectFieldHasCellInput(e.focusedField()) {
			if k.Type == tea.KeyHome {
				e.cursor = 0
			} else {
				e.cursor = len(e.fields) - 1
			}
			return e, nil
		}
	case tea.KeyPgUp:
		e.cursor -= 5
		if e.cursor < 0 {
			e.cursor = 0
		}
		return e, nil
	case tea.KeyPgDown:
		e.cursor += 5
		if e.cursor >= len(e.fields) {
			e.cursor = len(e.fields) - 1
		}
		return e, nil
	case tea.KeyEnter:
		// Drill into collection fields on Enter.
		if e.cursor >= 0 && e.cursor < len(e.fields) {
			t := e.fields[e.cursor].Type
			if t != nil && (t.Kind == tftypes.KindMap ||
				t.Kind == tftypes.KindList ||
				t.Kind == tftypes.KindSet ||
				t.Kind == tftypes.KindObject) {
				e.drilledIn = e.fields[e.cursor].editor
				e.drilledInField = e.cursor
				return e, nil
			}
		}
	}

	// For collection fields that aren't drilled into, swallow non-Enter
	// keystrokes so the user doesn't get spurious edits.
	if e.cursor >= 0 && e.cursor < len(e.fields) {
		t := e.fields[e.cursor].Type
		if t != nil && (t.Kind == tftypes.KindObject ||
			t.Kind == tftypes.KindMap ||
			t.Kind == tftypes.KindList ||
			t.Kind == tftypes.KindSet) {
			return e, nil
		}
		return e, e.updateField(e.cursor, msg)
	}
	return e, nil
}

// AtTopLevel reports whether this object editor is at its root (not drilled
// into a nested collection field), so Esc/Tab may be owned by the caller
// (ADR-0023 §3).
func (e *objectEditor) AtTopLevel() bool { return e.drilledIn == nil }

// focusable is implemented by scalar sub-editors whose caret visibility
// must track the owning objectEditor's field cursor, so a cursor is only
// ever shown on the field the user is actually on.
type focusable interface {
	Focus()
	Blur()
}

// depthProvider is implemented by editors that can be drilled into. It lets
// an owner (a parent editor, or the top-level model) decide who owns Esc/Tab:
// the editor pops one drill level while depth > 0, and only yields to the
// model's pane-switch when AtTopLevel reports true (ADR-0023 §3).
type depthProvider interface {
	AtTopLevel() bool
}

// applyFieldFocus blurs every scalar field's caret except the one under the
// cursor. Without this, every scalar field renders its own caret (each
// cellInput is focused at construction), littering the object view with
// cursors. Collection fields hold no caret and are left untouched.
func (e *objectEditor) applyFieldFocus() {
	for i := range e.fields {
		f, ok := e.fields[i].editor.(focusable)
		if !ok {
			continue
		}
		if i == e.cursor {
			f.Focus()
		} else {
			f.Blur()
		}
	}
}

// Focus/Blur gate the caret on pane focus (see mapEditor.Focus). When
// drilled into a collection field, the active editor is that sub-editor.
func (e *objectEditor) Focus() {
	if e.drilledIn != nil {
		if f, ok := e.drilledIn.(focusable); ok {
			f.Focus()
		}
		return
	}
	e.applyFieldFocus()
}
func (e *objectEditor) Blur() {
	if f, ok := e.drilledIn.(focusable); ok {
		f.Blur()
	}
	for i := range e.fields {
		if f, ok := e.fields[i].editor.(focusable); ok {
			f.Blur()
		}
	}
}

// focusedField returns the editor for the field under the cursor, or nil
// if the cursor is out of range.
func (e *objectEditor) focusedField() Editor {
	if e.cursor < 0 || e.cursor >= len(e.fields) {
		return nil
	}
	return e.fields[e.cursor].editor
}

// objectFieldHasCellInput reports whether the field's editor owns a
// cellInput (i.e. is a scalar string/number editor). Used to decide
// whether Home/End should belong to the cell or to the field list.
func objectFieldHasCellInput(ed Editor) bool {
	switch ed.(type) {
	case *stringEditor, *numberEditor:
		return true
	}
	return false
}

func (e *objectEditor) View() string {
	if len(e.fields) == 0 {
		return styleDescription.Render("(empty object)")
	}

	// Drilled-in: show breadcrumb + sub-editor.
	if e.drilledIn != nil {
		var b strings.Builder
		fieldName := e.fields[e.drilledInField].Name
		fmt.Fprintf(&b, "%s > %s\n\n",
			styleVarHeader.Render(e.v.Name),
			styleVarHeader.Render(fieldName))
		b.WriteString(e.drilledIn.View())
		fmt.Fprintf(&b, "\n\n%s", styleHelp.Render("[Esc] back"))
		return b.String()
	}

	var b strings.Builder
	for i, f := range e.fields {
		focused := i == e.cursor
		fmt.Fprintln(&b, renderObjectFieldRow(f, focused))
	}
	fmt.Fprintln(&b)
	fmt.Fprint(&b, styleHelp.Render("[↑↓] field   "+typeSpecificHint(e.fields[e.cursor].Type)))
	return b.String()
}

// CursorLine reports the 0-based line that the cursor occupies in View().
// Used by the right-pane scroll logic to keep the cursor visible.
func (e *objectEditor) CursorLine() int {
	if e.drilledIn != nil {
		// Drilled-in: delegate if sub-editor has a cursor, offset by 2 (breadcrumb + blank).
		if sub, ok := e.drilledIn.(EditorWithCursor); ok {
			return sub.CursorLine() + 2
		}
		return 2
	}
	return e.cursor
}

// renderObjectFieldRow draws one field row inside an object editor.
// Focused row: an accented chevron and a colour-tinted name.
func renderObjectFieldRow(f objectFieldRow, focused bool) string {
	const nameWidth = 22

	caret := "  "
	// Pad short names to the column width; truncate long ones to it so the
	// value column stays aligned and the row can't blow past the pane width
	// (e.g. "backend_storage_directives" is wider than nameWidth). %-*s only
	// pads, never truncates, so clamp explicitly.
	displayName := f.Name
	if len(displayName) > nameWidth {
		displayName = displayName[:nameWidth-1] + "…"
	}
	name := fmt.Sprintf("%-*s", nameWidth, displayName)
	if focused {
		caret = styleCursorInactive.Render("▸ ")
		name = styleVarHeader.Render(name)
	}

	value := compactFieldView(f)
	return caret + name + " " + value
}

// compactFieldView gives a one-line rendering for any field, regardless of
// type — used inside object editors where the multi-line views of nested
// collections would blow out the layout. Scalars use their normal editor
// view; collections summarise.
func compactFieldView(f objectFieldRow) string {
	if f.Type == nil {
		return ""
	}
	switch f.Type.Kind {
	case tftypes.KindObject:
		return styleDescription.Render(mapKeyPreview(f.editor))
	case tftypes.KindMap:
		return styleDescription.Render(mapKeyPreview(f.editor))
	case tftypes.KindList:
		return styleDescription.Render("(list)")
	case tftypes.KindSet:
		return styleDescription.Render("(set)")
	}
	return f.editor.View()
}

// compactObjectCount peeks into a nested objectEditor for its field count
// (used purely for the compact placeholder rendering).
func compactObjectCount(ed Editor) int {
	if o, ok := ed.(*objectEditor); ok {
		return len(o.fields)
	}
	return 0
}

// mapKeyPreview lists a collection field's contents on the parent row, so the
// user can tell what it holds without drilling into it: `config
// (retention_time,replicas)`. It used to report a count, which named no keys
// and made every inspection of a map a drill-in round trip.
//
// The listing contains no spaces. The pane word-wraps on spaces and then
// hard-truncates whatever is left, so a preview that can be split gains a
// physical row and shoves the pane's bottom border down; an unbreakable token
// is truncated cleanly instead (see the wrap-then-truncate note in
// renderRightPane). Keys are Terraform identifiers, so a byte count is a
// display width.
func mapKeyPreview(ed Editor) string {
	keys := editorKeys(ed)
	if len(keys) == 0 {
		return "(empty)"
	}
	const (
		budget  = 34
		maxKeys = 3
	)
	var parts []string
	used := 2 // the surrounding parens
	for i, k := range keys {
		if i == maxKeys {
			if rest := len(keys) - maxKeys; used+4 <= budget {
				parts = append(parts, fmt.Sprintf("+%d", rest))
			}
			break
		}
		name := truncateMiddle(k, budget/2)
		need := len(name)
		if len(parts) > 0 {
			need++ // the comma
		}
		if used+need > budget {
			break
		}
		parts = append(parts, name)
		used += need
	}
	return "(" + strings.Join(parts, ",") + ")"
}

// editorKeys reports a collection editor's keys, sorted, or nil for anything
// that is not key-addressed.
func editorKeys(ed Editor) []string {
	switch e := ed.(type) {
	case *lineEditor:
		return e.lineMapKeys()
	case *mapEditor:
		keys := make([]string, 0, len(e.rows))
		for _, r := range e.rows {
			if k := r.Key.Value(); k != "" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		return keys
	case *objectEditor:
		keys := make([]string, 0, len(e.fields))
		for _, f := range e.fields {
			keys = append(keys, f.Name)
		}
		return keys
	}
	return nil
}

// typeSpecificHint returns a one-line hint matching the focused field's
// editor surface. Keeps the help text honest about what's actually wired.
// Detailed readline bindings live in the help modal (ADR-0020 §5).
func typeSpecificHint(t *tftypes.Type) string {
	if t == nil {
		return "[?] keys"
	}
	switch t.Kind {
	case tftypes.KindBool:
		return "[space] toggle   [?] keys"
	case tftypes.KindString, tftypes.KindNumber:
		return "type to edit   [?] keys"
	case tftypes.KindObject, tftypes.KindMap, tftypes.KindList, tftypes.KindSet:
		return "[Enter] drill in   [?] keys"
	}
	return "[?] keys"
}

func (e *objectEditor) CurrentValue() cty.Value {
	changed := false
	for _, f := range e.fields {
		changed = changed || f.changed
	}
	if !changed {
		return e.original
	}
	m := map[string]cty.Value{}
	if e.base != cty.NilVal && e.base.IsKnown() && !e.base.IsNull() && (e.base.Type().IsObjectType() || e.base.Type().IsMapType()) {
		for name, value := range e.base.AsValueMap() {
			m[name] = value
		}
	}
	for _, f := range e.fields {
		if !f.changed {
			continue
		}
		value := cty.NilVal
		if f.reset {
			if f.HasDefault {
				value = f.Default
			}
		} else {
			value = editorValue(f.editor)
			// Empty collections in the UI represent the declared default.
			if f.Optional && f.Type != nil && (f.Type.Kind == tftypes.KindMap || f.Type.Kind == tftypes.KindList || f.Type.Kind == tftypes.KindSet) && value != cty.NilVal && value.IsKnown() && !value.IsNull() && value.LengthInt() == 0 {
				value = cty.NilVal
				if f.HasDefault {
					value = f.Default
				}
			}
		}
		if value == cty.NilVal {
			delete(m, f.Name)
		} else {
			m[f.Name] = value
		}
	}
	return cty.ObjectVal(m)
}
