# 0008 — `cid` is forever; and confirmation happens at configure time

## Status
Accepted — 2026-08-25 (The maintainer, grilling Q9 and Q12)

## Context
Two decisions that look unrelated and are not: both are about moving a commitment
earlier in time, so that the moment of use is cheap.

**Identity.** Names change, paths change, media change. An item exported to ITApp,
renamed, and moved to a different drive must still be the same thing. The maintainer asked
for a "configuration id … for globally unique identification of a logical thing as
well as devices", noting *"which we ought to have anyway"*.

**Destructive mirroring.** The maintainer asked for a hard mirror that deletes extras with
no questions asked, and described the scenario precisely:

> maybe I'm in an emergency and have no time to wait or think and just need to plug
> it in, have a progress bar come up "mirroring…" and quickly remove it and get out
> once the progress bar completes. No questions, no 'please confirm you want to
> mirror this device?' no "weve detected some extra fils, what do?"

Every instinct says put a confirmation on a destructive unattended operation. That
instinct is wrong here, and understanding why is the decision.

## Decision

**`cid`** — a ULID on every resource, items and targets alike. Assigned once, at
first sight. Stable across renames, moves, reclassification and export. Never
regenerated. Sortable by creation time, URL-safe, readable in YAML.

**The arming principle** — *the confirmation happens when you configure the medium,
not when you use it.*

`mode: auto` + `fill: mirror` + `mirror_policy: hard` is destructive and unattended
**by design**. It is safe because arming it is a deliberate act, performed calmly,
recorded in the medium's own marker file (ADR-0004), reviewable at any time with
`cat`. The decision has already been made — re-asking at use time does not re-make
it, it just costs time you do not have.

**At use time there is a progress bar and nothing else.** No confirmation, no
summary to acknowledge, no extras prompt. **Adding one is a bug**, and this ADR
exists so the next agent does not "fix" it.

## Consequences
- Safety must live somewhere else, and does: the marker requirement (ADR-0004)
  means an unmarked medium is refused outright, and hard mirror only ever operates
  within a target root it verified a marker for.
- `place --dry-run` exists so the calm-moment decision can be rehearsed. It is the
  designated place for second thoughts.
- Arming hard mirror is deliberately slightly awkward to write, and the tool
  reports armed hard-mirror targets prominently in `status` and `targets`.
- ULIDs cost 26 bytes and a dependency-free generator. `cid` appears in every
  exported record from the first row, so retrofitting is never needed.
