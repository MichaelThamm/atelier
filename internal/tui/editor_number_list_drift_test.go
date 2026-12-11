package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func TestNumberListUnrepresentableValuesAreReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value cty.Value
	}{
		{"scalar number", cty.NumberIntVal(1)},
		{"scalar string", cty.StringVal("1")},
		{"scalar bool", cty.True},
		{"object", cty.ObjectVal(map[string]cty.Value{"a": cty.NumberIntVal(1)})},
		{"map", cty.MapVal(map[string]cty.Value{"a": cty.NumberIntVal(1)})},
		{"boolean sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.True})},
		{"object sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.EmptyObjectVal})},
		{"nested list sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.EmptyTupleVal})},
		{"empty string sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.StringVal("")})},
		{"multiline string sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.StringVal("1\n2")})},
		{"unknown list", cty.UnknownVal(cty.List(cty.Number))},
		{"unknown scalar", cty.UnknownVal(cty.Number)},
		{"unknown sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.UnknownVal(cty.Number)})},
		{"unknown dynamic sibling", cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.DynamicVal})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
			var ed Editor = newNumberLineEditor(&v, tc.value)
			if _, ok := ed.(EditorWithValue); ok {
				t.Fatalf("unrepresentable value has editable editor %T", ed)
			}
			if view := stripANSI(ed.View()); !strings.Contains(view, "not editable") || !strings.Contains(view, "main.tf") {
				t.Fatalf("read-only explanation missing: %s", view)
			}
			st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"items": tc.value}}
			m := New(st, "test")
			m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("3"), key("down"), key("alt+delete"), key("alt+delete"), key("ctrl+r"))
			assertNumberRegressionValue(t, st.Values["items"], tc.value)
		})
	}
}

func TestNumberListMarkedValuesAreReadOnly(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
	for _, value := range []cty.Value{
		cty.ListVal([]cty.Value{cty.NumberIntVal(1)}).Mark("sensitive"),
		cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2).Mark("sensitive")}),
	} {
		ed := newNumberLineEditor(&v, value)
		if _, editable := ed.(EditorWithValue); editable {
			t.Fatalf("marked value has editable editor %T", ed)
		}
		if !strings.Contains(stripANSI(ed.View()), "not editable") {
			t.Fatalf("read-only explanation missing: %s", ed.View())
		}
	}
}

func TestNumberListUnrepresentableWrapperSurvivesOtherEdits(t *testing.T) {
	for _, expr := range []string{"1", "[1, true]"} {
		t.Run(expr, func(t *testing.T) {
			dir := t.TempDir()
			main := "module \"test\" {\n  source = \"./module\"\n  items = " + expr + "\n  other = \"keep\"\n}\n"
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(main), 0o644); err != nil {
				t.Fatal(err)
			}
			vars := []tfvars.Variable{
				{Name: "items", Type: mustParseType(t, "list(number)")},
				{Name: "other", Type: mustParseType(t, "string")},
			}
			parsed, err := wrapper.ReadMainForBlock(dir, "test", vars)
			if err != nil {
				t.Fatal(err)
			}
			original := parsed.Values["items"]
			st := &wrapper.State{Dir: dir, Source: parsed.Source, ModuleBlockName: "test", Vars: vars, Values: parsed.Values}
			m := New(st, "test")
			m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("3"), key("esc"), key("down"), key("tab"), key("x"))
			if err := m.SaveIfDirty(); err != nil {
				t.Fatal(err)
			}
			parsed, err = wrapper.ReadMainForBlock(dir, "test", vars)
			if err != nil {
				t.Fatal(err)
			}
			assertNumberRegressionValue(t, parsed.Values["items"], original)
			assertNumberRegressionValue(t, parsed.Values["other"], cty.StringVal("keepx"))
		})
	}
}

func TestNumberListUnrepresentableDefaultsAreReadOnly(t *testing.T) {
	for _, value := range []cty.Value{
		cty.NumberIntVal(1),
		cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.True}),
		cty.UnknownVal(cty.List(cty.Number)),
	} {
		v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), HasDefault: true, Default: value}
		for _, current := range []cty.Value{cty.NilVal, cty.NullVal(cty.List(cty.Number)), numberRegressionList(cty.NumberIntVal(7))} {
			var ed Editor = newNumberLineEditor(&v, current)
			if _, ok := ed.(EditorWithValue); ok {
				t.Fatalf("default %s and current %s have editable editor %T", value.GoString(), current.GoString(), ed)
			}
		}
	}
}

func TestNestedNumberListUnrepresentableValueSurvivesOtherEdits(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(list(number)), other = optional(string)})`)}
	for _, items := range []cty.Value{cty.NumberIntVal(1), cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.True}), cty.UnknownVal(cty.List(cty.Number))} {
		original := cty.ObjectVal(map[string]cty.Value{"items": items, "other": cty.StringVal("keep")})
		st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"obj": original}}
		m := New(st, "test")
		m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("enter"), key("3"), key("ctrl+r"), key("esc"))
		assertNumberRegressionValue(t, st.Values["obj"], original)
		m = feed(m, key("down"), key("x"))
		got := st.Values["obj"].AsValueMap()
		assertNumberRegressionValue(t, got["items"], items)
		assertNumberRegressionValue(t, got["other"], cty.StringVal("keepx"))
	}
}
