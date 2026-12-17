# Inbox write actions — Retry, Retry with, Park (#374)

Status: approved (headless quick enrich, 2026-12-17)

## Why

#368 shipped the read-only inbox in `bridge serve`; #382 added its first write
(Merge). A card that says "task_failure" or "review blocked" still sends the
operator to GitHub to re-trigger or shelve the issue. #374 adds the three
actions the cockpit-today wireframe already draws on those cards
(`docs/design/cockpit-today/wireframe.md:43`: `[Retry] [Retry with ▾] [⋯]`),
so the decision is taken where it is read.

## Goals

- **Retry** — re-dispatch the issue through the same guarded label swap the
  timer uses (#253), same agent/model.
- **Retry with** — replace the issue's `agent:*`/`model:*` labels with an
  operator-chosen pair, then re-dispatch.
- **Park** — add `parked`; the card moves to the Parked group, state is kept.
- Every action: `ConfirmDialog` → bearer + same-origin guard → server re-checks
  the issue against fresh forge state before writing.
- One re-dispatch function, two callers (timer tick and button), as #253's spec
  promised (`docs/superpowers/specs/2026-11-11-retry-only-dispatch-design.md:28-30`).

## Non-goals

- Forgejo / Azure DevOps (the inbox is GitHub-only, `internal/cockpit/inbox.go:146`).
- Unpark, "Open in Claude", actions on Waiting / Parked / Merge cards.
- Changing `NextAction`, the pipeline, or `agent.yml`.
- Making the WebUI an engine: no scheduling, no automatic retries from `serve`.

## Anti-goals

- A button that can fire a second pipeline run on top of one in flight.
- A button retry invisible to the dispatcher (no redispatch comment, no ledger
  row) — the next tick would stack another run, or the budget rung fails open.
- A half-done swap that leaves `ai:retrying` on an issue that never had
  `ai-implement`.

## Approaches

1. **Server-side label swap in `serve`, shared helper in `internal/dispatch`
   (chosen).** `serve` calls the same `dispatch.Retry` the tick calls. Cheap,
   immediate, no Claude session, same comment and guard semantics.
2. **Launch a Claude session (`/gh:implement`-style) like the Pipeline board's
   Dispatch.** Rejected: a paid session to flip three labels; and the
   re-dispatch needs `Redispatch`'s remove/re-add, which `/gh:implement` does
   not do.
3. **Shell out to `bridge dispatch --retry-only`.** Rejected: it retries every
   candidate the tick would, not the one card clicked, and cannot do Retry with.

## Design

### Shared re-dispatch helper (`internal/dispatch/retry.go`)

Extract the body of `applyRetry` (`cmd/bridge/dispatch_retry.go:131-143`) into

```go
func Retry(ctx context.Context, gh retrier, owner, repo string, number int,
    labels []string, reason string) (fired bool, err error)
```

`retrier` = `labelSwapper` + `CommentIssue`. It runs `Redispatch`, then posts
`RedispatchComment(reason)`. `fired` is true once the pipeline was triggered
(swap completed, or failed only at step 4) — exactly `applyRetry`'s `booked`.
`applyRetry` becomes a one-line caller; its behaviour is unchanged.

### Relabel helper for Retry with

```go
func SwapSelectors(ctx context.Context, gh labelSwapper, owner, repo string,
    number int, current []string, sel Selector) error
```

Removes every `agent:*` / `model:*` label in `current` that is not in the
selection, then adds the selection's labels. Runs **before** `Retry`, so the
`ai-implement` `labeled` event's payload already carries the new pair
(agent-workflow's `classify-task.sh` reads `ISSUE_LABELS` from the event). A
failure here leaves `ai-implement` untouched — no run fired, nothing to book.

### Roster (`internal/dispatch/selectors.go`)

A fixed list of `Selector{Agent, Model}` pairs mirroring agent-workflow's
`scripts/classify-task.sh:138-185`, retired models excluded:

- `agent:claude` + none / `model:opus` / `model:sonnet` / `model:haiku` / `model:fable`
- `agent:opencode` + none / `model:glm` / `model:glm-flash` / `model:minimax-m2` /
  `model:deepseek-v32` / `model:deepseek-v3` / `model:deepseek-r1` /
  `model:qwen3-coder` / `model:qwen3-27b` / `model:gemini-flash` /
  `model:mistral-large` / `model:codestral` / `model:llama-4-maverick` /
  `model:qwen-coder`

"none" means the agent label alone (the workflow's `default-model`). Only
matching pairs exist, because a mismatched pair only warns and falls back
(`agent-workflow/docs/CONSUMER-SETUP.md:534`). `GET /api/inbox/selectors`
(open, read-only, static) serves it to the picker.

### Endpoints (`internal/api/inbox_actions.go`)

Both registered as exact patterns behind
`requireTokenConfigured → requireBearer → requireSameOrigin`, like
`/api/inbox/merge` (`cmd/bridge/serve.go:349`).

- `POST /api/inbox/retry` — body `{repo, number, agent?, model?}`. No
  `agent` = Retry; `agent` (+ optional `model`) = Retry with. An agent/model
  not in the roster → 400.
- `POST /api/inbox/park` — body `{repo, number}`.

Per-issue in-flight exclusion (`sync.Map`), as `PipelineHandler.exclusive`.

Allowed actions per card kind — the issue text, literally:

| Card kind | Retry | Retry with | Park |
|---|---|---|---|
| `retry` (ActionRetry) | ✓ (primary) | — | — |
| `human` (ActionHuman) | ✓ | ✓ | ✓ |
| anything else / absent | 409 `not on the inbox` | 409 | 409 |

### Server-side checks before any write (`cmd/bridge/inbox_actions.go`)

1. The card is in the current inbox snapshot with an allowed kind
   (`Collector.InboxCard(owner, name, number)`, a general sibling of
   `MergeCard`).
2. Resolve repo + client (`mergeRepo` / `repoClient`; unknown → 409, no token →
   422, non-GitHub → 422).
3. **Fresh re-evaluation** (retry only): `GetIssue` + `ListWorkflowRuns`, then
   `NextAction(StateFor(...))`. Refuse 409 when the fresh kind is not the
   card's kind any more (e.g. now Wait because a run started, or a redispatch
   comment landed), when `ai-implement` is absent (`not dispatched`), or when
   `ai:retrying` is present (`retry interrupted`). This is what keeps a button
   retry off an in-flight run and off a concurrent tick's swap.
4. Park re-reads the issue's labels only: already parked → 200 idempotent.

The attempt cap and budget rung are **not** applied: the click is the human
decision those gates exist to ask for (the wireframe draws Retry on an
"attempt 2/2" card).

### What a Retry writes

- `Retry(ctx, gh, owner, repo, n, []string{"ai-implement"}, reason)` with
  reason `cockpit` or `cockpit, agent:opencode model:glm`. The comment is
  `Re-dispatched by \`bridge dispatch\` (retry: cockpit…).` — the prefix is what
  `LastRedispatch` keys on (`internal/dispatch/retry.go:11-31`), so the next
  tick sees "re-dispatch owes a report" (rows 15a-15b) and does not stack a run.
- When `fired`: one `usage.Run{At: now, Repo, Issue, EstUSD:
  cfg.Budget.MeanRunCostUSD}` appended through the existing `recordRuns`
  (`cmd/bridge/dispatch.go:510`), config via `loadDispatchConfig`. Nightly and
  lane counters are not touched.
- Then `go collector.CollectRepo(ctx, owner, name)` on the server ctx, like
  Merge.

Response: `200 {"retried": true, "labels": [...]}`; ledger-write failure after
a fired run → still 200 with `"warning": "run not booked: …"` (the run is
real); forge failure → 502 `forge call failed`, detail logged only.

### Park

`AddLabels(..., ["parked"])`, no comment, then refresh. `200 {"parked": true}`.

### Web

- `InboxCard.svelte` gets an action row (`CardActions.svelte`): retry card →
  `[Retry]` primary; human card → `[Retry] [Retry with ▾] [⋯ → Park]`.
- `Retry with ▾` opens a picker (select of roster pairs, labelled
  `claude · sonnet`, `opencode · default`, …) that leads into `ConfirmDialog`.
- `ConfirmDialog` gains `retry`, `retry-with`, `park` verbs with their own
  effect text — **not** the "starts a paid Claude session in worktree…" copy:
  - retry: "Removes and re-adds `ai-implement`, which starts a new pipeline run
    (same agent and model). Posts a re-dispatch comment."
  - retry-with: "Replaces the agent/model labels with `agent:x` `model:y`, then
    re-adds `ai-implement` …"
  - park: "Adds `parked`. The dispatcher and the inbox leave the issue alone
    until the label is removed."
- Token / 401 / 403 / 409 / 422 handling as `StuckActions.svelte`; success
  reloads the inbox.

## Assumptions

- **A1** [high] Retry uses the swap + comment the tick uses, extracted into one
  `dispatch.Retry`. Rejected: calling raw `Redispatch` from `serve`.
  `retry-only-dispatch-design.md:28-30` and `:161` fix "one shared function,
  also used by the inbox Retry button"; `cmd/bridge/dispatch_retry.go:131-143`
  is the body to extract.
- **A2** [high] Retry with writes `agent:*`/`model:*` labels even though
  `docs/plans/2026-07-27-bridge-dispatcher-plan.md:43` and
  `cmd/bridge/dispatch.go:405-408` say bridge never writes them. Reconciled: that
  rule is "the dispatcher never *decides* the model"; here the operator picks
  and confirms the pair, which issue #374 explicitly asks for. The tick keeps
  the rule; the doc comment gets a sentence naming the one exception.
  Rejected: dropping Retry with.
- **A3** [med] The roster is a fixed list in bridge mirroring
  `agent-workflow/scripts/classify-task.sh:138-185`, retired `gpt-oss-120b`
  excluded. Rejected: reading repo labels (only `agent:claude`/`agent:opencode`
  are provisioned — `ensure-issue-labels.sh:122-123`, `gh label list` on
  bridge), or fetching/parsing the bash script at runtime.
- **A4** [med] Only matching agent/model pairs are offered, plus "agent,
  default model". Rejected: two independent dropdowns. `CONSUMER-SETUP.md:534`:
  a mismatched label warns and falls back.
- **A5** [high] Selector labels are swapped before the `ai-implement`
  remove/re-add. Rejected: adding them in `Redispatch`'s step-3 call, which
  would also renumber `RedispatchError.Step` that `applyRetry`'s booking keys
  on (`dispatch_retry.go:135`).
- **A6** [high] Retry re-adds `ai-implement` only, not the lane's
  `EffectiveLabels()`. Rejected: resolving the lane (needs the per-repo
  `agent.yml` gate fetch). `Redispatch` removes only `ai-implement`
  (`internal/dispatch/redispatch.go:37-63`), so the gate labels of the first
  dispatch are still on the issue — "same as before" holds.
- **A7** [high] Action availability follows the issue text literally:
  `retry` cards offer Retry only; `human` cards offer all three. Server
  enforces it. Rejected: Park on retry cards.
- **A8** [med] A button retry bypasses the attempt cap and budget rung but is
  booked in the usage ledger at `MeanRunCostUSD`. Rejected: no booking (the
  Pipeline board's Dispatch launches a session and books nothing,
  `cmd/bridge/pipeline.go:268`, but that leaves real spend invisible to the
  rung); applying the cap (the wireframe draws Retry on an "attempt 2/2" card,
  `docs/design/cockpit-today/wireframe.md:42-43`).
- **A9** [high] Before a retry the server re-reads the issue and runs and
  recomputes `NextAction`; it refuses unless the fresh kind still matches the
  card, `ai-implement` is present and `ai:retrying` absent. Rejected: trusting
  the snapshot (up to an issues-tick old). Same checks as
  `retriesForRepo` (`dispatch_retry.go:42-104`) and `RetryCandidate`
  (`internal/dispatch/retry.go:59-75`).
- **A10** [high] Park adds `parked` only, no comment, no label removal. The
  issue says "keeps state"; `IsParked` (`internal/dispatch/eligible.go:36`)
  already makes the dispatcher and inbox treat it as parked.
- **A11** [high] Routes are exact patterns under `/api/inbox/` behind the same
  guard chain as merge, tested in the same style as
  `TestInboxRoutes_MergeGuarded_ReadsOpen` (`cmd/bridge/serve_test.go:254`).

## Consequences

- The roster drifts when agent-workflow adds or retires a model; a bridge PR is
  needed to follow. The label still works if set by hand on GitHub.
- `model:*` labels get created on first use (GitHub's add-labels API creates
  missing labels, uncoloured).
- A retry after the pipeline's own attempt cap makes the pipeline report a
  further attempt; the pipeline may park the issue again by itself.
- Retry on a `human` card with an open agent PR re-runs on top of that PR; what
  happens to the existing branch is the pipeline's behaviour, not bridge's.
- The ledger file has no lock (`internal/usage/ledger.go:31-81`): a button retry
  in the same moment as a tick's write can lose one row.
- Button retries do not count toward the nightly cap or lane counters.
- Retry-with leaves no `agent:*`/`model:*` from the previous run on the issue,
  so a later plain Retry also uses the new pair.
