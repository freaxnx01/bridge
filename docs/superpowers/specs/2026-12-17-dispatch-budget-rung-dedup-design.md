# Budget rung: deduplicate transcript usage (#456)

**Issue:** [#456](https://github.com/freaxnx01/bridge/issues/456)
**Status:** Lands after #452 (needs `internal/usage/scan.go` on `main`)
**Depends on:** [#452](https://github.com/freaxnx01/bridge/issues/452) —
[spec](2026-12-17-cockpit-weekly-usage-design.md),
[plan](../plans/2026-12-17-cockpit-weekly-usage.md)

## Problem

Claude Code writes one transcript row per content block of an assistant message,
and every row carries the same `message.usage`. `usage.ScanTranscripts` and
`usage.SumWindow` (`internal/usage/transcript.go:53`, `:127`) price every row, so
one API call is billed once per block. On this host, 14 days held 18,296 usage
rows for 9,501 unique `(message.id, requestId)` pairs (#452 spec, "Duplicate
rows"). Re-measured today with the same pricing table as
`usage.DefaultPricing()`:

| Window | Usage rows | Unique pairs | Rung sum (raw) | Deduplicated | Ratio |
|---|---|---|---|---|---|
| trailing 5 h | 2,951 | 1,548 | $960.99 | $475.15 | 2.02 |
| trailing 24 h | 4,538 | 2,396 | $1,456.06 | $727.98 | 2.00 |
| trailing 14 d | 11,183 | 5,785 | $3,901.34 | $1,936.99 | 2.01 |

(The 14 d row has fewer rows than the 18,296 in the #452 spec, which was taken
over a different span; the ratio is what matters.) The rung therefore reads about twice the real
usage and blocks daytime dispatch too early. #452 adds a deduplicating scanner for
the Stats view and deliberately leaves the rung alone (#452 spec, "Budget rung
untouched"), so until this lands the rung and the view report different numbers
for the same turns.

## Goals

- The rung measures usage through #452's `usage.Scanner`, so the rung and the
  Stats view share one deduplication and report the same number.
- The budget constants are re-examined against the corrected measure, with a
  stated before/after in `docs/dispatch.md`.

## Non-goals

- A second deduplication. This reuses #452's.
- A `/usage` ground-truth calibration. It needs a human at an interactive
  session (existing TODO item), and stays one.
- Changing the ledger (pipeline) side of the sum. `ledger.SumSince` counts runs,
  each once, at `mean_run_cost_usd`, so it never double-counted.
- Changing which window the rung measures, the shoulder logic, or fail-closed
  behaviour.

## Design

### Precondition

`internal/usage/scan.go` (`Scanner`, `Entry`) must exist on `main`. This work
lands after #452. If it does not, stop: do not build a scanner here.

### Measurement

`dispatchrun.MeasureWindowUSD` (`internal/dispatchrun/budget.go:15`) keeps its
signature and its fail-closed contract (a scan or ledger error returns `0,
false`, never a measured zero). Internally:

- `usage.ScanTranscripts(...)` becomes `(&usage.Scanner{Root: transcriptRoot}).Scan(ctx, from)`.
- `usage.SumWindow(turns, ...)` becomes a new `usage.SumEntries(entries, p, from, to)`
  with the same half-open `[from, to)` contract, pricing each `Entry` with
  `Pricing.CostOf(e.Model, e.Tokens)`.
- `Scan` already returns each `(message.id, requestId)` pair once, across all
  files, and keeps rows that carry neither id. The rung therefore counts a
  pre-dedup fixture (no ids, as in the existing `budget_test.go`) exactly as
  before.

A fresh `Scanner` is built per call. The rung runs once per timer tick, so the
per-file cache would never be reused, and a shared package-level scanner would
add state to a pure measurement path.

### Dead code

With no caller left, `ScanTranscripts`, `scanFile`, `SumWindow` and `Turn` are
removed so there is exactly one transcript scanner. `maxLineBytes` stays
(`scan.go` shares it, per #452 plan Task 2) and the helpers in
`transcript_test.go` (`writeTranscript`, `row`) stay for `scan_test.go`. The tests
of the removed functions move onto `Scanner` and `SumEntries`.

### Recalibration

The constants (`internal/dispatch/config.go:22-27`, `docs/dispatch.md:419-421`):

| Constant | Today | After | Why |
|---|---|---|---|
| `budget.window_budget_usd` | 12.0 | 12.0 | placeholder, never pinned (TODO.md "Calibrate"), so there is nothing tuned against the inflated sum to rescale |
| `budget.daytime_cap` | 0.80 | 0.80 | a share of the budget, unit-free |
| `budget.mean_run_cost_usd` | 2.0 | 2.0 | priced from pipeline run reports (`**Cost:**`), not from transcripts |

What changes is the **effective trip point**, which `docs/dispatch.md` states
with the measured ratio r ≈ 2.0 (the #452 spec says 1.93 over its 14-day sample):

- Before: the rung refuses once raw interactive + pipeline sum reaches
  0.80 × 12.0 = $9.60, which is real (deduplicated) interactive spend of about
  $9.60 / r ≈ $4.8.
- After: the same $9.60 line is crossed at real spend of $9.60, about r times
  later. A config that was tuned to the old behaviour and wants the old trip
  point back sets `window_budget_usd` to `12.0 / r` (about 6.0).
- This host's live `dispatch.json` runs both windows with `budget_rung: false`
  (`docs/ai-notes/2026-11-20-dispatcher-ops.md`), so nothing changes in
  production until the rung is switched on again (bridge#401).

The docs also correct the TODO.md observation `$13.06 of $9.60`: that reading was
the inflated sum, so the deduplicated reading was roughly half of it.

`docs/dispatch.md` "Calibration" gains a step: calibrate against the
deduplicated number, and `bridge dispatch status` now shows it. The #452 note
"cost figures here are about half of what the budget rung counts" is removed
from `docs/cockpit.md` if #452 added it there.

## Testing

- `SumEntries` is half-open and prices all four token classes.
- `MeasureWindowUSD` counts two rows with the same `(message.id, requestId)`
  once, across two files, and still counts id-less rows each.
- The existing `budget_test.go` cases pass unmodified (their rows carry no ids).
- `ScanTranscripts`' old tests are ported to `Scanner` with the same fixtures
  (missing root, old files skipped, corrupt line tolerated, half-open window).
- `go test -race ./...`, `golangci-lint run`, and a Windows cross-build.

## Assumptions

- **A1** [high] Reuse #452's `usage.Scanner` rather than build a second
  deduplicator. Rejected: a dedup inside `ScanTranscripts`. Two implementations
  would drift, and the point is that rung and view report one number. #452's
  plan Task 2 defines the scanner (`docs/superpowers/plans/2026-12-17-cockpit-weekly-usage.md`).
- **A2** [high] Lands after #452; if `internal/usage/scan.go` is absent the run
  stops instead of improvising. #452's plan forbids touching the rung
  (plan line 28, Task 10 Step 4), so the two cannot land together.
- **A3** [high] Dedup key is `(message.id, requestId)`, first row kept, rows with
  neither id kept as-is, exactly as in #452's spec. Evidence: 9,501 unique pairs
  for 18,296 rows, and 1,548 unique for 2,951 over the last 5 h.
- **A4** [confirmed] Keep `window_budget_usd` 12.0, `daytime_cap` 0.80 and
  `mean_run_cost_usd` 2.0 unchanged, and document the shift of the effective
  trip point instead (before $9.60 raw ≈ $4.8 real, after $9.60 real).
  Rejected: halving `window_budget_usd` to 6.0 to preserve the old behaviour.
  12.0 was a placeholder never calibrated (`TODO.md:24-26`,
  `docs/dispatch.md:435`), and preserving a number that was already wrong would
  cement the over-blocking this issue reports. A human pins the real value
  against `/usage`.
  Confirmed 2026-12-17 by the operator: "Keep 12.0, document shift".
- **A5** [med] A new `Scanner` per `MeasureWindowUSD` call, no shared cache.
  Rejected: a package-level scanner. `cmd/bridge/dispatch.go:277`, `:573` and
  `cmd/bridge/pipeline.go:229` each run once per tick or request, so a cache has
  nothing to hit.
- **A6** [med] `ScanTranscripts`, `SumWindow` and `Turn` are deleted rather than
  left in place. Rejected: keeping them "for compatibility". Nothing outside
  `internal/` imports them (`grep` finds only `dispatchrun/budget.go`), and a
  surviving non-deduplicating sum invites the next caller to reintroduce this bug.
- **A7** [med] The deduplicated-to-raw ratio is documented as "about 2" using
  today's 5 h / 24 h / 14 d measurements, with the 1.93 figure from #452 cited
  alongside. Rejected: a single figure. The ratio depends on how much of the
  usage is tool-heavy.

## Consequences

- Daytime dispatch will pass the rung about twice as late for the same work.
  That is the intent, but it also means a host with the rung on dispatches more
  runs per window than it did before, so the operator's reserve
  (`1 - daytime_cap`) is now measured in real usage.
- The Stats view, `bridge dispatch status` and the cockpit pipeline view
  (`cmd/bridge/pipeline.go:229`) all show deduplicated numbers, so a figure the
  operator noted before this change is not comparable with one after it.
- The first rung measurement after upgrade parses every transcript of the
  window once; the mtime pre-filter and the `"usage"` byte check from #452's
  scanner keep that cheap.
