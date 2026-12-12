# Atelier developer tasks. Run `just --list` (or `just`) to see recipes.

set shell := ["bash", "-uc"]

# Path to the dev-built binary; gitignored via the repo-root /atelier rule.
atelier_bin := justfile_directory() + "/atelier"

# Shared integration-test invocation.
pytest := "uv run --project tests/integration --frozen pytest"
pytest_flags := "-vv -ra --capture=no --exitfirst"

# GitHub Pages site build (MkDocs Material), via uv like the integration tests.
site := "uv run --project website --frozen"

# Default: run the full local gate — format check, build, vet, race tests.
default: check

# Format check + build + vet + unit tests. CI runs this exact recipe.
check: fmt-check build vet test

# Rewrite files with gofmt.
fmt:
    gofmt -w .

# Fail if any file is not gofmt-formatted.
fmt-check:
    #!/usr/bin/env bash
    set -euo pipefail
    unformatted="$(gofmt -l .)"
    if [ -n "${unformatted}" ]; then
      echo "These files are not gofmt-formatted:"
      echo "${unformatted}"
      exit 1
    fi

# Compile every package.
build:
    go build ./...

# Run static checks.
vet:
    go vet ./...

# Run the full unit suite with the race detector.
test:
    go test -race ./...

# Run unit tests for one package, e.g. `just test-pkg ./internal/tui`.
test-pkg pkg:
    go test -race {{pkg}}

# Documentation drift checks: ADR index, ADR references, relative links.
docs-check:
    go test ./tools/docscheck/...

# Structural checks: no dead internal packages, no unreachable functions.
code-check:
    go test -count=1 ./tools/codecheck/... ./tools/deadcodecheck/...

# Build the GitHub Pages site into website/site/, generating the gallery page
# and copying the how-to guides.
site-build:
    go run ./tools/gallerysite -o website/docs/gallery.md
    cp docs/how-to/*.md website/docs/
    {{site}} mkdocs build --strict -f website/mkdocs.yml

# Serve the GitHub Pages site locally with live reload.
site-serve:
    go run ./tools/gallerysite -o website/docs/gallery.md
    cp docs/how-to/*.md website/docs/
    {{site}} mkdocs serve -f website/mkdocs.yml

# Build the dev binary
build-bin:
    go build -o {{atelier_bin}} ./cmd/atelier

# Install into $GOBIN
install:
    go install ./cmd/atelier

# Fast integration tier: every test not marked `cloud` (no Juju model needed).
test-integration: build-bin
    ATELIER_BIN={{atelier_bin}} {{pytest}} tests/integration -m "not cloud" {{pytest_flags}}

# Cloud tier: COS-Lite import round-trip. Needs Juju + Canonical K8s.
test-import: build-bin
    ATELIER_BIN={{atelier_bin}} {{pytest}} tests/integration/import -m cloud {{pytest_flags}}

# Resolve each gallery entry's module and report the ref bumps (ADR-0040). Dry run by
# default; the gallery-schedule workflow calls this on a cron and turns a non-empty
# result into a pull request.
gallery-bump *ARGS:
    go run ./tools/gallerybump {{ARGS}}

# List product/solution Terraform modules in an org that the gallery does not cover yet.
# An on-demand triage aid, not a gate: it never edits the manifest and runs on no schedule.
# Needs a GitHub token (GITHUB_TOKEN, or `gh auth login`).
gallery-candidates *ARGS:
    go run ./tools/gallerycandidates {{ARGS}}

# Check required-input coverage and lint each offered preset against the pinned module.
# Terraform validate alone does not catch a missing required argument.
gallery-lint: build-bin
    "{{atelier_bin}}" gallery lint

# Lint the gallery, then scaffold and validate each entry.
gallery-check: build-bin
    #!/usr/bin/env bash
    set -euo pipefail
    atelier="{{atelier_bin}}"
    # This checks required inputs and independently lints every offered preset.
    "$atelier" gallery lint
    scan="$("$atelier" gallery list --commands)"
    # The site's Juju variant pins an entry's model even where the manifest
    # requires none (ADR-0041, ADR-0057). `gallery lint` checks the manifest's
    # own inputs, so it cannot
    # see such a pin go stale; scaffold it and require it to land. Resolved here
    # because the loop runs from a scratch directory with no go.mod.
    pins="$(go run ./tools/gallerysite -optional-vars pins)"
    fail=0
    while IFS= read -r line; do
      [ -n "$line" ] || continue
      # The scaffold command is `atelier add <name> …`; the entry name is
      # the second token after stripping the leading `atelier`.
      name="$(awk '{print $2}' <<< "${line#atelier }")"
      scratch="$(mktemp -d)"
      # `set -e` is ignored inside an `if` condition; test the body's status.
      set +e
      ( set -e
        cd "$scratch"
        # Scaffold with stdin closed so the TUI never starts. Entry names are
        # manifest identifiers, and generated scaffold commands contain no values.
        # `add` scaffolds a directory of its own — named after the entry, or its
        # block — so pin the target to keep the paths below fixed.
        read -r -a add_args <<< "${line#atelier } --dir wrapper"
        # Entries whose module declares deployment-specific inputs without a
        # default (a Juju model UUID, S3 credentials) need placeholders for
        # validation. Explicit recommendations come from the entry's requires;
        # bare names get CI-only placeholders.
        #
        # A placeholder has to satisfy the module's own validation, which is
        # stricter than its type: a channel must read `<track>/<risk>`, and a
        # UUID must look like one. Terraform reports the rule, so shape the
        # value per name rather than guessing one string fits everything.
        vars=()
        while IFS= read -r req; do
          [ -n "$req" ] || continue
          case "$req" in
            *=*) vars+=(--var "$req") ;;
            *uuid*) vars+=(--var "$req=00000000-0000-0000-0000-000000000000") ;;
            # loki, mimir and tempo validate that a channel's track is `dev/`,
            # so a plausible-looking `latest/stable` is rejected outright.
            *channel*) vars+=(--var "$req=dev/edge") ;;
            *cidrs*) vars+=(--var "$req=10.152.183.0/24") ;;
            *) vars+=(--var "$req=placeholder") ;;
          esac
        done < <("$atelier" gallery requires "$name")
        while read -r pin_name pin_var; do
          [ -n "${pin_name:-}" ] || continue
          [ "$pin_name" = "$name" ] || continue
          # A pin's value has to fit the variable it sets. An object-valued
          # model pin (cos, cos-lite) has to arrive as `{uuid="…"}` or the
          # module rejects it and the pin is never exercised; a flag pin
          # (kubeflow's create_model) is a bool and takes no UUID.
          case "$pin_var" in
            model) vars+=(--var "model={uuid=\"00000000-0000-0000-0000-000000000000\"}") ;;
            create_model) vars+=(--var "create_model=false") ;;
            *) vars+=(--var "$pin_var=00000000-0000-0000-0000-000000000000") ;;
          esac
        done <<< "$pins"
        echo "==> checking $name"
        "$atelier" "${add_args[@]}" "${vars[@]}" < /dev/null
        # Validate the wrapper `add` wrote. Validating the scratch directory
        # instead reports success on an empty configuration, so a broken entry
        # passes unnoticed.
        cd wrapper
        terraform init -backend=false -no-color >/dev/null
        terraform validate -no-color
        # A pin the module no longer declares is only a warning, so it would
        # validate cleanly while going unwritten and the published command
        # silently doing nothing. Require it to reach the wrapper.
        while read -r pin_name pin_var; do
          [ -n "${pin_name:-}" ] || continue
          [ "$pin_name" = "$name" ] || continue
          if ! grep -qE "^[[:space:]]*${pin_var}[[:space:]]*=" main.tf; then
            echo "Juju variant pins ${pin_var} for ${name}, but the module did not accept it"
            exit 1
          fi
        done <<< "$pins"
      )
      status=$?
      set -e
      [ "$status" -eq 0 ] || fail=1
      rm -rf "$scratch"
    done <<< "$scan"
    exit "$fail"

# The cloud tier (local convenience; CI runs it as its own job).
test-cloud: test-import

# Tidy module dependencies.
tidy:
    go mod tidy

# Remove the dev-built binary.
clean:
    rm -f {{atelier_bin}}
