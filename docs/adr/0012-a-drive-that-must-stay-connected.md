# 0012 — A drive that must stay connected is a setting of this pantry, checked by the OS

## Status
Accepted — 2026-12-30

## Context

Most media are in a drawer most of the time, and "absent is not missing" is what
makes that bearable (`spec.md` §5). Some drives are the opposite: an always-on
backup disk that drops off the bus is a fault, and a run that lists it as skipped
hides it. The maintainer asked for a deadman's switch: such a drive raises an
alert on screen when it goes, and runs report it as an error (GitHub issue 17).

## Decision

**The setting is kept in the ledger, not in the drive's marker.** Every other
setting of a medium is in its marker, because that is where the medium can answer
for itself. This one only matters when the marker cannot be read. In the ledger it
can be read while the drive is away, and turned off when the drive is dead. It
also applies to one pantry only: another machine with its own pantry may know the
same drive as a visitor.

**The error is about the drive and never about what is on it.** Its copies stay
recorded with their last-seen date. Its absence causes no deficit, no re-fetch and
no deletion, and the rest of the run carries on. Runs that look at the drives name
it last, and exit 2.

**The OS notices, as in ADR-0009.** `code-pantry connected` looks once and exits.
Three things run it, all in the user's own systemd and none as root:

- a unit bound to the drive's mount, which does nothing until the mount goes and
  then starts the check. It is made by the check itself, each time it finds the
  drive connected
- the mount itself when it comes back, by a link that makes it want the check. This
  clears the alert, so that a drive on a loose cable is announced each time it goes.
  Without it, a loss soon after a return looks like the first loss still going on
- a timer, for a drive that was never there when the session began, and for
  whatever the first one misses

**The alert is shown once, then once a day, and again in a new login session.** It
stays until it is dismissed. A check that cannot be made, because the pantry itself
cannot be read, raises an alert too.

## Consequences

- A ledger that is lost takes the setting with it. It has to be set again.
- The timer opens the pantry every fifteen minutes. The check writes nothing, but a
  pantry on a disk that sleeps may be woken by it.
- A drive that is pulled out without being unmounted can still be read from the
  kernel's memory, so its disk is looked for as well as its marker.
- Without systemd there is no alert. Runs still report the error.

## Alternatives rejected

- **A field in the marker.** It cannot be read, or changed, in the one case it is for.
- **A udev rule for removal.** It needs root, and says nothing when a drive is
  unmounted but still plugged in.
- **A daemon that watches.** `spec.md` §12.
- **Treating its items as missing.** That would fetch or place them again because a
  cable came loose.
