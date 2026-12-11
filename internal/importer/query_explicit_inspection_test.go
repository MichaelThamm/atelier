package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitDottedQueryUninspectableRoot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(`variable "settings" { type = object({region=string}) }`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.tf"), []byte(`variable "broken" { type = made_up }`), 0600); err != nil {
		t.Fatal(err)
	}
	explicit := map[string]string{"settings": `{region="west",password="secret"}`}
	_, _, err := prepareDottedQueryVars([]ListResource{{ConfigAttrs: []ConfigAttr{{Name: "settings"}}}}, Options{Dir: dir, VarOverrides: map[string]string{"settings.region": "west"}, ExplicitQueryConfig: explicit}, mergeMaps(nil, explicit))
	if err == nil || !strings.Contains(err.Error(), "cannot inspect") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "--query-var settings=VALUE") {
		t.Fatalf("unexpected inspection error: %v", err)
	}
}
