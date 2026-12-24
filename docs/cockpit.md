# Cockpit (WebUI), the Inbox and the Pipeline board

The cockpit is the Svelte page served by `bridge serve` (port 7777). It opens on
the **Inbox**: the issues that need a person, with everything that is merely
running or retrying as a one-line status. The **Pipeline board** — what is
running, what is ready to dispatch, what is held, and what still needs
enrichment, across all local clones — is the second area, reachable from the
header, which carries the Inbox card count as a badge. The **Dispatcher** area
shows what the dispatch timer picked, or would have picked, and why (see
"Dispatcher area" below). Design:
[`docs/superpowers/specs/2026-10-24-bridge-cockpit-design.md`](superpowers/specs/2026-10-24-bridge-cockpit-design.md)
and [`2026-11-11-issue-inbox-design.md`](superpowers/specs/2026-11-11-issue-inbox-design.md),
wireframes and flows: [`docs/design/cockpit/`](design/cockpit/).

## URLs

Every area is addressable by the URL hash, so a link from a report, a
notification or a Telegram message opens the place that needs attention —
on a phone as well as on a PC. Back and Forward work.

| Hash | View |
|---|---|
| `#inbox`, `''`, `#`, anything unknown | Inbox |
| `#pipeline` | Pipeline board |
| `#milestones` | Milestones (close a milestone, carry its open issues) |
| `#dispatcher` | Dispatcher |
| `#stats` | Stats (subscription usage) |
| `#arch` | Architecture |
| `#inbox/<owner>/<repo>/<n>` (`n` a positive integer) | Inbox with that issue's detail open |

- An unknown hash shows the Inbox.
- The detail route shows "Not in the inbox." when the issue is not an inbox
  candidate (the endpoint answers 404), and makes no extra forge call.
- The repo filter's query string combines with any hash, e.g.
  `/?repo=github:o/r#pipeline`.

## Inbox

The unit of work is the **issue**. Since the pipeline posts a run marker on every
run (agent-workflow ADR-021), bridge has one answer to "does this issue need a
person?": `dispatch.NextAction` over the issue's latest marker. The Inbox is that
answer on a page. It is read-only — Retry, Retry with and Park are a follow-up.

### Candidates

An open issue is an inbox candidate when its repo is a **wired GitHub repo**
(the board's `Wired` rule) and it carries any of `ai-implement`, `ai:failed`,
`ai:partial`, `ai:done`, `ai:paused`, `ai:review-blocked`, `ai:review-failed`,
`ai:runner-blocked`, `ai:checks-blocked`, `parked`, `🧊 parked`. Anything else
can only be `ActionNone`, so it is skipped without reading its comments. Forgejo
and Azure DevOps have no run marker and never appear.

### Where an issue lands

| `NextAction` | Where |
|---|---|
| `ActionHuman`, reason `parked` | **Parked**, a folded group |
| `ActionHuman`, any other reason | **Cards**, kind `human` (●) |
| `ActionRetry`, attempts at `limits.max_attempts` | **Parked**, reason `attempt cap N/M` |
| `ActionRetry` | **Cards**, kind `retry` (↻) |
| `ActionWait` | **Running & waiting**, one line each |
| `ActionNone` + `ai:done` + merge evidence | **Cards**, kind `merge` (✓), see below |
| `ActionNone` | not shown |

The reasons are `Action.Reason` verbatim, with one exception: a retry whose
prior attempts reached the dispatcher's `limits.max_attempts` shows under
**Parked** with reason `attempt cap N/M`. The dispatcher refuses such a retry
before the label swap, so the pipeline never runs and never applies the
`parked` label — bridge derives the card from the thread it already read and
writes nothing (see [`dispatch.md`](dispatch.md), "Attempt cap"). The cap is
re-read from the dispatch config on every rebuild; a config load error, or a
cap of `0`, leaves the issue as an ordinary `retry` card. The row-by-row
mapping that produces the other reasons is in [`dispatch.md`](dispatch.md)
("When a run fails").

Cards sort by urgency group, oldest first within a group:

1. Work exists and waits for review: `review blocked`, `review failed`, `checks blocked`, `partial`, plus every `merge` card.
2. A run stopped: every other `human` reason except group 4.
3. `retry` cards.
4. No information: `no run marker`, `retry never reported`, `re-dispatch never reported`.

A card shows `repo#n`, the title, the reason, and — when the issue has a marker
— `agent · model · cost · #attempt`, plus Issue / PR / Run links. Its age is the
marker's `posted`, or the issue's `updated` when there is none. Tapping a card or
a waiting line opens the issue detail: every trusted marker on the issue, newest
first, read live unless the collector already read that thread in the last
minute. Esc or ← returns to `#inbox`; that pushes a history entry, so Back after
a close re-opens the detail.

### Merge cards

A successful run (`ai:done`) leaves nothing for the dispatcher to do, but its
PR still waits for a person. Such an issue becomes a **merge card** when all of
this holds:

- the issue is open, carries `ai:done`, is not parked, and does **not** carry
  `ai-review-ai-merge` (that lane merges its own PRs);
- any failure / blocked / paused / parked state would keep its own card — the
  merge rule only ever applies where `NextAction` is `ActionNone`;
- exactly **one** open PR closes the issue (`Closes #N`) **and** was opened by a
  trusted pipeline identity (see `BRIDGE_PIPELINE_BOTS`). More than one → the
  card shows `several open PRs close this issue` and no Merge.

The card shows the PR's `## Summary` section (or "no summary in PR body"), the
AI review verdict with a "for the current head" check, `checks passed/total`,
and the changed files with +/− counts (first 100). **Merge** renders only when
nothing blocks it; otherwise its slot shows the reason:

`draft` · `checks running` · `checks failing` · `no checks reported` ·
`no review yet` · `review on older commit` · `review: request_changes` /
`block` / `review_failed` · `conflicts` · `several open PRs close this issue` ·
`forge read failed (evidence stale)`.

Checks are green when every check run on the head SHA is `completed` with
conclusion `success`, `neutral` or `skipped` **and** every commit status is
`success`. A head with no checks at all is `no checks reported`, never green.
`mergeable_state` `blocked` or `behind` is left to GitHub, which refuses the
merge itself and whose message is then shown; only `dirty` reads as
`conflicts`.

The verdict is read from PR comments by trusted identities only: ADR-022's
`<!-- ai-review: {…} -->` marker (v1) when present, else the
`<!-- review-pr:<sha> -->` anchor plus a ``verdict: `…` `` line. The latest
verdict on the PR's **current** head SHA wins; one only on an older commit
reads as `review on older commit`. The comparison ignores case and accepts an
abbreviated SHA (7 hex or more) as naming the head it is a prefix of, so a
short anchor is not mistaken for a verdict on another commit.

Evidence is gathered on the issues tick and cached per `(repo, PR, head SHA)` —
a push invalidates it, and checks that are still running or absent are re-read
every tick. `GET /api/inbox` makes no forge call. A failed read keeps the last
reading, marks it `stale`, drops Merge and adds a `merge owner/name#N` entry to
`errors`.

### Freshness

Comments are read only for candidates, and only when the issue's `updated` has
moved since the last read — a new comment moves it, so an unchanged issue costs
no call. A failed read keeps the stale thread (the card stays) and shows a
`Could not read comments: …` line; the next tick retries it. When the runs tick
sees a run that was in flight for a candidate finish, it re-reads that repo right
away, so a fresh report shows within about a minute instead of at the next
10-minute issues tick.

## Board columns

| Column | Contents |
|---|---|
| Running | Pipeline workflow runs (queued / in progress), issues labelled `enrichment-ongoing`, and live agent sessions. The count covers active work only: idle sessions fold into **Idle sessions**, and an `enrichment-ongoing` issue unchanged for 6 h+ folds into **Stuck enriching** (a label a finished run never cleared; each card offers **Clear lock** and **Clear & re-enrich**). A pipeline run shows its runtime in minutes, orange from 30 min, red from 60 min |
| Ready | Issues that pass `dispatch.Eligible`, in the dispatcher's own order (`repo_priority` from `dispatch.json` included), each with a verdict badge (see below) |
| Held | Otherwise eligible issues blocked by `outside active milestone` or `open PR` |
| Needs enrichment | Issues labelled `needs-enrichment` or `❓ to-be-defined` |

"Ready" is exactly `dispatch.Eligible`. Since the dispatch change in this release
it also requires an `## Implementation Plan` heading in the issue body (see
[`dispatch.md`](dispatch.md)). Ready/Held are only computed for GitHub repos that
carry `.github/workflows/agent.yml` or `agent-implement.yml` ("wired").

### Dispatch verdicts and the gate strip

After each issues refresh (10 min) the collector runs the dispatcher's own
decision function (`dispatch.Evaluate`, the same code a real tick runs) over the
collected repos, as of the **next acting window**: window gating is ignored, and
the budget rung and nightly cap are evaluated as they will apply at the next
window opening. So a Ready badge answers "what will the next tick inside a window
pick", which stays informative all day. `dispatch.json` and the dispatch state are
re-read on every refresh, so config edits show without restarting `serve`.

The preview evaluates only the repos the newest fetching dispatch tick decided
on (its journaled `repos`), intersected with the same per-owner opt-in filter the
tick applies (judged against `dispatch.env`'s `GH_TOKEN`). A repo `serve` can read
but the tick skipped (an owner not opted in, no token, a failed fetch) gets no
verdict and does not count toward the gates. Before the first fetching tick (or
after 7 days without one) the preview is unscoped. One config edit lags: a repo
newly opted in through a lane shows only after the next fetching tick has
journaled it, while opting a repo out shows on the next refresh.

- **Ready badge:** `next` (would dispatch) or `skip: <reason>`, plus the lane and a
  lane-downgrade reason when set.
- **Gate strip** above the columns (and on the Dispatcher area): the *current*
  state, i.e. window open or closed and the next opening, budget rung used/allowed,
  nightly count/cap, global open PRs/cap, paused, last tick, and each lane's mode
  and count. Same figures as `bridge dispatch status`.

The **global open-PR gate is an approximation.** The preview counts open agent
PRs only in the repos this cockpit collects them for: in-scope repos (see "Repo
scope"), and among those only wired GitHub repos with a Ready or Held candidate.
The real tick counts them in every discovered GitHub repo. So when agent PRs
are open in a hidden repo, or in a repo with no candidate, the strip can show
the gate open and a Ready badge `next` while the tick refuses with the global
open-PR cap. Closing the gap would cost forge calls for hidden repos, which the
scope exists to avoid.

A failed preview shows under `errors` with source `dispatch`; the last good
preview is kept.

## Milestones area

`#milestones` closes a milestone and moves its open issues to another one,
on GitHub and Forgejo repos. Design: [`docs/design/milestone-close/`](design/milestone-close/).

- **Pick a repo** from the dropdown. It lists the GitHub and Forgejo repos the
  repo filter lets through; picking one asks for the API token when none is
  stored, and reads `GET /api/milestones` (see "API" below).
- **The table** shows every open milestone, plus the closed ones that still
  hold open items, marked `closed`: their leftovers can be moved out the same
  way (`Move open issues…`). Due dates show as the forge stores them.
- **The dialog** names the source and the target, `backlog` (any case)
  preselected when the repo has an open one. Without one, a target has to be
  picked before the button enables. With no open items there is nothing to
  pick. The forge's open count includes pull requests: **issues move, pull
  requests keep their milestone**.
- **Dispatcher warning.** When the source is the repo's only open milestone
  with a due date, the dialog warns that closing it stops the dispatcher from
  filtering that repo by milestone, so any ready issue becomes dispatchable.
  API callers get no such warning.
- **Result.** One line, e.g. `✓ Moved 5 issues to backlog · v0.3 is closed`,
  or `✗ <message>` when the server stopped. The list is read again either way
  (not after a rejected token or origin). A run that stopped halfway can simply
  be repeated: it continues where it stopped.

## Dispatcher area

Reads the dispatch journal (see "Dispatch journal" in [`dispatch.md`](dispatch.md)),
so it shows dry-run and live ticks alike. Read-only: no buttons.

- **Summary (top):** one row per issue seen as a candidate in the period (1 / 7 /
  30 days, default 7): how many timer ticks evaluated it, how many would have
  picked it, and its most frequent reason. Only `trigger: timer` ticks count, so a
  hand-run `dispatch now` does not double-count a night. "Picked" includes a
  dry-run lane's would-dispatch.
- **Timeline:** one chip per tick with its picked count (dimmed at 0). Clicking a
  summary row filters the timeline to the ticks where that issue was a candidate
  and opens the latest.
- **Tick detail:** the ranked list from that tick: rank, verdict, deciding rung,
  skip reason, and the gates at that moment.
- **Repo scope:** the summary and the tick detail list in-scope entries only,
  but not silently — a note says "N entries from repos outside this instance's
  scope" with a `show` / `hide` toggle that re-loads with `?scope=all`. The
  dispatcher's repo set comes from `dispatch.json`, not from this instance's
  scope, so it can still act on repos the cockpit hides, and those actions
  spend budget and open PRs. A tick header's picked/skipped counts reflect the
  in-scope decisions unless they are revealed.

## Stats area

Where this host's Claude subscription went in the current and the previous
weekly window. Read-only: no buttons beyond the window toggle and a retry.
The repo filter bar is hidden, as for the Dispatcher — the view is host-wide.

**What the figures are.** API-equivalent cost: what the same turns would have
cost through the API, priced with bridge's own table
(`budget.pricing` in [`dispatch.md`](dispatch.md)). The subscription's weekly
limit is weighted in a way Anthropic does not publish, so **none of this is the
quota**. Read the proportions and the burn rate, not the dollars.

**Sources.**

| Source | Read from | Classified by |
|---|---|---|
| `interactive` | `~/.claude/projects/**/*.jsonl` | anything not under the autopilot root |
| `autopilot` | the same transcripts | `cwd` under `~/.cache/agent-workflow/autopilot/` |
| `pipeline` | `~/.cache/bridge/usage.json` | every run bridge dispatched |

- **This host only.** Transcripts written on other machines that share the
  subscription (WSL2, Win11) are not read. The page says so.
- **Autopilot is a path prefix, never a substring.** An ordinary worktree named
  `autopilot` is interactive work. `/enrich --headless` launched from the
  cockpit's Enrich button runs in the repo directory, so it counts as
  interactive too.
- **Pipeline cost is an estimate**, the ledger's dispatch-time
  `mean_run_cost_usd` — runs execute on GitHub Actions and leave no local
  transcript. Runs labelled `ai-implement` by hand never reach the ledger and
  are invisible here. Pipeline runs therefore count towards the total, the
  sources, the projects and the days, and are absent from the model, agent and
  token-class splits.
- **Turns are deduplicated** on `(message.id, requestId)` across all files.
  Claude Code writes one row per content block of an assistant message, each
  repeating the same `message.usage`, so counting rows roughly doubles the cost.
  The dispatch budget rung does not read transcripts (#432), so its figure is
  not comparable with these.
- Subagent transcripts (`<session>/subagents/*.jsonl`, and rows with
  `isSidechain`) are included, and roll up into their parent session.

**The window** comes from `usage.weekly_reset` in `dispatch.json` (see
[`dispatch.md`](dispatch.md)). Unset or unparseable falls back to a rolling
seven days with a banner, rather than guessing a weekday — a wrong guess would
silently misalign every figure. The projection appears only with a configured
reset, and only after six hours of the window have elapsed. It names a day
you reach `usage.weekly_budget_usd` only when you have calibrated one.

### `GET /api/usage/weekly`

Read-only and guarded, like `GET /api/dispatch/history`. Memoized for 60 s; the
first call after a restart scans the whole transcript tree and can take
seconds. Other methods get `405`; a transcript, ledger or config read error
gets `502`.

```json
{
  "host": "hostname", "thisHostOnly": true, "basis": "api-equivalent",
  "resetConfigured": true, "warnings": [], "generatedAt": "RFC3339",
  "current": {
    "from": "RFC3339", "to": "RFC3339", "totalUsd": 612.0,
    "bySource": [{"key": "interactive", "usd": 563.0, "share": 0.92}],
    "byProject": [{"key": "repos/gh/o/bridge", "usd": 300.0, "share": 0.49}],
    "byModel": [], "byAgent": [], "byTokenClass": [],
    "context": {"threshold": 200000, "turns": 9501, "heavyTurns": 1995, "heavyUsd": 294.0},
    "days": [{"date": "2026-12-14", "usd": 180.0, "bySource": {"interactive": 180.0}}],
    "topSessions": [{"id": "", "project": "", "worktree": "", "source": "interactive",
                     "start": "RFC3339", "usd": 0, "turns": 0, "subagentUsd": 0, "peakContext": 0}],
    "projection": {"elapsedHours": 60, "remainingHours": 108, "paceUsdPerDay": 160,
                   "projectedUsd": 1120, "previousUsd": 1050, "budgetUsd": 900,
                   "reachesBudgetAt": "RFC3339", "warning": true}
  },
  "previous": {"...": "the same shape, projection null"}
}
```

- `byProject` keeps the top 10 and folds the rest into `other`; `topSessions`
  is the 10 most expensive.
- Every array is `[]` when empty, never `null`. A fresh install with no
  transcripts and no ledger answers `200` with zero totals.
- `warnings` carries the `weekly_reset` parse error when there is one.
- `resetConfigured: false` means the windows are the rolling fallback.

## Labels read

Classification is first match wins:

1. `parked` (legacy `🧊 parked`) or `roadmap`: ignored.
2. `enrichment-ongoing`: Running (kind `enrichment`).
3. `needs-enrichment` or `❓ to-be-defined`: Needs enrichment.
4. `ai-implement`: already dispatched, not a candidate (its workflow run shows under Running).
5. Otherwise, on a wired GitHub repo: `dispatch.Eligible` decides. Eligible: Ready. Rejected with `outside active milestone` or `open PR`: Held. Rejected with `no implementation plan` or `empty body`: Needs enrichment, with that reason shown as a badge on the card (these can be enriched; Enrich accepts them). Any other rejection is dropped. On unwired or non-GitHub repos such issues are dropped.

## Repo scope

One serve instance does not have to show every clone under the repos root. A
host file names the repos this cockpit is about:

`$XDG_CONFIG_HOME/bridge-serve/repos.json`, else
`~/.config/bridge-serve/repos.json` — the directory that already holds serve's
`env`.

```json
{
  "scope": {
    "exclude": ["github:freaxnx01/*"],
    "include": ["github:freaxnx01/bridge",
                "github:freaxnx01/ai-instructions",
                "github:freaxnx01/agent-workflow"]
  }
}
```

- Keys are `forge:owner/name`; patterns are `path.Match` globs, so `*` does not
  cross the `/`. Both sides are matched lower-cased, so a `FreaxNX01/Bridge`
  clone cannot slip past `github:freaxnx01/*`.
- A repo is **in scope unless** an `exclude` pattern matches it **and** no
  `include` pattern does. No file, or no `scope` key, means every repo is in
  scope — today's behaviour on a host that never wrote the file. Unknown
  top-level keys are ignored.
- The file is re-read on **every collect** (so at most 60 s old): a repo newly
  hidden by an edit leaves the board within one runs tick. `GET /api/repos` and
  the dispatcher history re-read it once **per request** — once, not once per
  repo or per decision, so a single response judges everything it carries
  against the same scope.

What an out-of-scope repo does:

- It costs **no forge call at all** — no issues, PRs, milestones, runs,
  comments, merge evidence or repo detail. The scope is applied before the
  per-repo fan-out, not after it.
- It is absent from `GET /api/pipeline`, `GET /api/inbox`, `GET /api/repos`
  (list and detail — the detail answers `404`), and from the board's sessions:
  a session running in a hidden clone or one of its `.worktrees/` disappears
  with it rather than showing as an unattributed card. A source error it raised
  before it was hidden (`issues owner/name`, `runs owner/name`) leaves `errors`
  with it, so the board stops naming it.
- Enrich, dispatch, clear-lock, merge and diff refuse it exactly as they refuse
  an unknown repo (`409 not on the board` / `not on the inbox`), because they
  look the card up on the board first.

The hiding is never silent: the header shows "N repos hidden by scope" with the
patterns as its tooltip, and `GET /api/pipeline` carries `scopeHidden`.

A malformed file — invalid JSON, a pattern `path.Match` rejects, a pattern
without a `forge:` prefix, or `include` patterns with no `exclude` (which would
hide nothing, since `include` only re-admits what an `exclude` hid) — keeps the **last good scope** (no scope at all when
there has not been one yet, so a typo on a fresh host hides nothing). It shows
under `errors` with source `scope` and logs one warning per distinct error, not
one per minute.

**Not scoped:** `bridge dispatch` (`dispatch.json` owns the dispatcher's repo
set — see the Dispatcher area below), `GET /api/overview`, `GET /api/agents`,
`/api/capture/` and `/api/tools/`.

## Refresh intervals and rate limits

| Source | Interval |
|---|---|
| issues | 10 min |
| runs | 60 s |
| sessions | 5 s |

Each source keeps its last good snapshot; a failing source is listed in `errors`
while the old data stays on the board. To spare the GitHub rate limit:

- PRs and milestones are fetched only for wired repos that have at least one gate candidate (an issue not carrying any of the labels above).
- Workflow runs are fetched only for repos that have an `ai-implement` issue.
- Merge evidence (PR, its comments, the head's checks and statuses, the files)
  costs five calls per merge candidate, and only when the cached reading is for
  another head SHA, older than the issues interval, or had checks still
  running. Waiting agent PRs are single digits in practice.
- The issue detail re-reads a thread at most once a minute; inside that window
  it is answered from the collector's comment cache. It is the one read that
  can reach the forge, so without the window a page looping it could exhaust
  the token's hourly REST quota.
- The merge card's diff is read only when the operator taps `[diff ▸]`: the PR's
  head, its files, and the head again (three calls), cached per
  `(repo, pr, headSha)`, and only ever for a PR the inbox is already showing. It
  is the single per-request forge read in the cockpit.

## API

All JSON. Every route below needs `BRIDGE_API_TOKEN` as
`Authorization: Bearer <token>`, and answers `503` when the token is unset.
Only the page itself and `GET /api/events` are open. Which routes additionally
require an `Origin` on the allowlist, and which accept a missing one, is in
**Auth**.

### `GET /api/pipeline`

```json
{
  "running": [{"kind": "pipeline|enrichment|session", "repo": "owner/name", "issue": 12,
               "title": "", "url": "", "status": "", "since": "RFC3339",
               "sessionId": "", "cwd": ""}],
  "ready": [IssueCard], "held": [IssueCard], "needsEnrichment": [IssueCard],
  "dispatchPaused": false,
  "collectedAt": {"issues": "RFC3339", "runs": "RFC3339", "sessions": "RFC3339"},
  "intervalsSeconds": {"issues": 600, "runs": 60, "sessions": 5},
  "errors": [{"source": "issues owner/name", "error": "", "since": "RFC3339"}],
  "skipped": [{"forge": "ado", "repos": 10}],
  "scopeHidden": 0,
  "scope": {"exclude": ["github:freaxnx01/*"], "include": ["github:freaxnx01/bridge"]}
}
```

`IssueCard` is `{forge, repo, number, title, url, labels[], reason?, verdict?,
verdictReason?, lane?, laneReason?}`; `reason` is set on Held cards, `verdict`
(`next` | `skip`) and the rest on Ready cards when the dispatch preview ran. The
board also carries `gates` (the gate-strip figures, see `dispatch.md`), omitted
when the preview has not run. Empty sections are `[]`, never `null`.

`skipped` lists forges the board has no client for (today: Azure DevOps), one
entry per forge with its repo count, sorted by forge; those repos are not
errors. A GitHub or Forgejo repo without a token still shows under `errors`. `issue`, `url`,
`sessionId` and `cwd` are omitted when empty.

`scopeHidden` is how many local repos this instance's scope keeps off the board
and is always present; `scope` names the patterns doing it and is omitted when
no scope is active (see "Repo scope").

### `GET /api/inbox`

Read-only and guarded, like `GET /api/pipeline`.

```json
{
  "cards": [{"repo": "owner/name", "number": 412, "title": "", "url": "",
             "kind": "human|retry|wait|parked|merge", "reason": "review blocked",
             "since": "RFC3339",
             "run": {"attempt": 2, "counts": true, "retryAttempt": 0,
                     "class": "task_failure", "decision": "stop", "status": "ai:failed",
                     "subtype": "", "agent": "claude", "model": "opus-5", "turns": 71,
                     "costUsd": 3.1, "pr": 415, "runUrl": "", "posted": "RFC3339"}}],
  "waiting": [InboxCard], "parked": [InboxCard],
  "collectedAt": "RFC3339",
  "errors": {"comments owner/name#5": "…"}
}
```

`run` is omitted when the issue has no readable marker. Empty sections are `[]`,
never `null`; `errors` is omitted when empty. `collectedAt` is the issues tick's.

A `merge` card carries one extra field, omitted on every other kind:

```json
{"merge": {"pr": 9, "prUrl": "", "headSha": "40-hex", "headRef": "", "baseRef": "main",
           "draft": false, "mergeableState": "clean",
           "summary": "the PR body's ## Summary section, or \"\"",
           "review": {"verdict": "approve|request_changes|block|review_failed",
                      "headSha": "40-hex", "current": true, "blocking": 0, "nits": 2,
                      "source": "marker|fallback"},
           "checks": {"state": "green|running|failing|none", "passed": 6, "total": 6},
           "files": [{"path": "a.go", "status": "modified", "additions": 3, "deletions": 1}],
           "filesTruncated": false,
           "stale": false, "canMerge": true, "reason": ""}}
```

`review` is `null` when no trusted comment carried a verdict; `blocking` and
`nits` are omitted for the `fallback` source, which does not carry counts.
`reason` is `""` exactly when `canMerge` is true, and the card's own `reason` is
`ready to merge` or that same blocker. `files` carries no `patch`: the inbox payload never
serves source code — the patches come from `GET /api/inbox/diff` below.

### `GET /api/inbox/{owner}/{repo}/{number}`

One issue plus its full run history, newest first. The issue must be one of the
collector's inbox candidates, so a caller with the token still reads nothing the
inbox does not already list. The thread is read live unless it was read less
than a minute ago (see Refresh intervals and rate limits):

```json
{"issue": {"repo": "owner/name", "number": 412, "title": "", "url": "", "labels": []},
 "runs": [RunRecord]}
```

| Status | Meaning |
|---|---|
| 400 | `number` is not a positive integer |
| 404 | Malformed path, the repo is not a wired GitHub repo the collector knows, or the issue is not one of its inbox candidates |
| 405 | Wrong method (`Allow: GET`) |
| 502 | The forge call failed; the detail is in the server log, never in the body |

### `GET /api/dispatch/history?days=7`

`days` is 1–30 (default 7); anything else is `400`.

```json
{
  "summary": [{"repo": "owner/name", "issue": 12, "title": "",
               "evaluatedTicks": 14, "pickedTicks": 3, "topReason": "type: bug vs feat"}],
  "ticks": [{"at": "RFC3339", "mode": "dry-run|live", "trigger": "timer|manual",
             "outcome": "decided", "pickedCount": 1, "skippedCount": 6,
             "candidates": [{"repo": "owner/name", "issue": 12, "dispatch": true}]}],
  "scopeHidden": 0
}
```

`topReason` is the most frequent `rank_reason` among the ticks that picked the
issue, else its most frequent skip reason.

Decisions about repos outside this instance's scope are left out before the
records are summarized; `scopeHidden` counts the distinct `owner/repo#issue`
they cover. `?scope=all` puts them back — `scopeHidden` is reported either way,
so the UI's note stays there to toggle back with.

### `GET /api/dispatch/ticks/{at}`

One full journal record (`at` as RFC3339, exactly as in `ticks[].at`) plus
`scopeHidden` for that record. `400` for a malformed timestamp, `404` when no
tick has that time. `?scope=all` as above. The record's `repos` — the repos the
tick scanned — is scoped like its decisions, so a hidden repo is not named
there either.

### `POST /api/pipeline/refresh`

Triggers a background re-collect of all three sources. Returns `202` with no body.

### `POST /api/pipeline/enrich` and `POST /api/pipeline/dispatch`

Body (max 4 KiB): `{"repo": "owner/name", "number": 12}`. Success (`200`):
`{"slot": "...", "alreadyRunning": false, "rcUrl": "..."}` (`rcUrl` omitted when
absent). The issue must currently be on the board: in Needs enrichment for
enrich, in Ready for dispatch.

| Status | Meaning |
|---|---|
| 400 | Invalid JSON, `number` not positive, or `repo` not `owner/name` |
| 401 | Missing or wrong bearer token |
| 403 | Origin missing or not allowed |
| 405 | Wrong method (`Allow` header set) |
| 409 | `not on the board` (also for an unknown repo), `ambiguous repo name` (two clones share the basename), or `launch already in progress` for the same repo and number |
| 422 | Enrich on a non-GitHub issue (headless enrich is GitHub-only) |
| 503 | `BRIDGE_API_TOKEN` is not set (writes fail closed) |
| 500 | `launch failed` (details are in the server log) |

### `POST /api/pipeline/clear-lock` and `POST /api/pipeline/clear-reenrich`

Body (max 4 KiB): `{"repo": "owner/name", "number": 12}`, like enrich and
dispatch. The issue must be a Running **enrichment** card unchanged for more
than 6 h — the same rule the **Stuck enriching** fold uses; a fresh lock is
refused so a running enrichment cannot be cut off. Success (`200`) is
`{"cleared": true}` for `clear-lock` and the enrich `LaunchResult` for
`clear-reenrich`, which clears first and only then starts the session Enrich
starts. The label is removed with the repo owner's **own** token (the same
per-owner client the collector reads with, not `GH_TOKEN`), and a
`🔓 Enrichment lock cleared from the cockpit at <UTC>` comment is posted
afterwards — best effort: a failed comment does not fail the request, and no
comment is posted when the removal failed.

Same statuses as enrich and dispatch, plus:

| Status | Meaning |
|---|---|
| 409 | `not stuck` (the card is an enrichment younger than 6 h) or `not on the board` (no such enrichment card) — the label is left alone |
| 422 | `lock clearing is not supported for this forge` (no label removal, e.g. Forgejo) or `no token for this owner` |
| 502 | `forge call failed` (the forge detail is in the server log, never in the body) |
| 500 | `launch failed` — `clear-reenrich` only: the lock stays cleared and the board reloads |

### `POST /api/inbox/merge`

Body (max 4 KiB): `{"repo": "owner/name", "number": 5, "pr": 9, "headSha": "<40-hex>"}`,
behind the same guard as the pipeline actions (token configured + bearer +
same origin). `headSha` is the head the card showed; `number` is the **issue**,
`pr` the pull request.

The issue must be a `merge` card of the current snapshot whose `merge.pr` is
exactly this `pr`. The server then re-reads the PR, its comments, checks and
statuses **live** and re-applies the same eligibility rule the card used — the
snapshot is never what a merge is decided on. The merge is
`PUT /repos/{o}/{r}/pulls/{n}/merge` with `merge_method: squash` and
`sha: headSha`, using the repo owner's **own** token, so a push between render
and click fails at GitHub even if bridge's re-check raced. Nothing is bypassed:
no admin merge, no retry with other parameters.

Success (`200`): `{"merged": true, "branchDeleted": true}`. The head branch is
deleted afterwards (`DELETE /git/refs/heads/<head_ref>`), and only when the
PR's `head.repo` names the base repo — never a fork's, and never when GitHub
reports no head repo at all (a deleted fork), because a blank head repo read as
"ours" would delete whatever base branch shares the head ref's name. A failed
delete does not fail the
merge: the answer is still `200`, with `"branchDeleted": false` and
`"branchError": "…"`. A ref that is already gone (the repo's own
`delete_branch_on_merge` got there first) counts as deleted.

| Status | Meaning |
|---|---|
| 400 | Invalid JSON, `repo` not `owner/name`, `number`/`pr` not positive, or `headSha` not a full 40-hex SHA |
| 401 | Missing or wrong bearer token |
| 403 | Origin missing or not allowed — or GitHub refused with 403, with its message as the reason |
| 405 | Wrong method (`Allow: POST`) |
| 409 | Not mergeable, with the reason: `not on the inbox`, `head moved`, `PR is not open`, or any card reason above — also GitHub's own 405/409/422 refusal, with its message (e.g. a required status check branch protection wants) |
| 422 | `no token for this owner`, or `merge is not supported for this forge` (everything but GitHub) |
| 502 | The forge call failed; the detail is in the server log, never in the body |
| 503 | `BRIDGE_API_TOKEN` is not set (writes fail closed) |

After a successful merge the repo is re-collected in the background, so the card
leaves the inbox on the next `inbox-updated` event rather than at the next
10-minute tick.

### `GET /api/inbox/diff?repo=owner/name&number=<issue>`

The read-only per-file diff of the PR on an issue's merge card, loaded lazily
when the operator taps `[diff ▸]`. `number` is the **issue**; the PR is
whichever one the card shows.

Like every read it needs `BRIDGE_API_TOKEN` as
`Authorization: Bearer <token>` (`requireTokenConfigured` + `requireBearer`).
**This is the one route with no Origin check at all** — not even the lenient
one the other reads use: browsers send no `Origin` on a same-origin `GET`, and
a bearer header is never attached cross-site, so the read is not CSRF-able and
an Origin requirement would only break legitimate clients.

The issue must be a `merge` card of the current snapshot; otherwise the answer
is `409 not on the inbox` and **no forge call is made**. There is no way to ask
for an arbitrary PR's code.

The patch served is always the code the card describes. GitHub's file listing
answers for the PR's *current* head, so a read that is not served from the cache
checks the PR's head before and after the file listing and refuses with
`409 head moved` when either is no longer the card's — the diff of a commit the
shown review verdict never covered is never served, nor cached under the old
SHA. The next collection brings the
card, and with it the diff, to the new commit.

```json
{"pr": 9, "headSha": "40-hex", "truncated": false,
 "files": [{"path": "a.go", "status": "modified", "additions": 3, "deletions": 1,
            "patch": "@@ -1,3 +1,4 @@\n…", "patchMissing": false}]}
```

`patchMissing` is true when the forge reported no patch at all — a binary file,
or one too large for it to diff — which an empty `patch` alone cannot be told
apart from an empty file. `status` is GitHub's own (`added`, `modified`,
`removed`, `renamed`, …). The first 100 files are served, like the card;
`truncated` repeats the card's `filesTruncated`. Empty `files` is `[]`, never
`null`.

Answers are cached in memory keyed `(repo, pr, headSha)`, LRU of 32 entries: a
card reopened at the same head costs no forge call, a push changes the head SHA
and therefore the key, and a failed or refused read is never cached. This single
lazy per-click read is the one exception to the collector's "no per-request
forge fan-out" rule.

| Status | Meaning |
|---|---|
| 400 | `repo` not `owner/name`, or `number` not a positive integer |
| 401 | Missing or wrong bearer token |
| 405 | Wrong method (`Allow: GET`) |
| 409 | `not on the inbox` — the issue is not a `merge` card of the current snapshot, or its repo is no longer wired; or `head moved` — the PR has been pushed since the card was collected |
| 422 | `no token for this owner`, or `merge is not supported for this forge` — the same refusals the merge endpoint gives, because the diff resolves the same repo and client |
| 502 | `forge call failed` (the forge detail is in the server log, never in the body) |
| 503 | `BRIDGE_API_TOKEN` is not set (the diff fails closed, like the writes) |

### `GET /api/milestones?forge=<forge>&repo=owner/name`

The milestones of one repo: every **open** one, plus the **closed** ones the
forge still counts open items in — those still hold issues to carry over.
`forge` is part of the request because the same `owner/name` can be cloned
from GitHub and from Forgejo, and only the one asked for is read.

Guarded like `GET /api/overview` (see **Auth**): it resolves the owner's own
token and can name private repos' milestones, so it needs the bearer.

```json
{"milestones": [{"number": 1, "title": "v1", "state": "open",
                 "due_on": "2026-12-31T00:00:00Z",
                 "open_issues": 5, "closed_issues": 12}]}
```

`number` is GitHub's milestone number and Forgejo's milestone id — whichever
the forge's issues API takes. `due_on` is absent when the milestone has none.
`open_issues` is the forge's own count and **includes open pull requests**, so
it can be higher than the number of issues a close would move. Empty is `[]`,
never `null`.

| Status | Meaning |
|---|---|
| 400 | `forge` empty, or `repo` not `owner/name` |
| 401 / 403 / 503 | Bearer, `Origin`, or `BRIDGE_API_TOKEN` not set |
| 404 | `unknown repo` — not a clone this instance knows on that forge |
| 405 | Wrong method (`Allow: GET`) |
| 422 | `no token for this owner`, or `milestones are not supported for this forge` |
| 502 | `forge call failed` (the forge detail is in the server log, never in the body) |

### `POST /api/milestones/close`

Moves a milestone's open issues to another milestone and then closes it.

```json
{"forge": "github", "repo": "owner/name", "milestone": 1, "target": 6}
```

`target` is optional: without it the open milestone titled `backlog` (any
case) is used. A `backlog` that does not exist is **never created** — the
request is refused instead. Guarded like the pipeline actions: token
configured, bearer, and an `Origin` on the allowlist.

**Issues move first, the milestone is closed last.** The first failed move
stops the run and leaves the milestone open, so running the same request again
continues where it stopped: the issues that already moved are no longer in the
source. A milestone that is already closed but still holds open issues is
emptied the same way, without being closed again. **Open pull requests keep
their milestone** — only issues move.

A run is detached from the request with its own two-minute limit, so closing
the browser tab does not strand it halfway. Afterwards — also after a partial
failure — the repo is re-collected in the background. One close runs per repo
at a time.

```json
{"moved": [287, 321], "target": "backlog", "closed": true}
```

`moved` is `[]` and `target` is `""` when nothing had to move; `closed` is
always `true` on success.

| Status | Meaning |
|---|---|
| 400 | Invalid JSON, `forge` empty, `repo` not `owner/name`, `milestone` not positive, or `target` negative |
| 401 / 403 / 503 | Bearer, `Origin`, or `BRIDGE_API_TOKEN` not set |
| 404 | `unknown repo`, or `milestone not found` |
| 405 | Wrong method (`Allow: POST`) |
| 409 | The target is closed, missing or the source itself; no `backlog` and none given; or a close is already running for this repo |
| 422 | `no token for this owner`, or `milestones are not supported for this forge` |
| 502 | The forge failed. After a partial run the message says how many issues moved and what failed, and that running it again continues |

Nothing is written for a `400`, `404` or `409`: the checks all run before the
first move.

### SSE

`GET /api/events` emits `pipeline-updated` whenever the board changes and
`inbox-updated` whenever the inbox changes; the page then re-fetches
`/api/pipeline` or `/api/inbox`. Each event fires only when its own payload
changed, so a board-only change does not wake the inbox and back.

SSE fires only on content changes, so on a quiet board it goes silent. The page
therefore also re-fetches `/api/pipeline` on a timer every `intervalsSeconds.sessions`
seconds (at least 5 s, 5 s before the first load) to keep `collectedAt` current
and avoid false stale warnings. Overlapping collects on the server (ticker vs.
manual refresh) coalesce: a second call while one is running returns at once.
The Inbox page polls `/api/inbox` every 60 s for the same reason.

## What the buttons run

Every button asks for confirmation first. Enrich, Dispatch and Clear &
re-enrich start a **paid Claude session**; Clear lock does not.

- **Enrich:** `bridge launch <name> -w enrich-<N> --agent claude --rc --prompt "/enrich <N> --headless"`
- **Dispatch:** `bridge launch <name> -w dispatch-<N> --agent claude --rc --prompt "/gh:implement <N>"`
- **Clear lock:** removes the `enrichment-ongoing` label and posts the audit
  comment — no session is started.
- **Clear & re-enrich:** does that, then runs the Enrich command above.

(The server also passes `--rc-wait 15s --json` and runs the child with a 60 s
timeout.) `launch --prompt` hands the text to claude as its initial prompt; it is
rejected for any other agent.

## Auth

Every HTTP route that can return private-repo data requires `BRIDGE_API_TOKEN`
as `Authorization: Bearer <token>`. If the token is unset, those routes answer
`503`. Only the page itself and `/api/events` (event names, no data) are open.

That is every route the server serves, except the two named open ones:

| Route | Guard |
|---|---|
| `/api/tools/*`, `GET`/`POST /api/repos`, `GET /api/repos/{owner}/{name}`, `POST /api/capture/{idea,issue}`, `GET /api/agents`, `GET /api/pipeline`, `GET /api/inbox`, `GET /api/inbox/{owner}/{repo}/{n}`, `GET /api/dispatch/*`, `GET /api/usage/weekly`, `GET /api/overview`, `GET /api/milestones` | token configured + bearer + allowed `Origin` if one is present |
| `POST /api/pipeline/{refresh,enrich,dispatch,clear-lock,clear-reenrich}`, `POST /api/inbox/merge`, `POST /api/milestones/close` | token configured + bearer + an `Origin` on the allowlist, which these **require** |
| `GET /api/inbox/diff` | token configured + bearer, and no `Origin` check at all |
| `GET /api/events`, `/` and the page assets | open |

- Without the token no route serves anything: the cockpit shows the server's
  `BRIDGE_API_TOKEN not set` message instead of data, and capture and repo
  creation stop working on that host. Any script that reads these endpoints
  must send the bearer.
- A missing `Origin` passes on everything in the first row (a browser sends
  none on a same-origin `GET`); one that is present must be on the allowlist
  below, otherwise `403`. That lenient check covers the **writes** in that row
  too — `POST /api/repos`, `POST /api/capture/{idea,issue}` and, under
  `--allow-writes`, `POST /api/tools/put_file` — even though they change state:
  their callers are FlowHub and scripts, which send no `Origin` at all. Only
  the pipeline actions, `POST /api/inbox/merge` and
  `POST /api/milestones/close` **require** one; the page is their only caller.
  `GET /api/milestones` sits in the first row for the same reason as
  `GET /api/overview`: it reads private repos live with the owner's token. The bearer is what defends the lenient routes — it lives
  in the page's `localStorage` and is never attached to a cross-site request —
  so a new write route added to that row inherits no `Origin` check worth
  relying on.
- `GET /api/usage/weekly` is guarded for the same reason as the rest: it serves
  no source code and no secrets, but it does name this host, its projects
  (home-relative; absolute for work outside `$HOME`), its worktrees and its
  session IDs — metadata about what you work on, private repos included. Reach
  the cockpit from a phone over a tunnel (or a VPN), not by binding it to a
  network you do not own.
- The `Origin` header must be `localhost:<port>`, `127.0.0.1:<port>`, or an entry in `BRIDGE_COCKPIT_ORIGINS` (comma-separated `host[:port]`). The allowlist is explicit and never derived from the request's `Host`, which defends against DNS rebinding.
- `bridge-serve.service` binds `0.0.0.0:7777` because FlowHub needs `/api/capture` over the LAN. Everyone who reaches that port needs the token, so a LAN neighbour reads nothing.
- The page stores the token in the browser after you enter it once with the 🔑 button. It never prompts on its own: a read refused for want of one says so, and a stored token the server rejects opens the dialog once.
- `BRIDGE_PIPELINE_BOTS` (comma-separated GitHub logins, default
  `github-actions[bot]`) are the identities the merge card trusts for PR
  authorship **and** for the review verdict. A repo whose pipeline runs under
  its own App (`PIPELINE_APP_ID`) posts re-reviews as that App's bot, so list
  that login here too — otherwise its re-review never counts and the card says
  `review on older commit`. Logins are matched case-insensitively, the way
  GitHub treats them. A verdict comment by anyone else is ignored, which
  is what stops an approval anyone could post from enabling Merge. The same
  list decides which `## ai-implement run` reports count towards the
  dispatcher's attempt cap — for the tick, the retry pass and the inbox's
  parked cards alike (see [`dispatch.md`](dispatch.md), "Attempt cap"), so a
  fleet that does not list its App bot never sees the cap fire.

## Known limits

- The board has clients for GitHub and Forgejo only. Clones on any other forge
  (Azure DevOps today) carry no issues on the board; they show as one muted
  line per forge, from `skipped` in `GET /api/pipeline`, and are not errors. A
  GitHub or Forgejo repo whose owner has no token is still an error.
- The first sessions collect takes about 35 s.
- Subagent visibility is not built yet.
- A session card shows an "Open RC" link only when its sessionId looks like `session_…`.
- A run names its issue only by display title, so a **pipeline retry** — a
  `workflow_dispatch` run whose display title is the workflow name — cannot be
  attributed to an issue. Such an issue's latest marker already says
  `decision: retry`, which reads as "pipeline retrying", so the Inbox is still
  right.
- Two open issues with the **same title** in one repo both read as running while
  one run is going, for the same reason.
- Issues whose last run predates agent-workflow v2.2.0 carry no marker and read
  "no run marker" (urgency group 4). There is no fallback parser for the visible
  report: a pre-marker report carries neither class nor decision.
- The Inbox's only write is Merge. Retry, Retry with another agent/model and
  Park are a follow-up (#374), as are blocked interactive sessions (#375), and
  the PR diff in the merge card is #383.
- A merge card's verdict comes from the PR's comment thread, which is paged
  with the same cap as an issue's. On a thread longer than that the latest
  verdict can fall past the cap, and the card then says `no review yet` or
  `review on older commit` — it fails safe, so no merge happens on a verdict
  bridge could not read.

## Rollout (operator steps)

1. `just build`
2. Add `BRIDGE_COCKPIT_ORIGINS=bridge.home.freaxnx01.ch` to `~/.config/bridge-serve/env` (`BRIDGE_API_TOKEN` is already set there).
3. Restart `bridge-serve.service`.
4. Add the Traefik route `bridge.home.freaxnx01.ch` to `192.168.1.108:7777` behind Authentik forward-auth (`homelab-service-routing` skill).
5. Open the page and enter the token once with the 🔑 button.
6. Click Enrich on one GitHub issue and check that a session card appears under Running.
