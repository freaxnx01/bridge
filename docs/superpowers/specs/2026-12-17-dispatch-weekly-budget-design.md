# Dispatch: a weekly quota gate next to the session rung (#320)

**Issue:** [#320](https://github.com/freaxnx01/bridge/issues/320)
**Status:** Ready for planning. Rewritten 2026-12-22 after the operator's
decisions. The first draft (2026-12-17) summed local spend in USD from a
configured reset. That approach is dropped.
**Operator decisions (2026-12-22):**

- Bound the aggregate `weekly_all` only. `weekly_scoped` can get its own bound
  later (#320, A3).
- Usage source is the OAuth usage endpoint, with the token read from
  `~/.claude/.credentials.json` (#371, A5, Option A).

## Problem

The session rung (#254) models only the rolling 5-hour window. Claude's weekly
limit is invisible to bridge, so dispatch can continue while the weekly
allowance is nearly gone. Hitting that limit costs days.

## Goals

- Refuse every dispatch, retries included, once account-wide weekly usage
  reaches a configured cap. The skip reason is distinct.
- Apply in every acting window, night included, and to every lane.
- Show the weekly reading in `bridge dispatch status` (text and `--json`), and
  the skip reason in `--dry-run` and `--json`.
- Fail closed when the gate is on and usage cannot be read.

## Non-goals

- Any change to the session rung, its shoulder or its measurement.
- `weekly_scoped`, the 5-hour figure from the endpoint, and multiple accounts.
- Refreshing the OAuth token, or writing to the credentials file.
- The meters in `bridge status` and the `bridge serve` header (#371), and any
  Svelte change (#179 / #242).
- Removing `max_dispatches_per_night`. It bounds review load, not spend.

## Approaches

| | Approach | Trade-off |
|---|---|---|
| **A (chosen by the operator)** | Read `seven_day` from the OAuth usage endpoint | The real account-wide figure and its own reset time. Needs a credential, a network call and an undocumented endpoint. |
| B | Sum transcripts and ledger in USD from a configured reset | No credential. Needs calibration, sees this host only, and guesses the reset. Superseded. |

A removes most of the first draft: no `weekly_budget_usd` for dispatch, no use
of `usage.weekly_reset`, no week-long transcript scan and no calibration.

## Design

### Source: `internal/quota`

A small client with one job.

- Reads `claudeAiOauth.accessToken` and `claudeAiOauth.expiresAt` (Unix
  milliseconds) from the credentials file. Read-only, on every call.
- `GET <base>/api/oauth/usage` with `Authorization: Bearer <token>` and
  `anthropic-beta: oauth-2025-04-20`. Timeout 10 s, response capped at 1 MiB,
  redirects not followed.
- Decodes `seven_day.utilization` (percent, 0–100) and `seven_day.resets_at`
  (RFC 3339, may be null).
- Every failure is an error with a short cause: no credentials, expired token,
  HTTP status, unexpected response. The token and the response body never
  appear in an error or a log line.

**Not verified:** the field names and the 0–100 unit come from general
knowledge of the endpoint. The enrichment run did not call it with the live
token. The path `/api/oauth/usage` and the beta header value are both present
in Claude Code 2.1.355. A wrong field name fails closed. A wrong unit would
fail open, so the docs carry an arming step that compares `bridge dispatch
status` with `/usage` before the gate is trusted.

### Config

| Key | Default | Meaning |
|---|---|---|
| `budget.weekly_cap` | `0` | Share of the weekly allowance at which dispatch stops, e.g. `0.80`. `0` turns the gate off. Below 0 or above 1 is an error and fails closed. |

Off by default: a host without a Claude login would otherwise refuse all
dispatch, and zero-config has to keep working. With the gate off, bridge reads
no credential and makes no call.

Two environment overrides exist for tests, like `BRIDGE_CLAUDE_PROJECTS` and
`BRIDGE_GITHUB_API`: `BRIDGE_CLAUDE_CREDENTIALS` (file path) and
`BRIDGE_ANTHROPIC_API` (base URL).

### Decision: `internal/dispatch`

`BudgetState` gains a `Weekly WeeklyState` field whose zero value means off, so
`ApplyCaps` keeps its signature. The gate is checked before every other bound:

- `weekly-unknown`: the gate is on, and usage is unreadable or the cap invalid.
- `weekly-exhausted 83.0%/80.0%`: used share is at or above the cap.

There is no per-run projection. A run's USD estimate does not convert to a
percentage of the allowance. All dispatches in one tick share one reading, and
the other caps bound how many there are.

`Gates` gains `weeklyOn`, `weeklyKnown`, `weeklyUsedPct`, `weeklyCapPct` and
`weeklyResetsAt`. The journal stores `Gates` already.

### Wiring: `cmd/bridge`

- `runTick` reads the quota after the pause and window exits, so a no-op tick
  stays free. A failure is logged once as a warning with its cause.
- The cockpit preview reads it too, through a 60-second memo, because the
  board's refresh can be triggered at will.
- `bridge dispatch status` makes the call only while the gate is on:

  ```text
  weekly quota: used 83.0% of 80.0% cap, resets 2026-12-24T09:00:00+01:00 (dispatch blocked)
  weekly quota: used 20.0% of 80.0% cap, resets 2026-12-24T09:00:00+01:00
  weekly quota: unreadable (Claude OAuth token expired), dispatch blocked
  weekly quota: gate off (budget.weekly_cap not set)
  ```

  `--json` gains `weekly_gate_active`, `weekly_known`, `weekly_used_percent`,
  `weekly_cap_percent`, `weekly_resets_at` and `weekly_error`.

## Assumptions

- **A1** [high] The weekly bound reads the endpoint's percentage, not a USD sum
  from the reset. Rejected: the first draft's USD sum. The operator chose the
  endpoint on 2026-12-22.
- **A2** [high] Only `weekly_all` is bounded, mapped to the endpoint's
  `seven_day`. Rejected: also bounding `weekly_scoped`. Operator decision.
- **A3** [med] #320 owns the client, the gate and the `dispatch status` line.
  #371 reuses them for its meters. Rejected: waiting for #371, which has no
  plan yet and describes the same gate.
- **A4** [med] The key is `budget.weekly_cap`, off by default. Rejected: #371's
  `budget.weekly_threshold` defaulting to `0.80`, which would stop all dispatch
  on a host without a Claude login (`internal/dispatch/config.go:39-40`
  requires zero-config to work).
- **A5** [med] The gate refuses at `used >= cap` with no per-run projection.
  Rejected: converting `mean_run_cost_usd` to a percentage, which would need
  the calibration this approach removes.
- **A6** [high] Bridge never refreshes the token. Rejected: refreshing an
  expired one. It would write a credential Claude Code owns, which goes beyond
  the approved read.
- **A7** [med] The gate covers every window and autonomous lanes. Rejected:
  tying it to `budget_rung`. The issue's case is nightly dispatch draining the
  week, and the session rung already ignores `Autonomous`
  (`internal/dispatch/caps.go:85-88`).
- **A8** [high] `max_dispatches_per_night` stays. A count cap bounds review
  load, as the issue argues.

## Consequences

- An armed gate depends on a fresh token. If Claude Code has not refreshed it
  on the dispatch host, the whole night is refused with `weekly-unknown`.
- When Anthropic changes the endpoint, an armed gate blocks all dispatch until
  bridge is fixed or `weekly_cap` is set to `0`.
- Usage from other machines and from interactive work now counts, because the
  figure is account-wide.
- Runs still in progress are not in the reading yet. The share above the cap
  absorbs them.
- The cockpit preview uses the current reading even when the previewed window
  opens after the reset, so it can show a block that will be gone by then.
- On macOS, Claude Code may keep the token in the keychain. The gate then
  cannot read it and fails closed.
- #371 no longer needs its own gate, `weekly_threshold` key or `quota-weekly`
  reason. Its remaining scope is the two meters.
- PR #509 (#432) edits the same functions in `cmd/bridge/dispatch.go` and
  `cmd/bridge/pipeline.go`. Whichever lands second needs a small rebase.
