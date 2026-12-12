# ADR-0070: Gallery inputs are explicit

## Status

Accepted. Supersedes [ADR-0039](0039-composed-gallery-presets.md), [ADR-0045](0045-gallery-available-presets.md), and [ADR-0047](0047-import-gallery-name.md).

## Context

A gallery name identifies a pinned module, but some entries also apply bundled presets without the user naming them. Those values hide the module's required inputs and defaults, and applying the same entry to an existing wrapper can overwrite values the user configured. Import skips these presets, creating a different rule for an existing deployment.

The gallery still needs opinionated, visible commands, and its validation gate needs representative values for modules with required inputs. Neither requires automatically applying a preset when the user names an entry.

## Decision

A gallery name selects a module, subdirectory, and block name; for `add` and `apply`, it also selects a revision. It does not supply variable values for `add`, `apply`, or `import`. Explicit `--var` and `--var-file` values retain their normal behavior. Import continues to require the deployed revision as specified by [ADR-0055](0055-gallery-import-names-its-revision.md); its target and source consistency rules remain unchanged.

The gallery's `requires` remains metadata for suggested commands and validation, not an implicit input. A bare name renders a placeholder; `name=value` renders an explicit suggested `--var` and supplies a representative value to the gallery check. The gallery lint checks that `requires` covers every required module variable and names only declared variables. The check scaffolds and runs `terraform validate`; it does not prove that a deployment will plan or apply.

Gallery bundles that remain useful as scenarios are offered for explicit use with `--var-file`. Gallery lint checks each offered bundle against its module's schema, and named bundles retain the existing resolution precedence. No offered bundle is applied automatically or counted toward required-input coverage.

## Alternatives considered

- **Apply presets only to new blocks.** This avoids overwriting an existing wrapper, but still hides inputs and makes a gallery name behave differently from the module it names.
- **Remove gallery suggestions and rely only on module documentation.** This avoids maintained recommendations, but loses the explicit quick-start commands the gallery provides.
- **Retain automatic presets behind an opt-out flag.** Users would still receive unrequested values by default, and the flag would add another behavior to learn.

## Consequences

- Commands that relied on automatic preset values must supply them explicitly. A bare gallery name may now expose required inputs or validation errors previously hidden by a preset.
- Updating an existing block through a gallery name no longer reapplies a bundled preset. Explicit `--var-file` and `--var` flags retain their normal behavior.
- Gallery recommendations and test values must be maintained as module schemas change. They are not a substitute for a successful plan against a user's environment.
- Gallery-sourced import no longer needs to report skipped automatic presets; there are none.
