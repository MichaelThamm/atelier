package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

func TestImportVarPaths(t *testing.T) {
	cases := []struct {
		pair    string
		wantErr bool
	}{
		{"name=value", false},
		{"labels.app/name=hello=world", false},
		{"labels.123=value", false},
		{"labels.a b=value", false},
		{"settings.parent.child=", false},
		{"名.键=value", false},
		{".name=value", true},
		{"name.=value", true},
		{"name..child=value", true},
		{"1name.child=value", true},
		{"bad/name.child=value", true},
		{"=value", true},
		{"name.child", true},
	}
	for _, tc := range cases {
		for _, separate := range []bool{true, false} {
			args := []string{"juju", "--var=" + tc.pair, "--var-file", "sentinel"}
			if separate {
				args = []string{"juju", "--var", tc.pair, "--var-file", "sentinel"}
			}
			t.Run(strings.Join(args[1:len(args)-2], " "), func(t *testing.T) {
				err := runImport(args)
				if err == nil {
					t.Fatal("expected a validation error")
				}
				// --var-file without --source is a sentinel reached after parsing.
				if got := strings.Contains(err.Error(), "--var-file requires --source"); got == tc.wantErr {
					t.Errorf("runImport(%q) error = %v, wantErr %v", args, err, tc.wantErr)
				}
			})
		}
	}
}

func TestImportQueryVarRemainsTopLevel(t *testing.T) {
	for _, tc := range []struct {
		pair string
		want string
	}{
		{"settings=value", "--var-file requires --source"},
		{"settings.child=value", "not a valid identifier"},
	} {
		for _, flag := range [][]string{{"--query-var", tc.pair}, {"--query-var=" + tc.pair}} {
			args := append([]string{"juju"}, flag...)
			args = append(args, "--var-file", "sentinel")
			if err := runImport(args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("runImport(%q): got %v, want %q", args, err, tc.want)
			}
		}
	}
}

func TestImportDottedVarRequiresWrapper(t *testing.T) {
	err := runImport([]string{"juju", "--dir", t.TempDir(), "--var", "labels.app/name=value"})
	if err == nil || !strings.Contains(err.Error(), "nested paths require an Atelier wrapper") {
		t.Fatalf("expected wrapper requirement, got %v", err)
	}
}

func TestImportDottedVarWritesWrapper(t *testing.T) {
	dir := localWrapper(t, "variable \"labels\" {\n  type = map(string)\n  default = { other = \"kept\" }\n}\n")
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--type", "example_other", "--var", "labels.app/name=value"})
	if err == nil {
		t.Fatal("expected the fake query to fail")
	}
	if _, err := os.Stat(argsFile); err != nil {
		t.Fatalf("query was not reached: %v", err)
	}
	main, err := os.ReadFile(filepath.Join(dir, "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), "app/name") || !strings.Contains(string(main), "value") || !strings.Contains(string(main), "kept") {
		t.Errorf("wrapper did not preserve the map and apply the dotted key:\n%s", main)
	}
}

func TestImportPathErrorStopsBeforeWriting(t *testing.T) {
	dir := localWrapper(t, "variable \"name\" {\n  type = string\n}\n")
	mainPath := filepath.Join(dir, "main.tf")
	before, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	err = runImport([]string{"juju", "--dir", dir, "--var", "name.child=value"})
	if err == nil || !strings.Contains(err.Error(), "name.child") {
		t.Fatalf("expected a path error, got %v", err)
	}
	after, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("main.tf changed after a path error: %s", after)
	}
}

func TestRemoveVarPaths(t *testing.T) {
	config := map[string]string{"model_uuid": "id", "labels.app/name": "value"}
	removeVarPaths(config)
	if len(config) != 1 || config["model_uuid"] != "id" {
		t.Errorf("config after removing paths = %v", config)
	}
}
