# 0010 — The TUI is for deciding, never for executing

## Status
Accepted — 2026-08-30 (The maintainer: *"loosely yes to everything."*, SimpleMeeting
`code-pantry` #1, agenda 2 — closing AIID02 and AIID03)

## Context

`review` is an interactive loop by design: ADR-0003 gives it
`[A]dopt / [I]gnore / [S]nooze / [V]iew` over discovered items, and its whole
purpose is to sit a human in front of a judgement the tool cannot make. Target
configuration and triage are the same shape. All three want a real terminal UI
rather than a scroll of prompts, and bubbletea (charmbracelet) is the obvious
choice — pure Go, so ADR-0001's single static no-cgo binary is unaffected.

Two things make this more than a library choice.

**The first is that a TUI is a fourth surface.** `spec.md` §9 says "three
renderers over one ledger" and names terminal, static HTML and web UI. Adding an
interactive terminal surface without saying so leaves the spec describing an app
that no longer exists.

**The second is the dangerous one.** ADR-0008 and `spec.md` §5 hold that
`mode: auto` + `fill: mirror` + `mirror_policy: hard` executes **unattended and
destructive by design** — the confirmation happened when the medium was armed,
not when it is used. The requirement, in the maintainer's own words, is *"plug it in, have
a progress bar come up 'mirroring…' and quickly remove it and get out"*.

That is precisely the decision most likely to be innocently "fixed". A session
that has just built a pleasant bubbletea flow for `review` will look at a code
path that deletes files with no confirmation and add one, and it will feel like
good citizenship rather than like breaking a load-bearing requirement. Having a
TUI in the tree makes that mistake easier to make and harder to spot.

There is a third, quieter failure: an interactive default that hangs. `review`
run from a systemd timer, or over a pipe, must not block forever waiting for a
keypress nobody is there to press.

## Decision

**bubbletea is adopted for the surfaces where a human decides — `review`, target
configuration and triage — and is forbidden in the paths where the tool
executes.**

The line, stated so it survives being read by a session that was not here:

> **Interactive for deciding. Never for executing.**

Concretely:

- **No code path under `place`, `mirror` or `attach` may wait for input.** Not a
  confirmation, not a "we found extra files, what now?", not a summary to
  acknowledge. A progress bar is *display*, not interaction, and is fine.
- **Every interactive surface has a non-interactive equivalent**, selected
  automatically by TTY detection. Not a flag the operator must remember — the
  wrong behaviour under a timer must be unreachable by forgetting something.
- **Bare `code-pantry` launches the TUI** rather than printing usage. The
  subcommands keep working exactly as they do now; this changes only the
  no-arguments case.
- **`status` stays a one-shot print.** It is what you read over SSH and pipe into
  `grep`, and on the day this tool matters that may be the only way in.

`spec.md` §9 is amended to describe four surfaces, with the interactive terminal
listed alongside the three renderers and the line recorded there too.

## Consequences

- **The arming principle gains a written defence.** Before this, "no confirmation
  at use time" was a requirement stated in the spec; a later session adding a
  prompt would have been contradicting prose. Now it contradicts a decision, and
  the test asserting no interactive prompt exists in the mirror/place path
  (`TASK-22`, AC #5) makes the contradiction fail CI rather than fail on the day
  someone is trying to leave a building.
- **The dependency tree grows, deliberately.** charmbracelet is a real addition
  to a set of dependencies kept small on purpose, in a tool whose whole claim is
  that it still runs when nothing else does. It is pure Go and vendors cleanly,
  so the static binary survives — but this is the first dependency added for
  ergonomics rather than capability, and it should be the last one that gets in
  without argument.
- **TTY detection becomes load-bearing.** If it misfires, the failure is a hang
  under automation — the worst kind, because it is silent. It gets a test
  (`TASK-22`, AC #3), and the non-interactive path is the fallback whenever
  detection is uncertain, never the reverse.
- **Bare invocation is no longer self-documenting.** Someone typing
  `code-pantry` to find out what it does now lands in a UI instead of a usage
  block. `--help` still prints one, and the TUI has to earn its place by being
  more informative than the usage text it replaced.
- **Four surfaces is more to keep honest.** Every new command now has to answer
  "and how does this read in the TUI?" — or answer that it deliberately does not
  appear there, which is a legitimate answer for anything on the executing side
  of the line.

## Alternatives rejected

- **A TUI over everything, including `place`.** This is the failure the ADR
  exists to prevent. It reads as consistency and it silently deletes the emergency
  workflow.
- **No TUI at all — keep `review` as a prompt loop.** Defensible, and it keeps the
  dependency tree at zero cost. Rejected because `review` is the surface where a
  human is asked to make hundreds of small judgements about discovered items, and
  the quality of that loop determines whether the discovery feature gets used at
  all or abandoned after a week.
- **A flag (`--no-tui`) instead of TTY detection.** Puts the burden on whoever
  writes the timer unit, and the punishment for forgetting is a job that hangs
  forever. Detection is the safe default; a flag may still exist to force either
  mode, but it is not what protects automation.
- **Making the interactive surface a separate binary.** Keeps the survival binary
  pristine, at the cost of two things to install, two things to version, and a
  second `make install` target. The static-binary claim is about cgo and portability,
  not about byte count.

## References

- `docs/adr/0001` — single static binary, no cgo (unaffected: bubbletea is pure Go)
- `docs/adr/0003` — the tool never writes `inventory.yaml`; `review` emits a fragment
- `docs/adr/0008` — `cid` and the arming principle (the decision this protects)
- `spec.md` §5 "The arming principle", §9 "Surfaces"
- `TASK-22` — the implementation, whose acceptance criteria encode this line
