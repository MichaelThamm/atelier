package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

// numberLineEditor is the editable list form of list(number). It keeps the
// line editor's row lifecycle and narrows each cell to number input.
type numberLineEditor struct {
	*lineEditor
	elem        cty.Type
	lastValid   []cty.Value
	fromCurrent []cty.Value
	original    cty.Value
	changed     bool
}

func newNumberLineEditor(v *tfvars.Variable, current cty.Value) Editor {
	readOnly := func() Editor {
		return &readOnlyEditor{variable: v, text: "This value contains unknown or unsupported data and is not editable here; edit main.tf directly."}
	}
	if _, ok := numberLineValues(current); !ok {
		return readOnly()
	}
	if v != nil && v.HasDefault {
		if _, ok := numberLineValues(v.Default); !ok {
			return readOnly()
		}
	}
	src := current
	if src == cty.NilVal || (src.IsNull() && v != nil && !v.Nullable) {
		if v != nil && v.HasDefault && v.Default != cty.NilVal && !v.Default.IsNull() {
			src = v.Default
		}
	}
	values, _ := numberLineValues(src)
	lines := make([]cellInput, 0, len(values))
	lastValid := make([]cty.Value, 0, len(values))
	fromCurrent := make([]cty.Value, 0, len(values))
	for _, value := range values {
		text := numberLineText(value)
		line := newCellInput(text, false, numberRunes)
		valid := cty.NilVal
		if text != "" {
			valid = value
		}
		lines = append(lines, line)
		lastValid = append(lastValid, valid)
		fromCurrent = append(fromCurrent, value)
	}
	elem := cty.DynamicPseudoType
	if v != nil && v.Type != nil && v.Type.Element != nil {
		elem = tftypes.CtyType(v.Type.Element)
	}
	isSet := v != nil && v.Type != nil && v.Type.Kind == tftypes.KindSet
	le := &lineEditor{v: v, lines: lines, fresh: map[int]bool{}, confirmDelete: -1, isSet: isSet}
	nle := &numberLineEditor{lineEditor: le, elem: elem, lastValid: lastValid, fromCurrent: fromCurrent, original: current}
	le.onRemove = func(i int) {
		if i >= 0 && i < len(nle.lastValid) {
			nle.lastValid = append(nle.lastValid[:i:i], nle.lastValid[i+1:]...)
			nle.fromCurrent = append(nle.fromCurrent[:i:i], nle.fromCurrent[i+1:]...)
		}
	}
	le.onAppend = func(i int) {
		le.lines[i].allowedRunes = numberRunes
		for len(nle.lastValid) < len(le.lines) {
			nle.lastValid = append(nle.lastValid, cty.NilVal)
			nle.fromCurrent = append(nle.fromCurrent, cty.NilVal)
		}
	}
	if len(le.lines) == 0 {
		le.lines = append(le.lines, newCellInput("", false, numberRunes))
		le.fresh[0] = true
		nle.lastValid = append(nle.lastValid, cty.NilVal)
		nle.fromCurrent = append(nle.fromCurrent, cty.NilVal)
	}
	return nle
}

// numberLineValues rejects values that a line editor could not preserve.
func numberLineValues(value cty.Value) ([]cty.Value, bool) {
	if value == cty.NilVal {
		return nil, true
	}
	if value.IsMarked() || !value.IsKnown() {
		return nil, false
	}
	if value.IsNull() {
		return nil, true
	}
	typ := value.Type()
	if !typ.IsListType() && !typ.IsSetType() && !typ.IsTupleType() {
		return nil, false
	}
	values := value.AsValueSlice()
	for _, elem := range values {
		if elem.IsMarked() || !elem.IsKnown() {
			return nil, false
		}
		if elem.IsNull() {
			continue
		}
		if elem.Type() != cty.Number && elem.Type() != cty.String {
			return nil, false
		}
		text := numberLineText(elem)
		line := newCellInput(text, false, numberRunes)
		if text == "" || line.Value() != text {
			return nil, false
		}
	}
	return values, true
}

func numberLineText(value cty.Value) string {
	if value == cty.NilVal || !value.IsKnown() || value.IsNull() {
		return ""
	}
	switch value.Type() {
	case cty.Number:
		return value.AsBigFloat().Text('f', -1)
	case cty.String:
		return value.AsString()
	default:
		return ""
	}
}

func parseNumberLine(s string) (cty.Value, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return cty.NilVal, false
	}
	n, err := cty.ParseNumberVal(s)
	return n, err == nil
}

func (e *numberLineEditor) Update(msg tea.Msg) (Editor, tea.Cmd) {
	before := e.value()
	_, cmd := e.lineEditor.Update(msg)
	for i := range e.lines {
		e.lines[i].allowedRunes = numberRunes
	}
	if !before.RawEquals(e.value()) {
		e.changed = true
	}
	return e, cmd
}

func (e *numberLineEditor) View() string {
	plain := e.lineEditor.View()
	for _, line := range e.lines {
		if text := strings.TrimSpace(line.Value()); text != "" {
			if _, ok := parseNumberLine(text); !ok {
				return styleRequiredTag.Render(plain) + " " + styleHelp.Render("(invalid number)")
			}
		}
	}
	return plain
}

func (e *numberLineEditor) CurrentValue() cty.Value {
	// Navigation must not materialize an unset input or rewrite its source type.
	if !e.changed {
		return e.original
	}
	value := e.value()
	// Keep raw empty values for change detection, but report the declared default.
	if value.IsKnown() && !value.IsNull() && value.LengthInt() == 0 && e.v != nil && e.v.HasDefault && e.v.Default != cty.NilVal {
		return e.v.Default
	}
	return value
}

func (e *numberLineEditor) value() cty.Value {
	vals := make([]cty.Value, 0, len(e.lines))
	for i := range e.lines {
		raw := e.lines[i].Value()
		text := strings.TrimSpace(raw)
		if i < len(e.fromCurrent) && e.fromCurrent[i] != cty.NilVal {
			original := e.fromCurrent[i]
			if raw == numberLineText(original) && (raw != "" || !original.IsKnown() || original.IsNull()) {
				if raw != "" && i < len(e.lastValid) {
					e.lastValid[i] = original
				}
				vals = append(vals, original)
				continue
			}
		}
		if text == "" {
			continue
		}
		if n, ok := parseNumberLine(text); ok {
			if i < len(e.lastValid) {
				e.lastValid[i] = n
			}
			vals = append(vals, n)
			continue
		}
		if i < len(e.lastValid) && e.lastValid[i] != cty.NilVal {
			vals = append(vals, e.lastValid[i])
			continue
		}
		if i < len(e.fromCurrent) && e.fromCurrent[i] != cty.NilVal {
			vals = append(vals, e.fromCurrent[i])
		}
	}
	if len(vals) == 0 {
		if e.isSet {
			return cty.SetValEmpty(e.elem)
		}
		return cty.ListValEmpty(e.elem)
	}
	// A tuple can retain untouched strings alongside edited numbers.
	for _, val := range vals[1:] {
		if !val.Type().Equals(vals[0].Type()) {
			tuple := cty.TupleVal(vals)
			if e.isSet {
				if set, err := convert.Convert(tuple, cty.Set(e.elem)); err == nil {
					return set
				}
			}
			return tuple
		}
	}
	if e.isSet {
		return cty.SetVal(vals)
	}
	return cty.ListVal(vals)
}

// lineEditor is the widget for a `map(string)` that sits inside another
// variable — a `config` or `storage_directives` field of an object. It edits
// the map as the HCL it is written as: one `key = value` per line.
//
//	mapEditor's two-column grid is the right widget for a map that owns the
//	right pane, where every row and the add affordance are visible at once. As
//	a field of a seven-field object it is the wrong shape. The keys hide behind
//	`(map: 2 entries)` until you drill in, the grid spends two columns on a key
//	and a value that are usually one word each, Enter means something different
//	in each column, and rows are sorted on load, so what the user wrote in
//	main.tf comes back reordered.
//
// Editing the line is closer to the file: what the widget shows is what the
// writer emits, and a value is edited where it sits.
//
//	↑/↓                  move between lines
//	Enter                append a line and move to it
//	Alt+Delete           delete the current line; a populated line asks for a
//	                     second Alt+Delete to confirm
//	(any readline edit)  routed to the focused line — see ADR-0020
type lineEditor struct {
	v      *tfvars.Variable
	lines  []cellInput
	cursor int

	// keyed distinguishes a map (`key = value`) from a list or set, whose
	// lines are bare values. isSet makes a collection fold duplicates.
	keyed bool
	isSet bool

	// fresh marks lines appended in this session, as opposed to read from
	// main.tf. An untouched fresh line is silently abandoned when the user
	// moves away from it, so a stray Enter does not leave a blank row behind.
	fresh    map[int]bool
	onRemove func(int)
	onAppend func(int)

	confirmDelete int
	nudge         string
}

func newLineEditor(v *tfvars.Variable, current cty.Value) *lineEditor {
	le := &lineEditor{v: v, fresh: map[int]bool{}, confirmDelete: -1}
	if v != nil && v.Type != nil {
		le.isSet = v.Type.Kind == tftypes.KindSet
		le.keyed = v.Type.Kind == tftypes.KindMap
	}
	source := current
	if source == cty.NilVal || source.IsNull() {
		if v != nil && v.HasDefault && !v.Default.IsNull() {
			source = v.Default
		}
	}
	if source != cty.NilVal && !source.IsNull() && source.LengthInt() > 0 {
		if !le.keyed {
			// A list or set keeps its own order, which is the order the user
			// wrote it in, so no sorting here.
			for _, kv := range source.AsValueSlice() {
				if kv.IsNull() || kv.Type() != cty.String {
					continue
				}
				le.lines = append(le.lines, newCellInput(kv.AsString(), false, ""))
			}
		} else {
			// Iterate in sorted order because a cty map has no order of its
			// own and Go randomises map iteration, which would reshuffle the
			// widget on every repaint.
			m := source.AsValueMap()
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				kv := m[k]
				if kv.IsNull() || kv.Type() != cty.String {
					continue
				}
				le.lines = append(le.lines, newCellInput(k+" = "+kv.AsString(), false, ""))
			}
		}
	}
	if len(le.lines) == 0 {
		// Always one line to type into, so the empty map is editable without
		// a separate add-row cell to navigate to first.
		le.lines = append(le.lines, newCellInput("", false, ""))
		le.fresh[0] = true
	}
	return le
}

func (e *lineEditor) focusedLine() *cellInput {
	if e.cursor < 0 || e.cursor >= len(e.lines) {
		return nil
	}
	return &e.lines[e.cursor]
}

// onLastLine reports whether Enter would append, which is what the "+ Add line"
// hint advertises.
func (e *lineEditor) onLastLine() bool { return e.cursor == len(e.lines)-1 }

// abandonIfEmpty drops a fresh, untouched line the user moved away from. The
// last remaining line is kept, so the widget always has somewhere to type.
func (e *lineEditor) abandonIfEmpty() bool {
	if len(e.lines) <= 1 || !e.fresh[e.cursor] {
		return false
	}
	if strings.TrimSpace(e.lines[e.cursor].Value()) != "" {
		return false
	}
	e.removeLine(e.cursor)
	return true
}

func (e *lineEditor) removeLine(i int) {
	if i < 0 || i >= len(e.lines) {
		return
	}
	e.lines = append(e.lines[:i], e.lines[i+1:]...)
	if e.onRemove != nil {
		e.onRemove(i)
	}
	// Indices shift, so mark every surviving populated line as not-fresh
	// rather than trying to remap the set.
	e.fresh = map[int]bool{}
	if len(e.lines) == 0 {
		e.appendLine()
		return
	}
	if e.cursor >= len(e.lines) {
		e.cursor = len(e.lines) - 1
	}
	if e.cursor < 0 {
		e.cursor = 0
	}
}

func (e *lineEditor) appendLine() {
	e.lines = append(e.lines, newCellInput("", false, ""))
	if e.onAppend != nil {
		e.onAppend(len(e.lines) - 1)
	}
	e.fresh[len(e.lines)-1] = true
	e.cursor = len(e.lines) - 1
}

func (e *lineEditor) deleteLine() {
	if strings.TrimSpace(e.lines[e.cursor].Value()) == "" {
		e.removeLine(e.cursor)
		e.nudge = ""
		return
	}
	if e.confirmDelete == e.cursor {
		e.removeLine(e.cursor)
		e.confirmDelete = -1
		e.nudge = ""
		return
	}
	e.confirmDelete = e.cursor
	e.nudge = "Alt+Delete again to remove"
}

func (e *lineEditor) Update(msg tea.Msg) (Editor, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return e, nil
	}
	if !(k.Type == tea.KeyDelete && k.Alt) {
		e.confirmDelete = -1
	}
	switch {
	case k.Type == tea.KeyUp:
		e.nudge = ""
		e.abandonIfEmpty()
		if e.cursor > 0 {
			e.cursor--
		}
		return e, nil
	case k.Type == tea.KeyDown:
		e.nudge = ""
		if !e.abandonIfEmpty() && e.cursor < len(e.lines)-1 {
			e.cursor++
		}
		return e, nil
	case k.Type == tea.KeyEnter:
		e.nudge = ""
		e.appendLine()
		return e, nil
	case k.Type == tea.KeyDelete && k.Alt:
		e.deleteLine()
		return e, nil
	}
	if c := e.focusedLine(); c != nil {
		changed, cmd := c.Update(msg)
		if changed {
			e.nudge = ""
			delete(e.fresh, e.cursor)
		}
		return e, cmd
	}
	return e, nil
}

// AtTopLevel reports whether Esc/Tab should be owned by the model rather than
// the editor. lineEditor has no drill levels, so it is always at top level.
// Before yielding, it abandons a fresh empty line.
func (e *lineEditor) AtTopLevel() bool {
	e.abandonIfEmpty()
	return true
}

func (e *lineEditor) View() string {
	var b strings.Builder
	for i := range e.lines {
		focused := i == e.cursor
		text := strings.TrimSpace(e.lines[i].Value())
		var rendered string
		switch {
		case e.confirmDelete == i:
			rendered = styleMarkerRequired.Render(text + "   (delete?)")
		case focused:
			rendered = styleCursorActive.Render(e.lines[i].View())
		case text == "":
			rendered = styleHelp.Render("(empty line)")
		default:
			rendered = e.lines[i].View()
		}
		fmt.Fprintf(&b, "%s %s\n", rowStatusGlyph(text != "", e.fresh[i]), rendered)
	}
	if e.onLastLine() {
		fmt.Fprintf(&b, "  %s\n", styleHelp.Render("+ Enter to add a line"))
	}
	if e.nudge != "" {
		fmt.Fprintf(&b, "\n%s\n", styleMarkerRequired.Render(e.nudge))
	}
	// Kept short enough not to wrap: a wrapped hint adds a physical row to
	// the right pane. Tab is the app-wide pane switch and is in the ? modal.
	fmt.Fprint(&b, styleHelp.Render("[↑↓] line  [Enter] add  [Alt+Del] del  [?] keys"))
	return b.String()
}

// CursorLine reports the logical cursor row so the right pane can scroll to it.
func (e *lineEditor) CursorLine() int { return e.cursor }

// parseLine splits a `key = value` line on its first `=`. A line with no `=`
// is a key the user has not finished typing: it is not an entry, and not an
// error either — they are mid-edit.
func parseLine(line string) (key, value string, ok bool) {
	k, v, found := strings.Cut(line, "=")
	if !found {
		return "", "", false
	}
	k = strings.TrimSpace(k)
	if k == "" {
		return "", "", false
	}
	return k, strings.TrimSpace(v), true
}

// CurrentValue folds the lines into a map. Unfinished lines are skipped: a
// half-typed line is the user's in-progress work, and writing a partial entry
// into main.tf would be worse than dropping it.
func (e *lineEditor) CurrentValue() cty.Value {
	if !e.keyed {
		vals := make([]cty.Value, 0, len(e.lines))
		for i := range e.lines {
			if s := strings.TrimSpace(e.lines[i].Value()); s != "" {
				vals = append(vals, cty.StringVal(s))
			}
		}
		if len(vals) == 0 {
			elem := tftypes.CtyType(e.v.Type.Element)
			if e.isSet {
				return cty.SetValEmpty(elem)
			}
			return cty.ListValEmpty(elem)
		}
		if e.isSet {
			return cty.SetVal(vals)
		}
		return cty.ListVal(vals)
	}
	m := map[string]cty.Value{}
	for i := range e.lines {
		if k, v, ok := parseLine(e.lines[i].Value()); ok {
			m[k] = cty.StringVal(v)
		}
	}
	if len(m) == 0 {
		return cty.MapValEmpty(cty.String)
	}
	return cty.MapVal(m)
}

// lineMapKeys reports the parsed keys, for the parent row's preview.
func (e *lineEditor) lineMapKeys() []string {
	if !e.keyed {
		return nil
	}
	var keys []string
	for i := range e.lines {
		if k, _, ok := parseLine(e.lines[i].Value()); ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
