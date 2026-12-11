package importer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

func TestDottedQuerySelectionAndSafety(t *testing.T) {
	state := &wrapper.State{Vars: []tfvars.Variable{{Name: "settings", Type: &tftypes.Type{Kind: tftypes.KindMap, Element: &tftypes.Type{Kind: tftypes.KindString}}}}, Values: map[string]cty.Value{"settings": cty.ObjectVal(map[string]cty.Value{"region": cty.StringVal("new"), "password": cty.StringVal("inherited-secret")})}}
	for _, tc := range []struct {
		name      string
		selected  []ListResource
		overrides map[string]string
		query     map[string]string
		wantError bool
	}{
		{"unrelated", []ListResource{{ConfigAttrs: []ConfigAttr{{Name: "other"}}}}, map[string]string{"settings": `{region="old"}`, "settings.region": "new"}, nil, false},
		{"selected", []ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings"}}}}, map[string]string{"settings": `{region="old"}`, "settings.region": "new"}, nil, true},
		{"dotted only", []ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings"}}}}, map[string]string{"settings.region": "new"}, nil, true},
		{"silent schema", []ListResource{{}}, map[string]string{"settings.region": "new"}, nil, true},
		{"explicit query wins", []ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings"}}}}, map[string]string{"settings.region": "new"}, map[string]string{"settings": `{region="query"}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := mergeMaps(map[string]string{"settings": `{region="old"}`}, tc.query)
			_, _, err := prepareDottedQueryVars(tc.selected, Options{WrapperState: state, VarOverrides: tc.overrides, ExplicitQueryConfig: tc.query}, q)
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected error: %v", err)
			}
			if err != nil && (!strings.Contains(err.Error(), "--query-var settings=VALUE") || strings.Contains(err.Error(), "inherited-secret")) {
				t.Fatalf("unsafe error: %v", err)
			}
			if strings.Contains(q["settings"], "inherited-secret") {
				t.Fatal("inherited secret reached query arguments")
			}
			if tc.query != nil && q["settings"] != tc.query["settings"] {
				t.Fatal("explicit query var lost")
			}
		})
	}
}

func TestDottedQuerySetOrderDoesNotForceQueryVar(t *testing.T) {
	typ, err := tftypes.ParseTypeExpr(`object({region=string, zones=set(string)})`)
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string]string{"settings": `{region="old", zones=["z","a"]}`, "settings.region": "new"}
	state := &wrapper.State{Vars: []tfvars.Variable{{Name: "settings", Type: typ}}}
	if _, err := wrapper.ApplyVarOverrides(state, flags); err != nil {
		t.Fatal(err)
	}
	selected := []ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings", Type: cty.Object(map[string]cty.Type{
		"region": cty.String, "zones": cty.Set(cty.String),
	})}}}}
	query := map[string]string{"settings": flags["settings"]}
	if _, _, err := prepareDottedQueryVars(selected, Options{WrapperState: state, VarOverrides: flags}, query); err != nil {
		t.Fatalf("an explicit set written out of order must not require --query-var: %v", err)
	}
	for _, want := range []string{`"new"`, `"a"`, `"z"`} {
		if !strings.Contains(query["settings"], want) {
			t.Fatalf("query value %s is missing %s", query["settings"], want)
		}
	}
}

func TestQueryValueTypeRejectsCoercion(t *testing.T) {
	value := cty.ObjectVal(map[string]cty.Value{"for": cty.StringVal("x"), "zcount": cty.NumberIntVal(1)})
	if _, ok := queryValueType(value, cty.Map(cty.String)); ok {
		t.Fatal("must not coerce a number to a string to represent the query type")
	}
}

func TestDottedQueryExistingRootVariable(t *testing.T) {
	for _, tc := range []struct {
		name, rootType string
		wantError      bool
	}{
		{"map", "map(string)", false},
		{"object preserves fields", "object({region=string, password=string})", false},
		{"object drops field", "object({region=string})", true},
		{"object adds default", "object({region=string, password=string, enabled=optional(bool, true)})", true},
		{"object coerces field", "object({region=string, password=number})", true},
		{"map coerces field", "map(number)", true},
		{"string", "string", true},
		{"untyped", "any", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("variable \"settings\" { type = "+tc.rootType+" }\n"), 0600); err != nil {
				t.Fatal(err)
			}
			v := tfvars.Variable{Name: "settings", Type: &tftypes.Type{Kind: tftypes.KindMap, Element: &tftypes.Type{Kind: tftypes.KindString}}}
			flags := map[string]string{"settings": `{region="old",password="42"}`, "settings.region": "new"}
			state := &wrapper.State{Vars: []tfvars.Variable{v}}
			if _, err := wrapper.ApplyVarOverrides(state, flags); err != nil {
				t.Fatal(err)
			}
			query := map[string]string{"settings": flags["settings"]}
			types, _, err := prepareDottedQueryVars([]ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings", Type: cty.Map(cty.String)}}}}, Options{Dir: dir, WrapperState: state, VarOverrides: flags}, query)
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected error: %v", err)
			}
			if err != nil && !strings.Contains(err.Error(), "--query-var settings=VALUE") {
				t.Fatalf("missing guidance: %v", err)
			}
			if err == nil && len(types) != 0 {
				t.Fatalf("root declaration should supply type, got %v", types)
			}
		})
	}
}

func TestDottedQueryRootTypeTerraformConversion(t *testing.T) {
	terraform, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("terraform is not installed")
	}
	for _, tc := range []struct {
		name, rootType          string
		wantPassword, wantError bool
	}{
		{"object discards sibling", `object({region=string})`, false, true},
		{"map preserves sibling", `map(string)`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("variable \"settings\" { type = "+tc.rootType+" }\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(terraform, "init", "-backend=false", "-input=false")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("init: %v: %s", err, out)
			}
			cmd = exec.Command(terraform, "console", "-no-color", "-var", `settings={region="new",password="explicit"}`)
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader("keys(var.settings)\n")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("console: %v: %s", err, out)
			}
			if strings.Contains(string(out), `"password"`) != tc.wantPassword {
				t.Fatalf("unexpected Terraform conversion: %s", out)
			}
			v := tfvars.Variable{Name: "settings", Type: &tftypes.Type{Kind: tftypes.KindMap, Element: &tftypes.Type{Kind: tftypes.KindString}}}
			flags := map[string]string{"settings": `{region="old",password="explicit"}`, "settings.region": "new"}
			state := &wrapper.State{Vars: []tfvars.Variable{v}}
			if _, err := wrapper.ApplyVarOverrides(state, flags); err != nil {
				t.Fatal(err)
			}
			query := map[string]string{"settings": flags["settings"]}
			_, _, err = prepareDottedQueryVars([]ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings", Type: cty.Map(cty.String)}}}}, Options{Dir: dir, WrapperState: state, VarOverrides: flags}, query)
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected safety result: %v", err)
			}
			if err != nil && !strings.Contains(err.Error(), "--query-var settings=VALUE") {
				t.Fatalf("missing guidance: %v", err)
			}
		})
	}
}

// Terraform itself must parse the generated declaration and -var as an object,
// not as an HCL-looking string. No provider or network is needed.
func TestDottedQueryValueTerraformParsing(t *testing.T) {
	terraform, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("terraform is not installed")
	}
	v := tfvars.Variable{Name: "settings", Type: &tftypes.Type{Kind: tftypes.KindMap, Element: &tftypes.Type{Kind: tftypes.KindString}}}
	flags := map[string]string{"settings": `{"for"="old", password="explicit"}`, "settings.for": "new"}
	state := &wrapper.State{Vars: []tfvars.Variable{v}}
	if _, err := wrapper.ApplyVarOverrides(state, flags); err != nil {
		t.Fatal(err)
	}
	selected := []ListResource{{Type: "example_item", ProviderLocal: "example", ConfigAttrs: []ConfigAttr{{Name: "settings", Type: cty.Map(cty.String)}}}}
	query := map[string]string{"settings": flags["settings"]}
	types, _, err := prepareDottedQueryVars(selected, Options{WrapperState: state, VarOverrides: flags}, query)
	if err != nil {
		t.Fatal(err)
	}
	assertTerraformQueryVariable(t, terraform, selected, query, types, `"new"`, `"explicit"`)

	explicit := map[string]string{"settings": `{"for"="query", password="chosen"}`}
	query = mergeMaps(nil, explicit)
	types, _, err = prepareDottedQueryVars(selected, Options{WrapperState: state, VarOverrides: flags, ExplicitQueryConfig: explicit}, query)
	if err != nil {
		t.Fatal(err)
	}
	assertTerraformQueryVariable(t, terraform, selected, query, types, `"query"`, `"chosen"`)

	objType, err := tftypes.ParseTypeExpr(`object({ region = string, nested = object({ enabled = bool }) })`)
	if err != nil {
		t.Fatal(err)
	}
	flags = map[string]string{"settings": `{region="old", nested={enabled=false}}`, "settings.nested.enabled": "true"}
	state = &wrapper.State{Vars: []tfvars.Variable{{Name: "settings", Type: objType}}}
	if _, err := wrapper.ApplyVarOverrides(state, flags); err != nil {
		t.Fatal(err)
	}
	selected = []ListResource{{Type: "example_item", ProviderLocal: "example", ConfigAttrs: []ConfigAttr{{Name: "settings", Type: cty.Object(map[string]cty.Type{"region": cty.String, "nested": cty.Object(map[string]cty.Type{"enabled": cty.Bool})})}}}}
	query = map[string]string{"settings": flags["settings"]}
	types, _, err = prepareDottedQueryVars(selected, Options{WrapperState: state, VarOverrides: flags}, query)
	if err != nil {
		t.Fatal(err)
	}
	assertTerraformQueryVariable(t, terraform, selected, query, types, `"old"`, `true`)
}

func assertTerraformQueryVariable(t *testing.T, terraform string, selected []ListResource, query map[string]string, types map[string]cty.Type, want ...string) {
	t.Helper()
	data := renderQueryFile(selected, query, types, nil)
	file, diags := hclwrite.ParseConfig(data, "query", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatalf("invalid generated query: %s\n%s", diags.Error(), data)
	}
	for _, block := range file.Body().Blocks() {
		if block.Type() == "list" {
			file.Body().RemoveBlock(block)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), file.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(terraform, "init", "-backend=false", "-input=false")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("terraform init: %v\n%s\n%s", err, out, file.Bytes())
	}
	cmd = exec.Command(terraform, "console", "-no-color", "-var", "settings="+query["settings"])
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("var.settings\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("terraform console: %v\n%s\n%s", err, out, file.Bytes())
	}
	for _, s := range want {
		if !strings.Contains(string(out), s) {
			t.Fatalf("wrong Terraform value: %s", out)
		}
	}
}
