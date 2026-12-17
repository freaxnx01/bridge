# Dispatch: rework counters — attempts, parks, closed-unmerged PRs (#404)

## Why

Rework is not iteration. Rework caused by unclear requirements or reversed
decisions eats the gain that autonomy buys (iX 1/2027: Scope Change Rate,
Decision Reversal Rate). The factory already emits the raw signals (run markers,
label events, PR closes) but aggregates none of them, so nobody can tell whether
autonomy is rising or rework is just moving around.

## Goals

Per repo, for a window of N days (default 7, 1–30):

| Counter | Article metric | Definition |
|---|---|---|
| `completedIssues`, `attemptsMedian`, `attemptsMax` | Rework | attempts per **completed pipeline issue** (below) |
| `parkedTransitions` | Rework | `labeled parked` events on issues in the window |
| `agentPRsClosedUnmerged` | Decision reversal | trusted-author PRs that close an issue, closed without merge in the window |
| `reopenedAfterAgentMerge` | Decision reversal | issues reopened in the window after a merged agent PR closed them |
| `backToEnrichment` | Scope change | issues labeled `needs-enrichment` or `needs-human` in the window **after** an earlier `ai-implement` label event |

Exposed in three places:

- `bridge dispatch status --json` as a `rework` object (live forge reads).
- The cockpit's Dispatcher area as a **Rework** table, using the existing 1/7/30
  day period buttons.
- `GET /api/dispatch/rework?days=N`, which the digest (#381) consumes.

## Non-goals

- Thresholds, alerts, trends (out of scope per the issue).
- Azure DevOps and Forgejo (no run marker there yet, ADR-021 item 9). Those repos are
  simply not in the tick's repo set, which is GitHub-only (`cmd/bridge/dispatch.go:328`).
- Persisting counters. Everything is derived from forge data on read.

## Anti-goals

- **A counter that influences dispatch.** The pipeline's attempt cap stays the
  single source of truth (#367). Guaranteed structurally: the new
  `internal/rework` package imports `internal/dispatch` (for `ParseRunMarker`,
  `IsNonStartReport`, `ClosesIssue`), never the reverse, and nothing in
  `dispatch.Evaluate`, the tick or the retry pass imports `internal/rework`.
- **Guessed attempts.** A completed issue whose thread has no trusted run report is
  not a pipeline issue and is left out, never counted as 0 or 1.
- **Absence that reads as zero.** A repo whose reads failed is listed under
  `errors`, not given zero counters. "Scope unknown" (no tick journal yet) says so.
- Per-request forge reads in `serve` (`docs/cockpit.md` "Refresh intervals and rate
  limits"; same anti-goal as #403).

## Today

- `dispatch status` reads only local state and config
  (`cmd/bridge/dispatch.go:555-602`); `--json` emits limits, budget, lanes.
- Run markers: `dispatch.ParseRunMarker` / `dispatch.Runs`, trusted author
  hard-coded to `github-actions[bot]` (`internal/dispatch/runrecord.go:16`,
  `:104-121`). `Attempt` is the lifetime attempt number, `0` = absent
  (`runrecord.go:30`).
- Report counting without markers: `dispatch.AttemptCount` — heading
  `## ai-implement run`, minus non-starts (`internal/dispatch/attempts.go:47-66`).
- Agent PRs: trusted author (`BRIDGE_PIPELINE_BOTS`, default `github-actions[bot]`)
  and body closes an issue (`internal/dispatch/tick.go:70-92`,
  `ClosesIssue` at `internal/dispatch/eligible.go:63`).
- `forge.PullRequest` has `Merged` but no close or merge time
  (`internal/forge/client.go:235-253`; `ghPull` reads `merged_at` only,
  `internal/forge/github.go:1106`). `ListPullRequests` reads one page only
  (`github.go:1139`).
- Dispatcher area: `web/src/routes/Dispatcher.svelte`, period buttons `1/7/30`
  (`Dispatcher.svelte:8`, `:90`), served by `internal/api/dispatch.go`
  (`/api/dispatch/history`, `/api/dispatch/ticks/{at}`).

### Depends on #402 and #403 (not yet merged)

- **#403** adds the GitHub reads this needs: `forge.Issue.Closed` /
  `StateReason`, `(*GithubClient).ListClosedIssuesSince`,
  `(*GithubClient).IssueTimeline` and `forge.TimelineEvent`
  (plan `docs/superpowers/plans/2026-12-17-cockpit-flow-timeline.md`, Tasks 2–3),
  plus `Intervals.Flow` and the `flow` collector source this mirrors (Task 6).
- **#402** adds `lastTickRepos` / `scopeToTick` in `cmd/bridge/dispatch_scope.go`
  (plan `docs/superpowers/plans/2026-12-17-cockpit-preview-tick-scope.md`, Task 2).

#404 reuses those symbols by name and must be **dispatched after #403 lands**
(which itself lands after #402). Defining its own copies would collide in
`internal/forge/client.go` / `github.go` with duplicate symbols.

## Approaches

1. **Pure `internal/rework` package over a small fetch layer; CLI computes live,
   `serve` computes on an hourly collector source.** (chosen) One derivation used by
   both surfaces; the cockpit never reads the forge per request.
2. **Write counters into the dispatch journal on every tick.** Rejected: couples a
   read-only metric to the tick (against "no counter influences a dispatch decision"
   in spirit), and misses events that happen between ticks or outside bridge.
3. **Reuse #403's flow cache (closed-issue timelines) for everything.** Rejected:
   parks, `needs-*` relabels and reopens happen on *open* issues, which #403 never
   reads. Its closed-issue timelines would cover only the attempts counter.

## Design

### Forge additions (GitHub only)

- `forge.PullRequest` gains `Closed time.Time` (`json:"closed,omitzero"`) and
  `MergedAt time.Time` (`json:"merged_at,omitzero"`); `ghPull` reads `closed_at`.
- `(*GithubClient).ListClosedPullRequestsSince(ctx, owner, repo, since)` —
  `GET /repos/{o}/{r}/pulls?state=closed&sort=updated&direction=desc&per_page=100`,
  paged (bounded by `maxCommentPages`), stops at the first page whose last entry
  is `updated_at < since`, keeps entries with `closed_at >= since`.
- `(*GithubClient).ListRepoIssueEventsSince(ctx, owner, repo, since)` —
  `GET /repos/{o}/{r}/issues/events?per_page=100` (newest first), paged with the
  same bound, stops once an event is older than `since`.

```go
// RepoIssueEvent is one entry of a repo's issue event stream.
type RepoIssueEvent struct {
	Event   string    `json:"event"`           // "labeled", "unlabeled", "reopened", "closed", ...
	Label   string    `json:"label,omitempty"` // labeled/unlabeled only
	Number  int       `json:"number"`          // issue or PR number
	IsPR    bool      `json:"is_pr,omitempty"` // embedded issue carries pull_request
	Created time.Time `json:"created"`
}
```

### Derivation (`internal/rework`, pure)

```go
type Kind string // "completed" | "parked" | "pr-closed-unmerged" | "reopened-after-merge" | "back-to-enrichment"

type Fact struct {
	Repo         string    `json:"repo"`
	Number       int       `json:"number"`
	Kind         Kind      `json:"kind"`
	At           time.Time `json:"at"`
	Attempts     int       `json:"attempts,omitempty"`     // completed only
	AttemptsFrom string    `json:"attemptsFrom,omitempty"` // "marker" | "reports"; completed only
	Label        string    `json:"label,omitempty"`        // back-to-enrichment only
}
```

**Attempts of one issue** — `IssueAttempts(comments []forge.Comment) (n int, from string, ok bool)`:

1. Trusted comments only: author `github-actions[bot]` (the AC's and ADR-021's
   rule, same constant as `runrecord.go:16`).
2. If any trusted comment carries a valid v1 marker (`dispatch.ParseRunMarker`) with
   `Attempt > 0`: `n` = the `Attempt` of the newest such marker, `from = "marker"`.
   The marker's attempt is lifetime, so earlier unmarked runs are already in it.
3. Otherwise, if any trusted comment is a run report (`## ai-implement run`
   heading): `n` = the report count with non-starts removed — exactly
   `dispatch.AttemptCount(comments, []string{"github-actions[bot]"})`,
   `from = "reports"`.
4. Otherwise `ok = false`: not a pipeline issue.

**Facts** (all `At` within the lookback; the summary filters by window):

| Kind | Source | Rule | `At` |
|---|---|---|---|
| completed | `ListClosedIssuesSince` + `IssueTimeline` | `StateReason == "completed"`, timeline has a `labeled ai-implement` event, `IssueAttempts` ok | `Closed` |
| parked | repo issue events | `labeled` `parked`, not a PR; one fact per event | event time |
| back-to-enrichment | repo issue events → `IssueTimeline` of each candidate | the first `labeled needs-enrichment`/`needs-human` event in the lookback that follows an earlier `labeled ai-implement` event on that issue; one fact per issue | that label event |
| reopened-after-merge | repo issue events → `IssueTimeline` → `GetPullRequest` | `reopened` event; the newest trusted marker before it with `pr > 0` names a PR that is merged, by a trusted author, whose body closes this issue, with `MergedAt` before the reopen; one fact per issue | the reopen |
| pr-closed-unmerged | `ListClosedPullRequestsSince` | `!Merged`, trusted author (`BRIDGE_PIPELINE_BOTS`, as `dispatch.AgentPRs`), body closes some issue (`dispatch.ClosesIssue` pattern) | `Closed` |

Timeline `commented` events become `forge.Comment{Author: Actor, Body, Created}`, so
markers and reports come from the same read as the label events.

**Summary** — `Summarize(facts []Fact, repos []string, since time.Time) []RepoCounters`
returns one row per repo in `repos` (sorted), counting facts with `At >= since`:

```go
type RepoCounters struct {
	Repo                    string   `json:"repo"`
	CompletedIssues         int      `json:"completedIssues"`
	AttemptsMedian          *float64 `json:"attemptsMedian"`        // null when CompletedIssues == 0
	AttemptsMax             int      `json:"attemptsMax"`
	AttemptsFromReports     int      `json:"attemptsFromReports"`   // completed issues counted without a marker
	ParkedTransitions       int      `json:"parkedTransitions"`
	AgentPRsClosedUnmerged  int      `json:"agentPRsClosedUnmerged"`
	ReopenedAfterAgentMerge int      `json:"reopenedAfterAgentMerge"`
	BackToEnrichment        int      `json:"backToEnrichment"`
}
```

Median of an even count is the mean of the two middle values.

**Fetch** — `Collect(ctx, rd Reader, owner, repo string, since time.Time, bots []string) ([]Fact, error)`
with a consumer-side interface:

```go
type Reader interface {
	ListClosedIssuesSince(ctx context.Context, owner, repo string, since time.Time) ([]forge.Issue, error)
	IssueTimeline(ctx context.Context, owner, repo string, number int) ([]forge.TimelineEvent, error)
	ListRepoIssueEventsSince(ctx context.Context, owner, repo string, since time.Time) ([]forge.RepoIssueEvent, error)
	ListClosedPullRequestsSince(ctx context.Context, owner, repo string, since time.Time) ([]forge.PullRequest, error)
	GetPullRequest(ctx context.Context, owner, repo string, number int) (forge.PullRequest, error)
}
```

Each issue's timeline is read at most once per `Collect`. Any read error fails the
repo (the caller records it); no partial counters for a repo.

### Repo set

Same as the tick (#402): the newest journal record's `repos` list
(`lastTickRepos`), intersected with discovered GitHub repos that have a client.
No journal record with `repos` → no reads, `scope: "unknown"`.

### CLI — `bridge dispatch status --json`

- New flag on `dispatch status`: `--days N` (default 7, 1–30; else a usage error).
- `--json` output gains:

```json
"rework": {
  "days": 7, "since": "RFC3339", "scope": "tick" ,
  "repos": [RepoCounters],
  "errors": [{"repo": "owner/name", "error": "…"}]
}
```

`scope` is `"tick"` or `"unknown"`. The plain-text output is unchanged.
The command still exits 0 when a repo's reads fail.

### Cockpit

- Collector: new `Sources.Rework func(ctx context.Context, since time.Time) (rework.Collected, error)`
  (nil turns it off) and `Intervals.Rework = 1h` with its own ticker and busy flag,
  one run at start, lookback 30 days. `rework.Collected` carries `Facts`, the
  `Repos` in scope, `Scope` and per-repo `Errors`. A whole-source error keeps the
  last good snapshot and lands in the board's `errors` under source `rework`.
- `cmd/bridge` wires `Sources.Rework` with the same per-owner clients `serve`
  already resolves (`cockpitSources`) and the #402 journal scope.
- API: `GET /api/dispatch/rework?days=N` (1–30, default 7, else 400), served from
  the snapshot only:

```json
{"collectedAt": "RFC3339|null", "days": 7, "scope": "tick|unknown",
 "repos": [RepoCounters], "errors": [{"repo": "owner/name", "error": "…"}]}
```

  `collectedAt` is null until the first run finishes.
- Web: a **Rework** table in `Dispatcher.svelte` under the gate strip, one row per
  repo, reloaded with the period buttons:

```text
Rework (7d)            done  att med/max  parked  PR closed  reopened  re-enrich
owner/repo-a              6     1 / 3        1        0          0          1
owner/repo-b              0     – / –        0        1          0          0
errors: owner/repo-c — rate limited
```

  `attemptsMedian` null renders `–`. `scope: "unknown"` renders
  "No dispatch tick recorded yet." instead of the table.

## Left to the builder

Fixture shapes, CSS, and the column labels' exact wording.

## Assumptions

- **A1** [high] One pure `internal/rework` derivation, used live by the CLI and
  hourly by `serve` (Approach 1). Rejected: counters written by the tick into the
  journal (Approach 2), and reusing #403's closed-issue cache (Approach 3, blind to
  open issues).
- **A2** [med] Built on #403's forge reads (`ListClosedIssuesSince`,
  `IssueTimeline`, `TimelineEvent`, `Issue.Closed`/`StateReason`) and #402's
  `lastTickRepos`, so it is dispatched after #403 (and #402) land. Precedent: #403's
  own spec sequences itself after #402 for the same reason
  (`2026-12-17-cockpit-flow-timeline-design.md`, Consequences). Rejected: own copies
  of those reads, which collide in `internal/forge/client.go`/`github.go`.
- **A3** [med] An issue's attempts are the newest trusted marker's lifetime
  `attempt` (`runrecord.go:30`); counting reports
  (`dispatch.AttemptCount`, `attempts.go:47`) is the fallback only when no trusted
  marker has `attempt > 0`. Rejected: summing per-report `counts` flags, which
  would mix markers and pre-marker reports and drift from the pipeline's own number.
- **A4** [med] Markers and reports trust `github-actions[bot]` only — the AC's rule
  and `runrecord.go:16`. Agent *PRs* trust `BRIDGE_PIPELINE_BOTS` like
  `dispatch.AgentPRs` (`tick.go:70`), because an App-run pipeline opens PRs under
  the App's bot. Rejected: one list for both, which would contradict either the AC
  or the existing WIP-slot rule.
- **A5** [med] A completed issue is closed as `completed`, was labeled
  `ai-implement` at some point, and has at least one trusted run report. Same
  population as #403's A5. Rejected: every closed issue, which dilutes the number
  with hand-made work.
- **A6** [med] `parkedTransitions` counts `labeled parked` events. Bridge's own
  `attempt cap N/M` parking writes no label (`docs/dispatch.md:88`), so it is not
  counted. Rejected: deriving those from the cap, which is a dispatch decision and
  must stay out of this read-only metric (#367).
- **A7** [med] `backToEnrichment` counts issues, not events: one per issue labeled
  `needs-enrichment` or `needs-human` after an earlier `labeled ai-implement`
  event. Rejected: counting every relabel, which lets one ping-ponging issue
  dominate.
- **A8** [med] "Reopened after an agent merge" ties the issue to its PR through the
  newest trusted marker's `pr` (same as #403's A9). Rejected: parsing `Closes #N`
  cross-references, which is untrusted and ambiguous.
- **A9** [med] The repo set is the newest journal record's `repos` (#402) for both
  the CLI and `serve`. Rejected: the CLI's own discovery under the interactive
  `GH_TOKEN`, which can see repos the timer never does — the exact #402 bug.
- **A10** [med] The CLI computes live, with `--days` (default 7, 1–30); `serve`
  keeps a 30-day fact snapshot refreshed hourly and filters per request. Rejected:
  the CLI reading `serve`'s snapshot, since `serve` need not be running.
- **A11** [med] The endpoint is `GET /api/dispatch/rework` next to the existing
  dispatcher history, and the UI is a table in the Dispatcher area reusing its
  1/7/30 period buttons (`Dispatcher.svelte:90`). Rejected: a new page.
- **A12** [high] No one-way door: additive JSON fields, one flag, one endpoint,
  read-only REST. No credentials, labels or money touched.

## Consequences

- `bridge dispatch status --json` becomes network-bound. Per in-scope repo: 1+
  event pages, 1 closed-issue page, 1 closed-PR page, one timeline per candidate
  issue, and one PR read per reopen. Expect seconds to tens of seconds across a
  ~20-repo fleet. The plain-text `dispatch status` stays offline.
- Scripts parsing `dispatch status --json` see one extra key, `rework`.
- `serve` gains one hourly source whose closed-issue timeline reads overlap #403's
  `flow` source. There is no shared cache in v1.
- A bridge-derived `attempt cap` park never shows in `parkedTransitions`.
- Facts are dated by their event, so an issue completed in the window carries all
  its attempts, including those made before the window started.
- An issue closed as completed by hand after a failed pipeline run still counts as
  completed, with its pipeline attempts.
- With no dispatch journal yet (fresh host), every surface reports
  `scope: "unknown"` and no counters.
