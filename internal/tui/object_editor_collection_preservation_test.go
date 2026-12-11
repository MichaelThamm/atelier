package tui

import (
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func TestObjectEditorEmptyCollectionUsesDefault(t *testing.T) {
	for _, tc := range []struct {
		name     string
		typeExpr string
		want     cty.Value
	}{
		{"null default", `object({items = optional(map(string))})`, cty.EmptyObjectVal},
		{"empty default", `object({items = optional(map(string), {})})`, cty.ObjectVal(map[string]cty.Value{"items": cty.EmptyObjectVal})},
		{"nonempty default", `object({items = optional(map(string), {default = "yes"})})`, cty.ObjectVal(map[string]cty.Value{"items": cty.ObjectVal(map[string]cty.Value{"default": cty.StringVal("yes")})})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := tfvars.Variable{Name: "obj", Type: mustParseType(t, tc.typeExpr)}
			original := cty.ObjectVal(map[string]cty.Value{"items": cty.MapVal(map[string]cty.Value{"a": cty.StringVal("1")})})
			oe := newObjectEditor(&v, original)
			drive(t, oe, "enter", "ctrl+u")
			assertObjectValue(t, oe.CurrentValue(), tc.want)
		})
	}
}

func TestObjectEditorPreservesExplicitEmptyCollectionOnNavigation(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(map(string)), name = optional(string)})`)}
	original := cty.ObjectVal(map[string]cty.Value{"items": cty.MapValEmpty(cty.String)})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "enter", "enter", "down", "esc", "down", "x")
	want := original.AsValueMap()
	want["name"] = cty.StringVal("x")
	assertObjectValue(t, oe.CurrentValue(), cty.ObjectVal(want))
}

func TestObjectEditorNestedReadOnlyResetKeepsParent(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({outer = optional(object({items = list(object({name = string}))}))})`)}
	original := cty.ObjectVal(map[string]cty.Value{"outer": cty.ObjectVal(map[string]cty.Value{
		"items": cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("keep")})}),
	})})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "enter")
	oe.ResetFocused()
	assertObjectValue(t, oe.CurrentValue(), original)
}

func TestObjectEditorListAndSetNavigationKeepsNull(t *testing.T) {
	for _, typ := range []string{"list(string)", "set(string)"} {
		t.Run(typ, func(t *testing.T) {
			v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({items = optional(`+typ+`)})`)}
			collectionType := cty.List(cty.String)
			if typ == "set(string)" {
				collectionType = cty.Set(cty.String)
			}
			original := cty.ObjectVal(map[string]cty.Value{"items": cty.NullVal(collectionType)})
			oe := newObjectEditor(&v, original)
			drive(t, oe, "enter", "enter", "esc")
			assertObjectValue(t, oe.CurrentValue(), original)
		})
	}
}
