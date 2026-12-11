package wrapper

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

// ApplyVarOverrides applies whole-variable replacements and dotted object/map
// updates. Keys are applied in lexical order, so a parent is applied before its
// children; repeated identical keys have already collapsed in config.
// Whole-variable failures are warnings; dotted-path failures are errors. A failed
// override does not change its variable, but successful overrides remain applied.
// The caller must not write or deploy the state when an error is returned.
func ApplyVarOverrides(state *State, config map[string]string) ([]string, error) {
	warnings, pathErrors := applyVarOverrides(state, config)
	if len(pathErrors) > 0 {
		return warnings, fmt.Errorf("invalid --var path:\n  %s", strings.Join(pathErrors, "\n  "))
	}
	return warnings, nil
}

// ExplicitVarOverrideValue reconstructs a variable from its explicit flags alone,
// without consulting wrapper values or declared defaults. It reports false if
// any flag cannot be applied.
func ExplicitVarOverrideValue(v *tfvars.Variable, config map[string]string) (cty.Value, bool) {
	if v == nil {
		return cty.NilVal, false
	}
	if _, ok := config[v.Name]; !ok {
		return cty.NilVal, false
	}
	decl := *v
	decl.HasDefault = false
	decl.Type = typeWithoutDefaults(v.Type)
	state := &State{Vars: []tfvars.Variable{decl}}
	flags := map[string]string{}
	for key, value := range config {
		if key == v.Name || strings.HasPrefix(key, v.Name+".") {
			flags[key] = value
		}
	}
	warnings, err := ApplyVarOverrides(state, flags)
	value, ok := state.Values[v.Name]
	return value, ok && len(warnings) == 0 && err == nil
}

func typeWithoutDefaults(t *tftypes.Type) *tftypes.Type {
	if t == nil {
		return nil
	}
	clone := *t
	clone.Element = typeWithoutDefaults(t.Element)
	if t.Attributes != nil {
		clone.Attributes = make(map[string]*tftypes.ObjectAttr, len(t.Attributes))
		for name, attr := range t.Attributes {
			copy := *attr
			copy.HasDefault = false
			copy.Type = typeWithoutDefaults(attr.Type)
			clone.Attributes[name] = &copy
		}
	}
	if t.Tuple != nil {
		clone.Tuple = make([]*tftypes.Type, len(t.Tuple))
		for i, element := range t.Tuple {
			clone.Tuple[i] = typeWithoutDefaults(element)
		}
	}
	return &clone
}

func applyVarOverrides(state *State, config map[string]string) ([]string, []string) {
	var warnings, pathErrors []string
	for _, name := range slices.Sorted(maps.Keys(config)) {
		strVal := config[name]
		parts := strings.Split(name, ".")
		v := state.FindVar(parts[0])
		if len(parts) > 1 {
			if err := applyVarPath(state, v, parts, strVal); err != nil {
				pathErrors = append(pathErrors, fmt.Sprintf("--var %s: %s", name, err))
			}
			continue
		}
		if v == nil {
			warnings = append(warnings, fmt.Sprintf("--var %s: unknown variable ignored", name))
			continue
		}
		val := ConvertStringToCty(strVal, v)
		if val == cty.NilVal || !validWholeValue(val, v.Type) {
			warnings = append(warnings, fmt.Sprintf("--var %s: value does not fit type %s, ignored", name, declaredType(v)))
			continue
		}
		state.EnsureValues()
		state.Values[name] = val
	}
	return warnings, pathErrors
}

func applyVarPath(state *State, v *tfvars.Variable, parts []string, input string) error {
	if v == nil {
		return fmt.Errorf("unknown variable")
	}
	if _, concrete := state.Values[v.Name]; !concrete {
		for _, raw := range state.UnknownAttrs {
			if raw.Name == v.Name {
				return fmt.Errorf("cannot update a preserved expression; replace the whole variable instead")
			}
		}
	}
	current, _ := state.VariableValue(v.Name)
	if current != cty.NilVal && current.IsKnown() && current.IsNull() && !v.Nullable && v.HasDefault {
		current = v.Default
	}
	if current != cty.NilVal && !finitePathValue(current) {
		return fmt.Errorf("cannot update a value containing a non-finite number")
	}
	updated, err := updateVarPath(v.Type, current, parts[1:], input)
	if err != nil {
		return err
	}
	if hasDynamicPathType(v.Type) {
		if err := checkDynamicPathUpdate(v.Type, current, updated, parts[1:]); err != nil {
			return err
		}
	}
	state.EnsureValues()
	state.Values[v.Name] = updated
	return nil
}

func updateVarPath(typ *tftypes.Type, current cty.Value, parts []string, input string) (cty.Value, error) {
	if typ == nil || (typ.Kind != tftypes.KindObject && typ.Kind != tftypes.KindMap) {
		return cty.NilVal, fmt.Errorf("cannot traverse a non-object/map or unknown type")
	}
	key := parts[0]
	if key == "" {
		return cty.NilVal, fmt.Errorf("empty path segment")
	}
	var childType *tftypes.Type
	var attr *tftypes.ObjectAttr
	if typ.Kind == tftypes.KindObject {
		attr = typ.Attributes[key]
		if attr == nil {
			return cty.NilVal, fmt.Errorf("unknown object attribute %q", key)
		}
		childType = attr.Type
	} else {
		childType = typ.Element
	}
	values := map[string]cty.Value{}
	if current != cty.NilVal && !current.IsNull() {
		if !current.IsKnown() || !isObjectish(current) {
			return cty.NilVal, fmt.Errorf("cannot traverse an unknown or non-object/map value")
		}
		values = current.AsValueMap()
		if values == nil {
			values = map[string]cty.Value{}
		}
	}
	if len(parts) == 1 {
		val := ConvertStringToCty(input, &tfvars.Variable{Type: childType})
		if childType == nil || childType.Kind == tftypes.KindAny {
			val = dynamicPathValue(input)
		}
		if val == cty.NilVal || !finitePathValue(val) || !validPathLeaf(val, childType) {
			return cty.NilVal, fmt.Errorf("value does not fit type %s", declaredType(&tfvars.Variable{Type: childType}))
		}
		values[key] = val
	} else {
		child, present := values[key]
		if !present {
			child = cty.NilVal
		}
		if attr != nil && attr.HasDefault && (!present || (child.IsKnown() && child.IsNull())) {
			child = attr.Default
		}
		updated, err := updateVarPath(childType, child, parts[1:], input)
		if err != nil {
			return cty.NilVal, err
		}
		values[key] = updated
	}
	// Object values can retain differently shaped map(object) elements.
	return cty.ObjectVal(values), nil
}

func hasDynamicPathType(typ *tftypes.Type) bool {
	if typ == nil || typ.Kind == tftypes.KindAny {
		return true
	}
	switch typ.Kind {
	case tftypes.KindMap, tftypes.KindList, tftypes.KindSet:
		return hasDynamicPathType(typ.Element)
	case tftypes.KindObject:
		for _, attr := range typ.Attributes {
			if hasDynamicPathType(attr.Type) {
				return true
			}
		}
	case tftypes.KindTuple:
		for _, elem := range typ.Tuple {
			if hasDynamicPathType(elem) {
				return true
			}
		}
	}
	return false
}

// Convert the whole variable before comparing siblings: enclosing collections
// can determine the effective type of a nested collection's elements.
func checkDynamicPathUpdate(typ *tftypes.Type, before, after cty.Value, parts []string) error {
	convertedAfter, err := convertPathValue(typ, after)
	if err != nil {
		return fmt.Errorf("value contains incompatible collection elements")
	}
	if before == cty.NilVal || before.IsNull() {
		return nil
	}
	convertedBefore, err := convertPathValue(typ, before)
	if err != nil {
		return fmt.Errorf("cannot preserve siblings in a value with incompatible collection elements")
	}
	return checkEffectiveSiblings(convertedBefore, convertedAfter, parts)
}

func checkEffectiveSiblings(before, after cty.Value, parts []string) error {
	if len(parts) == 0 || before.IsNull() {
		return nil
	}
	if !isObjectish(before) || !isObjectish(after) {
		return fmt.Errorf("cannot preserve unknown or non-object/map siblings")
	}
	oldValues, newValues := before.AsValueMap(), after.AsValueMap()
	key := parts[0]
	for name, old := range oldValues {
		if name == key {
			continue
		}
		newValue, ok := newValues[name]
		if !ok || !old.IsWhollyKnown() || !newValue.IsWhollyKnown() || !old.RawEquals(newValue) {
			return fmt.Errorf("update would change an existing sibling through type conversion")
		}
	}
	oldChild, present := oldValues[key]
	if !present || len(parts) == 1 {
		return nil
	}
	newChild, present := newValues[key]
	if !present {
		return fmt.Errorf("cannot preserve siblings in the updated value")
	}
	return checkEffectiveSiblings(oldChild, newChild, parts[1:])
}

// pathConstraint retains optional defaults. Required attributes are marked
// optional for this check because incomplete objects are validated by Terraform.
func pathConstraint(typ *tftypes.Type) (cty.Type, *typeexpr.Defaults) {
	if typ == nil {
		return cty.DynamicPseudoType, nil
	}
	var target cty.Type
	defaults := &typeexpr.Defaults{DefaultValues: map[string]cty.Value{}, Children: map[string]*typeexpr.Defaults{}}
	switch typ.Kind {
	case tftypes.KindList, tftypes.KindSet, tftypes.KindMap:
		elem, child := pathConstraint(typ.Element)
		if child != nil {
			defaults.Children[""] = child
		}
		switch typ.Kind {
		case tftypes.KindList:
			target = cty.List(elem)
		case tftypes.KindSet:
			target = cty.Set(elem)
		case tftypes.KindMap:
			target = cty.Map(elem)
		}
	case tftypes.KindObject:
		attrs := map[string]cty.Type{}
		var optional []string
		for name, attr := range typ.Attributes {
			attrType, child := pathConstraint(attr.Type)
			attrs[name] = attrType
			optional = append(optional, name)
			if attr.HasDefault && attr.Default != cty.NilVal {
				defaults.DefaultValues[name] = attr.Default
			}
			if child != nil {
				defaults.Children[name] = child
			}
		}
		target = cty.ObjectWithOptionalAttrs(attrs, optional)
	case tftypes.KindTuple:
		elems := make([]cty.Type, len(typ.Tuple))
		for i, elem := range typ.Tuple {
			var child *typeexpr.Defaults
			elems[i], child = pathConstraint(elem)
			if child != nil {
				defaults.Children[strconv.Itoa(i)] = child
			}
		}
		target = cty.Tuple(elems)
	default:
		target = tftypes.CtyType(typ)
	}
	if len(defaults.DefaultValues) == 0 && len(defaults.Children) == 0 {
		return target, nil
	}
	defaults.Type = target
	return target, defaults
}

// Validate present fields using Terraform's conversion and defaults, but keep
// the original value so later paths can supply missing required fields.
func validWholeValue(val cty.Value, typ *tftypes.Type) bool {
	if typ == nil || typ.IsPrimitive() || typ.Kind == tftypes.KindAny {
		return true
	}
	converted, err := convertPathValue(typ, val)
	return err == nil && finitePathValue(converted)
}

func convertPathValue(typ *tftypes.Type, val cty.Value) (cty.Value, error) {
	target, defaults := pathConstraint(typ)
	if defaults != nil {
		val = defaults.Apply(val)
	}
	return convert.Convert(val, target)
}

func finitePathValue(val cty.Value) bool {
	if !val.IsKnown() || val.IsNull() {
		return true
	}
	if val.Type() == cty.Number {
		return !val.AsBigFloat().IsInf()
	}
	if val.CanIterateElements() {
		for it := val.ElementIterator(); it.Next(); {
			_, elem := it.Element()
			if !finitePathValue(elem) {
				return false
			}
		}
	}
	return true
}

func dynamicPathValue(input string) cty.Value {
	val, err := tftypes.ParseValueExpr(input)
	if err != nil {
		return cty.StringVal(input)
	}
	return val
}

// validPathLeaf validates structured input without coercing partial objects,
// which would discard optional-field metadata and change sibling shapes. Missing
// object attributes are left to Terraform to validate.
func validPathLeaf(val cty.Value, typ *tftypes.Type) bool {
	if typ == nil || typ.Kind == tftypes.KindAny {
		return true
	}
	if !val.IsKnown() || val.IsNull() {
		return val.IsKnown()
	}
	switch typ.Kind {
	case tftypes.KindObject:
		if !isObjectish(val) {
			return false
		}
		values := val.AsValueMap()
		for k, v := range values {
			attr := typ.Attributes[k]
			if attr == nil || !validPathLeaf(v, attr.Type) {
				return false
			}
		}
		return true
	case tftypes.KindMap:
		if !isObjectish(val) {
			return false
		}
		for _, v := range val.AsValueMap() {
			if !validPathLeaf(v, typ.Element) {
				return false
			}
		}
		if hasDynamicPathType(typ) {
			_, err := convertPathValue(typ, val)
			return err == nil
		}
		return true
	case tftypes.KindList, tftypes.KindSet, tftypes.KindTuple:
		t := val.Type()
		if !t.IsListType() && !t.IsSetType() && !t.IsTupleType() {
			return false
		}
		elems := val.AsValueSlice()
		if typ.Kind == tftypes.KindTuple && len(elems) != len(typ.Tuple) {
			return false
		}
		for i, elem := range elems {
			child := typ.Element
			if typ.Kind == tftypes.KindTuple {
				child = typ.Tuple[i]
			}
			if !validPathLeaf(elem, child) {
				return false
			}
		}
		if typ.Kind != tftypes.KindTuple && hasDynamicPathType(typ) {
			_, err := convertPathValue(typ, val)
			return err == nil
		}
		return true
	default:
		_, err := convert.Convert(val, tftypes.CtyType(typ))
		return err == nil
	}
}

// ApplyVarFiles merges values from one or more Terraform variable files into
// state. Later files win; variables a file does not set are untouched.
// Undeclared names and type-mismatched values are skipped and returned as
// warnings, or become a hard error when strict is set, so a committed example
// cannot rot silently (ADR-0031). It does not persist; the caller calls
// state.Write().
func ApplyVarFiles(state *State, paths []string, strict bool) ([]string, error) {
	state.EnsureValues()
	var warnings []string
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("var-file %s: %w", p, err)
		}
		vals, diags, err := ReadTFVarsFileChecked(p, state.Vars)
		if err != nil {
			return nil, err
		}
		if !diags.Empty() {
			for _, n := range diags.Unknown {
				warnings = append(warnings, fmt.Sprintf("%s: unknown variable %q ignored", p, n))
			}
			for _, m := range diags.Mismatched {
				warnings = append(warnings, fmt.Sprintf("%s: %s ignored", p, m))
			}
			if strict {
				return nil, fmt.Errorf("var-file did not apply cleanly:\n  %s", strings.Join(warnings, "\n  "))
			}
		}
		for name, v := range vals {
			state.Values[name] = v
		}
	}
	return warnings, nil
}

// ConvertStringToCty converts a string to the variable's declared type. A
// value that does not fit yields cty.NilVal.
func ConvertStringToCty(strVal string, v *tfvars.Variable) cty.Value {
	if v == nil || v.Type == nil {
		// No type info; treat as string.
		return cty.StringVal(strVal)
	}

	typ := v.Type
	switch typ.Kind {
	case tftypes.KindString:
		return cty.StringVal(strVal)
	case tftypes.KindBool:
		switch strings.ToLower(strVal) {
		case "true", "1", "yes":
			return cty.True
		case "false", "0", "no":
			return cty.False
		default:
			return cty.NilVal // invalid bool
		}
	case tftypes.KindNumber:
		val, err := cty.ParseNumberVal(strVal)
		if err != nil || val.AsBigFloat().IsInf() {
			return cty.NilVal
		}
		return val
	case tftypes.KindObject, tftypes.KindMap, tftypes.KindList, tftypes.KindSet, tftypes.KindTuple:
		// Parse HCL expressions (objects, maps, lists, sets).
		expr, diags := hclsyntax.ParseExpression([]byte(strVal), "", hcl.Pos{Line: 1, Column: 1})
		if diags.HasErrors() {
			return cty.NilVal
		}
		val, diags := expr.Value(nil)
		if diags.HasErrors() || !finitePathValue(val) {
			return cty.NilVal
		}
		return val
	default:
		// For any other type, return nil and let terraform handle it.
		return cty.NilVal
	}
}

// declaredType renders a variable's declared type for a diagnostic, falling
// back to "any" when the module did not declare one.
func declaredType(v *tfvars.Variable) string {
	if v == nil || v.Type == nil {
		return "any"
	}
	return v.Type.String()
}

// isObjectish reports whether a value is a non-null, known object or map.
func isObjectish(v cty.Value) bool {
	if v == cty.NilVal || v.IsNull() || !v.IsKnown() {
		return false
	}
	t := v.Type()
	return t.IsObjectType() || t.IsMapType()
}
