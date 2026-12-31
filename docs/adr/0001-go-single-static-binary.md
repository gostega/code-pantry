# 0001 — Go, one genuinely static binary, no cgo

## Status
Accepted — 2026-08-25. The floor was 1.25 until 2026-12-31. It was raised because
1.25 no longer gets security fixes, and Bubble Tea v2 needs 1.26.

## Context
code-pantry is a survival utility. The moment it is most needed is the moment the
environment is most degraded: a fresh machine, no network, possibly a different
distro or a rescue ISO with a minimal userland. Anything that makes the tool
depend on the health of its host works directly against its purpose.

The original spec recommended Go over Python for exactly this reason. Python is
faster to write but drags a runtime, a package manager and a dependency tree into
the one situation where none of those are available.

The subtler trap is **cgo**. A Go binary that links libc dynamically — which any
cgo-enabled build does, and the standard `mattn/go-sqlite3` driver requires — is
not portable across glibc versions and will not run on a musl-based rescue
environment. "Go produces static binaries" is only true if you keep cgo off.

## Decision
Go, floor 1.26. Module `github.com/gostega/code-pantry`.

`CGO_ENABLED=0` on every build path, enforced in the Makefile, not left to the
environment. SQLite via **`modernc.org/sqlite`**, the pure-Go transpiled port,
rather than `mattn/go-sqlite3`.

Web UI assets embedded with `embed.FS`. No runtime asset directory, no separate
frontend build to lose.

## Consequences
- One file to copy. It runs on the rescue ISO, on Alpine, on a machine with a
  glibc five years older than the build host.
- `modernc.org/sqlite` is slower than the C driver — perhaps 2–3× on write-heavy
  workloads. Irrelevant here: the ledger is thousands of rows, not millions, and
  the actual cost of `scan` is hashing terabytes, which is I/O bound.
- No `mattn/go-sqlite3`, and no other cgo dependency, may enter the module. A CI
  check builds with `CGO_ENABLED=0` so a violation fails the build rather than
  quietly producing a dynamic binary.
- Cross-compiling to arm64 for a Pi or a NAS is free.
