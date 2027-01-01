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
  [Releases](https://github.com/gostega/code-pantry/releases) page. Merges
  to `main` publish pre-releases; tagged versions are full releases.

  ```bash
  sha256sum -c --ignore-missing SHA256SUMS
  install -m 755 code-pantry-linux-amd64 ~/.local/bin/code-pantry
  code-pantry version
  ```

- **From source**, which needs **Go 1.26 or newer** and `make`:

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

**A download's `url:` is the address of the file itself**, not of the page it is on.
If a web page comes back, `sync` fails that item and keeps nothing of it. A file
that is meant to be a page is fine, by its `.html` name. If a server wrongly calls
a file a page, give the item its `checksum:` and that decides. It has to be a SHA-256.
A SHA3-256 looks the same and never matches. Other items carry on after a failure,
and `sync` still exits with 0.

`./inventory.yaml` is the default; `-inventory <path>` points anywhere else.
[`docs/inventory.md`](docs/inventory.md) lists every field and the values it can have.

**`code-pantry lint` lists everything there is to put right in the file,** and changes
nothing. For an item with no `cid` it prints one to paste in. That is what keeps an
item the same one when you rename it. It exits with 2 when it has anything to say.

**A misspelt value is reported, and the run carries on.** Every command that reads
the inventory names the item and the values there are, as the last thing it prints,
and exits with 2. Until you fix it:

- a misspelt `recoverability` counts as `unknown`, so the item shows as INVESTIGATE;
- an item with a misspelt `driver` isn't fetched;
- anything else counts as not given;
- a `cid` given to two items is used for neither, and both are known by their names.
  It happens when you copy an entry to start a new one: take the `cid` line out of
  the new one;
- nothing is removed from any [hard mirror](#a-drive-that-holds-exactly-this),
  because the mistake may be what makes something on it look unwanted.

A misspelt field *name* is different: the file isn't read at all. `lint` still checks
the rest of it.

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
| Static HTML | `export` | **The survival surface** — one self-contained file, readable off the drive on a machine with no code-pantry binary |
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
  against a declared checksum), `scan`, `status`, `list`, `lint`, `drift`,
  `discovered`, `review`, `verify`, `export`, and the interactive view you get
  by running `code-pantry` with no arguments. `forget <name>` removes an item
  you have taken out of `inventory.yaml` from the ledger, with its recorded
  copies; it lists them and asks first, and touches no files.
- **Media:** `target add` arms a drive (it writes the drive's marker),
  `target set` changes what an armed drive takes, `target show` prints its
  marker, `targets` and `devices` show every drive and its space, and
  `replicate` writes the ledger snapshot (`ledger.yaml`, `index.html`,
  `README.txt`) onto attached drives.

### Saying what a drive takes

A drive takes nothing until its marker says what. Give it labels, a rule, or
both, when you arm it or afterwards:

```sh
code-pantry -id fieldkit1 -where 'group == crews' target add /media/you/FIELDKIT1
code-pantry -where 'group == crews && size < 1G' target set /media/you/FIELDKIT1
code-pantry -accepts bootstrap,crews target set /media/you/FIELDKIT1
code-pantry -where '' target set /media/you/FIELDKIT1     # clear the rule again
```

- `-accepts` takes item labels: an item whose `labels:` list names any of
  them goes on the drive.
- `-where` is a rule over these fields: `recoverability`, `bootstrap_role`,
  `kind`, `class`, `storage_class`, `size`, `name`, `group`, `priority`,
  `labels`. Write it with `==`, `!=`, `<`, `<=`, `>`, `>=`, `"x" in labels`,
  `&&`, `||`, `!` and parentheses. Sizes take units: `size < 1G`. An
  unknown field is refused, and so is a value the field can never have, such as
  `kind == isoo`. If a drive already has such a rule, nothing is copied to it or
  removed from it until you set the rule again. Names, groups, priorities and
  labels can be any text, so a misspelling there isn't noticed.
- **For a master drive that takes everything:** `-where 'size >= 0'`. There is no
  label called `all`.
- An item can also name drives itself with `pin: [fieldkit1]`.

If nothing in the inventory matches a drive's policy, `place` says so.

`target set` changes only the flags you give it, keeps the drive's identity,
and asks before it writes, like `target add`; `-yes` says you have decided.
`target add` on a drive that is already a target only updates where it is
mounted.

### Copying items onto a drive

```sh
code-pantry place -dry-run              # what would go on each attached drive, and why
code-pantry place                       # copy it
code-pantry place -id fieldkit1         # one drive only, with or without -dry-run
```

`place` copies what each attached drive takes and doesn't already hold. It never
asks anything. It removes nothing either, unless the drive is a
[hard mirror](#a-drive-that-holds-exactly-this).

- **Every file is read back from the drive** and compared before it counts, so a
  stick that takes bytes and loses them is caught while you still have it in
  your hand. The copy's checksum goes in the ledger, and the drive's catalogue
  is rewritten.
- **You can stop it,** or lose power. A new item is built under a name ending in
  `.code-pantry.part` and renamed when it is whole, and the next `place` carries on
  from there. A `.part` file of your own is left alone, except on a hard mirror,
  which keeps nothing extra.
- **What could never be made again goes first,** in case the drive fills up. An
  item that doesn't fit in the free space, less the drive's `-reserve`, is
  reported and skipped.
- **A damaged copy isn't spread.** If the pantry's own file no longer matches its
  recorded checksum, or `git fsck` finds fault with its mirror, `place` says so
  and leaves the drive's copy as it was. See
  [When a file has changed](#when-a-file-has-changed).
- **When it says it has finished, everything is on the drive** and not in the
  computer's memory. Ejecting the drive is still the right way to take it out.
- A drive in mode `report` or `frozen` is never written to.
- The exit code is 2 if anything failed. Items without room don't count as
  failures.

### A drive that holds exactly this

```sh
code-pantry -fill mirror -mirror hard target set /media/you/FIELDKIT1
code-pantry place -dry-run -id fieldkit1      # what would go, before anything does
code-pantry place -id fieldkit1
```

**A hard mirror deletes everything on the drive that its policy doesn't call for,**
including files code-pantry never put there, and it never asks. Setting it is the
moment to think; `place -dry-run` is the way to see what it means. With
`-mirror soft` the same things are listed and stay.

- **What goes:** anything else on the drive, items its policy no longer takes, and
  old versions the pantry has dropped.
- **What stays:** the drive's marker, `manifests/`, code-pantry's own `README.txt`,
  and folders an operating system makes for itself, such as
  `System Volume Information`.
- **Copying comes first,** so nothing goes before its replacement has landed. What
  didn't fit is tried again once the extras have gone.
- **The pantry losing a file doesn't cost you the drive's copy.** If the pantry's
  copy of an item is missing, damaged or changed since it was recorded, the
  drive keeps what it has of that item.
- **If `place` can't tell what is extra, it removes nothing** and says why: the
  policy matches no item, the inventory has a misspelt value in it, the pantry or
  your home folder is inside the drive, or a wanted folder is a link.
- Another disk mounted inside the drive, or a folder that is a pantry medium of
  its own, is left alone.

### Reading a drive

**Whoever is handed the drive** opens `manifests/index.html` on it. A `README.txt`
at the top of the drive says so, unless the drive has one of its own. The page
starts with that drive: its label, when `place` last left nothing missing on it,
and each item there with its version, folder and file names. `ledger.yaml` beside
it says the same as text. Give a drive a `-label` its readers will recognise.
Versions come from the release tag, or from a mirror's latest tag and commit
date, and fill in on the next `sync` and `scan`; an item from any other URL has
its file names and no version.

Things worth knowing about what lands on the drive:

- **An item is a folder, with its files inside.** The download for an item called
  `jq-linux-amd64` in `group: crews` is
  `assets/crews/jq-linux-amd64/jq-linux-amd64`.
- **`group:` is part of the path.** An item with `group: crews` goes in
  `source/crews/`, `assets/crews/` or `critical-assets/crews/`. If you change it,
  `place` moves the drive's copy instead of copying it again.
- **A `driver: git` item is a bare mirror, not a tool you can run.** It has no
  readable files until someone runs `git clone` on it. If people need the
  program itself, add a second item for its release binary.
- **FAT32 can't hold a file of 4 GiB or more.** exFAT can. `place` refuses such a
  file before writing any of it.
- **Linux won't run a program straight off a FAT32 stick** as desktops mount
  them. Copy it off first. exFAT and ext4 are fine.
- Links are copied as the file they point at, because FAT and exFAT have none.

To copy by hand instead, `place -paths -id <drive>` prints the planned paths and
nothing else, which is what `rsync --files-from` reads:

```sh
code-pantry place -paths -id fieldkit1 |
  rsync -rt --modify-window=2 --files-from=- /srv/pantry/ /media/you/FIELDKIT1/
code-pantry scan        # records what is now on each attached drive
```

Copy into the drive's root, since a copy counts only at the same path it has
under the pantry base. `rsync` says it is skipping `code-pantry-latest`: that is
a link beside the real binary, which is copied, so nothing is missing.

### When a drive is plugged in

```sh
make install-attach INVENTORY=/srv/pantry/inventory.yaml   # then the commands it prints
code-pantry -mode auto target set /media/you/FIELDKIT1
```

From then on, plugging that drive in fills it. A notification says when it starts
and when it is finished; eject the drive before you unplug it.

**What happens depends on the drive's mode:**

| Mode | When it is plugged in |
|---|---|
| `auto` | does what `place` does. On a hard mirror that includes deleting |
| `prompt` | says what it lacks and the command that fills it. Writes nothing |
| `manual`, `report`, `frozen` | notes where it is mounted |

- **A drive that isn't set up for this pantry is left alone,** whether it has no
  marker or somebody else's.
- It runs as you, while you are logged in, and needs something to mount the drive,
  which a desktop does. On a machine with no desktop, mount it from `fstab`, and
  `loginctl enable-linger` keeps it working when you are logged out.
- If the pantry's own disk isn't there, nothing is copied and it says so.
- **To see what it did:** `journalctl --user -u 'code-pantry-attach@*'`.
- **To do the same by hand:** `code-pantry attach /media/you/FIELDKIT1`.
- **To turn it off:** `make uninstall-attach`, or `-mode manual` for one drive.

### A drive that must stay connected

```sh
code-pantry target set -always-connected /media/you/DESK
```

An unplugged drive is normally skipped. For a drive that is meant to stay plugged
in, being gone is a fault, and this says so. **While it isn't connected,** `scan`,
`status`, `place`, `verify` and `replicate` report it as an error and exit with 2.
(`place -dry-run` reports it too, and exits with 0.)
What the ledger has for it is kept, and nothing is fetched again or deleted.

**For an alert on screen** as soon as it goes, on a desktop with systemd:

```sh
make install
make install-connected INVENTORY=/srv/pantry/inventory.yaml   # then the commands it prints
```

- It is noticed at once when the drive is unmounted, or pulled out of a desktop that
  mounts drives by itself. One that you mounted by hand and then pull out is noticed
  within 15 minutes. One that is missing when you log in is noticed within a few.
- **To see that it works,** unmount the drive. If no alert can be shown,
  `code-pantry connected -notify` says so.
- The alert stays until you dismiss it, and comes back once a day while the drive is
  away. Another one says when it is connected again.
- **If the drive is gone for good,** turn it off by its id:
  `code-pantry target set -always-connected=false desk`.
- The setting belongs to this pantry and isn't written on the drive.
- `code-pantry connected` does the same check by hand. `make uninstall-connected`
  stops the alerts.

### When a file has changed

`scan` keeps the checksum it first recorded for a file. When the file's contents
become something else, it says so, marks the copy as not matching, and exits with
2, every time until the matter is settled:

```sh
code-pantry scan -accept site-maps      # the change was mine: record it
```

If you didn't change it, it is damaged. Look for a good copy on another drive
(`verify -deep` checks every one that is attached) and put that back; the next
scan sees that it is right again. A new version added beside the old one needs no
accepting, whether `sync`, `make stage` or you put it there, because `scan` can
tell that the recorded files are still intact.

### Checking that copies are still good

```sh
code-pantry verify          # what is due, most precious first
code-pantry verify -deep    # everything that is attached
```

`verify` reads each copy in full, in the pantry and on attached drives, and exits
with 2 if one isn't what the ledger recorded. It repairs nothing. `place` puts a
good copy back on a drive.

- **Git mirrors** have no checksum, so `git fsck` checks them. On a drive it is
  done without using that mirror's own git settings, which can name programs to
  run. It needs `git` on this machine.
- **A mirror that has lost its list of branches and tags is damaged too,** and so is
  one that relies on another folder for part of its contents. `place` leaves the
  drive's copy alone when the pantry's own is like that.
- **"Could not be checked" is not "damaged".** If a drive is pulled out part way, or
  git can't do the check, `verify` says so, exits with 2 and records nothing.

Not built yet: topping a drive up, the claim audit, `pressure-plan`,
and the served web UI.
