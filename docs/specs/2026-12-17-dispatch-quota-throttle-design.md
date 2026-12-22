# Quota meters in `bridge status` and the cockpit header (#371)

**Issue:** [#371](https://github.com/freaxnx01/bridge/issues/371)
**Status:** Ready for implementation after #320. Rewritten 2026-12-22. The first
draft (2026-12-17) also designed the throttle; #320 now owns that part.
**Operator decision (2026-12-22):** the usage source is the OAuth usage
endpoint, with the token read from `~/.claude/.credentials.json`.

## Problem

Issue #371 asks for a throttle and for a usage meter. The throttle is planned in
#320: the endpoint client (`internal/quota`), the gate (`budget.weekly_cap`),
the skip reasons and the line in `bridge dispatch status`
([spec](../superpowers/specs/2026-12-17-dispatch-weekly-budget-design.md),
[plan](../superpowers/plans/2026-12-22-dispatch-weekly-quota.md)).

What is left is visibility. After #320 the reading appears only in
`bridge dispatch status`. The operator should see it where they already look:
`bridge status` and the cockpit header.

## Goals

- `bridge status` (text, `--slim` and `--json`) shows weekly usage against the
  cap, and the 5-hour figure.
- The cockpit header shows the same meter in every area.
- One endpoint, `GET /api/usage/quota`, serves the meter. #384 can reuse it.

## Non-goals

- The gate, its key, its skip reasons and `bridge dispatch status` (#320).
- Bounding the 5-hour window from the endpoint. It is shown, never enforced.
- `weekly_scoped`, several accounts, a usage history, the digest line (#384).
- Refreshing the token.

## Approaches

| | Approach | Trade-off |
|---|---|---|
| **A (chosen)** | One meter value, built once in `cmd/bridge`, rendered by `status` and served over HTTP | Two thin renderers and no second policy. Depends on #320. |
| B | #371 builds its own client and gate, as the first draft said | Duplicates #320 and gives two config keys for one limit. |
| C | Put the figure on the pipeline board payload | No new endpoint, but the board loads only in the Pipeline area and the reading would age with its 10-minute refresh. |

## Design

### Source

`quota.Weekly` gains `FiveHourPercent *float64`, read from
`five_hour.utilization`. Nil means "not reported". A null, missing or malformed
`five_hour` gives nil and never an error: this figure is only shown, and it must
not be able to trip the gate.

### The meter

| State | When |
|---|---|
| `off` | `budget.weekly_cap` is `0`. No credential read, no network call. |
| `ok` | Weekly usage is known and below the cap. |
| `blocked` | Weekly usage is at or above the cap. |
| `unknown` | The gate is on and usage is unreadable, or the cap is invalid. |

The state comes from #320's `dispatch.NewWeeklyState`, so the meter cannot
disagree with the gate. `unknown` carries a short cause code: `no_credentials`,
`token_expired`, `http_error`, `invalid_cap` or `unavailable`. The full error
stays local, because #320's error can contain a path under the home directory
and the endpoint is open on the LAN.

### `bridge status`

```text
sessions:  2
presence:  auto
unpushed:  0
version:   bridge v1.2.3
quota:     weekly 41.0% of 80.0% cap, 5h 3.0%, resets 2026-12-24T09:00:00+01:00
```

- Blocked appends ` (dispatch blocked)`.
- Unknown prints `quota:     unreadable (<cause>), dispatch blocked`.
- Off prints no line, and `--json` has no `quota` key. Hosts that do not
  dispatch see no change.
- The call has a 3-second limit, and a failure never changes the exit code.

### `GET /api/usage/quota`

```json
{"state": "ok", "weeklyUsedPct": 41, "weeklyCapPct": 80,
 "resetsAt": "2026-12-24T08:00:00Z", "fiveHourPct": 3,
 "checkedAt": "2026-12-22T10:00:00Z"}
```

Read-only and open, like `GET /api/usage/weekly`. It shares one 60-second memo
with the dispatch preview, so an open cockpit costs at most about one Anthropic
call per minute. The read is detached from the request: a browser that
disconnects must not leave a cancelled result in the shared memo, which would
show the whole preview as `weekly-unknown`.

### Cockpit header

See the [wireframe](../design/quota-meter/wireframe.md) and
[flow](../design/quota-meter/flow.md). The meter joins the existing signals
(stale sources, dispatch paused). It polls every 60 seconds.

## Assumptions

- **A1** [high] #320 owns the gate and #371 only adds the meters. Rejected: a
  second gate with `budget.weekly_threshold`, as the first draft had it. #320's
  plan already covers it with the source the operator chose
  (`docs/superpowers/specs/2026-12-17-dispatch-weekly-budget-design.md`, A3).
- **A2** [med] The meters are off while `budget.weekly_cap` is `0`. Rejected:
  showing usage without a cap. #320 promises no credential read and no network
  call in that state.
- **A3** [med] The 5-hour figure is shown but never enforced. The operator's
  decision names both figures and #384 needs both. Rejected: weekly only.
- **A4** [med] The wireframe in `docs/design/quota-meter/` is a proposal nobody
  has reviewed. Dispatching this issue approves it. Rejected: blocking on an
  approval round. #452 and #370 were handled the same way.
- **A5** [med] `bridge status` makes a live call of at most 3 seconds while the
  gate is on. Rejected: a cache file, which adds state for a command run by hand.
- **A6** [med] The endpoint is open, like `GET /api/usage/weekly`. Rejected: a
  token, which would leave the header empty until the operator enters one.
- **A7** [high] `bridge dispatch --json` keeps its shape. It is a bare array of
  decisions, so a usage field would break consumers. The skip reason carries the
  numbers (#320).

## Consequences

- This issue lands after #320. Nothing in `Eligible`
  (`internal/dispatch/eligible.go`) enforces that until #439 is built, so a
  dispatch before then stops at the plan's precondition check.
- `bridge status` was purely local. With the gate on it can take up to 3 seconds
  longer when the endpoint is slow.
- Anyone who can reach the cockpit can see how much of the quota is used.
- The figure in the header can be about two minutes old: up to 60 s in the memo
  plus up to 60 s until the next poll.
- #384 can read `/api/usage/quota` and needs no meter of its own.
