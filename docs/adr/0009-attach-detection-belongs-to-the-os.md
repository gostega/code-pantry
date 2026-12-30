# 0009 — Attach detection belongs to the OS; the tool is what it calls

## Status
Accepted — 2026-08-29

Raised as a spec gap by the persona walkthrough on 2026-08-28, which found that
`spec.md` §5 describes in detail *what* happens when an armed medium is attached
and never says *how the attach is noticed*.

## Context

`spec.md` §5 gives every target a `mode`, and `mode: auto` means "on attach,
satisfy policy unasked". The whole arming principle rests on it: the maintainer's
scenario, quoted verbatim in the spec, is *"plug it in, have a progress bar come
up 'mirroring…' and quickly remove it and get out"*.

A CLI that has already exited cannot notice a udev event. So something has to be
watching, and the obvious candidates each cost something:

1. **A long-running `code-pantry watch` daemon.** Works, and pulls directly
   against `spec.md` §12, which lists "not a sync daemon" as an explicit
   non-goal: *"It runs, does a thing, and exits."*
2. **A udev rule that runs `code-pantry attach <path>`.** The OS does the
   noticing; the tool does the work and exits.
3. **Nothing — `mode: auto` only fires when you manually run `place`.** Cheapest,
   and it makes the spec's own emergency scenario untrue: "plug in and walk away"
   would require a command in the middle.

Option 3 is disqualified by the requirement it exists to serve. The choice is
between 1 and 2.

## Decision

**A udev rule invokes `code-pantry attach <mountpoint>`.** The OS notices; the
tool acts and exits.

This is the same reasoning `spec.md` §12 already applies to scheduling — *"Not a
scheduler. systemd timers do that. The OS is better at it."* Device attachment is
the same class of problem: the kernel already knows, it already has a mechanism
for telling userspace, and reimplementing that inside a survival tool means
carrying a poller, a debouncer and a mount-table watcher that the platform ships
for free.

`code-pantry attach <path>` is an ordinary subcommand. It reads
`.code-pantry-target` at the given path, refuses immediately and silently if
there is no marker (`docs/adr/0004` — a medium with no marker is never written
to), and otherwise acts on that medium's `mode`.

The init wizard (`TASK-30`) offers to install the rule, **defaulting to yes with
an explicit opt-out**, per the maintainer on 2026-08-29. Installing the tool must not
silently enrol the machine — the same separation `TASK-21` already draws between
`make install` and `make install-timer`.

## Consequences

- **The non-goal in `spec.md` §12 survives intact.** code-pantry still runs, does
  a thing, and exits. Nothing long-lived is introduced by this decision.
- **`attach` is testable without any hardware.** It takes a path. A test points
  it at a directory containing a marker file, which is the entire contract.
- **It works when nothing is logged in.** udev runs as root outside any session,
  which matters for a machine that was rebooted into a rescue environment — but
  it is also what makes drawing the console (`TASK-9`) a separate problem: there
  may be no screen and no session to draw on. That question is deferred to
  `TASK-9` and is not settled here.
- **A rule is a file on one machine.** It is not portable, and a pantry disk
  moved to a machine without the rule will simply not auto-mirror. That is the
  correct failure: a medium arriving at an unprepared machine should do nothing.
- **This decision does not preclude a daemon.** The maintainer has separately asked for an
  optional daemon mode that monitors things and, eventually, reports which media
  are online across several machines. If that is built, it becomes a *second*
  path to the same `attach` entry point, not a replacement for this one — and it
  will need its own ADR, because it genuinely does collide with the §12 non-goal
  in a way this decision does not. See the daemon and fleet-view tasks.

## Alternatives rejected

- **`code-pantry watch` as the only mechanism.** Collides with a stated non-goal
  to buy something the OS already provides.
- **Polling `/proc/mounts` from a timer.** A daemon with extra steps and worse
  latency; the emergency case is measured in the seconds before someone walks
  away from the machine.
- **A desktop-session autostart helper.** Ties the behaviour to being logged in,
  which is precisely the state a recovery scenario cannot assume.

## As built — 2026-12-30

- **The rule starts a unit in the user's own systemd, not a command as root.** udev
  announces a disk before anything has mounted it, and a command it runs may not
  wait around for that. The pantry belongs to a person, and their desktop does the
  mounting. The rule names `code-pantry-attach@<device>.service` through
  `SYSTEMD_USER_WANTS`; `attach` is given the device and waits up to two minutes
  for it to be mounted.
- **So "works when nothing is logged in" needs two things:** lingering for that
  user, and something other than a desktop to mount the drive.
- **A marker is not enough; the ledger has to know its cid.** A marker says what a
  drive takes, not from whom. Somebody else's hard mirror plugged in here would
  otherwise be emptied and filled with this pantry.
- **`prompt` does not wait for a key.** `spec.md` §5 said "one keypress", and
  ADR-0010 says nothing under `attach` waits for input. There is seldom a terminal
  to press it on. It says what the drive lacks and the command that fills it.
- **`place` runs one at a time per pantry.** Two drives plugged in together start
  two processes.
- The full-screen console is still to come. Until then a desktop notification says
  when it starts and when it is finished.
