# Dispatch respects the pipeline attempt cap — design

Issue: [#400](https://github.com/freaxnx01/bridge/issues/400)

## Intent

On 2026-11-13 18:00 the dispatch timer labelled agent-workflow#366 `ai-implement`.
The issue had already been dispatched twice without shipping, so the pipeline's
`check-attempt-cap.sh` (`MAX_ATTEMPTS=2`) parked it the same minute. Bridge could
not see the attempt count, so it spent a tick slot, a label write and a pipeline
start on an issue certain to be parked.

Bridge should count prior attempts the same way the pipeline does and skip an
issue that has reached the cap, with the reason `attempt cap N/M`.

## Goals

- A fresh candidate (new dispatch) whose prior attempts reach the cap is skipped
  with reason `attempt cap <count>/<max>` and never labelled.
- A retry-pass candidate (re-dispatch of an `ai:failed` issue) is skipped the same
  way.
- The count is the pipeline's count: `## ai-implement run` reports minus
  non-starts (0 turns **and** $0.00), exactly as `check-attempt-cap.sh` defines it.
- The cap value is configurable: `limits.max_attempts` in `dispatch.json`,
  overridable by the env var `BRIDGE_DISPATCH_MAX_ATTEMPTS`, default `2`.
  `0` (or negative) disables the check, like the pipeline's `max-attempts: 0`.
- The cockpit's live preview and the CLI tick agree: both go through
  `dispatch.Evaluate`, and both producers feed it the comment threads.

## Non-goals

- The non-start cap (`MAX_NON_STARTS=5`). The issue asks for the attempt cap only.
- Parking or labelling anything. Bridge only declines to dispatch; the pipeline
  stays the only thing that parks.
- Reading the per-repo Actions variable or `agent.yml` for the cap value.
- Changing the cockpit inbox's retry cards.

## Approaches considered

1. **Count run markers (`<!-- ai-run: ... -->`, `counts: true`).** Cleanest data,
   already parsed by `dispatch.Runs`. Rejected as the sole source: markers arrived
   with agent-workflow#585, and agent-workflow#366's two reports (2026-09-18) carry
   no marker. Counting markers alone would not have prevented the incident the
   issue cites.
2. **Port `check-attempt-cap.sh`'s text rule (chosen).** Heading
   `## ai-implement run`, non-start = `Turns:** 0` and `Cost:** $0`. Works on
   reports with and without a marker, and is by construction the rule the cap
   applies.
3. **Ask the pipeline (dry-run the cap script).** Needs a workflow run per
   candidate. Far too expensive for a half-hourly tick.

## Design

### Counting (`internal/dispatch/attempts.go`, new, pure)

```go
const runReportHeading = "## ai-implement run"

// IsNonStartReport: the body states 0 turns AND $0.00. Both fields must be
// present and parse; anything else fails closed (counts as an attempt).
func IsNonStartReport(body string) bool

// AttemptCount counts the pipeline's own run reports that were real attempts.
func AttemptCount(comments []forge.Comment) int

// AttemptCapReason returns ("attempt cap <count>/<max>", true) when max > 0
// and count >= max; ("", false) otherwise.
func AttemptCapReason(count, max int) (string, bool)
```

- Regexes mirror the jq `capture` calls: `Turns:\*\* ([0-9]+)` and
  `Cost:\*\* \$([0-9.]+)`; the first match of each is used, like `capture`.
- Only comments by `github-actions[bot]` (the existing `pipelineReportAuthor`)
  count. The cap counts any author; bridge's ADR-021 trust rule does not.
  Consequence: bridge can undercount (fail open: one wasted tick, today's
  behaviour) but never overcount (which would stall an issue silently).
- `## ai-implement paused` reports are excluded by the heading test, as in the cap.

### Config

- `Limits.MaxAttempts int \`json:"max_attempts"\``; `DefaultConfig` sets `2`.
  An absent key keeps `2` (LoadConfig unmarshals over defaults); an explicit `0`
  disables.
- `cmd/bridge/dispatch_config.go` (new): `loadDispatchConfig()` =
  `dispatch.LoadConfig(dispatchConfigPath())` then
  `applyDispatchEnv(cfg, os.Getenv)`. `BRIDGE_DISPATCH_MAX_ATTEMPTS`, when set,
  must be an integer `>= 0`, otherwise the load fails with an error naming the
  variable. The env read stays in `cmd/bridge`: `internal/dispatch` promises no
  env, clock or filesystem access beyond `LoadConfig`/`ReadState`.
- The three `dispatch.LoadConfig(dispatchConfigPath())` call sites
  (`runDispatch`, `runDispatchStatus`, `previewTick`) switch to it.

### Fresh candidates (`dispatch.Evaluate`)

- `RepoInput` gains `Comments map[int][]forge.Comment` and
  `CommentErrs map[int]string`, keyed by issue number — the same shape as
  `cockpit.RepoData`.
- New `ApplyAttemptCap(cs []Candidate, repos []RepoInput, max int) ([]Candidate, []Decision)`:
  - `max <= 0` → everything kept.
  - A `CommentErrs` entry for the issue → skip, reason `comments unreadable`.
    Fail closed for this tick, like the retry pass's `issue unreadable`.
  - Otherwise count `AttemptCount(Comments[n])` (a missing entry counts 0, which
    keeps every existing caller and test unchanged) and skip with
    `AttemptCapReason` when reached.
- `orderedCandidates` applies it to the fresh list after `CollectCandidates` and
  before `Order`; the skips are appended to the tick's decisions after the retry
  skips, with lanes resolved (same as `lanedSkips`). They never reach `ApplyCaps`,
  so they spend no per-repo, night or lane slot.
- `Eligible` keeps its signature: it is called from `board.go`'s `gate` without
  comments, and the cockpit Ready card shows the reason through the preview
  decision (`judged`).

### Producers

- **CLI tick** (`fetchRepoInputs`): after PRs, call
  `fillCandidateComments(ctx, gh, &in)`, which runs
  `dispatch.CollectCandidates([]RepoInput{in})` and fetches `GetIssue` for each
  eligible issue only, recording comments or the error. Cost: one call per
  eligible issue per tick (typically 0–5).
- **Cockpit collector** (`fetchComments`): also fetch, through the existing
  Updated-keyed cache, the threads of issues that are dispatch-eligible
  (`dispatch.CollectCandidates` over the repo's issues, milestones and PRs).
  `dispatchInputs` copies `Comments` and `CommentErrs` into `RepoInput`.

### Retry pass (`cmd/bridge/dispatch_retry.go`)

`collectRetries`, `retriesForRepo` and `collectRetriesForTick` take
`maxAttempts int`. After `NextAction` returns `ActionRetry`, the pass computes
`AttemptCount(comments)` from the thread it already fetched and skips with the
cap reason when reached. No extra API call.

## Testing

- `attempts_test.go`: non-start detection table (0/$0.00 → non-start; 0/$0.12,
  5/$0.00, missing fields, `Turns:** 12 / cap 40`), `AttemptCount` with paused
  reports, foreign authors, marker-only bodies, and #366's real shape;
  `AttemptCapReason` at 1/2, 2/2, 3/2, max 0.
- `config_test.go`: default 2; file `0` disables; absent key keeps 2.
- `evaluate_test.go`: capped fresh issue skipped with `attempt cap 2/2` and does
  not consume `per_repo`; `CommentErrs` → `comments unreadable`; `max_attempts 0`
  dispatches.
- `cmd/bridge`: env override and invalid value; `fillCandidateComments` fetches
  only eligible issues and records errors; retry pass skip at cap.
- `cockpit`: collector fetches ready issues' threads and the preview input
  carries them.

## Docs

`docs/dispatch.md`: config table row for `limits.max_attempts` plus the env
override, and one paragraph on the skip reasons `attempt cap N/M` and
`comments unreadable`.
