# Changelog

Keep a Changelog shape. Newest first, one section per **promoted** release.
Every entry carries an `Upgrade:` line — a missing one means the entry is not
finished, not that there is no migration.

A release candidate never gets its own section. Work accumulates in
`## Unreleased` and that section is *renamed* when the release is promoted, so
the reader of a promotion sees one entry per version rather than one per tag.

## v0.2.0 — 2027-01-01

### Added

- `place` copies items onto the attached drives, checking every file by reading it back; `-dry-run` shows the plan, `-id` does one drive.
- The list on each drive now says which drive it is, when it was last brought up to date, and the version, folder and file names of what is on it.
- Each drive gets a README.txt at its top that says where the list of its contents is.
- `place` makes a hard mirror exact: it deletes whatever the drive's policy does not call for, without asking. `place -dry-run` lists what would go.
- Drives in mode auto are filled when they are plugged in, once `make install-attach` has been run; a notification says when each is finished.
- a drive can be set to be always connected; when it isn't, runs report an error and the desktop shows an alert

### Changed

- Building from source now needs Go 1.26 or newer. The interactive view runs on Bubble Tea v2 and looks the same.

### Fixed

- A mistyped flag gets a one-line error rather than the full usage text.
- `place` checks an item's whole shelf copy before replacing anything on a drive, and never writes outside the drive.
- place: open a medium once and trust only what was opened
- targets: tell two drives of the same name apart
- place: go by the marker as it is when the medium is opened
- `place` survives a FAT32 stick being pulled out the moment it finishes, and never replaces a drive's git mirror with a damaged one.
- place: know its own unfinished files from somebody else's
- place: leave a drive that will not flush, and put refs back after any failure
- `scan` no longer records a damaged file as the correct one. It reports files that changed, and `scan -accept <item>` records a change you made yourself.
- `place` repairs a drive's copy that `verify` has found damaged.
- sync: refuse a web page where a file was asked for
- verify checks git mirrors, which it used to skip, in the pantry and on drives
- an item whose download failed is no longer listed as held
- sync refuses a web page sent in place of a file, and keeps the copy it had
- place no longer replaces a good git mirror on a drive with one that has lost its branches and tags
- Commands no longer wait 5 seconds on a terminal that doesn't answer questions, such as a serial console.
- A misspelt value in the inventory is reported by every command, and no longer makes a hard mirror delete a drive's copy of something that can't be remade.
- A misspelt kind, class or storage_class in a drive's rule is refused, where a hard mirror could remove files over it. `target set -where` can replace a rule that can't be read.
- A drive that is plugged in no longer shows as elsewhere for a moment while another run is checking.
- The alert for a drive that should always be connected no longer stays up after it is out of date, and also appears when the pantry's records can't be read.

Upgrade: manual step, before the first `place`. The ledger also gains two columns on first start; nothing
in it changes.

1. `place` now writes to drives, where it used to print a plan. Anything that runs it to look should run
   `place -dry-run`.
2. If a drive is already set to `-mirror hard`, run `place -dry-run` first: until now nothing was ever
   removed from one.
3. Run `code-pantry targets`. It names any drive whose rule has a mistake, which is no longer filled; put
   it right with `code-pantry target set DRIVE -where '…'`. Before `make install-attach`, look there for
   drives already in mode auto.
4. A nightly scan, and commands that found nothing wrong before, can now exit with 2: a file has changed
   or `inventory.yaml` has a misspelt value.

## v0.1.0 — 2026-12-21

The first release. `v0.1.0-rc1` to `v0.1.0-rc9` led up to it; this release is
the `v0.1.0-rc9` commit.

### Added
- **Release binaries.** Every release, and every release candidate, comes with
  static linux `amd64` and `arm64` binaries built by CI, stamped with their
  version, and a `SHA256SUMS` to check them against.
- **Saying what a drive takes, and copying the plan onto it.** `target set`
  changes an existing target's policy (`-accepts`, `-where`, `-fill`, `-mode`
  and the rest; `""` clears a field), keeping its identity and asking first.
  `place` shows each item's path and notes a drive whose policy takes nothing;
  `place -paths -id <drive>` prints just the paths, for `rsync --files-from`.
  `scan` says how many inventoried items it found on each attached drive, and
  where it looked when it found none. The README documents the fields and
  operators `-where` can use, and a copy recipe that suits FAT and exFAT.
- **`forget <name>`** removes an item you have taken out of `inventory.yaml`
  from the ledger, with its recorded copies on every medium. It lists them,
  asks first, refuses an item the inventory still lists, and touches no files.
- **`review` — the promote loop as a command.** On a terminal it opens the
  interactive Review screen directly: unreviewed discoveries largest-first,
  <code>a</code> adopt (a fragment to paste, never a write), <code>i</code>
  ignore with a required reason, <code>z</code> snooze for a configurable
  period (`review.snooze_days` in settings, default 30), and <code>v</code>
  to see everything the ledger knows about the selected discovery. Through a
  pipe or under a timer it prints every ready-to-paste fragment instead —
  a review you can do over ssh and a dumb pipe.
- **The terminal view wears its phosphor.** P1 green on glass, block capitals,
  a clock in the masthead so a screen can be quoted with a time on it, `READY.`
  when the machine is idle, and a sign-off when it halts. The look TASK-31
  settled: the TUI is Phosphor-only while the web UI gets switchable skins. A
  `:` command line runs exactly what the hotkeys run — and knows three words
  older than the aesthetic, which answer quietly and start nothing.
- **Each medium's space, measured and banded.** `code-pantry devices` and the
  TUI's Media screen draw every drive as a bar — cannot be remade / keep if
  possible / safe to discard first / waiting on you / outside the pantry /
  free — with the counts that matter most beneath: items existing on **no
  other medium**, items never verified, and items last verified over six
  months ago. Capacity and free
  are what `statfs` says, never a guess; a drive in a drawer shows its
  last-known shape **with the date**, never a zero. The printed form carries
  its bands in distinct characters and no colour at all, so it survives a
  pipe, a timer log and a monochrome console.
- **The attach preview.** Enter on a medium in the TUI answers "if I plug this
  in right now, what changes?" — the removal list first, because that is the
  half an armed hard mirror carries out unattended, then what would be copied
  on, what would not fit against the medium's reserve, and free space before
  and after. Computed from the same placement resolution the real thing uses,
  so it cannot drift from what it previews. Nothing about it gates or prompts
  the mirror when it runs for real.
- `verify` re-reads what is on the shelf and checks it against the ledger,
  tiered by how badly you would miss it: an ISO you cannot download again gets
  looked at weekly, a tarball you could rebuild twice a year. `verify --deep`
  checks everything regardless. **A mismatch is never repaired** — nothing is
  re-downloaded and the recorded checksum is not overwritten, because the
  disagreement is the information. Exits 2 so a timer notices.
- `spread:` alongside `copies:`. `copies: 3` means three media, which three USB
  sticks satisfy — three copies, but one failure mode: same batch, same fire,
  same format going obsolete. `spread: [medium_kind]` says no two of them may be
  the same kind of thing, and `spread: [location]` that no two may be in the
  same place. Media declare `medium_kind` and `location` in their marker.
  Shortfalls now name the constraint — *"wants 3 distinct medium_kind, would
  have 1"* — because "buy another stick" and "burn a disc" are different fixes.
  `copies: N` on its own is unchanged.
- `target add` gained `-accepts` and `-where`, so a medium's policy can be set
  when you arm it rather than only by hand-editing its marker.
- `make install` — the suite's first one. Installs to `~/.local/bin` (override
  `PREFIX`/`DESTDIR`), refuses a `-dirty` tree unless `FORCE=1`, and **stages a
  copy of the binary into the pantry** so the shelf holds its own reader: a
  bootstrap drive should carry the register and the means to spread it again.
  `make uninstall` takes back only what it placed. `make install-timer` is a
  separate target and starts nothing — installing a tool must never quietly
  enrol the machine in a nightly job.
- **An interactive terminal view.** Running `code-pantry` with no arguments
  opens it: four panes — Shelf, Media, Review, Plan — over the one ledger. It
  can start real work (`s` scan, `y` sync, `R` replicate, `e` export) and shows
  a plan before anything acts on it. With no terminal it prints a summary
  instead, so a run from a systemd timer completes rather than hanging.
- The review loop: `a` adopt shows the YAML to paste and never writes
  `inventory.yaml`, `i` ignore asks why and won't take an empty answer, `z`
  snoozes for 30 days. Snoozed is a separate state from ignored — one is "not
  now", the other is a decision with a reason attached.
- The static index says which build of code-pantry wrote it, next to the date it
  was generated. It is read off a drive with no binary and no other machine to
  ask, so the page is the only place that answer can live.
- A marker now records `schema_version`, the code-pantry version that wrote it,
  the date the medium became a target and the date the file was last rewritten.
  A drive in a drawer always raises the same question — how old is this and what
  made it — and the file answers it with nothing else plugged in. An **older**
  code-pantry refuses a **newer** marker rather than acting on rules it cannot
  see; a newer one reads an older marker happily.
- Every attached medium now carries a readable copy of the catalogue —
  `manifests/ledger.yaml`, a self-contained `index.html` and a `README.txt`. A
  drive found in a drawer can tell you what the whole pantry holds, **including
  what is not on that drive**, which is usually the more useful half. No
  database is ever written to a medium: two copies of the truth is worse than
  one.
- Placement. A medium says what it accepts — hand-applied labels, and rules
  like `recoverability == not_recoverable_offline && size < 5G` so that
  "everything irreplaceable under 5 GB" does not mean labelling four hundred
  things. Items carry `labels`, `copies: N` and `pin: [medium-id]`, and all four
  compose. A rule that will not parse is refused when the marker is read, never
  treated as a rule that matches nothing.
- `place` prints what would be copied to each attached medium **and why** —
  which pin, which label, which rule — what an armed hard mirror would delete,
  and what asks for more copies than any medium will accept. It changes nothing;
  carrying a plan out arrives with the mirror policies.
- `status` lists per-medium shortfalls for attached media only.
- Presence is tracked per medium. `scan` now checks every attached target and
  **skips** the rest — an unplugged drive keeps everything the ledger recorded
  about it, with the date you last had it in your hand. The only thing that
  clears a copy is looking at the medium it is on and not finding it.
- `status` counts *present elsewhere* and *not held anywhere* as two separate
  figures, and says which medium holds a copy and when it was last seen.
- Media describe themselves. `.code-pantry-target` at the root of a drive
  carries its permanent identity and says what may be written to it, so the
  same stick is recognised at any mountpoint on any machine. **A medium with no
  marker is never written to** — a drive plugged in for some other reason
  cannot be filled by this tool.
- `targets` lists every medium the pantry spans, online or in a drawer, with
  when each was last seen and whether it is armed to delete. `target add` makes
  a medium part of the pantry, confirming once at configure time; `target show`
  says what a medium says about itself, or that it would be refused.
- `init` now marks the pantry's own disk too, adopting the identity already in
  its ledger rather than minting a new one.
- `-config` names the settings file, and settings resolve through one order:
  `-config`, `$CODE_PANTRY_CONFIG`, `$XDG_CONFIG_HOME/code-pantry/settings.yaml`,
  then built-in defaults. `status` prints which file is in play and which rung
  chose it. Before this there was effectively no settings file unless a flag was
  passed.
- `init` writes a settings file recording where the pantry is, so the base stops
  living only in the `-base` flag of whoever ran it. It never overwrites one.
- Several pantries: `pantries:` and `default_pantry:` in settings, selected with
  `-pantry`. `-base` stays a per-run override of the selected shelf.
- `sync` now fetches `raw` items — ISOs, release binaries, model weights, the
  bulk of what a pantry actually holds. It downloads, checksums, stores and
  retains: a file already on the shelf is kept rather than fetched again, and a
  release that has moved on leaves the previous version in place.
- `file_pattern` and `files` resolve against GitHub releases, including for an
  asset that names only a `source_repo` and borrows that repo's release. Set
  `GITHUB_TOKEN` to lift the sixty-calls-an-hour anonymous rate limit.
- Items may declare `checksum: sha256:<hex>`. It is verified after download, and
  a mismatch fails that item without failing the run. A checksum the tool cannot
  parse is an error, never a silently skipped check.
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
- Product spec, design notes and eleven ADRs.

### Fixed
- A release binary is stamped with its release version. Promoting an rc puts
  two tags on one commit, and the build used to name the rc.
- `devices` no longer reports copies that have never been verified as "not
  verified in over 6 months"; the two are counted separately.
- A failed `init` says what the pantry base is, where that came from, and how to
  choose another. The Quick start passes `-base`, which `init` writes into the
  settings file; the example inventory no longer sets roots that had no effect.
- The stanza `make stage` prints is now an item that `scan` claims and `sync`
  reports as present, instead of a sync failure on every run and a duplicate
  discovery. A raw item with no source that the pantry holds is `present`.
- The inventory header documents the raw driver's source fields and
  `checksum:`, which `sync` checks a download against.
- Renaming, regrouping or reclassifying an item no longer orphans its bytes. It
  was producing two ledger rows, a doubled space figure and a duplicate download
  from a single file, while reporting "0 inventoried items found on disk" and
  the item as present in the same breath. A declared `cid` now outranks the name
  when reconciling, and `scan` recognises bytes at a previously recorded path —
  or by checksum when the ledger has forgotten. Nothing is moved for you: the
  disagreement is reported with both paths and the `mv` commands.
- Running out of disk mid-download now names the partial file, its size, and
  both ways out, instead of passing through "no space left on device" and
  leaving you to find a fragment you did not know existed.
- A checksum recorded in the ledger is no longer erased by a later observation
  that did not compute one. `scan` skips hashing anything over its size limit, so
  the previous behaviour stripped the sums off the largest and least replaceable
  items in the pantry every time it ran.

### Notes
- A raw item is stored as a directory holding its files under their upstream
  names, so the version stays visible in the filename on a drive being read with
  no binary present. `scan` treats a claimed directory as one item rather than
  filing each of its files as a separate unreviewed discovery.
- Downloads land in a `.part` file and are renamed into place only once the whole
  body has arrived and any declared checksum matches, so a truncated file can
  never occupy an item's real path. An interrupted download resumes; a server
  that ignores the range restarts cleanly rather than appending a second copy.
- Nothing new deletes: a file already present that fails its declared checksum is
  reported loudly and left exactly where it is.
- The curated `inventory.yaml` uses superseded field names in 17 places and pins
  roots that do not exist on this machine. Everything is read correctly and
  translated; the tool does not rewrite that file. `code-pantry drift` lists them.
- Drivers other than `git` and `raw` are legal schema values with no
  implementation. Naming one reports "not implemented in this build".

Upgrade: migrates data on first start — the ledger's `targets` table gains
three columns (`capacity_bytes`, `free_bytes`, `space_seen`) for the last-known
space figures. The migration is additive and idempotent: nothing is rewritten,
dropped or reinterpreted, existing rows read as never-measured (rendered as an
absence, not an empty drive), and an older binary opening the migrated ledger
simply ignores the columns it does not know about.

Upgrade: config change — settings now resolve through one fixed order (`-config`,
`$CODE_PANTRY_CONFIG`, `$XDG_CONFIG_HOME/code-pantry/settings.yaml`, defaults).
If you were on `v0.1.0-rc1` and relied on `-base <path>` implying
`<path>/settings.yaml`, either pass `-config <path>/settings.yaml` explicitly or
move the file to `~/.config/code-pantry/settings.yaml`. `status` prints which
file is in play and which rung chose it, so you can check before trusting a run.
The ledger is unaffected and does not move; nothing migrates and nothing is
deleted.

Upgrade: config change — `make install` no longer stages a copy of the binary
into `/mnt/data/code-pantry` by default. Pass the pantry's base to keep that
copy: `make install PANTRY=/srv/pantry`. Without it, nothing is staged and
the install says so.

Coming from no install at all, there is nothing to undo: `init` against an
existing directory is non-destructive and will not overwrite a `README.txt` you
have edited. Two things happen on first use rather than at upgrade time. The
first `sync` will download the raw items your inventory already names, which
nothing has been fetching until now — check `pressure-plan`'s absence and your
free space before pointing it at a large inventory. And the first `export` or
`replicate` restamps the static index pages already on your media.
