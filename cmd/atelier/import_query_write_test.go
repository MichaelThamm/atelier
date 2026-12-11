package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportQuerySafetyDoesNotWriteAdoptedWrapper(t *testing.T) {
	for _, tc := range []struct {
		name, vars, main string
		flags            []string
	}{
		{
			name:  "inherited dotted parent",
			vars:  `variable "settings" { type = map(string) }`,
			main:  "# preserve formatting\nmodule \"mod\" {\n source = \"./mod\"\n settings = { region = \"old\", password = \"secret\" } # keep\n}\n",
			flags: []string{"--var", "settings.region=new"},
		},
		{
			name:  "inherited string",
			vars:  "variable \"password\" { type = string }\nvariable \"other\" { type = string }\n",
			main:  "# preserve formatting\nmodule \"mod\" {\n source = \"./mod\"\n password = \"secret\" # keep\n}\n",
			flags: []string{"--var", "other=changed"},
		},
		{
			name:  "incompatible root type",
			vars:  `variable "settings" { type = map(string) }`,
			main:  "# preserve formatting\nvariable \"settings\" { type = object({region=string}) }\nmodule \"mod\" {\n source = \"./mod\"\n}\n",
			flags: []string{"--var", `settings={region="old",password="explicit"}`, "--var", "settings.region=new"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := localWrapper(t, tc.vars)
			path := filepath.Join(dir, "main.tf")
			if err := os.WriteFile(path, []byte(tc.main), 0600); err != nil {
				t.Fatal(err)
			}
			argsFile := fakeImportQuery(t)
			args := append([]string{"example/provider", "--no-init", "--dir", dir, "--type", "example_item"}, tc.flags...)
			err := runImport(args)
			if err == nil || !strings.Contains(err.Error(), "--query-var") {
				t.Fatalf("expected query guidance: %v", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatal("error exposed inherited secret")
			}
			after, readErr := os.ReadFile(path)
			if readErr != nil || string(after) != tc.main {
				t.Fatalf("wrapper changed after refusal: %v", readErr)
			}
			if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
				t.Fatalf("query ran: %v", statErr)
			}
		})
	}
}

func TestImportWritesPreparedWrapperBeforeQuery(t *testing.T) {
	dir := localWrapper(t, `variable "settings" { type = map(string) }`)
	fakeImportQuery(t)
	queryMain := filepath.Join(t.TempDir(), "main-at-query")
	t.Setenv("QUERY_MAIN", queryMain)
	err := runImport([]string{"example/provider", "--no-init", "--dir", dir, "--var", `settings={region="old",password="explicit"}`, "--var", "settings.region=new"})
	if err == nil {
		t.Fatal("expected fake query failure")
	}
	data, readErr := os.ReadFile(queryMain)
	if readErr != nil || !strings.Contains(string(data), `"new"`) || !strings.Contains(string(data), `"explicit"`) {
		t.Fatalf("query did not see updated wrapper: %v", readErr)
	}
}

func TestImportListTypesStillPersistsSourceValues(t *testing.T) {
	source := localWrapper(t, `variable "settings" { type = map(string) }`)
	dir := t.TempDir()
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"example/provider", "--no-init", "--yes", "--dir", dir, "--source", filepath.Join(source, "mod"), "--list-types", "--var", `settings={region="old"}`, "--var", "settings.region=new"})
	if err != nil {
		t.Fatalf("list types: %v", err)
	}
	data, readErr := os.ReadFile(filepath.Join(dir, "main.tf"))
	if readErr != nil || !strings.Contains(string(data), `"new"`) {
		t.Fatalf("source wrapper was not updated: %v", readErr)
	}
	if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
		t.Fatalf("query ran during list types: %v", statErr)
	}
}

func TestImportDoesNotOverwriteEditDuringDiscovery(t *testing.T) {
	dir := localWrapper(t, `variable "settings" { type = map(string) }`)
	argsFile := fakeImportQuery(t)
	t.Setenv("INIT_EDIT", "1")
	err := runImport([]string{"example/provider", "--dir", dir, "--var", `settings={region="old"}`, "--var", "settings.region=new"})
	if err == nil || !strings.Contains(err.Error(), "main.tf changed during discovery") {
		t.Fatalf("expected concurrent edit refusal: %v", err)
	}
	data, readErr := os.ReadFile(filepath.Join(dir, "main.tf"))
	if readErr != nil || !strings.Contains(string(data), "# external edit") || strings.Contains(string(data), `"new"`) {
		t.Fatal("concurrent edit was overwritten")
	}
	if _, statErr := os.Stat(argsFile); !os.IsNotExist(statErr) {
		t.Fatalf("query ran: %v", statErr)
	}
}
