package wrapper

import (
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func TestApplyVarOverridesWholeStructuredValidation(t *testing.T) {
	cases := []struct {
		name, typ, input string
		valid            bool
	}{
		{"object wrong shape", `object({enabled=bool})`, `[1,2]`, false},
		{"object wrong attribute type", `object({enabled=bool})`, `{enabled="secret-invalid"}`, false},
		{"object missing required attribute", `object({enabled=bool})`, `{}`, true},
		{"map wrong element", `map(number)`, `{a="bad"}`, false},
		{"map incompatible dynamic elements", `map(any)`, `{a=1,b={x=2}}`, false},
		{"list wrong element", `list(bool)`, `[true,"bad"]`, false},
		{"list incompatible dynamic elements", `list(any)`, `[1,{x=2}]`, false},
		{"set wrong shape", `set(string)`, `{a="x"}`, false},
		{"tuple wrong length", `tuple([string,number])`, `["a"]`, false},
		{"tuple wrong element", `tuple([string,number])`, `["a","bad"]`, false},
		{"nested wrong element", `map(object({count=number}))`, `{a={count="bad"}}`, false},
		{"nested missing required", `list(object({count=number}))`, `[{}]`, true},
		{"malformed expression", `list(string)`, `["x"`, false},
		{"nonfinite literal", `list(number)`, `[1,1/0]`, false},
		{"nonfinite conversion", `list(number)`, `["Inf"]`, false},
		{"partial object with optional fields", `object({name=string,enabled=optional(bool,true)})`, `{name="new"}`, true},
		{"empty object with optional fields", `object({enabled=optional(bool,true)})`, `{}`, true},
		{"nested partial defaults", `map(object({meta=optional(object({enabled=optional(bool,true)}),{})}))`, `{a={}}`, true},
		{"explicit null takes optional default", `object({meta=optional(object({enabled=optional(bool,true)}),{})})`, `{meta=null}`, true},
		{"collection object partials", `list(object({name=string,enabled=optional(bool,true)}))`, `[{name="a"},{name="b",enabled=false}]`, true},
		{"terraform scalar conversions", `object({count=number,enabled=bool,name=string})`, `{count="3",enabled="true",name=4}`, true},
		{"terraform drops extra object fields", `object({name=string})`, `{name="new",extra=true}`, true},
		{"dynamic elements unify", `list(any)`, `[1,"x"]`, true},
		{"tuple heterogeneous", `tuple([number,object({name=string})])`, `[1,{name="x"}]`, true},
		{"null", `object({name=string})`, `null`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := mustVarT(t, "v", tc.typ, cty.NilVal, false)
			s := seedState(t, v, mustVarT(t, "other", "string", cty.NilVal, false))
			before := pathValue(t, `{previous="keep"}`)
			s.Values["v"] = before
			s.Values["other"] = cty.StringVal("keep")
			warnings, err := ApplyVarOverrides(s, map[string]string{"v": tc.input})
			if err != nil || (len(warnings) == 0) != tc.valid {
				t.Fatalf("warnings %v, error %v, want valid=%t", warnings, err, tc.valid)
			}
			if !tc.valid && (len(warnings) != 1 || !strings.Contains(warnings[0], "does not fit type") || strings.Contains(warnings[0], "secret-invalid")) {
				t.Fatalf("unexpected warning: %v", warnings)
			}
			want := before
			if tc.valid {
				want = pathValue(t, tc.input)
			}
			if !s.Values["v"].RawEquals(want) || !s.Values["other"].RawEquals(cty.StringVal("keep")) {
				t.Fatalf("got %s, other %s, want %s and keep", s.Values["v"].GoString(), s.Values["other"].GoString(), want.GoString())
			}
		})
	}
}

func TestApplyVarOverridesWholePartialRequiredFields(t *testing.T) {
	v := mustVarT(t, "x", `object({a=string,b=string,c=optional(bool,true)})`, cty.NilVal, false)
	for _, tc := range []struct {
		name  string
		flags map[string]string
		want  string
	}{
		{"child completes parent", map[string]string{"x": `{a="a"}`, "x.b": "b"}, `{a="a",b="b"}`},
		{"missing required field deferred to terraform", map[string]string{"x": `{a="a"}`}, `{a="a"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"x": pathValue(t, `{a="old",b="old",old_extra=true}`)}}
			warnings, err := ApplyVarOverrides(s, tc.flags)
			if err != nil || len(warnings) != 0 {
				t.Fatalf("warnings %v, error %v", warnings, err)
			}
			if !s.Values["x"].RawEquals(pathValue(t, tc.want)) {
				t.Fatalf("got %s, want %s", s.Values["x"].GoString(), tc.want)
			}
			if err := s.Write(); err != nil {
				t.Fatal(err)
			}
			parsed, err := ReadMain(s.Dir, s.Vars)
			if err != nil {
				t.Fatal(err)
			}
			if !parsed.Values["x"].RawEquals(pathValue(t, tc.want)) {
				t.Fatalf("written value %s, want %s", parsed.Values["x"].GoString(), tc.want)
			}
		})
	}
}

func TestApplyVarOverridesWholeExtraFieldsAndDefaults(t *testing.T) {
	v := mustVarT(t, "v", `object({name=string,meta=optional(object({enabled=optional(bool,true),count=optional(number,2)}),{})})`, cty.NilVal, false)
	s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}}
	input := `{name=4,extra={unrelated=[1,{complex=true}]},meta={enabled=null,extra="ignored"}}`
	warnings, err := ApplyVarOverrides(s, map[string]string{"v": input})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	if !s.Values["v"].RawEquals(pathValue(t, input)) {
		t.Fatalf("raw value changed: %s", s.Values["v"].GoString())
	}
	if err := s.Write(); err != nil {
		t.Fatal(err)
	}
	parsed, err := ReadMain(s.Dir, s.Vars)
	if err != nil {
		t.Fatal(err)
	}
	effective, err := convertPathValue(v.Type, parsed.Values["v"])
	if err != nil {
		t.Fatal(err)
	}
	want := pathValue(t, `{name="4",meta={enabled=true,count=2}}`)
	if !effective.RawEquals(want) {
		t.Fatalf("effective value %s, want %s", effective.GoString(), want.GoString())
	}
}

func TestApplyVarOverridesWholePartialDefaultsAndChild(t *testing.T) {
	v := mustVarT(t, "v", `object({name=string,nested=optional(object({a=optional(bool,true),b=optional(bool,true)}),{a=false})})`, cty.NilVal, false)
	s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{"v": pathValue(t, `{name="old",nested={a=true,b=true}}`)}}
	warnings, err := ApplyVarOverrides(s, map[string]string{"v": `{name="new"}`, "v.nested.b": "false"})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	if err := s.Write(); err != nil {
		t.Fatal(err)
	}
	parsed, err := ReadMain(s.Dir, s.Vars)
	if err != nil {
		t.Fatal(err)
	}
	effective, err := convertPathValue(v.Type, parsed.Values["v"])
	if err != nil {
		t.Fatal(err)
	}
	if effective.GetAttr("name").AsString() != "new" || !effective.GetAttr("nested").GetAttr("a").False() || !effective.GetAttr("nested").GetAttr("b").False() {
		t.Fatalf("wrong effective value: %s", effective.GoString())
	}
}

func TestApplyVarOverridesInvalidWholePreservesExpression(t *testing.T) {
	v := mustVarT(t, "v", `object({a=bool})`, cty.NilVal, false)
	s := seedState(t, v, mustVarT(t, "other", "string", cty.NilVal, false))
	s.UnknownAttrs = []RawAttr{{Name: "v", RawExpr: []byte("local.computed")}}
	warnings, err := ApplyVarOverrides(s, map[string]string{"v": `[]`, "other": "updated"})
	if err != nil || len(warnings) != 1 {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	if _, ok := s.Values["v"]; ok || s.Values["other"] != cty.StringVal("updated") {
		t.Fatalf("unexpected values: %v", s.Values)
	}
	out, err := s.RenderMain()
	if err != nil || !strings.Contains(string(out), "local.computed") {
		t.Fatalf("raw expression lost: %s; %v", out, err)
	}
}

func TestApplyVarOverridesInvalidWholeThenChildUsesPreviousValue(t *testing.T) {
	v := mustVarT(t, "v", `object({a=bool,b=bool})`, cty.NilVal, false)
	s := seedState(t, v)
	s.Values["v"] = pathValue(t, `{a=true,b=true}`)
	warnings, err := ApplyVarOverrides(s, map[string]string{"v": `[1,2]`, "v.a": "false"})
	if err != nil || len(warnings) != 1 {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	if !s.Values["v"].RawEquals(pathValue(t, `{a=false,b=true}`)) {
		t.Fatalf("got %s", s.Values["v"].GoString())
	}
}
