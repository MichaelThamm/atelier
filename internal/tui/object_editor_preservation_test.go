package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func cosModelVar(t *testing.T) tfvars.Variable {
	t.Helper()
	return tfvars.Variable{
		Name: "model", HasDefault: true, Default: cty.EmptyObjectVal,
		Type: mustParseType(t, `object({
			uuid = optional(string)
			name = optional(string, "cos-lite")
			cloud = optional(object({ name = string, region = optional(string) }))
			annotations = optional(map(string))
			config = optional(map(string))
			constraints = optional(string)
			credential = optional(string)
			target_controller = optional(string)
		})`),
	}
}

func assertObjectValue(t *testing.T, got, want cty.Value) {
	t.Helper()
	if !got.RawEquals(want) {
		t.Fatalf("got %s; want %s", got.GoString(), want.GoString())
	}
}

func TestObjectEditorCOSModelNavigationAndEdit(t *testing.T) {
	v := cosModelVar(t)
	initial := cty.ObjectVal(map[string]cty.Value{"uuid": cty.StringVal("abc")})
	st := &wrapper.State{ModuleBlockName: "cos_lite", Source: "example", Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"model": initial}}
	m := New(st, "cos_lite")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("down"), key("enter"), key("down"), key("esc"))
	assertObjectValue(t, st.Values["model"], initial)
	out, err := st.RenderMain()
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"cloud =", "annotations =", "config =", "credential =", "constraints =", "target_controller ="} {
		if strings.Contains(string(out), unwanted) {
			t.Errorf("navigation fabricated %s:\n%s", unwanted, out)
		}
	}
	// Change only the existing uuid, leaving every other field absent.
	m = feed(m, key("ctrl+home"), key("x"))
	assertObjectValue(t, st.Values["model"], cty.ObjectVal(map[string]cty.Value{"uuid": cty.StringVal("abcx")}))
}

func TestObjectEditorPreservesNullReadOnlyAndUnknownFields(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({
		text = optional(string)
		number = optional(number)
		flag = optional(bool)
		items = optional(list(object({ value = string })))
	})`)}
	items := cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"value": cty.StringVal("keep")})})
	original := cty.ObjectVal(map[string]cty.Value{
		"text": cty.NullVal(cty.String), "number": cty.NullVal(cty.Number),
		"flag": cty.NullVal(cty.Bool), "items": items, "old_schema": cty.StringVal("keep"),
	})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "right", "down", "down", "down", "enter", "x", "esc")
	assertObjectValue(t, oe.CurrentValue(), original)
	// Resetting a read-only field must not delete it.
	oe.ResetFocused()
	assertObjectValue(t, oe.CurrentValue(), original)
	// An explicit false on a null bool is a real edit even though its widget showed false.
	drive(t, oe, "up", "f")
	want := original.AsValueMap()
	want["flag"] = cty.False
	assertObjectValue(t, oe.CurrentValue(), cty.ObjectVal(want))
}

func TestObjectEditorNestedMapChangesAndReset(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({
		outer = optional(object({
			labels = optional(map(string))
			title = optional(string, "default")
		}))
		other = optional(string)
	})`)}
	original := cty.ObjectVal(map[string]cty.Value{"outer": cty.NullVal(cty.DynamicPseudoType), "other": cty.StringVal("keep")})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "enter", "enter", "esc", "esc")
	assertObjectValue(t, oe.CurrentValue(), original)
	// Drill into the absent object and map, then type and erase a map entry.
	drive(t, oe, "enter", "enter", "a=1")
	want := cty.ObjectVal(map[string]cty.Value{
		"outer": cty.ObjectVal(map[string]cty.Value{"labels": cty.MapVal(map[string]cty.Value{"a": cty.StringVal("1")})}),
		"other": cty.StringVal("keep"),
	})
	assertObjectValue(t, oe.CurrentValue(), want)
	drive(t, oe, "ctrl+u")
	// An empty collection in the UI returns to its declared null default.
	want = cty.ObjectVal(map[string]cty.Value{"outer": cty.EmptyObjectVal, "other": cty.StringVal("keep")})
	assertObjectValue(t, oe.CurrentValue(), want)
	// Reset the focused nested map; the sibling stays untouched.
	drive(t, oe, "esc")
	oe.ResetFocused()
	want = cty.ObjectVal(map[string]cty.Value{"outer": cty.EmptyObjectVal, "other": cty.StringVal("keep")})
	assertObjectValue(t, oe.CurrentValue(), want)
}

func TestObjectEditorResetUntouchedNestedNull(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({outer = optional(object({name = optional(string)}))})`)}
	for _, original := range []cty.Value{
		cty.EmptyObjectVal,
		cty.ObjectVal(map[string]cty.Value{"outer": cty.NullVal(cty.DynamicPseudoType)}),
	} {
		oe := newObjectEditor(&v, original)
		drive(t, oe, "enter")
		oe.ResetFocused()
		assertObjectValue(t, oe.CurrentValue(), original)
	}
}

func TestObjectEditorNullVariableDefaultsDependOnNullable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		nullable bool
		want     cty.Value
	}{
		{"nullable", true, cty.ObjectVal(map[string]cty.Value{"first": cty.StringVal("x")})},
		{"non-nullable", false, cty.ObjectVal(map[string]cty.Value{"first": cty.StringVal("basex"), "sibling": cty.StringVal("keep")})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{
				Name: "obj", Type: mustParseType(t, `object({first = optional(string), sibling = optional(string)})`),
				Nullable: tc.nullable, HasDefault: true,
				Default: cty.ObjectVal(map[string]cty.Value{"first": cty.StringVal("base"), "sibling": cty.StringVal("keep")}),
			}
			initial := cty.NullVal(cty.DynamicPseudoType)
			oe := newObjectEditor(&v, initial)
			drive(t, oe, "down", "up")
			assertObjectValue(t, oe.CurrentValue(), initial)
			drive(t, oe, "x")
			assertObjectValue(t, oe.CurrentValue(), tc.want)
		})
	}
}

func TestObjectEditorNestedNullUsesObjectDefaultForEdits(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({
		outer = optional(object({name = optional(string), sibling = optional(string)}), {name = "base", sibling = "keep"})
	})`)}
	original := cty.ObjectVal(map[string]cty.Value{"outer": cty.NullVal(cty.DynamicPseudoType)})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "enter", "down", "up")
	assertObjectValue(t, oe.CurrentValue(), original)
	drive(t, oe, "x")
	assertObjectValue(t, oe.CurrentValue(), cty.ObjectVal(map[string]cty.Value{
		"outer": cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("basex"), "sibling": cty.StringVal("keep")}),
	}))
}

func TestObjectEditorExistingMapValue(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({name = optional(string), other = optional(string)})`)}
	original := cty.MapVal(map[string]cty.Value{"name": cty.StringVal("start"), "other": cty.StringVal("keep")})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "down", "up")
	assertObjectValue(t, oe.CurrentValue(), original)
	drive(t, oe, "x")
	assertObjectValue(t, oe.CurrentValue(), cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("startx"), "other": cty.StringVal("keep")}))
}

func TestObjectEditorDefaultsAndZeroEdits(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({
		name = optional(string, "default")
		flag = optional(bool)
		count = optional(number)
	})`), HasDefault: true, Default: cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("custom")})}
	oe := newObjectEditor(&v, cty.NilVal)
	assertObjectValue(t, oe.CurrentValue(), v.Default)
	drive(t, oe, "ctrl+u")
	want := cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("")})
	assertObjectValue(t, oe.CurrentValue(), want)
	drive(t, oe, "down", "f", "down", "0")
	want = cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal(""), "flag": cty.False, "count": cty.NumberIntVal(0)})
	assertObjectValue(t, oe.CurrentValue(), want)
	drive(t, oe, "up", "up")
	oe.ResetFocused()
	want = cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("default"), "flag": cty.False, "count": cty.NumberIntVal(0)})
	assertObjectValue(t, oe.CurrentValue(), want)
}
