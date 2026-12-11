package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

func fakeImportQuery(t *testing.T) string {
	t.Helper()
	argsFile := filepath.Join(t.TempDir(), "query-args")
	bin := t.TempDir()
	script := `#!/bin/sh
case "$1" in
  version) printf '%s\n' '{"terraform_version":"1.15.0","platform":"linux_amd64","provider_selections":{},"terraform_outdated":false}' ;;
  providers) printf '%s\n' '{"format_version":"1.0","provider_schemas":{"registry.terraform.io/example/provider":{"list_resource_schemas":{"example_item":{"block":{"attributes":{"settings":{"type":["map","string"],"optional":true},"password":{"type":"string","optional":true}}}},"example_other":{"block":{"attributes":{"other":{"type":"string","optional":true}}}}}}}}' ;;
  init) if [ -n "$INIT_EDIT" ]; then printf '\n# external edit\n' >> main.tf; fi ;;
  query) printf '%s\0' "$@" > "$QUERY_ARGS"; if [ -n "$QUERY_MAIN" ]; then /bin/cat main.tf > "$QUERY_MAIN"; fi; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("QUERY_ARGS", argsFile)
	return argsFile
}

func TestImportQueryUsesUpdatedParent(t *testing.T) {
	for _, tc := range []struct {
		name       string
		queryVar   string
		wantRegion string
	}{
		{name: "parent and child", wantRegion: "new"},
		{name: "query var wins", queryVar: `{region="query"}`, wantRegion: "query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := localWrapper(t, `variable "settings" {
  type = object({ region = string, nested = optional(object({ password = string, zone = string }), { password = "secret-default", zone = "old" }) })
}`)
			argsFile := fakeImportQuery(t)
			args := []string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={region="old",nested={password="explicit",zone="old"}}`, "--var", "settings.region=new", "--var", "settings.nested.zone=new-zone"}
			if tc.queryVar != "" {
				args = append(args, "--query-var", "settings="+tc.queryVar)
			}
			err := runImport(args)
			if err == nil {
				t.Fatal("expected fake query to fail")
			}
			if strings.Contains(err.Error(), "secret-default") {
				t.Fatal("query failure exposed an inherited default")
			}
			if tc.queryVar == "" && !strings.Contains(err.Error(), "<redacted>") {
				t.Fatalf("query failure did not redact the reconstructed value: %v", err)
			}
			if tc.queryVar != "" && !strings.Contains(err.Error(), tc.queryVar) {
				t.Fatal("explicit query variable was unexpectedly redacted")
			}
			data, readErr := os.ReadFile(argsFile)
			if readErr != nil {
				t.Fatalf("query not reached: %v; import error: %v", readErr, err)
			}
			var input string
			for _, arg := range strings.Split(string(data), "\x00") {
				if strings.Contains(arg, "settings.region=") || strings.Contains(arg, "settings.nested.zone=") {
					t.Fatal("dotted flag reached terraform query")
				}
				if strings.HasPrefix(arg, "settings=") {
					input = strings.TrimPrefix(arg, "settings=")
				}
			}
			expr, diags := hclsyntax.ParseExpression([]byte(input), "query", hcl.InitialPos)
			if diags.HasErrors() {
				t.Fatalf("query parent is not HCL: %s", diags.Error())
			}
			val, diags := expr.Value(nil)
			if diags.HasErrors() || val.GetAttr("region").AsString() != tc.wantRegion {
				t.Fatalf("query region does not match %q", tc.wantRegion)
			}
			if tc.queryVar == "" {
				nested := val.GetAttr("nested")
				if nested.GetAttr("zone").AsString() != "new-zone" || nested.GetAttr("password").AsString() != "explicit" {
					t.Fatal("query nested update or inherited sibling missing")
				}
			}
			main, readErr := os.ReadFile(filepath.Join(dir, "main.tf"))
			if readErr != nil || !strings.Contains(string(main), `"new"`) || !strings.Contains(string(main), `"new-zone"`) {
				t.Fatal("wrapper did not receive both updates")
			}
		})
	}
}

func TestImportQueryRejectsInheritedParentValues(t *testing.T) {
	dir := localWrapper(t, `variable "settings" {
  type = object({ region = string, nested = optional(object({ password = string, zone = string }), { password = "secret-default", zone = "old" }) })
}`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={region="old"}`, "--var", "settings.nested.zone=new"})
	if err == nil || !strings.Contains(err.Error(), "--query-var settings=VALUE") {
		t.Fatalf("expected explicit query variable guidance, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-default") {
		t.Fatal("error exposed inherited secret")
	}
	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		t.Fatalf("terraform query must not run, stat error: %v", err)
	}
}

func TestImportQueryRejectsInvalidParentFallback(t *testing.T) {
	dir := localWrapper(t, `variable "settings" {
  type = map(string)
  default = { password = "secret-default" }
}`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", "settings=not-an-object", "--var", "settings.region=new"})
	if err == nil || !strings.Contains(err.Error(), "--query-var settings=VALUE") || strings.Contains(err.Error(), "secret-default") {
		t.Fatalf("expected safe failure, got %v", err)
	}
	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		t.Fatalf("terraform query must not run, stat error: %v", err)
	}
}

func TestImportQueryAllowsExplicitQueryVarWithInheritedParent(t *testing.T) {
	dir := localWrapper(t, `variable "settings" {
  type = object({ region = string, nested = optional(object({ password = string, zone = string }), { password = "secret-default", zone = "old" }) })
}`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={region="old"}`, "--var", "settings.nested.zone=new", "--query-var", `settings={region="query"}`})
	if err == nil || strings.Contains(err.Error(), "secret-default") {
		t.Fatalf("unexpected query error: %v", err)
	}
	data, readErr := os.ReadFile(argsFile)
	if readErr != nil || !strings.Contains(string(data), `settings={region="query"}`) || strings.Contains(string(data), "secret-default") {
		t.Fatal("query did not receive only the explicit query variable")
	}
}

func TestImportQueryQuotesForKey(t *testing.T) {
	dir := localWrapper(t, `variable "settings" { type = map(string) }`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={"for"="old"}`, "--var", "settings.for=new"})
	if err == nil {
		t.Fatal("expected fake query to fail")
	}
	data, readErr := os.ReadFile(argsFile)
	if readErr != nil {
		t.Fatalf("query not reached: %v; import error: %v", readErr, err)
	}
	for _, arg := range strings.Split(string(data), "\x00") {
		if !strings.HasPrefix(arg, "settings=") {
			continue
		}
		expr, diags := hclsyntax.ParseExpression([]byte(strings.TrimPrefix(arg, "settings=")), "query", hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatalf("query value is invalid HCL: %s", diags.Error())
		}
		value, diags := expr.Value(nil)
		if diags.HasErrors() || value.GetAttr("for").AsString() != "new" {
			t.Fatal("query value did not preserve updated for key")
		}
		return
	}
	t.Fatal("query did not receive settings")
}

func TestImportQueryWithoutWrapperKeepsExistingVarSemantics(t *testing.T) {
	for _, tc := range []struct {
		name     string
		queryVar string
		want     string
	}{
		{name: "var", want: `settings={region="old"}`},
		{name: "query var wins", queryVar: "query-value", want: "settings=query-value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("# plain root\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			argsFile := fakeImportQuery(t)
			args := []string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={region="old"}`}
			if tc.queryVar != "" {
				args = append(args, "--query-var", "settings="+tc.queryVar)
			}
			err := runImport(args)
			if err == nil {
				t.Fatal("expected fake query to fail")
			}
			data, readErr := os.ReadFile(argsFile)
			if readErr != nil {
				t.Fatalf("query not reached: %v; import error: %v", readErr, err)
			}
			if !strings.Contains(string(data), "\x00"+tc.want+"\x00") {
				t.Fatalf("query arguments did not retain %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatal("plain-root query failure unexpectedly changed its retry command")
			}
		})
	}
}

func TestImportQueryRejectsDottedOnlyInheritedValue(t *testing.T) {
	dir := localWrapper(t, `variable "settings" {
  type = map(string)
  default = { region = "old", password = "secret" }
}`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", "settings.region=new"})
	if err == nil || !strings.Contains(err.Error(), "--query-var settings=VALUE") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected safe failure: %v", err)
	}
	if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
		t.Fatalf("query must not run: %v", statErr)
	}
}
