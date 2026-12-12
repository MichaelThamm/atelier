package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the shared fresh and existing-block apply paths after gallery resolution
// against a local schema, so the test does not need a network or Terraform apply.
func TestGalleryApplyDoesNotSeedValues(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	module := filepath.Join(root, "module")
	if err := os.Mkdir(module, 0o755); err != nil {
		t.Fatal(err)
	}
	const schema = `variable "grafana" {
  type = object({ units = number })
  default = { units = 3 }
}
variable "ingress" {
  type = map(bool)
  default = { grafana = true }
}
`
	if err := os.WriteFile(filepath.Join(module, "variables.tf"), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := moduleOpts{Source: "cos", Dir: filepath.Join(root, "wrapper")}
	if err := resolveModuleSource(&opts); err != nil {
		t.Fatal(err)
	}
	// Keep the gallery-resolved values, but use a local copy of the schema.
	opts.Source, opts.ModulePath, opts.Ref = module, ".", ""
	target, _, err := scaffoldIntoTarget(context.Background(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(target, "main.tf"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read(); strings.Contains(got, "grafana") || strings.Contains(got, "ingress") {
		t.Fatalf("fresh apply seeded gallery values:\n%s", got)
	}

	configured := opts
	configured.Vars = []string{"grafana={units=2}"}
	if _, err := composeModuleBlock(root, target, configured, composeApply, false); err != nil {
		t.Fatal(err)
	}
	if _, err := composeModuleBlock(root, target, opts, composeApply, false); err != nil {
		t.Fatal(err)
	}
	if got := read(); !strings.Contains(got, "units = 2") {
		t.Fatalf("existing value changed:\n%s", got)
	}

	withFile := opts
	withFile.VarFiles = []string{"cos-no-ingress"}
	if _, err := composeModuleBlock(root, target, withFile, composeApply, false); err != nil {
		t.Fatal(err)
	}
	if got := read(); !strings.Contains(got, "ingress") || !strings.Contains(got, "false") || !strings.Contains(got, "units = 2") {
		t.Fatalf("explicit var-file did not apply while preserving the block:\n%s", got)
	}
}
