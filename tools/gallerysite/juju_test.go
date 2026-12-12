package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/MichaelThamm/atelier/internal/gallery"
)

// The three shapes Juju modules use to name a model. Atelier cannot infer which
// a module takes, so each renders its own form, and the value must survive the
// shell and Terraform's expression parser. The model itself comes from the
// environment, which the banner exports once.
const (
	uuidVar  = `model_uuid="$CURRENT_MODEL"`
	modelObj = `model={uuid=\"$CURRENT_MODEL\"}`
	modelNam = `model="$CURRENT_MODEL_NAME"`
)

func TestJujuArgs_modelShapePerEntry(t *testing.T) {
	cases := []struct {
		name string
		e    gallery.Entry
		want []string
	}{
		{
			// model_uuid is required here, so it is already in requires.
			name: "required uuid input",
			e:    gallery.Entry{Name: "loki-operators", Requires: []string{"model_uuid", "channel"}},
			want: []string{"atelier", "apply", "loki-operators",
				"--var", uuidVar,
				"--var", "channel=<channel>"},
		},
		{
			// The manifest says nothing about the model; the pin is added.
			name: "optional uuid input absent from requires",
			e:    gallery.Entry{Name: "cos-lite"},
			want: []string{"atelier", "apply", "cos-lite", "--var", modelObj},
		},
		{
			// model is a name here, not a UUID: the pin must not use the uuid form.
			name: "model name",
			e:    gallery.Entry{Name: "charmarr", Requires: []string{"model", "storage_backend=storage-class"}},
			want: []string{"atelier", "apply", "charmarr",
				"--var", modelNam,
				"--var", "storage_backend=storage-class"},
		},
		{
			// A required model_uuid already in requires must not be pinned twice.
			name: "model pin already in requires is not repeated",
			e:    gallery.Entry{Name: "tempo-operators", Requires: []string{"model_uuid"}},
			want: []string{"atelier", "apply", "tempo-operators", "--var", uuidVar},
		},
		{
			name: "s3 credentials come from the environment",
			e:    gallery.Entry{Name: "cos", Requires: []string{"s3_access_key", "s3_secret_key", "s3_endpoint"}},
			want: []string{"atelier", "apply", "cos",
				"--var", `s3_access_key="$S3_ACCESS_KEY"`,
				"--var", `s3_secret_key="$S3_SECRET_KEY"`,
				"--var", `s3_endpoint="$S3_ENDPOINT"`,
				"--var", modelObj},
		},
		{
			// Not a Juju-specific input: it keeps its placeholder.
			name: "an input with no juju value keeps its placeholder",
			e:    gallery.Entry{Name: "charmarr", Requires: []string{"vpn_provider"}},
			want: []string{"atelier", "apply", "charmarr",
				"--var", "vpn_provider=<vpn_provider>",
				"--var", modelNam},
		},
		{
			// A manifest value the entry ships is more specific than a Juju default.
			name: "a manifest default wins over the juju value",
			e:    gallery.Entry{Name: "charmarr", Requires: []string{"channel=2/stable"}},
			want: []string{"atelier", "apply", "charmarr",
				"--var", "channel=2/stable",
				"--var", modelNam},
		},
		{
			name: "explicit suggested inputs survive the model pin",
			e:    gallery.Entry{Name: "cos", Requires: []string{"s3_access_key", "grafana={units=1}", "channel=2/stable"}},
			want: []string{"atelier", "apply", "cos",
				"--var", `s3_access_key="$S3_ACCESS_KEY"`,
				"--var", "grafana={units=1}",
				"--var", "channel=2/stable",
				"--var", modelObj},
		},
		{
			name: "explicit value resembling a placeholder stays explicit",
			e:    gallery.Entry{Name: "cos", Requires: []string{"s3_access_key=<s3_access_key>"}},
			want: []string{"atelier", "apply", "cos",
				"--var", "s3_access_key=<s3_access_key>",
				"--var", modelObj},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := jujuArgs(c.e)
			if strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
				t.Errorf("jujuArgs = %q\nwant %q", got, c.want)
			}
		})
	}
}

// Every entry the generator pins or declares own-model must be a shipped
// gallery entry, so a renamed or removed entry cannot leave a stale pin behind.
// A provider-neutral entry carries neither and is not required to.
func TestJujuMaps_nameShippedEntries(t *testing.T) {
	entries, err := gallery.List()
	if err != nil {
		t.Fatal(err)
	}
	shipped := make(map[string]bool, len(entries))
	for _, e := range entries {
		shipped[e.Name] = true
	}
	for name := range jujuModels {
		if !shipped[name] {
			t.Errorf("jujuModels names %q, which is not a shipped entry", name)
		}
	}
	for name := range jujuOwnModel {
		if !shipped[name] {
			t.Errorf("jujuOwnModel names %q, which is not a shipped entry", name)
		}
	}
}

// An entry in both sets would be ambiguous: the page would offer a variant for a
// module that cannot honour one.
func TestJujuModels_disjointFromOwnModel(t *testing.T) {
	entries, err := gallery.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, both := jujuModels[e.Name]; both && createsOwnModel(e) {
			t.Errorf("entry %q is both pinned and declared own-model", e.Name)
		}
	}
}

// The banner resolves the model once, so a card's command carries no
// substitution of its own.
func TestRender_resolvesTheModelOnceInTheBanner(t *testing.T) {
	entries, err := gallery.List()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := render(&b, entries); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(b.String(), "juju show-model"); n != 2 {
		t.Errorf("`juju show-model` appears %d times, want only the two export lines", n)
	}
}

// A pin names the exported model; it does not resolve one. The exception is the
// flag that stops a module creating its model, which is not a model value.
func TestJujuModels_pinsCarryNoSubstitution(t *testing.T) {
	for name, pins := range jujuModels {
		for _, p := range pins {
			if strings.Contains(p, "$(") {
				t.Errorf("pin %q for %q resolves the model; the banner exports it", p, name)
			}
		}
	}
}

// Every own-model entry must say why, since the card shows the reason.
func TestJujuOwnModel_statesAReason(t *testing.T) {
	for name, reason := range jujuOwnModel {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("own-model entry %q has no reason", name)
		}
	}
}

// The pin's value is what Terraform receives, so the shell must not eat the
// quotes an object value needs.
func TestJujuArgs_objectPinSurvivesTheShell(t *testing.T) {
	e := gallery.Entry{Name: "cos-lite"}
	args := jujuArgs(e)
	pin := args[len(args)-1]
	if !strings.HasPrefix(pin, `model={uuid=\"`) || !strings.HasSuffix(pin, `\"}`) {
		t.Errorf("object pin = %q, want the inner quotes escaped", pin)
	}
}

// jujuOptionalVars is the drift gate's input, so it must name exactly the pins
// the manifest does not already cover.
func TestJujuOptionalVars(t *testing.T) {
	cases := []struct {
		name string
		e    gallery.Entry
		want []string
	}{
		{"pin invented beyond requires", gallery.Entry{Name: "cos-lite"}, []string{"model"}},
		{"pin already covered by requires", gallery.Entry{Name: "loki-operators", Requires: []string{"model_uuid"}}, nil},
		{"no pin at all", gallery.Entry{Name: "unknown"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := jujuOptionalVars(c.e)
			if len(got) != len(c.want) {
				t.Fatalf("jujuOptionalVars = %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("jujuOptionalVars[%d] = %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

// A card that implies it runs unattended when it does not is worse than one that
// says what is missing.
func TestJujuPlaceholders(t *testing.T) {
	got := jujuPlaceholders(gallery.Entry{Name: "charmarr", Requires: []string{"model", "vpn_provider", "cluster_cidrs"}})
	if len(got) != 2 || got[0] != "vpn_provider" || got[1] != "cluster_cidrs" {
		t.Errorf("jujuPlaceholders = %v, want [vpn_provider cluster_cidrs]", got)
	}
	if got := jujuPlaceholders(gallery.Entry{Name: "cos-lite"}); len(got) != 0 {
		t.Errorf("jujuPlaceholders(cos-lite) = %v, want none", got)
	}
}

func TestJujuCommand_indentsEveryLine(t *testing.T) {
	e := gallery.Entry{Name: "loki-operators", Requires: []string{"model_uuid", "channel"}}
	for _, line := range strings.Split(jujuCommand(e, "    "), "\n") {
		if !strings.HasPrefix(line, "    ") {
			t.Errorf("line %q is not indented, so it would leave the card's list item", line)
		}
	}
}

func TestJujuCommand_quotesLiteralInputs(t *testing.T) {
	e := gallery.Entry{Name: "cos", Requires: []string{`grafana={units=1, channel="latest/stable"}`, "s3_access_key", "other"}}
	got := jujuCommand(e, "")
	for _, want := range []string{
		`--var 'grafana={units=1, channel="latest/stable"}'`,
		`--var s3_access_key="$S3_ACCESS_KEY"`,
		`--var 'other=<other>'`,
		`--var model={uuid=\"$CURRENT_MODEL\"}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("juju command missing %q\n\n%s", want, got)
		}
	}
}

// A card must show the manifest's own command, so the site never displays a
// command `atelier gallery list` would not print.
func TestCard_showsTheGalleryCommand(t *testing.T) {
	var b strings.Builder
	e := gallery.Entry{
		Name:        "charmarr",
		Description: "Charmarr.",
		Module:      "https://github.com/charmarr/charmarr",
		Ref:         "e01391758b45e50a1b018154490bec1b99636434",
		Requires:    []string{"model", "vpn_provider"},
	}
	writeCard(&b, e)
	got := b.String()

	if want := e.ApplyCommand(); !strings.Contains(got, want) {
		t.Errorf("card must carry the gallery's own command %q\n\n%s", want, got)
	}
	// The Juju variant is present but collapsed and labelled as such. An
	// admonition renders as <details>; raw <details> inside a card's list item
	// is wrapped in a <p>, which closes the element early.
	if !strings.Contains(got, "??? \"Deploy into your current model\"") {
		t.Errorf("the variant must be a collapsed, labelled block\n\n%s", got)
	}
	if strings.Contains(got, "<details>") {
		t.Errorf("raw <details> leaks onto the page; use an admonition\n\n%s", got)
	}
}

// Pinning a model that the module would have created is a change in behaviour,
// so the card says so rather than presenting it as equivalent.
func TestCard_flagsAChangeInBehaviour(t *testing.T) {
	var b strings.Builder
	writeCard(&b, gallery.Entry{Name: "cos-lite", Module: "https://x/y", Ref: "abc"})
	got := b.String()
	if !strings.Contains(got, "instead of creating one") {
		t.Errorf("cos-lite's pin overrides its default; the card must say so\n\n%s", got)
	}
	if !strings.Contains(got, "not a no-op") {
		t.Errorf("the override must be stated inside the collapsed block\n\n%s", got)
	}

	b.Reset()
	writeCard(&b, gallery.Entry{Name: "loki-operators", Module: "https://x/y", Ref: "abc",
		Requires: []string{"model_uuid"}})
	got = b.String()
	// A required model leaves no choice, so the variant must not claim to change
	// anything, and must not offer to create one.
	if strings.Contains(got, "not a no-op") || strings.Contains(got, "instead of creating one") {
		t.Errorf("a required model is not a behaviour change; the card overstates it\n\n%s", got)
	}
}

// The banner states the Juju conventions once, in a collapsed block, and is
// explicit about which entries have no choice about the model.
func TestRender_bannerStatesConventionsOnce(t *testing.T) {
	var b strings.Builder
	entries := []gallery.Entry{
		{Name: "loki-operators", Module: "https://x/y", Ref: "abc", Requires: []string{"model_uuid"}},
		{Name: "cos-lite", Module: "https://x/y", Ref: "abc"},
	}
	if err := render(&b, entries); err != nil {
		t.Fatal(err)
	}
	got := b.String()

	for _, want := range []string{
		"# Module gallery",
		`??? "Deploying into a Juju model"`,
		"`juju` and `jq` must be on your `PATH`",
		`export CURRENT_MODEL="$(juju show-model`,
		`export CURRENT_MODEL_NAME="$(juju show-model`,
		"On 1 of these the module demands a model",
		"On 1 the module would otherwise create its own model",
		"`S3_ENDPOINT`",
		`<div class="grid cards" markdown>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered page missing %q\n\n%s", want, got)
		}
	}
}

// A card offers a Juju variant exactly when the entry has a pin, and an
// own-model note exactly when its module is declared to create its own model.
// An entry with neither is provider-neutral: its card still carries the
// gallery's own command, with no Juju layer.
func TestCard_jujuVariantMatchesTheMaps(t *testing.T) {
	entries, err := gallery.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		var b strings.Builder
		writeCard(&b, e)
		card := b.String()
		_, pinned := jujuModels[e.Name]
		own := createsOwnModel(e)

		hasVariant := strings.Contains(card, "??? ")
		statesOwnModel := strings.Contains(card, "No variant: ")
		if hasVariant != pinned {
			t.Errorf("entry %q: variant=%v, pinned=%v", e.Name, hasVariant, pinned)
		}
		if statesOwnModel != own {
			t.Errorf("entry %q: own-model note=%v, declared=%v", e.Name, statesOwnModel, own)
		}
		if hasVariant && statesOwnModel {
			t.Errorf("entry %q has both a variant and an own-model note", e.Name)
		}
		// A variant that pins nothing offers no model choice, so it would
		// render as an empty block under a heading that promises one.
		if hasVariant && !strings.Contains(card, "--var") {
			t.Errorf("entry %q has a Juju variant that pins nothing", e.Name)
		}
	}
}

// A model the module would create anyway is not a pin: the variant must also
// carry the flag that stops it, or it deploys into a model the reader did not
// ask for.
func TestJujuArgs_carriesTheFlagThatStopsModelCreation(t *testing.T) {
	cases := []struct {
		entry string
		want  []string
	}{
		{"kubeflow", []string{`create_model=false`, uuidVar}},
		{"kubeflow-iam", []string{
			`create_model=false`,
			uuidVar,
			`iam_core_model_uuid="$CURRENT_MODEL"`,
		}},
	}
	for _, c := range cases {
		t.Run(c.entry, func(t *testing.T) {
			args := jujuArgs(gallery.Entry{Name: c.entry})
			if !slices.ContainsFunc(args, func(a string) bool { return a == `create_model=false` }) {
				t.Errorf("jujuArgs(%q) = %q, missing the pin that stops model creation", c.entry, args)
			}
			for _, want := range c.want[1:] {
				if !slices.Contains(args, want) {
					t.Errorf("jujuArgs(%q) = %q, missing the pin %q", c.entry, args, want)
				}
			}
		})
	}
}

// A flag pin is not a model, but it is still a pin the gate must cover: it is
// what makes the model pin take effect, so it has to reach the wrapper.
func TestJujuOptionalVars_includesNonModelPins(t *testing.T) {
	got := jujuOptionalVars(gallery.Entry{Name: "kubeflow"})
	want := []string{"create_model", "model_uuid"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("jujuOptionalVars(kubeflow) = %q, want %q", got, want)
	}
}
