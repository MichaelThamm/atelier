package wrapper

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func pathValue(t *testing.T, src string) cty.Value {
	t.Helper()
	v, err := tftypes.ParseValueExpr(src)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestApplyVarPathValues(t *testing.T) {
	cases := []struct {
		name, typ, def, current, path, input, want string
		hasDefault                                 bool
	}{
		{"default siblings", `object({a=bool,b=bool})`, `{a=true,b=true}`, "", "v.a", "false", `{a=false,b=true}`, true},
		{"current beats default", `object({a=bool,b=bool})`, `{a=true,b=true}`, `{a=true,b=false}`, "v.a", "false", `{a=false,b=false}`, true},
		{"unset required", `object({nested=object({a=bool})})`, "", "", "v.nested.a", "true", `{nested={a=true}}`, false},
		{"null root", `object({nested=object({a=bool})})`, "null", "", "v.nested.a", "true", `{nested={a=true}}`, true},
		{"null child", `object({nested=object({a=bool})})`, "", `{nested=null}`, "v.nested.a", "true", `{nested={a=true}}`, false},
		{"optional object default", `object({nested=optional(object({a=bool,b=bool}),{a=true,b=true})})`, "{}", "", "v.nested.a", "false", `{nested={a=false,b=true}}`, true},
		{"null optional object uses default", `object({nested=optional(object({a=bool,b=bool}),{a=true,b=false})})`, "", `{nested=null}`, "v.nested.a", "false", `{nested={a=false,b=false}}`, false},
		{"null optional map uses default", `object({nested=optional(map(bool),{a=true,b=false})})`, "", `{nested=null}`, "v.nested.a", "false", `{nested={a=false,b=false}}`, false},
		{"map keys", `map(string)`, `{old="one"}`, "", "v.new-key", "two", `{old="one",new-key="two"}`, true},
		{"heterogeneous map objects", `map(object({a=optional(bool),b=optional(string)}))`, "", `{one={a=true},two={b="keep"}}`, "v.one.b", "new", `{one={a=true,b="new"},two={b="keep"}}`, false},
		{"maps nested in object", `object({labels=map(string)})`, "", `{labels={old="x"}}`, "v.labels.new", "y", `{labels={old="x",new="y"}}`, false},
		{"number fraction", `object({n=number})`, "", "", "v.n", "3.14", `{n=3.14}`, false},
		{"empty object default", `object({a=optional(bool,true)})`, "{}", "", "v.a", "false", `{a=false}`, true},
		{"dynamic literal", `map(any)`, "{}", "", "v.a", `{b=true}`, `{a={b=true}}`, true},
		{"dynamic string", `map(any)`, "{}", "", "v.a", "hello-world", `{a="hello-world"}`, true},
		{"partial composite", `object({a=object({x=bool,y=optional(bool)})})`, "", "", "v.a", `{y=true}`, `{a={y=true}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := cty.NilVal
			if tc.def != "" {
				def = pathValue(t, tc.def)
			}
			s := seedState(t, mustVarT(t, "v", tc.typ, def, tc.hasDefault))
			if tc.current != "" {
				s.Values["v"] = pathValue(t, tc.current)
			}
			warnings, err := ApplyVarOverrides(s, map[string]string{tc.path: tc.input})
			if err != nil || len(warnings) != 0 {
				t.Fatalf("warnings %v, error %v", warnings, err)
			}
			want := pathValue(t, tc.want)
			if !s.Values["v"].RawEquals(want) {
				t.Errorf("got %s, want %s", s.Values["v"].GoString(), want.GoString())
			}
		})
	}
}

func TestApplyVarPathNonNullableNullRoot(t *testing.T) {
	v := mustVarT(t, "v", `object({a=optional(bool,true),b=optional(bool,true)})`, pathValue(t, `{a=true,b=false}`), true)
	for _, nullable := range []bool{false, true} {
		t.Run(fmt.Sprintf("nullable=%t", nullable), func(t *testing.T) {
			v.Nullable = nullable
			s := seedState(t, v)
			s.Values["v"] = cty.NullVal(cty.DynamicPseudoType)
			if _, err := ApplyVarOverrides(s, map[string]string{"v.a": "false"}); err != nil {
				t.Fatal(err)
			}
			want := `{a=false,b=false}`
			if nullable {
				want = `{a=false}`
			}
			if !s.Values["v"].RawEquals(pathValue(t, want)) {
				t.Fatalf("got %s, want %s", s.Values["v"].GoString(), want)
			}
		})
	}
}

func TestApplyVarPathFromCtyMap(t *testing.T) {
	v := mustVarT(t, "v", `map(object({a=optional(bool),b=optional(string)}))`, cty.NilVal, false)
	item := cty.ObjectVal(map[string]cty.Value{"a": cty.True, "b": cty.NullVal(cty.String)})
	s := seedState(t, v)
	s.Values["v"] = cty.MapVal(map[string]cty.Value{"one": item, "two": item})
	_, err := ApplyVarOverrides(s, map[string]string{"v.one": `{a=false}`})
	if err != nil {
		t.Fatal(err)
	}
	values := s.Values["v"].AsValueMap()
	if !values["two"].RawEquals(item) || !values["one"].RawEquals(pathValue(t, `{a=false}`)) {
		t.Fatalf("siblings changed: %s", s.Values["v"].GoString())
	}
}

func TestApplyVarPathFailuresDoNotMutate(t *testing.T) {
	cases := []struct{ name, typ, current, path, input string }{
		{"unknown variable", `object({a=bool})`, `{a=true}`, "missing.a", "false"},
		{"unknown attr", `object({a=bool})`, `{a=true}`, "v.missing", "false"},
		{"empty segment", `object({a=bool})`, `{a=true}`, "v..a", "false"},
		{"scalar schema", `object({a=bool})`, `{a=true}`, "v.a.b", "false"},
		{"unknown schema", `map(any)`, `{a={b=true}}`, "v.a.b", "false"},
		{"list schema", `object({a=list(string)})`, `{a=["x"]}`, "v.a.0", "false"},
		{"scalar current", `object({a=object({b=bool})})`, `{a="stale"}`, "v.a.b", "false"},
		{"bad bool", `object({a=bool})`, `{a=true}`, "v.a", "secret-invalid"},
		{"bad number", `object({a=number})`, `{a=3}`, "v.a", "123secret-invalid"},
		{"bad composite shape", `object({a=map(string)})`, `{a={x="y"}}`, "v.a", "[1, 2]"},
		{"bad composite element", `object({a=map(bool)})`, `{a={x=true}}`, "v.a", `{x="bad"}`},
		{"unknown composite attr", `object({a=object({b=optional(bool)})})`, `{a={b=true}}`, "v.a", `{typo=true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := seedState(t, mustVarT(t, "v", tc.typ, cty.NilVal, false))
			before := pathValue(t, tc.current)
			s.Values["v"] = before
			_, err := ApplyVarOverrides(s, map[string]string{tc.path: tc.input})
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(err.Error(), tc.input) && strings.Contains(tc.input, "secret-invalid") {
				t.Fatalf("error leaked value: %v", err)
			}
			if !s.Values["v"].RawEquals(before) {
				t.Fatalf("value changed: %s", s.Values["v"].GoString())
			}
		})
	}
}

func TestApplyVarPathDynamicMapUnification(t *testing.T) {
	cases := []struct {
		name, typ, current, path, input string
		valid                           bool
	}{
		{"incompatible root map", `map(any)`, `{a=1}`, "v.b", `{x=2}`, false},
		{"incompatible nested map", `object({m=map(any)})`, `{m={a=1}}`, "v.m.b", `{x=2}`, false},
		{"incompatible map leaf", `object({m=map(any)})`, `{m={a=1}}`, "v.m", `{a=1,b={x=2}}`, false},
		{"incompatible map inside leaf", `object({nested=object({m=map(any)})})`, `{}`, "v.nested", `{m={a=1,b={x=2}}}`, false},
		{"unifiable primitives", `map(any)`, `{a=1}`, "v.b", `2`, true},
		{"new string would coerce number sibling", `map(any)`, `{a=1}`, "v.b", `text`, false},
		{"previously coerced sibling remains string", `map(any)`, `{a=1,b="x"}`, "v.b", `text`, true},
		{"removing old coercion changes sibling", `map(any)`, `{a=1,b="x"}`, "v.b", `2`, false},
		{"nested map changes sibling", `object({m=map(any)})`, `{m={a=1}}`, "v.m.b", `text`, false},
		{"unifiable different objects change sibling type", `map(any)`, `{a={x=1}}`, "v.b", `{y=2}`, false},
		{"null element changes type", `map(any)`, `{a=null}`, "v.b", `{x=2}`, false},
		{"previous invalid map cannot prove sibling preservation", `map(any)`, `{a=1,b={x=1}}`, "v.b", `2`, false},
		{"single key replacement changes type", `map(any)`, `{a=1}`, "v.a", `text`, true},
		{"partial objects stay valid", `map(object({a=optional(bool),b=optional(string)}))`, `{one={a=true},two={b="keep"}}`, "v.one.a", `false`, true},
		{"nested any coerces sibling", `map(object({x=any}))`, `{a={x=1}}`, "v.b", `{x="text"}`, false},
		{"nested any path coerces sibling", `map(object({x=any}))`, `{a={x=1},b={x=2}}`, "v.b.x", `text`, false},
		{"nested any existing coercion remains", `map(object({x=any}))`, `{a={x=1},b={x="old"}}`, "v.b.x", `new`, true},
		{"nested any incompatible", `map(object({x=any}))`, `{a={x=1}}`, "v.b", `{x={nested=2}}`, false},
		{"nested any and optional defaults", `map(object({x=any,flag=optional(bool,true)}))`, `{a={x=1}}`, "v.b", `{x=2}`, true},
		{"nested any optional nonempty default", `map(object({x=any,meta=optional(object({a=optional(bool,true),b=optional(bool,true)}),{b=false})}))`, `{a={x=1}}`, "v.b", `{x=2}`, true},
		{"nested any incomplete object", `map(object({x=any,required=string}))`, `{a={x=1}}`, "v.b", `{x=2}`, true},
		{"outer coercion already preserves inner sibling", `map(map(any))`, `{a={x=1},b={x="s"}}`, "v.a.y", `text`, true},
		{"outer and inner siblings changed", `map(map(any))`, `{a={x=1},b={x=2}}`, "v.a.y", `text`, false},
		{"inner sibling changed", `map(map(any))`, `{a={x=1}}`, "v.a.y", `text`, false},
		{"inner and outer siblings unchanged", `map(map(any))`, `{a={x=1},b={x=2}}`, "v.a.y", `3`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := seedState(t, mustVarT(t, "v", tc.typ, cty.NilVal, false))
			before := pathValue(t, tc.current)
			s.Values["v"] = before
			_, err := ApplyVarOverrides(s, map[string]string{tc.path: tc.input})
			if (err == nil) != tc.valid {
				t.Fatalf("error = %v, want valid=%t", err, tc.valid)
			}
			if !tc.valid && !s.Values["v"].RawEquals(before) {
				t.Fatalf("failed override changed value: %s", s.Values["v"].GoString())
			}
		})
	}
}

func TestApplyVarPathDynamicMapPreservesOptionalDefaults(t *testing.T) {
	v := mustVarT(t, "v", `map(object({x=any,meta=optional(object({a=optional(bool,true),b=optional(bool,true)}),{b=false})}))`, pathValue(t, `{a={x=1}}`), true)
	s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}}
	if _, err := ApplyVarOverrides(s, map[string]string{"v.b": `{x=2}`}); err != nil {
		t.Fatal(err)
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
	for _, key := range []string{"a", "b"} {
		meta := effective.AsValueMap()[key].GetAttr("meta")
		if !meta.GetAttr("a").True() || !meta.GetAttr("b").False() {
			t.Fatalf("%s lost optional defaults: %s", key, meta.GoString())
		}
	}
}

func TestApplyVarPathDynamicCollections(t *testing.T) {
	cases := []struct {
		name, typ, current, path, input string
		valid                           bool
	}{
		{"list rejects incompatible elements", `object({a=list(any)})`, `{a=[1,2]}`, "v.a", `[1,{x=2}]`, false},
		{"set rejects incompatible elements", `object({a=set(any)})`, `{a=[1,2]}`, "v.a", `[1,{x=2}]`, false},
		{"nested list rejects incompatible elements", `object({a=object({b=list(any)})})`, `{a={b=[1]}}`, "v.a", `{b=[1,{x=2}]}`, false},
		{"list accepts convertible elements", `object({a=list(any)})`, `{a=[1,2]}`, "v.a", `[1,"x"]`, true},
		{"set accepts convertible elements", `object({a=set(any)})`, `{a=[1,2]}`, "v.a", `[1,"x"]`, true},
		{"tuple accepts heterogeneous elements", `object({a=tuple([any,any])})`, `{a=[1,2]}`, "v.a", `[1,{x=2}]`, true},
		{"nested list incompatible across children", `object({a=list(list(any))})`, `{a=[[1]]}`, "v.a", `[[1],[{x=2}]]`, false},
		{"nested set incompatible across children", `object({a=set(list(any))})`, `{a=[[1]]}`, "v.a", `[[1],[{x=2}]]`, false},
		{"nested list accepts compatible children", `object({a=list(list(any))})`, `{a=[[1]]}`, "v.a", `[[1],[2]]`, true},
		{"tuple in list accepts heterogeneous positions", `object({a=list(tuple([any,any]))})`, `{a=[[1,"a"]]}`, "v.a", `[[1,{x=2}],[2,{x=3}]]`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := seedState(t, mustVarT(t, "v", tc.typ, cty.NilVal, false))
			before := pathValue(t, tc.current)
			s.Values["v"] = before
			_, err := ApplyVarOverrides(s, map[string]string{tc.path: tc.input})
			if (err == nil) != tc.valid {
				t.Fatalf("error = %v, want valid=%t", err, tc.valid)
			}
			if !tc.valid && !s.Values["v"].RawEquals(before) {
				t.Fatalf("failed override changed value: %s", s.Values["v"].GoString())
			}
		})
	}
}

func TestApplyVarPathDynamicMapUnknownSibling(t *testing.T) {
	s := seedState(t, mustVarT(t, "v", `map(any)`, cty.NilVal, false))
	before := cty.ObjectVal(map[string]cty.Value{
		"a": cty.UnknownVal(cty.DynamicPseudoType),
		"b": cty.NumberIntVal(1),
	})
	s.Values["v"] = before
	if _, err := ApplyVarOverrides(s, map[string]string{"v.b": "2"}); err == nil {
		t.Fatal("expected error for unknown sibling")
	}
	if !s.Values["v"].RawEquals(before) {
		t.Fatal("failed update changed the map")
	}
}

func TestApplyVarPathUnknownValueAndExpression(t *testing.T) {
	v := mustVarT(t, "v", `object({a=object({b=bool})})`, cty.EmptyObjectVal, true)
	for _, current := range []cty.Value{
		cty.UnknownVal(cty.DynamicPseudoType),
		cty.ObjectVal(map[string]cty.Value{"a": cty.UnknownVal(cty.DynamicPseudoType)}),
	} {
		s := seedState(t, v)
		s.Values["v"] = current
		_, err := ApplyVarOverrides(s, map[string]string{"v.a.b": "true"})
		if err == nil || !s.Values["v"].RawEquals(current) {
			t.Fatalf("error %v, value %s", err, s.Values["v"].GoString())
		}
	}
	s := seedState(t, v)
	s.UnknownAttrs = []RawAttr{{Name: "v", RawExpr: []byte("local.computed")}}
	_, err := ApplyVarOverrides(s, map[string]string{"v.a.b": "true"})
	if err == nil || len(s.Values) != 0 {
		t.Fatalf("error %v, values %v", err, s.Values)
	}
	out, err := s.RenderMain()
	if err != nil || !strings.Contains(string(out), "local.computed") {
		t.Fatalf("raw expression lost: %s; %v", out, err)
	}
}

func TestApplyVarOverridesRejectsInfiniteNumbers(t *testing.T) {
	for _, value := range []string{"Inf", "+Inf", "-Inf"} {
		t.Run(value, func(t *testing.T) {
			s := seedState(t,
				mustVarT(t, "n", "number", cty.NilVal, false),
				mustVarT(t, "v", `object({n=number})`, cty.NilVal, false),
			)
			s.Values["n"] = cty.NumberIntVal(1)
			before := pathValue(t, `{n=1}`)
			s.Values["v"] = before
			warnings, err := ApplyVarOverrides(s, map[string]string{"n": value, "v.n": value})
			if len(warnings) != 1 || err == nil {
				t.Fatalf("warnings %v, error %v", warnings, err)
			}
			if !s.Values["n"].RawEquals(cty.NumberIntVal(1)) || !s.Values["v"].RawEquals(before) {
				t.Fatalf("infinite override changed values: %v", s.Values)
			}
		})
	}
}

func TestApplyVarPathRejectsNestedInfiniteNumbers(t *testing.T) {
	cases := []struct{ typ, current, path, input string }{
		{`map(any)`, `{a=1}`, "v.b", `1/0`},
		{`map(any)`, `{a={x=1}}`, "v.b", `{x=[1,-1/0]}`},
		{`object({a=list(number)})`, `{a=[1]}`, "v.a", `[1,1/0]`},
		{`object({a=object({x=number})})`, `{a={x=1}}`, "v.a", `{x=1/0}`},
		{`object({a=tuple([any,any])})`, `{a=[1,2]}`, "v.a", `[1,{x=1/0}]`},
	}
	for _, tc := range cases {
		t.Run(tc.typ+"/"+tc.input, func(t *testing.T) {
			s := seedState(t, mustVarT(t, "v", tc.typ, cty.NilVal, false))
			before := pathValue(t, tc.current)
			s.Values["v"] = before
			if _, err := ApplyVarOverrides(s, map[string]string{tc.path: tc.input}); err == nil {
				t.Fatal("expected error for non-finite number")
			}
			if !s.Values["v"].RawEquals(before) {
				t.Fatalf("failed override changed value: %s", s.Values["v"].GoString())
			}
		})
	}
}

func TestApplyVarOverridesRejectsInfiniteWholeAndExistingValues(t *testing.T) {
	v := mustVarT(t, "v", `map(any)`, cty.NilVal, false)
	s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}}
	warnings, err := ApplyVarOverrides(s, map[string]string{"v": `{a=1/0}`, "v.b": "2"})
	if err != nil || len(warnings) != 1 {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	if !s.Values["v"].RawEquals(pathValue(t, `{b=2}`)) {
		t.Fatalf("unexpected value: %s", s.Values["v"].GoString())
	}
	out, err := s.RenderMain()
	if err != nil || strings.Contains(string(out), "Inf") {
		t.Fatalf("invalid rendering: %s; %v", out, err)
	}
	for _, input := range []string{`{a=1/0}`, `{a={x=[1,-1/0]}}`} {
		before := pathValue(t, input)
		s.Values["v"] = before
		if _, err := ApplyVarOverrides(s, map[string]string{"v.a": "2"}); err == nil {
			t.Fatal("expected error for existing non-finite value")
		}
		if !s.Values["v"].RawEquals(before) {
			t.Fatal("failed update changed value")
		}
	}
}

func TestApplyVarPathErrorAndRootWarning(t *testing.T) {
	s := seedState(t, mustVarT(t, "v", `object({a=bool})`, cty.NilVal, false))
	warnings, err := ApplyVarOverrides(s, map[string]string{"unknown": "secret-value", "v.bad": "secret-value"})
	if len(warnings) != 1 || err == nil || strings.Contains(warnings[0], "secret-value") || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	if len(s.Values) != 0 {
		t.Fatalf("failed paths changed state: %v", s.Values)
	}
}

func TestApplyVarPathOrdering(t *testing.T) {
	s := seedState(t, mustVarT(t, "v", `object({a=object({x=bool,y=bool})})`, cty.NilVal, false))
	warnings, err := ApplyVarOverrides(s, map[string]string{
		"v.a.x": "true", "v.a": `{x=false,y=true}`, "v": `{a={x=false,y=false}}`,
	})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("warnings %v, error %v", warnings, err)
	}
	want := pathValue(t, `{a={x=true,y=true}}`)
	if !s.Values["v"].RawEquals(want) {
		t.Fatalf("got %s, want %s", s.Values["v"].GoString(), want.GoString())
	}
}

func TestApplyVarPathRenderedValues(t *testing.T) {
	cases := []struct {
		name, typ, def, current, path, input, want string
		hasDefault                                 bool
	}{
		{"variable default sibling", `object({grafana=optional(bool,true),alertmanager=optional(bool,true)})`, `{grafana=false}`, "", "v.alertmanager", "false", `{grafana=false,alertmanager=false}`, true},
		{"empty argument overrides variable default", `object({grafana=optional(bool,true)})`, `{grafana=false}`, "", "v.grafana", "true", `{}`, true},
		{"nested optional default sibling", `object({nested=optional(object({x=optional(bool,true),y=optional(bool,true)}),{x=false})})`, `{}`, "", "v.nested.y", "false", `{nested={x=false,y=false}}`, true},
		{"partial prior uses type defaults", `object({a=optional(bool,true),b=optional(bool,true)})`, `{a=false,b=false}`, `{a=false}`, "v.a", "true", `{}`, true},
		{"required field zero", `object({required=bool,changed=optional(bool,true)})`, "", `{required=false}`, "v.changed", "false", `{required=false,changed=false}`, false},
		{"null root to empty object", `object({a=optional(bool,true)})`, "null", "", "v.a", "true", `{}`, true},
		{"unknown sibling survives", `object({a=bool})`, "", `{a=true,legacy="keep"}`, "v.a", "false", `{a=false,legacy="keep"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := cty.NilVal
			if tc.def != "" {
				def = pathValue(t, tc.def)
			}
			v := mustVarT(t, "v", tc.typ, def, tc.hasDefault)
			s := &State{Dir: t.TempDir(), ModuleBlockName: "test", Source: "./module", Vars: []tfvars.Variable{v}, Values: map[string]cty.Value{}}
			if tc.current != "" {
				s.Values["v"] = pathValue(t, tc.current)
			}
			if _, err := ApplyVarOverrides(s, map[string]string{tc.path: tc.input}); err != nil {
				t.Fatal(err)
			}
			if err := s.Write(); err != nil {
				t.Fatal(err)
			}
			parsed, err := ReadMain(s.Dir, s.Vars)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := parsed.Values["v"]
			if !ok || !got.RawEquals(pathValue(t, tc.want)) {
				body, _ := os.ReadFile(filepath.Join(s.Dir, MainTF))
				t.Fatalf("rendered %s; expected v=%s", body, tc.want)
			}
		})
	}
}
