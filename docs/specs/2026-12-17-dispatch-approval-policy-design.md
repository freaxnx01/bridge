# Dispatch approval policy — design (#370)

**Status:** draft, **blocked on operator decisions** (see "Open decisions"). Written by a
headless `/enrich` run; no implementation plan exists yet, because the plan's shape depends
on the open decisions.

## Problem

#370 asks for a per-issue policy that says whether an enriched issue may be dispatched
without a human signing off:

- **auto** — dispatch without asking;
- **approve** — show an "Approve plan" card in the `bridge serve` inbox (#368) with
  Approve / Edit / Park, and do not dispatch until approved.

The issue sets the global default to **approve**.

### What is live today

The issue says "the remaining manual step is releasing an enriched issue into
implementation". The repo shows otherwise:

- The dispatch timer has been live since 2026-11-13. The dry-run drop-in is removed
  (`TODO.md:45-51`, `docs/ai-notes/2026-11-20-dispatcher-ops.md:8-9`).
- Every tick labels **every** eligible issue `ai-implement`, bounded only by windows,
  the budget rung and the caps (`docs/dispatch.md:13`).
- Eligibility means enriched: no `needs-enrichment` / `❓ to-be-defined`, and an
  `## Implementation Plan` heading (`internal/dispatch/eligible.go:87-123`).
- So the effective policy today is **auto for every repo**. No human release step
  exists between `/enrich` (or the autopilot enrich lane) and dispatch.

As a result, a global default of `approve` is not neutral. It is the biggest behaviour
change this feature makes.

## Design constraints (independent of the open decisions)

1. **Approval never bypasses the dispatcher.** Approve only records approval. The next
   tick still runs eligibility, the window, the budget rung and every cap. Dispatching
   straight from the UI would skip `ApplyCaps` and the rung, which `docs/dispatch.md:33`
   and `:113` treat as mandatory.
2. **The policy check is pure.** It slots into `dispatch.Eligible`
   (`internal/dispatch/eligible.go:87`, called from `internal/dispatch/tick.go:42`) or
   sits right after it, as a function of (issue labels, repo, config). It has its own
   skip reason, `awaiting approval`, so `--dry-run`, `--json`, the journal and the
   cockpit preview all explain it for free.
3. **State lives in bridge-owned labels, not comments.** `dispatch:awaiting-approval`
   marks an issue that needs approval, and `dispatch:approved` releases it. A comment is
   posted only on a state change, never once per 30-minute tick. The `ai:*` namespace
   belongs to the pipeline (`docs/dispatch.md:178-183`) and is not used.
4. **Approval is per enrichment, not per issue forever.** A re-enrich (the body's plan
   changes) must invalidate `dispatch:approved`. Otherwise a plan nobody saw rides on
   an old approval. Proposed mechanism: re-enrich already re-adds and clears
   `needs-enrichment`, so the dispatcher drops `dispatch:approved` whenever it sees
   `needs-enrichment`. This needs confirming against `/enrich`'s label flow.
5. **Inbox card.** It reuses the merge card's write-action shape: method guard,
   auth and confirm dialog (`internal/api/merge.go:55-100`,
   `web/src/lib/components/MergeCard.svelte`, `ConfirmDialog.svelte`). The base
   instructions require an approved ASCII wireframe before UI code. It goes in this
   spec once the open decisions are settled.

## Proposed config shape (pending decision D2)

Option A: per lane. Lanes already carry the per-repo glob routing
(`internal/dispatch/types.go:87-100`):

```json
"lanes": [
  { "name": "auto",     "repos": ["game-*"], "autonomous": true, "approval": "auto" },
  { "name": "reviewed", "repos": ["agent-workflow", "ai-instructions", "bridge"], "approval": "approve" }
],
"approval": { "default": "approve" }
```

Option B: a separate top-level `approval` block with its own ordered rules, matching
repo globs, labels, type, or plan task count.

## Open decisions (blocking)

- **D1 — Global default.** The issue says `approve`, which stops every unattended
  dispatch on every repo on the day it ships. That includes the autopilot enrich lane,
  whose purpose is enrich → dispatch without a human. The alternative is a default of
  `auto`, which keeps today's behaviour, and opting repos into `approve`.
- **D2 — Rule inputs.** The options are per-lane only, or a rule list over repo glob,
  label, issue type and plan size. Plan-size thresholds have no data yet. The issue
  defers tuning to freaxnx01/agent-workflow#585.
- **D3 — Park from the inbox.** `docs/dispatch.md:202-204` says bridge never writes
  `parked`. A human clicking Park is arguably not bridge deciding, by analogy with the
  merge card's POST. But it is a change to a documented invariant.
- **D4 — Edit.** Edit could link out to the issue on GitHub, or mean "re-enrich": add
  `needs-enrichment` and drop approval.

## Out of scope

- Tuning thresholds from outcome/cost data (agent-workflow#585).
- Forgejo / Azure DevOps. Dispatch is GitHub-only for the retry pass. The policy check
  itself would be forge-neutral, since it reads only labels.
