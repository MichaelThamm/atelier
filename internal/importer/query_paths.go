package importer

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

// prepareDottedQueryVars handles only parents used by a selected list block.
// Never put inherited wrapper values or defaults into Terraform arguments.
func prepareDottedQueryVars(selected []ListResource, opts Options, queryVars map[string]string) (map[string]cty.Type, map[string]bool, error) {
	types := map[string]cty.Type{}
	redacted := map[string]bool{}
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(opts.VarOverrides)) {
		parent, _, dotted := strings.Cut(key, ".")
		if !dotted || seen[parent] {
			continue
		}
		seen[parent] = true
		relevant := false
		var schemaType cty.Type
		conflictingTypes := false
		for _, lr := range selected {
			if len(lr.ConfigAttrs) == 0 {
				relevant = true // same fallback as configKeysFor
			}
			for _, attr := range lr.ConfigAttrs {
				if attr.Name != parent {
					continue
				}
				relevant = true
				if attr.Type == cty.NilType || attr.Type == cty.DynamicPseudoType {
					continue
				}
				if schemaType != cty.NilType && !schemaType.Equals(attr.Type) {
					conflictingTypes = true
				}
				schemaType = attr.Type
			}
		}
		if !relevant {
			continue
		}
		if conflictingTypes {
			schemaType = cty.NilType
		}

		rootDeclared := slices.Contains(ExistingVars(opts.Dir), parent)
		if value, explicit := opts.ExplicitQueryConfig[parent]; explicit {
			if rootDeclared {
				vars, err := tfvars.LoadDir(opts.Dir)
				if err != nil {
					return nil, nil, fmt.Errorf("--query-var %s: cannot inspect the existing root variable declaration; check the Terraform configuration", parent)
				}
				found := false
				for _, v := range vars {
					if v.Name != parent {
						continue
					}
					found = true
					if v.Type == nil || v.Type.IsPrimitive() || v.Type.Kind == tftypes.KindAny {
						continue
					}
					parsed, err := tftypes.ParseValueExpr(value)
					if err == nil && queryValueDropsFields(parsed, v.Type) {
						return nil, nil, fmt.Errorf("--query-var %s: the root variable type would discard supplied fields; change the root variable type or remove those fields", parent)
					}
				}
				if !found {
					return nil, nil, fmt.Errorf("--query-var %s: cannot inspect the existing root variable declaration; check the Terraform configuration", parent)
				}
				continue // Terraform applies the existing declaration and its defaults.
			}
			// A string schema deliberately treats even HCL-looking text as a string.
			if schemaType == cty.String {
				continue
			}
			expr, diags := hclsyntax.ParseExpression([]byte(value), "query variable", hcl.InitialPos)
			if !diags.HasErrors() {
				v, evalDiags := expr.Value(nil)
				if !evalDiags.HasErrors() && v.IsWhollyKnown() && !v.IsNull() && (v.Type().IsObjectType() || v.Type().IsTupleType()) {
					ty, ok := queryValueType(v, schemaType)
					if !ok {
						return nil, nil, fmt.Errorf("--query-var %s: cannot represent this value as a Terraform query variable type; declare a compatible root variable or use a different value", parent)
					}
					types[parent] = ty
					continue
				}
			}
			if schemaType != cty.NilType && schemaType != cty.DynamicPseudoType {
				if !validQueryType(schemaType) {
					return nil, nil, fmt.Errorf("--query-var %s: cannot represent the provider's query variable type; declare a compatible root variable", parent)
				}
				types[parent] = schemaType
			}
			continue
		}

		if opts.WrapperState == nil {
			return nil, nil, fmt.Errorf("--var %s: cannot prepare query value; supply --query-var %s=VALUE explicitly", parent, parent)
		}
		val, ok := opts.WrapperState.Values[parent]
		explicitValue, safe := wrapper.ExplicitVarOverrideValue(opts.WrapperState.FindVar(parent), opts.VarOverrides)
		if !ok || val == cty.NilVal || !val.IsWhollyKnown() || val.ContainsMarked() || !safe || !val.RawEquals(explicitValue) || !wrapper.ExplicitValueIsEffective(opts.WrapperState.FindVar(parent), val) || schemaType == cty.String {
			return nil, nil, fmt.Errorf("--var %s: updated query value includes inherited values or cannot be represented safely; supply --query-var %s=VALUE explicitly", parent, parent)
		}
		if rootDeclared {
			vars, err := tfvars.LoadDir(opts.Dir)
			complex := false
			if err == nil {
				for _, v := range vars {
					if v.Name == parent && v.Type != nil && (v.Type.Kind == tftypes.KindObject || v.Type.Kind == tftypes.KindMap) && wrapper.ExplicitValueIsEffective(&v, val) {
						complex = true
					}
				}
			}
			if !complex {
				return nil, nil, fmt.Errorf("--var %s: the root query variable cannot safely preserve the updated value; supply --query-var %s=VALUE explicitly", parent, parent)
			}
		} else {
			ty, representable := queryValueType(val, schemaType)
			if !representable {
				return nil, nil, fmt.Errorf("--var %s: cannot represent the updated query value safely; supply --query-var %s=VALUE explicitly", parent, parent)
			}
			types[parent] = ty
		}
		queryVars[parent] = string(wrapper.TokensForValue(val).Bytes())
		redacted[parent] = true
	}
	return types, redacted, nil
}

// queryValueDropsFields detects object attributes discarded by a root type
// constraint. Terraform remains responsible for coercions and defaults.
func queryValueDropsFields(value cty.Value, typ *tftypes.Type) bool {
	if typ == nil || !value.IsKnown() || value.IsNull() {
		return false
	}
	valueType := value.Type()
	switch typ.Kind {
	case tftypes.KindObject, tftypes.KindMap:
		if !valueType.IsObjectType() && !valueType.IsMapType() {
			return false
		}
		for name, child := range value.AsValueMap() {
			childType := typ.Element
			if typ.Kind == tftypes.KindObject {
				attr := typ.Attributes[name]
				if attr == nil {
					return true
				}
				childType = attr.Type
			}
			if queryValueDropsFields(child, childType) {
				return true
			}
		}
	case tftypes.KindList, tftypes.KindSet, tftypes.KindTuple:
		if !valueType.IsListType() && !valueType.IsSetType() && !valueType.IsTupleType() {
			return false
		}
		for i, child := range value.AsValueSlice() {
			childType := typ.Element
			if typ.Kind == tftypes.KindTuple {
				if i >= len(typ.Tuple) {
					return false // Terraform rejects a tuple with the wrong length.
				}
				childType = typ.Tuple[i]
			}
			if queryValueDropsFields(child, childType) {
				return true
			}
		}
	}
	return false
}

// Terraform object type constraints cannot name every HCL map key. Prefer the
// value's precise type, or a provider map type when conversion preserves it.
func queryValueType(value cty.Value, schema cty.Type) (cty.Type, bool) {
	if validQueryType(value.Type()) {
		return value.Type(), true
	}
	if schema != cty.NilType && schema.IsMapType() && value.Type().IsObjectType() && validQueryType(schema) {
		for _, child := range value.AsValueMap() {
			if !child.Type().Equals(schema.ElementType()) {
				return cty.NilType, false
			}
		}
		converted, err := convert.Convert(value, schema)
		if err == nil {
			roundTrip, err := convert.Convert(converted, value.Type())
			if err == nil && roundTrip.RawEquals(value) {
				return schema, true
			}
		}
	}
	return cty.NilType, false
}

func validQueryType(ty cty.Type) bool {
	if ty == cty.NilType {
		return false
	}
	expr, diags := hclsyntax.ParseExpression([]byte(typeexpr.TypeString(ty)), "type", hcl.InitialPos)
	if diags.HasErrors() {
		return false
	}
	_, diags = typeexpr.TypeConstraint(expr)
	return !diags.HasErrors()
}
