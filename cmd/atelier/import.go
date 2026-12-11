package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/bootstrap"
	"github.com/MichaelThamm/atelier/internal/gallery"
	"github.com/MichaelThamm/atelier/internal/importer"
	"github.com/MichaelThamm/atelier/internal/importer/providers"
	"github.com/MichaelThamm/atelier/internal/modulesource"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

const importUsage = `Usage:
  atelier import [PROVIDER] [flags]

Import a running deployment into Terraform state. With --source, clones a
remote module, writes an Atelier wrapper, and imports live resources into it.
--source takes a gallery name (see 'atelier gallery list') in place of a URL: it
supplies the module and its subdirectory, but none of its presets, and a
gallery-sourced import must name the revision it deployed with --ref.

Without --source, imports into an already-initialised Terraform root. Terraform
query (requires terraform >= 1.14) discovers live objects, the module's resource
addresses are matched by name, and 'terraform import' runs for each match — a
state-only operation that cannot change infrastructure. PROVIDER (e.g. juju)
selects which list-resource types to query. Variables the module declares
without a default must still be supplied via --var or --var-file.

Options:
  --source URL|NAME      Module to clone and import into.
  --module SUBDIR        Subdirectory within the repository holding the module.
  --ref REF              Module revision.
  --depth N              Shallow-clone depth written into the source (default 1).
  --no-depth             Full clone instead of the default shallow clone.
  --dir PATH             Target directory (created when missing).
  --type T               Restrict the query to this list-resource type; repeatable.
  --var KEY=VALUE        Set an input or nested path (e.g. workers.read.size).
                         Repeatable. Dot paths cannot address keys containing
                         dots or '='; quote spaces. Nested paths require an
                         Atelier wrapper.
  --var-file PATH|NAME   Seed values from a .tfvars bundle; repeatable. Requires
                         --source.
  --list-var-files       Print the .tfvars bundles the module can use and exit.
                         Requires --source.
  --query-var KEY=VALUE  Set an input used only for the query; repeatable.
  --provider-version V   Pin the provider version to scaffold.
  --dry-run              Write an imports.tf artifact and preview the plan without
                         touching state.
  --list-types           Print the provider's importable list-resource types and
                         exit.
  --no-init              Skip 'terraform init'.
  --strict               Make query errors fatal instead of skipped.
  --verbose              Print every address in the report.
  --yes                  Skip the prompt before bootstrapping a wrapper.
  --json                 Write the report to stdout as JSON; the human report
                         still goes to stderr.

Examples:
  atelier import juju --source github.com/canonical/cos-lite//terraform --ref main
  atelier import juju --list-types
`

// runImport implements `atelier import [PROVIDER] [flags]`.
//
// Two modes:
//
//  1. With --source: clone a remote module, write an Atelier wrapper, and
//     import live resources into it. The user's workflow is:
//     atelier import juju --source github.com/org/repo --query-var model_uuid=...
//
//  2. Without --source: import into an already-initialised Terraform root
//     (the directory must contain a provider and resource declarations).
//
// In both modes, `terraform query` discovers live objects, `terraform plan`
// finds the module's import candidates, and `terraform import` imports each
// matched resource by name.
//
// PROVIDER is an optional positional naming the provider to import from:
//
//	atelier import juju            # bare name -> source "juju/juju"
//	atelier import hashicorp/aws   # a value containing "/" is used verbatim
//
// When --source is given, PROVIDER is still accepted for the query (which
// list-resource types to discover). When --source is omitted, PROVIDER is
// also used to scaffold provider config if the directory has none.
func runImport(args []string) error {
	if helpRequested(args, importUsage) {
		return nil
	}
	var (
		providerArg  string
		dirArg       string
		sourceArg    string
		moduleArg    string
		refArg       string
		types        []string
		provVersion  string
		varFiles     []string
		listVarFiles bool
		noInit       bool
		strict       bool
		verbose      bool
		listOnly     bool
		dryRun       bool
		yes          bool
		asJSON       bool
		depth        = 1
		depthSet     bool
		config       = map[string]string{}
		queryConfig  = map[string]string{}
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--list-types":
			listOnly = true
		case a == "--list-var-files":
			listVarFiles = true
		case a == "--yes":
			yes = true
		case a == "--no-init":
			noInit = true
		case a == "--strict":
			strict = true
		case a == "--verbose":
			verbose = true
		case a == "--json":
			asJSON = true
		case a == "--dry-run":
			dryRun = true
		case a == "--no-depth":
			depth, depthSet = 0, true
		case a == "--source" || a == "--module" || a == "--ref" || a == "--depth" || a == "--type" || a == "--var" || a == "--query-var" || a == "--dir" || a == "--provider-version" || a == "--var-file":
			if i+1 >= len(args) {
				return fmt.Errorf("flag %q requires a value", a)
			}
			i++
			val := args[i]
			switch a {
			case "--source":
				sourceArg = val
			case "--module":
				moduleArg = val
			case "--ref":
				refArg = val
			case "--depth":
				n, err := parseDepth(val)
				if err != nil {
					return err
				}
				depth, depthSet = n, true
			case "--type":
				types = append(types, val)
			case "--dir":
				dirArg = val
			case "--provider-version":
				provVersion = val
			case "--var-file":
				varFiles = append(varFiles, val)
			case "--var":
				if err := validateVarPair(val); err != nil {
					return err
				}
				k, v, _ := strings.Cut(val, "=")
				config[k] = v
			case "--query-var":
				k, v, ok := strings.Cut(val, "=")
				if !ok || k == "" {
					return fmt.Errorf("--query-var expects KEY=VALUE, got %q", val)
				}
				if err := validateVarKey(k); err != nil {
					return err
				}
				queryConfig[k] = v
			}
		case strings.HasPrefix(a, "--source="):
			sourceArg = strings.TrimPrefix(a, "--source=")
		case strings.HasPrefix(a, "--module="):
			moduleArg = strings.TrimPrefix(a, "--module=")
		case strings.HasPrefix(a, "--ref="):
			refArg = strings.TrimPrefix(a, "--ref=")
		case strings.HasPrefix(a, "--depth="):
			n, err := parseDepth(strings.TrimPrefix(a, "--depth="))
			if err != nil {
				return err
			}
			depth, depthSet = n, true
		case strings.HasPrefix(a, "--type="):
			types = append(types, strings.TrimPrefix(a, "--type="))
		case strings.HasPrefix(a, "--dir="):
			dirArg = strings.TrimPrefix(a, "--dir=")
		case strings.HasPrefix(a, "--provider-version="):
			provVersion = strings.TrimPrefix(a, "--provider-version=")
		case strings.HasPrefix(a, "--var-file="):
			varFiles = append(varFiles, strings.TrimPrefix(a, "--var-file="))
		case strings.HasPrefix(a, "--var="):
			kv := strings.TrimPrefix(a, "--var=")
			if err := validateVarPair(kv); err != nil {
				return err
			}
			k, v, _ := strings.Cut(kv, "=")
			config[k] = v
		case strings.HasPrefix(a, "--query-var="):
			kv := strings.TrimPrefix(a, "--query-var=")
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return fmt.Errorf("--query-var expects KEY=VALUE, got %q", kv)
			}
			if err := validateVarKey(k); err != nil {
				return err
			}
			queryConfig[k] = v
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q for import", a)
		default:
			if providerArg != "" {
				return fmt.Errorf("import accepts at most one PROVIDER argument (use --dir or --source for the module)")
			}
			providerArg = a
		}
	}

	// import's positional is the PROVIDER; the module comes from --source. A
	// positional that names a module source is a user reaching for `apply`'s
	// grammar, where the positional is the source — say which flag they want
	// rather than letting it fail later as an unrecognised provider.
	if err := refuseSourcePositional(providerArg); err != nil {
		return err
	}

	if err := validateImportFlags(varFiles, sourceArg, listVarFiles); err != nil {
		return err
	}

	// A gallery entry supplies the module and subdirectory but not the revision:
	// import matches live resources against the module at a revision, and only
	// the user knows which one the deployment runs, so the entry's pinned SHA is
	// never a silent default (ADR-0055).
	if err := requireGalleryRef(sourceArg, refArg, listVarFiles); err != nil {
		return err
	}

	// Expand a gallery entry name into what it stands for — module,
	// subdirectory, block name — before anything reads the source, and compose
	// none of its presets (ADR-0047).
	src := moduleOpts{Source: sourceArg, ModulePath: moduleArg, Ref: refArg}
	if sourceArg != "" {
		if err := resolveImportSource(&src); err != nil {
			return err
		}
		sourceArg, moduleArg, refArg = src.Source, src.ModulePath, src.Ref
	}
	if depthSet && depth > 0 && modulesource.IsFullSHA(refArg) {
		fmt.Fprintln(os.Stderr, "note: ignoring --depth for a commit-SHA ref; a shallow clone needs a branch or tag")
	}

	dir := dirArg
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		dir = cwd
	} else {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		dir = abs
	}

	// --list-var-files clones the module to a scratch directory, prints the
	// bundles discoverable locally and in the repo, then exits. It mirrors
	// `add --list-var-files` (same helper), so the names shown are the
	// names a subsequent import can pass. Requires --source: without a clone
	// there is no repo to search. It honours --dir so the local walk-up is the
	// same one the import itself would see.
	if listVarFiles {
		return listVarFileBundles(dir, "import", moduleOpts{
			Source: sourceArg, Ref: refArg, ModulePath: moduleArg, JSON: asJSON,
		})
	}
	if err := checkImportTarget(dir, sourceArg != ""); err != nil {
		return err
	}

	// When --source is given, import bootstraps a wrapper in dir, so it needs
	// the same target-directory confirmation as `add` — the failure mode
	// is identical, and `--dir` makes it easier to hit by accident. Without
	// --source the directory is expected to be an existing Terraform root and
	// nothing is scaffolded, so there is nothing to warn about.
	if sourceArg != "" && !isWrapperDir(dir) {
		ok, err := confirmTargetDir(dir, "Bootstrap an Atelier wrapper in", yes)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
	}

	ctx, cancel := interruptContext()
	defer cancel()

	// When --source is given, clone the module and write an Atelier wrapper
	// so the directory has a proper Terraform root to import into.
	var wrapperState *wrapper.State
	var cloneDir, srcModulePath string
	var originalMain []byte
	var originalMainExists bool
	if sourceArg != "" || !listOnly {
		var err error
		originalMain, err = os.ReadFile(filepath.Join(dir, wrapper.MainTF))
		if err == nil {
			originalMainExists = true
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("read main.tf before loading wrapper: %w", err)
		}
	}
	if sourceArg != "" {
		var err error
		dir, wrapperState, cloneDir, srcModulePath, err = setupSourceModule(ctx, dir, sourceArg, moduleArg, refArg, depth)
		if err != nil {
			return err
		}
	} else if !listOnly {
		// Without --source the directory is a Terraform root, but it may still
		// be a wrapper. Rehydrating it is what lets provider preflight steps
		// fold live-derived identity values (e.g. a Juju model UUID) into
		// main.tf before the plan, and what lets post-import steps normalise it.
		// --list-types only reads the provider schema, so it skips the clone.
		var err error
		wrapperState, cloneDir, srcModulePath, err = loadAdoptedWrapperState(ctx, dir)
		if err != nil {
			return err
		}
	}

	// Apply --var-file bundles to the wrapper state before --var overrides.
	// Names resolve against personal walk-up bundles (atelier.presets/) and,
	// with --source, the cloned module repo.
	if len(varFiles) > 0 && wrapperState != nil {
		resolved, rerr := bootstrap.ResolveVarFiles(dir, cloneDir, srcModulePath, varFiles)
		if rerr != nil {
			return rerr
		}
		warns, aerr := wrapper.ApplyVarFiles(wrapperState, resolved, false)
		if aerr != nil {
			return aerr
		}
		for _, w := range warns {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
	}

	// Apply --var overrides before QueryDefaults reads the wrapper: a model
	// supplied on the command line is just as good a source for the query as
	// one already in main.tf.
	if wrapperState != nil {
		if err := applyVarOverrides(wrapperState, config); err != nil {
			return err
		}
	} else if !listOnly {
		for _, k := range slices.Sorted(maps.Keys(config)) {
			if strings.Contains(k, ".") {
				return fmt.Errorf("--var %s: nested paths require an Atelier wrapper; use --source or import into an existing wrapper", k)
			}
		}
	}

	explicitConfig := maps.Clone(config)
	explicitQueryConfig := maps.Clone(queryConfig)

	// Resolve the provider before writing the wrapper: its QueryDefaults can
	// supply an identity the target already records (e.g. the Juju model UUID),
	// and seedFromQueryVars below then sees it.
	provider := resolveProviderSource(providerArg)

	if provider == "" && !importer.HasProviderConfig(dir) {
		provider = resolveProviderSource(promptProvider())
	}

	// Detection considers the directory's own declarations as well as the
	// PROVIDER argument: that argument is only given when Atelier has to
	// scaffold provider config, so a directory that already declares its
	// providers would otherwise wire nothing and import nothing.
	detected := append([]string{provider}, importer.DeclaredProviderSources(dir)...)
	providerImpl := providers.For(detected)
	// --list-types only reads the provider schema; a model recorded in the
	// target must not turn listing into a conflict check.
	if providerImpl != nil && !listOnly {
		defaults, derr := providerImpl.QueryDefaults(queryConfig, wrapperState, dir)
		if derr != nil {
			return derr
		}
		applyQueryDefaults(queryConfig, defaults)
	}

	// Prepare the wrapper values before discovery, but persist only after query
	// safety checks have passed.
	var needsWrite bool
	var wrapperBefore []byte
	if wrapperState != nil {
		// Seed unset module variables from like-named query variables, before
		// anything runs. `terraform query` loads the root module, so it is the
		// first command to reject a module argument the wrapper omits — and a
		// value the user already supplied for the query engine should not have
		// to be supplied a second time as a module input.
		//
		// This cannot be left to the preflight step: preflight runs after the
		// query, so it is too late to stop the query failing. Nor does it need
		// to be, since the value is already in hand.
		seeded := seedFromQueryVars(wrapperState, queryConfig)
		if len(seeded) > 0 {
			fmt.Fprintf(os.Stderr, "Using query variable(s) for module input(s): %s\n",
				strings.Join(seeded, ", "))
		}
		// An adopted wrapper with nothing to persist stays byte-for-byte as the
		// user left it; --source mode still writes unconditionally, as before.
		needsWrite = sourceArg != "" || len(varFiles) > 0 || len(config) > 0 || len(seeded) > 0
		// Propagate wrapper values back into config so that downstream
		// consumers (e.g. the provider's import-ID builder, which looks up
		// model_uuid in opts.Config) can see them, not just --var flags.
		mergeWrapperStateIntoConfig(wrapperState, config)
		if needsWrite {
			if originalMainExists {
				wrapperBefore = originalMain
			} else {
				var err error
				wrapperBefore, err = os.ReadFile(filepath.Join(dir, wrapper.MainTF))
				if err != nil {
					return fmt.Errorf("read main.tf before discovery: %w", err)
				}
			}
		}
	}

	// Dotted paths have already been applied to the wrapper, not to Terraform
	// root variables. Passing them to terraform query as -var would be invalid.
	removeVarPaths(config)
	queryInputs := maps.Clone(explicitConfig)
	removeVarPaths(queryInputs)

	opts := importer.Options{
		Dir:                 dir,
		Provider:            provider,
		ProviderVersion:     provVersion,
		SkipInit:            noInit,
		Strict:              strict,
		Verbose:             verbose,
		DryRun:              dryRun,
		Types:               types,
		Config:              config,
		QueryInputs:         queryInputs,
		QueryConfig:         queryConfig,
		VarOverrides:        explicitConfig,
		ExplicitQueryConfig: explicitQueryConfig,
		WrapperState:        wrapperState,
		PersistWrapper:      needsWrite,
		WrapperBefore:       wrapperBefore,
		// A payload is the one reader that can act on "would a later apply
		// change anything?", so it pays for the extra plan; the text report
		// does not ask the question.
		ReportPostImportPlan: asJSON,
	}

	// Wire provider-specific steps and the import ID builder. Provider support
	// is registered per provider (internal/importer/providers): the importer
	// core stays provider-agnostic, and adding a provider is a new registered
	// implementation rather than a branch here.
	if providerImpl != nil {
		opts.PreflightSteps = providerImpl.PreflightSteps()
		opts.PlanChecks = providerImpl.PlanChecks()
		opts.PostImportSteps = providerImpl.PostImportSteps()
		opts.BuildImportID = providerImpl.BuildImportID()
		opts.MatchFallback = providerImpl.MatchFallback()
	} else {
		// Be explicit rather than letting the run reach the end and report every
		// resource as "could not build an import ID" with no reason given.
		// Import IDs are provider-specific and not derivable from the schema
		// (ADR-0028), so support is an explicit per-provider allow-list.
		supported := make([]string, 0, len(providers.All()))
		for _, q := range providers.All() {
			supported = append(supported, q.Name())
		}
		fmt.Fprintf(os.Stderr,
			"note: `atelier import` currently implements import IDs for: %s.\n"+
				"  Detected: %s\n"+
				"  Discovery and matching still run, and every match is reported with the\n"+
				"  address it belongs to — but nothing will be imported, because Atelier\n"+
				"  cannot construct import IDs for this provider. You can use the reported\n"+
				"  matches to run `terraform import` yourself.\n\n",
			strings.Join(supported, ", "), describeProviders(detected))
	}
	if listOnly {
		if needsWrite {
			current, err := os.ReadFile(filepath.Join(dir, wrapper.MainTF))
			if err != nil {
				return fmt.Errorf("read main.tf before write: %w", err)
			}
			if !bytes.Equal(current, wrapperBefore) {
				return fmt.Errorf("main.tf changed while loading the wrapper; rerun import to preserve your changes")
			}
			if err := wrapperState.Write(); err != nil {
				return fmt.Errorf("write values to main.tf: %w", err)
			}
		}
		stop := startSpinner("Preparing provider and reading schema…")
		res, err := importer.Discover(ctx, opts)
		stop()
		if err != nil {
			return err
		}
		if asJSON {
			return renderJSON(os.Stdout, "import", listResourcesPayload(res))
		}
		fmt.Fprintf(os.Stderr, "Importable list resources (terraform %s):\n", res.TerraformVersion)
		for _, lr := range res.Available {
			fmt.Printf("  %s", lr.Type)
			if names := configAttrNames(lr); names != "" {
				fmt.Printf("  (config: %s)", names)
			}
			fmt.Println()
		}
		return nil
	}

	stop := startSpinner("Matching live resources to module addresses…")
	res, err := importer.Generate(ctx, opts)
	stop()
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Queried types:     %s\n", strings.Join(typeList(res.Selected), ", "))
	if len(res.Skipped) > 0 {
		fmt.Fprintf(os.Stderr, "Skipped types:     %s\n", strings.Join(res.Skipped, ", "))
		fmt.Fprintln(os.Stderr, "  (these errored during the query — e.g. a facade unsupported on this")
		fmt.Fprintln(os.Stderr, "  model kind. Re-run with --strict to make such errors fatal instead.)")
	}
	if res.QueryFileRetainedReason != "" {
		fmt.Fprintf(os.Stderr, "Kept query file:   %s\n", res.QueryFilePath)
		fmt.Fprintf(os.Stderr, "  (%s — re-run it by hand to reproduce.)\n", res.QueryFileRetainedReason)
	}

	// One linear report. Earlier this had an early return for the zero-import
	// case, which skipped the unmatched-planned list and the dry-run preview —
	// precisely the runs where both matter most.
	switch {
	case len(res.IDs) > 0:
		fmt.Fprintf(os.Stderr, "Matched %d resource(s):\n", len(res.IDs))
		for _, addr := range slices.Sorted(maps.Keys(res.IDs)) {
			fmt.Fprintf(os.Stderr, "  %s  (import ID: %s)\n", addr, res.IDs[addr])
		}
	case res.MatchedCount > 0:
		// Distinguish "already done" from "could not match anything" — these
		// look identical in the shape of the run but mean opposite things.
		fmt.Fprintf(os.Stderr, "\nNothing to import: all %d matched resource(s) are already in state.\n", res.MatchedCount)
	default:
		fmt.Fprintln(os.Stderr, "\nNo live resources matched a resource your module wants to create.")
	}

	// The dry-run report already prints a plan preview (computed with the
	// import artifact in place), so only the normal run needs this.
	if res.Preview == nil {
		reportPlanBeforeImport(os.Stderr, res)
	}
	reportUnmatchedPlanned(os.Stderr, res, verbose)
	if len(res.UnmatchedLive) > 0 {
		reportUnmatchedLive(res)
	}
	reportUnresolvedIDs(res)

	if res.Preview != nil {
		reportDryRun(res)
		return finishImport(asJSON, res, dryRun)
	}

	if len(res.Imported) > 0 {
		fmt.Fprintf(os.Stderr, "\nImported %d resource(s) into state:\n", len(res.Imported))
		for _, r := range res.Imported {
			fmt.Fprintf(os.Stderr, "  \u2713 %s\n", r.Address)
		}
	}

	return finishImport(asJSON, res, dryRun)
}

// errNothingMatched reports an import that matched no live resource at all. The
// report above already explains the run; this carries it to the exit code.
var errNothingMatched = errors.New("no live resources matched; nothing was imported")

// finishImport writes the payload when --json was asked for, then turns a run
// that matched nothing into a failure.
//
// The payload is written first so a --json consumer can read why. Matching
// nothing is a failure because it means the running deployment is not the one
// this module describes — a wrong model, or a --query-var that never reached the
// query. A recovery job reading only the exit code would otherwise pass having
// recovered nothing, which is the one outcome it exists to rule out. Resources
// that *were* matched but are already in state stay a success: that is the same
// command run twice.
func finishImport(asJSON bool, res *importer.Result, dryRun bool) error {
	// Added after the text report rather than instead of it: both come from the
	// same Result, and the explanation on stderr is what a user needs when a run
	// went the way it did (ADR-0048).
	if asJSON {
		if err := renderJSON(os.Stdout, "import", importPayload(res, dryRun)); err != nil {
			return err
		}
	}
	if len(res.IDs) == 0 && res.MatchedCount == 0 {
		return errNothingMatched
	}
	return nil
}

// reportDryRun summarises a dry run. The number that matters is Add: those are
// resources the module declares that the import set does *not* cover, so they
// would be created — duplicating live infrastructure — if the artifact were
// applied as-is. Terraform-internal types that can never be imported are
// counted separately because they are expected.
func reportDryRun(res *importer.Result) {
	p := res.Preview
	fmt.Fprintf(os.Stderr, "\nDry run — nothing was imported. Terraform state is untouched.\n")
	if res.ImportsFilePath != "" {
		fmt.Fprintf(os.Stderr, "Wrote import artifact: %s\n", res.ImportsFilePath)
	} else {
		fmt.Fprintln(os.Stderr, "No import artifact written (nothing to import).")
	}
	fmt.Fprintf(os.Stderr, "\nPreview: %d to import, %d to add, %d to change, %d to destroy.\n",
		p.Import, p.Add, p.Change, p.Destroy)
	if p.UnimportableAdds > 0 {
		fmt.Fprintf(os.Stderr, "  %d of those %d additions are Terraform-internal types with no live\n", p.UnimportableAdds, p.Add)
		fmt.Fprintln(os.Stderr, "  counterpart (e.g. terraform_data), and are expected.")
	}
	if len(p.AddAddresses) > 0 {
		fmt.Fprintf(os.Stderr, "\n  %d resource(s) would be CREATED, not imported:\n", len(p.AddAddresses))
		for _, a := range p.AddAddresses {
			fmt.Fprintf(os.Stderr, "    + %s\n", a)
		}
		fmt.Fprintln(os.Stderr, "  If these already exist, applying the artifact as-is would duplicate")
		fmt.Fprintln(os.Stderr, "  them. Resolve them before importing.")
	} else {
		fmt.Fprintln(os.Stderr, "\n  Every importable resource the module declares is covered.")
	}
	fmt.Fprintf(os.Stderr, "\nTo perform the import, re-run without --dry-run (uses `terraform import`,\n")
	fmt.Fprintln(os.Stderr, "which only writes state and cannot change infrastructure).")
	if res.ImportsFilePath != "" {
		fmt.Fprintf(os.Stderr, "%s is cleared automatically before the next run's plan.\n",
			importer.DefaultImportsFile)
	}
}

// maxLiveNamesShown caps the per-type sample so a deployment with dozens of
// auto-created secrets does not bury the rest of the report.
const maxLiveNamesShown = 3

// maxLiveNameLen bounds each name so a line stays readable. Juju identities
// carry a 36-character model UUID prefix and certificate secrets carry a
// 64-character hash, either of which would wrap the terminal.
const maxLiveNameLen = 44

// maxModuleGroupsShown caps the module-subtree summary so a wide deployment
// does not turn the compact report back into a wall of lines.
const maxModuleGroupsShown = 12

// elide shortens s to at most maxLiveNameLen characters, keeping both ends. The
// distinguishing part of a generated identifier can be at either end — a
// prefixed model UUID puts it at the tail, a hashed suffix puts it at the head —
// so trimming the middle is the only choice that does not depend on knowing the
// provider's ID format.
func elide(s string) string {
	if len(s) <= maxLiveNameLen {
		return s
	}
	const head, tail = 10, 30
	return s[:head] + "…" + s[len(s)-tail:]
}

// reportUnmatchedLive lists live objects that map to no module address, grouped
// by resource type. These are left alone, and most are genuinely implicit —
// peer relations, auto-created secrets, default storage pools. But an object
// here that you expected the module to manage means the module is not declaring
// it, usually because a count or for_each is disabled by a variable, so the
// address it would occupy does not exist in the plan. Showing them makes that
// diagnosable instead of invisible.
func reportUnmatchedLive(res *importer.Result) {
	fmt.Fprintf(os.Stderr, "\nUnmatched live resources (not declared by your module): %d\n", len(res.UnmatchedLive))
	for _, g := range importer.GroupUnmatchedLive(res.UnmatchedLive) {
		shown := g.Names
		suffix := ""
		if len(shown) > maxLiveNamesShown {
			shown = shown[:maxLiveNamesShown]
			suffix = fmt.Sprintf(", … (+%d more)", g.Count-maxLiveNamesShown)
		}
		elided := make([]string, len(shown))
		for i, n := range shown {
			elided[i] = elide(n)
		}
		fmt.Fprintf(os.Stderr, "  %-18s %3d  %s%s\n", g.Type, g.Count, strings.Join(elided, ", "), suffix)
	}
	fmt.Fprintln(os.Stderr, "  Left alone. If your module should be managing one of these, it is not")
	fmt.Fprintln(os.Stderr, "  declaring it — check for a count/for_each disabled by a variable.")
	fmt.Fprintln(os.Stderr, "  (--verbose lists every live object in full.)")
}

// --- report helpers ---

// reportPlanBeforeImport prints what the plan would do to the current state,
// before any import. It is the counterweight to the match summary: "nothing to
// import" is only half the story when the plan still adds resources, because
// those have no live counterpart to fetch and will be created on the next
// apply. Showing both numbers together is what stops the two screens
// disagreeing.
func reportPlanBeforeImport(w io.Writer, res *importer.Result) {
	if res.Plan == nil {
		return
	}
	p := res.Plan
	fmt.Fprintf(w, "\nPlan before import: %d to add, %d to change, %d to destroy.\n", p.Add, p.Change, p.Destroy)
	if p.UnimportableAdds > 0 {
		fmt.Fprintf(w, "  (%d of the additions are Terraform-internal types with no live\n", p.UnimportableAdds)
		fmt.Fprintln(w, "  counterpart, e.g. terraform_data, and are expected.)")
	}
}

// reportUnmatchedPlanned lists module resources for which no single live object
// could be identified, split by what a user must do about each. Reported on
// every run, including those that imported nothing: a run where nothing
// resolved is exactly when this list is the whole story.
//
// The three categories mean different things and must not read alike:
//   - will be created: nothing live exists. There is nothing to import; a later
//     apply will create it. Telling a user to "import it manually" here is wrong.
//   - ambiguous: several live objects matched; the address is right but the
//     choice needs a human.
//   - already in state: tracked, so nothing to do.
//
// A whole absent subtree is grouped to one line by module — otherwise a module
// whose deployment is half torn down prints dozens of near-identical rows and
// the signal is lost. --verbose prints every address.
func reportUnmatchedPlanned(w io.Writer, res *importer.Result, verbose bool) {
	if len(res.UnmatchedPlanned) == 0 {
		return
	}
	var willCreate, ambiguous, inState []importer.PlannedResource
	for _, p := range res.UnmatchedPlanned {
		switch classifyUnmatched(p) {
		case unmatchedWillCreate:
			willCreate = append(willCreate, p)
		case unmatchedAmbiguous:
			ambiguous = append(ambiguous, p)
		default:
			inState = append(inState, p)
		}
	}

	fmt.Fprintf(w, "\nUnmatched module resources (no single live object identified): %d\n", len(res.UnmatchedPlanned))

	if len(willCreate) > 0 {
		fmt.Fprintf(w, "  Will be created on apply — no live object exists to import: %d\n", len(willCreate))
		if verbose {
			for _, p := range willCreate {
				fmt.Fprintf(w, "    + %s\n", p.Address)
			}
		} else {
			groups := groupPlannedByModule(willCreate)
			shown := groups
			if len(shown) > maxModuleGroupsShown {
				shown = shown[:maxModuleGroupsShown]
			}
			for _, g := range shown {
				fmt.Fprintf(w, "    %-46s %3d\n", g.Module, g.Count)
			}
			if len(groups) > len(shown) {
				fmt.Fprintf(w, "    … and %d more module(s)\n", len(groups)-len(shown))
			}
		}
	}
	if len(ambiguous) > 0 {
		fmt.Fprintf(w, "  Matched more than one live object — import the intended one manually: %d\n", len(ambiguous))
		for _, p := range ambiguous {
			fmt.Fprintf(w, "    ? %s\n", p.Address)
		}
	}
	if len(inState) > 0 {
		fmt.Fprintf(w, "  Already in state — nothing to do: %d\n", len(inState))
		for _, p := range inState {
			fmt.Fprintf(w, "    %s\n", p.Address)
		}
	}
	if !verbose && len(willCreate) > 0 {
		fmt.Fprintf(w, "  (--verbose lists all %d address(es).)\n", len(res.UnmatchedPlanned))
	}
}

// unmatchedCategory is what an unmatched module resource asks of the user.
type unmatchedCategory int

const (
	// unmatchedWillCreate: no live object exists. Nothing to import; apply creates it.
	unmatchedWillCreate unmatchedCategory = iota
	// unmatchedAmbiguous: several live objects matched; the choice needs a human.
	unmatchedAmbiguous
	// unmatchedInState: already tracked; nothing to do.
	unmatchedInState
)

// classifyUnmatched places an unmatched resource in one of the three buckets.
// Ambiguity outranks the plan action: a resource with several live candidates
// needs a decision whether or not the plan would create it.
func classifyUnmatched(p importer.PlannedResource) unmatchedCategory {
	switch {
	case p.LiveCandidates > 1:
		return unmatchedAmbiguous
	case p.Create:
		return unmatchedWillCreate
	default:
		return unmatchedInState
	}
}

// moduleGroup is one module subtree's share of the unmatched resources.
type moduleGroup struct {
	Module string
	Count  int
}

// groupPlannedByModule counts unmatched resources per module subtree, sorted by
// count (descending) then name, so the subtree that dominates the list is first.
func groupPlannedByModule(rs []importer.PlannedResource) []moduleGroup {
	counts := map[string]int{}
	for _, p := range rs {
		module := p.Module
		if module == "" {
			module = "(root)"
		}
		counts[module]++
	}
	out := make([]moduleGroup, 0, len(counts))
	for module, n := range counts {
		out = append(out, moduleGroup{Module: module, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Module < out[j].Module
	})
	return out
}

// reportUnresolvedIDs surfaces resources that were matched to a live object but
// could not be imported because no import ID could be constructed. Without this
// they appear in neither the matched nor the unmatched list, so the module ends
// up silently missing resources that a later apply would try to create.
func reportUnresolvedIDs(res *importer.Result) {
	if len(res.UnresolvedIDs) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "\nMatched but NOT imported (could not build an import ID): %d\n", len(res.UnresolvedIDs))
	for _, m := range res.UnresolvedIDs {
		fmt.Fprintf(os.Stderr, "  ! %s (%s)\n", m.Address, m.ResourceType)
	}
	fmt.Fprintln(os.Stderr, "  A later apply would try to CREATE these, duplicating live resources —")
	fmt.Fprintln(os.Stderr, "  import them manually first. Each was matched to a live object, so the")
	fmt.Fprintln(os.Stderr, "  address is right; only the provider-specific ID could not be built.")
}

// describeProviders renders the detected provider sources for a diagnostic,
// falling back to a clear phrase when none could be determined.
func describeProviders(sources []string) string {
	seen := map[string]bool{}
	var out []string
	for _, s := range sources {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return "no provider could be determined from the arguments or the directory"
	}
	return strings.Join(out, ", ")
}

// loadAdoptedWrapperState rehydrates the wrapper already in dir when import was
// not given --source. Without the wrapper's variable declarations, a provider
// preflight step cannot fold a live-derived identity value (e.g. a Juju model
// UUID) into main.tf, so the plan would target a different model and propose
// replacing every imported resource. A plain Terraform root has no wrapper to
// load and is left untouched.
func loadAdoptedWrapperState(ctx context.Context, dir string) (*wrapper.State, string, string, error) {
	if !isWrapperDir(dir) {
		return nil, "", "", nil
	}
	fmt.Fprintln(os.Stderr, "Wrapper detected; loading module variables…")
	res, err := bootstrap.LoadExisting(ctx, dir, nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("load the wrapper to derive module inputs: %w\n"+
			"The wrapper's module could not be read, so a live-derived value such as\n"+
			"the Juju model UUID cannot be placed before the plan. Restore access to\n"+
			"the module source, or set the value yourself with --var and re-run", err)
	}
	return res.State, res.CloneDir, res.ModulePath, nil
}

// setupSourceModule clones a remote module source, writes an Atelier wrapper,
// and returns the directory containing the wrapper (ready for import) plus the
// parsed wrapper state (with variable declarations from the module). If the
// repo has multiple module candidates and --module was not given, it prints the
// candidates and exits with an error.
func setupSourceModule(ctx context.Context, dir, source, modulePath, ref string, depth int) (string, *wrapper.State, string, string, error) {
	// Check terraform is available.
	if err := tfexecLocate(); err != nil {
		return "", nil, "", "", err
	}

	// If the directory already has a wrapper, re-hydrate its state by
	// re-cloning the module (needed for variable declarations used by
	// post-import normalisation).
	if mainTFExists(dir) {
		if err := checkImportTargetSource(dir, source, modulePath, ref); err != nil {
			return "", nil, "", "", err
		}
		fmt.Fprintln(os.Stderr, "Wrapper already exists; loading module variables…")
		res, err := bootstrap.LoadExisting(ctx, dir, nil)
		if err != nil {
			return "", nil, "", "", err
		}
		return dir, res.State, res.CloneDir, res.ModulePath, nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, "", "", err
	}

	// The clone, wrapper authoring and failure cleanup are the same fresh
	// bootstrap `add` runs (bootstrapFreshWrapper), so `import
	// --source` cannot drift from it.
	res, _, err := bootstrapFreshWrapper(dir, dir, source, ref, depth, modulePath)
	if err != nil {
		return "", nil, "", "", err
	}

	if res.State == nil {
		// Multiple candidates — user needs --module.
		printCandidates(os.Stderr, res.Candidates)
		return "", nil, "", "", fmt.Errorf("multiple module candidates; specify one with --module")
	}

	return dir, res.State, res.CloneDir, res.ModulePath, nil
}

// applyQueryDefaults adds provider-supplied query inputs under the user's
// explicit --query-var values. An explicit value always wins: the provider has
// already refused a contradiction with a recorded identity, so reaching here
// means the override is the intended one.
func applyQueryDefaults(explicit, defaults map[string]string) {
	for k, v := range defaults {
		if _, ok := explicit[k]; !ok {
			explicit[k] = v
		}
	}
}

// seedFromQueryVars fills module variables the wrapper leaves unset with
// like-named --query-var values, returning the names it set.
//
// The two flag families are deliberately separate: --query-var configures the
// query engine's list blocks and is not in general a module input. But when the
// module happens to declare a variable of the same name, the user has already
// stated the value, and requiring it twice is friction with no purpose. The Juju
// provider makes this the common case: model_uuid is a required config attribute
// on most of its list resources, so every real import supplies it — and a module
// such as loki-operators also declares model_uuid as a required input.
//
// Only unset variables are seeded. A value the user chose is never overwritten,
// even when it disagrees; a genuine disagreement is caught later by a plan check
// and refused, which is better than silently rewriting their configuration.
func seedFromQueryVars(state *wrapper.State, queryConfig map[string]string) []string {
	if state == nil || len(queryConfig) == 0 {
		return nil
	}
	var seeded []string
	for _, name := range slices.Sorted(maps.Keys(queryConfig)) {
		v := state.FindVar(name)
		if v == nil {
			continue // not a module input; nothing to do
		}
		wired := false
		for _, raw := range state.UnknownAttrs {
			if raw.Name == name {
				wired = true
				break
			}
		}
		if wired {
			continue
		}
		if cur, ok := state.VariableValue(name); ok && cur != cty.NilVal && !cur.IsNull() {
			continue // already set — leave the user's value alone
		}
		val := wrapper.ConvertStringToCty(queryConfig[name], v)
		if val == cty.NilVal {
			continue
		}
		state.EnsureValues()
		state.Values[name] = val
		seeded = append(seeded, name)
	}
	return seeded
}

// mergeWrapperStateIntoConfig propagates string-typed values from the wrapper
// state back into the flat config map. This ensures that values seeded into
// wrapperState.Values are visible to downstream consumers that look up keys in
// opts.Config — e.g. the Juju provider's import-ID builder needs model_uuid to
// construct import IDs for juju_application and juju_secret.
// Keys already present in config (--var flags) take precedence.
func mergeWrapperStateIntoConfig(state *wrapper.State, config map[string]string) {
	if state == nil {
		return
	}
	for k, v := range state.Values {
		if v.IsNull() || v == cty.NilVal {
			continue
		}
		if v.Type() != cty.String {
			continue
		}
		if _, exists := config[k]; exists {
			continue // --var flag already set; don't override
		}
		config[k] = v.AsString()
	}
}

// validateImportFlags rejects flag combinations that would otherwise be
// silently ignored. --var-file seeds the wrapper's module inputs, which only
// exists when import bootstraps one with --source; without it there is no
// state to apply the values to.
func validateImportFlags(varFiles []string, sourceArg string, listVarFiles bool) error {
	if len(varFiles) > 0 && sourceArg == "" {
		return fmt.Errorf("--var-file requires --source: there is no wrapper to seed otherwise")
	}
	if listVarFiles && sourceArg == "" {
		return fmt.Errorf("--list-var-files requires --source: there is no module repo to search otherwise")
	}
	return nil
}

// refuseSourcePositional rejects a positional that names a module source. The
// positional is the PROVIDER and the module comes from --source; without this,
// `atelier import cos-lite` reaches the provider resolver and fails as an
// unrecognised provider "cos-lite/cos-lite", which does not say what to do.
func refuseSourcePositional(arg string) error {
	if _, ok := galleryEntry(arg); ok {
		return fmt.Errorf(
			"%q is a gallery entry, not a provider.\n"+
				"  Name it as the source, with the revision you deployed:\n"+
				"    atelier import juju --source %s --ref <branch|tag|revision>",
			arg, arg)
	}
	if looksLikeSource(arg) {
		return fmt.Errorf(
			"%q is a module source, not a provider.\n"+
				"  Name it with --source:\n"+
				"    atelier import juju --source %s ...",
			arg, arg)
	}
	return nil
}

// requireGalleryRef reports the error for a gallery-sourced import that left
// --ref unset (ADR-0055). A gallery entry pins a revision, but matching a
// deployment against the pin is only correct when that is what was deployed,
// which the gallery cannot know.
func requireGalleryRef(sourceArg, refArg string, listVarFiles bool) error {
	if listVarFiles || refArg != "" {
		return nil
	}
	entry, ok := galleryEntry(sourceArg)
	if !ok {
		return nil
	}
	return galleryRefRequiredError(entry)
}

// galleryRefRequiredError refuses a gallery-sourced import that would otherwise
// pick the entry's pinned revision silently.
func galleryRefRequiredError(e gallery.Entry) error {
	return fmt.Errorf(
		"gallery entry %q pins revision %s, which is not necessarily what this deployment runs.\n"+
			"  An import matches live resources against the module at a revision, so name the\n"+
			"  one you deployed:\n"+
			"    atelier import juju --source %s --ref <branch|tag|revision>\n"+
			"  If you deployed the entry's pin, use --ref %s. If the target already holds a\n"+
			"  wrapper, omit --source to import into that wrapper as it stands.",
		e.Name, e.Ref, e.Name, e.Ref)
}

// checkImportTarget resolves the target directory. With --source a wrapper is
// about to be bootstrapped there: an existing main.tf is adopted rather than
// scaffolded over, any other directory holding files is refused, and a missing
// one is created by setupSourceModule once the preflight has had its say — the
// same rule `atelier apply` applies to --dir (ADR-0044). Without --source
// nothing is scaffolded, so the directory must already be an initialised
// Terraform root.
func checkImportTarget(dir string, bootstraps bool) error {
	if !bootstraps {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("--dir %s is not a directory; without --source there is nothing to bootstrap, so it must be an initialised Terraform root", dir)
		}
		return nil
	}
	if mainTFExists(dir) {
		return nil
	}
	return checkApplyTarget(dir, "choose another name with --dir")
}

// checkImportTargetSource refuses a --source/--module/--ref that contradicts the
// wrapper the target already holds. `import --source` re-hydrates that wrapper
// and imports into the module it declares, so the flags describe an address it
// already has; a mismatch used to be dropped in silence, leaving the import to
// match against a revision the user did not ask for.
func checkImportTargetSource(dir, source, modulePath, ref string) error {
	if source == "" && modulePath == "" && ref == "" {
		return nil
	}
	blocks, err := wrapper.ReadModuleBlocks(dir)
	if err != nil || len(blocks) == 0 {
		// A root with no module block declares no address to contradict, so
		// there is nothing here being ignored.
		return nil
	}
	requested := modulesource.Compose(source, modulePath, ref, 0)
	var conflict, declared string
	for _, b := range blocks {
		c := sourceConflict(requested, b.Source)
		if c == "" {
			return nil
		}
		if conflict == "" {
			conflict, declared = c, b.Source
		}
	}
	return fmt.Errorf("%s.\n\n"+
		"  The wrapper in %s declares:\n    %s\n\n"+
		"  Importing with --source into a wrapper that already exists reads its module\n"+
		"  from main.tf rather than applying these flags. Re-run without them to import\n"+
		"  into the wrapper as it stands, or point --dir somewhere without one. To change\n"+
		"  the revision, switch the wrapper's ref first (edit main.tf, or use the TUI).",
		conflict, dir, declared)
}

// sourceConflict names the component by which a requested module address differs
// from one a wrapper declares, or "" when they agree. Only components the
// request actually carries are compared: an omitted --module or --ref is not a
// request to change the wrapper's, and the wrapper is what the import runs
// against.
func sourceConflict(requested, declared string) string {
	if got, want := modulesource.Remote(requested), modulesource.Remote(declared); got != want {
		return fmt.Sprintf("the source is %s, the wrapper uses %s", got, want)
	}
	if got := modulesource.ModulePath(requested); got != "" && got != modulesource.ModulePath(declared) {
		return fmt.Sprintf("--module %s, the wrapper uses %s", got, declaredModulePath(declared))
	}
	if got := refOf(requested); got != "" && got != refOf(declared) {
		if refOf(declared) == "" {
			return fmt.Sprintf("--ref %s, the wrapper pins none", got)
		}
		return fmt.Sprintf("--ref %s, the wrapper pins %s", got, refOf(declared))
	}
	return ""
}

// declaredModulePath renders a wrapper's //subdir for an error message, where
// none reads better than an empty string.
func declaredModulePath(declared string) string {
	if p := modulesource.ModulePath(declared); p != "" {
		return p
	}
	return "the repository root"
}

func refOf(source string) string {
	_, ref := modulesource.Decompose(source)
	return ref
}

// tfexecLocate checks that terraform/tofu is on PATH. It is a thin wrapper
// so import.go doesn't need to import the full tfexec package.
func tfexecLocate() error {
	_, err := importer.LocateTerraform()
	return err
}

func typeList(rs []importer.ListResource) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Type
	}
	return out
}

func resolveProviderSource(arg string) string {
	arg = strings.TrimSpace(arg)
	if arg == "" || strings.Contains(arg, "/") {
		return arg
	}
	return arg + "/" + arg
}

func promptProvider() string {
	fmt.Fprint(os.Stderr, "No provider configured here. Provider to scaffold (e.g. juju), or Enter to skip: ")
	sc := bufio.NewScanner(os.Stdin)
	if sc.Scan() {
		return strings.TrimSpace(sc.Text())
	}
	return ""
}

func configAttrNames(lr importer.ListResource) string {
	names := make([]string, 0, len(lr.ConfigAttrs))
	for _, a := range lr.ConfigAttrs {
		n := a.Name
		if a.Required {
			n += "*"
		}
		names = append(names, n)
	}
	return strings.Join(names, ", ")
}

func removeVarPaths(config map[string]string) {
	for k := range config {
		if strings.Contains(k, ".") {
			delete(config, k)
		}
	}
}

// hclIdentRe matches the identifiers accepted for --query-var.
var hclIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)

// validateVarKey checks that a --query-var key is a top-level identifier.
func validateVarKey(k string) error {
	if !hclIdentRe.MatchString(k) {
		return fmt.Errorf("--var key %q is not a valid identifier (must match [a-zA-Z_][a-zA-Z0-9_-]*)", k)
	}
	return nil
}
