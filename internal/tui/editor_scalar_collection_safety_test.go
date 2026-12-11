package tui

import (
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func TestNonStringScalarCollectionsAreReadOnly(t *testing.T) {
	for _, tc := range []struct {
		expr  string
		value cty.Value
	}{
		{"list(bool)", cty.ListVal([]cty.Value{cty.True})},
		{"set(bool)", cty.SetVal([]cty.Value{cty.True})},
		{"map(number)", cty.MapVal(map[string]cty.Value{"a": cty.NumberIntVal(7)})},
		{"map(bool)", cty.MapVal(map[string]cty.Value{"a": cty.True})},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			v := tfvars.Variable{Name: "items", Type: mustParseType(t, tc.expr)}
			ed := newEditor(&v, tc.value)
			if _, ok := ed.(EditorWithValue); ok {
				t.Fatalf("top-level %s has a lossy editable widget %T", tc.expr, ed)
			}
			if !strings.Contains(ed.View(), "not editable here") {
				t.Fatalf("read-only explanation missing: %s", ed.View())
			}

			parent := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(`+tc.expr+`), name = optional(string)})`)}
			original := cty.ObjectVal(map[string]cty.Value{"items": tc.value})
			oe := newObjectEditor(&parent, original)
			if _, ok := oe.fields[0].editor.(EditorWithValue); ok {
				t.Fatalf("nested %s has a lossy editable widget %T", tc.expr, oe.fields[0].editor)
			}
			drive(t, oe, "enter", "x", "esc")
			oe.ResetFocused()
			assertObjectValue(t, oe.CurrentValue(), original)
			drive(t, oe, "down", "x")
			assertObjectValue(t, oe.CurrentValue(), cty.ObjectVal(map[string]cty.Value{"items": tc.value, "name": cty.StringVal("x")}))
		})
	}
}
