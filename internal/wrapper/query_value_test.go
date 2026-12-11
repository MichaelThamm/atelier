package wrapper

import (
	"testing"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
)

func TestExplicitValueIsEffective(t *testing.T) {
	for _, tc := range []struct {
		name, typ, value string
		want             bool
	}{
		{"omitted default", `object({region=string,password=optional(string,"secret")})`, `{region="west"}`, false},
		{"null default", `object({region=string,password=optional(string,"secret")})`, `{region="west",password=null}`, false},
		{"explicit sibling", `object({region=string,password=optional(string,"secret")})`, `{region="west",password="explicit"}`, true},
		{"omitted optional null", `object({region=string,password=optional(string)})`, `{region="west"}`, false},
		{"extra field dropped", `object({region=string})`, `{region="west",extra="x"}`, false},
		{"primitive coercion", `object({region=string})`, `{region=1}`, false},
		{"map representation", `map(string)`, `{region="west"}`, true},
		{"set order is irrelevant", `object({region=string,zones=set(string)})`, `{region="old",zones=["z","a"]}`, true},
		{"set already sorted", `object({region=string,zones=set(string)})`, `{region="old",zones=["a","z"]}`, true},
		{"set duplicates collapse", `object({region=string,zones=set(string)})`, `{region="old",zones=["a","a"]}`, false},
		{"nested set order", `map(set(number))`, `{zones=[2,1]}`, true},
		{"set of objects order", `set(object({x=number}))`, `[{x=2},{x=1}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typ, err := tftypes.ParseTypeExpr(tc.typ)
			if err != nil {
				t.Fatal(err)
			}
			value, err := tftypes.ParseValueExpr(tc.value)
			if err != nil {
				t.Fatal(err)
			}
			if got := ExplicitValueIsEffective(&tfvars.Variable{Type: typ}, value); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
