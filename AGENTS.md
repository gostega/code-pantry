# AGENTS.md — code-pantry

*Read this before touching anything. `CLAUDE.md` is a symlink to this file.*

## What this is

An **offline readiness inventory**. It keeps a local shelf of software you would
want during an extended internet outage, and — the actual product — a **ledger** of
that shelf: what is present, on which physical medium, verified against which
checksum, and how replaceable it is.

Read `spec.md` first. It is the contract; everything here is orientation.

## Where truth lives

| Question | File |
|---|---|
| What is this app for? | `spec.md` |
| Why is it built this way? | `docs/design.md` |
| Why was *this* decided? | `docs/adr/NNNN-*.md` |
| What is left to do? | GitHub issues |

Answer questions from those before asking the maintainer.

## Your own agent instructions

This file is for everyone who works on the repository. Instructions that are
yours alone, such as pointers to your own notes or how you like to work, go in
`.claude/CLAUDE.md` at the repository root. Git ignores `.claude/`, and Claude
Code loads `.claude/CLAUDE.md` alongside this file. It can be a symlink to
wherever you keep them, so they stay out of the repository and follow you
between checkouts:

```sh
ln -s ~/notes/code-pantry-agent.md .claude/CLAUDE.md
```

Point other agents at the same file in their own configuration.

## Non-negotiable principles

These are not style preferences. Each one exists because breaking it makes the
tool lie on the day it matters.

1. **The tool never writes `inventory.yaml`.** It is a curated decision record with
   reasons in it. `review` emits a YAML fragment to paste. If you find yourself
   writing a marshaller for it, stop.

2. **The ledger is fact; `inventory.yaml` is intent.** They are allowed to
   disagree, and the disagreement is information. Never reconcile one into the
   other silently.

3. **Absent is not missing.** An offline medium's contents are `PRESENT-ELSEWHERE`
   with a last-seen date. An unreachable target never triggers a deficit, a
   re-fetch, or a deletion.

4. **Nothing deletes except armed hard-mirror.** One code path in the entire
   program removes data, it only runs against a medium whose own marker file arms
   it, and it asks nothing at run time.

5. **The confirmation happens at configure time, not use time.** `mirror_policy:
   hard` is unattended and destructive *by design* — the emergency case is "plug
   in, watch a progress bar, pull out, leave". Adding an "are you sure" at use
   time is a **bug**, not a safety improvement.

6. **A medium with no `.code-pantry-target` marker is refused for writes.** Always.

7. **One failure never fails the run.** Log it, mark the item stale, keep going.
   Keep last-known-good state per item.

8. **The static HTML export must work with no binary present.** Self-contained,
   no external requests, readable off the drive on someone else's machine. It is
   the survival surface, not a convenience.

9. **The five `recoverability` values are a public interface.** Other tools
   validate against them by name. Renaming one breaks a tool already in the
   field.

10. **`cid` is forever.** A ULID per resource, stable across renames, moves and
    exports. Never regenerate one.

## Conventions

- Go 1.26 floor. Module `github.com/gostega/code-pantry`.
- **No cgo.** SQLite via `modernc.org/sqlite`. The binary must be genuinely
  static — this is a survival tool. See `docs/adr/0002`.
- Version stamped at build time from `git describe --tags` via `ldflags -X`.
  **Never a literal in source.**
- Work on a branch and open a pull request; the maintainer merges. Merge with
  a merge commit, never a squash, so the trailers below survive.
- Scoped commit subjects (`ledger: …`, `scan: …`), and a `Changelog:` trailer on
  anything a user would notice. See `CHANGELOG.md`.
- New work carries tests. The bar is "the risky logic is covered".

## Driving it

```
make build test run release
make install            # -> ~/.local/bin, and stages a copy into the pantry
make install-timer      # SEPARATE on purpose: installing must not enrol you
make install-attach INVENTORY=…   # also separate: acts when a drive is plugged in
make uninstall          # takes back only what install placed
make dev-publish        # port 8438; board twin 6438
make changelog
make docs               # docs/inventory.md, after a change to the inventory's fields
```

`PREFIX` and `DESTDIR` are honoured; a `-dirty`
tree is refused unless `FORCE=1`, because a stamped version nobody can get back
to is worse than no stamp. See `internal/install` for the tests that hold it to
that.

### Releases

CI builds every binary anyone downloads (`.github/workflows/release.yml`):

- **Each merge to `main` that passes CI** becomes the next release candidate.
  `scripts/next-rc.sh` names it, and CI tags it, builds static linux amd64 and
  arm64 binaries stamped with the tag, and publishes a GitHub pre-release with
  `SHA256SUMS`. A merge overtaken by a newer one is left out: the newer rc
  contains it. Don't cut rc tags by hand; a branch's builds stamp as
  `<last tag>-<n>-g<sha>`.
- **A release** is a `vX.Y.Z` tag on the commit of the rc being promoted,
  pushed only when the maintainer says to promote. CI publishes it the same
  way. `CHANGELOG.md` gets its section at the same cut.

Why tagging and building are one job: `docs/design.md`, Releases.

## Current state

The open GitHub issues are the real state — not this file, which records what
was true when written.
