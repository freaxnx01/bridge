# Cockpit: per-issue stage timeline and flow efficiency (#403)

## Why

AI shortens active work, not the waiting between steps (Flow Efficiency after
Mik Kersten). The cockpit shows what runs and what is blocked, not *where time
goes* per issue. The 2026-11-20 analysis (`docs/ai-notes/2026-11-20-dispatcher-ops.md`)
found the global cap full of unreviewed drafts — a waiting-for-review problem
that only showed after the fact. This makes that waiting visible per issue and
per week.

## Goals

- Derive per-issue stage intervals from GitHub timeline data. No new state store.
- Seven stages, each interval *active* or *waiting*.
- A horizontal timeline bar in the issue detail panel.
- Flow efficiency (active ÷ total) per repo and ISO week, for issues closed that week.
- `GET /api/flow`, documented in `docs/cockpit.md`, for the digest (#381) to consume.
- Forgejo and Azure DevOps repos get an explicit `unsupported` warning, never an empty timeline.
- Bounded: 30-day lookback, results cached in memory.

## Non-goals

- Rework counters, targets and alerts (out of scope per the issue).
- A new page or route for closed-issue drill-down — #386 owns drill-down and can
  reuse the per-issue timelines this payload carries.
- Forgejo/ADO derivation (only the warning).

## Anti-goals

- An open GET endpoint that triggers forge reads per request beyond the existing
  issue-detail TTL path (`docs/cockpit.md` "Refresh intervals and rate limits").
- Absence that looks like data: an unsupported forge or a failed read must say so,
  not render a 0 % week or an empty bar.

## Today

- `forge.GithubClient` has no timeline/events read and `forge.Issue` has no
  closed time (`internal/forge/client.go:115-127`). `ListOpenIssues` only lists
  open issues (`internal/forge/github.go:618`).
- Run markers are parsed by `dispatch.ParseRunMarker`; `duration_ms` is ignored on
  purpose (`internal/dispatch/runrecord.go:46-49`). The pipeline does emit it:
  agent-workflow `scripts/post-run-report.sh:633` (`marker_add_int duration_ms`).
- The pipeline opens the PR as a draft (agent-workflow `scripts/lib/forge.sh:337`)
  and promotes it with `gh pr ready` after review/envelope pass — either followed
  by `gh pr merge --auto` (auto-merge path, `agent-implement.yml:2280-2281`) or by
  a "Merge is yours" comment (human-merge path, `agent-implement.yml:2727`).
- The issue detail panel (`web/src/lib/components/IssueDetail.svelte`) is served
  by `GET /api/inbox/{owner}/{repo}/{number}` and only for inbox candidates
  (`internal/cockpit/collector.go:306-323`); its thread read is TTL-gated
  (`detailTTL`, `collector.go:55`).
- Unsupported forges are already modelled as `Board.Skipped` via
  `ErrForgeUnsupported` (`collector.go:51`, `collector.go:598-618`).

## Approaches

1. **REST issue timeline + PR timeline, derived in a pure `internal/flow` package,
   computed by the collector on a slow tick, cached per closed issue.** (chosen)
   Timeline `commented` events carry the comment body, so run markers come from
   the same read; closed issues never change, so each costs its reads once.
2. GraphQL query nesting issue `timelineItems` and the linked PR's events in one
   call. Fewer calls, but a new query shape with node-limit failure modes and no
   existing test fixtures; `graphqlPost` is only used for Projects today.
3. Persist events from the dispatcher/journal as they happen. Rejected: the AC
   says no new state store, and it would miss everything enriched or merged
   outside bridge.

## Design

### Forge (GitHub only)

- `forge.Issue` gains `Closed time.Time` (`json:"closed,omitzero"`) and
  `StateReason string` (`json:"state_reason,omitempty"`).
- `(*GithubClient).ListClosedIssuesSince(ctx, owner, repo, since)` —
  `GET /repos/{o}/{r}/issues?state=closed&since=<RFC3339>&per_page=100`, paged
  (bounded by `maxCommentPages`), drops entries carrying `pull_request`, and keeps
  only `closed_at >= since` (GitHub's `since` filters on *updated*).
- `(*GithubClient).IssueTimeline(ctx, owner, repo, number) ([]forge.TimelineEvent, error)` —
  `GET /repos/{o}/{r}/issues/{n}/timeline?per_page=100`, paged with the same bound.
  Works for PR numbers too.

```go
type TimelineEvent struct {
	Event   string    // "labeled", "unlabeled", "commented", "ready_for_review", "merged", "closed", ...
	Label   string    // labeled/unlabeled only
	Actor   string    // login; for "commented" the comment author
	Body    string    // "commented" only
	Created time.Time // created_at
}
```

### Run markers

`runMarker` and `RunRecord` gain `DurationMs int64` (`duration_ms` / `durationMs`).
Additive, no version bump — the comment at `runrecord.go:46-49` already says so.

### Derivation (`internal/flow`, pure)

Input: the issue (created, closed), its timeline events, trusted run records
(`dispatch.Runs` over the `commented` events turned into `forge.Comment`), and —
when a PR is linked — the PR's created time and its timeline events. `now` is
passed in for open issues.

Boundaries (first occurrence unless noted):

| Stage | Class | Start | End |
|---|---|---|---|
| waiting for enrich | waiting | issue created | first `enrichment-ongoing` labeled |
| enrich | active | `enrichment-ongoing` labeled | its matching unlabeled |
| waiting for dispatch | waiting | previous stage end (issue created if no enrichment) | first `ai-implement` labeled; also every gap between runs |
| implement | active | each run: marker `Posted − DurationMs` | marker `Posted` |
| gates | active | end of the last run once the PR exists | the newest trusted review-verdict comment on the PR (`<!-- review-pr:` marker); none → PR `ready_for_review`, else `merged` |
| waiting for review | waiting | gates end, on the human path | PR `merged` |
| merge | active | gates end on the auto-merge path, else PR `merged` | issue `closed` |

**Human path vs auto-merge path:** the PR is on the human path when the last
verdict is not `approve`, or a trusted PR comment says `Merge is yours` or
`Review held` (agent-workflow `agent-implement.yml:2727-2729`; seen on
game-rhyflitzer#2197 and bridge#435). Otherwise it is on the auto-merge path.
"Trusted" means authored by `github-actions[bot]`, the same rule as run markers.

Rules:

- **Linked PR** = the `pr` of the newest trusted run marker with `pr > 0`. No
  marker PR → no gates/review/merge stages; the issue's own `closed` ends the
  last stage.
- **Implement** is one interval per trusted run marker posted before the PR's
  gates end (see above). The run that opens the PR posts
  its marker *after* the PR exists, so runs are not cut at PR creation. A marker
  without `duration_ms` (pre-field runs) spans from the previous boundary to
  `Posted`. A gap before a run is *waiting for dispatch* while no PR exists yet,
  and *gates* once it does; consecutive stages of the same name merge.
- **No linked PR but runs exist:** the gap from the last run to the issue's
  `closed` is *waiting for review* (a human closed it). No runs at all: the gap
  is *waiting for dispatch*.
- Stages are emitted in time order, clipped so they never overlap; a stage whose
  start event is missing is skipped, not zero-filled. A zero-width stage is
  dropped.
- An open issue's last stage ends at `now` and carries `open: true`.
- `total = closed − created`; `active = Σ active intervals`.

```go
type Stage struct {
	Name    string    `json:"name"`  // "waiting-for-enrich" | "enrich" | "waiting-for-dispatch" | "implement" | "gates" | "waiting-for-review" | "merge"
	Class   string    `json:"class"` // "active" | "waiting"
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Seconds int64     `json:"seconds"`
	Open    bool      `json:"open,omitempty"`
	RunURL  string    `json:"runUrl,omitempty"` // implement only
}

type Timeline struct {
	Repo           string    `json:"repo"`
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	Created        time.Time `json:"created"`
	Closed         time.Time `json:"closed,omitzero"`
	PR             int       `json:"pr,omitempty"`
	Stages         []Stage   `json:"stages"`
	ActiveSeconds  int64     `json:"activeSeconds"`
	TotalSeconds   int64     `json:"totalSeconds"`
}
```

Weekly roll-up `flow.Weekly(timelines, loc) []Week`: group closed timelines by
`(repo, ISO year-week of Closed in loc)`; `efficiency = Σactive ÷ Σtotal`
(aggregate, not a mean of ratios), `null` when Σtotal is 0.

### Collector

- New `Sources` funcs (nil turns flow off, like `Preview`):
  `ClosedIssues(ctx, r, since)`, `Timeline(ctx, r, number)`,
  `PullRequest(ctx, r, number)`.
- New source `flow` with interval `Intervals.Flow = 1h` (production) on its own
  ticker and busy flag, plus one run at start.
- Scope: wired GitHub repos (the pipeline's). Non-GitHub repos the collector knows
  appear under `unsupported` with their forge.
- Per repo: list closed issues since `now − 30d`; for each closed issue not in the
  cache under the same `closed` time, read issue timeline, keep it only if it was
  ever labeled `ai-implement` and `StateReason != "not_planned"`, then read the
  linked PR (+ its timeline) and derive. Cache `Timeline` by
  `(repo, number, closed)`; prune entries outside the lookback each run.
- A failed repo keeps its last good timelines and lands in `errors` under source
  `flow`.
- `IssueDetail` gains `timeline *flow.Timeline`: inside the existing TTL-gated
  live read it also reads the issue timeline (and linked PR) and derives an open
  timeline; a failed timeline read leaves `timeline: null` plus
  `timelineError: "…"`, never an empty bar.

### API

`GET /api/flow?days=30` (`days` 1–30, default 30, else `400`). Open, served from
the snapshot only.

```json
{
  "collectedAt": "RFC3339",
  "weeks": [{"repo": "owner/name", "week": "2026-W50", "issues": 4,
             "activeSeconds": 0, "totalSeconds": 0, "efficiency": 0.12}],
  "issues": [Timeline],
  "unsupported": [{"repo": "owner/name", "forge": "forgejo", "warning": "unsupported"}],
  "errors": [SourceError]
}
```

`errors` reuses the board's `SourceError` (`internal/cockpit/board.go:65`) with
`source` = `"flow owner/name"`.

`collectedAt` is null until the first flow run finishes, so "not computed yet"
never reads as "no issues".

### Web

`TimelineBar.svelte` under `web/src/lib/components/`, rendered in
`IssueDetail.svelte` above the runs list:

```text
┌──────────────────────────────────────────────────────────┐
│ ← owner/name#412  Title                                   │
│ labels: ai-implement                                      │
│ Timeline  active 2h 10m of 3d 4h (3%)                     │
│ [░░░░░░▓▓░░░░░░░░░░▓▓▓▓▒▒░░░░░░░░░░░░░░░░░░░…open]        │
│  wait enrich 1d · enrich 20m · wait dispatch 1d · …       │
│ Runs (newest first) …                                     │
└──────────────────────────────────────────────────────────┘
```

Segment width ∝ seconds, waiting stages muted, active stages solid; each segment
has a `title` with name and duration. `timeline: null` with `timelineError`
shows "Timeline unavailable." — no bar.

## Left to the builder

Exact CSS colours, the duration formatter's wording (reuse `freshness.js`
`formatAge` if it fits), and fixture shapes.

## Assumptions

- **A1** [high] Data comes from the REST issue timeline of the issue and of its PR.
  Rejected: GraphQL (Approach 2), a persisted event log (Approach 3, violates "no
  new state store").
- **A2** [high] Implement time uses the marker's `duration_ms`; the pipeline emits
  it (agent-workflow `scripts/post-run-report.sh:633`). Bridge parses it
  additively (`runrecord.go:46-49`).
- **A3** [med] Gates end at the newest trusted review-verdict comment on the PR
  (`<!-- review-pr:` marker), not at `ready_for_review`. Evidence:
  bridge#435 stayed a draft for 9 days after `Review held` until a human readied
  and merged it, so draft→ready includes human waiting. Rejected: `ready_for_review`
  as the boundary, which would count that wait as active gates.
- **A4** [med] After the verdict, the time until merge is *waiting for review* on
  the human path (verdict not `approve`, or a `Merge is yours` / `Review held`
  comment), else *merge* (active). Rejected: an `auto_merge_enabled` event. A probe
  of game-rhyflitzer#2197 and bridge#435 showed the REST timeline does not carry
  it, and `merged_by` is the operator on both paths.
- **A5** [med] Flow counts closed issues that were labeled `ai-implement` at some
  point and are not closed as `not_planned`. Rejected: every closed issue — manual
  issues would dilute the pipeline's number.
- **A6** [med] ISO weeks use the serve host's local zone (`time.Local`), which is
  the operator's. Rejected: UTC, which shifts Sunday-night closes into the next week.
- **A7** [med] Efficiency is Σactive ÷ Σtotal over the week's issues. Rejected:
  mean of per-issue ratios, which lets one tiny issue swing the week.
- **A8** [med] The timeline bar renders in the existing inbox issue detail panel
  only (open candidates, partial timeline). Closed issues are served in
  `GET /api/flow`'s `issues` for #386's drill-down; no new page here.
- **A9** [med] The linked PR is the newest trusted run marker's `pr`. Rejected:
  cross-reference parsing of `Closes #N` — untrusted and ambiguous.
- **A10** [high] Lookback 30 days, refresh hourly, cache in memory per
  `(repo, number, closed)` — the AC's own example and the collector's existing
  cache pattern (`collector.go:157`, `:848-898`).
- **A11** [high] No one-way door: an additive endpoint, additive JSON fields,
  additive struct fields, no credentials, no money beyond a bounded REST read
  budget (≈3 calls per newly closed issue, once).
- **A12** [med] With runs but no linked PR, the time from the last run to the
  close is *waiting for review*: a person closed it. Rejected: stretching the
  last implement interval to the close, which would count human time as agent
  time.

## Consequences

- REST budget: first fill ≈ (1 list page + ~3 calls × closed pipeline issues in
  30 days) per wired repo; afterwards about one list call per repo per hour plus
  ~3 per newly closed issue.
- The issue detail's live read gains one or two calls (issue timeline, PR
  timeline), still at most once a minute per issue.
- Time an issue sat `parked` counts as waiting in whatever stage it was in; parked
  issues pull a week's efficiency down.
- Retries show as several implement segments with waiting gaps between them.
- `cmd/bridge/pipeline.go` (`cockpitSources`) is also edited by #402's plan —
  dispatch #403 after #402 lands to avoid a conflict.
