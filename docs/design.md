# code-pantry — design notes

Decisions with their rationale. Architectural ones are ADRs (`docs/adr/`); this
file holds the rest.

## Architecture at a glance

```
cmd/code-pantry          CLI entry, version stamp
internal/model           item, target, enums, cid
internal/config          settings.yaml, inventory.yaml, discovered — loaders only
internal/ledger          SQLite store + plain-text mirror (ADR-0002)
internal/digest          the one rule for "what is this item's sha256"
internal/scan            walk, hash, detect, correlate, classify
internal/drivers         the shared Result the CLI prints
internal/drivers/git     mirror clone / remote update
internal/drivers/raw     download, checksum, retain
internal/render          terminal, static HTML, web UI
```

The dependency direction is one-way: `render` and `drivers` depend on `model` and
`ledger`; nothing depends on `render`. `config` **only loads** — it has no writer
for `inventory.yaml`, by construction, so ADR-0003's rule cannot be violated by
accident.

## A raw item is a directory, and it has one checksum

Two decisions the `raw` driver forced, recorded here because the next session to
touch `verify` or `place` will otherwise settle them differently.

**A raw item's `RelPath` is a directory holding its files under their upstream
names.** It cannot be a file: `RelPath` is computed from the inventory alone, and
the name of the thing a `file_pattern` will match is not knowable without asking
GitHub what this week's release is called. Making the directory the unit is also
what keeps `ventoy-1.1.17-linux.tar.gz` legible on the drive — the version in the
filename is how someone reading it with no binary knows which Ventoy they hold.
A single-file item is not a special case; it is a directory with one file in it.

The consequence is in `scan`: a claimed directory is **one** row. Without that,
every asset of a five-file item files itself as a separate unreviewed discovery
while the item it belongs to reads as absent.

**One item, one sha256, by a rule both the driver and the scanner call.** The
driver computes a digest as it downloads; a later scan recomputes it from disk.
Two rules would mean every scan after a sync rewrote the ledger with a different
checksum for a file nobody touched — the tool reporting corruption it invented.
So `internal/digest` holds the rule and has exactly two callers:

- **one file → that file's own sha256**, untouched. This is the number a curator
  can check by eye against the `SHA256SUMS` upstream publishes, and wrapping it
  in a manifest hash would make the only number anyone verifies by hand
  unverifiable.
- **several files → the sha256 of a sorted `<sum>  <name>` manifest**, so the
  digest does not depend on what order a filesystem returns directory entries in.
- **no files → empty**, not the digest of the empty manifest, which would make
  "nothing here" look like something that had been checked.

A digest is only reported when every file was accounted for on that run. The
honest alternative — re-hashing the directory to be sure — reads every byte of
the pantry on every sync, which for this archive means terabytes to confirm a
number that has not changed. When the driver has nothing to say, it says nothing,
and `RecordPresence` keeps the checksum it already had rather than blanking it.
That last point is load-bearing: `scan` declines to hash anything over
`hash_limit_bytes`, so treating "I did not look" as "there is no checksum" would
strip the sums off precisely the largest and least replaceable items.

## Where settings come from, and what cannot move

Settings resolve in one order and one order only:

```
-config <path>   →   $CODE_PANTRY_CONFIG   →   $XDG_CONFIG_HOME/code-pantry/settings.yaml   →   built-in defaults
```

The ladder is about **precedence, not presence**. It does not fall through to
the next rung because a file is missing — an explicit `-config` pointing at a
typo must not silently pick up somebody else's settings. A missing file at the
chosen rung means defaults, which is a normal state: the tool has to work before
anyone has configured it.

`status` prints the resolved path and the rung that chose it. That line exists
because "which config file is actually in play" is the question behind most of an
afternoon lost to a setting that appeared not to take effect.

**Two files, two rules.** `settings.yaml` is preferences about behaviour and the
tool *does* write it — `init` creates one recording the pantry base, and refuses
to overwrite an existing one, because it may have been hand-edited.
`inventory.yaml` is the decision record and the tool never writes it (ADR-0003).
A test in `internal/config` enforces the difference structurally: only
`settings.go` may reach a YAML encoder, and only for a `Settings`.

**Several pantries, one at a time.** `pantries:` names shelves; `default_pantry:`
says which is used without `-pantry`. Top-level `base:` is the single-pantry
shorthand and is refused alongside `pantries:`, so precedence is never a puzzle.
With several configured and no default, the tool asks rather than guesses:
picking alphabetically would mean the shelf you write to changes the day you add
one. `-base` remains a per-run override *of the selected pantry*, so
`-pantry go-bag -base /tmp/x` means "that pantry, temporarily over there".

**A misspelt value doesn't stop the run.** It is set aside as it is read
(`internal/model/mistake.go`), counts as not given, and is reported last by every
command, which then exits with 2. Refusing the file would be simpler, and would
stop `place` over a typing mistake on the day it is needed. A misspelt field *name*
does refuse the file, because there is no telling what it was meant to say.

The one thing that does stop is removal from a hard mirror, from every one of them
and not only for the item concerned. A drive that takes `recoverability ==
not_recoverable_offline` stops taking an item when one letter of that is missing,
and the item's copy then looks like something to delete.

**The ledger does not move.** The three content roots are relocatable — pointing
critical assets at a portable drive is a config change, not a data-model change.
`manifests/` is not, and `Roots.Resolve` disregards a `manifests:` root pinned in
the inventory rather than obeying it, reporting a note when it does. ADR-0002 put
the ledger beside the content so that whoever is *holding the disk* can read what
is on it with no binary and no other machine; a relocated ledger makes the disk
mute, and mute on the day of an outage is the failure the tool exists to avoid.

## Copying onto a medium

`place` is `internal/app/carry.go` (which items, which media) over
`internal/app/copy.go` (one item, one medium). What is not obvious from reading
it:

- **Writes go through an `os.Root` opened on the medium.** A link on a stick
  cannot lead a write elsewhere, and if the drive is pulled out the writes fail
  rather than landing in the empty mountpoint on the system disk.
  The catalogue goes the same way. Temporary files are always new ones: opening
  whatever already has that name would follow a link.
- **The kernel's cached copy is dropped before reading back.** Without that, the
  read-back compares memory with memory and passes on a stick that kept nothing.
- **A git mirror is not just its files.** Its empty `refs/` has to be copied or
  git does not see a repository. And when the pantry's copy packs its refs, the
  loose ref left on the medium outranks the packed one, so the copy would show an
  old commit while holding the new one. `place` rewrites the leftover ref. It runs
  no git command on the medium, because a repository's own config can name
  programs for git to run, and a stick has been in other people's machines.
- **Small files are written sixteen at a time.** Desktops mount FAT with `flush`,
  which costs a tenth of a second for every file closed. Measured on a mirror of
  928 files: over 80 seconds one at a time, 7 seconds sixteen at a time.
- **Size and date decide what to look at, content decides what to do.** A file
  whose date differs is read on both sides, so a hand copy is recognised rather
  than written again.

## Removing from a hard mirror

`internal/app/mirror.go` is the one place in the program that removes data.

- **It works out what stays, and the rest is extra.** The other way round, a file
  nobody had recorded would be missed, or removed without having been listed. The
  dry run, the preview and `place` share one function, `lookAtMirror`.
- **Copy, remove, then retry what did not fit.** Removing first would leave a drive
  pulled out early with less than it came with.
- **Names are matched by what they are, not how they are spelled.** FAT ignores
  case and drops a trailing dot, and a Mac writes é as two characters. A wanted
  file the drive lists under another spelling is found by comparing inodes. If
  that fails, nothing on the drive is removed.
- **A wanted item's old files go only if the pantry's copy is sound.** Its checksum
  is checked first, or `git fsck` for a mirror. Otherwise a file the pantry had
  lost would look like an old version of itself.
- **The marker is read again before every removal,** so a drive that is swapped,
  pulled or disarmed part way stops it.
- **Removals go through the medium's `os.Root`,** which no link or `..` leads out
  of. Mount points come from `/proc/self/mountinfo`, because a bind mount has the
  same device number as the folder around it.
- **None of this is a confirmation.** Each refusal is a state in which the answer
  would be wrong, and none can be answered at the prompt (ADR-0008).

## Installing, and why the pantry holds its own reader

`make install` puts the stamped binary in `~/.local/bin` (override with `PREFIX`
or `DESTDIR`) and then **stages a second copy into the pantry** under
`critical-assets/code-pantry/`.

The staging is the interesting half, and the argument for it is the
maintainer's. The weak version is "the binary died with the machine". The strong
one, which is the recorded reason:

> part of a full bootstrap (e.g. from a bootstrap drive, after full loss of all
> other devices) would naturally include wanting to keep a register of critical
> items and propagate again

A bootstrap drive should carry the register *and the means to spread it again*.
That is why the staged copy is `critical-assets` and `not_recoverable_offline`:
a static Go binary is not something an offline machine with no toolchain can
make again.

Staging copies bytes and **prints a YAML fragment to paste**. It does not touch
`inventory.yaml` — ADR-0003 holds here as everywhere, and the surface that
stages the tool's own binary is the one most tempted to make an exception.

Three properties it keeps:

- **No sudo by default.** `~/.local/bin`, not `/usr/local/bin`.
- **A `-dirty` tree is refused** unless `FORCE=1`. The version is stamped from
  `git describe` so an installed binary can say what it is; one that names a
  build nobody can get back to is worse than no stamp at all.
- **`install-timer` is a separate target.** Installing a tool must never quietly
  enrol the machine in a nightly job, and it writes the units without starting
  them — enrolling is a second, explicit act. `spec.md` §12 keeps scheduling with
  the OS for the same reason ADR-0009 keeps attach detection there.

`make uninstall` removes only what `install` placed. The staged copy stays: it is
pantry content, and the one code path in this program that removes pantry content
is an armed hard mirror.

## Releases: tagging and building are one job

Every merge to `main` that passes CI becomes the next release candidate, so
the newest rc is always `main`, and an rc only ever exists after a merge. The
job that names the rc (`scripts/next-rc.sh`) is the same job that tags it,
builds the static linux amd64/arm64 binaries, checks they carry the tag, and
publishes the pre-release (`.github/workflows/release.yml`).

When merges come close together, a newer one cancels the tests of the one before
it, which then gets no rc of its own: the newer rc contains it, and its notes,
which count from the last release, list it. Publishing is never cancelled, since
stopping between pushing the tag and creating the release would leave a tag with
no binaries. Release tags queue apart from `main`, so a merge can't cancel one.

It is one job because a tag pushed with the workflow's own `GITHUB_TOKEN`
starts no further workflow. A project that deploys an rc somewhere needs a
separate credential so its tag can trigger the deploy; code-pantry deploys
nothing, so nothing has to be triggered and `GITHUB_TOKEN` is enough. A release
(`vX.Y.Z`) is tagged on the commit of the rc being promoted and pushed from
outside CI, which does start the workflow.

## Three commits whose trailers git never parsed

`f375cc2`, `f7f6fc2` and `911a3eb` put their `Changelog:` trailers a blank line
above the last paragraph, and git reads trailers only from the last paragraph,
so `make changelog` cannot see them. Their material was written into
`CHANGELOG.md` by hand, so nothing is lost; they will be missing from the
generated notes of v0.1.0, for which `CHANGELOG.md` is the complete record.

## Why not headless

It would have been the easy call — a CLI that syncs files looks headless. The
Q2 answer was "cli, static html index, and browsable web ui", all three, and the
reason holds up: during an outage the question "what do I have?" needs answering
from a phone on the LAN, not only from the terminal of the machine holding the
disk. So every surface says which build it is, and `make dev-publish` serves a
development build on port **8438**.

The three surfaces are three renderers over one ledger, not three code paths. The
static HTML export is the survival surface and has the hardest constraint: it must
be self-contained and readable with no binary present.

## Naming

The spec's working name was `repo-cache`. It is wrong twice over — the tool is not
a cache (a cache is disposable; this is the opposite), and it holds much more than
repos. `code-pantry` everywhere, in the binary name too.

## Open, deliberately

- **Drivers beyond `git` and `raw`** — deferred at Q13. ADR-0005 makes
  them additive.
- **Two-way ITApp sync** — designed (ADR-0007), unbuilt, and waiting on an
  export format agreed with ITApp.
- **GitHub starred-repo discovery** — in the original spec, deferred to M5. It is a
  discovery source, and the discovery pipeline (ADR-0003) has to exist first.
