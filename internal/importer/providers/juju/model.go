package juju

import (
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/state"
	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

// ModelUUIDResult reports the outcome of InjectModelUUID so callers can report
// writes and explain when injection was not possible.
type ModelUUIDResult int

const (
	// ModelUUIDNoVariable means no recognized variable could be updated safely.
	// Callers should warn that the UUID was not injected.
	ModelUUIDNoVariable ModelUUIDResult = iota
	// ModelUUIDAlreadySet means the user had already chosen a model. Nothing
	// was changed and nothing needs saying.
	ModelUUIDAlreadySet
	// ModelUUIDInjected means a value was written; the wrapper needs saving.
	ModelUUIDInjected
	// ModelUUIDIncomplete means the model object lacks a required attribute.
	ModelUUIDIncomplete
)

// InjectModelUUID sets the model UUID (and optionally the model name) on the
// wrapper's variables so that terraform plan sees a concrete model_uuid
// instead of "(known after apply)".
//
// This prevents the RequiresReplace cascade on juju_application resources:
// without a concrete model_uuid, Terraform computes it from a not-yet-created
// juju_model resource, triggering destroy-and-recreate for every application.
//
// The function searches for two common variable patterns in Juju modules:
//  1. A variable named "model" with an object type containing a "uuid" field
//     (used by COS-Lite and similar modules: `model = { uuid = "..." }`).
//  2. A variable named "model_uuid" of string type (direct variable).
//
// A UUID the user has already set is never overwritten, and for the object
// pattern any other fields the user set are preserved — this may run against a
// wrapper the user has already edited.
//
// Note that this is convention matching, not inference: the variable names are
// matched literally. A module that carries the model UUID under some other name
// yields ModelUUIDNoVariable, which callers must surface — silently planning
// with the UUID unset is what produces wrong resource addresses in modules that
// branch on it.
func InjectModelUUID(s *wrapper.State, uuid, name string) ModelUUIDResult {
	if uuid == "" || s == nil {
		return ModelUUIDNoVariable
	}

	// Pattern 1: object variable named "model" with a "uuid" field.
	if v := s.FindVar("model"); v != nil && v.Type != nil &&
		v.Type.Kind == tftypes.KindObject {
		if attr, ok := v.Type.Attributes["uuid"]; ok && attr.Type != nil &&
			attr.Type.Kind == tftypes.KindString {
			if _, wired := s.WiredExpression("model"); wired {
				return ModelUUIDNoVariable
			}
			_, hasOverride := s.Values["model"]
			fields := map[string]cty.Value{}
			cur, _ := s.VariableValue("model")
			if cur != cty.NilVal && cur.IsKnown() && cur.IsNull() && !v.Nullable && v.HasDefault {
				cur = v.Default
				hasOverride = false
			}
			if cur != cty.NilVal && !cur.IsNull() {
				if !cur.IsKnown() || (!cur.Type().IsObjectType() && !cur.Type().IsMapType()) {
					return ModelUUIDNoVariable
				}
				for key, value := range cur.AsValueMap() {
					fields[key] = value
				}
			}
			if current, ok := fields["uuid"]; ok {
				if !current.IsKnown() {
					return ModelUUIDNoVariable
				}
				if hasOverride && isNonEmptyString(current) {
					return ModelUUIDAlreadySet
				}
			}
			fields["uuid"] = cty.StringVal(uuid)
			if _, declared := v.Type.Attributes["name"]; declared && name != "" {
				if _, present := fields["name"]; !present {
					fields["name"] = cty.StringVal(name)
				}
			}
			for key, attr := range v.Type.Attributes {
				if _, present := fields[key]; !present && !attr.Optional {
					return ModelUUIDIncomplete
				}
			}
			s.EnsureValues()
			s.Values["model"] = cty.ObjectVal(fields)
			return ModelUUIDInjected
		}
	}

	// Pattern 2: string variable named "model_uuid".
	if v := s.FindVar("model_uuid"); v != nil && v.Type != nil &&
		v.Type.Kind == tftypes.KindString {
		if _, wired := s.WiredExpression("model_uuid"); wired {
			return ModelUUIDNoVariable
		}
		if current, ok := s.Values["model_uuid"]; ok && current != cty.NilVal {
			if !current.IsKnown() {
				return ModelUUIDNoVariable
			}
			if isNonEmptyString(current) {
				return ModelUUIDAlreadySet
			}
		}
		s.EnsureValues()
		s.Values["model_uuid"] = cty.StringVal(uuid)
		return ModelUUIDInjected
	}

	return ModelUUIDNoVariable
}

// isNonEmptyString reports whether v is a known, non-null, non-empty string.
func isNonEmptyString(v cty.Value) bool {
	return v != cty.NilVal && !v.IsNull() && v.Type() == cty.String &&
		v.IsKnown() && v.AsString() != ""
}

// ModelUUID returns the model UUID currently declared in the wrapper under
// either recognised convention, or "" when none is set.
//
// Callers use this to detect a wrapper that targets a different model than the
// one being imported. That mismatch is not cosmetic: model_uuid forces
// replacement on Juju resources, so applying it would destroy every imported
// resource and recreate it in the other model.
func ModelUUID(s *wrapper.State) string {
	if s == nil {
		return ""
	}
	if v := s.FindVar("model"); v != nil && v.Type != nil &&
		v.Type.Kind == tftypes.KindObject {
		if cur, ok := s.Values["model"]; ok && cur != cty.NilVal &&
			!cur.IsNull() && cur.Type().IsObjectType() {
			if u, ok := cur.AsValueMap()["uuid"]; ok && isNonEmptyString(u) {
				return u.AsString()
			}
		}
	}
	if v := s.FindVar("model_uuid"); v != nil && isNonEmptyString(s.Values["model_uuid"]) {
		return s.Values["model_uuid"].AsString()
	}
	return ""
}

// ExtractModelUUID returns the first model UUID found in juju_application
// resources in the state, or "" if none. When multiple applications exist in
// the same model (as is typical), they all share the same UUID, so any one
// suffices.
func ExtractModelUUID(s *state.State) string {
	if s == nil {
		return ""
	}
	for _, r := range s.Resources {
		if r.Type == "juju_application" {
			if v, ok := r.Attributes["model_uuid"]; ok {
				if s, ok := v.(string); ok && s != "" {
					return s
				}
			}
		}
	}
	return ""
}

// ExtractModelName returns the name of the first juju_model resource found in
// the state, or "" if none. This is used to populate the model variable's
// name field in the wrapper.
func ExtractModelName(s *state.State) string {
	if s == nil {
		return ""
	}
	for _, r := range s.Resources {
		if r.Type == "juju_model" {
			if v, ok := r.Attributes["name"]; ok {
				if s, ok := v.(string); ok && s != "" {
					return s
				}
			}
		}
	}
	return ""
}
