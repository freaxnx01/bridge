# Cockpit: weekly subscription-usage breakdown in the Stats area (#452)

## Intent

The operator's personal Claude subscription hit its weekly limit three days
before the reset, and nothing showed why. `/ai-stats` only covers `ai-implement`
pipeline runs. A one-off 14-day analysis (issue body) found that interactive
sessions were 92 % of the API-equivalent cost, that the top 3 sessions were a third
of it, and that context-heavy Opus turns dominated, mostly through cache reads.

This feature makes that analysis a permanent, read-only view in the cockpit
(`bridge serve`), aligned to the subscription's weekly reset window. The operator
wants to consume stats mainly in the web UI.

## Goals

- A new **Stats** area in the cockpit (`#stats`). In this slice it holds one
  section, **Subscription usage**, for the current weekly window and the previous
  one. The cockpit design already plans a Stats area
  (`docs/superpowers/specs/2026-10-24-bridge-cockpit-design.md:201`).
- The window comes from a configured reset weekday, time and timezone.
- Breakdown of API-equivalent cost by:
  - **Source:** interactive Claude Code sessions, autopilot enrich sessions,
    pipeline runs (bridge's ledger estimate)
  - **Project**, with the worktree shown on session rows
  - **Top 10 sessions:** session id, project, worktree, source, first turn
    time, cost, turns, peak context
  - **Model**
  - **Main vs. subagent** turns
  - **Token class:** input, output, cache read, cache write
  - **Context size:** number of turns above a threshold (default 200k tokens of
    context), and their share of cost
  - **Per day** in the reset timezone, stacked by source
- A **burn-rate projection** for the current window: the window total at the
  current pace by the reset, compared with the previous window's total, and,
  when the operator has set a calibrated weekly figure, the day the pace
  reaches it, plus an in-page warning if that is before the reset.
- Every figure is labelled **API-equivalent cost, this host only**. None of it
  is presented as the real quota.

## Non-goals

- Other machines (WSL2, Win11). v1 reads this host's transcripts and ledger
  only. Multi-host is a follow-up issue.
- The real weekly-limit percentage. Claude Code does not expose it, and the
  weighting is not published.
- Push notifications (Telegram, desktop). The warning is in-page only.
- Any change to the dispatch budget rung's measurement. See "Budget rung
  untouched".
- ai-stats / ai-funnel panels in the Stats area (agent-workflow `--json`
  collectors). Separate slice.
- Charts beyond CSS bars and tables. No new npm packages.

## Sources and what they can tell

| Source | Where | Gives |
|---|---|---|
| Claude Code transcripts | `~/.claude/projects/**/*.jsonl` (`transcriptRoot()`, `cmd/bridge/dispatch.go:202`), including `<session>/subagents/*.jsonl` | Per assistant turn: `timestamp`, `message.model`, `message.usage` (4 token classes), `message.id`, `requestId`, `sessionId`, `cwd`, `isSidechain` |
| Pipeline ledger | `~/.cache/bridge/usage.json` (`dispatchLedgerPath()`, `cmd/bridge/dispatch.go:198`) | Per run that bridge dispatched: `at`, `repo`, `issue`, `est_usd` (`internal/usage/ledger.go:17`) |
| Pricing | `usage.DefaultPricing().Merge(cfg.Budget.Pricing)` (`internal/usage/pricing.go:42`, `internal/dispatchrun/budget.go:28`) | USD per million tokens per family |

Pipeline runs execute on GitHub Actions, so they leave no transcript on this host.
Their only local trace is the ledger's estimate. Model, subagent, token-class and
context breakdowns therefore cover transcript turns only, and the UI says so.

### Duplicate rows

Claude Code writes one transcript row per content block of an assistant message,
each carrying the same `message.usage` (rows have an `apiBlockIndex`). Over the
last 14 days on this host, 18,296 usage rows held 9,501 unique
`(message.id, requestId)` pairs, so counting rows roughly doubles the cost.
The stats scanner deduplicates globally on that pair, across all files, keeping
the first. Rows missing both ids are kept as they are.

### Budget rung untouched

`usage.ScanTranscripts` / `SumWindow` (`internal/usage/transcript.go:53`,
`:122`) feed the dispatch budget rung and do not deduplicate. This feature does
**not** change them: it adds a separate scanner. Whether the rung should
deduplicate (and so let roughly twice as much through) is a spend-gate decision
and a separate issue.

## Design

### Config

A new top-level `usage` object in `dispatch.json`, read by the existing
`dispatch.LoadConfig` (`internal/dispatch/config.go:34`), next to
`budget.pricing`, which the view must share:

```json
{
  "usage": {
    "weekly_reset": "Sun 18:00 Europe/Zurich",
    "weekly_budget_usd": 0,
    "context_threshold_tokens": 200000
  }
}
```

| Key | Default | Meaning |
|---|---|---|
| `weekly_reset` | `""` | `<Mon..Sun> <HH:MM> <IANA zone>`. Empty or invalid → rolling 7 days, with a banner |
| `weekly_budget_usd` | `0` | Optional calibrated API-equivalent figure for a full week. `0` = no budget line, no warning |
| `context_threshold_tokens` | `200000` | Turns whose context (input + cache read + cache write) exceeds this are "heavy" |

`time/tzdata` is imported by the usage package so the zone resolves on the
Windows build too.

### Window arithmetic

`usage.ParseWeeklyReset(s) (WeeklyReset, error)` and
`WeeklyReset.Window(now) (from, to time.Time)`:

- `from` = the latest reset instant ≤ `now`. It is built with `time.Date` in the
  configured location, stepping back whole calendar days, never by subtracting
  168 h, so a DST change does not move the reset by an hour.
- `to` = the next reset after `from`, built the same way.
- The previous window is `Window(from - 1ns)`.

When `weekly_reset` is unset or invalid, `current = [now-7d, now)` and
`previous = [now-14d, now-7d)`. The response carries `resetConfigured: false`
and, if invalid, a warning with the parse error. The page shows a "set
`usage.weekly_reset` in dispatch.json" banner. No projection is shown.

### Scanner (`internal/usage/scan.go`)

```go
type Entry struct {
    At        time.Time
    Model     string
    Tokens    Tokens
    SessionID string
    Cwd       string
    ProjectDir string // first path segment under the transcript root
    Subagent  bool    // path has a "subagents" segment, or isSidechain
    MessageID string
    RequestID string
}

type Scanner struct { Root string /* + mutex, per-file cache */ }
func (s *Scanner) Scan(ctx context.Context, since time.Time) ([]Entry, error)
```

- Per-file cache keyed by path, holding size, mtime and parsed entries. A file is
  re-parsed only when its size or mtime changed. Files whose mtime is before
  `since` are skipped and evicted.
- A cheap `bytes.Contains(line, "\"usage\"")` check runs before unmarshal (about
  300 MB of transcripts were touched in 14 days on this host).
- Same line limit (16 MB) and same "skip a corrupt line, missing root = empty"
  contract as `ScanTranscripts`.
- Rows are filtered by their own timestamp ≥ `since`, then deduplicated as
  described above.

### Classification

- **Source:** `autopilot` if `Cwd` is under `$HOME/.cache/agent-workflow/autopilot/`
  (path-prefix match on cleaned paths). If `Cwd` is empty, the fallback is
  `ProjectDir` starting with that path's Claude-mangled form
  (`/` and `.` → `-`). Otherwise `interactive`. Ledger runs are `pipeline`.
  This is a prefix match, never a substring: an ordinary worktree named
  `autopilot` (the project dir `…agent-workflow--worktrees-autopilot` exists on
  this host) stays `interactive`.
- **Project:** `Cwd` relative to `$HOME`, cut at the first `/.worktrees/` or
  `/.claude/worktrees/` segment. Autopilot turns are labelled
  `autopilot/<dir>` (the directory directly under the autopilot root). Empty
  `Cwd` → `ProjectDir`.
- **Pipeline runs** are attributed to project `pipeline/<repo>`.
- **Worktree:** the segment after `.worktrees/` or `.claude/worktrees/`, else
  empty.
- **Session:** `SessionID`. A subagent row carries its parent's `sessionId`, so
  subagent cost rolls up into the parent session. Session start = earliest turn
  seen.

### Report (`internal/usage/report.go`, pure)

```go
type Options struct {
    From, To         time.Time
    Now              time.Time
    Loc              *time.Location
    HomeDir          string
    AutopilotRoot    string
    ContextThreshold int
    TopSessions      int     // 10
    TopProjects      int     // 10, the rest folded into "other"
    BudgetUSD        float64 // 0 = none
}
func BuildReport(entries []Entry, runs []Run, p Pricing, o Options) Report
```

`Report` (JSON camelCase) holds:

- `from`, `to`, `totalUsd`
- `bySource`, `byProject`, `byModel`, `byAgent` (main/subagent), `byTokenClass`,
  each `[]Slice{key, usd, share}` sorted by `usd` descending
- `context{threshold, turns, heavyTurns, heavyUsd}`
- `days[]{date, usd, bySource{...}}`, one per calendar day in `Loc` from `From`
  to `min(To, Now)`, including zero days
- `topSessions[]{id, project, worktree, source, start, usd, turns, subagentUsd, peakContext}`
- `projection` (current window only, `null` otherwise)

Projection:

- `elapsedHours` = `Now - From`, `remainingHours` = `To - Now`
- `paceUsdPerDay` = `totalUsd / elapsedDays`
- `projectedUsd` = `totalUsd + pace × remainingDays`
- `previousUsd` = the previous window's total
- If `BudgetUSD > 0`: `budgetUsd`, plus `reachesBudgetAt` (RFC3339, or `null` if
  the pace does not reach it before `To`). `warning: true` when it is reached
  before `To`.
- Omitted (`null`) when less than 6 h have elapsed, because the pace is noise
  that early.

### Ledger retention

`recordRuns` prunes the ledger to 7 days (`cmd/bridge/dispatch.go:523`), but the
previous window reaches up to 14 days back. Retention becomes **15 days**. The
budget rung sums only its trailing 5 h (`internal/dispatchrun/budget.go:29`), so
it is unaffected.

### Endpoint

`GET /api/usage/weekly` is open (no token), like `/api/dispatch/history`, and
answers other methods with 405 (`allowGet`, `internal/api/inbox.go:78`):

```json
{
  "host": "hostname",
  "thisHostOnly": true,
  "basis": "api-equivalent",
  "resetConfigured": true,
  "warnings": [],
  "generatedAt": "RFC3339",
  "current": { "...": "Report, with projection" },
  "previous": { "...": "Report, projection null" }
}
```

- The handler (`internal/api/usage.go`) holds a `*usage.Scanner` and memoizes
  the whole response for 60 s, so a page reload does not rescan.
- Config is reloaded on each recompute.
- A transcript or ledger read error → 502 `{"error": …}`, the same error shape
  as the other handlers.
- Registered in `cmd/bridge/serve.go` next to `/api/dispatch/`.

### UI (`web/src/routes/Stats.svelte`)

```text
┌ Stats ──────────────────────────────────────────────────────────────┐
│ Subscription usage · this host only · API-equivalent, not your quota│
│ [Current window] [Previous window]     Sun 14 Dec 18:00 → Sun 21 Dec│
│ ⚠ At this pace you reach $900 on Fri 19 Dec 14:00 (before reset)    │
│ Total $612   Pace $160/day   Projected $1,120   Previous $1,050     │
├ Per day ────────────────────────────────────────────────────────────┤
│ Mon 15 ████████████▒▒░  $180      █ interactive ▒ autopilot ░ pipe  │
│ Tue 16 ██████████▒      $150                                        │
├ Source ──────────┬ Model ────────────┬ Main / subagent ─────────────┤
│ interactive 92%  │ opus 98%          │ main 81%  subagent 19%       │
├ Token class ─────┴ Context ──────────┴──────────────────────────────┤
│ cache read 61% · cache write 25% · output 13% · input 1%            │
│ 21% of turns over 200k context → 48% of transcript cost             │
├ Top projects ───────────────────────────────────────────────────────┤
├ Top sessions (id · project · worktree · source · start · $ · peak) ─┤
└─────────────────────────────────────────────────────────────────────┘
```

- `route.js` gains view `stats`. `Header.svelte` gets a `Stats` link before
  `Arch`. `App.svelte` renders `<Stats />` and hides the repo filter bar for
  `stats`, as it does for `dispatcher`: the view is host-wide.
- Loading → "Scanning transcripts…". An error shows the message and a Retry
  button.
- With no reset configured: banner and rolling 7-day labels, no projection card.
- The store is `web/src/lib/stores/usage.js` (`loadUsage()` via `get`).
- Shares are shown as percentages, with dollars as secondary text.

## Error handling and edge cases

- Fresh install, no transcripts, no ledger → 200 with zero totals and empty
  arrays (`[]`, never `null`).
- A transcript being written while it is scanned (partial last line) → the line
  is skipped, and the size/mtime change re-parses the file next time.
- A model the pricing table does not know → `RateFor`'s most-expensive fallback
  (`internal/usage/pricing.go:64`), unchanged.
- An invalid `weekly_reset` → rolling fallback plus a warning. It never fails the
  endpoint.
- `dispatch.json` malformed → 502 with the load error. The rest of the cockpit is
  unaffected.

## Testing

- `ParseWeeklyReset`: valid, bad weekday, bad time, unknown zone.
- `Window`: `now` exactly at reset, just before, mid-week; a window that crosses
  the Europe/Zurich DST change (2026-10-25) is still anchored at 18:00 local on
  both sides.
- Scanner: dedupe across two files; subagent path; `isSidechain`; corrupt line;
  missing root; cache reuse (a file is not re-parsed when unchanged, and is
  re-parsed when it is appended to).
- Classification: an autopilot cwd; the `…/.worktrees/autopilot` trap stays
  interactive; empty-cwd fallback; worktree extraction.
- `BuildReport`: shares sum to 1; zero days present; top-N plus "other";
  projection omitted under 6 h; `reachesBudgetAt` before and after `To`; ledger
  runs land in `pipeline` and in days, but not in model or token class.
- Handler: 200 shape, empty arrays on a fresh install, 405 on POST, 502 on a
  read error, memoization (a second call within 60 s does not rescan).
- `recordRuns` keeps a 10-day-old run.
- Vitest: Stats renders totals, the banner when `resetConfigured` is false, the
  warning, and toggles windows; `parseHash('#stats')`.

## Assumptions

- **A1** [confirmed] Scope is this host only. The answer was "This host only for
  v1": ship the view for this host's transcripts plus the pipeline ledger,
  clearly labelled 'this host only'. Multi-host (WSL2, Win11) is a follow-up
  issue.
- **A2** [confirmed] The weekly window is configured. The answer was "Configured
  reset weekday+time": a bridge config setting (e.g. `usage.weekly_reset: Sun
  18:00 Europe/Zurich`). The view shows the current and previous window, plus a
  burn-rate projection to the reset.
- **A3** [confirmed] Figures are API-equivalent cost from bridge's pricing table,
  presented as proportions and burn rate, explicitly not as the real quota (the
  weekly-limit weighting is not published).
- **A4** [high] The view is a new `#stats` cockpit area holding only the usage
  section for now. Rejected: putting it in the Dispatcher area. The cockpit
  design names Stats as its own panel
  (`docs/superpowers/specs/2026-10-24-bridge-cockpit-design.md:201`), and
  Dispatcher is the dispatcher's record (`docs/cockpit.md:178`).
- **A5** [med] The setting lives as a `usage` object in `dispatch.json`.
  Rejected: a new `~/.config/bridge/usage.json`. `dispatch.json` is bridge's
  only JSON config (`cmd/bridge/dispatch.go:186-194`) and already holds
  `budget.pricing`, which this view must share. The key is JSON, not the
  YAML-like `usage.weekly_reset:` notation in the issue.
- **A6** [med] An unset or invalid `weekly_reset` falls back to rolling 7-day
  windows with a banner and no projection. Rejected: refusing to show the view,
  and assuming a default weekday. A wrong guessed weekday would silently
  misalign every figure.
- **A7** [med] The projection compares the projected total with the previous
  window's total. A "reaches X on day Y" line and the warning appear only when
  the operator sets `weekly_budget_usd`. Rejected: inventing a limit. A3 forbids
  presenting a figure as the quota, and `docs/dispatch.md:435` already treats
  budgets as operator-calibrated constants.
- **A8** [med] The early warning is an in-page banner only. Rejected: Telegram or
  desktop push. The bot (#356) is still in flight, and a push channel is its
  own design.
- **A9** [high] Deduplicate on `(message.id, requestId)` in a new scanner, and
  leave the budget rung's `ScanTranscripts`/`SumWindow` byte-identical. Measured
  duplication here is ~1.93× (18,296 rows / 9,501 unique). Changing what a
  spend gate measures is out of scope.
- **A10** [high] Autopilot is classified by a `cwd` path prefix
  `$HOME/.cache/agent-workflow/autopilot/`, matching how the one-off analysis
  classified it. Rejected: a substring match on "autopilot"
  (`~/.claude/projects/-home-admin-repos-github-freaxnx01-public-agent-workflow--worktrees-autopilot`
  is an interactive worktree). This is independent of agent-workflow#843's
  provenance markers, which label issues, not transcripts.
- **A11** [high] Ledger retention goes from 7 to 15 days. Rejected: showing the
  previous window's pipeline share as "unavailable". The budget rung reads only
  5 h of it (`internal/dispatchrun/budget.go:29`), and the file stays small.
- **A12** [med] The response is memoized for 60 s, behind a per-file scan cache.
  Rejected: a background collector on the cockpit's interval loop. The view is
  opened on demand, and the collector's sources are forge-bound
  (`cmd/bridge/serve.go:241`).
- **A13** [med] `time/tzdata` is embedded (about 450 KB) so the IANA zone
  resolves on the Windows build. Rejected: restricting `weekly_reset` to
  `Local`. The existing window tests skip without tzdata
  (`internal/dispatch/window_test.go:170`), so it is not otherwise guaranteed.
- **A14** [med] Project = cwd with the worktree segment cut off, and the
  worktree shown on session rows. Rejected: one row per worktree in the project
  table. The issue's "Project / worktree" wants both, and per-worktree rows would
  scatter one repo's cost across many short-lived `wt/…` dirs.
- **A15** [med] No projection until 6 h of the window have elapsed. Rejected:
  always projecting. One busy first hour would extrapolate to absurd totals.
- **A17** [confirmed] The ASCII wireframe in this spec counts as the UI phase-1
  artifact, and the flow is trivial (load, toggle, retry). No separate
  `/ui:brainstorm` / `/ui:flow` approval round happens before dispatch.
  Rejected: blocking on an approval round, which headless enrichment cannot
  hold. The Dispatcher area (#387) shipped the same way: it has no
  `docs/design/` folder, and its wireframe lives in
  `docs/superpowers/specs/2026-11-12-cockpit-dispatch-insight-design.md`.
  Confirmed 2026-12-17 by the operator: "Approve as is" — the wireframe
  above is the approved phase-1 artifact.
- **A16** [high] Context = input + cache read + cache write tokens of a turn,
  with a 200k default threshold from the issue, configurable.

## Consequences

- Bridge-launched `/enrich --headless` sessions (the cockpit Enrich button) run in
  the repo directory, so they count as **interactive**, not autopilot.
- Pipeline cost is the ledger's dispatch-time estimate (`mean_run_cost_usd`), not
  measured. Runs labelled `ai-implement` by hand (`/gh:implement`) never reach the
  ledger and are invisible here.
- On this host the ledger does not exist yet (dispatch has run dry-run only), so
  the pipeline source shows $0 until live dispatches happen.
- The first request after `bridge serve` starts scans about 300 MB and takes
  seconds. Later ones are cheap.
- The `bridge` binary grows by the embedded tz database.
- Cost figures here are about half of what the budget rung counts for the same
  turns, because the rung does not deduplicate. The two numbers will disagree
  until the rung is fixed separately.
