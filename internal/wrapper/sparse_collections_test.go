package wrapper

import (
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func sparseCollectionValue(t *testing.T, src string) cty.Value {
	t.Helper()
	v, err := tftypes.ParseValueExpr(src)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestShouldEmit_collectionDefaults(t *testing.T) {
	tests := []struct {
		name, typ, defaultHCL string
		current               cty.Value
		wantEmit              bool
	}{
		{"list number", `list(number)`, `[1, 2]`, cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)}), false},
		{"list scalar conversion", `list(number)`, `["1", "2"]`, cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)}), false},
		{"list order matters", `list(number)`, `[1, 2]`, cty.ListVal([]cty.Value{cty.NumberIntVal(2), cty.NumberIntVal(1)}), true},
		{"list values differ", `list(number)`, `[1, 2]`, cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(3)}), true},
		{"null element differs", `list(number)`, `[0]`, cty.ListVal([]cty.Value{cty.NullVal(cty.Number)}), true},
		{"invalid conversion retained", `list(number)`, `["invalid"]`, sparseCollectionValue(t, `["invalid"]`), true},
		{"empty list", `list(number)`, `[]`, cty.ListValEmpty(cty.Number), false},
		{"null versus empty", `list(number)`, `[]`, cty.NullVal(cty.List(cty.Number)), true},
		{"empty versus null", `list(number)`, `null`, cty.ListValEmpty(cty.Number), true},
		{"both null", `list(number)`, `null`, cty.NullVal(cty.List(cty.Number)), false},
		{"set ignores order and duplicates", `set(string)`, `["b", "a", "a"]`, cty.SetVal([]cty.Value{cty.StringVal("a"), cty.StringVal("b")}), false},
		{"set value differs", `set(string)`, `["a", "b"]`, cty.SetVal([]cty.Value{cty.StringVal("a"), cty.StringVal("c")}), true},
		{"set deduplicates after conversion", `set(string)`, `[1, "1"]`, cty.SetVal([]cty.Value{cty.StringVal("1")}), false},
		{"nested optional list default", `object({nested=optional(object({ports=optional(list(number), [1,2])}), {})})`, `{}`, cty.ObjectVal(map[string]cty.Value{"nested": cty.ObjectVal(map[string]cty.Value{"ports": cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)})})}), false},
		{"list with object defaults", `list(object({name=string, tags=optional(list(number), [1, 2])}))`, `[{name="a"}]`, sparseCollectionValue(t, `[{name="a", tags=[1, 2]}]`), false},
		{"set with object defaults", `set(object({name=string, enabled=optional(bool, true)}))`, `[{name="a"}, {name="b"}]`, sparseCollectionValue(t, `[{name="b", enabled=true}, {name="a", enabled=true}]`), false},
		{"missing required object field", `list(object({name=string}))`, `[{}]`, sparseCollectionValue(t, `[{name="a"}]`), true},
		{"unknown object field preserved", `list(object({name=string}))`, `[{name="a"}]`, sparseCollectionValue(t, `[{name="a", extra=true}]`), true},
		{"dynamic list values distinct", `list(any)`, `[1]`, cty.ListVal([]cty.Value{cty.StringVal("1")}), true},
		{"dynamic typed null retained", `list(any)`, `[null]`, cty.ListVal([]cty.Value{cty.NullVal(cty.String)}), true},
		{"dynamic object data retained", `list(object({value=any}))`, `[{value=1}]`, sparseCollectionValue(t, `[{value="1"}]`), true},
		{"map with list default", `map(object({values=optional(list(number), [1, 2])}))`, `{x={}}`, cty.MapVal(map[string]cty.Value{"x": cty.ObjectVal(map[string]cty.Value{"values": cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)})})}), false},
		{"unknown element", `list(number)`, `[1]`, cty.ListVal([]cty.Value{cty.UnknownVal(cty.Number)}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := &tfvars.Variable{Type: mustParseType(t, tt.typ), HasDefault: true, Default: sparseCollectionValue(t, tt.defaultHCL)}
			if got := ShouldEmit(v, tt.current); got != tt.wantEmit {
				t.Errorf("ShouldEmit = %t, want %t", got, tt.wantEmit)
			}
		})
	}
}

func TestRenderMain_collectionDefaults(t *testing.T) {
	s := &State{
		Dir:             t.TempDir(),
		ModuleBlockName: "example",
		Source:          "./module",
		Vars: []tfvars.Variable{
			{Name: "numbers", Type: mustParseType(t, `list(number)`), HasDefault: true, Default: sparseCollectionValue(t, `[1, 2]`)},
			{Name: "tags", Type: mustParseType(t, `set(string)`), HasDefault: true, Default: sparseCollectionValue(t, `["a", "b"]`)},
			{Name: "changed", Type: mustParseType(t, `list(number)`), HasDefault: true, Default: sparseCollectionValue(t, `[1]`)},
		},
		Values: map[string]cty.Value{
			"numbers": cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)}),
			"tags":    cty.SetVal([]cty.Value{cty.StringVal("b"), cty.StringVal("a")}),
			"changed": cty.ListVal([]cty.Value{cty.NumberIntVal(2)}),
		},
	}
	out, err := s.RenderMain()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "numbers") || strings.Contains(string(out), "tags") || !strings.Contains(string(out), "changed") {
		t.Errorf("unexpected rendered wrapper:\n%s", out)
	}
}

func TestSparseValue_optionalCollectionDefaults(t *testing.T) {
	v := &tfvars.Variable{Type: mustParseType(t, `object({
		keep = string
		nested = optional(object({
			ports = optional(list(number), [1, 2])
			tags = optional(set(string), ["b", "a"])
			nullable = optional(list(number))
		}), {})
	})`), HasDefault: true, Default: cty.EmptyObjectVal}

	tests := []struct {
		name    string
		current cty.Value
		want    cty.Value
	}{
		{"defaults omitted", cty.ObjectVal(map[string]cty.Value{
			"keep": cty.StringVal("x"),
			"nested": cty.ObjectVal(map[string]cty.Value{
				"ports":    cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)}),
				"tags":     cty.SetVal([]cty.Value{cty.StringVal("a"), cty.StringVal("b")}),
				"nullable": cty.NullVal(cty.List(cty.Number)),
			}),
		}), sparseCollectionValue(t, `{keep="x"}`)},
		{"null takes non-null optional defaults", cty.ObjectVal(map[string]cty.Value{
			"keep": cty.StringVal("x"),
			"nested": cty.ObjectVal(map[string]cty.Value{
				"ports":    cty.NullVal(cty.List(cty.Number)),
				"tags":     cty.NullVal(cty.Set(cty.String)),
				"nullable": cty.ListValEmpty(cty.Number),
			}),
		}), cty.ObjectVal(map[string]cty.Value{
			"keep": cty.StringVal("x"),
			"nested": cty.ObjectVal(map[string]cty.Value{
				"nullable": cty.ListValEmpty(cty.Number),
			}),
		})},
		{"changed and empty retained", cty.ObjectVal(map[string]cty.Value{
			"keep": cty.StringVal("x"),
			"nested": cty.ObjectVal(map[string]cty.Value{
				"ports":    cty.ListVal([]cty.Value{cty.NumberIntVal(3)}),
				"tags":     cty.SetVal([]cty.Value{cty.StringVal("a"), cty.StringVal("b")}),
				"nullable": cty.ListValEmpty(cty.Number),
			}),
		}), cty.ObjectVal(map[string]cty.Value{
			"keep": cty.StringVal("x"),
			"nested": cty.ObjectVal(map[string]cty.Value{
				"ports":    cty.ListVal([]cty.Value{cty.NumberIntVal(3)}),
				"nullable": cty.ListValEmpty(cty.Number),
			}),
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !ShouldEmit(v, tt.current) {
				t.Error("required field differs from the default, so the object must emit")
			}
			if got := SparseValue(v, tt.current); !got.RawEquals(tt.want) {
				t.Errorf("SparseValue = %s, want %s", got.GoString(), tt.want.GoString())
			}
		})
	}
}
