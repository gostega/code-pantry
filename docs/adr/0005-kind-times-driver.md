# 0005 — Item model is `kind` × `driver`, two axes

## Status
Accepted — 2026-08-25 (The maintainer, grilling Q13, via [private notes] History/thoughts/package-managers.md`)

## Context
code-pantry must eventually hold things acquired in wildly different ways: git
repos, apt packages, pip wheels, npm trees, Go modules, OCI images, ISOs, model
weights. The tempting move is to make those the item types.

It does not survive contact with Go. Go *modules* are acquired with `go mod
download`. The Go *compiler* is a tarball you download and unpack. Both are "Go".
A single-axis model has to pick one and lie about the other.

The maintainer asked to defer the package-manager work entirely. The risk of deferring is
choosing a schema now that cannot absorb it later.

## Decision
Two independent axes on every item.

| `kind` — what it **is** | `driver` — how it is **obtained** |
|---|---|
| `source` · `package-set` · `runtime` · `image-set` · `release` · `iso` · `model` · `dataset` · `documentation` · `archive` · `file` | `git` · `raw` · `apt` · `pip` · `npm` · `pnpm` · `go` · `cargo` · `oci` |

Go modules are `kind: package-set, driver: go`. The Go compiler is
`kind: runtime, driver: raw`. Both expressible, neither distorted.

**v1 implements `git` and `raw` only.** The rest are valid schema values with no
implementation, rejected at load time with "driver not implemented in this build"
rather than "unknown driver".

`raw` is the escape hatch: *code-pantry does not understand the dependency
semantics of this thing; it knows how to download, checksum, store, verify and
retain it.* It covers a surprising amount.

## Consequences
- Deferring drivers is now cheap and safe. Each new driver is an interface
  implementation plus a value that was already legal.
- Existing `inventory.yaml` entries need `kind`/`driver` added. The loader infers
  them for the two current entries (`kind: source_repo` → `kind: source, driver:
  git`) and warns.
- A `package-set` records a **closure**, not a name — "this project at this commit,
  with this lockfile, has this complete dependency set cached". Noted for M5;
  nothing in v1 depends on it.
- apt starts as package-set caching. **Full distro mirroring is a non-goal.**
