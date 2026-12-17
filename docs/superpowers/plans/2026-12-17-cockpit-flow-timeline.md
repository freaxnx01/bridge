# Cockpit flow timeline (#403) Implementation Plan

> **For agentic workers:** implement task-by-task, TDD. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Derive a per-issue stage timeline (7 stages, active/waiting) from GitHub timeline data, show it as a bar in the cockpit issue detail, and serve weekly flow efficiency per repo at `GET /api/flow`.

**Architecture:** New GitHub reads (`ListClosedIssuesSince`, `IssueTimeline`) feed a pure `internal/flow` package (`Derive`, `Weekly`). The cockpit collector runs a new hourly `flow` source over wired GitHub repos, caches each closed issue's timeline in memory by `(repo, number, closed)`, and serves a snapshot; the existing TTL-gated issue-detail read also derives an open timeline. A new open `GET /api/flow` serves the snapshot; a Svelte `TimelineBar` renders inside `IssueDetail`.

**Tech Stack:** Go (stdlib `testing`, `httptest`, table-driven, hand-rolled fakes — no testify), Svelte 5 + vitest.

**Spec:** `docs/superpowers/specs/2026-12-17-cockpit-flow-timeline-design.md`

## Global Constraints

- No new Go module, no new npm package. No new state store — caches are in-memory only.
- Lookback 30 days (`flowLookback = 30 * 24 * time.Hour`); flow refresh interval 1 h in `DefaultIntervals`.
- Stage names (JSON, exact): `waiting-for-enrich`, `enrich`, `waiting-for-dispatch`, `implement`, `gates`, `waiting-for-review`, `merge`. Classes: `active`, `waiting`.
- Active stages: `enrich`, `implement`, `gates`, `merge`. Waiting: the other three.
- Week label `YYYY-Www` from `time.Time.ISOWeek()` in `time.Local` (serve host zone).
- Efficiency = Σactive ÷ Σtotal per (repo, week); `null` when Σtotal is 0.
- `GET /api/flow` is open and must never call a forge; it serves the collector snapshot.
- Non-GitHub repos appear in `unsupported` with `"warning": "unsupported"`, never with an empty timeline.
- Do not commit a rebuilt `internal/web/dist` (CI compiles against `dist/placeholder`).
- After every Go task: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` green. After the web task: `npm test` in `web/` green.

## Review Focus

- An open issue whose enrichment is still running: the last stage is `enrich` with `open: true` ending at `now`, not a closed stage — Task 4 test `TestDerive_OpenIssueMidEnrich_LastStageOpen`.
- Out-of-order or duplicate label events (labeled twice, unlabeled before labeled): stages never overlap or go negative — Task 4 test `TestDerive_EventsOutOfOrder_NoOverlap`.
- A run marker from a non-trusted author in a `commented` event: ignored — Task 4 test `TestDerive_UntrustedMarker_Ignored`.
- Flow requested before the first collection: `collectedAt` is `null`, not an empty-but-final payload — Task 6 test `TestCollector_FlowBeforeFirstRun_NullCollectedAt`.
- A GitHub repo whose flow read fails after a good run keeps its previous timelines and reports an error — Task 6 test `TestCollector_FlowRepoError_KeepsLastGood`.

---

### Task 1: Parse `duration_ms` from the run marker

**Files:** `internal/dispatch/runrecord.go`, `internal/dispatch/runrecord_test.go`

**Interfaces:**
- Produces: `dispatch.RunRecord.DurationMs int64` (JSON `durationMs`).

- [ ] **Step 1: Write the failing test** — in `runrecord_test.go` add `TestParseRunMarker_DurationMs_Parsed`: parse the marker body already used at `runrecord_test.go:22` (it carries `"duration_ms":1234`); assert `r.DurationMs == 1234`. Add a second case without the field asserting `0`.
- [ ] **Step 2: Run** `go test ./internal/dispatch -run TestParseRunMarker_DurationMs` — expect FAIL (`DurationMs` undefined).
- [ ] **Step 3: Implement** — add `DurationMs int64` to `runMarker` (`json:"duration_ms"`) and `RunRecord` (`json:"durationMs"`), copy it in `ParseRunMarker`. Update the comment at `runrecord.go:46-49` so it no longer lists `duration_ms` as ignored.
- [ ] **Step 4: Run** `go test ./internal/dispatch` — PASS.
- [ ] **Step 5: Commit** `feat(dispatch): parse duration_ms from the run marker`

### Task 2: GitHub closed-issue listing

**Files:** `internal/forge/client.go`, `internal/forge/github.go`, `internal/forge/github_test.go`

**Interfaces:**
- Produces: `forge.Issue.Closed time.Time` (`json:"closed,omitzero"`), `forge.Issue.StateReason string` (`json:"state_reason,omitempty"`); `func (c *GithubClient) ListClosedIssuesSince(ctx context.Context, owner, repo string, since time.Time) ([]Issue, error)`.

- [ ] **Step 1: Write the failing test** — `TestGithubListClosedIssuesSince_FiltersPRsAndOldCloses` with `httptest.NewServer` (pattern of `TestGithubListIssues`, `github_test.go:80`). Server asserts query `state=closed`, `since=2026-12-01T00:00:00Z`, `per_page=100`, and returns three items: issue #1 closed `2026-12-05T10:00:00Z` with `state_reason: "completed"`, labels `[ai-implement]`; issue #2 closed `2026-11-20T00:00:00Z` (updated recently, closed before since); #3 carrying `"pull_request": {}`. Assert result is exactly `[#1]` with `Closed == 2026-12-05T10:00:00Z`, `StateReason == "completed"`, `Labels == ["ai-implement"]`, `Created` set.
- [ ] **Step 2: Add** `TestGithubListClosedIssuesSince_Paginates`: first page returns a `Link: <…&page=2>; rel="next"` header; assert both pages' issues are returned (follow whatever paging helper `listOpenIssues`, `github.go:639`, already uses).
- [ ] **Step 3: Run** `go test ./internal/forge -run TestGithubListClosedIssuesSince` — FAIL.
- [ ] **Step 4: Implement** — add the two `Issue` fields; implement `ListClosedIssuesSince` reusing the decoding of `listOpenIssues` (extend its raw struct with `closed_at`, `state_reason`, `pull_request`), paged and bounded by `maxCommentPages`; keep only `closed_at >= since`. Also fill `Closed`/`StateReason` in `GetIssue` (`github.go:684`).
- [ ] **Step 5: Run** `go test ./internal/forge` — PASS.
- [ ] **Step 6: Commit** `feat(forge): list GitHub issues closed since a time`

### Task 3: GitHub issue timeline

**Files:** `internal/forge/client.go`, `internal/forge/github.go`, `internal/forge/github_test.go`

**Interfaces:**
- Produces:

```go
// TimelineEvent is one entry of an issue's or PR's timeline.
type TimelineEvent struct {
	Event   string    `json:"event"`
	Label   string    `json:"label,omitempty"`
	Actor   string    `json:"actor,omitempty"` // for "commented": the comment author
	Body    string    `json:"body,omitempty"`  // "commented" only
	Created time.Time `json:"created"`
}
func (c *GithubClient) IssueTimeline(ctx context.Context, owner, repo string, number int) ([]TimelineEvent, error)
```

- [ ] **Step 1: Write the failing test** — `TestGithubIssueTimeline_MapsEvents`: server serves `/repos/o/r/issues/7/timeline` with `per_page=100` and returns: `{"event":"labeled","label":{"name":"ai-implement"},"actor":{"login":"anim"},"created_at":"2026-12-01T10:00:00Z"}`, `{"event":"commented","user":{"login":"github-actions[bot]"},"body":"x","created_at":"2026-12-01T11:00:00Z"}`, `{"event":"ready_for_review","actor":{"login":"bot"},"created_at":"2026-12-01T12:00:00Z"}`, `{"event":"cross-referenced","created_at":"2026-12-01T12:30:00Z"}` (no `created_at`-less events). Assert 4 events in order; labeled has `Label "ai-implement"`, `Actor "anim"`; commented has `Actor "github-actions[bot]"`, `Body "x"`; ready_for_review `Actor "bot"`.
- [ ] **Step 2: Add** `TestGithubIssueTimeline_Paginates` (two pages via `Link` header) and `TestGithubIssueTimeline_SkipsEventsWithoutTime` (an event whose `created_at` is absent — GitHub's `committed` events use `author.date` — is dropped).
- [ ] **Step 3: Run** `go test ./internal/forge -run TestGithubIssueTimeline` — FAIL.
- [ ] **Step 4: Implement** — decode `event`, `label.name`, `actor.login`, `user.login` (commented), `body`, `created_at`; `Actor` = `actor.login`, falling back to `user.login`. Page bounded by `maxCommentPages`.
- [ ] **Step 5: Run** `go test ./internal/forge` — PASS.
- [ ] **Step 6: Commit** `feat(forge): read a GitHub issue timeline`

### Task 4: `internal/flow` — derive a timeline

**Files:** `internal/flow/flow.go`, `internal/flow/derive.go`, `internal/flow/derive_test.go`

**Interfaces:**
- Consumes: `forge.TimelineEvent`, `forge.Issue.Closed`, `dispatch.Runs`, `dispatch.RunRecord.DurationMs` (Tasks 1–3).
- Produces (in `flow.go`): the `Stage` and `Timeline` structs exactly as in the spec ("Derivation"), the stage-name constants (`StageWaitingForEnrich = "waiting-for-enrich"`, … `StageMerge = "merge"`), `ClassActive`/`ClassWaiting`, and

```go
type PRInput struct {
	Number  int
	Created time.Time
	Events  []forge.TimelineEvent
}
type Input struct {
	Repo   string
	Issue  forge.Issue
	Events []forge.TimelineEvent // the issue's timeline
	PR     *PRInput              // nil when no run marker names a PR
	Now    time.Time             // end for an open issue
}
func Derive(in Input) Timeline
func Runs(events []forge.TimelineEvent) []dispatch.RunRecord // trusted markers from "commented" events, via dispatch.Runs
func LinkedPR(runs []dispatch.RunRecord) int                 // pr of the newest run with pr > 0, else 0
func EverLabeled(events []forge.TimelineEvent, label string) bool
```

Trusted author for PR comments is `github-actions[bot]`, as for run markers (`dispatch.Runs`).

- [ ] **Step 1: Write the failing tests** — table-driven `TestDerive_*` in `derive_test.go` with helpers `at(h, m int) time.Time` (offset from `T0 = 2026-12-07T08:00:00Z`, a Monday), `ev(event, label string, t time.Time)`, `marker(t time.Time, durMs int64, pr int) forge.TimelineEvent` (a `commented` event by `github-actions[bot]` whose body ends with `<!-- ai-run: {"v":1,"duration_ms":…,"pr":…,"run_url":"u"} -->`). Assert names, classes and `Seconds` of every stage plus `ActiveSeconds`/`TotalSeconds`:
  - `TestDerive_AutoMergePath_AllStages`: created 0:00; `enrichment-ongoing` labeled 1:00, unlabeled 2:00; `ai-implement` labeled 5:00; marker 6:00 dur 30 min pr 7; PR created 5:50; PR events: a trusted `commented` verdict at 7:00 (body `"<!-- review-pr:abc -->\n## Automated review — verdict: \`approve\`"` as a Go string), `ready_for_review` 7:00, `merged` 7:30; issue `closed` 7:31. Want: `waiting-for-enrich` 3600 waiting · `enrich` 3600 active · `waiting-for-dispatch` 12600 waiting (2:00→5:30) · `implement` 1800 active (RunURL `u`) · `gates` 3600 active (6:00→7:00) · `merge` 1860 active (7:00→7:31). Active 10860, total 27060, `PR` 7.
  - `TestDerive_HumanMerge_WaitingForReview`: same, plus a trusted PR comment `Reviewed ✓ — promoted to ready. Merge is yours.` at 7:00, `merged` 9:00, `closed` 9:00 → `gates` 3600 (6:00→7:00), `waiting-for-review` 7200 waiting, no `merge` stage (zero width dropped).
  - `TestDerive_ReviewHeldDraft_WaitingUntilReadyIsNotGates`: verdict `request_changes` at 7:00, `Review held: …` at 7:10, `ready_for_review` (actor a person) at day+9, `merged` right after → `gates` ends 7:00; `waiting-for-review` runs 7:00→merge.
  - `TestDerive_NoVerdict_GatesEndAtReady`: no review-pr comment, `ready_for_review` 7:00, `merged` 8:00, no handoff comment → `gates` ends 7:00, then `merge` 7:00→close.
  - `TestDerive_UntrustedVerdict_Ignored`: a `<!-- review-pr:` comment by `mallory` does not end gates.
  - `TestDerive_Retry_TwoImplementSegments`: markers 6:00 dur 30 min pr 0 and 8:00 dur 20 min pr 7, PR created 7:50, ready 9:00, closed by merge 9:00 (no auto-merge) → `… implement(5:30→6:00) · waiting-for-dispatch(6:00→7:40) · implement(7:40→8:00) · gates(8:00→9:00)`.
  - `TestDerive_NoEnrichment_StartsWaitingForDispatch`: no enrichment labels; first stage `waiting-for-dispatch` from created.
  - `TestDerive_MarkerWithoutDuration_SpansFromPreviousBoundary`: marker dur 0 → `implement` starts at the previous stage's end.
  - `TestDerive_RunsNoPR_TrailIsWaitingForReview`: one run, no PR, `closed` 10:00 → last stage `waiting-for-review` from the run's end.
  - `TestDerive_OpenIssueMidEnrich_LastStageOpen`: `Closed` zero, `Now` 1:30, enrichment labeled 1:00 → last stage `enrich` 1800 s, `Open: true`; `TotalSeconds` = 5400.
  - `TestDerive_EventsOutOfOrder_NoOverlap`: `enrichment-ongoing` unlabeled 0:30 before labeled 1:00, labeled again 3:00; assert for every i, `Stages[i].Start >= Stages[i-1].End` and every `Seconds > 0`.
  - `TestDerive_UntrustedMarker_Ignored`: a marker comment by `mallory` → no `implement` stage, `PR` 0.
  - `TestLinkedPR_NewestNonZero` and `TestEverLabeled` (small tables).
- [ ] **Step 2: Run** `go test ./internal/flow` — FAIL (package missing).
- [ ] **Step 3: Implement `Derive`** in `derive.go`. The cursor algorithm (the tests pin the behaviour; this is the order of operations):

```text
end    := issue.Closed, or Now if zero
cursor := issue.Created
push(name, t): t = min(t, end); if t > cursor append/merge-with-same-name-tail; cursor = t
enrStart := first "labeled enrichment-ongoing"; enrEnd := first "unlabeled enrichment-ongoing" after enrStart
if enrStart: push(waiting-for-enrich, enrStart); push(enrich, enrEnd or end)
verdict := newest trusted PR "commented" event whose body starts with "<!-- review-pr:" and is before merged/end
gateEnd := verdict.Created, else PR ready_for_review, else PR merged, else end   (no PR: end)
humanPath := verdict text ("verdict: `X`") != approve (when a verdict exists)
             || any trusted PR comment containing "Merge is yours" or "Review held"
for each run (sorted by Posted) with Posted <= gateEnd:
    start := Posted - DurationMs, or cursor when DurationMs == 0
    push(PR != nil && PR.Created <= start ? gates : waiting-for-dispatch, start)
    push(implement, Posted)  // carries RunURL
if PR: push(gates, gateEnd)
       humanPath ? push(waiting-for-review, merged or end) : nothing
       push(merge, end)
elif runs: push(waiting-for-review, end)
else:      push(waiting-for-dispatch, end)
if issue.Closed is zero: last stage Open = true
```

  `Seconds` = `End.Sub(Start)` in whole seconds; sums over stages by class. `Runs` converts `commented` events to `forge.Comment{Author: Actor, Body: Body, Created: Created}` and calls `dispatch.Runs`.
- [ ] **Step 4: Run** `go test -race ./internal/flow` — PASS.
- [ ] **Step 5: Commit** `feat(flow): derive per-issue stage timeline`

### Task 5: `internal/flow` — weekly flow efficiency

**Files:** `internal/flow/weekly.go`, `internal/flow/weekly_test.go`

**Interfaces:**
- Produces:

```go
type Week struct {
	Repo          string   `json:"repo"`
	Week          string   `json:"week"` // "2026-W50"
	Issues        int      `json:"issues"`
	ActiveSeconds int64    `json:"activeSeconds"`
	TotalSeconds  int64    `json:"totalSeconds"`
	Efficiency    *float64 `json:"efficiency"`
}
func Weekly(timelines []Timeline, loc *time.Location) []Week // sorted by repo, then week
```

- [ ] **Step 1: Write the failing tests**:
  - `TestWeekly_AggregatesActiveOverTotal`: two `owner/a` timelines closed in 2026-W50 with (active, total) = (100, 1000) and (100, 3000) → one week, `Issues 2`, `ActiveSeconds 200`, `TotalSeconds 4000`, efficiency `0.05` (a mean of ratios would give 0.0667).
  - `TestWeekly_SkipsOpenTimelines`: `Closed` zero → not counted.
  - `TestWeekly_UsesLocationForWeekBoundary`: closed `2026-12-13T23:30:00Z` (Sunday UTC) with `loc = Europe/Zurich` → week `2026-W51`; with `time.UTC` → `2026-W50`.
  - `TestWeekly_ZeroTotal_NullEfficiency`.
  - `TestWeekly_SortedByRepoThenWeek`.
- [ ] **Step 2: Run** `go test ./internal/flow -run TestWeekly` — FAIL.
- [ ] **Step 3: Implement** with `Closed.In(loc).ISOWeek()` and `fmt.Sprintf("%04d-W%02d", y, w)`.
- [ ] **Step 4: Run** `go test -race ./internal/flow` — PASS.
- [ ] **Step 5: Commit** `feat(flow): weekly flow efficiency per repo`

### Task 6: Collector `flow` source and snapshot

**Files:** `internal/cockpit/flow.go`, `internal/cockpit/flow_test.go`, `internal/cockpit/collector.go`

**Interfaces:**
- Consumes: `flow.Input`, `flow.Derive`, `flow.Runs`, `flow.LinkedPR`, `flow.EverLabeled`, `flow.Weekly` (Tasks 4–5).
- Produces:

```go
// in Sources (all three nil → flow off, Flow() reports no collectedAt):
ClosedIssues func(ctx context.Context, r core.Repo, since time.Time) ([]forge.Issue, error)
Timeline     func(ctx context.Context, r core.Repo, number int) ([]forge.TimelineEvent, error)
PullRequest  func(ctx context.Context, r core.Repo, number int) (forge.PullRequest, error)

// Intervals gains Flow; DefaultIntervals sets Flow: time.Hour.
type UnsupportedRepo struct {
	Repo    string `json:"repo"`
	Forge   string `json:"forge"`
	Warning string `json:"warning"` // always "unsupported"
}
type Flow struct {
	CollectedAt *time.Time      `json:"collectedAt"`
	Weeks       []flow.Week     `json:"weeks"`
	Issues      []flow.Timeline `json:"issues"`
	Unsupported []UnsupportedRepo `json:"unsupported"`
	Errors      []SourceError   `json:"errors"`
}
const flowLookback = 30 * 24 * time.Hour
func (c *Collector) CollectFlow(ctx context.Context)
func (c *Collector) Flow(days int) Flow // filters cached timelines to Closed >= now - days; never calls a source
func (c *Collector) deriveTimeline(ctx context.Context, r core.Repo, i forge.Issue) (flow.Timeline, bool, error)
	// reads Timeline (+ PullRequest and the PR's Timeline when LinkedPR > 0); ok=false when the
	// issue never carried ai-implement or StateReason == "not_planned"
```

- [ ] **Step 1: Write the failing tests** in `flow_test.go` with hand-rolled fake sources counting calls per func:
  - `TestCollector_CollectFlow_DerivesWiredGitHubRepos`: one wired GitHub repo with one closed `ai-implement` issue (events + marker naming PR 7, fake PR) and one `not_planned` issue → `Flow(30).Issues` has exactly the first, `Weeks` has one entry, `CollectedAt` non-nil.
  - `TestCollector_CollectFlow_CachesClosedIssues`: run `CollectFlow` twice → `Timeline` called once per issue (cache key `(repo, number, closed)`); a third run where the issue's `Closed` changed re-reads it.
  - `TestCollector_CollectFlow_PrunesOutsideLookback`: advance `now` 31 days → the issue is gone from `Flow(30)`.
  - `TestCollector_Flow_DaysFilter`: issues closed 2 and 10 days ago; `Flow(7)` returns one, `Flow(30)` both; `Weeks` computed from the filtered set.
  - `TestCollector_Flow_UnsupportedForge`: a Forgejo repo and an ADO repo in `Repos` → `Unsupported` lists both with `Warning "unsupported"`; no source call for them; they never appear in `Issues`.
  - `TestCollector_FlowBeforeFirstRun_NullCollectedAt`: `Flow(30)` on a fresh collector → `CollectedAt == nil`, `Issues`/`Weeks`/`Unsupported`/`Errors` non-nil empty slices.
  - `TestCollector_FlowRepoError_KeepsLastGood`: good run, then `ClosedIssues` errors → previous `Issues` kept, `Errors` has `Source "flow owner/name"`.
  - `TestCollector_Flow_UnwiredRepoSkipped`: an unwired GitHub repo is neither read nor listed as unsupported.
- [ ] **Step 2: Run** `go test ./internal/cockpit -run 'Flow'` — FAIL.
- [ ] **Step 3: Implement** in `flow.go`: own `flowBusy atomic.Bool`, own `flowMu` guarding a `map[flowKey]flow.Timeline` (`flowKey{repo string; number int; closed time.Time}`), `flowCollectedAt *time.Time`, per-repo `flowErrs`. `CollectFlow` lists repos via `c.listRepos()`, fans out with `fanOut` (≤ `maxConcurrentFetches`), passes `Now: c.now()` and `time.Local` to `flow.Weekly` in `Flow`. In `collector.go`: add the three `Sources` fields, `Intervals.Flow`, `DefaultIntervals` `Flow: time.Hour`, a flow ticker in `Run`, and run `CollectFlow` once in the initial `WaitGroup` as a third goroutine. Do not publish an SSE event (the endpoint is polled).
- [ ] **Step 4: Run** `go test -race ./internal/cockpit` — PASS (existing collector tests still green; their `Intervals` literals keep `Flow` zero = disabled).
- [ ] **Step 5: Commit** `feat(cockpit): collect per-issue flow timelines`

### Task 7: Timeline in the issue detail

**Files:** `internal/cockpit/inbox.go`, `internal/cockpit/collector.go`, `internal/cockpit/flow_test.go`

**Interfaces:**
- Consumes: `deriveTimeline` (Task 6).
- Produces: `IssueDetail.Timeline *flow.Timeline` (`json:"timeline"`) and `IssueDetail.TimelineError string` (`json:"timelineError,omitempty"`).

- [ ] **Step 1: Write the failing tests**:
  - `TestCollector_IssueDetail_IncludesOpenTimeline`: inbox candidate with timeline events → `d.Timeline != nil`, last stage `Open`.
  - `TestCollector_IssueDetail_TimelineErrorIsNotEmptyBar`: `Timeline` source errors → `d.Timeline == nil`, `d.TimelineError != ""`, runs still served (status 200 path).
  - `TestCollector_IssueDetail_TimelineWithinTTL_NoSecondRead`: two calls within `detailTTL` → `Timeline` source called once.
  - `TestCollector_IssueDetail_NoTimelineSource_NullTimeline`: `Sources.Timeline == nil` → `Timeline == nil`, no error string.
- [ ] **Step 2: Run** `go test ./internal/cockpit -run IssueDetail` — FAIL.
- [ ] **Step 3: Implement** — `IssueDetail` (collector.go:285) derives the timeline only on the live-read path and caches it next to the comment cache entry (same `detailTTL`), so a fresh-cache hit serves the cached timeline. `BuildIssueDetail` signature stays; set the two fields after it returns. Open issues skip the `ai-implement`/`not_planned` filter (the panel shows every candidate).
- [ ] **Step 4: Run** `go test -race ./internal/cockpit` — PASS.
- [ ] **Step 5: Commit** `feat(cockpit): stage timeline in the issue detail`

### Task 8: `GET /api/flow` and serve wiring

**Files:** `internal/api/flow.go`, `internal/api/flow_test.go`, `internal/api/inbox.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/serve.go`

**Interfaces:**
- Consumes: `(*Collector).Flow(days int) cockpit.Flow` (Task 6); `GithubClient.ListClosedIssuesSince`, `IssueTimeline`, `GetPullRequest` (Tasks 2–3).
- Produces: `type FlowHandler struct { Flow func(days int) cockpit.Flow }` serving `GET /api/flow`.

- [ ] **Step 1: Write the failing tests** in `flow_test.go` (style of `inbox_test.go`):
  - `TestFlowHandler_DefaultDays30`: no query → fake receives `30`; 200 JSON with keys `collectedAt`, `weeks`, `issues`, `unsupported`, `errors`.
  - `TestFlowHandler_DaysInRange`: `?days=7` → fake receives `7`.
  - `TestFlowHandler_BadDays_400`: `days=0`, `days=31`, `days=x` → 400.
  - `TestFlowHandler_WrongMethod_405`: POST → 405 with `Allow: GET`.
  - `TestFlowHandler_EmptyFlow_SerializesEmptyArrays`: zero `cockpit.Flow` → `[]` not `null` for the four slices, `collectedAt: null`.
  - `TestInboxHandler_DetailNilTimeline_SerializesNull` in `inbox_test.go` style: `"timeline":null` present.
- [ ] **Step 2: Run** `go test ./internal/api -run 'Flow|NilTimeline'` — FAIL.
- [ ] **Step 3: Implement** `FlowHandler` using `allowGet` and `writeJSON`; non-nil the slices like `nonNilInbox` does. In `cmd/bridge/pipeline.go` `cockpitSources` add `ClosedIssues`, `Timeline`, `PullRequest` via `githubOnly(resolve, r)` (a non-GitHub repo returns `cockpit.ErrForgeUnsupported`, though the collector never asks). In `cmd/bridge/serve.go` register `apiMux.Handle("/api/flow", &api.FlowHandler{Flow: collector.Flow})` next to the inbox handler.
- [ ] **Step 4: Run** `go test -race ./internal/api ./cmd/bridge` — PASS.
- [ ] **Step 5: Commit** `feat(serve): GET /api/flow`

### Task 9: `TimelineBar` in the issue detail panel

**Files:** `web/src/lib/components/TimelineBar.svelte`, `web/src/lib/components/TimelineBar.test.js`, `web/src/lib/components/IssueDetail.svelte`, `web/src/lib/components/IssueDetail.test.js`

**Interfaces:**
- Consumes: `detail.timeline` / `detail.timelineError` from `GET /api/inbox/{owner}/{repo}/{number}` (Task 7).
- Produces: `<TimelineBar timeline={…} />`.

- [ ] **Step 1: Write the failing tests** (`TimelineBar.test.js`, @testing-library/svelte like the sibling tests):
  - `renders one segment per stage with width proportional to seconds`: stages 3600/1800/5400 → three `[data-stage]` elements, widths `33.33%`, `16.67%`, `50%` (±0.01).
  - `marks waiting stages muted and active solid`: `data-class="waiting"` / `"active"` attributes.
  - `segment title names stage and duration`: `title` contains `waiting for review` and a formatted duration.
  - `summary line shows active of total and percent`: text `active 2h 10m of 3d 4h (3%)` for activeSeconds 7800, totalSeconds 273600.
  - `open last stage is labelled open`: last stage `open: true` → segment has `data-open`.
  - In `IssueDetail.test.js`: `shows "Timeline unavailable." when timeline is null with timelineError` and `renders the bar above the runs list when timeline is present`.
- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/components/TimelineBar.test.js src/lib/components/IssueDetail.test.js` — FAIL.
- [ ] **Step 3: Implement** — segment label = stage name with `-` → space; duration formatting in the component as `Xd Yh` / `Xh Ym` / `Xm` (two largest units); percent = `Math.round(100 * active / total)`. Styles in the component, matching the layout sketch in the spec ("Web"). No `View`-side fetches.
- [ ] **Step 4: Run** `cd web && npm test` — PASS.
- [ ] **Step 5: Commit** `feat(webui): stage timeline bar in the issue detail` (do not stage `internal/web/dist`).

### Task 10: Documentation

**Files:** `docs/cockpit.md`, `CHANGELOG.md`

- [ ] **Step 1:** In `docs/cockpit.md`:
  - "Refresh intervals and rate limits": add a `flow | 1 h` row and a bullet on the call budget (one closed-issues list per wired GitHub repo per hour; issue timeline + PR + PR timeline once per newly closed `ai-implement` issue, cached in memory for 30 days; the issue detail adds the issue and PR timeline to its once-a-minute live read).
  - "API": a `### GET /api/flow?days=30` section with the spec's JSON, the stage table (names, classes, boundaries), `days` 1–30 else `400`, `collectedAt` null before the first run, `unsupported` meaning, and that it never reads a forge per request.
  - `### GET /api/inbox/{owner}/{repo}/{number}`: add `"timeline": Timeline|null, "timelineError"` to the JSON.
  - "Known limits": flow is GitHub only (Forgejo/ADO listed as `unsupported`); parked time counts as waiting.
- [ ] **Step 2:** `CHANGELOG.md` `[Unreleased]` → `Added`: one entry for the stage timeline, `GET /api/flow` and weekly flow efficiency (#403).
- [ ] **Step 3: Verify** `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all green.
- [ ] **Step 4: Commit** `docs(cockpit): document flow timeline and GET /api/flow`
