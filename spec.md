# code-pantry — product spec

*Status: v1 spec, written 2026-08-25 from a fourteen-question design interview
(Q1–Q14, cited below by number). Source of truth for what this app is.
Decisions with rationale live in `docs/design.md`; architectural decisions in
`docs/adr/`.*

---

## 1. What it is

**code-pantry is an offline readiness inventory.** It answers, at any moment and
without a network:

> **What software do I actually have on hand, where is each copy, and which of it
> could I never make again?**

It keeps a local shelf of the software you would want during an extended internet
outage — source repos, release binaries, ISOs, container images, model weights,
knowledge archives, docs — and it keeps a **ledger** of that shelf: what is
present, on which physical medium, verified against which checksum, and how
replaceable it is.

Boring and reliable on purpose. A pantry, not a sync daemon.

### The one-line framing

> **code-pantry is the machine-facing equivalent of ubervent.** *(Q4)*

ubervent inventories things in boxes, verified by a person scanning a QR code.
code-pantry inventories bytes on media, verified by sha256, with no human in the
loop. Same instinct, different substrate.

### Why it is not just a downloader

A downloader knows what it fetched. It does not know:

- that the 4.7 GB file someone dropped on the disk is a Wikipedia ZIM;
- that `app-install` staged a vendor binary here last Tuesday;
- that you marked opentofu "buildable from cached source" but never cached a Go
  toolchain, so that claim is false;
- that your only copy of the Proxmox ISO is on a drive that has been unplugged
  since 11 August.

Those are the questions that matter on the day the internet stops. **The ledger is
the product; fetching is one of the ways rows get filled.**

---

## 2. The two axes that make it more than a file list

Every item carries two **independent** classifications. This is the idea the whole
app is built to serve.

### `recoverability` — could you make this again with what you have offline?

| Value | Means |
|---|---|
| `fully_recoverable_offline` | Rebuildable from what is already cached. Safe to discard first. |
| `recoverable_with_cached_toolchain` | Rebuildable *if* the compiler/deps cache is also present. |
| `source_available_but_not_verified` | Source is here; building it is unproven. |
| `not_recoverable_offline` | **No rebuild path. If upstream vanishes it is gone.** Protect. |
| `unknown` | Investigate before relying on it. |

These five names are **a public interface**, not an internal enum: the `app-install`
skill's `record-app.sh` validates against them by name today.

A value that is none of the five counts as `unknown` and is reported by every
command that reads the inventory. While any such mistake stands, nothing is removed
from a hard mirror.

### `bootstrap_role` — how badly do you need it to get a machine running at all?

`essential` · `useful` · `optional`

The axes are independent because **something can be perfectly rebuildable and still
essential** — rebuilding it requires a working machine you do not have yet. Go is
the worked example: you can build the compiler from source, eventually, on a
machine that already has a compiler.

### The decision rule

```
not_recoverable_offline    → protect
fully_recoverable_offline  → safe to discard under pressure
unknown                    → investigate before relying on it
```

---

## 3. The four files, and which question each answers

The single most important structural decision. Four artifacts, four distinct
questions, and **the tool never writes to the one you curate**.

```
                    DISCOVERY  (scan)
                        │
                        ▼
          inventory.discovered.yaml   "What exists that I haven't classified?"
                        │             generated · disposable · tool may replace
              user reviews / promotes
                        │
                        ▼
                inventory.yaml        "What have I decided is important, and why?"
                        │             curated INTENT · TOOL NEVER WRITES IT
                        ▼
              ledger.db + ledger.yaml "What is actually present, where, what
                        │              checksum, is it healthy?"
                        │             resolved FACT · generated
                        ▼
                 pressure report
```

Plus a fourth, orthogonal to the flow:

```
                  settings.yaml       "How should the tool behave?"
                                      preferences · hand-edited · never derived
```

Preferences are deliberately **not** in `inventory.yaml`: intent about *content*
and preferences about *behaviour* change on different schedules and for different
reasons.

### Why the tool never writes `inventory.yaml`

It is a strategic decision record with reasons in it. A tool that rewrites it will
eventually reformat, reorder or lose a comment explaining why something matters —
and that comment is the most valuable thing in the file. `review` **emits a YAML
fragment for you to paste.** *(Q7)*

> The tool can discover reality without pretending it understands your strategic
> decision about that file.

---

## 4. The item model

Every item — repo or asset, curated or discovered — is one record.

```yaml
cid: 01JQ8ZK3M7NPQR4STVWXYZ0123     # ULID, globally unique, stable forever
name: proxmox-ve-iso
kind: iso                            # WHAT it is
driver: raw                          # HOW it is obtained

source:
  url: https://enterprise.proxmox.com/iso/proxmox-ve.iso

storage_class: critical_assets
priority: critical
bootstrap_role: essential
recoverability: not_recoverable_offline

labels: [bootstrap, critical-doc]
copies: 2
pin: [flashusb-a]

requires: []
provides: []

checksum: sha256:…
size_bytes: 1503238553
classification: managed              # managed | unreviewed | ignored
notes: "Needed to rebuild the virtualisation host."
```

### `kind` × `driver` — two axes, not one *(Q13)*

| `kind` — what it **is** | `driver` — how it is **obtained** |
|---|---|
| `source` · `package-set` · `runtime` · `image-set` · `release` · `iso` · `model` · `dataset` · `documentation` · `archive` · `file` | `git` · `raw` · `apt` · `pip` · `npm` · `pnpm` · `go` · `cargo` · `oci` |

`apt`/`pip`/`npm` are **not item kinds**. Go proves it: Go *modules* are
`driver: go`; the Go *compiler* is `kind: runtime, driver: raw`. One axis cannot
express both.

**v1 implements `git` and `raw` only.** Every other driver is additive against a
schema that already has the slot. `raw` — download, checksum, store, verify,
retain — covers a surprising amount.

### `cid` — configuration id

A ULID on **every** resource, items and targets alike. Stable for the life of the
thing, independent of name, path or medium. It is what makes an item still
identifiable after it is renamed, moved between drives, or exported to another
system. *(Q12)*

---

## 5. Targets: the pantry spans media, not a disk

A **target** is a physical medium. Most of them are unplugged most of the time.
This is why the ledger is not "what is on this disk".

### Identification: the medium describes itself *(Q5)*

A marker file at the root of every target:

```yaml
# /media/user/UNTITLED/.code-pantry-target
schema_version: 1
cid: 01JQ8ZM4P8QRST5UVWXYZ0124
id: flashusb-a
label: "blue Sandisk 128G"
created: 2026-08-25          # became a target; never changes
updated: 2026-08-30          # last time this file was rewritten
written_by: v0.2.0-rc1       # the build that rewrote it
capacity_hint: 128G

accepts:
  labels: [critical-doc, bootstrap]
  where: recoverability == not_recoverable_offline && size < 5G

role: replica       # pantry | replica   (only one medium is the pantry)
manifest_scope: global  # global | local

medium_kind: usb    # usb | hdd | ssd | optical | tape | paper | network | other
location: go-bag    # free text — where this normally lives

mode: auto          # auto | prompt | manual | report | frozen
fill: mirror        # policy | top-up | mirror
mirror_policy: hard # soft | hard   (only when fill: mirror)
reserve: 8G
```

Mount path is irrelevant. Plug it into any machine, at any path — the marker says
what it is. A human who finds it in a drawer can read it.

**The marker says how old it is and what made it.** `created` is when the medium
became a target and never changes; `updated` and `written_by` are refreshed on
every rewrite. A drive in a drawer always raises the same question — how old is
this, and how much should I trust its policy fields — and the file answers it
without anything else being plugged in.

**A marker outlives the binary that wrote it**, which is why `schema_version` is
there. A newer code-pantry reads an older marker happily. An **older one refuses
a newer marker** rather than acting on it, because these fields decide what may
be deleted and a future field this build cannot see would be silently ignored.
Refusing is the only safe response to a file you can tell you do not fully
understand.

**A medium with no marker is refused for writes.** That is the safety property: a
drive plugged in for some other reason can never be filled by code-pantry.

### Placement: labels *and* rules *(Q10)*

Targets declare what they `accept` — hand-applied `labels`, and `where` rules over
item fields. Items carry `labels`, `copies: N` ("keep in 3 places") and
`pin: [target-id]` ("and specifically here"). All four compose; pinning to a named
target is the degenerate case of a rule.

Hand-labelling expresses *"this specific document is critical"*. Rules express
*"everything not_recoverable_offline under 5 GB"* without labelling four hundred
things.

**The `where` language is deliberately tiny.** Comparisons (`==`, `!=`, `<`,
`<=`, `>`, `>=`) over a closed set of fields — `recoverability`,
`bootstrap_role`, `kind`, `class`, `storage_class`, `size`, `name`, `group`, `priority`,
`labels` — joined with `&&`, `||`, `!` and parentheses, plus
`"label" in labels`. Sizes take suffixes: `5G`, `100M`, `8 GiB`.
`recoverability` and `bootstrap_role` compare by **severity, not spelling**, so
`recoverability >= source_available_but_not_verified` means "this or worse".

Anything the language cannot express is a label. That is the trade, and it is
deliberate: this is a file a stranger may have to read off a drive.

**A rule that will not parse is an error when the marker is read**, not a rule
that matches nothing. Silently matching nothing would leave a medium looking
configured and discovered empty on the day it was needed. An unknown field name
and a value the field can never have, such as `kind == isoo` or `size < big`, are
refused for the same reason. A drive that already has such a rule is not written
to, and nothing is removed from it, until `target set -where` replaces the rule.

**`copies: N` is a minimum that is checked, not a chooser.** An item goes to
every medium whose policy accepts it plus every medium it is pinned to; if that
comes to fewer than `N`, the plan reports a shortfall rather than picking media
on the item's behalf. Choosing would mean the same item landing somewhere
different each run as drives came and went — not something anyone could reason
about on the day it mattered.

### A count and a spread are two different things *(2026-08-30)*

> A person might want 3 different *medium types* — paper, usb, CD. Another
> person might just want 3 copies irrespective of medium (3x different usbs
> would be fine for them).

Both are legitimate and `copies: 3` alone cannot mean both, so it means the
first thing only: **three targets**. Three USB sticks satisfy it — and they are
three copies and *one* failure mode, because they die of the same batch, the
same fire and the same format going obsolete.

`spread:` is how you ask for the other thing:

```yaml
  - name: wedding-photos
    copies: 3
    spread: [medium_kind]     # no two of the three may be the same kind of thing
```

Legal spread fields are `medium_kind` and `location`, both declared in the
medium's own marker. The shortfall then names the **constraint**, not just a
number — *"wants 3 distinct medium_kind, would have 1"* — because "buy another
stick" and "burn a disc" are different fixes and a bare count cannot tell you
which one you need.

**The default is unchanged.** `copies: 3` with no `spread` behaves exactly as it
did: someone who writes `3` and stops means three copies. The spread is the
thing you discover you wanted after the fire, and it is available when you do.

A medium that records no `location` counts as **unknown**, not as sharing a
location with every other silent one — inventing a failure nobody has would be
as bad as missing one they do.

`code-pantry place` copies that onto each attached medium, reading every file
back before it counts. `place -dry-run` prints the plan instead: what would be
copied and **why** (which pin, which label, which rule), what would not fit, what
would be removed on a medium armed as a hard mirror, and what asks for more
copies than any medium will accept.

### Modes: two axes, again *(Q9)*

| `mode` — **when** it may write | | `fill` — **how much** |
|---|---|---|
| `auto` | on attach, satisfy policy unasked | `policy` — exactly what matches |
| `prompt` | on attach, show the deficit and the command that fills it | `top-up` — policy, then best-ranked extras until full |
| `manual` | only when you run `place` | `mirror` — exactly the match, nothing else |
| `report` | never writes; prints the rsync commands | |
| `frozen` | read-only; verify only | |

`mirror` has two policies:

- **soft** — extras are flagged, never removed.
- **hard** — extras are deleted, silently.

An extra is anything on the medium that its policy does not call for, whether or
not the ledger has ever seen it, and old versions inside an item that stays. The
marker, `manifests/` and the folders operating systems make for themselves are
never extras.

A mirror that cannot tell what is extra removes nothing, and says so. "Nothing to
remove" and "cannot tell" are never the same output. The pantry's own loss is not
an instruction: where its copy of an item is missing, damaged or changed since it
was recorded, the medium keeps what it has of that item.

### The arming principle *(Q9 — a load-bearing requirement)*

> **The confirmation happens when you configure the medium, not when you use it.**

`mode: auto` + `fill: mirror` + `mirror_policy: hard` is destructive and
unattended **by design**. It is safe only because arming it is a deliberate act,
performed calmly, recorded in the medium's own marker file.

At use time there is a progress bar and **nothing else**. No "are you sure". No
"we detected extra files, what do?". No summary to acknowledge. The maintainer's scenario
is the specification:

> maybe I'm in an emergency and have no time to wait or think and just need to
> plug it in, have a progress bar come up "mirroring…" and quickly remove it and
> get out once the progress bar completes.

**Any confirmation added at use time is a bug.** It defeats the requirement the
mode exists to serve.

### Every medium carries the ledger, as a snapshot *(ADR-0011)*

`role` splits the media in two. **One medium is the `pantry`** — it holds
`ledger.db`, and it is the only writable truth. **Every other medium is a
`replica`**: bytes, plus a `manifests/` directory holding `ledger.yaml`,
`index.html` and `README.txt`. A database is never copied to a replica, because a
second openable copy of the truth is an invitation to write to it.

Each snapshot is headed with source machine, timestamp and generation, and marked
`SNAPSHOT — NOT AUTHORITATIVE` in plain words for whoever finds it.

`manifest_scope` defaults to **`global`**: a replica describes the whole pantry,
not only what is on it. The value of carrying a ledger is knowing what you do
*not* have with you.

`manifests/` is **exempt from mirror pruning at every `mirror_policy`**. Without
that exemption a hard mirror deletes the manifests it has just written, every
run.

A replica's `index.html` is written for whoever is holding the medium, not for
the pantry's keeper. It opens with this medium: which one it is, when `place`
last left nothing missing on it, what was meant for it and is not there, and each
item's version, folder and file names. The date a list was written is not the
date a medium was filled, and only the second one says whether it is stale.

### Absent ≠ missing

An offline target's items are `PRESENT-ELSEWHERE`, with a last-seen date and the
medium's label — never `MISSING`. Only a medium that is **online and lacking the
file** produces a real deficit.

A medium can be set to be **always connected**. Then its own absence is an error,
reported by every run that looks at the media and by an alert on screen. That is
about the medium: its items are still `PRESENT-ELSEWHERE`, and it still has no
deficits (`docs/adr/0012`).

---

## 6. Discovery: unknown commitments of disk space

`scan` walks every online root. For anything not already known it computes size and
sha256, detects what it appears to be, correlates it against known repos and
releases, and writes it to `inventory.discovered.yaml` as
`classification: unreviewed` with a **`suggested:`** block kept strictly separate
from the real fields.

It never moves or deletes anything.

`review` is an interactive promote loop — **[A]dopt / [I]gnore / [S]nooze /
[V]iew** — and *adopt emits YAML to paste*, it does not edit `inventory.yaml`.

`ignored` is a first-class third state, or you get nagged forever about things you
deliberately do not care about. Ignore rules match by path (`recursive: true`) or
by `sha256`, and **each carries a `reason`**. Ignored files stay known, just
unflagged.

**A scan is not a decision.** It never replaces a recorded checksum with whatever
it finds: that would make a damaged file the correct one, and `place` would then
carry it onto the media that exist to survive it. A checksum moves on when the
recorded files are provably still there with others added, when the new one is the
one declared in the inventory, or when a person says `scan -accept <item>`.

> `scan` should not merely find files. It should identify **unknown commitments of
> disk space**. *(Q7)*

### The headline number

`status` leads with the total size of `unknown` recoverability — not the total size
of the archive.

> If you suddenly have to reduce the archive by 2 TB, you immediately know which
> assets require investigation before you start deleting things.

---

## 7. The claim audit: your classification is a claim, not a fact

The sharpest idea in the spec. Items declare `requires:` and `provides:` as
abstract capabilities. The audit is a solver over the ledger: **can every
requirement actually be met by something present?**

```
opentofu-linux-amd64
  claimed:  buildable_from_cached_source
  verdict:  buildable_if_toolchain_available   ↓
  unmet:    go>=1.25
```

### Behaviour is a preference *(Q8)*

| `audit.mode` | Effect |
|---|---|
| `report` **(default)** | Disagreements reported loudly. Your claim stands. |
| `downgrade` | The pessimistic verdict wins for planning, *and* is reported. |

| `audit.on_unmet_requirement` | Effect |
|---|---|
| `ignore` | Note it only. |
| `register` **(default)** | Add the missing thing to the wanted list. |
| `fetch` | Resolve and fetch it on the next sync. *(needs drivers — deferred)* |

| `placement.include_dependencies` | Effect |
|---|---|
| `false` **(default)** | Placing an item places that item. |
| `true` | Placing an item pulls its requirements onto the same target. |

**Why the default is `report`, not `downgrade`:** silently overriding a human's
considered judgement is how a tool stops being trusted. You opt into letting it
argue back.

**Why `downgrade` matters anyway:** `pressure-plan` consumes the *verdict*, so
with it on, the tool will never tell you a binary is safe to delete on the
strength of a build you cannot actually perform.

---

## 8. Space pressure: the reason any of this exists

```
$ code-pantry pressure-plan --target-free 500G
```

Ranks every item by `recoverability` × `bootstrap_role` × `priority` and produces
an ordered, machine-readable plan:

```
SAFE TO DELETE FIRST     fully_recoverable_offline, rebuildable binaries,
                         duplicate image tarballs, old patch versions
KEEP IF POSSIBLE         latest known-good binaries, package caches
DO NOT DELETE            not_recoverable_offline — ISOs, model weights, ZIM
                         files, maps, firmware, offline doc collections
INVESTIGATE FIRST        unknown recoverability, sorted by size descending
```

It **prints a plan; it does not delete.** Execution is a separate, explicit act.

---

## 9. Surfaces

**Three renderers over one ledger, plus one interactive surface** *(Q2)*.
code-pantry is **not headless**: every surface says which build it is (the
version stamp), and `make dev-publish` serves a development build on port
**8438**.

| Surface | Command | Role |
|---|---|---|
| **Terminal** | `status`, `list`, `audit`, `pressure-plan` | The outage-day view. One-shot prints: readable over SSH, pipeable into `grep`. |
| **Static HTML** | `export` | **The survival surface.** One self-contained file written next to the pantry, readable from the drive on a machine with no code-pantry binary at all. |
| **Web UI** | `serve --addr :8438` | The everyday browsable view, on the LAN. |
| **Interactive terminal** | bare `code-pantry`; `review`, `targets`, triage | Where a human **decides**. A bubbletea TUI — see ADR-0010. |

The static index is the one that has to work when nothing else does. It is not a
convenience — it is the answer to "the binary won't run on this machine."

### The line the fourth surface must not cross *(ADR-0010)*

> **Interactive to decide, and to start. Never to interrupt.**

The TUI may **start** anything a command can start — a sync, a scan, a place, a
mirror — and starting work from a list you are already looking at is most of the
reason to have one. What it may never do is **block**: no code path under
`place`, `mirror` or `attach` waits for input once it is running, because §5's
arming principle says the confirmation already happened when the medium was
configured. A progress bar is display, not interaction, and is fine; so is
cancelling, which is the operator withdrawing consent rather than being asked
for it.

The TUI is a front end to the commands, never a second code path. Everything it
can start is reachable non-interactively and runs the same code the command
does.

Every interactive surface has a non-interactive equivalent chosen automatically
by TTY detection, so a `review` run from a systemd timer completes instead of
hanging. `status` is deliberately *not* a TUI: it is what you read when a terminal
over SSH is the only way in.

### On-disk layout *(Q14)*

```
/mnt/data/code-pantry/
  .code-pantry-target      this disk IS a target (id: linux-2tb-assets)
  README.txt               plain text — what this is, how to read it with NO binary
  source/                  git mirrors — cheap, keep-all
  assets/                  bulky, rebuildable
  critical-assets/         bulky, irreplaceable
  manifests/               ledger, discovered, reports, lock
```

`README.txt` is deliberate. Someone who finds this disk in five years should be
able to work out what they are holding.

---

## 10. Failure model

The tool is pessimistic and keeps old data.

- **Never** delete a local repo because the remote vanished.
- **Never** fail the whole run because one item failed.
- Log every item's result; keep last-known-good state per item.
- Mark stale, do not remove.
- No destructive pruning unless explicitly enabled.
- An unreachable target is **offline**, not empty. It never triggers deletion,
  re-fetch, or a deficit.

The one deliberate exception is `mirror_policy: hard`, which deletes extras on a
medium you explicitly armed for it. Nothing else in the tool deletes anything.

---

## 11. Boundaries against sibling apps *(Q4, Q12)*

| App | Inventories | Verified by |
|---|---|---|
| **code-pantry** | bytes on media | sha256, no human in the loop |
| **ubervent** | things in boxes | a person scanning a QR code |
| **ITApp** | assets under management | owners, faults, lifecycles |

The overlap is the word "inventory" and nothing else.

### The ITApp seam

**Primary direction is ITApp → code-pantry.** You mark a software CI in ITApp
("Docker", "VSCode") and it arrives in code-pantry as something to hold. Physical
media are **not** the integration — a USB drive is an ordinary ITApp/ubervent asset
with a QR code and has nothing to do with code-pantry.

**Secondary direction is a migration export**, for someone who ran code-pantry
standalone and later adopts ITApp. It exports **medium + asset, itemised** — not
"a medium holding 41 assets". ITApp cares which ones.

**Two-way sync comes free by partitioning field ownership**, rather than by
building a sync engine:

| ITApp owns | code-pantry owns |
|---|---|
| location, owner, lifecycle, CI relationships | bytes, checksum, size, recoverability, placement, presence |

The two sides never write the same field, so there is no conflict resolution to
design and no last-writer-wins rule to get wrong. `cid` is the correlation key.

The link is **optional and config-driven in both
directions. Neither app is ever a hard dependency of the other.** Dropping
code-pantry must leave ITApp working, holding CIs that simply stop updating.

---

## 12. Non-goals

- **Not a package mirror.** Package-*set* caching later; full distro mirroring never.
- **Not a scheduler.** systemd timers do that; the OS is better at it.
- **Not a backup tool.** restic/borg exist. code-pantry holds public artifacts you
  could in principle re-download — its job is knowing whether you actually could.
- **Not a sync daemon.** It runs, does a thing, and exits.
- **Not a general file manager.** It refuses to write to unmarked media.
- **Not a dependency solver.** It keeps a coarse cross-ecosystem capability graph
  and delegates real transitive closure to the tools that own it. *(Deferred; Q13.)*
- **Does not curate for you.** It will tell you 1.6 TB is unclassified. It will not
  guess what you meant.

---

## 13. Milestones

**M1 — the shelf exists** *(soft-locked; a starting line, not a contract)*
Config + settings · the four-file model · `kind`/`driver` schema with `git` + `raw` ·
`scan` / `review` / `status` / `list` · git mirror sync · ledger · `export` ·
version stamp · Makefile · CI.
*End state: point it at `/mnt/data`, run `sync`, and `status` tells you the truth.*

**M2 — the pantry spans media**
Targets · `.code-pantry-target` markers · labels/rules/copies/pin · `place` ·
online/offline presence · mirror (soft, then hard) · attach handling.

**M3 — the pantry argues back**
`requires`/`provides` · `audit` · claim-vs-verdict · `pressure-plan` · wanted list.

**M4 — the pantry is browsable**
`serve` · web UI · version stamp in chrome · `make dev-publish` on 8438.

**M5 — the pantry reaches further**
Additional drivers (`oci`, `apt`, `pip`, `npm`, `go`, `cargo`) · package-set
closures · `kit build` · GitHub starred-repo discovery · ITApp seam.

**Review rounds** — standing bucket for amendments to shipped surfaces.

---

## 14. Success test

One question, asked on a bad day with no internet:

> *"I need 500 GB back. What goes?"*

code-pantry answers it in one command, correctly, without you having to reason it
out under pressure — and it is honest about the part of the answer it does not
know.
