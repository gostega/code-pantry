# 0003 — Four files, and the tool never writes the curated one

## Status
Accepted — 2026-08-25 (The maintainer, grilling Q7, via [private notes] History/thoughts/unknown-assets-thoughts.md`)

## Context
`scan` finds a 4.7 GB file nobody told the tool about. Something has to happen to
it. The obvious options each fail:

- **Ignore it** — re-breaks the ledger-first decision (Q1). `app-install` stages
  artifacts into this pantry without ever touching `inventory.yaml`; those would be
  invisible.
- **Write it into `inventory.yaml`** — that file is a strategic decision record
  with prose reasons in it. A tool that rewrites it will eventually reformat,
  reorder, or lose the comment explaining why something matters. That comment is
  the most valuable content in the file.
- **Adopt it as equivalent to a curated item** — conflates "the tool found this"
  with "The maintainer decided this matters", which is precisely the distinction the
  recoverability model exists to preserve.

## Decision
Four artifacts, four questions, one hard rule.

```
inventory.discovered.yaml   what exists that I haven't classified   generated, disposable
inventory.yaml              what I decided is important, and why    curated — TOOL NEVER WRITES
ledger.db + ledger.yaml     what is actually present right now      generated fact
settings.yaml               how the tool should behave              hand-edited preferences
```

**The tool never writes `inventory.yaml`.** `review` is an interactive loop
(`[A]dopt / [I]gnore / [S]nooze / [V]iew`) whose adopt action **emits a YAML
fragment to paste**.

Discovered items carry `classification: unreviewed` and a `suggested:` block kept
strictly separate from the real fields — a proposal is never mistaken for a
decision. A third state, `ignored`, exists so you are not nagged forever; ignore
rules match by path (`recursive: true`) or `sha256` and **each carries a `reason`**.

`settings.yaml` is separate from `inventory.yaml` because intent about *content*
and preferences about *behaviour* change on different schedules.

## Consequences
- Promoting a discovery is a manual paste. Deliberate friction: it is the moment a
  human decides something matters, and that decision is the product.
- Four files to keep straight; the mitigation is that each answers a question you
  can say out loud.
- Ignored files stay in the ledger — known, sized, just unflagged — so
  `pressure-plan` still knows they occupy space.
- **Verbatim, because it is the whole rule:** *the tool can discover reality
  without pretending it understands your strategic decision about that file.*
