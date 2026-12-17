# bridge dispatch — quota-aware throttle

**Date:** 2026-12-17
**Status:** Draft. Blocked on an operator decision (D1). No plan yet.
**Issue:** [#371](https://github.com/freaxnx01/bridge/issues/371)

## Problem

The dispatch caps count runs and PRs. They do not count the Claude subscription
quota. That quota has two limits: a rolling 5-hour session window and a weekly
cap. The pipeline and interactive sessions share one account, so parallel
unattended runs can use up the weekly cap. Once it is gone, everything stalls,
interactive work included.

The pipeline does not help here. A Claude subscription limit shows up as
`rate_limit` and gets retried. Only `out_of_credits` pauses the pipeline, and
that covers OpenRouter credit, not the Claude quota.

## What already exists

The **usage-budget rung** (#254, `docs/specs/2026-09-07-dispatch-usage-budget-design.md`)
already throttles on the **5-hour** window, but only during the day:

- It uses a calibrated USD proxy: Claude Code transcripts priced by a rate table
  (`internal/usage/transcript.go`, `internal/usage/pricing.go`), plus a local
  ledger of dispatched runs at `mean_run_cost_usd` (`internal/usage/ledger.go`).
  Both are summed in `internal/dispatchrun/budget.go:14-30`.
- It compares that sum with `window_budget_usd * daytime_cap`
  (`internal/dispatch/budget.go:20-31`) and is checked first in `ApplyCaps`
  (`internal/dispatch/caps.go:85-88`).
- When usage cannot be measured, it fails closed with `budget-unknown`
  (`docs/dispatch.md:57`).
- In September there was no readable "% of quota used" anywhere, so a USD proxy
  was the only option (`docs/specs/2026-09-07-dispatch-usage-budget-design.md:42-55`).

Nothing covers the **weekly** cap, and nothing applies at night, which is when
most unattended runs happen.

## Design (everything except the source)

1. **A weekly quota gate, checked in every tick.** It applies to night, day and
   `--retry-only` ticks, and to the retry pass (#253). It runs as the first rung
   in `ApplyCaps`, before the 5h budget rung. Like `BudgetState`, it is pure: the
   caller measures, `ApplyCaps` decides.
2. **Threshold in config.** `budget.weekly_threshold` defaults to `0.80`. Above
   it, no new dispatch and no retry relabel. Skip reasons:
   `quota-weekly <used>/<limit>`, and `quota-unknown` when usage cannot be read.
3. **Fail closed.** Usage that cannot be read blocks dispatch. It is never
   treated as zero. This matches the existing rung.
4. **Meter.** `bridge status` and `bridge dispatch --dry-run/--json` show weekly
   usage against the threshold (plus the 5h figure when the source has one).
   The `bridge serve` header meter goes through the UI workflow (wireframe
   first), as the base instructions require for UI changes.
5. **Docs.** A "Weekly quota gate" section in `docs/dispatch.md` next to
   "Usage-budget rung", and the gate added to the "Caps" order.

## D1 — usage source (⛔ operator decision)

| | Source | Gives | Cost / risk |
|---|---|---|---|
| **A** | Anthropic's OAuth usage endpoint (`GET https://api.anthropic.com/api/oauth/usage`, the data behind Claude Code's `/usage`) | Real `five_hour` and `seven_day` utilisation in %, account-wide, so it includes Action runs | bridge reads the Claude OAuth access token from `~/.claude/.credentials.json`, a **credential**. The endpoint is undocumented and can change or disappear. Token refresh stays with Claude Code. If Claude Code is not logged in on the dispatch host, this fails closed. |
| **B** | Extend the existing local proxy to a trailing 7-day window against a calibrated `weekly_budget_usd` | Same measurement path as the 5h rung. No new credential, no network. | A proxy, not the real quota. `weekly_budget_usd` has no calibrated value yet. Pipeline runs are counted at the mean, not the actual cost. It misses usage from other hosts. |
| C | `ccusage` | Same local transcripts as B | Adds a Node dependency for data B already reads. Rejected. |

**Recommendation:** A, because the issue asks for the most reliable source and
only A measures the actual quota. A also touches a credential, so headless
enrichment cannot pick it alone. If A is rejected, B needs a calibrated
`weekly_budget_usd`, read against `/usage`, before the threshold means anything.

## Out of scope

- Pausing the pipeline itself on a Claude `rate_limit` (agent-workflow side).
- Per-account usage across several subscriptions: the issue says "per account",
  but bridge dispatches against one subscription today.
