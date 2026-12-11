package importer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestExplicitDottedQueryRootConversion(t *testing.T) {
	for _, tc := range []struct {
		name, rootType, value string
		wantError             bool
	}{
		{"extra object field", `object({region=string})`, `{region="west",password="explicit-secret"}`, true},
		{"nested extra field", `object({nested=object({region=string})})`, `{nested={region="west",password="explicit-secret"}}`, true},
		{"map of objects", `map(object({region=string}))`, `{one={region="west",password="explicit-secret"}}`, true},
		{"list of objects", `list(object({region=string}))`, `[{region="west",password="explicit-secret"}]`, true},
		{"tuple of objects", `tuple([object({region=string})])`, `[{region="west",password="explicit-secret"}]`, true},
		{"map preserves keys", `map(string)`, `{region="west",password="explicit-secret"}`, false},
		{"optional default", `object({region=string, enabled=optional(bool,true)})`, `{region="west"}`, false},
		{"scalar conversion", `object({count=number})`, `{count="42"}`, false},
		{"literal string", `string`, `{region="west",password="explicit-secret"}`, false},
		{"dynamic", `any`, `{region="west",password="explicit-secret"}`, false},
		{"invalid expression left to terraform", `object({region=string})`, `{`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("variable \"settings\" { type = "+tc.rootType+" }\n"), 0600); err != nil {
				t.Fatal(err)
			}
			explicit := map[string]string{"settings": tc.value}
			query := mergeMaps(nil, explicit)
			types, _, err := prepareDottedQueryVars([]ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings", Type: cty.DynamicPseudoType}}}}, Options{Dir: dir, VarOverrides: map[string]string{"settings.region": "updated"}, ExplicitQueryConfig: explicit}, query)
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected error: %v", err)
			}
			if err != nil && (strings.Contains(err.Error(), "explicit-secret") || strings.Contains(err.Error(), "--query-var settings=VALUE")) {
				t.Fatalf("unsafe or circular advice: %v", err)
			}
			if query["settings"] != tc.value || len(types) != 0 {
				t.Fatalf("explicit argument or root declaration changed: %v, %v", query, types)
			}
		})
	}
}

func TestExplicitDottedQueryRootTerraformDefaults(t *testing.T) {
	terraform, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("terraform is not installed")
	}
	dir := t.TempDir()
	root := `variable "settings" { type = object({region=string, enabled=optional(bool,true)}) }` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(root), 0600); err != nil {
		t.Fatal(err)
	}
	explicit := map[string]string{"settings": `{region="west"}`}
	query := mergeMaps(nil, explicit)
	_, _, err = prepareDottedQueryVars([]ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings"}}}}, Options{Dir: dir, VarOverrides: map[string]string{"settings.region": "ignored"}, ExplicitQueryConfig: explicit}, query)
	if err != nil {
		t.Fatal(err)
	}
	if query["settings"] != explicit["settings"] || strings.Contains(query["settings"], "enabled") {
		t.Fatalf("default was forwarded in query arguments: %q", query["settings"])
	}
	cmd := exec.Command(terraform, "console", "-no-color", "-var", "settings="+query["settings"])
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("var.settings\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("terraform console: %v: %s", err, out)
	}
	if !strings.Contains(string(out), `"enabled" = true`) || !strings.Contains(string(out), `"region" = "west"`) {
		t.Fatalf("Terraform did not apply the default: %s", out)
	}
}
