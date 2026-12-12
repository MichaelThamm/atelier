package gallery

import "testing"

func TestEntry_Coverage(t *testing.T) {
	cases := []struct {
		name          string
		entry         Entry
		required      []string
		declared      []string
		wantUncovered []string
		wantStale     []string
	}{
		{
			name:          "offered presets do not cover required inputs",
			entry:         Entry{AvailablePresets: []string{"cos-single-unit"}, Requires: []string{"s3_access_key", "s3_endpoint"}},
			required:      []string{"s3_access_key", "s3_endpoint", "alertmanager"},
			wantUncovered: []string{"alertmanager"},
		},
		{
			name:          "required input nobody supplies",
			entry:         Entry{Requires: []string{"model"}},
			required:      []string{"model", "storage_backend"},
			wantUncovered: []string{"storage_backend"},
		},
		{
			name:      "requires the module no longer declares",
			entry:     Entry{Requires: []string{"model", "old_input"}},
			required:  []string{"model"},
			wantStale: []string{"old_input"},
		},
		{
			name:     "a value in requires still covers by name",
			entry:    Entry{Requires: []string{"storage_backend=storage-class"}},
			required: []string{"storage_backend"},
		},
		{
			name:      "optional recommendations are declared but deleted inputs are stale",
			entry:     Entry{Requires: []string{"grafana={units=1}", "removed={}"}},
			declared:  []string{"grafana"},
			wantStale: []string{"removed"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			declared := c.declared
			if declared == nil {
				declared = c.required
			}
			uncovered, stale := c.entry.Coverage(c.required, declared)
			if len(uncovered) != len(c.wantUncovered) {
				t.Fatalf("uncovered = %v, want %v", uncovered, c.wantUncovered)
			}
			for i, u := range c.wantUncovered {
				if uncovered[i] != u {
					t.Errorf("uncovered[%d] = %q, want %q", i, uncovered[i], u)
				}
			}
			if len(stale) != len(c.wantStale) {
				t.Fatalf("stale = %v, want %v", stale, c.wantStale)
			}
			for i, s := range c.wantStale {
				if stale[i] != s {
					t.Errorf("stale[%d] = %q, want %q", i, stale[i], s)
				}
			}
		})
	}
}
