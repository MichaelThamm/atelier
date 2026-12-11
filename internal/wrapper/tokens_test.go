package wrapper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"

	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func TestTokensForValueRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		val  cty.Value
	}{
		{"for first", cty.ObjectVal(map[string]cty.Value{"for": cty.NumberIntVal(1), "z": cty.StringVal("zeta")})},
		{"for later", cty.ObjectVal(map[string]cty.Value{"a": cty.True, "for": cty.NumberIntVal(1)})},
		{"nested", cty.ObjectVal(map[string]cty.Value{"outer": cty.ObjectVal(map[string]cty.Value{"for": cty.NumberIntVal(1)})})},
		{"list", cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"for": cty.NumberIntVal(1)})})},
		{"map", cty.MapVal(map[string]cty.Value{"for": cty.NumberIntVal(1)})},
		{"quoted and escaped", cty.ObjectVal(map[string]cty.Value{"a.b": cty.StringVal("${for}"), "for": cty.StringVal("%{ if x }"), "if": cty.True})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := TokensForValue(tc.val).Bytes()
			expr, diags := hclsyntax.ParseExpression(src, "test.tf", hcl.InitialPos)
			if diags.HasErrors() {
				t.Fatalf("parse: %s\n%s", diags.Error(), src)
			}
			got, diags := expr.Value(nil)
			if diags.HasErrors() {
				t.Fatalf("evaluate: %s\n%s", diags.Error(), src)
			}
			// HCL reads map and list literals as objects and tuples.
			got, err := convert.Convert(got, tc.val.Type())
			if err != nil || !got.RawEquals(tc.val) {
				t.Fatalf("got %s, want %s: %v", got.GoString(), tc.val.GoString(), err)
			}
		})
	}
}

func TestWriteForKeyRoundTrip(t *testing.T) {
	flat := `object({a = optional(string, "keep"), for = optional(number, 0), z = optional(string, "keepz")})`
	nested := `object({nested = optional(object({z = optional(string, "keepz"), for = optional(number, 0)}))})`
	cases := []struct {
		name, typ, key, input, want string
	}{
		{"whole variable", flat, "v", `{z = "zeta", for = 1}`, `{for = 1, z = "zeta"}`},
		{"whole variable nested", nested, "v", `{nested = {z = "zeta", for = 1}}`, `{nested = {for = 1, z = "zeta"}}`},
		{"dotted path", flat, "v.for", "1", `{for = 1}`},
		{"dotted nested", nested, "v.nested.for", "1", `{nested = {for = 1}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := mustVarT(t, "v", tc.typ, cty.EmptyObjectVal, true)
			s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}}
			warnings, err := ApplyVarOverrides(s, map[string]string{tc.key: tc.input})
			if err != nil || len(warnings) != 0 {
				t.Fatalf("warnings %v, error %v", warnings, err)
			}
			if err := s.Write(); err != nil {
				t.Fatal(err)
			}
			written, err := os.ReadFile(filepath.Join(s.Dir, MainTF))
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := ReadMain(s.Dir, s.Vars)
			if err != nil {
				t.Fatalf("read main.tf: %v\n%s", err, written)
			}
			if !strings.Contains(string(written), `"for"`) {
				t.Fatalf("expected quoted for key:\n%s", written)
			}
			want := pathValue(t, strings.ReplaceAll(tc.want, "for =", `"for" =`))
			got, ok := parsed.Values["v"]
			if !ok || !got.RawEquals(want) {
				t.Fatalf("got %s, want %s\n%s", got.GoString(), want.GoString(), written)
			}
		})
	}
}

func TestRenderTFVarsForKeyRoundTrip(t *testing.T) {
	v := mustVarT(t, "v", `map(number)`, cty.NilVal, false)
	want := cty.ObjectVal(map[string]cty.Value{"for": cty.NumberIntVal(1)})
	out := RenderTFVarsValues([]tfvars.Variable{v}, map[string]cty.Value{"v": want})
	file, diags := hclsyntax.ParseConfig(out, "test.tfvars", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatalf("parse tfvars: %s\n%s", diags.Error(), out)
	}
	attrs, diags := file.Body.JustAttributes()
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	got, diags := attrs["v"].Expr.Value(nil)
	if diags.HasErrors() || !got.RawEquals(want) {
		t.Fatalf("got %s, want %s: %s", got.GoString(), want.GoString(), diags.Error())
	}
}
