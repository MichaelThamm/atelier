# ADR-0068: `--var` replaces object and map values

## Status

Accepted.

## Context

`--var KEY=VALUE` on `add`, `apply`, and `import` deep-merged an object or map
value into the variable's current value. The rule came in with the flag
(commit `2450b18`) and is documented in [SPEC §6.2](../SPEC.md) and §6.9. A
`--var-file` value already replaced the variable wholesale.

The merge makes some inputs impossible to change. A `workers` map that holds
`all` cannot drop `all` by passing `{backend={}, read={}, write={}}`, because the
merge keeps the old key. The reported case is Mimir, which rejects `all` next to
other roles, so the wrapper ends up invalid and the user must edit `main.tf` by
hand. The rule that Mimir rejects this combination comes from the report and is
not checked here.

## Decision

- A `--var` replaces the variable's whole value, object and map values included.
  Keys the value omits are dropped from the map or object.
- Other variables are untouched. The re-apply path still carries the block's
  current values forward, so an input the command does not name keeps its value.
- The deep merge is removed. It has no opt-in form.
- `--var-file` is unchanged.

## Alternatives considered

- **Keep the merge and make replacement opt-in.** Rejected: the surprising
  default stays, and every user who hits a stale key has to know the flag exists.
- **Keep the merge and add a removal marker** (for example `key = null`).
  Rejected: a second mechanism to document, and it still needs the user to know
  the marker. Replacement needs no new syntax; the user lists the full value.

## Consequences

- Scripts that relied on partial object overrides must list every key of the
  variable. This is a behavior change for `add`, `apply`, and `import`.
- An omitted key of an object-typed variable takes the module's default, not
  "absent". For `ingress` in COS Lite, every toggle defaults to `true`, so
  `--var 'ingress={alertmanager=true}'` turns the other five ingress integrations
  back on. The docs show the full list.
- `wrapper.ApplyVarOverrides` is the only place the rule lives, so the three
  commands change together.
