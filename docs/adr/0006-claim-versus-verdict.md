# 0006 — Recoverability is a claim; the audit produces a verdict

## Status
Accepted — 2026-08-25 (The maintainer, grilling Q8)

## Context
`recoverability` is the field the entire tool exists to serve — it decides what
survives a disk-space squeeze. And it is hand-typed, months before it is relied on,
about a build nobody has attempted.

The spec's own example: you marked opentofu `buildable_from_cached_source`, but no
Go toolchain is cached. The claim is false. Under pressure, `pressure-plan` would
cheerfully tell you the binary is safe to delete on the strength of a build you
cannot perform. That is the tool lying at the exact moment it matters.

But a tool that silently overrides a human's considered judgement stops being
trusted, and an unasked-for override is worse than a wrong field.

## Decision
Every item carries a **claim** (what you asserted) and, after `audit`, a **verdict**
(what the evidence supports). The audit is a solver over the ledger against the
item's `requires:` / `provides:` capability graph.

Behaviour is a **preference**, not a policy:

| `audit.mode` | |
|---|---|
| `report` **(default)** | Disagreements reported loudly. Your claim stands and drives planning. |
| `downgrade` | The pessimistic verdict drives planning, *and* is reported. |

| `audit.on_unmet_requirement` | |
|---|---|
| `ignore` / `register` **(default)** / `fetch` | Note it · add it to the wanted list · resolve and fetch it |

| `placement.include_dependencies` | |
|---|---|
| `false` **(default)** / `true` | Placing an item places that item · pulls its requirements onto the same target |

The default is `report` because the tool is a colleague, not an authority. The maintainer
opts into letting it argue back.

## Consequences
- `pressure-plan` must be explicit about which value it consumed. Its output names
  the mode.
- Capability matching needs version ranges (`go>=1.25`). A small comparator, not a
  full constraint solver — the graph is coarse by design (ADR-0005 delegates real
  transitive closure to ecosystem tools).
- A claim with no `requires:` is unauditable and reports as such. Silence is not
  evidence of correctness, and the tool says so rather than implying a pass.
- `fetch` needs drivers, so it is inert until M5. It is legal in `settings.yaml`
  now so the preference does not change shape later.
