package tui

import (
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func TestObjectEditorResetNestedMapObjectAtRowList(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({
		services = optional(map(object({name = optional(string)})), {default = {name = "base"}})
		other = optional(string)
	})`)}
	original := cty.ObjectVal(map[string]cty.Value{
		"services": cty.ObjectVal(map[string]cty.Value{"custom": cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("value")})}),
		"other":    cty.StringVal("keep"),
	})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "enter") // at the map's row list, not inside a row
	oe.ResetFocused()
	want := cty.ObjectVal(map[string]cty.Value{
		"services": v.Type.Attributes["services"].Default,
		"other":    cty.StringVal("keep"),
	})
	assertObjectValue(t, oe.CurrentValue(), want)
	// The still-open map editor must be the rebuilt default, not the old map.
	drive(t, oe, "enter", "x")
	assertObjectValue(t, oe.CurrentValue(), cty.ObjectVal(map[string]cty.Value{
		"services": cty.ObjectVal(map[string]cty.Value{"default": cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("basex")})}),
		"other":    cty.StringVal("keep"),
	}))
}

func TestObjectEditorNestedMapObjectPreservesOtherEntries(t *testing.T) {
	v := tfvars.Variable{Name: "obj", Type: mustParseType(t, `object({
		services = optional(map(object({
			name = optional(string)
			config = optional(map(string))
			items = optional(list(object({value = string})))
		})))
		other = optional(string)
	})`)}
	items := cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"value": cty.StringVal("keep")})})
	first := cty.ObjectVal(map[string]cty.Value{
		"name": cty.StringVal("one"), "config": cty.NullVal(cty.Map(cty.String)),
		"items": items, "legacy": cty.StringVal("keep"),
	})
	second := cty.ObjectVal(map[string]cty.Value{"name": cty.StringVal("two")})
	original := cty.ObjectVal(map[string]cty.Value{
		"services": cty.ObjectVal(map[string]cty.Value{"first": first, "second": second}),
		"other":    cty.StringVal("keep"),
	})
	oe := newObjectEditor(&v, original)
	drive(t, oe, "enter", "enter", "down", "enter", "esc", "esc", "esc")
	assertObjectValue(t, oe.CurrentValue(), original)
	// Edit only the first entry's name, including its read-only sibling in the result.
	drive(t, oe, "enter", "enter", "up", "x")
	firstMap := first.AsValueMap()
	firstMap["name"] = cty.StringVal("onex")
	want := cty.ObjectVal(map[string]cty.Value{
		"services": cty.ObjectVal(map[string]cty.Value{"first": cty.ObjectVal(firstMap), "second": second}),
		"other":    cty.StringVal("keep"),
	})
	assertObjectValue(t, oe.CurrentValue(), want)
	// Resetting the focused field inside the map must not reset the whole map.
	oe.ResetFocused()
	delete(firstMap, "name")
	want = cty.ObjectVal(map[string]cty.Value{
		"services": cty.ObjectVal(map[string]cty.Value{"first": cty.ObjectVal(firstMap), "second": second}),
		"other":    cty.StringVal("keep"),
	})
	assertObjectValue(t, oe.CurrentValue(), want)
}
