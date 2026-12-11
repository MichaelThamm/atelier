package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func numbers(values ...cty.Value) cty.Value {
	if len(values) == 0 {
		return cty.ListValEmpty(cty.Number)
	}
	return cty.ListVal(values)
}

func newNumberListEditor(t *testing.T, v *tfvars.Variable, current cty.Value) *numberLineEditor {
	t.Helper()
	ed, ok := newEditor(v, current).(*numberLineEditor)
	if !ok {
		t.Fatalf("newEditor returned %T, want *numberLineEditor", newEditor(v, current))
	}
	return ed
}

func driveNumbers(t *testing.T, nle *numberLineEditor, keys ...string) *numberLineEditor {
	t.Helper()
	var ed Editor = nle
	for _, k := range keys {
		ed, _ = ed.Update(key(k))
	}
	next, ok := ed.(*numberLineEditor)
	if !ok {
		t.Fatalf("editor became %T", ed)
	}
	return next
}

func TestNumberListRootEditing(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: true}
	original := numbers(cty.NumberIntVal(12), cty.NumberIntVal(34))
	st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"items": original}}
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("up"))
	assertObjectValue(t, st.Values["items"], original)
	// Non-numeric characters are ignored, and an incomplete exponent preserves the last valid value.
	m = feed(m, key("z"), key("e"))
	assertObjectValue(t, st.Values["items"], original)
	if !strings.Contains(stripANSI(m.editor.View()), "invalid number") {
		t.Fatalf("invalid number is not indicated: %s", stripANSI(m.editor.View()))
	}
	m = feed(m, key("2"))
	assertObjectValue(t, st.Values["items"], numbers(cty.NumberIntVal(1200), cty.NumberIntVal(34)))
	// Clearing a line removes that entry, while other entries retain their order.
	m = feed(m, key("ctrl+u"), key("5"), key("down"), key("alt+delete"), key("alt+delete"))
	assertObjectValue(t, st.Values["items"], numbers(cty.NumberIntVal(5)))
	m = feed(m, key("enter"), key("-"), key("3"))
	assertObjectValue(t, st.Values["items"], numbers(cty.NumberIntVal(5), cty.NumberIntVal(-3)))
}

func TestNumberListNestedEditingAndReset(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(list(number)), other = optional(string)})`)}
	original := cty.ObjectVal(map[string]cty.Value{"items": numbers(cty.NumberIntVal(7), cty.NumberIntVal(8)), "other": cty.StringVal("keep")})
	st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"obj": original}}
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("enter"), key("down"), key("up"))
	assertObjectValue(t, st.Values["obj"], original)
	m = feed(m, key("e"))
	assertObjectValue(t, st.Values["obj"], original)
	m = feed(m, key("1"))
	assertObjectValue(t, st.Values["obj"], cty.ObjectVal(map[string]cty.Value{"items": numbers(cty.NumberIntVal(70), cty.NumberIntVal(8)), "other": cty.StringVal("keep")}))
	m = feed(m, key("ctrl+r"))
	assertObjectValue(t, st.Values["obj"], cty.ObjectVal(map[string]cty.Value{"other": cty.StringVal("keep")}))
}

func TestNumberListPreservesNullsPrecisionAndInvalidRows(t *testing.T) {
	precise, err := cty.ParseNumberVal("123456789012345678901234567890")
	if err != nil {
		t.Fatal(err)
	}
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
	original := numbers(precise, cty.NullVal(cty.Number), cty.NumberIntVal(2))
	le := newNumberListEditor(t, &v, original)
	assertObjectValue(t, le.CurrentValue(), original)
	le = driveNumbers(t, le, "down", "down", "e")
	assertObjectValue(t, le.CurrentValue(), original)
	le = driveNumbers(t, le, "2")
	assertObjectValue(t, le.CurrentValue(), numbers(precise, cty.NullVal(cty.Number), cty.NumberIntVal(200)))
	// Invalid new rows are not emitted, and don't erase previously valid rows.
	le = driveNumbers(t, le, "enter", "-")
	assertObjectValue(t, le.CurrentValue(), numbers(precise, cty.NullVal(cty.Number), cty.NumberIntVal(200)))
	le = driveNumbers(t, le, "4")
	assertObjectValue(t, le.CurrentValue(), numbers(precise, cty.NullVal(cty.Number), cty.NumberIntVal(200), cty.NumberIntVal(-4)))
}

func TestNumberListNullModelNavigation(t *testing.T) {
	null := cty.NullVal(cty.List(cty.Number))
	for _, tc := range []struct {
		name       string
		hasDefault bool
		defaultVal cty.Value
		nullable   bool
	}{
		{"required nullable", false, cty.NilVal, true},
		{"null default", true, null, true},
		{"empty default", true, numbers(), true},
		{"nonempty default", true, numbers(cty.NumberIntVal(42)), true},
		{"nonnullable default", true, numbers(cty.NumberIntVal(42)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: tc.nullable, HasDefault: tc.hasDefault, Default: tc.defaultVal}
			st := &wrapper.State{Dir: t.TempDir(), Source: "./module", ModuleBlockName: "test", Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"items": null}}
			m := New(st, "test")
			m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("enter"), key("up"))
			assertObjectValue(t, st.Values["items"], null)
			if err := m.SaveIfDirty(); err != nil {
				t.Fatal(err)
			}
			// A nullable null that differs from the default must remain explicit.
			if tc.nullable && (!tc.hasDefault || !tc.defaultVal.IsNull()) {
				out, err := st.RenderMain()
				if err != nil || !strings.Contains(string(out), "items  = null") && !strings.Contains(string(out), "items = null") {
					t.Fatalf("null not rendered: %s (error %v)", out, err)
				}
			}
		})
	}
}

func TestNumberListUnsetNavigationAndFirstEdit(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: true}
	st := &wrapper.State{Vars: []tfvars.Variable{v}}
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("enter"), key("up"))
	if _, exists := st.Values["items"]; exists {
		t.Fatal("navigation set the unset list")
	}
	m = feed(m, key("3"))
	assertObjectValue(t, st.Values["items"], numbers(cty.NumberIntVal(3)))
}

func TestNumberListNullNavigationAndFirstEdit(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: true}
	original := cty.NullVal(cty.List(cty.Number))
	le := newNumberListEditor(t, &v, original)
	le = driveNumbers(t, le, "enter", "up")
	assertObjectValue(t, le.CurrentValue(), original)
	le = driveNumbers(t, le, "-")
	assertObjectValue(t, le.CurrentValue(), original)
	le = driveNumbers(t, le, "2")
	assertObjectValue(t, le.CurrentValue(), numbers(cty.NumberIntVal(-2)))
	le = driveNumbers(t, le, "ctrl+u")
	assertObjectValue(t, le.CurrentValue(), numbers())
}

func TestNumberListNestedNullDefaultNavigationAndEdit(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(list(number), [42]), other = optional(string)})`)}
	null := cty.NullVal(cty.List(cty.Number))
	original := cty.ObjectVal(map[string]cty.Value{"items": null, "other": cty.StringVal("keep")})
	st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"obj": original}}
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("enter"), key("down"), key("up"))
	assertObjectValue(t, st.Values["obj"], original)
	m = feed(m, key("3"))
	assertObjectValue(t, st.Values["obj"], cty.ObjectVal(map[string]cty.Value{"items": numbers(cty.NumberIntVal(423)), "other": cty.StringVal("keep")}))
}

func TestNumberListNullUsesNonnullableDefaultOnly(t *testing.T) {
	null := cty.NullVal(cty.List(cty.Number))
	for _, tc := range []struct {
		name     string
		nullable bool
		want     cty.Value
	}{
		{"nullable starts empty", true, numbers(cty.NumberIntVal(3))},
		{"nonnullable starts from default", false, numbers(cty.NumberIntVal(423))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: tc.nullable, HasDefault: true, Default: numbers(cty.NumberIntVal(42))}
			le := newNumberListEditor(t, &v, null)
			assertObjectValue(t, le.CurrentValue(), null)
			le = driveNumbers(t, le, "3")
			assertObjectValue(t, le.CurrentValue(), tc.want)
		})
	}
}
