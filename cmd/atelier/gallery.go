package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/MichaelThamm/atelier/internal/bootstrap"
	"github.com/MichaelThamm/atelier/internal/gallery"
	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

const galleryUsage = `Usage:
  atelier gallery list [--commands]
                                               List Atelier's bundled gallery of module quick starts:
                                               module, pinned ref, and the command to deploy them.
                                               --commands prints one non-applying scaffold command per
                                               entry, for scripts and CI.
  atelier gallery requires <name>
                                               Print the inputs an entry leaves to the user (a Juju model
                                               UUID, S3 credentials), one per line.
                                               An entry written name=value is a suggested value.
                                               Used by the gallery check.
  atelier gallery lint
                                               Clone each entry's pinned module and check that every
                                               required input is covered, suggested values fit, and offered
                                               presets bind to the module. Exits non-zero on drift.

Examples:
  atelier gallery list
  atelier gallery requires cos-lite
`

// runGallery dispatches the `atelier gallery` subcommand.
func runGallery(args []string) error {
	if helpRequested(args, galleryUsage) {
		return nil
	}
	if len(args) == 0 {
		fmt.Print(galleryUsage)
		return nil
	}
	switch args[0] {
	case "list", "ls":
		return runGalleryList(args[1:])
	case "requires":
		return runGalleryRequires(args[1:])
	case "lint":
		return runGalleryLint(args[1:])
	default:
		return fmt.Errorf("unknown gallery subcommand %q\n\n%s", args[0], galleryUsage)
	}
}

// runGalleryLint implements `atelier gallery lint`. For each entry it reads the
// pinned module's schema and checks that the entry covers every required input,
// so a module that gains a required variable fails here rather than at apply
// time (ADR-0039).
func runGalleryLint(args []string) error {
	if helpRequested(args, galleryUsage) {
		return nil
	}
	if len(args) != 0 {
		return fmt.Errorf("gallery lint takes no arguments")
	}
	entries, err := gallery.List()
	if err != nil {
		return err
	}
	ctx, cancel := interruptContext()
	defer cancel()

	failures := 0
	for _, e := range entries {
		vars, err := bootstrap.LoadModuleVars(ctx, e.Module, e.Ref, e.Subdir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
			failures++
			continue
		}
		var required, declared []string
		for _, v := range vars {
			declared = append(declared, v.Name)
			if v.IsRequired() {
				required = append(required, v.Name)
			}
		}
		uncovered, stale := e.Coverage(required, declared)
		presetErr := lintGalleryPresets(e, vars)
		valueErr := lintGalleryRecommendations(e, vars)
		if len(uncovered) == 0 && len(stale) == 0 && presetErr == nil && valueErr == nil {
			fmt.Printf("%s  ok (%d required input(s))\n", e.Name, len(required))
			continue
		}
		failures++
		if presetErr != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, presetErr)
		}
		if valueErr != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, valueErr)
		}
		if len(uncovered) > 0 {
			fmt.Printf("%s  uncovered required input(s): %s\n", e.Name, strings.Join(uncovered, ", "))
		}
		if len(stale) > 0 {
			fmt.Printf("%s  requires not declared by the module: %s\n", e.Name, strings.Join(stale, ", "))
		}
	}
	if failures > 0 {
		return fmt.Errorf("gallery lint: %d entry/entries need attention", failures)
	}
	return nil
}

// lintGalleryRecommendations uses the same conversion as --var, but treats
// skipped values as errors so validation cannot silently test a default instead.
func lintGalleryRecommendations(entry gallery.Entry, vars []tfvars.Variable) error {
	values := map[string]string{}
	for _, item := range entry.Requires {
		name, value, hasValue := strings.Cut(item, "=")
		if hasValue {
			if _, exists := values[name]; exists {
				return fmt.Errorf("duplicate recommendation for %q", name)
			}
			values[name] = value
		}
	}
	state := &wrapper.State{Vars: vars}
	warnings, err := wrapper.ApplyVarOverrides(state, values)
	if err != nil {
		return err
	}
	if len(warnings) > 0 {
		return fmt.Errorf("invalid recommendation: %s", strings.Join(warnings, "; "))
	}
	return nil
}

// lintGalleryPresets checks each opt-in independently, without applying it.
func lintGalleryPresets(entry gallery.Entry, vars []tfvars.Variable) error {
	var problems []error
	for _, name := range entry.AvailablePresets {
		path, ok := gallery.PresetPath(name)
		if !ok {
			problems = append(problems, fmt.Errorf("preset %q is unavailable", name))
			continue
		}
		diags, err := wrapper.LintTFVars(path, vars)
		if err != nil {
			problems = append(problems, fmt.Errorf("preset %q: %w", name, err))
		} else if !diags.Empty() {
			problems = append(problems, fmt.Errorf("preset %q: unknown keys %v; type mismatches %v", name, diags.Unknown, diags.Mismatched))
		}
	}
	return errors.Join(problems...)
}

func runGalleryList(args []string) error {
	if helpRequested(args, galleryUsage) {
		return nil
	}
	commands := false
	for _, a := range args {
		switch a {
		case "--commands":
			commands = true
		default:
			return fmt.Errorf("unknown flag %q for gallery list", a)
		}
	}
	entries, err := gallery.List()
	if err != nil {
		return err
	}
	return renderGallery(os.Stdout, entries, commands)
}

// renderGallery writes the gallery listing. The default form is one entry per
// block: the name and description, the module and pinned ref it deploys, and
// the `atelier apply` command (whose required inputs, when any, wrap under it
// one flag per line so the command stays copy-pasteable). --commands writes one
// non-applying scaffold command per entry, which is what CI runs.
func renderGallery(w io.Writer, entries []gallery.Entry, commands bool) error {
	if commands {
		for _, e := range entries {
			fmt.Fprintln(w, e.ScaffoldCommand())
		}
		return nil
	}
	for i, e := range entries {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s  %s\n", e.Name, e.Description)
		fmt.Fprintf(w, "    %s\n", moduleRef(e))
		if len(e.AvailablePresets) > 0 {
			fmt.Fprintf(w, "    optional: %s\n", strings.Join(e.AvailablePresets, ", "))
		}
		writeCommand(w, e)
	}
	return nil
}

// moduleRef renders the module and pinned ref, with the subdirectory when the
// module does not live at the repository root. A "." subdir selects the root and
// is not shown.
func moduleRef(e gallery.Entry) string {
	ref := e.Module
	if e.Subdir != "" && e.Subdir != "." {
		ref += "//" + e.Subdir
	}
	return fmt.Sprintf("%s  @%s", ref, e.ShortRef())
}

// writeCommand writes the `atelier apply <name>` command, wrapping each `--var`
// onto its own indented continuation line so a long command is readable and
// still copies as one shell line (the backslashes continue it).
func writeCommand(w io.Writer, e gallery.Entry) {
	args := e.ApplyArgs()
	head := strings.Join(args[:3], " ") // atelier apply <name>
	fmt.Fprintf(w, "    %s", head)
	rest := args[3:]
	for i := 0; i+1 < len(rest); i += 2 {
		fmt.Fprintf(w, " \\\n        %s %s", rest[i], gallery.ShellQuote(rest[i+1]))
	}
	fmt.Fprintln(w)
}

// runGalleryRequires prints, one per line, the inputs an entry leaves to the
// user. An entry written `name=value` carries a suggestion and
// is printed verbatim, so `gallery-check` can pass it straight to `--var`. It is
// a machine-readable helper for the check, which fills the bare names with
// placeholders so it can validate an entry whose module declares
// deployment-specific required inputs.
func runGalleryRequires(args []string) error {
	if helpRequested(args, galleryUsage) {
		return nil
	}
	if len(args) != 1 {
		return fmt.Errorf("gallery requires takes exactly one entry name")
	}
	entry, ok := gallery.Find(args[0])
	if !ok {
		return fmt.Errorf("no gallery entry named %q", args[0])
	}
	for _, r := range entry.Requires {
		fmt.Println(r)
	}
	return nil
}
