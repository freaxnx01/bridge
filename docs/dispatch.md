# bridge dispatch

A scheduled decision engine that selects enriched issues for the agent-workflow pipeline.

**Design docs:** [docs/specs/2026-07-27-bridge-dispatcher-design.md](docs/specs/2026-07-27-bridge-dispatcher-design.md), [docs/specs/2026-09-07-dispatch-usage-budget-design.md](docs/specs/2026-09-07-dispatch-usage-budget-design.md), [docs/specs/2026-09-21-dispatch-autonomy-lanes-design.md](docs/specs/2026-09-21-dispatch-autonomy-lanes-design.md)

## What it does

`bridge dispatch` is the boundary between bridge and agent-workflow:
- **bridge** owns the eligibility rules, dispatch caps, and ordering ladder.
- **agent-workflow** owns model selection, the run pipeline, and per-model retry ticks.

Each tick, dispatch reads open issues from every GitHub repo, applies eligibility filters, sorts by repo priority/deadline/type/size/age, resolves each repo's autonomy lane (see "Autonomy lanes" below), applies the usage-budget rung plus the lane's own caps, and labels the selected issues with `ai-implement` (plus `ai-review-ai-merge` for an autonomous lane) to let the pipeline pick them up. The dispatcher runs on a half-hourly systemd timer, checks the current time against each candidate's lane window, and no-ops outside every lane's window — or runs manually via `bridge dispatch now`, which is not window-gated. Runs are **dry-run only** during the first week — the timer is not enabled until the decisions look right.

## Schedule windows

`schedule.windows` in `dispatch.json` is the single source of truth for when the default lane acts — the systemd timer is a bare half-hourly heartbeat with no schedule of its own (see "Systemd timer and service" below). Each window is `{"from": "HH:MM", "to": "HH:MM", "budget_rung": bool}`:

- `from` is inclusive, `to` is exclusive.
- `from > to` wraps past midnight (e.g. `18:00`–`07:00` covers the overnight span).
- `budget_rung` turns the usage-budget rung on for ticks that fall in that window.

`--auto` (the systemd entry point) checks the configured lanes against the clock *before* fetching anything, and returns immediately when no lane — including the implicit default lane — is in window. An explicit `bridge dispatch now` is the operator asking for a tick and is never window-gated, mirroring how `now` already ignores the pause flag: its candidates are never partitioned by lane window at all.

## Usage-budget rung

The usage-budget rung limits how much pipeline spend `bridge dispatch` puts into one 5-hour subscription window.

It measures one local source: the ledger of runs `bridge dispatch` itself dispatched, each priced at a calibrated `mean_run_cost_usd`. It lives at `~/.cache/bridge/usage.json` and keeps **15 days** of runs: the rung sums only its trailing `window_hours`, but the cockpit's weekly usage view reads the previous weekly window, which reaches up to 14 days back.

Claude Code sessions on the dispatch host (interactive work, `/enrich`, autopilot) do **not** count (#432). Counting them kept the rung exhausted all day on a busy host. The rung therefore no longer reserves headroom for the operator, even where both share one subscription.

The rung runs **ahead of** the nightly/global/per-repo caps in `ApplyCaps` — once the window is spent nothing else about a candidate matters. The projected cost of a candidate run accumulates within a single tick, so a tick with headroom for two runs cannot slip a third through.

### When the rung applies — windows *and* their shoulder

The rung is armed in two situations, both derived from `schedule.windows`:

- **Inside a `budget_rung: true` window.** The measured span is the plain trailing quota window, `[now - window_hours, now]`.
- **Inside the `window_hours` immediately before such a window starts** — its *shoulder*. The measured span ends at the coming handover instead: `[window_start - window_hours, now]`.

The shoulder exists because the subscription quota window is **rolling**, not reset at a fixed hour. Spend at 05:00 is still inside the window at 07:00, so an unattended run late in the night carries its spend into the daytime window. Measuring against the handover means only the spend that *survives* to 07:00 counts, so the early night stays unbounded while the last `window_hours` are budgeted as part of the daytime window.

With the default 5h window and a 07:00 day start: a 01:00 run is unguarded (it ages out by 06:00), a 05:00 run is guarded (it is still counted at 07:00).

Outside both — genuinely deep in the night, or in a schedule gap — the rung is off and usage is not measured. A configuration with no `budget_rung: true` window anywhere therefore disables the rung entirely; that is a deliberate opt-out, not a failure.

### Window configuration footguns

The defaults tile the whole day, so none of these arise unless you hand-write `schedule.windows`. All four are consequences of the rules above rather than bugs, but they are easy to trip:

- **A gap outside any shoulder has *neither* bound** — but only for a manual tick. The rung is off (nothing to guard within reach) and the nightly cap is off (no covering window), so a `bridge dispatch now` there is limited only by the global and per-repo WIP caps. An `--auto` tick never gets that far: it returns with "outside dispatch window" before any repo is fetched, let alone any cap consulted. So the exposure is a hand-run command in a gap, not the timer.
- **`from == to` covers the whole day**, not zero minutes. `{"from":"07:00","to":"07:00"}` is an always-on window — the opposite of what the `[from, to)` rule suggests at a glance.
- **Splitting the night into two `budget_rung: false` windows doubles the nightly cap.** The counter resets at each window occurrence's own start, so `18:00`–`22:00` plus `22:00`–`07:00` gives `max_dispatches_per_night` twice per night, once per window.
- **Window order matters when windows overlap.** `InWindow` takes the *first* match, so listing a non-rung window ahead of an overlapping rung window makes the rung window unreachable — and `RungGuard` then rolls forward to the next day's start, leaving the rung off for hours.

**Fail closed.** If usage cannot be measured (a corrupt or unreadable ledger, or nonsensical budget config), every candidate on an active-rung window is refused with `budget-unknown` — unreadable usage is never treated as zero used.

Skip reasons surfaced by `--dry-run` and `--json`:
- `budget-exhausted <used>/<limit> USD` — the candidate's projected cost would cross the line
- `budget-unknown` — usage could not be measured while the rung is active

## Weekly quota gate

The usage-budget rung above bounds one 5-hour window. The weekly quota gate bounds the subscription's **weekly** allowance, which the rung is blind to (#320) — and hitting the weekly limit costs days where the session window costs hours.

It reads one figure: `seven_day.utilization`, the share of the weekly allowance already used, from Anthropic's OAuth usage endpoint (`GET /api/oauth/usage`), with the token Claude Code stores in `~/.claude/.credentials.json`. That is the same figure `/usage` prints as `weekly_all`. bridge **reads** the credentials file and never refreshes or rewrites it — that file is Claude Code's.

Two consequences of reading the account's own figure rather than a local sum:

- **It is account-wide.** Interactive work, `/enrich`, autopilot and dispatches from other machines all count, unlike the session rung's ledger (#432).
- **It needs no calibration.** There is no constant to pin: `weekly_cap` is a share of a figure the account reports itself.

The endpoint's second weekly window, `weekly_scoped` (plausibly a per-model allowance), is **not** bounded. It can get its own gate later if it turns out to bind first.

### Where it applies

Unlike the session rung, the gate is **not** keyed on `budget_rung`. It applies:

- in **every** acting window, night included — a night of dispatches drains the week exactly as a daytime tick does;
- to **every** lane, autonomous ones included;
- to **retries** as well as first dispatches;
- **before every other bound** in `ApplyCaps`, the session rung included.

All dispatches in one tick share one reading. There is no per-run projection — a run's USD estimate does not convert to a share of the weekly allowance — so the other caps bound how many runs a single tick can add above the reading.

### Fail closed

With the gate on and the figure unreadable, every candidate is refused. Unreadable covers a missing or expired token, an HTTP error, a response bridge cannot parse, and a `weekly_cap` outside `0`–`1` (e.g. `80` written for 80%, which would otherwise compare a percentage against a share and leave the gate open).

Skip reasons surfaced by `--dry-run` and `--json`:

- `weekly-exhausted <used>%/<cap>%` — the week's allowance is spent to the cap
- `weekly-unknown` — the gate is on and the figure could not be read, or the cap is unusable

Two failure modes follow from depending on a credential and an undocumented endpoint:

- **An expired token blocks the whole night.** bridge never refreshes it, so the fix is running Claude Code on the dispatch host. On macOS, Claude Code may keep the token in the keychain instead of the file, in which case the gate cannot read it at all and fails closed permanently.
- **If Anthropic changes the endpoint, an armed gate blocks all dispatch** until bridge is fixed.

Setting `budget.weekly_cap` to `0` is the way out of both. With it at `0` — the default — bridge reads no credential and makes no network call at all.

### Arming it

The unit of `utilization` is not documented, and a reading in the wrong unit would leave the gate silently open. So arm it in this order:

1. `bridge dispatch pause`
2. Set `budget.weekly_cap` in `dispatch.json` (e.g. `0.80`)
3. `bridge dispatch status` and compare its `weekly quota:` percentage with the `weekly` figure in Claude Code's `/usage`
4. Continue **only if they agree**
5. `bridge dispatch resume`

`bridge dispatch status` reports the gate on every run (used, blocked, unreadable with its cause, or off), and `--json` carries `weekly_gate_active`, `weekly_known`, `weekly_used_percent`, `weekly_cap_percent`, `weekly_resets_at` and `weekly_error`.

The cockpit preview reads the same figure, through a 60-second memo, so the board agrees with the tick. It uses the **current** reading even when the window it previews opens after the weekly reset, so it can show a block that will be gone by then — usage cannot be read forward.

## Eligibility

An issue is eligible for dispatch if it passes these checks in order (this is the order `dispatch.Eligible` applies them):

1. **Non-empty body** — The issue body must not be blank or whitespace-only. Checked before the label rules: an empty issue is unfit for dispatch for a reason that has nothing to do with its labels, and this is the backstop for any intake path that fails to stamp `needs-enrichment`. Reason string: `empty body`.
2. **Not needs-enrichment** — The issue must NOT be labeled `needs-enrichment` (i.e. it must already have a clear task description or acceptance criteria). Issues carrying this label are skipped until enriched.
3. **Not to-be-defined** — The issue must NOT be labeled `❓ to-be-defined`. Reason string: `to-be-defined`.
4. **Not parked** — The issue must not be labeled `parked` (the legacy spelling `🧊 parked` is still read). The agent-workflow pipeline parks an issue when it reaches its attempt cap; a parked issue is skipped until the label is removed by hand. Reason string: `parked`.
5. **Not already dispatched** — The issue must not already carry the `ai-implement` label. This guards against re-labeling/re-commenting an issue on every tick when a prior dispatch failed without producing a PR (see "When a run fails" below) — the open-PR check alone can't catch that case, since no PR exists.
6. **Implementation plan** — The body must contain an `## Implementation Plan` heading, matched by `(?im)^#{2,6}\s*implementation plan\s*$`: h2 to h6, case-insensitive, nothing after the title on that line. Reason string: `no implementation plan`.
7. **No open PR** — The issue must not have an open pull request that closes it (detected by matching closing keywords in the PR body: "close", "closes", "closed", "fix", "fixes", "fixed", "resolve", "resolves", "resolved"). This holds for a hand-written PR too: an issue someone is fixing by hand is not dispatched on top. A hand-written PR does not hold a WIP slot, though (see "Caps").
8. **Milestone membership** — If the repo has an open milestone with a due date, the issue must belong to that milestone. Undated milestones are treated as inactive (setting a due date is how the operator marks a milestone active for dispatch).

The first failure reason is returned; dry-run uses this to explain every skip.

### Attempt cap

An issue that passes every eligibility check can still be certain to be parked: the pipeline's own `check-attempt-cap.sh` parks an issue once its prior attempts reach `MAX_ATTEMPTS`. Dispatching it spends a tick slot and a label/comment round trip on a run that stops the same minute, so bridge counts the attempts itself and skips first.

Bridge counts them exactly as the pipeline does: comments headed `## ai-implement run`, minus non-starts (a report stating **both** 0 turns and $0.00 — the run never reached the agent). A `## ai-implement paused` report never counts, and a report missing either field counts as an attempt, so the cap fails closed the same way the pipeline's does. Only comments authored by a trusted pipeline identity count — the logins in `BRIDGE_PIPELINE_BOTS` (comma-separated; unset means `github-actions[bot]` alone), the same list the cockpit's merge cards trust. A fleet whose pipeline posts under its own App or a PAT sets that variable, or the cap never fires. Logins are matched case-insensitively, the way GitHub treats them. A forged report can make bridge undercount, costing one wasted tick, but never overcount, which would silently stall an issue (ADR-021's trust rule).

A candidate at the cap — fresh or from the retry pass — is skipped with reason `attempt cap N/M` (e.g. `attempt cap 2/2`) and consumes no `per_repo`, night or lane slot. If a fresh candidate's thread cannot be read, it is skipped for that tick with reason `comments unreadable`, rather than guessed to be under the cap. For wired repos the cockpit's preview reads the same threads, so its Ready column cannot show "dispatch" for an issue the tick skips. An unwired GitHub repo is previewed without its PRs, milestones and threads, so its badge can differ from the tick. The preview's `comments unreadable` is the only place the cockpit reports such a read failure for an issue with no inbox card; with the cap disabled (`0`) the thread feeds no decision, so the failure is not reported at all.

The cap value is `limits.max_attempts` (default `2`, matching agent-workflow's default), overridden by the `BRIDGE_DISPATCH_MAX_ATTEMPTS` environment variable — set that to the pipeline's `MAX_ATTEMPTS` when a repo raises it. `0` disables the check entirely; a value that is set but not a non-negative integer is a config load error naming the variable.

**What the operator gives up.** A capped *retry* candidate is refused before the label swap, so the pipeline never runs and never parks it: the issue keeps `ai-implement` + `ai:failed` and is re-evaluated (and re-skipped) every tick. No label records that, and a capped issue is not a gate candidate either, so it gets no Ready-column badge. What it does get is a card: the cockpit's inbox shows it under **Parked** with reason `attempt cap N/M`, derived from the thread the inbox already reads against the same `limits.max_attempts` (see [`cockpit.md`](cockpit.md)) — bridge still writes no `parked` label. Unparking by hand means clearing `ai-implement`/`ai:failed` or raising `MAX_ATTEMPTS` on both sides.

### Plans that edit workflow files

The pipeline's App token cannot push files under `.github/workflows/` unless the repo's `agent.yml` sets `app-token-workflows-write: true` on its implement job (freaxnx01/agent-workflow#469). Without it a run finishes its work and loses it at the push. So a candidate, fresh or from the retry pass, whose `## Implementation Plan` creates, edits, renames or deletes such a file is skipped with reason `plan edits workflow files`. It consumes no `per_repo`, night or lane slot.

Bridge reads the plan by the same rules as `/gh:implement` (agent-workflow's `scripts/lib/plan-workflows.sh`): only the file-list lines and `**Files:**` blocks count, not prose, code blocks or `Test:` entries. The two are separate implementations, so a rule change there has to be ported to `internal/dispatch/workflow_plan.go`.

`agent.yml` is read once per tick, and only for a repo with such a candidate. The answer is not cached, so an opt-in takes effect on the next tick. If the read fails, the candidate is skipped for that tick with reason `agent.yml unreadable`.

Two ways forward: set the input (the App also needs the Workflows permission), or take the workflow files out of the plan and commit them by hand after the merge.

## Priority

Issues are sorted by a five-rung ladder before applying caps:

1. **Repo priority** — If `repo_priority` is configured, a repo's rank is the index of the first pattern it matches (Go `path.Match` glob syntax — literal names match exactly; entries containing `*`, `?`, `[...]` match as patterns), scanned in list order. Repos matching no pattern sort after every configured entry. If `repo_priority` is unset or empty, this rung is skipped and ordering falls straight through to milestone due date, identical to the pre-existing behavior.
2. **Milestone due date** — Issues in milestones with earlier due dates sort first. Issues with no active milestone sort last.
3. **Type** — Bug/fix issues (labels `bug` or `fix`, case-insensitive) sort first (rank 0), then feature issues (label `feat`, rank 1), then everything else (rank 2).
4. **Size** — Issues labeled `size:s` sort first (rank 0), then `size:m` (rank 1), then `size:l` (rank 2), then `size:xl` (rank 3). Matching is case-insensitive. Unlabeled issues and unknown sizes default to rank 1 (medium).
5. **Age** — Older issues (earlier creation date) sort first within the same size bucket.

The sort is stable: equal-rank issues retain their input order.

## Caps

Five independent bounds limit dispatch, checked in this order:

1. **Weekly quota gate** — See "Weekly quota gate" above. Off unless `budget.weekly_cap` is set; when on it applies in every window, to every lane and to retries, and refuses with `weekly-exhausted`/`weekly-unknown`.
2. **Usage-budget rung** — See "Usage-budget rung" above. Active inside a `budget_rung: true` window and in the `window_hours` shoulder before it; refuses with `budget-exhausted`/`budget-unknown`.
3. **Nightly cap** — Bounds unattended spend. Prevents a spike of dispatches with no human oversight. Default: 5 dispatches. It applies **only while the covering window has `budget_rung: false`** — during a rung window the budget itself is the bound, and applying both would refuse daytime work using the night's spent counter. The counter resets at the start of the covering window's own occurrence (for `18:00`–`07:00`, the 18:00 boundary), so a 02:00 retry still belongs to the evening that preceded it.
4. **Global open-PR cap** — Limits the operator's review capacity across all repos. Default: 3 open agent PRs total. Once reached, no further dispatch until some close.
5. **Per-repo WIP cap** — Prevents conflicting concurrent PRs in one repo by limiting open agent PRs per repo. Default: 1 per repo. Configured per-repo via overrides in `dispatch.json`. Example: `"overrides": {"quotes": 2}` allows 2 concurrent PRs in the `quotes` repo.

An **open agent PR**, for both the global and the per-repo cap, is an open PR that closes one of the repo's open issues **and** was opened by a trusted pipeline identity — the logins in `BRIDGE_PIPELINE_BOTS`, the same list the attempt cap and the merge card use (unset means `github-actions[bot]` alone). A PR the operator wrote by hand never holds a slot, whatever its body says. A repo whose pipeline opens PRs under its own GitHub App must list that App's bot login (REST form, e.g. `freaxnx01-pipeline[bot]`), or its PRs do not count and the repo can get a second concurrent PR. An agent PR whose **required** checks (branch protection or ruleset) have concluded red does not hold a slot either: it stays open for review, but no longer blocks the rest of the night. A required check still running keeps the slot, as does a PR whose checks could not be read. This costs one GraphQL call per open agent PR per tick; the cockpit preview reads the same for the PRs it collects, but it collects them only for in-scope wired repos with a candidate, so its global count can fall short of the tick's (see "Dispatch verdicts and the gate strip" in `docs/cockpit.md`).

A **dispatched run that has not opened its PR yet** holds a slot too: an open issue carrying `ai-implement`, with neither `ai:done` nor `ai:failed` and no open PR closing it, counts exactly like an open agent PR (per repo always, globally unless its lane is autonomous). Without this, a tick fired while an earlier dispatch is still implementing sees a free slot and dispatches on top of it (#431). A run that dies without posting a report keeps its slot until the issue is relabelled; a re-dispatched retry keeps `ai:failed` and so does not hold one.

All five must pass before an issue is dispatched. Dry-run shows which bound (if any) caused a skip (the first one that was exceeded in the order above). An autonomous lane's candidates skip the nightly and global caps entirely (see "Autonomy lanes" below) but still respect a lane cap and the per-repo WIP cap.

## Autonomy lanes

By default every repo dispatches through one implicit lane — the pre-lane behaviour described above, using the top-level `schedule`/`limits`. `lanes` in `dispatch.json` lets specific repos dispatch on their own schedule and caps instead, because a repo whose PRs merge themselves doesn't consume the operator's review capacity the way a human-reviewed PR does.

```json
"lanes": [
  { "name": "auto", "repos": ["game-*"], "autonomous": true, "dry_run": true,
    "windows": [{"from": "00:00", "to": "00:00"}],
    "labels": ["ai-implement", "ai-review-ai-merge"],
    "limits": { "per_repo": 1, "max_dispatches": 12 } },
  { "name": "hitl", "repos": ["*"] }
]
```

A `repos` entry comes in two forms, both `path.Match` glob syntax:

- a **bare pattern** (`game-*`, `bridge`, `*`) is matched against the repo name alone, so it claims that name in any account;
- an **owner-qualified pattern** (`alice/bridge`, `alice/*`) is matched against `owner/name`, so it claims that owner's repos only.

The **first matching lane wins**. A repo matching no lane falls back to the implicit default lane — the pre-lane behaviour. A config with no `lanes` key at all behaves exactly as it did before lanes existed.

| Field | Type | Default | Meaning |
|---|---|---|---|
| `name` | string | — | Lane identifier, shown in `--dry-run`, `--json`, and `status` |
| `repos` | array of strings | — | `path.Match` glob patterns. A pattern containing `/` is matched against `owner/name`, any other against the bare repo name; first lane to match wins |
| `autonomous` | bool | false | This lane's PRs are reviewed and merged by the pipeline itself. Exempts the lane from the nightly and global caps (nobody reviews these PRs), gates the repo on `ai-review-ai-merge: true` in its `agent.yml`, and changes the default labels (see below) |
| `dry_run` | bool | false | Run the lane for real through every decision, apply nothing — no labels, no comments, no shared-counter spend. Only the lane's own counter advances |
| `windows` | array of `{from, to}` | inherits `schedule.windows` | When this lane acts. `from` inclusive, `to` exclusive; `from > to` wraps past midnight; `from == to` covers the whole day. Replaces the schedule's windows for this lane entirely — it does not add to them |
| `labels` | array of strings | `["ai-implement"]`, or `["ai-implement", "ai-review-ai-merge"]` if `autonomous` | Labels applied in a single API call when this lane dispatches. An explicit list always wins over the autonomous default |
| `limits.per_repo` | int | inherits top-level `limits.per_repo` | Per-repo WIP cap for this lane |
| `limits.overrides` | object | inherits top-level `limits.overrides` | Per-repo overrides, same shape as the top-level `limits.overrides` |
| `limits.max_dispatches` | int | unbounded | Caps dispatches within one occurrence of this lane's window (a calendar day for a 24h window). Independent of, and in addition to, the nightly/global caps |

### Autonomous lanes and the agent.yml gate

A repo matched by an `autonomous` lane must also carry `ai-review-ai-merge: true` in `.github/workflows/agent.yml` — the same input the agent-workflow pipeline itself checks before merging without a human. Bridge reads that file directly (a line-match, not a YAML parse, so no YAML dependency is added), caches the result for 6 hours at `~/.cache/bridge/lane-gate.json`, and only fetches it for repos an autonomous lane actually claims.

**Fail closed.** A repo without the file, without the matching line, or whose fetch fails, is downgraded to the next matching lane (or the implicit default) rather than dispatched autonomously. `--dry-run`, `--json`, and `status` all show the downgrade reason, e.g. `auto→hitl: agent.yml lacks ai-review-ai-merge: true`.

The gate reading is cached per `owner/name`, so two accounts' same-named repos never share a verdict.

### Second GitHub account

Dispatch resolves the GitHub token **per repo owner**: first from that owner's own `.envrc` scope under the repos root (the same lookup the MCP surface uses), then falling back to `GH_TOKEN` from `dispatch.env`. An owner with no `.envrc` token of its own falls through to the env token and dispatches as before.

**An owner that has its own `.envrc` token is compared against `dispatch.env`'s `GH_TOKEN`.** The comparison is on the token string, not the account: if the two PATs differ — a second account, or the same account with a separately issued or rotated PAT — that owner is treated as new, and its repos listed only by a bare pattern (`*`, `game-*`) or caught by the implicit default lane **stop dispatching**. To keep them, put the same PAT in both places, or list the repos as `owner/name`. Each skipped repo logs `owner not opted in` once per tick.

An owner whose resolved token **differs** from `dispatch.env`'s is treated as an account dispatch could not see before, so it is **opt-in**: only repos a lane lists as `owner/name` dispatch. A bare pattern never opts such an owner in — not `bob/*`'s bare counterpart `*`, and not the implicit default lane — so adding a second account's clones under the repos root never claims the whole account at once. The cockpit preview applies the same filter and judges "differs" the same way: it reads `GH_TOKEN` from `dispatch.env` (next to `dispatch.json`) rather than from bridge serve's own environment, so the board matches what the timer tick decides.

```json
"lanes": [
  { "name": "reviewed", "repos": ["bob/notes", "bob/game-*"] },
  { "name": "hitl", "repos": ["*"] }
]
```

With `GH_TOKEN` in `dispatch.env` belonging to `alice`, this dispatches all of alice's repos (through `hitl`, as before) and exactly `bob/notes` plus bob's `game-*` repos. Bob's other repos are discovered, logged once per tick as not opted in, and left alone — they cost no API call.

An owner for which **no** token resolves at all — no `.envrc` scope and no `GH_TOKEN` — is skipped with a warning naming forge, owner and repo (never the token), and every other owner still dispatches. Check `journalctl --user -u bridge-dispatch` for `no GitHub token for owner`.

### `dry_run`: observe without consuming

A `dry_run` lane runs through eligibility, ordering, and every cap exactly as a live lane would, and its decisions appear in `--dry-run`/`--json` output — but it applies nothing: no label, no comment, no ledger spend. It still advances — and persists — the counters that are private to one lane, so they bound the preview exactly as they will bound the live run: its own `limits.max_dispatches` counter, and the per-repo count that makes `per_repo: 1` mean "no racing merges" in the preview too. What it never touches is the state other lanes share: not the global count, not the nightly count, not the budget. This is what lets the auto lane run a full observation week without throttling the very dispatches it exists to observe.

The auto lane ships with `dry_run: true` by default. Flipping it to `false` is a one-word edit to `dispatch.json` — no code change, no redeploy — and should only happen after a week of reviewed `--dry-run` output confirms the lane assignments and caps look right.

### Worked example

With the config above, a `--dry-run` tick might render:

```
  game-tschau-sepp #14   fix: card flip race          auto   → WOULD dispatch (dry-run)
  game-huusli-jagd #7    feat: leaderboard sync        hitl   → SKIP (auto→hitl: agent.yml lacks ai-review-ai-merge: true; repo at WIP 1/1)
  bridge           #304  feat(dispatch): autonomy lanes default → dispatch

2 dispatched, 1 skipped
```

`game-tschau-sepp` matches the `auto` lane and passes the gate, so it would dispatch under `ai-implement` + `ai-review-ai-merge` — but `dry_run` means nothing is actually applied. `game-huusli-jagd` matches `auto` too but its `agent.yml` doesn't opt in, so it's downgraded to `hitl` and then skipped there on an unrelated cap; the downgrade reason is shown alongside the skip reason. `bridge` matches no configured lane, so it falls back to the implicit default lane.

## Labels

Bridge dispatch checks and creates these labels:

| Label | Meaning | Set by |
|---|---|---|
| `needs-enrichment` | Issue lacks clear task description; skip until enriched | Bridge intake (`/api/capture/issue`, MCP `create_issue`) or manual |
| `parked` | Issue reached the pipeline's attempt cap; skip until manually unparked. Legacy spelling `🧊 parked` is still read, never written | Agent-workflow (`check-attempt-cap.sh`) |
| `ai-implement` | Selected for dispatch; ready for the pipeline | Bridge dispatch (on selection) |
| `billing:team`, `billing:personal` | Which Claude subscription the run bills to | Bridge dispatch (from `host.conf`, before the trigger) or `/gh:implement` |
| `ai:done`, `ai:failed`, `ai:partial` | How the last run ended | Agent-workflow pipeline |
| `ai:paused` | The pipeline paused the issue (e.g. out of credits); `pipeline-resume.sh` picks it up again | Agent-workflow pipeline |
| `ai:review-blocked` | The review step could not run | Agent-workflow pipeline |
| `ai:review-failed` | The review rejected the run's PR | Agent-workflow pipeline |
| `ai:runner-blocked` | No runner could take the job | Agent-workflow pipeline |
| `ai:checks-blocked` | The PR's checks could not complete | Agent-workflow pipeline |
| `size:s`, `size:m`, `size:l`, `size:xl` | Issue complexity estimate (small, medium, large, extra large) | Manual (operator) |

### Billing label

The pipeline picks its Claude OAuth secret from the issue's `billing:*` label.
Without one it falls back to the repo's default `CLAUDE_CODE_OAUTH_TOKEN`, so a
run bills whatever that secret happens to hold rather than the subscription of
the host that dispatched it. Before the trigger lands, bridge therefore applies
the host's label and removes the opposite one — for a new dispatch and for a
retry alike.

The setting is the `billing` key of agent-workflow's host config, the same file
`/gh:implement` reads: `$AGENT_WORKFLOW_HOST_CONF` when set, otherwise
`~/.config/agent-workflow/host.conf`. `XDG_CONFIG_HOME` is deliberately not
consulted — honouring it here would let bridge and `/gh:implement` read
different files.

| `host.conf` | Result |
|---|---|
| file missing, or no `billing` key | no label; same calls as before |
| `billing=team` / `billing=personal` | that label, opposite removed |
| `billing=` | error |
| any other value, including `Team` | error |
| not a regular file, or unreadable | error |

Syntax is `key=value`; whitespace around the line, key and value is trimmed,
blank lines, `#` lines and other keys are ignored, and the last `billing` line
wins. A trailing comment is part of the value, so `billing=team # x` is an
error.

An error, or a failing label call, stops the tick before any trigger is sent:
the issue is not dispatched, no run is booked, and the error names the issue,
the file and the value. Because the setting is host-wide, later issues in the
same tick are not attempted either. The lane's own `labels` list is applied
unchanged, so a lane that lists a `billing:*` label itself can still end up with
both on an issue.

## When a run fails

The agent-workflow pipeline is the single source of truth for how a run ended.
It classifies the failure (`scripts/classify-failure.sh`), decides whether to
retry, counts attempts against its own cap (`check-attempt-cap.sh`) and labels
the issue `parked` when the cap is reached. Bridge reads that verdict and only
decides whether a re-dispatch or a person is needed; it owns no verdict and no
budget of its own. (Until #367 this document described `failed:*` and `attempt:N`
labels and a 2-attempt budget of bridge's own. Nothing ever wrote those labels,
and a budget of bridge's own could only disagree with the pipeline's cap, so
both are gone.)

Since #400 bridge does count attempts — but as a **pre-flight mirror** of
`check-attempt-cap.sh`, not as a second budget. It ports the cap's counting rule
verbatim (see "Attempt cap" above) and uses it for one thing only: declining to
spend a tick slot on a run the pipeline would park the same minute. It never
labels, never parks, and never overrides the pipeline's verdict — parking stays
the pipeline's job, and `parked` stays the label bridge reads (row 1) and never
writes. The two counts cannot disagree about anything that matters, because the
mirror decides only whether to dispatch, and the only direction it can be wrong
in is undercounting (ADR-021's trust rule), which costs the wasted tick the cap
was there to avoid.

### The run marker

Every run report comment the pipeline posts ends with a machine-readable marker
(agent-workflow ADR-021):

```text
<!-- ai-run: {"v":1,"attempt":2,"counts":true,"retry_attempt":0,"class":"task_failure","decision":"stop","status":"ai:failed","turns":60,"cost_usd":2.34,"pr":42,"run_url":"…"} -->
```

- `dispatch.ParseRunMarker` accepts it only as the comment's **last non-empty
  line** and only at `"v":1`. Unknown fields are ignored — the pipeline adding a
  field is not a version bump.
- `dispatch.LatestRun` returns the newest marker posted by
  **`github-actions[bot]`**, the identity the pipeline's "Post run report" step
  uses. That is ADR-021's consumer trust rule: anyone can paste a marker into a
  comment, so a marker from any other author is display-only text.
- There is no fallback parser for older reports. A report that predates the
  marker carries neither a class nor a retry decision, so "no marker" is handled
  as its own state instead (rows 9–10 below).

### The mapping

`dispatch.NextAction(IssueState) Action` maps one issue's state onto four
outcomes — **None** (nothing to do), **Wait** (the pipeline is still on it),
**Retry** (a re-dispatch can fix it) and **Human** (a person has to look). It is
pure: it reads nothing and writes no label or comment. The first matching row
wins.

| # | Pipeline state | Kind | Reason |
|---|---|---|---|
| 1 | label `parked` or `🧊 parked` | Human | `parked` |
| 2 | label `ai:paused` | Wait | `paused` |
| 3 | a run is in flight | Wait | `running` |
| 4 | label `ai:review-blocked` | Human | `review blocked` |
| 5 | label `ai:review-failed` | Human | `review failed` |
| 6 | label `ai:runner-blocked` | Human | `runner blocked` |
| 7 | label `ai:checks-blocked` | Human | `checks blocked` |
| 8 | no `ai-implement` and no `ai:done` / `ai:failed` / `ai:partial` | None | |
| 9 | `ai-implement`, no marker, no status label | Wait | `no run report yet` |
| 10 | no marker but a status label: `ai:done` → None; `ai:failed` / `ai:partial` → Human | None / Human | `no run marker` |
| 11 | marker status `ai:done` | None | |
| 12 | marker status `ai:partial` | Human | `partial` |
| 13 | class `out_of_credits` (a pause class) | Wait | `paused` |
| 14 | class `transient`, `rate_limit` or `task_failure`, decision `retry`, marker older than 3 h | Human | `retry never reported` |
| 15 | class `transient`, `rate_limit` or `task_failure`, decision `retry` | Wait | `pipeline retrying` |
| 15a | row 16 would apply, a bridge re-dispatch comment is newer than the marker, and it is older than 3 h | Human | `re-dispatch never reported` |
| 15b | row 16 would apply and a bridge re-dispatch comment is newer than the marker | Wait | `retry pending` |
| 15c | row 16 would apply and an open PR closes the issue | Human | `open PR` |
| 16 | class `transient` or `rate_limit`, decision `stop`, attempt > 0 | Retry | `<class>, retries exhausted` |
| 17 | class `transient` or `rate_limit`, decision `stop`, attempt absent | Human | `<class>, no attempt cap` |
| 18 | class `task_failure`, decision `stop` | Human | `task_failure` |
| 19 | class `api_auth`, `model_not_found` or `bug` | Human | `<class>` |
| 20 | anything else (unknown class, no decision on a failure) | Human | `unknown: <class>`, or `no failure class` when the marker carries none |

Notes:

- **Row 16 is the only Retry.** It requires the attempt number the pipeline's cap
  counted, because that cap is what bounds re-dispatching: once it is reached the
  pipeline parks the issue and row 1 takes over. With the cap off (`max-attempts:
  0`, a stub run, the pause gate) there is no bound, so row 17 asks a person.
  Row 18 is Human for the same reason: the pipeline already retried the turn
  budget once.
- **Rows 15a-15c only guard a would-be row 16.** They never turn any other row
  into something else: a `task_failure` next to an open PR is still row 18.
  Pending (15b) is checked before the open PR (15c) because a pending
  re-dispatch can itself be the run that opened the PR, and while its 3 h are
  running the right answer is to wait for its report.
- **Unknown is never Retry.** An unattended re-dispatch spends money, so anything
  bridge cannot read goes to a person (rows 10 and 20).
- **In flight is an input, not a label.** The pipeline creates `ai:running` but
  never sets it, and `ai-implement`, the previous status label and the previous
  marker all survive until the next report — so labels alone cannot tell a
  re-dispatched run from the last finished one. The caller computes it from the
  repo's queued and in-progress workflow runs.
- **3 h** (`staleRetryAfter`) is how long a retry may go without a newer report
  — the pipeline's own (row 14) and bridge's re-dispatch (row 15a) alike. The
  pipeline's longest retry delay is 5 minutes plus one run, so more than that
  means the retry was lost — a 403 on re-dispatch, or a run that timed out and
  posted no report at all.
- `agent_timeout` is not a pipeline class; a timed-out run posts no report and
  lands in row 9, 10 or 14.
- On Forgejo and Azure DevOps there is no marker at all, so a failure there is
  always row 10.

**Status today:** every `bridge dispatch` tick runs the retry pass below before
the new-dispatch pass, so a row-16 failure is picked back up unattended.
`--retry-only` limits a run to that pass.

### Retry pass

**Candidates.** Per GitHub repo the tick already fetched, an open issue joins the
retry pass when it carries both `ai-implement` and `ai:failed` and none of
`parked` / `🧊 parked` / `ai:retrying` / `ai:paused`. Only row 16 is ever
re-dispatched, and it needs a failed run's marker, so that label pair is a
pre-filter: every other issue costs no extra API call. Forgejo and Azure DevOps
post no marker, so they never produce a candidate.

Each candidate then costs one `GetIssue` (its comment thread, for the marker) on
top of one `ListWorkflowRuns` per repo that has any candidate at all.

A retry candidate whose plan edits workflow files is skipped as described in
"Plans that edit workflow files" above, before the label swap.

**In flight** is the rule the cockpit's inbox uses, shared from
`internal/dispatch/inflight.go`: a workflow run with `event: issues`, status
`queued` or `in_progress`, and a display title equal to the issue's. If the run
list cannot be read, every one of that repo's candidates is skipped with `runs
unreadable` — not knowing whether a run is in flight must never read as "not in
flight", because a retry on top of a running pipeline stacks two runs on one
issue.

**Retry pending.** A re-dispatch posts a comment beginning ``Re-dispatched by
`bridge dispatch` ``. While such a comment is newer than the latest run marker,
the issue is skipped with `retry pending`: bridge has already retried and the
pipeline owes a report. Without that guard, a re-dispatch whose run cannot be
matched by title — or that never starts — would be retried every half hour until
a cap bit. The author is not checked, because the guard can only ever *suppress*
a retry or ask a person.

The guard is part of `NextAction` (rows 15a-15b), not of the retry pass, and
both passes build their state through one `dispatch.StateFor` — so the cockpit's
inbox shows such an issue as the same waiting card the dispatcher skips, instead
of a retry card. After 3 h (`staleRetryAfter`) with no newer report the
re-dispatch counts as lost and the issue goes to a person as `re-dispatch never
reported`; there is no automatic second re-dispatch, because unknown state must
never spend money. An open PR that closes the issue likewise stops a retry
(`open PR`, row 15c) whatever the per-repo cap says — the failed run may have
opened it just before dying.

**The swap.** The pipeline starts only on `issues: labeled`, and re-adding a
label that is still present fires nothing, so a re-dispatch is a guarded label
swap in exactly this order:

1. add `ai:retrying`
2. remove `ai-implement`
3. add the lane's labels — this is what fires the pipeline
4. remove `ai:retrying`

The host's billing label is applied before step 1, so a billing failure leaves
no `ai:retrying` behind.

A failure stops the sequence and the error names the step. `ai:failed` is never
touched; the next run report replaces the status label. (A
`workflow_dispatch` would be simpler, and this repo's `agent.yml` has had that
trigger since #550, but a consumer's `agent.yml` may not.)

**Ordering and caps.** Retries go through the same `Order` ladder, the same
nightly / global / per-repo / lane caps and the same budget rung as new
dispatches, and each one is booked in the spend ledger. Within a tick they come
**first**: a failed issue already carries a run's worth of sunk cost, so
finishing it beats starting something new. A dry-run lane writes nothing and
books nothing, exactly as for a new dispatch.

**Skip reasons** shown for a retry row: `retry interrupted`, `runs unreadable`,
`issue unreadable`, `retry pending`, `re-dispatch never reported`, `open PR`,
plus whatever reason the table above produced (`running`, `task_failure`, `no run marker`, …).

**Recovery from `ai:retrying`.** A swap interrupted between steps leaves the
label behind, and that is deliberate: it makes the issue visible and keeps it out
of *both* passes (`Eligible` and the retry predicate both answer `retry
interrupted`) until a person clears it. Before removing it, check that
`ai-implement` is still on the issue — an interruption after step 2 removed it —
and re-add it if not.

## Config

Configuration lives at `~/.config/bridge/dispatch.json` (or `$XDG_CONFIG_HOME/bridge/dispatch.json`). A missing file uses built-in defaults. All keys are optional; unset keys keep their defaults.

Example with every key:

```json
{
  "schedule": {
    "windows": [
      {"from": "18:00", "to": "07:00", "budget_rung": false},
      {"from": "07:00", "to": "18:00", "budget_rung": true}
    ]
  },
  "budget": {
    "window_hours": 5,
    "window_budget_usd": 12.0,
    "daytime_cap": 0.80,
    "mean_run_cost_usd": 2.0,
    "weekly_cap": 0.80,
    "pricing": {
      "claude-opus-4-7": {
        "input": 15.0, "output": 75.0,
        "cache_read": 1.5, "cache_write": 18.75
      }
    }
  },
  "limits": {
    "global_open_prs": 3,
    "per_repo": 1,
    "max_dispatches_per_night": 5,
    "overrides": {
      "quotes": 2,
      "otherepo": 1
    }
  },
  "usage": {
    "weekly_reset": "Sun 18:00 Europe/Zurich",
    "weekly_budget_usd": 0,
    "context_threshold_tokens": 200000
  },
  "repo_priority": ["agent-workflow", "ai-instructions", "*", "game-*"],
  "lanes": [
    { "name": "auto", "repos": ["game-*"], "autonomous": true, "dry_run": true,
      "windows": [{"from": "00:00", "to": "00:00"}],
      "labels": ["ai-implement", "ai-review-ai-merge"],
      "limits": { "per_repo": 1, "max_dispatches": 12 } },
    { "name": "hitl", "repos": ["*"] }
  ]
}
```

Rates in `budget.pricing` are USD per million tokens; `pricing` overrides the built-in table per model, and omitted models keep their compiled-in defaults.

The `usage` block configures the cockpit's Stats area only (see
[`cockpit.md`](cockpit.md)). No dispatch rung, limit or schedule reads it.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `schedule.windows` | array of objects | see example above | Spans of the local day dispatch acts in; `from` inclusive, `to` exclusive, `from > to` wraps past midnight; `budget_rung` turns the usage-budget rung on for that window |
| `budget.window_hours` | float | 5 | Length of the trailing quota window the rung measures |
| `budget.window_budget_usd` | float | 12.0 | Calibrated USD-equivalent cost of a full 5h subscription window — pin this against `/usage` (see "Calibration" below) |
| `budget.daytime_cap` | float | 0.80 | Fraction of `window_budget_usd` the rung allows before refusing; the remainder is reserved for the operator |
| `budget.mean_run_cost_usd` | float | 2.0 | Calibrated per-run cost, used both for the ledger and for projecting a candidate's cost |
| `budget.weekly_cap` | float | 0 (gate off) | Share of the account's weekly Claude allowance at which **all** dispatch stops (see "Weekly quota gate" above). `0` turns the gate off, and bridge then reads no credential and makes no network call. Outside `0`–`1` the gate refuses everything with `weekly-unknown` |
| `budget.pricing` | object | {} | Per-model rate overrides (`input`/`output`/`cache_read`/`cache_write`, USD/Mtok); unnamed models keep their built-in defaults; affects the cockpit's Stats view only, the rung prices runs at `mean_run_cost_usd` (#432) |
| `usage.weekly_reset` | string | `""` | Cockpit Stats only — when the subscription's weekly window restarts, as `<weekday> <HH:MM> <IANA zone>` (e.g. `"Sun 18:00 Europe/Zurich"`). Empty or unparseable shows a rolling 7 days with a banner, and no projection |
| `usage.weekly_budget_usd` | float | 0 | Cockpit Stats only — your own calibrated API-equivalent figure for a full week. `0` means no budget line and no warning; bridge never invents one, because the real weekly limit is not published |
| `usage.context_threshold_tokens` | int | 200000 | Cockpit Stats only — context size (input + cache read + cache write) above which a turn counts as heavy |
| `limits.global_open_prs` | int | 3 | Max open agent PRs across all repos before dispatch is blocked |
| `limits.per_repo` | int | 1 | Default max open agent PRs per repo (applies to all repos unless overridden) |
| `limits.max_dispatches_per_night` | int | 5 | Max dispatches per night window to bound unattended spend |
| `limits.max_attempts` | int | 2 | Skip an issue whose prior pipeline attempts reached this many (`attempt cap N/M`), counted as agent-workflow's `check-attempt-cap.sh` counts them. `0` disables. Overridden by `BRIDGE_DISPATCH_MAX_ATTEMPTS` |
| `limits.overrides` | object | {} | Per-repo overrides (key = bare repo name, value = per-repo WIP cap) |
| `repo_priority` | array of strings | [] (rung skipped) | Ordered list of repo-name patterns (`path.Match` glob syntax); a repo's dispatch priority is the index of the first pattern it matches, scanned in order. Unmatched repos rank after every entry. Empty/absent disables this rung entirely |
| `lanes` | array of objects | [] (implicit default lane) | Per-repo autonomy lanes — see "Autonomy lanes" above for the full field table |

**Upgrade note.** The retired `schedule.dispatch_at` / `schedule.retry_until` keys are ignored — `encoding/json` skips unknown fields, and `schedule.windows` falls back to the defaults shown above, so a pre-existing config keeps loading. After upgrading, reinstall the timer for the windows to take effect: `systemctl --user daemon-reload && systemctl --user restart bridge-dispatch.timer`.

## Calibration

`window_budget_usd` and `mean_run_cost_usd` are empirical constants. The session rung does not read the OAuth usage endpoint the weekly gate uses, so it has no reported figure for the 5-hour window's remaining headroom and these stay calibrated by hand.

1. Compare the `**Cost:**` figures in recent run-report comments with `mean_run_cost_usd` and adjust.
2. Set `window_budget_usd` to the pipeline spend you accept per window. The rung refuses at `window_budget_usd × daytime_cap`, so that line divided by `mean_run_cost_usd` is the number of dispatches per window. The defaults (12.0, 0.80, 2.0) allow four.
3. Change both together: a `mean_run_cost_usd` above the line refuses every dispatch.

Readings noted before #432 included host transcripts and are not comparable.

## Known approximations

These are inherent to a proxy measurement, not bugs:

- **The rolling 5h window is not aligned to the actual subscription reset.** It is a moving lookback approximating a fixed-boundary quota, so it can be conservative near a real reset.
- **A run's cost is booked at dispatch time**, though the run burns quota over the following minutes. This errs toward blocking, the safe direction.
- **Hand-labelled `ai-implement` runs and pipeline retries are not counted** in the ledger — only runs `bridge dispatch` itself applied the label to. `/gh:implement` is such a hand label.
- **A run is booked at the estimate, not its real cost.** Real costs can be several times `mean_run_cost_usd`.

## Dispatch journal

Every `bridge dispatch` invocation appends exactly **one** record to a per-day JSON-lines journal:

```
~/.cache/bridge/dispatch-journal/YYYY-MM-DD.jsonl
```

(or under `$XDG_CACHE_HOME/bridge/` when that is set). The file is named by the **UTC** day of the record's `at`, so a tick at 00:30 local in winter lands in the previous day's file. `journalctl` keeps the prose; this keeps the decisions, so the cockpit's overnight digest can say *why* a slot was empty instead of "nothing happened".

Every exit path writes a record: a config or state error, paused, outside window, a fetch error, the dry-run return and an apply error alike. `dispatch status`, `pause` and `resume` write none.

One record, line-wrapped here for reading:

```json
{"v":1,"at":"2026-11-11T02:00:04Z","trigger":"timer","mode":"dry-run",
 "outcome":"decided","lanes_in_window":["default","auto"],
 "repos":["freaxnx01/bridge","freaxnx01/quotes"],
 "budget":{"used_usd":4.5,"limit_usd":9.6,"known":true},
 "decisions":[
   {"owner":"freaxnx01","repo":"bridge","issue":41,"title":"feat: …","kind":"dispatch",
    "lane":"auto","lane_reason":"auto→hitl: agent.yml lacks ai-review-ai-merge: true",
    "decision":"would_dispatch"},
   {"owner":"freaxnx01","repo":"quotes","issue":12,"title":"fix: …","kind":"retry",
    "retry_reason":"rate_limit, retries exhausted","lane":"default",
    "decision":"skipped","reason":"global cap 3/3"}]}
```

**`trigger` and `mode` are independent.** `trigger` is `timer` when the tick ran with `--auto` (the systemd heartbeat's entry point) and `manual` otherwise. `mode` is `dry-run` when `--dry-run` was passed and `live` otherwise. So the observation-week timer — `--auto` with a `--dry-run` drop-in — records `timer` + `dry-run`: a filled timer slot that applied nothing, not a manual tick and not a gap.

**`outcome`** is one of:

| value | meaning |
|---|---|
| `decided` | the tick ran and produced decisions |
| `no_candidates` | the tick ran and found nothing to decide |
| `paused` | `--auto` with the pause flag set; nothing was fetched |
| `outside_window` | `--auto` with no lane acting; nothing was fetched |
| `error` | the tick failed — `error` carries the text, and any decisions it had already made are kept |

**`decision`** is one of:

| value | meaning |
|---|---|
| `dispatched` | live, and the run is booked in the spend ledger. A dispatch whose follow-up comment failed still counts: the label is the pipeline's trigger, so the run is real |
| `would_dispatch` | the tick was `--dry-run`, or the candidate's lane is `dry_run`. Nothing was applied |
| `skipped` | a cap, the window, the workflow-file check or the retry pass declined it; `reason` says which |
| `not_applied` | live, meant to dispatch, and never booked — the label did not land. The tick's `error` says why |

**`budget`** is present only when the rung is on for that tick (see "Usage-budget rung" above). `known: false` means usage could not be measured, which is what makes the rung refuse everything — it is never the same as a measured zero.

**`gates`** (added by #387) is every bound in force for the tick, the same figures `bridge dispatch status` prints: `windowOpen` and `nextOpening`, the budget rung (`rungOn`, `usedUsd`, `allowedUsd`, `budgetKnown`), `nightCount`/`nightCap`, `globalOpen`/`globalCap`, `openByRepo`, `paused`, `lastTick`, and each lane's mode and count under `lanes`. It supersedes `budget`, which stays for readers written against the first shape.

**Ranking.** Each decision also carries `rank`, `rank_reason` and `ladder`:

- `rank` is the candidate's 1-based place in the tick's full order, over **all** candidates, gated or not: it describes the order, not who was acted on.
- `rank_reason` is the **deciding rung**: the first ladder rung (see "Priority" above) on which this candidate differs from the **next** candidate in that order, with both values, e.g. `type: bug vs feat` or `milestone due: 2026-11-20 vs none`. The last candidate has none.
- `ladder` is the candidate's own reading on every rung (`repo_pattern`, `milestone`, `milestone_due`, `type`, `size`, `created`), recorded rather than re-derived so a week-old record still explains itself after the labels have moved on.

`bridge dispatch --json` emits the same three fields per decision (additive; existing fields unchanged). The text table is unchanged.

`lanes_in_window` and `repos` are the tick's inputs: which lanes acted at `at` (read from the config, no network, so the early-exit paths can still answer it) and which repos were fetched, as `owner/name`.

**Retention is 30 days.** After each append, day files dated more than 30 days before the new record's UTC day are deleted; any other file in the directory is left alone.

The journal is **append-only** — one whole-line `O_APPEND` write per record — and takes no lock, so `bridge serve` can read it while a tick is running. A reader doing so may catch a partial last line; skip any line that does not decode rather than treating it as corruption. `dispatch.ReadJournal(dir, since)` does exactly that.

A journal write or prune that fails only logs a `slog.Warn` to `journalctl` ("cannot write the tick journal"). It never changes the tick's exit code, its output, or `dispatch.json` — a full disk must not stop the dispatcher.

## Running it

### Flags

- `bridge dispatch` — Default: **applies decisions for real** (adds `ai-implement` labels and comments to GitHub). Use only after validation. To preview without side effects, use `--dry-run`.
- `bridge dispatch --dry-run` — Dry-run mode: decide which issues to dispatch, print decisions, change nothing. Used for testing and the first week of validation. **This flag must be passed explicitly to preview safely.**
- `bridge dispatch --json` — Machine-readable output: one JSON object per decision with repo, issue number, title, dispatch decision, and skip reason. Each decision also carries `kind` (`"dispatch"` or `"retry"`) and, for a retry, `retry_reason` — the failure the retry answers, which `reason` (the skip reason) cannot express on a retry a cap stopped. Works with or without `--dry-run`.
- `bridge dispatch --retry-only` — Run only the retry pass (see "Retry pass" above), skipping new dispatches entirely. Combines with `--dry-run`, `--json` and `--auto`; the pause and window gates are unchanged.

### Subcommands

- `bridge dispatch now` — Run one dispatch tick immediately, apply decisions (not dry-run). Honors the pause flag only if `--auto` is set; explicit `now` always runs.
- `bridge dispatch pause` — Stop the dispatcher. Sets a local pause flag that `--auto` checks before each tick. Manual `dispatch now` always runs even when paused.
- `bridge dispatch resume` — Resume the dispatcher. Clears the local pause flag.
- `bridge dispatch status` — Show configured caps, dispatches this night, trailing-window usage/limit/utilization, last tick time, and each configured lane's mode/dispatched-this-window count. Makes no network call (in-flight PR counts require a repo fetch, out of scope for v1; usage comes from the local run ledger, transcripts do not count since #432).

### Systemd timer and service

`docs/systemd/bridge-dispatch.service` and `docs/systemd/bridge-dispatch.timer` are provided. The timer is a bare half-hourly heartbeat — `bridge dispatch --auto` fires on the hour and half hour, fetches every repo's candidates, resolves each one's lane, and checks it against that lane's window. If no candidate's lane is currently in window, the tick reports "outside dispatch window" and applies nothing. The windows in `dispatch.json` (top-level `schedule.windows`, or a lane's own `windows`), not the timer, are the schedule.

**Every in-window tick — day or night — runs the same full dispatch path, bounded by the same usage-budget/nightly/global/per-repo bounds** (the budget rung only ever applies on windows with `budget_rung: true`, see "Usage-budget rung" above). That path begins with the retry pass (see "Retry pass" above), which runs under the very same bounds and in the same tick — there is no second systemd unit and no extra config key. What keeps repeated ticks from re-labeling an issue that is merely still running is the "not already dispatched" eligibility guard plus, on the retry side, the in-flight and `retry pending` checks. During the observation week the timer runs with a `--dry-run` drop-in; removing that drop-in is an operator decision. Every timer tick is journaled, dry-run ones included (see "Dispatch journal" above), so an empty slot can always be told apart from a slot that never fired.

The service requires a GitHub token in its environment. Systemd user units do **not** inherit your shell/direnv env, so create `~/.config/bridge/dispatch.env` (referenced by the service's `EnvironmentFile=`) containing at least:
```
GH_TOKEN=ghp_your_token_here
```
Without this file, no GitHub client resolves for any owner that has no `.envrc` token of its own, those repos are skipped, and the tick reports "0 dispatched, 0 skipped" with exit 0 — a green timer doing nothing. Check `journalctl --user -u bridge-dispatch` for a `no GitHub client available` warning if dispatch looks inert.

This token is the fallback for every owner. Repos of a **second GitHub account** are read with that account's own `.envrc` token instead, and are opt-in — see "Second GitHub account" above.

To install:
```bash
cp docs/systemd/bridge-dispatch.* ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now bridge-dispatch.timer
```

To check status:
```bash
systemctl --user status bridge-dispatch.timer
systemctl --user status bridge-dispatch.service
journalctl --user -u bridge-dispatch -n 20
```

## First week

**Do not enable the timer during the first week.** Instead:

1. Run `bridge dispatch --dry-run` by hand every few hours and review the decisions.
2. Adjust the config (`~/.config/bridge/dispatch.json`) as needed:
   - Raise/lower caps if decisions look too aggressive or too conservative.
   - Add repo overrides if certain repos need higher WIP limits.
   - Adjust `schedule.windows` if the day/night boundaries don't fit your schedule.
3. Once decisions look right after a few days of dry-runs, enable the timer: `systemctl --user enable --now bridge-dispatch.timer`.

Dry-run changes nothing in the forge, so there is no risk. The first real dispatch run is a deliberate choice after validation.
