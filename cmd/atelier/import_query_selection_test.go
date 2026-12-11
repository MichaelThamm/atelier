package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportDottedQueryOnlyChecksSelectedResources(t *testing.T) {
	dir := localWrapper(t, `variable "settings" {
  type = object({ region = string, nested = optional(object({ password = string, zone = string }), { password = "inherited-secret", zone = "old" }) })
}`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--type", "example_other", "--var", `settings={region="old"}`, "--var", "settings.nested.zone=new"})
	if err == nil || strings.Contains(err.Error(), "--query-var settings=VALUE") || strings.Contains(err.Error(), "inherited-secret") {
		t.Fatalf("unrelated list resource should reach query: %v", err)
	}
	args, readErr := os.ReadFile(argsFile)
	if readErr != nil {
		t.Fatalf("query not reached: %v", readErr)
	}
	if strings.Contains(string(args), "inherited-secret") || strings.Contains(string(args), "settings.nested.zone=") {
		t.Fatal("query received an inherited value or a dotted argument")
	}
	main, readErr := os.ReadFile(filepath.Join(dir, "main.tf"))
	if readErr != nil || !strings.Contains(string(main), `"new"`) {
		t.Fatal("wrapper did not receive update")
	}
}

func TestImportDottedQueryRejectsOmittedOptionalDefault(t *testing.T) {
	dir := localWrapper(t, `variable "settings" {
  type = object({ region = string, password = optional(string, "secret-default") })
}`)
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={region="old"}`, "--var", "settings.region=new"})
	if err == nil || !strings.Contains(err.Error(), "--query-var settings=VALUE") || strings.Contains(err.Error(), "secret-default") {
		t.Fatalf("expected safe failure for an omitted default: %v", err)
	}
	if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
		t.Fatalf("query must not run: %v", statErr)
	}
}

func TestImportDottedQueryDoesNotExposeAdoptedWrapperValue(t *testing.T) {
	dir := localWrapper(t, `variable "settings" { type = map(string) }`)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("module \"mod\" {\n  source = \"./mod\"\n  settings = {password = \"wrapper-secret\", region = \"old\"}\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", "settings.region=new"})
	if err == nil || !strings.Contains(err.Error(), "--query-var settings=VALUE") || strings.Contains(err.Error(), "wrapper-secret") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
		t.Fatalf("query must not run: %v", statErr)
	}
}
