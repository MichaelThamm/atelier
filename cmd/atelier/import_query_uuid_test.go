package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportJujuDerivedUUIDStillReachesQuery(t *testing.T) {
	dir := localWrapper(t, `variable "model_uuid" { type = string }`)
	uuid := "d91636be-bb4c-46fe-8691-a3aee6f07ef6"
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("module \"mod\" {\n source = \"./mod\"\n model_uuid = \""+uuid+"\"\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	argsFile := fakeImportQuery(t)
	err := runImport([]string{"juju", "--no-init", "--dir", dir})
	data, readErr := os.ReadFile(argsFile)
	if readErr != nil || !strings.Contains(string(data), "model_uuid="+uuid) {
		t.Fatalf("derived UUID did not reach query: %v", err)
	}
}
