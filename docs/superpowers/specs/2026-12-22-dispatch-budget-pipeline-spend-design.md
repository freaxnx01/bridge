# Budget rung measures pipeline spend only — design

Issue: #432. Related: #401, #456, #320, #371.

## Problem

`dispatchrun.MeasureWindowUSD` adds every Claude transcript on the dispatch host
to the run ledger and compares the sum with `window_budget_usd × daytime_cap`
(9.60 USD). Interactive and enrich sessions alone put the sum far above that all
day (139.06/9.60 on 2026-12-07), so every guarded dispatch is refused with
`budget-exhausted`.

The issue body says the pipeline implements on OpenRouter (GLM). That is
outdated for this repo: bridge's pipeline runs `agent: claude`.

## Decision

The rung measures **only what `bridge dispatch` dispatched**: the runs in the
ledger (`~/.cache/bridge/usage.json`) inside the trailing window. It no longer
reads transcripts.

- `MeasureWindowUSD(ledgerPath string, from time.Time) (float64, bool)`. The
  transcript root, config, context and `to` parameters had no other use.
- A corrupt or unreadable ledger still returns `(0, false)`, so the rung fails
  closed. A missing ledger is a measured zero.
- `usage.SumEntries` (added by #456) loses its only caller and is removed.
  `usage.Scanner` stays: the cockpit's Stats view uses it.
- Unchanged: config keys and defaults, window and shoulder timing, reason
  strings, `dispatch status` text, JSON field names.

Depends on #456: the plan is written against `main` as it is after #456 lands.
#456's deduplication stays in the scanner; this change does not redo it.

## Split with #401

#401 asks that business sessions on the host stop blocking the pipeline, and
proposes budgets per subscription with the host's transcripts attributed to one
of them.

- **Covered by #432:** the symptom. No host session counts against any budget.
- **Obsolete after #432:** #401's `host_sessions` flag and transcript
  attribution (its A2, Task 5 and the related acceptance criteria).
- **Left for #401:** separate limits per subscription for pipeline runs. #432
  does not build them.

#401's current plan must be re-enriched or closed before any dispatch: as
written it brings transcript counting back. Its premise that `freaxnx01/*` runs
bill a private subscription also needs a check (#456 carries `billing:team`).

## Interaction with #320 and #371

- **#320** (weekly bound): its spec sums transcripts *and* the ledger, in a
  separate `MeasureWeeklyUSD` built on `usage.Scanner`. It does not use
  `SumEntries`, so nothing here breaks it. Whether the weekly bound should also
  count pipeline runs only is a question for #320's enrichment; after #432 the
  two bounds would otherwise measure different things.
- **#371** (quota throttle): touches the same caps code, has no plan yet, and is
  not planned here.

## Assumptions

- **A1** [confirmed] The rung guards pipeline spend only. "Nur
  Pipeline-Ausgaben": only what dispatches actually cost (dispatch ledger /
  pipeline runs on the subscription the pipeline uses); interactive sessions on
  the host do not count. Autopilot enrich sessions are not dispatches, so they
  do not count either.
- **A2** [med] A run keeps its ledger price, the flat `mean_run_cost_usd`.
  Rejected: reconciling each run with the `cost_usd` of its run marker
  (`internal/dispatch/runrecord.go:40`). That needs new forge reads in the tick
  and in `dispatch status`, which promises none
  (`cmd/bridge/dispatch.go:556-559`), and #401 A7 already left it out. Evidence
  that the estimate is low: #452's run cost 14.92 USD against a booked 2.00.
- **A3** [med] `window_budget_usd` 12.0, `daytime_cap` 0.80 and
  `mean_run_cost_usd` 2.0 stay. Rejected: raising the per-run estimate without
  the budget, because an estimate above 9.60 would refuse every dispatch.
  Calibration stays an operator step (`docs/dispatch.md`, "Calibration").
- **A4** [med] #401 is split as above. Rejected: building per-subscription
  budgets here. With transcripts gone they only separate pipeline runs from each
  other.
- **A5** [med] Every ledger run counts, whatever agent its repo uses. Rejected:
  a per-lane exemption for OpenRouter lanes (the issue's question 3). Lanes do
  not record what they bill, and the factory repos run Claude.
- **A6** [med] Runs labelled by hand or with `/gh:implement` stay uncounted.
  Rejected: enumerating them from the forge. The ledger holds only what
  `bridge dispatch` labelled (`docs/dispatch.md`, "Known approximations").
- **A7** [high] No config switch to bring transcript counting back. Rejected: an
  `include_interactive` key, which nothing asked for.
- **A8** [high] An unreadable ledger still fails closed
  (`internal/dispatchrun/budget.go`).

## Consequences

- With the defaults the rung is in effect a cap of about four dispatches per 5h
  in guarded windows, not a measure of real spend.
- The rung no longer protects interactive headroom, even where the pipeline and
  the operator share one subscription.
- The live `~/.config/bridge/dispatch.json` has `budget_rung: false` in both
  windows. Nothing changes until the operator turns it on.
- `budget.pricing` no longer affects the rung; only the Stats view still reads it
  (`internal/api/usage.go`).
- `bridge dispatch status` and the cockpit gate strip show much smaller figures,
  and they no longer match the Stats view's totals.
- #456's two `MeasureWindowUSD` dedup tests are removed with the behaviour they
  pin. Deduplication stays covered by
  `TestScannerScan_DuplicateBlocksAcrossFiles_CountedOnce`.

## Testing

- `runDispatchStatus` with a 75 USD transcript and one 2 USD ledger run reports
  `$2.00` (fails before the change).
- `MeasureWindowUSD`: sums only runs since `from`; missing ledger is zero and
  known; corrupt ledger is unknown.
