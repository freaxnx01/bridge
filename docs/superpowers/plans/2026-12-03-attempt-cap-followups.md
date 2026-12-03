# Attempt-cap follow-ups (#420) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the attempt cap trust `BRIDGE_PIPELINE_BOTS`, keep inbox errors to issues with cards, show capped retries as parked cards, and correct one doc invariant.

**Architecture:** `AttemptCount` takes the trusted logins; they travel in `dispatch.Config.PipelineBots` (resolved in `applyDispatchEnv`) for the CLI tick and the preview, and in `InboxInput.Bots` for the inbox. The inbox derives a `parked` card for a capped retry from the thread it already reads; no forge writes.

**Tech Stack:** Go, stdlib `testing` with hand-rolled fakes.

**Spec:** `docs/superpowers/specs/2026-12-03-attempt-cap-followups-design.md`

## Global Constraints

- Use Test-Driven Development for every task: write a failing test first, watch it fail, implement minimally to pass, verify green.
- Default trusted identity stays `github-actions[bot]`; an empty bot list means exactly that.
- Bridge never writes the `parked` label.
- `internal/dispatch/runrecord.go`'s `pipelineReportAuthor` is not changed.
- No frontend (web/) change.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green.

## Review Focus

- `BRIDGE_PIPELINE_BOTS` unset → attempt count identical to today (only `github-actions[bot]`). Pinned in Task 1.
- A capped retry with `MaxAttempts = 0` (cap disabled) stays a `retry` card. Pinned in Task 3.
- A capped retry whose thread counts reports from an untrusted login only stays a `retry` card. Pinned in Task 3.
- A failed thread read on an inbox candidate still produces its `comments <repo>#<n>` error. Pinned in Task 2.
- A load error of the dispatch config must not panic the collector (`MaxAttempts` → 0). Pinned in Task 3.

---

### Task 1: Trusted identities for the attempt count

**Files:**
- Modify: `internal/dispatch/attempts.go` (`AttemptCount`, `ApplyAttemptCap`, `attemptSkip`)
- Modify: `internal/dispatch/types.go` (`Config.PipelineBots`)
- Modify: `internal/dispatch/evaluate.go:145`
- Modify: `cmd/bridge/merge.go` (`defaultPipelineBot` → `dispatch.DefaultPipelineBot`)
- Modify: `cmd/bridge/dispatch_config.go` (`applyDispatchEnv`)
- Modify: `cmd/bridge/dispatch_retry.go` (`collectRetries`, `retriesForRepo`, `collectRetriesForTick`), `cmd/bridge/dispatch.go:269`
- Modify: `docs/dispatch.md` (Attempt cap paragraph: "Only comments authored by `github-actions[bot]` count" → the logins in `BRIDGE_PIPELINE_BOTS`, default `github-actions[bot]`)
- Test: `internal/dispatch/attempts_test.go`, `cmd/bridge/dispatch_config_test.go`

**Interfaces:**
- Produces: `const dispatch.DefaultPipelineBot = "github-actions[bot]"`
- Produces: `func AttemptCount(comments []forge.Comment, bots []string) int` — empty `bots` ⇒ `[]string{DefaultPipelineBot}`
- Produces: `func ApplyAttemptCap(cs []Candidate, repos []RepoInput, max int, bots []string) ([]Candidate, []Decision)`
- Produces: `Config.PipelineBots []string` with tag `json:"-"`
- Produces: `collectRetries(ctx, gh, repos, now, maxAttempts int, bots []string)` (same extra parameter on `retriesForRepo`, `collectRetriesForTick`)

- [ ] **Step 1: Write the failing tests**

In `attempts_test.go`:
- `TestAttemptCount_ConfiguredBot_Counted`: one report by `"bridge-pipeline[bot]"` with bots `[]string{"bridge-pipeline[bot]"}` → `1`; same comment with bots `nil` → `0`.
- `TestAttemptCount_NilBots_DefaultsToActionsBot`: report by `github-actions[bot]` with bots `nil` → `1`; with bots `[]string{"other[bot]"}` → `0`.
- Update existing `AttemptCount(...)` calls to pass `nil` (behaviour unchanged).

In `dispatch_config_test.go`:
- `TestApplyDispatchEnv_PipelineBots`: getenv returning `"a[bot], b[bot]"` for `BRIDGE_PIPELINE_BOTS` → `cfg.PipelineBots == []string{"a[bot]","b[bot]"}`; unset → `[]string{"github-actions[bot]"}`.

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/dispatch/ ./cmd/bridge/ -run 'AttemptCount|ApplyDispatchEnv'`
Expected: compile failure / FAIL (signature and field missing).

- [ ] **Step 3: Implement**

Author check becomes `slices.Contains(trusted, c.Author)`. `applyDispatchEnv` sets `cfg.PipelineBots = pipelineBots(getenv("BRIDGE_PIPELINE_BOTS"))` before the max-attempts parse. `Evaluate` passes `in.Config.PipelineBots`; `dispatch.go` passes `cfg.PipelineBots` to `collectRetriesForTick`. Update the `AttemptCount` doc comment (trusted logins, ADR-021 rationale unchanged).

- [ ] **Step 4: Run the full suite** — `go test -race ./...` → PASS.

- [ ] **Step 5: Commit** — `feat(dispatch): count attempts from BRIDGE_PIPELINE_BOTS identities (#420)`

### Task 2: Inbox comment errors only for inbox candidates

**Files:**
- Modify: `internal/cockpit/inbox.go` (`withCommentErrs`)
- Modify: `internal/cockpit/collector.go` (`fetchComments` doc comment)
- Test: `internal/cockpit/inbox_test.go`

**Interfaces:**
- Consumes: `isInboxCandidate(labels []string) bool`
- Produces: no signature change.

- [ ] **Step 1: Write the failing test**

`TestBuildInbox_CommentErrOnDispatchOnlyIssue_NotListed`: a wired GitHub `RepoData` with issue #7 (labels: none — a dispatch candidate, not an inbox candidate) and issue #8 (labels `ai-implement`, `ai:failed`), `CommentErrs{7: "boom", 8: "boom"}`. Assert `Errors` has key `comments <owner>/<name>#8` and has no key `comments <owner>/<name>#7`.

- [ ] **Step 2: Run** — `go test ./internal/cockpit/ -run CommentErrOnDispatchOnlyIssue` → FAIL (#7 listed).

- [ ] **Step 3: Implement** — `withCommentErrs` skips a number unless the matching issue in `rd.Issues` passes `isInboxCandidate`. Doc comment on `fetchComments`: an inbox candidate's error shows in the inbox; a dispatch-only issue's surfaces as the preview's `comments unreadable`.

- [ ] **Step 4: Run the full suite** — `go test -race ./...` → PASS.

- [ ] **Step 5: Commit** — `fix(cockpit): keep inbox comment errors to issues with cards (#420)`

### Task 3: Capped retries show as parked cards

**Files:**
- Modify: `internal/cockpit/inbox.go` (`InboxInput`, `BuildInbox`, `classify`)
- Modify: `internal/cockpit/collector.go` (`Sources.MaxAttempts`, the `BuildInbox` call near line 1001)
- Modify: `cmd/bridge/pipeline.go` (`cockpitSources`: wire `MaxAttempts`)
- Modify: `docs/dispatch.md` ("What the operator gives up" paragraph), `docs/cockpit.md` (Parked section: capped retries appear with `attempt cap N/M`)
- Test: `internal/cockpit/inbox_test.go`, `internal/cockpit/collector_test.go`

**Interfaces:**
- Consumes: `dispatch.AttemptCount(comments, bots)`, `dispatch.AttemptCapReason(count, max)` from Task 1
- Produces: `InboxInput{Repos, Now, MaxAttempts int, Bots []string}`
- Produces: `Sources.MaxAttempts func() int` — nil ⇒ 0

- [ ] **Step 1: Write the failing tests**

Table test `TestBuildInbox_RetryAtAttemptCap` in `inbox_test.go`. Fixture: wired GitHub repo, issue labelled `ai-implement` + `ai:failed` whose thread makes `NextAction` a retry (reuse the existing retry-card fixture helper), plus two `## ai-implement run` reports with non-zero turns/cost.
- reports by `github-actions[bot]`, `MaxAttempts: 2`, `Bots: nil` → card in `Parked`, `Kind == "parked"`, `Reason == "attempt cap 2/2"`, not in `Cards`.
- same, `MaxAttempts: 0` → `retry` card in `Cards`.
- same, `MaxAttempts: 3` → `retry` card.
- reports by `someone`, `MaxAttempts: 2` → `retry` card.

In `collector_test.go`: `TestCollector_Inbox_NilMaxAttempts_NoDerivedParking` — Sources without `MaxAttempts`, the same capped fixture → a `retry` card and no panic.

- [ ] **Step 2: Run** — `go test ./internal/cockpit/ -run 'RetryAtAttemptCap|NilMaxAttempts'` → FAIL.

- [ ] **Step 3: Implement**

`classify` receives `InboxInput`'s `MaxAttempts`/`Bots` (pass a small struct or the input; keep `classify` ≤ ~20 lines by extracting `cappedRetry(action, comments, max, bots) (string, bool)`). On capped: `Kind = CardParked`, `Reason` = the cap reason. Collector passes `c.src.Bots` and `maxAttempts()` (0 when `src.MaxAttempts` is nil). `cockpitSources` sets `MaxAttempts` to a func calling `loadDispatchConfig()` and returning `cfg.Limits.MaxAttempts`, or 0 on error.

- [ ] **Step 4: Run the full suite** — `go test -race ./...` → PASS.

- [ ] **Step 5: Commit** — `feat(cockpit): show a retry at the attempt cap as a parked card (#420)`

### Task 4: Preview wording and CHANGELOG

**Files:**
- Modify: `docs/dispatch.md` (Attempt cap paragraph, sentence "The cockpit's preview reads the same threads, so its Ready column cannot show 'dispatch' for an issue the tick skips.")
- Modify: `CHANGELOG.md` (#400 entry's last sentence; new `[Unreleased]` entries for #420)

- [ ] **Step 1: Edit docs** — replace the sentence with: "For wired repos the cockpit's preview reads the same threads, so its Ready column cannot show "dispatch" for an issue the tick skips. An unwired GitHub repo is previewed without its PRs, milestones and threads, so its badge can differ from the tick." Apply the same qualifier to the CHANGELOG #400 sentence. Add `[Unreleased]` entries: Changed — attempt count trusts `BRIDGE_PIPELINE_BOTS`; Changed — a retry at the attempt cap shows under Parked as `attempt cap N/M`; Fixed — inbox no longer lists comment errors for issues without a card. Each ends with `(#420)`.

- [ ] **Step 2: Verify** — `grep -n "wired repos" docs/dispatch.md CHANGELOG.md` shows both; `go test ./...` still PASS.

- [ ] **Step 3: Commit** — `docs(dispatch): scope the preview invariant to wired repos (#420)`
