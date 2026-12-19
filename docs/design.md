# code-pantry — design notes

Decisions with their rationale. Architectural ones are ADRs (`docs/adr/`); this
file holds the rest, plus the map of where everything lives.

## Pointers to the private notes

Meta-work lives in the private notes under [private notes], per house conventions §2:

- **`Grilling Log - code-pantry.md`** — Q1–Q14 verbatim, with the maintainer's answers and
  the consequences drawn from each. The single best source for "why is it like
  this"; read it before asking him anything.
- **`code-pantry — design brief.html`** — the illustrated walkthrough of how the
  app works.
- **`Personas/Persona - the maintainer (pantry keeper).md`** — a persona
  walkthrough run 2026-08-28 against the spec before M1 completion; four modes
  (curator, emergency operator, static-export reader, pressure-tester) with
  spec gaps flagged in the maintainer comment slots (attach-trigger mechanism,
  requires/provides entry path, whether the static export bakes in a
  pressure-plan ranking).
- **`Design History/`** — where the app came from, and none of it authoritative.
  `initial-spec.md` and `initial-spec-addition.md` are the original brief, still
  written as `repo-cache` with the superseded single `class:` axis.
  `thoughts/unknown-assets-thoughts.md` and `thoughts/package-managers.md` are
  The maintainer's own working notes, marked **non-authoritative** — ChatGPT output he
  found sensible — and adopted only where the grilling log says they were
  adopted. ADR-0002, ADR-0003 and ADR-0005 came out of those two.

- **`Gotchas/Gotchas and Blind Spots - code-pantry.md`** — what a reasonable
  person assumes about this app and is wrong about, written down as it bites.
  Opened 2026-09-12.
- **`Inbox/`** — reports sibling apps have raised against code-pantry. Three so
  far, all triaged. Find untriaged ones with
  `grep -rl '^status: open'` over that directory.
- **`backlog/`** — the task backlog itself, since 2026-09-12. `<repo>/backlog`
  is a committed symlink to it, so every `backlog` command still runs from the
  repo root.

The first four moved out of the repo on 2026-08-29 by the test in house conventions §2:
would a fresh agent need this open to write the next commit? No — what still
binds from them is in `spec.md` and the ADRs, which is where a build session
reads. Cite them by their private notes path if you need to; do not copy them back.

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

**The ledger does not move.** The three content roots are relocatable — pointing
critical assets at a portable drive is a config change, not a data-model change.
`manifests/` is not, and `Roots.Resolve` disregards a `manifests:` root pinned in
the inventory rather than obeying it, reporting a note when it does. ADR-0002 put
the ledger beside the content so that whoever is *holding the disk* can read what
is on it with no binary and no other machine; a relocated ledger makes the disk
mute, and mute on the day of an outage is the failure the tool exists to avoid.

## Installing, and why the pantry holds its own reader

`make install` puts the stamped binary in `~/.local/bin` (override with `PREFIX`
or `DESTDIR`) and then **stages a second copy into the pantry** under
`critical-assets/code-pantry/`.

The staging is the interesting half, and the argument for it is the maintainer's rather
than ours. The weak version is "the binary died with the machine". The strong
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

Three properties the convention keeps, since seven other repos will copy it:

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

## Deliberate deviations from house conventions

*Per "deviating is fine; deviating silently is not".*

- **`/project-init` was not used**, though it was requested. [[Fable Blitz Plan]]
  records it dying on Virtella (2026-07-08) and says explicitly: *"Skip
  `/project-init` entirely — don't debug it, don't retry it."* Its constituent
  steps were run directly via the recipe that note documents as having worked.
  `.specify/` is created separately for `/sdd`.
- **Bare AIIDs in task files, until the slug exists.** house conventions §2 wants
  a cross-repo blocker written qualified — `CODEPANTRY:AIID11`, never a bare
  `AIID11`. The qualified form cannot resolve yet: SimpleMeeting prod is v0.6.0
  and its series carry no slug, so writing it down today would produce a
  citation nothing can look up. TASK-36 holds the adoption, gated on the seam
  reaching prod, and says to confirm each mapping through the record's
  `raisedIn` before rewriting any ref. The reasoning is in the private notes inbox
  report *"your AIID citations do not resolve"* (2026-08-30, refused on its
  central claim: the citations resolve on prod, the verifier read dev).
- **Three commits carry `Changelog:` trailers git never parsed.** `f375cc2`,
  `f7f6fc2` and `911a3eb` put the trailer block a blank line above
  `Co-Authored-By`, which house conventions §6 warns about — git reads only the
  last paragraph, so `make changelog` cannot see them. Their material was
  written into `CHANGELOG.md` by hand and is present under Added and Fixed, so
  nothing is lost. The messages are **not** being rewritten: all three are on
  `origin/main`, and a history rewrite to recover lines already transcribed
  would cost a force-push. `make changelog` warns about them on every run, and
  the audit row clears by itself when v0.1.0 is promoted and the range moves
  past them.
  The same three will be missing from the generated notes of the first
  release (release.yml builds them from trailers); `CHANGELOG.md` is the
  complete record for v0.1.0.
- **The release flow, without the release App.** house conventions §4 cuts an
  rc on every merge to `main` that passes CI, and moving a repo onto that
  flow normally means surfactor's `rc-tag.yml` plus the `twinvigil-release`
  GitHub App: a tag pushed with `GITHUB_TOKEN` starts no workflow, and
  surfactor's rc tag has to start its rc deploy. code-pantry deploys nothing,
  so the job that names and pushes the rc tag (`scripts/next-rc.sh`) is the
  same job that builds the static linux amd64/arm64 binaries and publishes the
  pre-release (`.github/workflows/release.yml`), and `GITHUB_TOKEN` is enough.
  A release (`vX.Y.Z`) is still tagged by a person or a session on the rc's
  commit and pushed from outside CI, which does start the workflow. The maintainer,
  2026-12-19: *"rc tags only being after merge to main … mainly what I want is
  CI to auto build release binaries for linux on arm and amd64 at least."*
  house conventions has no rule yet for release binaries of an app that
  deploys nowhere; this is the first.
- **Nothing else.** code-pantry is a full suite citizen: dev port 8438, version
  stamp, `make dev-publish`, changelog, milestones, and (since 2026-09-12) its
  backlog in the private notes behind a committed symlink.

## Why not headless

It would have been the easy call — a CLI that syncs files looks headless. The maintainer's
Q2 answer was "cli, static html index, and browsable web ui", all three, and the
reason holds up: during an outage the question "what do I have?" needs answering
from a phone on the LAN, not only from the terminal of the machine holding the
disk. So house conventions §1 and §3 apply in full, and code-pantry takes port
**8438** (board twin **6438**).

The three surfaces are three renderers over one ledger, not three code paths. The
static HTML export is the survival surface and has the hardest constraint: it must
be self-contained and readable with no binary present.

## Naming

The spec's working name was `repo-cache`. It is wrong twice over — the tool is not
a cache (a cache is disposable; this is the opposite), and it holds much more than
repos. `code-pantry` everywhere, in the binary name too.

## Open, deliberately

- **Drivers beyond `git` and `raw`** — deferred by the maintainer at Q13. ADR-0005 makes
  them additive.
- **Two-way ITApp sync** — designed (ADR-0007), unbuilt, and blocked on a format
  suggestion requested via `itapp/docs/inbox/`.
- **GitHub starred-repo discovery** — in the original spec, deferred to M5. It is a
  discovery source, and the discovery pipeline (ADR-0003) has to exist first.
