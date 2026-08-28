# code-pantry — design notes

Decisions with their rationale. Architectural ones are ADRs (`docs/adr/`); this
file holds the rest, plus the map of where everything lives.

## Pointers to the private notes

Meta-work lives in the private notes under [private notes], per house conventions §2:

- **`Grilling Log - code-pantry.md`** — Q1–Q14 verbatim, with the maintainer's answers and
  the consequences drawn from each. The single best source for "why is it like
  this"; read it before asking him anything.
- **`code-pantry — design brief.html`** — the illustrated walkthrough of how the
  app works.
- **`Personas/Persona - the maintainer (pantry keeper).md`** — a persona
  walkthrough run 2026-08-28 against the spec before M1 completion; four modes
  (curator, emergency operator, static-export reader, pressure-tester) with
  spec gaps flagged in the maintainer comment slots (attach-trigger mechanism,
  requires/provides entry path, whether the static export bakes in a
  pressure-plan ranking).

`thoughts/` in this repo holds the maintainer's own working notes (`unknown-assets-thoughts.md`,
`package-managers.md`). He has marked them **non-authoritative** — ChatGPT output
he found sensible. They are adopted where the grilling log says they were adopted,
not by default.

## Architecture at a glance

```
cmd/code-pantry          CLI entry, version stamp
internal/model           item, target, enums, cid
internal/config          settings.yaml, inventory.yaml, discovered — loaders only
internal/ledger          SQLite store + plain-text mirror (ADR-0002)
internal/scan            walk, hash, detect, correlate, classify
internal/drivers/git     mirror clone / remote update
internal/drivers/raw     download, checksum, retain
internal/render          terminal, static HTML, web UI
```

The dependency direction is one-way: `render` and `drivers` depend on `model` and
`ledger`; nothing depends on `render`. `config` **only loads** — it has no writer
for `inventory.yaml`, by construction, so ADR-0003's rule cannot be violated by
accident.

## Deliberate deviations from house conventions

*Per "deviating is fine; deviating silently is not".*

- **`/project-init` was not used**, though it was requested. [[Fable Blitz Plan]]
  records it dying on Virtella (2026-07-08) and says explicitly: *"Skip
  `/project-init` entirely — don't debug it, don't retry it."* Its constituent
  steps were run directly via the recipe that note documents as having worked.
  `.specify/` is created separately for `/sdd`.
- **Nothing else.** code-pantry is a full suite citizen: dev port 8438, version
  stamp, `make dev-publish`, changelog, milestones.

## Why not headless

It would have been the easy call — a CLI that syncs files looks headless. The maintainer's
Q2 answer was "cli, static html index, and browsable web ui", all three, and the
reason holds up: during an outage the question "what do I have?" needs answering
from a phone on the LAN, not only from the terminal of the machine holding the
disk. So house conventions §1 and §3 apply in full, and code-pantry takes port
**8438** (board twin **6438**).

The three surfaces are three renderers over one ledger, not three code paths. The
static HTML export is the survival surface and has the hardest constraint: it must
be self-contained and readable with no binary present.

## Naming

The spec's working name was `repo-cache`. It is wrong twice over — the tool is not
a cache (a cache is disposable; this is the opposite), and it holds much more than
repos. `code-pantry` everywhere, in the binary name too.

## Open, deliberately

- **Drivers beyond `git` and `raw`** — deferred by the maintainer at Q13. ADR-0005 makes
  them additive.
- **Two-way ITApp sync** — designed (ADR-0007), unbuilt, and blocked on a format
  suggestion requested via `itapp/docs/inbox/`.
- **GitHub starred-repo discovery** — in the original spec, deferred to M5. It is a
  discovery source, and the discovery pipeline (ADR-0003) has to exist first.
