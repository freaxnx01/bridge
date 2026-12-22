# Dispatch: attention cap per state, counted across forges — Design

Issue: #179 · Status: approved (headless `/enrich --quick`) · Date: 2026-12-22

## Intent

Async runs may go on in parallel, but each one ends up needing the operator: a
PR to review or a decision to make. When that queue is full, bridge should stop
starting new async work, say why, and show the queue.

## What already exists

Most of the original issue shipped after it was written (see #197, closed for
that reason). This design covers only what is missing.

| Wanted by #179 | State on `main` |
|---|---|
| Dispatch refused over a cap, with a reason | `ApplyCaps`, `internal/dispatch/caps.go` |
| Review capacity across repos | `limits.global_open_prs` |
| Indicator in the WebUI | `GateStrip.svelte`, `PRs n/m` without over-limit treatment |
| Count of items waiting for a **decision** | missing |
| Count per state, separate from running work | missing; #431's plan adds in-flight issues to the global count |
| Forgejo in the count | missing; tick and preview read GitHub only |
| The cockpit's Dispatch button respects the caps | missing; it launches `/gh:implement` without asking `Evaluate` |

## Design

### States

Two states are counted, from issue labels and open PRs only. One item is in at
most one state.

- **`decision`**: an open, non-parked issue, on GitHub or Forgejo, that carries
  `needs-human`, or, unless it is `ai:paused`, one of `ai:review-blocked`,
  `ai:review-failed`, `ai:runner-blocked`, `ai:checks-blocked`, `ai:partial`.
  The lane does not matter: a blocked autonomous run needs a person too.
- **`review`**: an open pipeline PR (`AgentPRs`) that is not red (`RedPRs`), in a
  repo whose lane is not autonomous, closing at least one open issue that
  carries `ai:done`, does not carry `ai-review-ai-merge`, is not parked and is
  not in `decision`. Counted per PR.

Not counted:

- **Running work**: `ai-implement` without an outcome label is in no state.
- **`ai:failed`**: the retry pass may still fix it. Counting it could block the
  retry that clears it.
- **Red PRs**: the existing slot release is deliberate. A red PR must not hold a
  lane up until morning.
- **Local sessions**: `agentview.Session` cannot tell operator work from a
  headless enrich run.
- **Awaiting manual test**: the operator decided on 2026-08-17 that it counts.
  Its derivation belongs to #180, which is not built. The gate is a list keyed
  by state name, so #180 adds a third entry without changing the shape.

### Caps

```json
"limits": { "attention": { "review": 5, "decision": 10 } }
```

An absent, zero or negative cap means **shown, not enforced**, the same
convention as `limits.max_attempts`. Both are absent by default.

### Gate

`Evaluate` counts once and hands the result to `ApplyCaps` and to `Gates`. A
candidate of a non-autonomous lane is refused when any capped state is at or
over its cap. Reason: `attention cap <state> <count>/<cap>`, e.g.
`attention cap decision 10/10`. The rung sits after the global cap and before
the per-repo cap. Retries are bounded like fresh dispatches, as for every other
cap. A dispatch does not advance the count, because running work costs no
attention.

`dispatch now` respects it, as it respects the other caps. The cockpit's Dispatch
button is refused with `422` and the same reason. 422 rather than 409, because
the card renders a 409 as "Not on the board any more".

Capture, enrichment and eligibility never consult the gate. A capped issue stays
in Ready with a `skip:` badge.

### Forgejo

There is no pipeline on Forgejo, so its repos only contribute `decision` items.
They travel in their own `TickInput.AttentionRepos` field, never in `Repos`, so
no dispatch path can see them.

- **Cockpit:** the collector already has the issues. It now passes Forgejo repos
  to the preview, issues only.
- **Tick:** reads Forgejo issues only when at least one cap is set, through the
  per-owner resolver `serve` uses, with 30 seconds for the whole read. A repo it
  cannot read is logged and left out. An unreachable homelab forge must not stop
  GitHub dispatch.

### Indicator

`GateStrip` shows one pill per state, `waiting: review 3/5` and
`waiting: decision 27/∞`, with the `warn` class at or over the cap. The existing
`PRs n/m` pill gets the same treatment. `bridge dispatch status` prints the
configured caps. It makes no network call, so it prints no counts.

## Approaches

1. **Per-state count beside the existing caps, opt-in** (chosen). Reuses
   `Evaluate`, so tick and preview cannot drift, and leaves state set and numbers
   to the operator's config.
2. **Widen `global_open_prs` to count decisions too.** Rejected: it changes a cap
   that is in use, cannot show a count per state, and #431 adds running work to
   that same number.
3. **Reuse the cockpit inbox cards as the count.** Rejected: the inbox needs a
   comment thread per issue, which the tick reads only for candidates.

## Non-goals

- No queueing or throttling of refused work.
- No gate on `/gh:implement` run by hand, or on a label set by hand. Bridge is
  not in that path.
- No new milestone state (#180, #242).

## Left to the builder

Test table shapes, following the neighbouring `_test.go` files.
