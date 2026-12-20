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

## Get it

- **A release binary**, no toolchain needed: static linux `amd64` and `arm64`
  builds, with `SHA256SUMS`, on the
  [Releases](https://github.com/gostega/code-pantry/releases) page. Every merge
  to `main` publishes a pre-release; tagged versions are full releases.

  ```bash
  sha256sum -c --ignore-missing SHA256SUMS
  install -m 755 code-pantry-linux-amd64 ~/.local/bin/code-pantry
  code-pantry version
  ```

- **From source**, which needs **Go 1.25 or newer** and `make`:

  ```bash
  make build        # writes bin/code-pantry, stamped with its version
  make install      # optional: ~/.local/bin
  make install PANTRY=/srv/pantry   # the same, plus a copy kept in that pantry
  ```

## Quick start

code-pantry works from an **inventory you write**: the list of what you decided
is worth keeping, and why. Start from the small example rather than the
repository's own `inventory.yaml`, which is the author's pantry: syncing it
would fetch their shelf, ISOs included.

```bash
mkdir -p /srv/pantry
cp examples/inventory.yaml /srv/pantry/inventory.yaml   # then edit the items
cd /srv/pantry
code-pantry -base /srv/pantry init   # create the pantry here, and remember where
code-pantry sync      # fetch what your inventory asks for
code-pantry scan      # find unknown commitments of disk space
code-pantry status    # what is on the shelf, and what needs deciding
code-pantry export    # write the self-contained static index
```

**Where the pantry is** comes from `-base`, not from the inventory. `init`
writes it into `~/.config/code-pantry/settings.yaml` (or the file `-config` or
`$CODE_PANTRY_CONFIG` names), so later commands need no flag; `status` prints
which settings file is in play. Without either, the base is
`/mnt/data/code-pantry`.

`./inventory.yaml` is the default; `-inventory <path>` points anywhere else.
The header of the repository's `inventory.yaml` documents every field.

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
| Web UI | `serve` | The everyday browsable view, on the LAN — **not built yet** |

## Where things are

| | |
|---|---|
| What it is for | `spec.md` |
| Why it is built this way | `docs/design.md` |
| Decisions a fresh agent would relitigate | `docs/adr/` |
| What is left to do | [GitHub issues](https://github.com/gostega/code-pantry/issues) |

## Status

`code-pantry --help` lists every command in the build you have. What works:

- **The shelf:** `init`, `sync` (git mirrors, and downloaded files checked
  against a declared checksum), `scan`, `status`, `list`, `drift`,
  `discovered`, `review`, `verify`, `export`, and the interactive view you get
  by running `code-pantry` with no arguments.
- **Media:** `target add` arms a drive (it writes the drive's marker),
  `targets` and `devices` show every drive and its space, and `replicate`
  writes the ledger snapshot (`ledger.yaml`, `index.html`, `README.txt`) onto
  attached drives.

**Nothing copies your items onto a drive yet.** `place` only plans: it says
what *would* go on each drive and why, and copies nothing, with or without
`-dry-run`. Until that is built, copy the planned paths yourself (for example
`rsync -aR` from the shelf), then run `scan` and `replicate` so the ledger and
the drive's catalogue record what is really there. Running `place` and
`replicate` alone refreshes the catalogue on a drive, not its contents.

Not built yet: carrying out a `place` plan, the claim audit, `pressure-plan`,
and the served web UI.
