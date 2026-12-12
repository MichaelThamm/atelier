package gallery

import "testing"

// An available preset is offered rather than composed, so it must still be
// reachable by name: `atelier apply cos --var-file cos-no-ingress` resolves it
// like any other bundle.
func TestAvailablePresetResolves(t *testing.T) {
	entry, ok := Find("cos")
	if !ok {
		t.Fatal("no gallery entry named cos")
	}
	for _, p := range entry.AvailablePresets {
		if !HasPreset(p) {
			t.Errorf("available preset %q is not embedded", p)
		}
		if _, ok := PresetPath(p); !ok {
			t.Errorf("available preset %q did not materialize", p)
		}
	}
}

// Every embedded preset must be claimed by some entry, composed or available.
// A preset neither list names would never be exercised by the gallery check and
// could rot unnoticed.
func TestShippedEntriesClaimEveryPreset(t *testing.T) {
	entries, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	claimed := map[string]bool{}
	for _, e := range entries {
		for _, p := range e.AllPresets() {
			claimed[p] = true
		}
	}
	for _, p := range []string{
		"cos-single-unit", "cos-no-ingress",
		"cos-lite-no-ingress", "spark-single-unit",
	} {
		if !claimed[p] {
			t.Errorf("preset %q is embedded but no entry claims it", p)
		}
	}
}
