package wrapper

import (
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

// ShouldEmit reports whether the variable should appear in the wrapper's
// module block under the sparse-plus-required rule (ADR-0007).
func ShouldEmit(v *tfvars.Variable, current cty.Value) bool {
	if v == nil {
		return false
	}
	if !v.HasDefault {
		return true
	}
	if current == cty.NilVal {
		return false
	}
	return !equalEffective(v.Type, current, v.Default)
}

// SparseValue returns the value to write. Object fields that Terraform would
// fill with the same optional() default are omitted; required fields remain.
func SparseValue(v *tfvars.Variable, current cty.Value) cty.Value {
	if v == nil {
		return current
	}
	return sparseFor(v.Type, current)
}

func sparseFor(t *tftypes.Type, current cty.Value) cty.Value {
	if t == nil || t.Kind != tftypes.KindObject || current == cty.NilVal || current.IsNull() || !current.IsKnown() || !isObjectish(current) {
		return current
	}
	values := current.AsValueMap()
	out := make(map[string]cty.Value, len(values))
	for name, cur := range values {
		attr := t.Attributes[name]
		if attr == nil {
			// Preserve fields from a prior schema rather than silently dropping them.
			out[name] = cur
			continue
		}
		if attr.Optional && (attr.HasDefault && cur.IsKnown() && cur.IsNull() || equalEffective(attr.Type, cur, optionalDefault(attr))) {
			continue
		}
		out[name] = sparseFor(attr.Type, cur)
	}
	return cty.ObjectVal(out)
}

func optionalDefault(attr *tftypes.ObjectAttr) cty.Value {
	if attr.HasDefault {
		return attr.Default
	}
	return cty.NullVal(cty.DynamicPseudoType)
}

// equalEffective compares object fields after Terraform's optional defaults
// are applied. It leaves missing required fields distinct from present fields.
func equalEffective(t *tftypes.Type, a, b cty.Value) bool {
	if a == cty.NilVal || b == cty.NilVal {
		return a == cty.NilVal && b == cty.NilVal
	}
	if !a.IsWhollyKnown() || !b.IsWhollyKnown() {
		return false
	}
	if a.IsNull() || b.IsNull() {
		if !a.IsNull() || !b.IsNull() {
			return false
		}
		if t == nil || t.Kind == tftypes.KindAny {
			return a.RawEquals(b)
		}
		return true
	}
	if t != nil && (t.Kind == tftypes.KindList || t.Kind == tftypes.KindSet || t.Kind == tftypes.KindTuple) && isSequence(a) && isSequence(b) {
		as, bs := a.AsValueSlice(), b.AsValueSlice()
		if t.Kind == tftypes.KindSet {
			return setContainsAll(t.Element, as, bs) && setContainsAll(t.Element, bs, as)
		}
		if len(as) != len(bs) || (t.Kind == tftypes.KindTuple && len(as) != len(t.Tuple)) {
			return false
		}
		for i, av := range as {
			elem := t.Element
			if t.Kind == tftypes.KindTuple {
				elem = t.Tuple[i]
			}
			if !equalEffective(elem, av, bs[i]) {
				return false
			}
		}
		return true
	}
	if t != nil && (t.Kind == tftypes.KindObject || t.Kind == tftypes.KindMap) && isObjectish(a) && isObjectish(b) {
		am, bm := a.AsValueMap(), b.AsValueMap()
		if t.Kind == tftypes.KindMap {
			if len(am) != len(bm) {
				return false
			}
			for key, av := range am {
				bv, ok := bm[key]
				if !ok || !equalEffective(t.Element, av, bv) {
					return false
				}
			}
			return true
		}
		for key, attr := range t.Attributes {
			av, aok := am[key]
			bv, bok := bm[key]
			if attr.Optional {
				if !aok || (av.IsKnown() && av.IsNull() && attr.HasDefault) {
					av = optionalDefault(attr)
				}
				if !bok || (bv.IsKnown() && bv.IsNull() && attr.HasDefault) {
					bv = optionalDefault(attr)
				}
			} else if !aok || !bok {
				if aok != bok {
					return false
				}
				continue
			}
			if !equalEffective(attr.Type, av, bv) {
				return false
			}
		}
		for key, av := range am {
			if _, declared := t.Attributes[key]; declared {
				continue
			}
			bv, ok := bm[key]
			if !ok || !av.RawEquals(bv) {
				return false
			}
		}
		for key := range bm {
			if _, declared := t.Attributes[key]; !declared {
				if _, ok := am[key]; !ok {
					return false
				}
			}
		}
		return true
	}
	if t != nil && t.IsPrimitive() {
		var err error
		a, err = convert.Convert(a, tftypes.CtyType(t))
		if err != nil {
			return false
		}
		b, err = convert.Convert(b, tftypes.CtyType(t))
		if err != nil {
			return false
		}
	}
	return a.RawEquals(b)
}

func isSequence(v cty.Value) bool {
	t := v.Type()
	return t.IsListType() || t.IsSetType() || t.IsTupleType()
}

// Set conversion removes duplicates, including elements made equal by defaults.
func setContainsAll(elem *tftypes.Type, a, b []cty.Value) bool {
	for _, av := range a {
		found := false
		for _, bv := range b {
			if equalEffective(elem, av, bv) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
