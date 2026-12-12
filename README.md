# Atelier

A terminal UI for deploying Terraform modules.

Point it at any git repo containing a Terraform module. Atelier asks you for the
values the module needs, then writes a small `main.tf` you can run like any
other Terraform configuration:

```hcl
module "cos_lite" {
  source = "git::https://github.com/canonical/observability-stack.git//terraform/cos-lite?ref=main"
  model  = { name = "cos-lite" }
}
```

Only the values you chose appear — everything else uses the module's defaults.
You get a browsable variable list, plan and apply without leaving the terminal,
and presets for reusable configurations.

## Design intent

- **Generic.** Works with any Terraform provider and any Terraform module that
  declares variables, not just Canonical products.
- **Wrapper-as-artifact.** The directory Atelier writes is the durable output.
  It is version-controllable, shareable, runnable without Atelier installed, and
  CI-compatible. Atelier's internal state lives in a `.atelier/` subdirectory
  that is regenerable from the wrapper.
- **Only what you change.** Atelier writes an input only when its value differs
  from the default the module declares, so the wrapper stays short and the
  module's own defaults handle the rest. Inputs with no default are always
  written, because Terraform needs a value for them.
- **Plan and apply in the TUI.** Atelier owns the configure → plan iteration
  loop and applies from the plan view (`A` key), handing your terminal to
  terraform so you watch the apply happen.
- **Presets are plain Terraform.** Reusable value bundles are `.tfvars` files,
  discovered from an `atelier.presets/` directory or committed by the module
  under `<module>/presets/`. See [Presets](#presets).

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform/install) (or OpenTofu)
  on your `PATH`.
- `git` on your `PATH` (Atelier shells out to it for cloning).

## Install

### Prebuilt binary (recommended)

Download the archive matching your OS and CPU, extract it, and move the
`atelier` binary onto your `PATH`:

```bash
VERSION=$(curl -sSf https://api.github.com/repos/MichaelThamm/atelier/releases/latest | grep '"tag_name"' | cut -d '"' -f 4) \
OS=linux \
ARCH=amd64 \
curl -sSfL \
  "https://github.com/MichaelThamm/atelier/releases/download/${VERSION}/atelier_${VERSION#v}_${OS}_${ARCH}.tar.gz" \
  | tar -xz atelier \
  && sudo install atelier /usr/local/bin/atelier
```

Builds are published for Linux, macOS, and Windows on amd64 and arm64;
`checksums.txt` accompanies each release.

### With Go

```bash
# Requires Go >= 1.25:
go install github.com/MichaelThamm/atelier/cmd/atelier@latest
```

## Quick start

Start a new wrapper from any public git repo containing Terraform modules.
`atelier add` bootstraps the wrapper on first use, creating a directory named
after the module. This example uses COS Lite (`canonical/observability-stack`):

```bash
atelier add \
  https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite < /dev/null
cd cos-lite
```

Redirecting stdin (`< /dev/null`) skips the TUI, so the command works unattended
in scripts and CI. Without it, `atelier add` opens the TUI, where you review the
module's variables, fill in any it requires, and press `[P]` to run a plan and
`[A]` to apply it.

What Atelier wrote is a normal Terraform project — Atelier is not needed to run
it:

```bash
terraform init && terraform apply
```

COS Lite's providers are Juju, so its `plan` and `apply` need a Juju controller
on Canonical K8s; for a module whose providers you already have credentials for,
the same two commands run it. [Presets](#presets) seed values from a named
`.tfvars` bundle instead of the defaults.

Atelier installs providers through a shared, per-user plugin cache, so a
provider is downloaded once and reused across wrappers rather than re-fetched
for each one. Set `TF_PLUGIN_CACHE_DIR` to choose a different location.

The same flow works for any module. This is the gallery's `gke` quick start,
[`terraform-google-modules/terraform-google-kubernetes-engine`](https://github.com/terraform-google-modules/terraform-google-kubernetes-engine),
which targets Google Cloud rather than Juju; a gallery entry name stands in for
the module URL:

```bash
atelier add gke
```

`atelier add` creates a directory named after the module candidate (here
`gke`) unless `--dir`/`--as` names one, so there is no `mkdir`/`cd` to do
first. When the target — `--dir`, else the current directory — already holds a
wrapper, it appends a module block instead; when it creates its own directory, a
non-empty target is refused rather than scaffolded over. Run `atelier wrappers`
to list the wrappers sharing a parent directory (e.g. a `tf-testing/` scratch
dir).

### Compose several modules

Because `--dir` names the wrapper to compose into, a deployment of several
modules is one command per module, and they all land in the same root — one
`terraform init`, one state, one `apply`:

```bash
atelier add cos-lite                          # scaffolds ./cos-lite/
atelier add charmed-spark --dir cos-lite      # composes into it
```

`atelier apply` follows the same rule, and deploys the composed root:

```bash
atelier apply charmed-spark --dir cos-lite
```

The TUI groups each module's variables under its own header and switches the
ref, plan, and apply target to whichever one you are on, so a multi-module
wrapper is edited as one document. Modules are ordinary Terraform blocks, so
wire one module's output into another's input the way you would by hand —
`greeting = module.cos_lite.greeting`.

### Just apply it

For the common "I only want this module running" case, `atelier apply` does the
`mkdir && cd` and the `terraform init && terraform apply` for you: it creates a
directory named after the module, writes the wrapper, initialises it, and runs
`terraform apply`.

Set `MODEL_UUID` to the UUID of an existing Juju model, then run:

```bash
atelier apply \
  https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite --var "model.uuid=$MODEL_UUID"
```

At a terminal it uses Terraform's **interactive** apply, so you review the plan
and confirm it at Terraform's own prompt (there is no `--yes`). With no terminal
— a script, CI, or `… < /dev/null` — it applies with `-auto-approve` instead, so
the same command runs unattended. `atelier apply <git-url>` is an alias. The
directory is named after the module (`cos-lite` above); `--as`/`--dir` override
it, and a non-empty target with no `main.tf` is refused rather than scaffolded
over. A `--dir` (or CWD) that already holds a wrapper composes into it instead —
see [Compose several modules](#compose-several-modules). The result is an
ordinary wrapper — `cd` into it and run `atelier` to configure further, or
`terraform` directly.

Run the same command again and it converges rather than complaining or
duplicating:

```bash
atelier apply charmed-spark --dir cos-lite --var channel=8.0/stable
atelier apply charmed-spark --dir cos-lite --var channel=8.18/stable  # re-run
```

The second run updates that module's existing block and keeps every input the
first one set. Changing `--ref` re-points the same block instead of adding a
second one, and inputs the new revision no longer declares are dropped with a
note. `--as` names the block to work on when the wrapper declares the same module
more than once; a name that matches nothing falls back to the block that does,
which is why a gallery entry's own block name never gets in the way.

Re-open an existing wrapper (run with no arguments in the wrapper dir):
```bash
atelier
```

> **Note:** run `atelier help` (or `atelier --help`) for the full command list,
> including `atelier add|rm|ls`, `atelier wrappers`, and `atelier purge`. Run
> `atelier help <command>` or `atelier <command> --help` for one command's own
> options.

## Presets

A preset is a named `.tfvars` file: a bundle of variable values you apply in one action, then customize. Atelier finds them in three places:

- **Personal** bundles in an `atelier.presets/` directory, searched from the
  wrapper directory upwards (nearest wins), so one directory can serve several
  wrappers.
- **Product** presets committed to the module repo, e.g.
  `terraform/cos/presets/single-unit.tfvars`.
- **Gallery** presets bundled with Atelier and offered for a module.

Atelier reads only Terraform-native `.tfvars` files, and only when you name
them.

Atelier also bundles a gallery of quick starts for real modules. Run `atelier gallery list` to see each module, its pinned ref, optional presets, and a suggested command with explicit inputs. `atelier gallery lint` checks that each entry's suggested inputs cover the module's required inputs.

A gallery name alone does not supply variable values. If you previously relied on an automatically applied gallery preset, pass the values explicitly with `--var` or `--var-file`. Existing wrapper values are preserved unless you override them.

A gallery name is a snapshot: each entry pins its module to a validated revision.
`atelier add`/`apply` print the module and revision a name resolved to, so the
revision being deployed is never implied. Passing `--ref` overrides the pin — the
entry still supplies the module and subdirectory, so a name doubles as a short
alias for both:

```bash
atelier apply cos-lite --ref track/2   # the alias, at a revision you choose
```

When you override the pin, review the suggested inputs for the revision you chose and supply any values it needs with `--var` or `--var-file`.

`atelier apply <module> --list-var-files` lists available bundles (labelled `[local]`, `[repo]`, or `[gallery]`, with the description taken from each file's leading comment), and `--var-file <name>` applies one. In the TUI, `S`
saves the current non-default configuration as a new
`atelier.presets/<name>.tfvars` in the wrapper directory.

### Applying a preset from the CLI

`atelier add` accepts `--var-file`, which seeds a wrapper from one or
more bundles. Redirecting stdin (`< /dev/null`) skips the TUI, so it runs
unattended in scripts and CI. Repeat the flag for several bundles; later files
win.

```bash
atelier add https://github.com/canonical/observability-stack.git \
  --module terraform/cos \
  --var-file single-unit \
  --var-file no-ingress \
  --var-file s3-seaweedfs < /dev/null
cd cos
```

`--var` sets a single input directly and wins over any `--var-file`. Set `MODEL_UUID` to the UUID of an existing Juju model:

```bash
atelier add https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite \
  --var-file no-ingress \
  --var "model={uuid=\"$MODEL_UUID\"}" < /dev/null
```

Use a dot path to change one object attribute or map key without replacing its siblings. For example, this enables Alertmanager ingress while keeping the other values from the bundle:

```bash
atelier add https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite \
  --var-file no-ingress \
  --var ingress.alertmanager=true < /dev/null
```

A whole-variable flag such as `--var 'ingress={alertmanager=true}'` still replaces the entire value. Omitted map keys are dropped, and omitted object attributes take their declared defaults where applicable. Paths use the current wrapper or preset value, or the module default when neither supplies one. Missing or null intermediate objects and maps are created, using any non-null optional default that Terraform would apply. Leaf values use their declared types.

Paths can traverse only declared object and map types, not dynamically typed `any` values. On `import`, paths require an Atelier wrapper. An invalid or unresolved path returns an error and stops the command without applying the override or running `terraform apply`, including for unknown variables or attributes, invalid leaf values, and non-object/map intermediates. Fresh bootstrap may already have written files. An unresolved wrapper expression is preserved; replace the whole variable explicitly if that is what you intend. An unknown name or invalid value in a whole-variable flag is warned about and skipped.

Path segments are literal and can include slashes or digits, for example `--var 'labels.team/name=ops'`. Empty map keys and keys containing a literal dot or `=` cannot be expressed as path segments. Use a whole-variable flag with an HCL object or map for those keys.

All `--var` flags run after `--var-file`. Overlapping keys are applied in sorted order, with parents before children, regardless of flag order. If the exact same key is repeated, its last value wins.

Names resolve against your walk-up `atelier.presets/` bundles first, then the
module repo's presets; a local path is also accepted. `--list-var-files` prints
what is available for that module, including the presets Atelier bundles for
it — not every preset Atelier ships:

```bash
atelier add https://github.com/canonical/observability-stack.git \
  --module terraform/cos --list-var-files
```

```text
[repo] no-ingress               terraform/cos/presets/no-ingress.tfvars
[repo] s3-seaweedfs             terraform/cos/presets/s3-seaweedfs.tfvars
[repo] single-unit              terraform/cos/presets/single-unit.tfvars
[gallery] cos-no-ingress           bundled with atelier
[gallery] cos-single-unit          bundled with atelier
```

Add `--all` to see every bundled preset regardless of module.

Redirecting stdin (`< /dev/null`) makes these examples non-interactive, so they
run unattended. When `atelier add` creates its own directory there is no prompt;
`--yes` is for the additive case, where the current directory already holds
files but no wrapper and Atelier asks before appending a module block. Without a
terminal on stdin the preflight fails, naming `--yes`.

## Importing live infrastructure

`atelier import` reconstructs Terraform state for an existing module from a
running deployment. It discovers live resources via `terraform query`, matches
them to the module's resource addresses, and runs `terraform import` for each
match — a state-only operation that cannot change your infrastructure. Use
`--dry-run` to review what would be imported, and what the module would still
create, without touching state. See
[docs/how-to/import-juju.md](docs/how-to/import-juju.md) for a step-by-step Juju
walkthrough.

### From bundle to import

Product modules ship **preset bundles** — plain `.tfvars` files committed under
`<module>/presets/` — and `--var-file` applies them by name. Combined with
`atelier import`, the same bundles that seed a fresh deployment also reconstruct
its state, so a known-good shape is one line in a script.

See what the module offers:

```bash
atelier add https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite --list-var-files
```

**Create a wrapper from presets:**

```bash
atelier add \
  https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite \
  --var-file no-ingress < /dev/null
```

**Import an existing deployment into that shape:** Set `MODEL_UUID` to the UUID of the deployed Juju model.

```bash
atelier import juju \
  --dir cos-lite-import \
  --source https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite \
  --var-file no-ingress \
  --var "model.uuid=$MODEL_UUID" \
  --query-var "model_uuid=$MODEL_UUID"
```

`--dir` creates the directory if it does not exist, so importing into a fresh
wrapper is one command instead of `mkdir … && cd …`.

The pieces that make this work:

- **`--var-file a,b,c`** applies several bundles at once; later files win.
- **`--var`** sets a single input and wins over any bundle. A structured value
  is one flag with an HCL expression, e.g. `--var 'model={uuid="…"}'`.
- **`--query-var model_uuid`** is required by the Juju provider's list
  resources; `--var model` pins the module's own model input. If a selected list resource accepts a value inherited from the wrapper, a module default, or a var-file, supply it explicitly with `--query-var`. The Juju model UUID is still derived automatically when available. Terraform diagnostics may include explicit query values.
- **`--list-var-files`** works on both `atelier add` and `import` (the latter
  needs `--source`, since the repo is only searched after a clone). It lists the
  bundles for the module you named; `--all` lists every bundled preset.

## Scripting and CI

`atelier add`, `atelier ls`, `atelier wrappers` and `atelier import` take
`--json`, which writes the result to stdout as JSON. Anything the command says
*about* what it did still goes to stderr, so nothing is lost:

```bash
atelier add https://github.com/canonical/observability-stack.git \
  --module terraform/cos-lite --dir stack/ --yes --json
```

```json
{
  "schema": 1,
  "command": "add",
  "data": {
    "wrapper": "/home/you/stack",
    "added": {
      "name": "cos_lite",
      "source": "https://github.com/canonical/observability-stack.git",
      "modulePath": "terraform/cos-lite",
      "ref": "main"
    },
    "blocks": ["cos_lite"]
  }
}
```

Use it to assert on what happened instead of matching terminal output:

```bash
atelier import juju --source "$REPO" --ref main --json > import.json
jq -e '.data.matchedNothing == false' import.json
jq -r '.data.imported[]' import.json
```

Two fields are worth knowing about. `alreadyInState` means everything matched was
already in state — a harmless re-run. `matchedNothing` means nothing matched
what the module wants, which usually means a wrong model UUID or a `--query-var`
that never reached the query; `atelier import` still exits `0` either way, so
check one of them rather than the exit code alone. `unresolved` lists resources
that matched but whose import ID could not be built, which a later
`terraform apply` would *create*, duplicating live infrastructure.

`atelier apply` does not take `--json`: it reports Terraform's own output.

Driving a deployment from a script is then two steps: declare the wrapper, then
apply it. Because `apply` converges on the block it finds, the same invocation is
safe to re-run, so a CI retry needs no `git diff` check first. Set `MODEL_UUID`
to the UUID of an existing Juju model in the job's environment.

```python
import json, os, subprocess
from pathlib import Path

def atelier(*args, cwd="."):
    """Run Atelier non-interactively, with stdin closed and output separated.

    stdin is /dev/null so nothing waits on a prompt, and Atelier's own report
    stays on stderr while stdout carries only the --json payload.
    """
    done = subprocess.run(
        ["atelier", *args],
        cwd=cwd, stdin=subprocess.DEVNULL,
        capture_output=True, text=True, check=True,
    )
    print(done.stderr, end="")          # keep the human report in the job log
    return json.loads(done.stdout)["data"]

# Declare the wrapper once.
atelier("add", COS_REPO, "--module", "terraform/cos-lite",
    "--dir", "stack", "--yes", "--json")

# Deploy it, and deploy it again on every later run of the job. Both converge on
# the same block; --var sets the inputs it names and leaves the rest alone.
atelier("apply", COS_REPO, "--module", "terraform/cos-lite",
    "--dir", "stack", "--var", f"model.uuid={os.environ['MODEL_UUID']}")

print(Path("stack/main.tf").read_text())   # the wrapper is yours to read
```

`atelier apply` exits `2` rather than `1` when Terraform ran and failed, so a job
can branch without reading stderr: `2` means look at the infrastructure (the
wrapper is current, and the deployment may be partly applied), `1` means fix the
command line or the wrapper. Everything else exits `0` or `1`.

To assert on what Terraform actually did — state, plan changes — reach for
`terraform` directly: no Atelier command reports state.
[`tests/integration/helpers.py`](tests/integration/helpers.py) is a working
reference for both (`TfDirManager.state_list`, `plan_changes`) and is not an
Atelier API.

### Reading a module's outputs

Atelier re-exports every module's outputs into the wrapper's `outputs.tf`, named
`<module>_<output>` so they never collide across modules, so standard Terraform
tooling sees them:

```bash
atelier apply cos-lite --dir stack
terraform -chdir=stack output                     # every re-exported output
terraform -chdir=stack output -raw cos_lite_model_uuid
```

This is how one deployment feeds another: deploy a producer, read one of its
outputs, and pass it into a consumer's input.

```bash
MODEL_UUID=$(terraform -chdir=stack output -raw cos_lite_model_uuid)
atelier apply <consumer> --dir stack --var "model_uuid=$MODEL_UUID"
```

`-raw` returns an unquoted string; `-json` returns JSON, which is also valid HCL
expression syntax, so it can be passed to `--var` for structured values. Outputs
are recorded at apply, so read them after the producer has been applied.

## Comparing versions

Press `R` to switch the module ref without leaving the TUI. Atelier
re-clones the module, carries your values forward, runs
`terraform init -upgrade`, and flags any orphaned or newly required
variables. `[D]` opens a detail modal naming each one.

The ref field filters the remote's branches and tags as you type, so a big
repo's 50-plus refs narrow to the few you mean. Free text (an arbitrary SHA, an
unlisted ref) is always accepted. Press `?` in the modal for its navigation
keys.

## Keyboard shortcuts

`Tab` moves between the variable list and the editor, `↑`/`↓` (or `j`/`k`) move
the selection, and `Enter` opens or advances. Value fields share a readline-style
keymap (`Ctrl+A`/`Ctrl+E`, `Ctrl+W`, `Alt+B`/`Alt+F`, …), so editing feels like
`bash`.

Press `?` anywhere for the complete, context-aware keymap — it lists the keys for
the view you are in and is the single source of truth for shortcuts.

## Validate on save

Every edit is saved to disk immediately, and Atelier runs a background
`terraform validate`. Errors appear inline in the status bar, one diagnostic at a
time. Validation runs `terraform init` automatically if the workspace isn't
initialised yet.

## Troubleshooting

Atelier appends terraform's diagnostics under the wrapper's `.atelier/logs/`
directory (gitignored, regenerable). Applying from the plan view hands your
terminal to terraform, so you see its progress as it happens; these files are
what's left to read when a plan the TUI ran on your behalf fails. Each action is
a delimited, plain-text block headed by the terraform command, the wrapper
directory, and a timestamp, so a file holding several actions stays scannable.

- `tf-stderr.log` — terraform's stderr, appended across runs. Always on. It
  stays small because successful commands write little to stderr, so it
  mostly captures the warnings and errors worth keeping. This is the first
  place to look after an intermittent `plan`/`apply` failure.
- `tf-stdout.log` — terraform's stdout (init and plan progress), appended
  across runs. Always on.
- `tf-trace.log` — terraform's full `TRACE` log, written only when the
  `ATELIER_DEBUG` environment variable is set to a truthy value
  (`ATELIER_DEBUG=1 atelier`). It is verbose, so it is off by default; leave
  it enabled to capture the exact `git` commands terraform's module
  installer runs — useful for diagnosing flaky `terraform init` module
  fetches.

## Documentation

| Document | Description |
| --- | --- |
| [Project website](https://michaelthamm.github.io/atelier/) | Landing page and the generated module gallery |
| [docs/SPEC.md](docs/SPEC.md) | Specification: surface, contracts, behaviours |
| [docs/ROADMAP.md](docs/ROADMAP.md) | What Atelier does today and what's not yet implemented |
| [docs/how-to/](docs/how-to/) | Step-by-step guides |
| [docs/adr/](docs/adr/) | Architecture Decision Records |
| [docs/examples/](docs/examples/) | Sample preset bundles (`atelier.presets/`) |

## Testing

The development loop is three commands:

```bash
# ...edit code...
just install    # build and install the binary into $GOBIN
just test       # run the unit suite with the race detector
```

Other useful recipes (`just --list` shows all):

- `just check` — the full gate CI runs: format check, build, vet, and `just test`.
- `just test-pkg ./internal/tui` — unit tests for one package.
- `just build-bin` — build the dev binary at the repo root, which the
  integration tiers use.
- `just test-integration` — the fast integration tier; needs only Terraform and
  `git`, no Juju model.

The `cloud`-marked integration tier needs Juju + Canonical K8s (prepared by
Concierge); see [tests/integration/README.md](tests/integration/README.md) to run
it locally.

- `just test-import` — COS-Lite
  ([`canonical/observability-stack`](https://github.com/canonical/observability-stack))
  import round-trip: it deletes the Terraform state and proves `atelier import`
  rebuilds it.
- `just test-cloud` — the cloud tier above.

## License

Apache-2.0. See [LICENSE](LICENSE).
