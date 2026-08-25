# Changelog

Keep a Changelog shape. Newest first, one section per **promoted** release.
Every entry carries an `Upgrade:` line — a missing one means the entry is not
finished, not that there is no migration.

## v0.1.0-rc1 — 2026-08-25

First release candidate. M1 runs end to end.

### Added
- `init` creates an identifiable pantry root with a `README.txt` that explains
  the shelf in plain prose to someone holding the disk with no binary.
- `sync` keeps bare git mirrors up to date. It never deletes a mirror because a
  remote vanished — at that point the mirror may be the only copy in existence.
- `scan` finds files nothing claims and records them as unreviewed, so the
  headline "unknown recoverability" figure reflects reality rather than only
  what the tool downloaded.
- `status` leads with the size of unclassified space, not the size of the
  archive, and orders items by what you would lose.
- `export` writes a self-contained static index — no server, no network, no
  code-pantry binary needed to read it.
- `list`, `discovered` and `drift`.
- Product spec, design notes and eight ADRs.

### Notes
- The curated `inventory.yaml` uses superseded field names in 17 places and pins
  roots that do not exist on this machine. Everything is read correctly and
  translated; the tool does not rewrite that file. `code-pantry drift` lists them.
- Drivers other than `git` and `raw` are legal schema values with no
  implementation. Naming one reports "not implemented in this build".

Upgrade: nothing to do — this is the first release. Running `init` against an
existing directory is non-destructive and will not overwrite a `README.txt` you
have edited.

## Unreleased
