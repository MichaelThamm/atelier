package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
	"github.com/zclconf/go-cty/cty"
)

func TestImportInheritedStringQuerySafety(t *testing.T) {
	for _, tc := range []struct {
		name, typ, query string
		fail             bool
	}{
		{"selected", "example_item", "", true},
		{"unselected", "example_other", "", false},
		{"explicit", "example_item", "chosen", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := localWrapper(t, `variable "password" { type = string }`)
			if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("module \"mod\" {\n source = \"./mod\"\n password = \"wrapper-secret\"\n}\n"), 0600); err != nil {
				t.Fatal(err)
			}
			argsFile := fakeImportQuery(t)
			args := []string{"example/provider", "--no-init", "--dir", dir, "--type", tc.typ}
			if tc.query != "" {
				args = append(args, "--query-var", "password="+tc.query)
			}
			err := runImport(args)
			if err == nil || strings.Contains(err.Error(), "wrapper-secret") {
				t.Fatalf("unsafe error: %v", err)
			}
			if tc.fail != strings.Contains(err.Error(), "--query-var password=VALUE") {
				t.Fatalf("unexpected error: %v", err)
			}
			b, readErr := os.ReadFile(argsFile)
			if tc.fail {
				if !os.IsNotExist(readErr) {
					t.Fatal("query ran")
				}
				return
			}
			if readErr != nil {
				t.Fatalf("query did not run: %v", err)
			}
			if strings.Contains(string(b), "wrapper-secret") || (tc.query != "" && !strings.Contains(string(b), "password=chosen")) {
				t.Fatal("incorrect query arguments")
			}
		})
	}
}

func TestImportVarFileSecretIsNotForwarded(t *testing.T) {
	source := localWrapper(t, `variable "password" { type = string }`)
	target := t.TempDir()
	bundle := filepath.Join(t.TempDir(), "values.tfvars")
	if err := os.WriteFile(bundle, []byte("password = \"varfile-secret\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--yes", "--dir", target, "--source", filepath.Join(source, "mod"), "--var-file", bundle})
	if err == nil || !strings.Contains(err.Error(), "--query-var password=VALUE") || strings.Contains(err.Error(), "varfile-secret") {
		t.Fatalf("unsafe or unexpected error: %v", err)
	}
	if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
		t.Fatalf("query must not run: %v", statErr)
	}
}

func TestSeedFromQueryVarsPreservesWiredExpression(t *testing.T) {
	for _, hasDefault := range []bool{false, true} {
		s := &wrapper.State{Vars: []tfvars.Variable{{Name: "model_uuid", Type: &tftypes.Type{Kind: tftypes.KindString}, HasDefault: hasDefault, Default: cty.StringVal("default")}}, UnknownAttrs: []wrapper.RawAttr{{Name: "model_uuid", RawExpr: []byte("var.model_uuid")}}}
		if got := seedFromQueryVars(s, map[string]string{"model_uuid": "query"}); len(got) != 0 || len(s.Values) != 0 || len(s.UnknownAttrs) != 1 {
			t.Fatalf("wired expression changed: %#v", s)
		}
	}
}
