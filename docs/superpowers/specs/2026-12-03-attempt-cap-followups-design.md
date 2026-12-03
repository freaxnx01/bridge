# Attempt-cap follow-ups (#420) — design

Follow-ups to #400 (PR #419), from that PR's pipeline review. Four small changes
to the attempt cap and the cockpit around it.

## Why

#400 made `bridge dispatch` skip issues whose prior pipeline attempts reached
`MAX_ATTEMPTS`. The review left four gaps: the count trusts a hardcoded
identity that #333 will change, one doc invariant is too absolute, the inbox
gained error rows for issues it has no card for, and a capped retry still reads
as an ordinary "retry" card although nothing will retry it.

## Goals

1. **Trusted identities.** The attempt count trusts the logins in
   `BRIDGE_PIPELINE_BOTS` (default `github-actions[bot]`), the same list the
   merge card trusts. Changing that one setting when #333 lands keeps the cap
   working.
2. **Accurate preview wording.** docs/dispatch.md and the #400 CHANGELOG entry
   say the preview matches the tick *for wired repos*; unwired GitHub repos are
   previewed without PRs, milestones or threads.
3. **Inbox errors describe cards.** A failed thread read adds a
   `comments <repo>#<n>` inbox error only when the issue is an inbox
   candidate. Failures on dispatch-only issues stay visible in the preview as
   `comments unreadable`.
4. **Capped retries show as parked.** An inbox candidate whose next action is a
   retry and whose attempts reached the cap is a `parked` card with reason
   `attempt cap N/M`, not a `retry` card.

## Non-goals

- Bridge never writes the `parked` label (unchanged since #367).
- The run-marker trust in `internal/dispatch/runrecord.go`
  (`pipelineReportAuthor`) stays hardcoded. Moving it to the list is a separate
  follow-up.
- No frontend change: the inbox already renders `parked` cards with their
  reason.
- Unwired repos' threads are not read (the wording is fixed instead).

## Approaches considered

- **Identity:** reuse `BRIDGE_PIPELINE_BOTS` (picked) / also move run-marker
  trust (bigger, touches the verdict path) / docs-only (breaks silently on
  #333).
- **Inbox errors:** filter to inbox candidates (picked) / keep the rows and
  test them (the inbox would list errors it shows no card for).
- **Capped retry:** derived `parked` card (picked; no forge writes) / bridge
  applies `parked` (reverses #367) / leave as-is.

## Design

### 1. Trusted identities

- `dispatch.DefaultPipelineBot = "github-actions[bot]"` moves into
  `internal/dispatch` (cmd/bridge's `defaultPipelineBot` uses it).
- `AttemptCount(comments []forge.Comment, bots []string) int`: a report counts
  when its author is in `bots`; an empty `bots` means `[DefaultPipelineBot]`,
  so every existing caller's behaviour holds.
- `dispatch.Config` gains `PipelineBots []string` with tag `json:"-"` (not a
  config-file key). `applyDispatchEnv` sets it from `BRIDGE_PIPELINE_BOTS` via
  the existing `pipelineBots` parser, so `loadDispatchConfig` remains the one
  place dispatch config is resolved.
- `ApplyAttemptCap` takes the bots and `Evaluate` passes
  `in.Config.PipelineBots`; the retry pass (`collectRetries` →
  `retriesForRepo`) receives them alongside `maxAttempts`.

### 2. Wording

docs/dispatch.md "Attempt cap" paragraph and the CHANGELOG #400 entry: the
preview reads the same threads **for wired repos**; an unwired GitHub repo is
previewed without its PRs, milestones and threads, so its Ready badge can
differ from the tick (pre-existing divergence class).

### 3. Inbox errors

`withCommentErrs` adds an entry only for issue numbers whose issue in
`rd.Issues` is an inbox candidate (`isInboxCandidate`). `fetchComments`' doc
comment says so: an inbox candidate's error shows in the inbox, a
dispatch-only issue's surfaces as the preview's `comments unreadable`.

### 4. Capped retries

- `InboxInput` gains `MaxAttempts int` and `Bots []string`.
- `classify`: when the action is `ActionRetry`, `MaxAttempts > 0` and
  `AttemptCapReason(AttemptCount(comments, Bots), MaxAttempts)` is capped, the
  card is `CardParked` with that reason (so it lands in `Inbox.Parked`).
- `cockpit.Sources` gains `MaxAttempts func() int` (nil → 0 → no derived
  parking). `cmd/bridge` wires it to `loadDispatchConfig().Limits.MaxAttempts`
  (0 on a load error, which the preview already reports), so the inbox follows
  the same config as each preview tick. The collector passes it and
  `src.Bots` into `BuildInbox`.
- docs/dispatch.md "What the operator gives up" paragraph and docs/cockpit.md
  are updated: the issue now shows under Parked with `attempt cap N/M`.

## Assumptions

- **A1** [confirmed] Attempt count trusts `BRIDGE_PIPELINE_BOTS` — "Use
  BRIDGE_PIPELINE_BOTS (Recommended)".
- **A2** [confirmed] Inbox comment errors only for inbox candidates — "Inbox:
  card issues only (Recommended)".
- **A3** [confirmed] Capped retry shows as a parked card — "Show as parked card
  (Recommended)".
- **A4** [high] Item 2 is wording only. `fetchIssues` returns before PRs,
  milestones and comments for unwired repos (`internal/cockpit/collector.go`,
  the `!rd.Wired` early return), so the divergence is not new to #400.

## Consequences

- An operator who adds a human login to `BRIDGE_PIPELINE_BOTS` lets that
  person's copied reports count as attempts (overcount → earlier skip). The
  same list already gates merge cards.
- The run-marker trust and the attempt count can now disagree on identity
  until the runrecord follow-up lands.
