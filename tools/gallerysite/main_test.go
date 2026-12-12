package main

import (
	"strings"
	"testing"

	"github.com/MichaelThamm/atelier/internal/gallery"
)

// TestRender_cards pins the page shape: a Material grid with one card per
// entry, carrying the module link, the pinned short ref, optional presets, and
// the derived apply command.
func TestRender_cards(t *testing.T) {
	entries := []gallery.Entry{
		{
			Name: "cos-lite", Description: "COS Lite.",
			Module: "https://github.com/canonical/observability-stack",
			Subdir: "terraform/cos-lite", Ref: "d1598ff3bdf9a25af69145fd557a913e2a13a314",
		},
		{
			Name: "cos", Description: "The full stack.",
			Module: "https://github.com/canonical/observability-stack",
			Subdir: "terraform/cos", Ref: "d1598ff3bdf9a25af69145fd557a913e2a13a314",
			AvailablePresets: []string{"cos-single-unit", "cos-no-ingress"},
			Block:            "cos",
			Requires:         []string{"s3_access_key", "s3_secret_key", "grafana={units=1}"},
		},
	}

	var b strings.Builder
	if err := render(&b, entries); err != nil {
		t.Fatal(err)
	}
	got := b.String()

	for _, want := range []string{
		`<div class="grid cards" markdown>`,
		"-   __cos-lite__",
		"[:octicons-mark-github-16: canonical/observability-stack](https://github.com/canonical/observability-stack)",
		"`terraform/cos-lite` · pinned `d1598ff3bdf9`",
		"atelier apply cos-lite",
		"pinned `d1598ff3bdf9` · block `cos`",
		"Optional presets: `cos-single-unit`, `cos-no-ingress` — add one with `--var-file <name>`",
		"atelier apply cos --var 's3_access_key=<s3_access_key>' --var 's3_secret_key=<s3_secret_key>' --var 'grafana={units=1}'",
		"it does not apply any presets automatically",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered page missing %q\n\n%s", want, got)
		}
	}
}

func TestCard_optionalPresetsAreNotInTheCommand(t *testing.T) {
	e := gallery.Entry{
		Name: "cos", Module: "https://x/y", Ref: "abc",
		Requires: []string{"grafana={units=1}"}, AvailablePresets: []string{"cos-no-ingress"},
	}
	var b strings.Builder
	writeCard(&b, e)
	got := b.String()
	if !strings.Contains(got, "    "+e.ApplyCommand()+"\n") {
		t.Errorf("card must use the gallery command %q\n\n%s", e.ApplyCommand(), got)
	}
	if n := strings.Count(got, "--var 'grafana={units=1}'"); n != 2 {
		t.Errorf("the explicit suggested input appears %d times, want it in both commands\n\n%s", n, got)
	}
	if strings.Contains(got, "--var-file cos-no-ingress") {
		t.Errorf("the optional preset must not appear in either command\n\n%s", got)
	}

	b.Reset()
	writeCard(&b, gallery.Entry{Name: "gke", Module: "https://x/y", Ref: "abc"})
	if strings.Contains(b.String(), "Optional presets:") {
		t.Errorf("card with no offered presets lists them\n\n%s", b.String())
	}
}

// A required input appears in the card's own command once, as a `--var`. The
// collapsed Juju variant is a different command, with the values resolved, and
// the card never restates the list in prose (ADR-0046).
func TestRender_cardStatesRequiresOnlyInTheCommand(t *testing.T) {
	e := gallery.Entry{
		Name: "tempo-operators", Description: "Tempo.",
		Module: "https://github.com/canonical/observability-stack",
		Subdir: "terraform/tempo-operators", Ref: "d1598ff3bdf9a25af69145fd557a913e2a13a314",
		Requires: []string{
			"channel=dev/edge", "model_uuid", "s3_access_key", "s3_secret_key", "s3_endpoint",
		},
	}

	var b strings.Builder
	if err := render(&b, []gallery.Entry{e}); err != nil {
		t.Fatal(err)
	}
	got := b.String()

	if n := strings.Count(got, e.ApplyCommand()); n != 1 {
		t.Errorf("the card's own command appears %d times, want 1\n\n%s", n, got)
	}
	if strings.Contains(got, "Needs ") {
		t.Errorf("the card restates its required inputs as prose\n\n%s", got)
	}
}

func TestRepoLabel(t *testing.T) {
	cases := map[string]string{
		"https://github.com/canonical/observability-stack": "canonical/observability-stack",
		"git@github.com:canonical/spark-k8s-bundle.git":    "canonical/spark-k8s-bundle",
		"https://example.com/m.git":                        "example.com/m",
	}
	for in, want := range cases {
		if got := repoLabel(in); got != want {
			t.Errorf("repoLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
