# Dispatch rework counters (#404) Implementation Plan

> **For agentic workers:** implement task-by-task, TDD. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Count rework per repo over a window — attempts per completed pipeline issue (median/max), `parked` transitions, agent PRs closed unmerged, issues reopened after an agent merge, issues sent back to `needs-enrichment`/`needs-human` after `ai-implement` — and expose them in `bridge dispatch status --json`, `GET /api/dispatch/rework` and the cockpit's Dispatcher area.

**Architecture:** Two new GitHub reads (repo issue event stream, closed PRs since) join #403's `ListClosedIssuesSince`/`IssueTimeline`. A new pure `internal/rework` package turns them into dated `Fact`s (`Collect`, `CollectAll`) and aggregates facts into per-repo counters (`Summarize`). The CLI collects live for `--days`; `serve` collects a 30-day fact snapshot on an hourly collector source and filters per request. The repo set is the last tick's journal `repos` (#402's `lastTickRepos`). Nothing in the dispatch tick imports `internal/rework`.

**Tech Stack:** Go (stdlib `testing`, `httptest`, table-driven, hand-rolled fakes — no testify), Svelte 5 + vitest.

**Spec:** `docs/superpowers/specs/2026-12-17-dispatch-rework-counters-design.md`

## Prerequisite — dispatch after #403 (and #402) land

This plan **uses, and does not define**, these symbols from #403 (plan `docs/superpowers/plans/2026-12-17-cockpit-flow-timeline.md`, Tasks 2, 3, 6) and #402 (plan `docs/superpowers/plans/2026-12-17-cockpit-preview-tick-scope.md`, Task 2):

- `forge.Issue.Closed time.Time`, `forge.Issue.StateReason string`
- `(*forge.GithubClient).ListClosedIssuesSince(ctx, owner, repo string, since time.Time) ([]forge.Issue, error)`
- `(*forge.GithubClient).IssueTimeline(ctx, owner, repo string, number int) ([]forge.TimelineEvent, error)`
- `forge.TimelineEvent{Event, Label, Actor, Body string; Created time.Time}`
- `cockpit.Intervals.Flow` and the `flow` source's ticker pattern in `internal/cockpit/collector.go`
- `lastTickRepos(records []dispatch.JournalRecord) ([]string, bool)` in `cmd/bridge/dispatch_scope.go`

If any is missing on `main`, stop and report "blocked on #403/#402" — do not re-implement them here.

## Global Constraints

- No new Go module, no new npm package, no persisted state.
- Window: `--days` / `?days=` integer 1–30, default 7. `serve` lookback 30 days (`reworkLookback = 30 * 24 * time.Hour`), refresh 1 h (`Intervals.Rework`).
- Marker/report trust: author `github-actions[bot]` exactly (`dispatch.DefaultPipelineBot`). Agent-PR trust: the configured bots (`BRIDGE_PIPELINE_BOTS`), empty = `github-actions[bot]`, matched case-insensitively.
- Fact kinds (JSON, exact): `completed`, `parked`, `pr-closed-unmerged`, `reopened-after-merge`, `back-to-enrichment`.
- Counter JSON keys (exact): `repo`, `completedIssues`, `attemptsMedian` (null when 0 completed), `attemptsMax`, `attemptsFromReports`, `parkedTransitions`, `agentPRsClosedUnmerged`, `reopenedAfterAgentMerge`, `backToEnrichment`.
- `scope` is `"tick"` or `"unknown"`.
- Read-only: no label, comment or state write. `internal/dispatch` must not import `internal/rework`.
- A repo whose reads fail appears in `errors`, never as a zero row.
- `GET /api/dispatch/rework` never calls a forge.
- Do not commit a rebuilt `internal/web/dist`.
- After every Go task: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` green. After the web task: `npm test` in `web/` green.

## Review Focus

- An issue with markers *and* older pre-marker reports: the newest marker's lifetime `attempt` wins, no double count — Task 3 test `TestIssueAttempts_MarkerAndOlderReports_MarkerWins`.
- A forged marker or report from a human account: ignored — Task 3 test `TestIssueAttempts_UntrustedAuthor_Ignored`.
- An issue labeled `needs-human` twice after `ai-implement`: counted once — Task 3 test `TestCollect_BackToEnrichment_OncePerIssue`.
- No journal yet on the host: `scope: "unknown"`, no forge read, exit 0 — Task 5 test `TestReworkTargets_NoJournal_ScopeUnknown`.
- A repo read failure after a good `serve` run keeps the previous facts and reports the error — Task 6 test `TestCollector_ReworkRepoError_KeepsLastGood`.

---

### Task 1: Closed PRs with close/merge times

**Files:** `internal/forge/client.go`, `internal/forge/github.go`, `internal/forge/github_test.go`

**Interfaces:**
- Produces: `forge.PullRequest.Closed time.Time` (`json:"closed,omitzero"`), `forge.PullRequest.MergedAt time.Time` (`json:"merged_at,omitzero"`); `func (c *GithubClient) ListClosedPullRequestsSince(ctx context.Context, owner, repo string, since time.Time) ([]PullRequest, error)`.

- [ ] **Step 1: Write the failing tests** (httptest server, style of existing `github_test.go`):
  - `TestGithubListClosedPullRequestsSince_FiltersByClosedAt`: one page with PRs closed 2 d and 10 d ago, `since` = 7 d ago → only the first; `Closed` and (for a merged one) `MergedAt` set, `Merged == true` iff `merged_at` non-null.
  - `TestGithubListClosedPullRequestsSince_StopsPagingPastSince`: page 1 full (100 entries, `Link: rel="next"`) whose last entry has `updated_at < since` → page 2 is never requested.
  - `TestGithubListClosedPullRequestsSince_PageBound`: endless `next` links → stops after `maxCommentPages` requests.
  - `TestGithubListClosedPullRequestsSince_Query`: request path is `/repos/o/r/pulls?state=closed&sort=updated&direction=desc&per_page=100`.
- [ ] **Step 2: Run** `go test ./internal/forge -run ClosedPullRequests` — FAIL.
- [ ] **Step 3: Implement** — `ghPull` gains `ClosedAt *time.Time json:"closed_at"`; `toPullRequest` fills `Closed`/`MergedAt` (zero when nil). Page with the same `Link`-header helper the comment listing uses.
- [ ] **Step 4: Run** `go test -race ./internal/forge` — PASS.
- [ ] **Step 5: Commit** `feat(forge): list closed GitHub PRs since a time`

### Task 2: Repo issue event stream

**Files:** `internal/forge/client.go`, `internal/forge/github.go`, `internal/forge/github_test.go`

**Interfaces:**
- Produces:

```go
type RepoIssueEvent struct {
	Event   string    `json:"event"`
	Label   string    `json:"label,omitempty"`
	Number  int       `json:"number"`
	IsPR    bool      `json:"is_pr,omitempty"`
	Created time.Time `json:"created"`
}
func (c *GithubClient) ListRepoIssueEventsSince(ctx context.Context, owner, repo string, since time.Time) ([]RepoIssueEvent, error)
```

- [ ] **Step 1: Write the failing tests**:
  - `TestGithubListRepoIssueEventsSince_Decodes`: JSON entries `{"event":"labeled","label":{"name":"parked"},"created_at":…,"issue":{"number":5}}` and one with `"issue":{"number":6,"pull_request":{}}` → `Label "parked"`, `Number 5`, second `IsPR true`.
  - `TestGithubListRepoIssueEventsSince_StopsAtSince`: newest-first page; entries older than `since` dropped and no next page requested once one is older.
  - `TestGithubListRepoIssueEventsSince_PageBound`: endless `next` → at most `maxCommentPages` requests.
  - `TestGithubListRepoIssueEventsSince_Path`: `/repos/o/r/issues/events?per_page=100`.
- [ ] **Step 2: Run** `go test ./internal/forge -run RepoIssueEvents` — FAIL.
- [ ] **Step 3: Implement** with the shared paging helper; owner/repo path-escaped.
- [ ] **Step 4: Run** `go test -race ./internal/forge` — PASS.
- [ ] **Step 5: Commit** `feat(forge): read a GitHub repo's issue event stream`

### Task 3: `internal/rework` — attempts and facts

**Files:** `internal/rework/rework.go`, `internal/rework/attempts.go`, `internal/rework/attempts_test.go`, `internal/rework/collect.go`, `internal/rework/collect_test.go`

**Interfaces:**
- Consumes: Tasks 1–2; #403's `IssueTimeline`/`ListClosedIssuesSince`; `dispatch.ParseRunMarker`, `dispatch.Runs`, `dispatch.AttemptCount`, `dispatch.ClosesIssue`, `dispatch.DefaultPipelineBot`.
- Produces:

```go
type Kind string
const (
	KindCompleted          Kind = "completed"
	KindParked             Kind = "parked"
	KindPRClosedUnmerged   Kind = "pr-closed-unmerged"
	KindReopenedAfterMerge Kind = "reopened-after-merge"
	KindBackToEnrichment   Kind = "back-to-enrichment"
)
type Fact struct {
	Repo         string    `json:"repo"`
	Number       int       `json:"number"`
	Kind         Kind      `json:"kind"`
	At           time.Time `json:"at"`
	Attempts     int       `json:"attempts,omitempty"`
	AttemptsFrom string    `json:"attemptsFrom,omitempty"` // "marker" | "reports"
	Label        string    `json:"label,omitempty"`
}
type Reader interface {
	ListClosedIssuesSince(ctx context.Context, owner, repo string, since time.Time) ([]forge.Issue, error)
	IssueTimeline(ctx context.Context, owner, repo string, number int) ([]forge.TimelineEvent, error)
	ListRepoIssueEventsSince(ctx context.Context, owner, repo string, since time.Time) ([]forge.RepoIssueEvent, error)
	ListClosedPullRequestsSince(ctx context.Context, owner, repo string, since time.Time) ([]forge.PullRequest, error)
	GetPullRequest(ctx context.Context, owner, repo string, number int) (forge.PullRequest, error)
}
func IssueAttempts(comments []forge.Comment) (n int, from string, ok bool)
func Comments(events []forge.TimelineEvent) []forge.Comment // "commented" events → Comment{Author: Actor, Body, Created}
func Collect(ctx context.Context, rd Reader, owner, repo string, since time.Time, bots []string) ([]Fact, error)
```

`Fact.Repo` is `"owner/name"`.

- [ ] **Step 1: Write the failing `IssueAttempts` tests** (table-driven, `attempts_test.go`), comments built with helpers `report(author, body, at)` and `marker(json)`:
  - `TestIssueAttempts_NewestMarkerAttempt`: markers `attempt 1` then `attempt 2` from `github-actions[bot]` → `2, "marker", true`.
  - `TestIssueAttempts_MarkerAndOlderReports_MarkerWins`: two unmarked `## ai-implement run` reports, then one marker `attempt 3` → `3, "marker", true` (not 5, not 1).
  - `TestIssueAttempts_MarkerAttemptZero_FallsBackToReports`: one report whose marker has `"attempt":0` plus one unmarked report with `Turns:** 12` / `Cost:** $1.20` → `"reports"`, n = `dispatch.AttemptCount` of the same comments (2).
  - `TestIssueAttempts_ReportsOnly_NonStartExcluded`: reports with `Turns:** 0`/`Cost:** $0.00` and one real → `1, "reports", true`.
  - `TestIssueAttempts_UntrustedAuthor_Ignored`: a valid marker `attempt 4` authored by `someuser` and nothing else → `ok == false`.
  - `TestIssueAttempts_NoReports_NotOK`: plain comments → `0, "", false`.
- [ ] **Step 2: Run** `go test ./internal/rework -run IssueAttempts` — FAIL.
- [ ] **Step 3: Implement** `IssueAttempts` in `attempts.go` per spec rules 1–4; reuse `dispatch.Runs` (already trusts `github-actions[bot]` only) for the marker branch and `dispatch.AttemptCount(comments, []string{dispatch.DefaultPipelineBot})` for the fallback. `rework.go` holds `Kind`, `Fact`, `Reader`.
- [ ] **Step 4: Run** `go test ./internal/rework -run IssueAttempts` — PASS.
- [ ] **Step 5: Write the failing `Collect` tests** (`collect_test.go`) with a hand-rolled `fakeReader` (maps keyed by number, a call counter per method, an optional error per method):
  - `TestCollect_Completed`: closed issue 5 (`StateReason "completed"`, `Closed` 2 d ago) whose timeline has `labeled ai-implement` and a trusted marker `attempt 2` → one `Fact{Kind: completed, Number: 5, At: Closed, Attempts: 2, AttemptsFrom: "marker"}`.
  - `TestCollect_Completed_SkipsNotPlannedAndNonPipeline`: issue 6 `not_planned`; issue 7 completed but never labeled `ai-implement`; issue 8 labeled but no trusted report → no facts.
  - `TestCollect_Parked`: events `labeled parked` on issue 9 twice and on PR 10 (`IsPR`) once → two `parked` facts for 9, none for 10; no timeline read for parks.
  - `TestCollect_BackToEnrichment_OncePerIssue`: event stream has `labeled needs-human` twice on issue 11; its timeline has `labeled ai-implement` before both → exactly one fact, `At` = first relabel, `Label "needs-human"`.
  - `TestCollect_BackToEnrichment_RequiresPriorAiImplement`: `labeled needs-enrichment` with no earlier `ai-implement` in the timeline → no fact.
  - `TestCollect_ReopenedAfterMerge`: `reopened` event on issue 12; timeline has a trusted marker `pr 40` before it; `GetPullRequest(40)` returns merged, author `github-actions[bot]`, body `Closes #12`, `MergedAt` before the reopen → one fact at the reopen.
  - `TestCollect_ReopenedAfterMerge_NotMergedOrUntrusted`: same with PR unmerged; again with PR author `someuser` → no fact.
  - `TestCollect_PRClosedUnmerged`: closed PRs — 41 unmerged by `github-actions[bot]` closing `#3`; 42 merged; 43 unmerged by `someuser`; 44 unmerged by the bot without a closing keyword → one fact for 41, `At` = `Closed`. Variant with `bots = ["my-app[bot]"]` and PR author `My-App[bot]` → counted.
  - `TestCollect_TimelineReadOncePerIssue`: issue 13 both completed and reopened-candidate → `IssueTimeline(13)` called once.
  - `TestCollect_ReadError_FailsRepo`: `ListRepoIssueEventsSince` errors → `nil, err`.
- [ ] **Step 6: Run** `go test ./internal/rework -run Collect` — FAIL.
- [ ] **Step 7: Implement** `Collect` and `Comments` in `collect.go`: read the event stream, closed issues and closed PRs once each; memoize timelines per number in a local map; derive facts per the spec's Facts table; sort facts by `(At, Number, Kind)`.
- [ ] **Step 8: Run** `go test -race ./internal/rework` — PASS.
- [ ] **Step 9: Commit** `feat(rework): derive rework facts from forge data`

### Task 4: `internal/rework` — summary and multi-repo collection

**Files:** `internal/rework/summary.go`, `internal/rework/summary_test.go`

**Interfaces:**
- Consumes: `Fact`, `Reader`, `Collect` (Task 3).
- Produces:

```go
type RepoCounters struct { /* fields and JSON keys exactly as in the spec */ }
type RepoError struct {
	Repo  string `json:"repo"`
	Error string `json:"error"`
}
type Target struct {
	Owner, Name string
	Reader      Reader
}
type Collected struct {
	Scope  string      // "tick" | "unknown"
	Repos  []string    // "owner/name", sorted
	Facts  []Fact
	Errors []RepoError // sorted by Repo
}
type Report struct {
	Days   int            `json:"days"`
	Since  time.Time      `json:"since"`
	Scope  string         `json:"scope"`
	Repos  []RepoCounters `json:"repos"`
	Errors []RepoError    `json:"errors"`
}
const ScopeTick, ScopeUnknown = "tick", "unknown"
func Summarize(facts []Fact, repos []string, since time.Time) []RepoCounters
func CollectAll(ctx context.Context, targets []Target, since time.Time, bots []string) Collected // Scope "tick"; at most 4 repos concurrently via golang.org/x/sync/errgroup SetLimit(4) (already in go.mod); a repo error goes to Errors, never aborts the group
func NewReport(c Collected, days int, now time.Time) Report // Since = now − days; Repos excludes errored repos; slices never nil
```

- [ ] **Step 1: Write the failing tests**:
  - `TestSummarize_MedianAndMax`: completed attempts 1, 3, 2 → median `2`, max `3`; 1, 2, 3, 4 → median `2.5`.
  - `TestSummarize_NoCompleted_NullMedian`: a repo with only a park → `AttemptsMedian == nil`, `AttemptsMax 0`, `ParkedTransitions 1`; JSON contains `"attemptsMedian":null`.
  - `TestSummarize_WindowFilter`: facts at 2 d and 10 d ago, `since` 7 d ago → only the first counted.
  - `TestSummarize_OneRowPerRepoSorted`: repos `["b/x","a/y"]`, facts only for `b/x` → two rows, `a/y` first, all zero.
  - `TestSummarize_AttemptsFromReports`: two completed facts, one `"reports"` → `AttemptsFromReports 1`.
  - `TestCollectAll_ErrorRepoListedNotZeroed`: two targets, one reader erroring → `Errors` has it, `Repos` lists both, `NewReport(...).Repos` has only the good one.
  - `TestNewReport_EmptySlicesNotNil`: zero `Collected{Scope: "unknown"}` → JSON `"repos":[]`, `"errors":[]`, `"scope":"unknown"`.
- [ ] **Step 2: Run** `go test ./internal/rework -run 'Summarize|CollectAll|NewReport'` — FAIL.
- [ ] **Step 3: Implement** in `summary.go`.
- [ ] **Step 4: Run** `go test -race ./internal/rework` — PASS. Also confirm `go list -deps ./internal/dispatch | grep internal/rework` prints nothing.
- [ ] **Step 5: Commit** `feat(rework): per-repo rework counters`

### Task 5: `bridge dispatch status --json` rework object

**Files:** `cmd/bridge/dispatch_rework.go`, `cmd/bridge/dispatch_rework_test.go`, `cmd/bridge/dispatch.go`, `docs/dispatch.md`

**Interfaces:**
- Consumes: `rework.Target`, `rework.CollectAll`, `rework.NewReport`, `rework.Collected` (Task 4); #402's `lastTickRepos`; `dispatch.ReadJournal`, `dispatchJournalDir()`, `discoverAllRoots()`, `clientFor`, `pipelineBots(os.Getenv(envPipelineBots))`.
- Produces:

```go
// reworkTargets intersects discovered GitHub repos having a client with the
// newest journal record's repos. ok=false (scope unknown) when no record has a list.
func reworkTargets(repos []core.Repo, records []dispatch.JournalRecord, readerFor func(core.Repo) rework.Reader) (targets []rework.Target, ok bool)
func collectRework(ctx context.Context, days int, now time.Time) (rework.Report, error) // reads journal (7-day lookback, as #402's tickScopeLookback), discovers, collects
var dispatchStatusDays int // --days, default 7
```

- [ ] **Step 1: Write the failing tests** in `dispatch_rework_test.go` (in-process, no built binary):
  - `TestReworkTargets_IntersectsJournalScope`: discovered `o/a` (github), `o/b` (github), `o/c` (forgejo); journal newest record `repos: ["o/a","o/c","x/z"]` → targets `[o/a]`, `ok true`.
  - `TestReworkTargets_NoJournal_ScopeUnknown`: no record with `repos` → `nil, false`, and `readerFor` is never called.
  - `TestReworkTargets_NoClient_Skipped`: `readerFor` returns nil for `o/a` → excluded.
  - `TestDispatchStatusDays_Validation`: `validateStatusDays(0)`, `(31)` → error naming `--days`; `(1)`, `(30)` → nil.
- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'ReworkTargets|StatusDays'` — FAIL.
- [ ] **Step 3: Implement** `dispatch_rework.go` (`reworkTargets`, `validateStatusDays(days int) error`, `collectRework`). In `dispatch.go`: register `dispatchStatusCmd.Flags().IntVar(&dispatchStatusDays, "days", 7, "rework window in days (1-30)")`; in `runDispatchStatus`'s `--json` branch, validate, call `collectRework`, and add `Rework rework.Report \`json:"rework"\`` to the emitted struct. A `collectRework` error (journal unreadable) is returned as the command's error; per-repo failures stay in `Report.Errors`. The text branch is unchanged and makes no forge call.
- [ ] **Step 4: Extend the existing JSON status test** near `cmd/bridge/dispatch_test.go:172`: with an empty journal dir, `dispatch status --json` output has `"rework":{"days":7,…,"scope":"unknown","repos":[],"errors":[]}`; with `--days 0` the command fails. Run `go test ./cmd/bridge -run 'DispatchStatus|ReworkTargets|StatusDays'` — PASS.
- [ ] **Step 5: Docs** — `docs/dispatch.md`: a "Rework counters" section listing the five counters with the spec's definitions, `--days`, the `rework` JSON shape, the tick-scope rule and the read-only guarantee (#367).
- [ ] **Step 6: Run** `go test -race ./cmd/bridge` — PASS.
- [ ] **Step 7: Commit** `feat(dispatch): rework counters in dispatch status --json`

### Task 6: Collector `rework` source

**Files:** `internal/cockpit/rework.go`, `internal/cockpit/rework_test.go`, `internal/cockpit/collector.go`

**Interfaces:**
- Consumes: `rework.Collected`, `rework.NewReport` (Task 4).
- Produces:

```go
// in Sources (nil → rework off; Rework() reports no collectedAt):
Rework func(ctx context.Context, since time.Time) (rework.Collected, error)
// Intervals gains Rework; DefaultIntervals sets Rework: time.Hour.
const reworkLookback = 30 * 24 * time.Hour
type Rework struct {
	CollectedAt *time.Time `json:"collectedAt"`
	rework.Report
}
func (c *Collector) CollectRework(ctx context.Context)
func (c *Collector) Rework(days int) Rework // never calls a source
```

- [ ] **Step 1: Write the failing tests** (fake `Sources.Rework` counting calls):
  - `TestCollector_CollectRework_Snapshot`: fake returns facts for `o/a` 2 d and 10 d ago → `Rework(7)` counts one, `Rework(30)` two; `CollectedAt` non-nil; the fake received `since = now − 30d`.
  - `TestCollector_ReworkBeforeFirstRun_NullCollectedAt`: fresh collector → `CollectedAt == nil`, `Repos`/`Errors` non-nil empty.
  - `TestCollector_ReworkRepoError_KeepsLastGood`: first run good for `o/a`; second run returns `Errors: [{o/a, "boom"}]` and no facts for `o/a` → `Rework(7)` still counts `o/a`'s previous facts and lists the error.
  - `TestCollector_ReworkSourceError_KeepsSnapshot`: second run returns an error → previous snapshot served; board errors gain `Source "rework"`.
  - `TestCollector_Rework_NoSourceCallOnRead`: `Rework(7)` twice → fake call count unchanged.
- [ ] **Step 2: Run** `go test ./internal/cockpit -run Rework` — FAIL.
- [ ] **Step 3: Implement** in `rework.go` with its own busy flag and mutex, mirroring the `flow` source; merge per repo: an errored repo keeps its previous facts. In `collector.go` add the `Sources` field, `Intervals.Rework`, the ticker in `Run`, and one initial run alongside the others. No SSE event.
- [ ] **Step 4: Run** `go test -race ./internal/cockpit` — PASS (existing `Intervals` literals keep `Rework` zero = disabled).
- [ ] **Step 5: Commit** `feat(cockpit): collect rework facts hourly`

### Task 7: `GET /api/dispatch/rework` and serve wiring

**Files:** `internal/api/dispatch.go`, `internal/api/dispatch_test.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/serve.go`, `docs/cockpit.md`

**Interfaces:**
- Consumes: `(*Collector).Rework(days int) cockpit.Rework` (Task 6); `reworkTargets` (Task 5); `rework.CollectAll`.
- Produces: `DispatchHandler.Rework func(days int) cockpit.Rework` serving `GET /api/dispatch/rework?days=N`.

- [ ] **Step 1: Write the failing tests** in `dispatch_test.go`:
  - `TestDispatchHandler_Rework_DefaultDays7`: no query → fake receives `7`; 200 with keys `collectedAt`, `days`, `since`, `scope`, `repos`, `errors`.
  - `TestDispatchHandler_Rework_BadDays_400`: `0`, `31`, `x` → 400.
  - `TestDispatchHandler_Rework_WrongMethod_405`: POST → 405.
  - `TestDispatchHandler_Rework_NilFunc_404`: `Rework == nil` → 404 (rework off).
- [ ] **Step 2: Run** `go test ./internal/api -run Rework` — FAIL.
- [ ] **Step 3: Implement** the route in `DispatchHandler.ServeHTTP` (reuse `historyDays`-style parsing with bounds 1–30, default 7). In `cmd/bridge/pipeline.go` `cockpitSources`, set `Sources.Rework` to: read the journal, build targets with `reworkTargets` over the collector's repos using the per-owner GitHub clients `cockpitSources` already resolves, return `rework.CollectAll(ctx, targets, since, bots)`; `ok == false` → `rework.Collected{Scope: rework.ScopeUnknown}`. In `serve.go` pass `Rework: collector.Rework` to the existing `/api/dispatch/` handler.
- [ ] **Step 4: Docs** — `docs/cockpit.md` "Dispatcher area": the Rework table and `GET /api/dispatch/rework` (shape, `days` bounds, snapshot-only, hourly, for the digest #381).
- [ ] **Step 5: Run** `go test -race ./internal/api ./cmd/bridge` — PASS.
- [ ] **Step 6: Commit** `feat(serve): GET /api/dispatch/rework`

### Task 8: Rework table in the Dispatcher area

**Files:** `web/src/lib/stores/dispatchHistory.js`, `web/src/lib/stores/dispatchHistory.test.js`, `web/src/routes/Dispatcher.svelte`, `web/src/routes/Dispatcher.test.js`

**Interfaces:**
- Consumes: `GET /api/dispatch/rework?days=N` (Task 7).
- Produces: `export async function loadRework(days)` in `dispatchHistory.js`.

- [ ] **Step 1: Write the failing tests**:
  - `dispatchHistory.test.js` — `loadRework(7)` requests `/api/dispatch/rework?days=7`.
  - `Dispatcher.test.js` — `renders a rework row per repo`: payload with `o/a` (`completedIssues 6`, `attemptsMedian 1`, `attemptsMax 3`, `parkedTransitions 1`, `backToEnrichment 1`) → row shows `o/a`, `6`, `1 / 3`, `1`.
  - `shows a dash for a null median`: `attemptsMedian null` → `– / –`.
  - `shows the no-tick message for unknown scope`: `scope "unknown"` → text "No dispatch tick recorded yet." and no table.
  - `lists repo errors`: `errors: [{repo: "o/c", error: "rate limited"}]` → "o/c — rate limited" visible.
  - `reloads rework with the period`: clicking `30d` requests `?days=30` for both history and rework.
- [ ] **Step 2: Run** `npm test` in `web/` — FAIL.
- [ ] **Step 3: Implement** — `loadRework`; in `Dispatcher.svelte` load it next to `loadHistory(days)` and render the table under the gate strip (columns per the spec's sketch). A failed rework load shows "Rework unavailable." without hiding the rest of the page.
- [ ] **Step 4: Run** `npm test` in `web/` — PASS.
- [ ] **Step 5: Commit** `feat(webui): rework counters in the Dispatcher area`

### Task 9: Changelog and full verification

**Files:** `CHANGELOG.md`

- [ ] **Step 1:** Add under `[Unreleased]` → `Added`: "Rework counters (attempts per completed issue, parks, agent PRs closed unmerged, reopens after an agent merge, re-enrichment after dispatch) in `bridge dispatch status --json`, `GET /api/dispatch/rework` and the cockpit's Dispatcher area (#404)."
- [ ] **Step 2: Run** `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`, `go test -race ./...`, and `npm test` in `web/` — all green.
- [ ] **Step 3: Commit** `docs: changelog for #404 rework counters`
