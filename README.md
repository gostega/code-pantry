# code-pantry

A local shelf of the software you would want on hand during an extended
internet outage — source repos, release binaries, ISOs, container images and
docs — kept deliberately, not accidentally.

Boring and reliable on purpose: a repo pantry, not a clever sync daemon.

## Files

| File | What |
|---|---|
| `inventory.yaml` | **The hand-maintained list.** What to keep, where it goes, and how recoverable it is. Start here. |
| `initial-spec.md` | The `repo-cache` tool spec: config shape, commands, git sync behaviour, failure model, and a long survey of categories worth caching |
| `initial-spec-addition.md` | The storage-class and **recoverability** model — separate destinations for cheap source vs bulky assets, and a per-item flag for what can actually be rebuilt |

The tool itself is not written yet. `inventory.yaml` is useful before it exists:
it is the decision record of what matters and why.

## The idea worth keeping

Every item carries two independent flags:

- **`recoverability`** — could you make this again with what you have offline?
  `not_recoverable_offline` means protect it; `fully_recoverable_offline` means
  it is safe to delete first under space pressure.
- **`bootstrap_role`** — how badly do you need it to get a machine running at
  all? Something can be perfectly rebuildable and still `essential`, because
  rebuilding it requires a working machine you do not have yet.

Those two axes are what turn a pile of downloads into an **offline readiness
inventory** — the thing that answers "I need 500 GB back, what goes?" without
you having to reason it out under pressure.

## Current contents

Boot media tooling only so far — Ventoy and netboot.xyz. They come first
because they are the chicken-and-egg layer: without a way to boot a machine,
every ISO on the shelf is inert.

Not yet listed: the distro ISOs themselves, local AI, Kiwix knowledge archives,
toolchains, and self-hosted apps. See `initial-spec.md` for the survey.
