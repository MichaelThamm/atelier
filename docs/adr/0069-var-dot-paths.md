# ADR-0069: Dot-path `--var` overrides

## Status

Accepted. Extends [ADR-0068](0068-var-replaces-object-values.md) without changing whole-variable replacement.

## Context

Whole-variable replacement lets users remove map keys, but changing one field of an object or map requires repeating its siblings. This is especially awkward when a preset or an existing wrapper already supplies those siblings. Users need both replacement and targeted updates in v1, not a return to implicit deep merging.

## Decision

- `--var name=value` continues to replace the whole variable, including objects and maps, as in ADR-0068. `--var name.path=value` instead updates the named leaf of an object or map, preserving siblings.
- Paths traverse object attributes and map keys only. Segments are literal and may contain slashes or digits. Missing or null intermediate objects and maps are created, using a declared non-null optional default where Terraform would apply one; the leaf value is converted using its declared type. Lists, sets, tuples, scalars, and dynamically typed `any` values cannot be traversed. Empty map keys and keys containing a literal dot or `=` cannot be expressed as path segments; use a whole-variable `--var` with an HCL object or map instead.
- The starting value is the effective value after carrying forward any existing wrapper value and applying `--var-file` values, or the module default when neither supplies a value. The existing wrapper's unresolved expression is not treated as a missing value or replaced with a default: a path update that requires traversing an unresolved expression fails, leaving it intact. A whole-variable override can replace it explicitly.
- An invalid dotted path, including an unknown variable or object attribute, a scalar or other non-object/map intermediate, an invalid leaf value, or an unresolved expression, returns an error. The command fails without applying the override or running `terraform apply`; fresh bootstrap may already have written files. An unknown name or invalid value in a whole-variable flag remains a warning and is skipped. Creating a missing intermediate does not waive the module's required fields or Terraform validation. A `map(any)` update that would change a sibling through type coercion is rejected.
- `--var` overrides are applied after all `--var-file` values, in sorted key order, regardless of flag order. A parent key sorts before its descendants, so a whole-variable or intermediate replacement is applied before a child update. For an exact duplicate key, the last flag wins before sorting. For example, `--var ingress.alertmanager=true --var 'ingress={alertmanager=false,grafana=false}'` still sets `alertmanager` to `true` and leaves `grafana` false.
- `--var-file` behavior is unchanged. The same `--var` rules apply to `add`, `apply`, and `import`; dotted paths on `import` require an Atelier wrapper.

## Alternatives considered

- **Restore implicit deep merge.** Rejected: users need whole-value replacement to remove stale map keys, and omitted keys would again be ambiguous.
- **Only support whole-variable replacement.** Rejected: changing one leaf would require copying every sibling from a preset or wrapper.
- **Use flag order for overlapping paths.** Rejected: overrides are collected by key and applied in sorted order. Parent-before-child order is deterministic and lets a child refine a replacement regardless of command-line position.
- **Support quoted path segments or collection indexes.** Rejected for v1: the simple dot syntax covers object attributes and map keys without a second path language. Whole-value HCL remains available for other cases.

## Consequences

- Scripts can adjust one field without restating the whole preset or wrapper value, while whole-variable flags still remove omitted map keys.
- Both forms ship together in v1. Paths cannot address empty map keys or keys containing dots or `=`, or traverse lists and sets; use a whole-variable value for those cases.
- A path cannot safely update an unresolved wrapper expression. Users must resolve or explicitly replace it rather than silently losing their configuration.
