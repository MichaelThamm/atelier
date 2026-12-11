package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"

	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func assertNumberRegressionValue(t *testing.T, got, want cty.Value) {
	t.Helper()
	if !got.RawEquals(want) {
		t.Fatalf("got %s; want %s", got.GoString(), want.GoString())
	}
}

func numberRegressionList(values ...cty.Value) cty.Value {
	if len(values) == 0 {
		return cty.ListValEmpty(cty.Number)
	}
	return cty.ListVal(values)
}

func newNumberRegressionEditor(t *testing.T, v *tfvars.Variable, value cty.Value) *numberLineEditor {
	t.Helper()
	ed := newEditor(v, value)
	le, ok := ed.(*numberLineEditor)
	if !ok {
		t.Fatalf("editor = %T, want *numberLineEditor", ed)
	}
	return le
}

func driveNumberRegression(t *testing.T, le *numberLineEditor, keys ...string) *numberLineEditor {
	t.Helper()
	var ed Editor = le
	for _, k := range keys {
		ed, _ = ed.Update(key(k))
	}
	return ed.(*numberLineEditor)
}

func TestNumberListConvertibleStringsSurviveNavigationAndEdits(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
	for _, tc := range []struct {
		name     string
		original cty.Value
	}{
		{"string list", cty.ListVal([]cty.Value{cty.StringVal("12"), cty.StringVal("34")})},
		{"mixed tuple", cty.TupleVal([]cty.Value{cty.StringVal("12"), cty.NumberIntVal(34)})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"items": tc.original}}
			m := New(st, "test")
			m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("up"))
			assertNumberRegressionValue(t, st.Values["items"], tc.original)
			if view := stripANSI(m.editor.View()); !strings.Contains(view, "12") || !strings.Contains(view, "34") {
				t.Fatalf("numeric strings not shown in editor: %s", view)
			}
			// An incomplete edit keeps the last valid value, including its original type.
			m = feed(m, key("e"))
			assertNumberRegressionValue(t, st.Values["items"], tc.original)
			m = feed(m, key("2"))
			got := st.Values["items"]
			converted, err := convert.Convert(got, cty.List(cty.Number))
			if err != nil {
				t.Fatalf("edited value %s cannot be converted to list(number): %v", got.GoString(), err)
			}
			assertNumberRegressionValue(t, converted, numberRegressionList(cty.NumberIntVal(1200), cty.NumberIntVal(34)))
			assertNumberRegressionValue(t, got.AsValueSlice()[1], tc.original.AsValueSlice()[1])
		})
	}
}

func TestNestedNumberListConvertibleStringsSurviveNavigation(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = list(number), other = string})`)}
	items := cty.TupleVal([]cty.Value{cty.StringVal("1"), cty.NumberIntVal(2)})
	original := cty.ObjectVal(map[string]cty.Value{"items": items, "other": cty.StringVal("keep")})
	st := &wrapper.State{Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"obj": original}}
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("enter"), key("down"), key("up"), key("esc"))
	assertNumberRegressionValue(t, st.Values["obj"], original)
	m = feed(m, key("enter"), key("3"))
	got := st.Values["obj"].AsValueMap()
	assertNumberRegressionValue(t, got["other"], cty.StringVal("keep"))
	converted, err := convert.Convert(got["items"], cty.List(cty.Number))
	if err != nil {
		t.Fatal(err)
	}
	assertNumberRegressionValue(t, converted, numberRegressionList(cty.NumberIntVal(13), cty.NumberIntVal(2)))
}

func TestNumberListStringWrapperRoundTrip(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.tf")
	initial := "module \"test\" {\n  source = \"./module\"\n  items = [\"1\", \"2\"]\n}\n"
	if err := os.WriteFile(mainPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
	parsed, err := wrapper.ReadMainForBlock(dir, "test", []tfvars.Variable{v})
	if err != nil {
		t.Fatal(err)
	}
	st := &wrapper.State{Dir: dir, Source: parsed.Source, ModuleBlockName: "test", Vars: []tfvars.Variable{v}, Values: parsed.Values}
	original := st.Values["items"]
	m := New(st, "test")
	m = feed(m, tea.WindowSizeMsg{Width: 100, Height: 30}, key("tab"), key("down"), key("up"))
	assertNumberRegressionValue(t, st.Values["items"], original)
	if err := m.SaveIfDirty(); err != nil {
		t.Fatal(err)
	}
	parsed, err = wrapper.ReadMainForBlock(dir, "test", []tfvars.Variable{v})
	if err != nil {
		t.Fatal(err)
	}
	assertNumberRegressionValue(t, parsed.Values["items"], original)
	m = feed(m, key("3"))
	if err := m.SaveIfDirty(); err != nil {
		t.Fatal(err)
	}
	parsed, err = wrapper.ReadMainForBlock(dir, "test", []tfvars.Variable{v})
	if err != nil {
		t.Fatal(err)
	}
	items := parsed.Values["items"].AsValueSlice()
	assertNumberRegressionValue(t, items[0], cty.NumberIntVal(13))
	assertNumberRegressionValue(t, items[1], cty.StringVal("2"))
}

func TestNumberSetConvertibleStringsRemainValidOnEdit(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "set(number)")}
	original := cty.SetVal([]cty.Value{cty.StringVal("1"), cty.StringVal("2")})
	le := newNumberRegressionEditor(t, &v, original)
	le = driveNumberRegression(t, le, "down", "up")
	assertNumberRegressionValue(t, le.CurrentValue(), original)
	le = driveNumberRegression(t, le, "3")
	assertNumberRegressionValue(t, le.CurrentValue(), cty.SetVal([]cty.Value{cty.NumberIntVal(13), cty.NumberIntVal(2)}))
}

func TestNumberListDeletePreservesRemainingRows(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
	original := cty.TupleVal([]cty.Value{cty.StringVal("1"), cty.StringVal("2"), cty.NumberIntVal(3)})
	le := newNumberRegressionEditor(t, &v, original)
	le = driveNumberRegression(t, le, "alt+delete", "alt+delete")
	assertNumberRegressionValue(t, le.CurrentValue(), cty.TupleVal([]cty.Value{cty.StringVal("2"), cty.NumberIntVal(3)}))
	le = driveNumberRegression(t, le, "4")
	assertNumberRegressionValue(t, le.CurrentValue(), numberRegressionList(cty.NumberIntVal(24), cty.NumberIntVal(3)))
}

func TestNumberListPreservesUnconvertibleSibling(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "list(number)")}
	original := cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.StringVal("bad")})
	le := newNumberRegressionEditor(t, &v, original)
	le = driveNumberRegression(t, le, "3")
	assertNumberRegressionValue(t, le.CurrentValue(), cty.TupleVal([]cty.Value{cty.NumberIntVal(13), cty.StringVal("bad")}))
	if !strings.Contains(stripANSI(le.View()), "invalid number") {
		t.Fatalf("invalid source row is not indicated: %s", stripANSI(le.View()))
	}
}

func TestLineMapDeleteLastLineRemainEditable(t *testing.T) {
	v := tfvars.Variable{Name: "items", Type: mustParseType(t, "map(string)")}
	le := newLineEditor(&v, cty.MapVal(map[string]cty.Value{"old": cty.StringVal("1")}))
	le = driveLines(t, le, "alt+delete", "alt+delete", "alt+delete", "n", "e", "w", "=", "2")
	assertNumberRegressionValue(t, le.CurrentValue(), cty.MapVal(map[string]cty.Value{"new": cty.StringVal("2")}))
}

func TestLineEditorsDeleteLastLineRemainEditable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		typeExpr string
		initial  cty.Value
		deletes  []string
		want     cty.Value
	}{
		{"number populated", "list(number)", numberRegressionList(cty.NumberIntVal(1)), []string{"alt+delete", "alt+delete"}, numberRegressionList(cty.NumberIntVal(2))},
		{"number blank", "list(number)", numberRegressionList(), []string{"alt+delete", "alt+delete"}, numberRegressionList(cty.NumberIntVal(2))},
		{"number null", "list(number)", numberRegressionList(cty.NullVal(cty.Number)), []string{"alt+delete", "alt+delete"}, numberRegressionList(cty.NumberIntVal(2))},
		{"string populated", "list(string)", cty.ListVal([]cty.Value{cty.StringVal("1")}), []string{"alt+delete", "alt+delete"}, cty.ListVal([]cty.Value{cty.StringVal("2")})},
		{"string blank", "list(string)", cty.ListValEmpty(cty.String), []string{"alt+delete", "alt+delete"}, cty.ListVal([]cty.Value{cty.StringVal("2")})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{Name: "items", Type: mustParseType(t, tc.typeExpr)}
			var ed Editor = newEditor(&v, tc.initial)
			for _, k := range tc.deletes {
				ed, _ = ed.Update(key(k))
			}
			_ = ed.View()
			if got := ed.(EditorWithValue).CurrentValue(); got.LengthInt() != 0 {
				t.Fatalf("after delete got %s, want empty list", got.GoString())
			}
			ed, _ = ed.Update(key("2"))
			assertNumberRegressionValue(t, ed.(EditorWithValue).CurrentValue(), tc.want)
		})
	}
}
