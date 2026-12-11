package juju

import (
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func mustVar(t *testing.T, name, typeSrc string, def cty.Value, hasDef bool) tfvars.Variable {
	t.Helper()
	tp, err := tftypes.ParseTypeExpr(typeSrc)
	if err != nil {
		t.Fatalf("parse type %q: %v", typeSrc, err)
	}
	return tfvars.Variable{
		Name:       name,
		Type:       tp,
		HasDefault: hasDef,
		Default:    def,
		Nullable:   true,
	}
}

func TestInjectModelUUID_modelObject(t *testing.T) {
	s := &wrapper.State{
		Vars: []tfvars.Variable{
			mustVar(t, "model", `object({name = string, uuid = string})`, cty.EmptyObjectVal, true),
			mustVar(t, "internal_tls", "bool", cty.True, true),
		},
	}
	if got := InjectModelUUID(s, "abc-def-123", "cos-lite"); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected for object model var", got)
	}
	uv := s.Values["model"].AsValueMap()
	if uv["uuid"].AsString() != "abc-def-123" {
		t.Errorf("model.uuid = %q, want abc-def-123", uv["uuid"].AsString())
	}
	if uv["name"].AsString() != "cos-lite" {
		t.Errorf("model.name = %q, want cos-lite", uv["name"].AsString())
	}
}

func TestInjectModelUUID_modelUuidString(t *testing.T) {
	s := &wrapper.State{
		Vars: []tfvars.Variable{
			mustVar(t, "model_uuid", "string", cty.NilVal, false),
		},
	}
	if got := InjectModelUUID(s, "xyz-789", ""); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected for string model_uuid var", got)
	}
	if s.Values["model_uuid"].AsString() != "xyz-789" {
		t.Errorf("model_uuid = %q, want xyz-789", s.Values["model_uuid"].AsString())
	}
}

func TestInjectModelUUID_nilState(t *testing.T) {
	var s *wrapper.State
	if got := InjectModelUUID(s, "x", ""); got != ModelUUIDNoVariable {
		t.Errorf("nil state: got %v, want ModelUUIDNoVariable", got)
	}
}

func TestInjectModelUUID_emptyUUID(t *testing.T) {
	s := &wrapper.State{
		Vars: []tfvars.Variable{
			mustVar(t, "model_uuid", "string", cty.NilVal, false),
		},
	}
	if got := InjectModelUUID(s, "", ""); got != ModelUUIDNoVariable {
		t.Errorf("empty UUID: got %v, want ModelUUIDNoVariable", got)
	}
}

func TestInjectModelUUID_noMatchingVar(t *testing.T) {
	s := &wrapper.State{
		Vars: []tfvars.Variable{
			mustVar(t, "region", "string", cty.StringVal("us-east-1"), true),
		},
	}
	// The distinguishing case: nothing recognised to write into. This must be
	// reported to the user, so it must not be confused with "already set".
	if got := InjectModelUUID(s, "abc", ""); got != ModelUUIDNoVariable {
		t.Errorf("no matching variable: got %v, want ModelUUIDNoVariable", got)
	}
}

func TestInjectModelUUID_missingRequiredFields(t *testing.T) {
	for _, tc := range []struct {
		name, typ, liveName string
	}{
		{"missing name", `object({name = string, uuid = string})`, ""},
		{"missing another required field", `object({name = string, uuid = string, region = string})`, "live"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &wrapper.State{Vars: []tfvars.Variable{mustVar(t, "model", tc.typ, cty.NilVal, false)}}
			if got := InjectModelUUID(s, "abc", tc.liveName); got != ModelUUIDIncomplete {
				t.Fatalf("got %v, want ModelUUIDIncomplete", got)
			}
			if _, ok := s.Values["model"]; ok {
				t.Fatal("incomplete model must not be written")
			}
		})
	}
}

// cosLiteModelType is the `model` variable type from
// canonical/observability-stack//terraform/cos-lite. It is reproduced here
// because it exercises every shape that matters: an optional string with no
// default (uuid), an optional string with one (name), a nested optional object
// (cloud) and optional maps — all of which the module's own validation
// requires to stay null whenever uuid is set.
const cosLiteModelType = `object({
  uuid  = optional(string)
  name  = optional(string, "cos-lite")
  cloud = optional(object({
    name   = string
    region = optional(string)
  }))
  annotations       = optional(map(string))
  config            = optional(map(string))
  constraints       = optional(string)
  credential        = optional(string)
  target_controller = optional(string)
})`

func newCosLiteState(t *testing.T, dir string) *wrapper.State {
	t.Helper()
	return &wrapper.State{
		Dir:             dir,
		ModuleBlockName: "cos_lite",
		Source:          "git::https://github.com/canonical/observability-stack.git//terraform/cos-lite",
		Vars:            []tfvars.Variable{mustVar(t, "model", cosLiteModelType, cty.EmptyObjectVal, true)},
		Values:          map[string]cty.Value{},
	}
}

// Injecting into COS-Lite's object-typed `model` variable must render only the
// uuid. Emitting the other fields at their zero values (e.g. cloud = {name=""},
// annotations = {}) would be non-null and would trip the module's own
// validation, which requires them to be null whenever uuid is set.
func TestInjectModelUUID_rendersSparseModelObject(t *testing.T) {
	dir := t.TempDir()
	s := newCosLiteState(t, dir)
	if got := InjectModelUUID(s, "b62cdacf-9e9b-4e35-8c5e-e334930e2b02", "cos-lite"); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected", got)
	}
	out, err := s.RenderMain()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	want := `module "cos_lite" {
  source = "git::https://github.com/canonical/observability-stack.git//terraform/cos-lite"
  model = {
    uuid = "b62cdacf-9e9b-4e35-8c5e-e334930e2b02"
  }
}
`
	if got != want {
		t.Errorf("rendered main.tf mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// The step may run against a wrapper the user has already edited, so fields
// they set must survive the injection.
func TestInjectModelUUID_preservesExistingFields(t *testing.T) {
	dir := t.TempDir()
	s := newCosLiteState(t, dir)
	s.Values["model"] = cty.ObjectVal(map[string]cty.Value{
		"constraints": cty.StringVal("arch=arm64"),
	})
	if got := InjectModelUUID(s, "abc-123", "cos-lite"); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected", got)
	}
	out, err := s.RenderMain()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, `"abc-123"`) {
		t.Errorf("uuid not injected:\n%s", got)
	}
	if !strings.Contains(got, `"arch=arm64"`) {
		t.Errorf("pre-existing field was clobbered:\n%s", got)
	}
}

func TestInjectModelUUID_preservesVariableDefault(t *testing.T) {
	s := newCosLiteState(t, t.TempDir())
	s.Vars[0].Default = cty.ObjectVal(map[string]cty.Value{
		"name":        cty.StringVal("declared-name"),
		"constraints": cty.StringVal("arch=arm64"),
	})
	if got := InjectModelUUID(s, "abc-123", "live-name"); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected", got)
	}
	out, err := s.RenderMain()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"abc-123"`, `"declared-name"`, `"arch=arm64"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %s in rendered output:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), `"live-name"`) {
		t.Errorf("live name overwrote default:\n%s", out)
	}
}

func TestInjectModelUUID_incompleteOverrideIsPreserved(t *testing.T) {
	original := cty.ObjectVal(map[string]cty.Value{"region": cty.StringVal("west")})
	s := &wrapper.State{
		Vars:   []tfvars.Variable{mustVar(t, "model", `object({name = string, uuid = string, region = string})`, cty.NilVal, false)},
		Values: map[string]cty.Value{"model": original},
	}
	if got := InjectModelUUID(s, "derived", ""); got != ModelUUIDIncomplete {
		t.Fatalf("got %v, want ModelUUIDIncomplete", got)
	}
	if !s.Values["model"].RawEquals(original) {
		t.Fatal("changed incomplete user value")
	}
}

func TestInjectModelUUID_nullModelUsesEffectiveDefault(t *testing.T) {
	for _, tc := range []struct {
		name     string
		nullable bool
		wantName bool
	}{
		{"non-nullable", false, true},
		{"nullable", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCosLiteState(t, t.TempDir())
			s.Vars[0].Nullable = tc.nullable
			s.Vars[0].Default = cty.ObjectVal(map[string]cty.Value{
				"uuid":        cty.StringVal("default-uuid"),
				"name":        cty.StringVal("declared-name"),
				"constraints": cty.StringVal("arch=arm64"),
			})
			s.Values["model"] = cty.NullVal(cty.DynamicPseudoType)
			if got := InjectModelUUID(s, "derived", ""); got != ModelUUIDInjected {
				t.Fatalf("got %v, want ModelUUIDInjected", got)
			}
			fields := s.Values["model"].AsValueMap()
			if got := fields["uuid"].AsString(); got != "derived" {
				t.Errorf("uuid = %q, want derived", got)
			}
			_, hasName := fields["name"]
			_, hasConstraints := fields["constraints"]
			if hasName != tc.wantName || hasConstraints != tc.wantName {
				t.Fatalf("incorrect default siblings: %s", s.Values["model"].GoString())
			}
			if tc.wantName {
				out, err := s.RenderMain()
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range []string{`"derived"`, `"declared-name"`, `"arch=arm64"`} {
					if !strings.Contains(string(out), want) {
						t.Errorf("missing %s in rendered output:\n%s", want, out)
					}
				}
			}
		})
	}
}

func TestInjectModelUUID_preservesPartialOverrideAndUnknownFields(t *testing.T) {
	s := newCosLiteState(t, t.TempDir())
	s.Vars[0].Default = cty.ObjectVal(map[string]cty.Value{"constraints": cty.StringVal("default")})
	s.Values["model"] = cty.ObjectVal(map[string]cty.Value{
		"legacy": cty.StringVal("keep"),
	})
	if got := InjectModelUUID(s, "abc", ""); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected", got)
	}
	values := s.Values["model"].AsValueMap()
	if values["legacy"].AsString() != "keep" {
		t.Fatalf("lost extra field: %s", s.Values["model"].GoString())
	}
	if _, ok := values["constraints"]; ok {
		t.Error("variable default must not be applied over a partial override")
	}
	out, err := s.RenderMain()
	if err != nil || !strings.Contains(string(out), `"keep"`) {
		t.Fatalf("lost extra field in output: %s, %v", out, err)
	}
}

func TestInjectModelUUID_refusesUnknownModel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value cty.Value
		raw   bool
	}{
		{"reference", cty.NilVal, true},
		{"unknown object", cty.UnknownVal(cty.DynamicPseudoType), false},
		{"unknown uuid", cty.ObjectVal(map[string]cty.Value{"uuid": cty.UnknownVal(cty.String)}), false},
		{"stale scalar", cty.StringVal("not an object"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCosLiteState(t, t.TempDir())
			if tc.raw {
				s.UnknownAttrs = []wrapper.RawAttr{{Name: "model", RawExpr: []byte("local.model")}}
			} else {
				s.Values["model"] = tc.value
			}
			if got := InjectModelUUID(s, "abc", ""); got != ModelUUIDNoVariable {
				t.Fatalf("got %v, want ModelUUIDNoVariable", got)
			}
			if tc.raw {
				if _, ok := s.Values["model"]; ok {
					t.Fatal("overwrote expression")
				}
			} else if !s.Values["model"].RawEquals(tc.value) {
				t.Fatal("overwrote unknown model")
			}
		})
	}
}

func TestInjectModelUUID_overridesDefaultUUID(t *testing.T) {
	s := newCosLiteState(t, t.TempDir())
	s.Vars[0].Default = cty.ObjectVal(map[string]cty.Value{"uuid": cty.StringVal("default")})
	if got := InjectModelUUID(s, "derived", ""); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected", got)
	}
	if got := s.Values["model"].GetAttr("uuid").AsString(); got != "derived" {
		t.Fatalf("uuid = %q, want derived", got)
	}
}

// A UUID the user chose explicitly must never be silently replaced by a
// derived one.
func TestInjectModelUUID_doesNotOverwriteExistingUUID(t *testing.T) {
	s := newCosLiteState(t, t.TempDir())
	s.Values["model"] = cty.ObjectVal(map[string]cty.Value{
		"uuid": cty.StringVal("user-chosen"),
	})
	if got := InjectModelUUID(s, "derived", "cos-lite"); got != ModelUUIDAlreadySet {
		t.Fatalf("got %v, want ModelUUIDAlreadySet (must not overwrite)", got)
	}
	if got := s.Values["model"].AsValueMap()["uuid"].AsString(); got != "user-chosen" {
		t.Errorf("uuid = %q, want user-chosen", got)
	}
}

func TestInjectModelUUID_doesNotOverwriteExistingModelUUIDString(t *testing.T) {
	s := &wrapper.State{
		Vars:   []tfvars.Variable{mustVar(t, "model_uuid", "string", cty.StringVal(""), true)},
		Values: map[string]cty.Value{"model_uuid": cty.StringVal("user-chosen")},
	}
	if got := InjectModelUUID(s, "derived", ""); got != ModelUUIDAlreadySet {
		t.Fatalf("got %v, want ModelUUIDAlreadySet (must not overwrite)", got)
	}
	if got := s.Values["model_uuid"].AsString(); got != "user-chosen" {
		t.Errorf("model_uuid = %q, want user-chosen", got)
	}
}

func TestInjectModelUUID_refusesUnknownDirectUUID(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  bool
	}{
		{"reference", true},
		{"unknown value", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &wrapper.State{
				ModuleBlockName: "example",
				Source:          "./module",
				Vars:            []tfvars.Variable{mustVar(t, "model_uuid", "string", cty.NilVal, false)},
			}
			if tc.raw {
				s.UnknownAttrs = []wrapper.RawAttr{{Name: "model_uuid", RawExpr: []byte("local.model_uuid")}}
			} else {
				s.Values = map[string]cty.Value{"model_uuid": cty.UnknownVal(cty.String)}
			}
			if got := InjectModelUUID(s, "derived", ""); got != ModelUUIDNoVariable {
				t.Fatalf("got %v, want ModelUUIDNoVariable", got)
			}
			if tc.raw {
				out, err := s.RenderMain()
				if err != nil || !strings.Contains(string(out), "local.model_uuid") || strings.Contains(string(out), "derived") {
					t.Fatalf("lost expression: %s, %v", out, err)
				}
			} else if !s.Values["model_uuid"].RawEquals(cty.UnknownVal(cty.String)) {
				t.Fatal("overwrote unknown UUID")
			}
		})
	}
}

// An empty-string uuid means "unset", so injection should still fill it.
func TestInjectModelUUID_fillsEmptyUUID(t *testing.T) {
	s := newCosLiteState(t, t.TempDir())
	s.Values["model"] = cty.ObjectVal(map[string]cty.Value{"uuid": cty.StringVal("")})
	if got := InjectModelUUID(s, "derived", "cos-lite"); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected (empty uuid should be filled)", got)
	}
	if got := s.Values["model"].AsValueMap()["uuid"].AsString(); got != "derived" {
		t.Errorf("uuid = %q, want derived", got)
	}
}

// A missing name is left to Terraform's optional-field default.
func TestInjectModelUUID_UnknownNameFallsBackToDeclaredDefault(t *testing.T) {
	dir := t.TempDir()
	s := newCosLiteState(t, dir)
	// name deliberately empty: the live model name could not be determined.
	if got := InjectModelUUID(s, "b62cdacf-9e9b-4e35-8c5e-e334930e2b02", ""); got != ModelUUIDInjected {
		t.Fatalf("got %v, want ModelUUIDInjected", got)
	}
	out, err := s.RenderMain()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `name`) {
		t.Errorf("name should be pruned as at-default, got:\n%s", out)
	}
	want := `module "cos_lite" {
  source = "git::https://github.com/canonical/observability-stack.git//terraform/cos-lite"
  model = {
    uuid = "b62cdacf-9e9b-4e35-8c5e-e334930e2b02"
  }
}
`
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}
