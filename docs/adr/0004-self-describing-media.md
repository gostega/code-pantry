# 0004 — Media describe themselves; unmarked media are refused

## Status
Accepted — 2026-08-25 (The maintainer, grilling Q3/Q5/Q6)

## Context
The pantry does not live on a disk. It lives across a set of media — the 2 TB
internal disk, a portable HDD, USB sticks — most of which are unplugged most of
the time. The maintainer asked for redundancy across named targets: "keep in 3 places", or
specifically "flashusb-a, portable-hdd-1, linux-2tb-assets".

That means identifying a medium that mounts at an arbitrary path, on an arbitrary
machine, possibly years after it was written.

Alternatives considered:
- **Mount path in config** — brittle; `/media/user/UNTITLED` is not a name.
- **Filesystem UUID in config** — precise, but the medium is anonymous. A stick
  found in a drawer tells you nothing, and reformatting breaks the registration.

## Decision
A **marker file at the root of every target**: `.code-pantry-target`, carrying
`cid`, `id`, `label`, `created`, `capacity_hint`, and the medium's own placement
policy (`accepts`, `mode`, `fill`, `mirror_policy`, `reserve`).

The medium is self-describing. Mount path is irrelevant. A human who finds it can
read it with `cat`.

**A medium with no marker is refused for writes.** Unconditionally.

An absent target's items are `PRESENT-ELSEWHERE` with a last-seen date and the
medium's label — never `MISSING`. Only an *online* target lacking a file is a
deficit.

## Consequences
- code-pantry can never fill a drive you plugged in for some other reason. This is
  the single most important safety property in the tool.
- The policy travels with the medium, not with the machine. Plug the stick into a
  different box and it still knows it is the critical-documents stick.
- Deleting the marker orphans the medium. Accepted: the failure is loud and safe
  (refusal), not quiet and destructive.
- FAT32 sticks work — the marker is a small text file, no xattrs, no symlinks.
- A target's policy is data on removable media, which means it is *untrusted input*.
  It is parsed defensively and never used to construct a path outside the target.
