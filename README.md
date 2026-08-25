# code-pantry

**An offline readiness inventory.** It answers, at any moment and without a
network:

> What software do I actually have on hand, where is each copy, and which of it
> could I never make again?

It keeps a local shelf of the software you would want during an extended
internet outage — source repos, release binaries, ISOs, container images, model
weights, knowledge archives — and it keeps a **ledger** of that shelf: what is
present, on which physical medium, verified against which checksum, and how
replaceable it is.

Boring and reliable on purpose. A pantry, not a sync daemon.

## Quick start

```bash
make build
./bin/code-pantry init                 # create the pantry root
./bin/code-pantry sync                 # fetch what the inventory asks for
./bin/code-pantry scan                 # find unknown commitments of disk space
./bin/code-pantry status               # what is on the shelf, and what needs deciding
./bin/code-pantry export               # write the self-contained static index
```

## The two axes

Every item carries two **independent** classifications. This is the idea the
whole tool is built to serve.

**`recoverability`** — could you make this again offline?
`fully_recoverable_offline` → `recoverable_with_cached_toolchain` →
`source_available_but_not_verified` → `not_recoverable_offline` → `unknown`

**`bootstrap_role`** — how badly do you need it to get a machine running at all?
`essential` · `useful` · `optional`

They are independent because something can be perfectly rebuildable and still
essential: rebuilding it needs a working machine you do not have yet.

```
not_recoverable_offline    → protect
fully_recoverable_offline  → safe to discard under pressure
unknown                    → investigate before relying on it
```

`status` leads with the **total size of `unknown` recoverability**, not the size
of the archive. If you have to free 2 TB, that is the number that tells you what
to look at before you start deleting.

## The four files

Four artifacts, four questions, and one hard rule.

| File | Answers | Written by |
|---|---|---|
| `inventory.discovered.yaml` | What exists that I haven't classified? | generated, disposable |
| `inventory.yaml` | What have I decided is important, and why? | **you — never the tool** |
| `ledger.db` + `ledger.yaml` | What is actually present, where, is it healthy? | generated fact |
| `settings.yaml` | How should the tool behave? | you |

**code-pantry never writes `inventory.yaml`.** It is a decision record with
reasons in it, and those reasons are the most valuable thing in the file.
`review` emits a YAML fragment for you to paste. See `docs/adr/0003`.

## Three surfaces

| Surface | Command | Role |
|---|---|---|
| Terminal | `status`, `list` | The outage-day view |
| Static HTML | `export --html` | **The survival surface** — one self-contained file, readable off the drive on a machine with no code-pantry binary |
| Web UI | `serve` *(M4)* | The everyday browsable view, on the LAN |

## Where things are

| | |
|---|---|
| What it is for | `spec.md` |
| Why it is built this way | `docs/design.md` |
| Decisions a fresh agent would relitigate | `docs/adr/` |
| What is left to do | `backlog milestone list` |
| What the maintainer actually said | [private notes] Log - code-pantry.md` |

## Status

**M1 works end to end.** `init`, `sync` (git mirrors), `scan`, `status`, `list`,
`drift`, `discovered`, `export`.

Not yet: the raw driver, the `review` loop, media targets and replication, the
claim audit, `pressure-plan`, and the served UI. `backlog milestone list` has
the real state.
