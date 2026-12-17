# Dispatch: a weekly usage bound next to the session rung (#320)

**Issue:** [#320](https://github.com/freaxnx01/bridge/issues/320)
**Status:** Draft. Headless enrichment stopped on a `[low]` assumption (A3), so
this needs a human decision before planning. No implementation plan exists yet.
**Depends on:** [#452](https://github.com/freaxnx01/bridge/issues/452)
([spec](2026-12-17-cockpit-weekly-usage-design.md)) for `usage.WeeklyReset` and
the deduplicating `usage.Scanner`. Lands after
[#456](https://github.com/freaxnx01/bridge/issues/456)
([spec](2026-12-17-dispatch-budget-rung-dedup-design.md)), which touches the
same `internal/dispatchrun/budget.go`.

## Problem

The session rung (#254) models only the rolling 5-hour window. Claude's
`/usage` reports two more limits, `weekly_all` and `weekly_scoped`, and bridge
has no view of either. The rung can show full headroom while the weekly
allowance is nearly used up. Hitting the weekly limit costs days, not hours.

The weekly window resets at a fixed instant. It does not roll. A rolling 7-day
sum (`SumSince(now - 7d)`) would keep counting spend that the reset already
forgave, so the sum has to start at the last reset.

## Goals

- A weekly bound that sums interactive transcripts and the dispatched-run
  ledger from the last weekly reset to now, and refuses dispatch with its own
  skip reason when the next run would cross the cap.
- It is applied in every acting window, night included, and to every live lane,
  autonomous ones included.
- `bridge dispatch status`, `--dry-run` and `--json` report the weekly reading
  next to the session window.
- If the bound is configured and usage cannot be read, it fails closed.

## Non-goals

- Changing the session rung, its shoulder logic or its measurement (#254, #456).
- Auto-throttling or queueing. This bound blocks and reports, like the rung.
- Any WebUI change (#179 / #242). The `Gates` JSON gains fields. No Svelte
  component reads them in this slice.
- Reading the real quota percentage. Claude Code does not expose it to
  bridge (#452 spec, "Non-goals").
- Removing `max_dispatches_per_night`.

## Precondition

`internal/usage/scan.go` (`Scanner`, `Entry`) and `usage.ParseWeeklyReset` /
`WeeklyReset.Window` (#452 plan, Tasks 1–2) must be on `main`. If they are
missing, stop. Do not build a second scanner or a second reset parser here.

## Design

### Config

The reset instant is a fact about the subscription. The bound shares #452's key
instead of adding a second one. The bound's money keys go in `budget`, as the
issue asks.

```json
{
  "usage":  { "weekly_reset": "Thu 08:00 UTC" },
  "budget": { "weekly_budget_usd": 0, "weekly_cap": 0.80 }
}
```

| Key | Default | Meaning |
|---|---|---|
| `usage.weekly_reset` | `""` | Owned by #452. Read by the bound too. |
| `budget.weekly_budget_usd` | `0` | Calibrated API-equivalent cost of a full week. `0` = bound off. |
| `budget.weekly_cap` | `0.80` | Share of `weekly_budget_usd` the dispatcher may consume. The rest is the floor kept for interactive work. |

- #452's `UsageView` doc comment says the dispatcher never reads `Usage`. That
  rule is lifted for `WeeklyReset` only, and the comment is updated to say so.
- The bound is **on** only when `weekly_budget_usd > 0` **and** `weekly_reset`
  parses.
  - Unset budget → off. No placeholder default ships (the issue, "Related").
  - Unset reset → off. A rolling fallback would be wrong (issue, "Why this is
    not just another rung").
  - Zero-config still works (`internal/dispatch/config.go:34`).
- Budget set but `weekly_reset` invalid → **fail closed** (`weekly-unknown`).
  The operator asked for a bound that cannot be computed.
- `weekly_cap <= 0` or `> 1` with a budget set → fail closed, like
  `NewBudgetState` (`internal/dispatch/budget.go:20-32`).

### Measurement

Add `dispatchrun.MeasureWeeklyUSD(ctx, cfg, transcriptRoot, ledgerPath, from, to) (float64, bool)`
next to `MeasureWindowUSD`. Leave `MeasureWindowUSD` alone, because #456
rewrites it.

- `from, to` = `WeeklyReset.Window(now)`. The sum covers `[from, now)`.
- Transcripts: `(&usage.Scanner{Root: root}).Scan(ctx, from)`, which
  deduplicates on `(message.id, requestId)`. Each entry is priced with
  `Pricing.CostOf`, filtered to `[from, now)`.
- Ledger: `ledger.SumSince(from)`. #452 raises ledger retention to 15 days
  (`recordRuns`, `cmd/bridge/dispatch.go:501`), which covers a week.
- Any read error → `0, false`, never a measured zero.

**Scan cost (open question 3).** On this host, transcripts touched in the last
7 days are 148 files, 194 MB. Python takes 0.66 s to read them and parse the
10,854 `"usage"` rows (measured 2026-12-17). Go with the `"usage"` byte
prefilter is cheaper. That fits an hourly oneshot tick. No persistent cache:
#452's per-file cache lives in memory and does not survive a oneshot process.

### State and caps (`internal/dispatch`)

```go
type WeeklyState struct {
    Enabled   bool    // budget and reset configured
    Unknown   bool    // configured, but not measurable
    UsedUSD   float64 // since the last reset
    LimitUSD  float64 // WeeklyBudgetUSD * WeeklyCap
    PerRunUSD float64 // MeanRunCostUSD
    From, To  time.Time
}
func NewWeeklyState(b Budget, resetOK bool, from, to time.Time, used float64, known bool) WeeklyState
```

`ApplyCaps` takes it next to `BudgetState`. Two new cases come right after the
session budget cases:

```go
case weekly.Enabled && weekly.Unknown:
    Reason: "weekly-unknown"
case weekly.Enabled && weeklySpent+weekly.PerRunUSD > weekly.LimitUSD:
    Reason: fmt.Sprintf("weekly-exhausted %.2f/%.2f USD", weeklySpent, weekly.LimitUSD)
```

- `weeklySpent` advances with `spent` on a live dispatch. A dry-run lane leaves
  it unchanged (`internal/dispatch/caps.go:105-116`).
- No `Autonomous` exemption. Autonomous runs spend the same subscription.
- `TickInput` gains `WeeklyUsedUSD`, `WeeklyKnown`, `WeeklyFrom`, `WeeklyTo`.
  `Evaluate` stays clock- and I/O-free.
- `Gates` gains `weeklyOn`, `weeklyUsedUsd`, `weeklyAllowedUsd`,
  `weeklyKnown`, `weeklyResetAt` (the next reset).

### Wiring (`cmd/bridge`)

- `runTick` measures the weekly sum whenever the bound is on, independent of
  `timing.RungOn`. The session measurement stays gated as it is now
  (`cmd/bridge/dispatch.go:277`).
- `pipeline.go`'s preview (`previewBudget`, `:220`) supplies the weekly reading
  too. Otherwise the cockpit preview would see "unknown" and show every
  candidate blocked.
- `bridge dispatch status` prints one more line:

  ```text
  weekly window: Thu 11 Dec 08:00 → Thu 18 Dec 08:00 UTC — used $412.00 of $640.00 (64%)
  weekly window: not configured (set budget.weekly_budget_usd and usage.weekly_reset)
  weekly window: usage unreadable — dispatch blocked
  ```

  `--json` gains `weekly_used_usd`, `weekly_limit_usd`, `weekly_known`,
  `weekly_active`, `weekly_from`, `weekly_to`.
- The journal already stores `rec.Gates`, so the reading is journaled with no
  extra code.

### Docs

`docs/dispatch.md` gets a "Weekly bound" section with the keys, the skip
reasons, and a calibration step: read `/usage` `weekly_all` next to
`bridge dispatch status` and set `weekly_budget_usd = used / (pct / 100)`.
The same procedure is used for the session rung.

## Testing

- `NewWeeklyState`: off when the budget is 0, off when the reset is unset,
  unknown when the reset is invalid with a budget set, unknown on a bad cap,
  unknown when the measurement failed.
- `ApplyCaps`: `weekly-exhausted` at the boundary (`used + perRun > limit`
  refuses, `==` passes). Applies with `budget.Enabled == false` (night).
  Applies to an autonomous lane. A dry-run lane does not advance it. Two live
  dispatches in one tick count against it cumulatively.
- `MeasureWeeklyUSD`: a duplicate `(message.id, requestId)` row counts once. A
  row before `from` is excluded. The ledger since `from` is added. A missing
  root reads as zero, but an unreadable ledger fails closed.
- `runTick` / status: the weekly line in all three states, and the `--json`
  fields.
- `go test -race ./...`, `golangci-lint run`, `gofmt -l .`, and a Windows
  cross-build.

## Assumptions

- **A1** [high] Build on #452's `usage.Scanner` and `WeeklyReset`, and stop if
  they are missing. Rejected: `ScanTranscripts` plus our own reset parser.
  `ScanTranscripts` reads about 2× high (#456 spec, table), and a second parser
  would drift from the Stats view.
- **A2** [high] The reset instant is configured, in #452's `usage.weekly_reset`
  (open question 2). Rejected: inferring it from usage stepping down, because
  bridge has no quota signal to see a step in, and hardcoding "Thursday 08:00
  UTC". The operator confirmed a configured reset in #452 (spec A2). #452's
  parser builds the window with `time.Date` in the zone, so DST does not move
  it.
- **A3** ⚠️ [low] Bound **one aggregate figure**, matched to `weekly_all`.
  `weekly_scoped` is not modelled (open question 1). Rejected: a per-model
  scoped bound (for example, Opus-only spend against its own budget). Nothing
  in the repo or in Claude Code's local data says what `weekly_scoped`
  measures. The issue's reading has it at 0%, and #452 records that the
  weighting is not published (#452 spec, "Non-goals"). The issue says both
  limits "need understanding before either can be bounded", so a human may
  reject bounding only the aggregate. **This is why enrichment stopped.**
- **A4** [med] The money keys `weekly_budget_usd` and `weekly_cap` go in
  `budget`, and the reset is shared from `usage`. Rejected: reusing #452's
  `usage.weekly_budget_usd` as the 100% figure. #452 defines that key as a
  Stats-view projection line, and its plan bars the dispatcher from reading
  `Usage`. The issue asks for the bound's keys "alongside `budget`".
  Consequence: two weekly dollar figures can disagree (see below).
- **A5** [med] A missing budget or a missing reset turns the bound off. A
  budget set with an invalid reset fails closed. Rejected: a default weekly
  budget, because the issue forbids shipping a placeholder (the
  `window_budget_usd: 12.0` mistake). Also rejected: failing closed whenever
  the bound is unconfigured, because zero-config must keep working
  (`internal/dispatch/config.go:31-33`).
- **A6** [med] The reserve is a fixed floor: dispatch may use `weekly_cap`
  (default 0.80) of the weekly budget, and never the last 20% (open question
  4). Rejected: a pace-aware reserve that grows with the days left until the
  reset. With a fixed budget figure, a cap fraction and a floor are the same
  thing. The default does nothing until the operator sets
  `weekly_budget_usd`, so a wrong default costs nothing.
- **A7** [high] Keep `max_dispatches_per_night` (open question 5). A count cap
  bounds review load, and a spend bound does not. The issue makes this
  argument itself.
- **A8** [med] The bound applies in every acting window and to autonomous
  lanes. Rejected: tying it to the per-window `budget_rung` flag. Night runs
  are most of the pipeline's spend, and the issue's case is nightly dispatch
  draining the week. `ApplyCaps`' budget case already ignores `Autonomous`
  (`internal/dispatch/caps.go:85-88`).
- **A9** [high] No persistent scan cache (open question 3). Measured: 7 days
  are 148 files, 194 MB, and 10,854 usage rows parse in 0.66 s in Python.
- **A10** [high] The new `MeasureWeeklyUSD` sits next to `MeasureWindowUSD`
  without changing it, so this work does not conflict with #456.

## Consequences

- With the bound on, nightly dispatch can stop mid-week. That is the intent,
  and the nightly count cap no longer decides alone.
- `budget.weekly_budget_usd` (the dispatch bound) and `usage.weekly_budget_usd`
  (the Stats projection line) are separate settings. They can disagree until
  the operator sets both to the same calibrated figure.
- Each tick scans up to a week of transcripts even when the session rung is
  off, which adds about a second of work to an hourly tick.
- Every figure is API-equivalent and from this host only (#452 A1). Usage on
  other machines counts toward the real weekly limit, but the bound never
  sees it.
- The calibration needs a human: they compare `/usage` with the status line,
  as for the session rung (`TODO.md`, "Calibrate").
