package wrapper

import (
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tfvars"
)

// ExplicitValueIsEffective reports whether Terraform's type conversion and
// optional defaults leave the supplied value unchanged, including its fields.
func ExplicitValueIsEffective(v *tfvars.Variable, value cty.Value) bool {
	if v == nil || value == cty.NilVal || !value.IsWhollyKnown() || value.ContainsMarked() {
		return false
	}
	converted, err := convertPathValue(v.Type, value)
	return err == nil && sameValueContent(value, converted)
}

func sameValueContent(a, b cty.Value) bool {
	if !a.IsKnown() || !b.IsKnown() || a.IsNull() || b.IsNull() {
		return a.RawEquals(b)
	}
	at, bt := a.Type(), b.Type()
	if (at.IsObjectType() || at.IsMapType()) && (bt.IsObjectType() || bt.IsMapType()) {
		am, bm := a.AsValueMap(), b.AsValueMap()
		if len(am) != len(bm) {
			return false
		}
		for key, av := range am {
			bv, ok := bm[key]
			if !ok || !sameValueContent(av, bv) {
				return false
			}
		}
		return true
	}
	sequence := func(t cty.Type) bool { return t.IsTupleType() || t.IsListType() || t.IsSetType() }
	if sequence(at) && sequence(bt) {
		av, bv := a.AsValueSlice(), b.AsValueSlice()
		if len(av) != len(bv) {
			return false
		}
		if at.IsSetType() || bt.IsSetType() {
			return sameSetContent(av, bv)
		}
		for i := range av {
			if !sameValueContent(av[i], bv[i]) {
				return false
			}
		}
		return true
	}
	return a.RawEquals(b)
}

// sameSetContent compares set elements without depending on iteration order:
// converting a tuple to a set sorts it, so a positional comparison would reject
// a value the user wrote in another order. Collapsed duplicates still count as
// a change through the caller's length check.
func sameSetContent(a, b []cty.Value) bool {
	matched := make([]bool, len(b))
	for _, av := range a {
		found := false
		for i, bv := range b {
			if !matched[i] && sameValueContent(av, bv) {
				matched[i] = true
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
