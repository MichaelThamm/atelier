package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func TestNumberListEmptyMapsToDeclaredDefault(t *testing.T) {
	null := cty.NullVal(cty.List(cty.Number))
	for _, tc := range []struct {
		name       string
		hasDefault bool
		defaultVal cty.Value
		want       cty.Value
	}{
		{"nonempty default", true, cty.TupleVal([]cty.Value{cty.NumberIntVal(42)}), cty.TupleVal([]cty.Value{cty.NumberIntVal(42)})},
		{"null default", true, null, null},
		{"empty default", true, numberRegressionList(), numberRegressionList()},
		{"no default", false, cty.NilVal, numberRegressionList()},
	} {
		for _, clear := range []struct {
			name string
			keys []string
		}{
			{"clear cell", []string{"ctrl+u"}},
			{"delete line", []string{"alt+delete", "alt+delete"}},
		} {
			t.Run(tc.name+"/"+clear.name, func(t *testing.T) {
				v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: true, HasDefault: tc.hasDefault, Default: tc.defaultVal}
				st := &wrapper.State{Dir: t.TempDir(), Source: "./module", ModuleBlockName: "test", Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"items": numberRegressionList(cty.NumberIntVal(7))}}
				m := New(st, "test")
				m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"))
				for _, k := range clear.keys {
					m = feed(m, key(k))
				}
				assertNumberRegressionValue(t, st.Values["items"], tc.want)
				if err := m.SaveIfDirty(); err != nil {
					t.Fatal(err)
				}
				parsed, err := wrapper.ReadMainForBlock(st.Dir, "test", st.Vars)
				if err != nil {
					t.Fatal(err)
				}
				if _, present := parsed.Values["items"]; present == tc.hasDefault {
					t.Fatalf("wrapper values after clear: %#v", parsed.Values)
				}
				// The displayed row remains empty and accepts a new value.
				le := m.editor.(*numberLineEditor)
				if len(le.lines) != 1 || le.lines[0].Value() != "" {
					t.Fatalf("rows after clear: %#v", le.lines)
				}
				m = feed(m, key("3"))
				assertNumberRegressionValue(t, st.Values["items"], numberRegressionList(cty.NumberIntVal(3)))
			})
		}
	}
}

func TestNumberListNestedEmptyUsesOptionalDefault(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(list(number), [42]), other = string})`)}
	original := cty.ObjectVal(map[string]cty.Value{"items": numberRegressionList(cty.NumberIntVal(7)), "other": cty.StringVal("keep")})
	st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"obj": original}}
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("enter"), key("ctrl+u"))
	got := st.Values["obj"].AsValueMap()
	assertNumberRegressionValue(t, got["items"], v.Type.Attributes["items"].Default)
	assertNumberRegressionValue(t, got["other"], cty.StringVal("keep"))
	m = feed(m, key("3"))
	assertNumberRegressionValue(t, st.Values["obj"].AsValueMap()["items"], numberRegressionList(cty.NumberIntVal(3)))
}

func TestNumberSetEmptyUsesDeclaredDefault(t *testing.T) {
	defaultVal := cty.TupleVal([]cty.Value{cty.NumberIntVal(42)})
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "set(number)"), HasDefault: true, Default: defaultVal}
	le := newNumberRegressionEditor(t, &v, cty.SetVal([]cty.Value{cty.NumberIntVal(7)}))
	le = driveNumberRegression(t, le, "alt+delete", "alt+delete")
	assertNumberRegressionValue(t, le.CurrentValue(), defaultVal)
	le = driveNumberRegression(t, le, "3")
	assertNumberRegressionValue(t, le.CurrentValue(), cty.SetVal([]cty.Value{cty.NumberIntVal(3)}))
}

func TestNumberListExplicitNullRemainsUntilEdited(t *testing.T) {
	null := cty.NullVal(cty.List(cty.Number))
	for _, tc := range []struct {
		name       string
		hasDefault bool
		defaultVal cty.Value
		cleared    cty.Value
	}{
		{"nonempty default", true, cty.TupleVal([]cty.Value{cty.NumberIntVal(42)}), cty.TupleVal([]cty.Value{cty.NumberIntVal(42)})},
		{"null default", true, null, null},
		{"empty default", true, numberRegressionList(), numberRegressionList()},
		{"no default", false, cty.NilVal, numberRegressionList()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)"), Nullable: true, HasDefault: tc.hasDefault, Default: tc.defaultVal}
			st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"items": null}}
			m := New(st, "test")
			m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("enter"), key("up"), key("alt+delete"))
			assertNumberRegressionValue(t, st.Values["items"], null)
			m = feed(m, key("7"), key("ctrl+u"))
			assertNumberRegressionValue(t, st.Values["items"], tc.cleared)
		})
	}
}
