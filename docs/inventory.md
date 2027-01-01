# The fields of inventory.yaml

<!-- Made by internal/config/reference_test.go. Change it there, then run: make docs -->

`inventory.yaml` is your list of what to keep, and why. The program reads it and
never writes it. `code-pantry lint` says what there is to put right in it. To start
one, copy [`examples/inventory.yaml`](../examples/inventory.yaml).

It has four parts, and every one can be left out:

- `storage:` where the pantry's three folders are, if not inside it
- `repos:` git repositories, each an item
- `assets:` everything else, each an item
- `ignore:` files in the pantry that `scan` shouldn't ask about

## An item

Only `name` is required.

| Field | What it is for | What it can be |
|---|---|---|
| `cid` | What keeps the item the same one after you rename or move it. Never change it, and never give it to a second item. `code-pantry lint` prints one for an item that has none. | 26 letters and digits |
| `name` | What the item is called, and its file or folder name in the pantry. Required, and different for every item. | text |
| `kind` | What it is. Left out: `source` for a git repository, otherwise `file`. | `source`, `package-set`, `runtime`, `image-set`, `release`, `iso`, `model`, `dataset`, `documentation`, `archive`, `file` |
| `driver` | How it is fetched. Left out: `git` under `repos:` and for a `url` that ends in `.git`, otherwise `raw`. | `git`, `raw`. Known, but not fetched by this version: `apt`, `pip`, `npm`, `pnpm`, `go`, `cargo`, `oci` |
| `source` | Where it comes from. See below. | the fields below |
| `group` | A folder for it inside its storage class. A `/` makes folders inside folders. | text |
| `storage_class` | Which part of the pantry it is kept in. Left out: `critical_assets` if it can't be made again, `source` for source code, otherwise `assets`. | `source`, `assets`, `critical_assets` |
| `priority` | How much it matters, in your own words. A drive's rule can use it. | text |
| `bootstrap_role` | How badly you need it to get a machine running at all. | `essential`, `useful`, `optional` |
| `recoverability` | Whether you could make it again with what you have offline. Left out: `unknown`. | `fully_recoverable_offline`, `recoverable_with_cached_toolchain`, `source_available_but_not_verified`, `not_recoverable_offline`, `unknown` |
| `labels` | Words of your own. A drive that accepts one of them takes the item. | a list |
| `copies` | How many places it should be in, with the pantry counted as one. `place` says when too few drives take it. It doesn't send it to more of them. | a whole number |
| `pin` | Drives it always goes on, by id, whatever their rules say. | a list |
| `spread` | What its copies have to differ in, so that one accident can't take them all. Needs `copies: 2` or more. | a list of `medium_kind`, `location` |
| `requires` | What it needs to be of use. Read, but nothing uses it yet. | a list |
| `provides` | What it gives to others. Read, but nothing uses it yet. | a list |
| `source_repo` | The name of the item whose source it is built from. An item with no `url` uses that one's. | text |
| `checksum` | The SHA-256 its publisher gives for it. `sync` refuses a download that doesn't match. Only for an item that is one file. | `sha256:` and 64 digits, or the digits alone |
| `classification` | Whether it is looked after. Left out: `managed`. | `managed`, `unreviewed`, `ignored` |
| `notes` | Why you keep it, for whoever reads this in a hurry. | text |
| `expected_asset_classes` | A reminder to yourself of what it needs beside it. Nothing uses it. | a list |

The older names `destination`, `class`, `url`, `file_pattern`, `files`, `image`, `build_recipe`, `reason`,
written directly in an item, are still read. `lint` names the old words that have a new
one.

## source

| Field | What it is for | What it can be |
|---|---|---|
| `url` | The repository, the file itself, or a GitHub release page (`…/releases/latest` or `…/releases/tag/<tag>`). | an address |
| `file_pattern` | With a release page: which of its files to take. | a pattern, such as `tool-*-linux.tar.gz` |
| `files` | With a release page: the exact names to take, in place of a pattern. | a list |
| `image` | A container image. Read, but this version doesn't fetch images. | text |

## ignore

Each rule needs a `reason`, and a `path` or a `sha256`.

| Field | What it is for | What it can be |
|---|---|---|
| `path` | The file, from its storage class's folder (`iso/old.iso`, not `assets/iso/old.iso`) or in full. | a path |
| `sha256` | The file with these contents, wherever it is. Instead of a path. | 64 digits |
| `recursive` | Everything in the folder that `path` gives. Needs a full path. | `true` or `false` |
| `reason` | Why. Required. | text |

## storage

These go under `roots:`. `-base` on the command line overrides them all.

| Field | What it is for | What it can be |
|---|---|---|
| `source` | Where `source` items are kept. | a full path |
| `assets` | Where `assets` items are kept. | a full path |
| `critical_assets` | Where `critical_assets` items are kept. | a full path |
| `manifests` | Not obeyed: the ledger is always in `manifests/` inside the pantry. | leave it out |
