# Changelog

All notable changes to bridge are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Security

- Every `bridge serve` HTTP route that can return private-repo data now
  requires `BRIDGE_API_TOKEN` and the bearer: `/api/tools/*` (which served
  **source code** of private repos unauthenticated when no token was set),
  `GET`/`POST /api/repos`, `GET /api/repos/{owner}/{name}`,
  `POST /api/capture/{idea,issue}`, `GET /api/agents`, `GET /api/pipeline`,
  `GET /api/inbox`, `GET /api/inbox/{owner}/{repo}/{n}`, `GET /api/dispatch/*`
  and `GET /api/usage/weekly`. Without the token they answer `503`, like
  `/api/overview` since #501; with it and no bearer, `401`. `POST /api/repos`
  and `/api/capture/*` are covered too, so an unauthenticated caller can
  neither read a private repo's issue nor create one. **Every caller must now
  send `Authorization: Bearer <token>`** — the cockpit does after the token is
  entered once with the 🔑 button, and shows why it has no data until then.
  `/api/events` and the page assets stay open. (#518)

### Added

- Under Herdr (`HERDR_ENV=1` or `BRIDGE_LAUNCHER=herdr`), `bridge <repo>`,
  `bridge open <repo>` and the picker launch into a Herdr tab instead of a tmux
  session. They reuse a tab `bridge nav` already opened for that repo (one slot,
  one tab, no duplicate), leave the calling shell in place rather than replacing
  it with the session, and report a Herdr failure as an error instead of quietly
  falling back to tmux. The launch runs in the calling shell and can take a few
  seconds, so it announces itself on stderr first. With neither variable set,
  nothing changes. (#274)

- CI rejects imports that cross bridge's internal package boundaries
  (`depguard`, #552).
- `bridge nav`: forget a Recent entry (`x` or Delete) or clear the whole Recent
  list (`X`, then `y` to confirm). Both rewrite the `mru` cache file under its
  existing lock, so the entry stays gone across restarts; every duplicate line
  of a forgotten path goes, and the repos themselves are untouched. (#199)
- `bridge nav` / `bridge list --remote`: a forge token the API rejects (401, or
  a 403 that is not a rate limit) is reported as `<forge>/<owner>: token
  rejected by <host> (…) — check the token in <dir>/.envrc` instead of a
  generic "remote unavailable"; every failing forge is reported, not only the
  first. (#194)
- Cockpit **Milestones** area (`#milestones`) and `POST /api/milestones/close`:
  close a milestone and move its open issues to another one, `backlog` by
  default, on GitHub and Forgejo. Issues move first and the milestone is closed
  last, so a run that fails halfway can simply be repeated. Open pull requests
  keep their milestone. (#361)
- `forge.Milestone.Lifecycle()` derives a milestone's state from forge signals
  alone, the same for GitHub and Forgejo: `active`, `awaiting_manual_test` (open,
  every issue closed) or `verified` (closed). Not shown anywhere yet; the WebUI
  rendering is #242. (#180)
- **Weekly quota gate** for `bridge dispatch`: `budget.weekly_cap` in
  `dispatch.json` is the share of the account's weekly Claude allowance at
  which every dispatch stops. The figure is `seven_day.utilization` from
  Anthropic's OAuth usage endpoint, read with the token Claude Code stores in
  `~/.claude/.credentials.json` — bridge reads that file and never refreshes or
  rewrites it. Unlike the session rung, the gate applies in **every** acting
  window (night included), to every lane and to retries, and is checked before
  every other bound. It is **off by default**: with `weekly_cap` unset bridge
  reads no credential and makes no network call. Skip reasons are
  `weekly-exhausted <used>%/<cap>%` and, when the figure cannot be read or the
  cap is outside `0`–`1`, `weekly-unknown` — the gate fails closed. `bridge
  dispatch status` prints the reading next to the session window and `--json`
  carries it. (#320)
- Per-instance **repo scope** for `bridge serve`:
  `~/.config/bridge-serve/repos.json` holds `{"scope": {"exclude": [...],
  "include": [...]}}` with `path.Match` globs over `forge:owner/name` keys. A
  repo is in scope unless an `exclude` matches it and no `include` does; no
  file means every repo is in scope, as before. Out-of-scope repos are dropped
  before the collector's per-repo fan-out, so they cost **no forge call at
  all**, and they vanish from `/api/pipeline`, `/api/inbox`, `/api/repos` and
  from the board's sessions — including sessions in a hidden clone's
  `.worktrees/`. The write endpoints refuse them with the existing `409`. The
  file is re-read on every collect, so an edit takes effect within one runs
  tick. Never silent: the header shows "N repos hidden by scope" with the
  patterns as tooltip, `/api/pipeline` carries `scopeHidden`, and a malformed
  file keeps the last good scope and shows under `errors` with source `scope`.
  The Dispatcher area hides its out-of-scope journal entries behind a
  revealable note (`?scope=all`) rather than dropping them, because
  `dispatch.json` — not this scope — owns the dispatcher's repo set. (#414)

- `bridge doctor` warns when `repo-meta.json` was last refreshed more than 7
  days ago, or carries no refresh stamps at all. It previously PASSed on any
  file that merely existed, which is how the frozen cache behind #281 went
  unnoticed. The age comes from `refreshed_at`, which only a full
  `bridge list -r --refresh` writes, so a single clone cannot silence the
  warning for another week. A cache written before this release carries no
  `refreshed_at` and warns until the next refresh. Still warn-only — a stale
  cache degrades keyword search but breaks nothing. (#281)

- Cockpit **Stats** area (`#stats`): where this host's Claude subscription went
  in the current and previous weekly window. API-equivalent cost is broken down
  by source (interactive / autopilot enrich / pipeline), project, session,
  model, main vs. subagent, token class, context size and day, with a burn-rate
  projection to the reset. The window comes from `usage.weekly_reset` in
  `dispatch.json` (`"Sun 18:00 Europe/Zurich"`, DST-safe); unset or unparseable
  shows a rolling 7 days with a banner rather than guessing a weekday. With
  `usage.weekly_budget_usd` set, the page names the day the pace reaches it and
  warns when that is before the reset. Served by the open, read-only
  `GET /api/usage/weekly`, memoized for 60s behind a per-file transcript cache.
  Turns are deduplicated on `(message.id, requestId)`; the dispatch budget rung
  does not read them (#432). Everything is
  labelled "this host only" and "API-equivalent", never as the subscription's
  quota, whose weighting Anthropic does not publish. (#452)

- `bridge mcp serve` / `bridge serve`: **one log line per request** — method,
  tool, forge/owner/repo, duration and outcome (`ok` Info, `tool_error` Warn,
  `transport_error` Error, or Warn when it is a 4xx refused before any tool ran,
  which is a caller mistake) for every MCP JSON-RPC request in both auth modes
  and for the REST `/api/tools/` surface, which adds the HTTP status. Until now
  the journal held only the startup line, so nothing recorded which calls
  arrived, what they asked for or how they ended; the line is written when the
  request finishes, so a call still in flight has not logged yet. Arguments,
  bodies, tokens and tool-error text are never logged — only
  `forge`/`owner`/`repo` are read out of a call's arguments. The whole request
  log needs `-v`: without it the server logs nothing at all. (#327)
- `bridge dispatch`: **attempt cap** — a candidate whose prior pipeline attempts
  already reached the cap is skipped with `attempt cap N/M` instead of being
  dispatched into a run `check-attempt-cap.sh` parks the same minute. Attempts
  are counted exactly as the pipeline counts them (`## ai-implement run` reports
  by a trusted pipeline identity, minus non-starts), for both fresh and retry
  candidates; a fresh candidate whose thread cannot be read is skipped with
  `comments unreadable`. The cap is `limits.max_attempts` (default `2`, `0`
  disables), overridden by `BRIDGE_DISPATCH_MAX_ATTEMPTS`. For wired repos the
  cockpit's preview reads the same threads, so its Ready badges match the tick;
  an unwired GitHub repo is previewed without its threads, so its badge can
  differ. (#400)
- Cockpit **deep links**: every area has a URL — `#inbox`, `#pipeline`,
  `#dispatcher`, `#arch`, and `#inbox/<owner>/<repo>/<n>` for one issue's
  detail. The header entries are real links, Back/Forward work, and an unknown
  hash shows the Inbox. A deep link to an issue that is not an inbox candidate
  says "Not in the inbox." and makes no extra forge call. The repo filter's
  query string combines with any hash. Hash routing only — no router
  dependency, no server route. (#411)
- Cockpit merge card: read-only per-file **diff** behind `[diff ▸]`, loaded on
  tap from the new `GET /api/inbox/diff` — the only token-guarded read, because
  it is the only one that serves source code. Answers only for an issue the
  inbox currently shows as a merge card, cached per `(repo, pr, headSha)` and
  seeded by the collector's merge-evidence read, so the usual tap costs no forge
  call. A PR pushed since the card was collected is answered `409 head moved`
  rather than served the new head's code under the old SHA. The open
  `GET /api/inbox` carries no patches, and neither does the MCP `get_pr`. (#383)
- Cockpit inbox: **merge card** for agent PRs awaiting a human merge — the PR's
  `## Summary`, the AI review verdict checked against the current head, the
  checks and the changed files — with a guarded `POST /api/inbox/merge` that
  squash-merges pinned to the head SHA the card showed and deletes the head
  branch. Trusted pipeline identities come from `BRIDGE_PIPELINE_BOTS`. (#382)
- Cockpit: **Dispatcher area** (week summary per issue, tick timeline and per-tick
  ranked list), a **gate strip** with the dispatcher's caps and budget, and
  `next`/`skip` **verdict badges** on Ready cards from a live preview that runs the
  same `dispatch.Evaluate` as a real tick. New `GET /api/dispatch/history` and
  `GET /api/dispatch/ticks/{at}`; `GET /api/pipeline` gains `gates`. (#387)
- `bridge dispatch`: each decision records its `rank`, deciding rung
  (`rank_reason`) and `ladder` in the journal and in `--json`; the journal record
  gains `gates`. (#387)

- `bridge dispatch`: every tick appends a record to a per-day JSON-lines **dispatch
  journal** under the bridge cache dir (trigger, mode, lanes in window, repos, budget
  reading, each decision with its outcome), kept 30 days; the cockpit digest reads it. (#379)
- `bridge dispatch`: retry pass — every tick re-dispatches failed issues whose run
  marker says a retry can fix them (guarded `ai:retrying` label swap, shared caps,
  retries first); `--retry-only` runs only that pass; decisions carry a `kind`. (#253)
- Cockpit: **Inbox** start page listing the issues that need a person (from the pipeline's run marker), with run history per issue; `GET /api/inbox`, `GET /api/inbox/{owner}/{repo}/{number}` and the SSE event `inbox-updated`. (#368)
- Cockpit: a repo filter bar under the header — forge and owner chips and a multi-select repo dropdown grouped by forge and owner — filters every tab and is kept in the URL and the browser. (#393)
- Cockpit: **Clear lock** and **Clear & re-enrich** on Stuck-enriching cards; `POST /api/pipeline/clear-lock` and `/api/pipeline/clear-reenrich`. (#385)
- Cockpit: a pipeline run's card shows its runtime in minutes, orange from 30 min and red from 60 min.
- `bridge mcp serve`: milestone support — new **`list_milestones`** and **`set_milestone`** tools (assign, change or clear, draft by default), a **`milestone`** input on `create_issue`, and a **`milestone`** filter on `list_issues`; milestones are referenced by title or number and resolve across open and closed ones, on GitHub and Forgejo. (#349)
- WebUI cockpit: shell with a **Pipeline board** (Running / Ready / Held / Needs enrichment) served by `bridge serve`, with token-guarded Enrich and Dispatch buttons. See `docs/cockpit.md`.
- Pipeline API: `GET /api/pipeline`, `POST /api/pipeline/{refresh,enrich,dispatch}` and the SSE event `pipeline-updated`.
- `bridge launch --prompt`: pass an initial prompt to the claude agent.
- `bridge mcp serve`: read-only **`list_prs`**, **`get_pr`** and **`list_runs`** tools, so an MCP client can verify a dispatched ai-implement run — its PR, the PR's check-runs and commit statuses on the head SHA, and which actor triggered its Actions runs. `list_prs closes=N` uses dispatch's own closing-keyword rule. GitHub-only; a Forgejo target returns a warning. Each call is bounded to 30 s. (#326)
- `CreateIssue` accepts labels and creates any that the target repo does not
  define (#303)
- Issue bodies are populated by `ListOpenIssues` for internal consumers and
  cleared at the MCP `list_issues` and `GET /api/repos/{repo}` boundaries (#303)
- `bridge dispatch` autonomy lanes: per-repo `auto` vs `hitl` lanes with their own
  windows, caps and labels. An autonomous lane is exempt from `global_open_prs`
  both ways, is gated on `ai-review-ai-merge: true` in the repo's `agent.yml`
  (falling back to human review when unmet), and can run `dry_run` to be observed
  before it acts. The systemd heartbeat moves to half-hourly. (#304)
- `bridge dispatch`: usage-budget rung reserving subscription headroom for
  interactive work during the day, measured from Claude Code transcripts and a
  local ledger of dispatched runs (#254)
- `bridge dispatch`: the rung also guards the **handover** — because the quota
  window is rolling, it is armed in the `window_hours` shoulder before a
  `budget_rung` window and measures only spend that survives to that window's
  start, so a late-night run cannot hand over an already-spent window (#254)
- `bridge dispatch status`: trailing-window usage, limit, and utilization
- `bridge nav`: the repo picker **hides repos archived on their forge**, including local clones of them — an archived repo can't be worked on, so it was pure noise in the list. **`ctrl+a`** reveals them (rendered muted with an `archived` marker) and hides them again; the hint only advertises the key when there is something archived to reveal. Archived state comes from the remote repo cache, so a missing, unreadable or stale cache, or a repo with no remote at all, hides nothing. (#292)
- `bridge dispatch`: **`repo_priority`** in `dispatch.json` — an ordered list of repo-name patterns (`path.Match` glob syntax) that becomes the ordering ladder's new first rung, ahead of milestone due date. A repo's rank is the index of the first pattern it matches; unmatched repos sort after every configured entry. This lets software-factory repos dispatch before `game-*` prototypes regardless of what each repo has queued. Absent or empty (the default) skips the rung, so existing configs order exactly as before. (#222)
- `internal/herdr`: `(*Client).Attach` and `(*Client).Launch`, completing `launcher.Backend` for Herdr mode. `Launch` opens a tab, starts the agent, and focuses it — idempotent via an attach-first check re-evaluated at plan-execution time (not build time), with concurrent same-slot launches collapsed via `singleflight`. `agent start` retries only on a busy pane (`agent_pane_busy` → `ErrPaneBusy`, mapped from Herdr's real CLI error code) with capped exponential backoff (~4s worst case); `agent_not_ready` focuses the tab and reports success since the agent is up and waiting on a prompt. The `code` agent runs via `pane run` instead, without stealing focus. (#264)
- `bridge nav` Herdr mode: inside a Herdr session, agents launch as Herdr tabs
  instead of tmux sessions, so they are recognized by `herdr agent list` and
  its idle/working/blocked lifecycle. Selected automatically via `HERDR_ENV`,
  overridable with `BRIDGE_LAUNCHER=tmux|herdr`.

### Changed

- `bridge dispatch`: the usage-budget rung counts **pipeline spend only**, the
  runs in its ledger. Claude Code sessions on the host no longer count, so they
  can no longer refuse every dispatch with `budget-exhausted`. Config keys and
  defaults are unchanged. (#432)
- `bridge dispatch`: the run ledger (`~/.cache/bridge/usage.json`) keeps **15
  days** of runs instead of 7. The budget rung reads only its trailing 5h and is
  unaffected; the cockpit's weekly usage view reads the previous weekly window,
  which reaches up to 14 days back. (#452)
- `bridge dispatch`: the **attempt cap** counts the run reports of every login
  in `BRIDGE_PIPELINE_BOTS` (unset means `github-actions[bot]` alone, unchanged
  behaviour) instead of a hardcoded `github-actions[bot]`, for the tick, the
  retry pass and the cockpit preview alike — a fleet whose pipeline posts under
  its own App or a PAT would otherwise never see the cap fire. The run marker's
  trust is unchanged. (#420)
- Cockpit inbox: a retry whose prior attempts reached `limits.max_attempts` now
  shows under **Parked** with reason `attempt cap N/M` instead of as a `retry`
  card nothing will ever retry — the dispatcher refuses it before the pipeline
  can park it. Derived from the thread the inbox already reads; bridge writes no
  `parked` label, and a cap of `0` or an unreadable dispatch config leaves the
  `retry` card as it was. (#420)
- Cockpit opens on the Inbox instead of the Pipeline board. `forge.WorkflowRun` (MCP `list_runs`) gains `display_title`. (#368)
- `bridge dispatch`: the retry decision follows the agent-workflow pipeline instead of bridge's own bookkeeping. `dispatch.NextAction` now reads the latest run's failure class, retry decision and attempt count from the pipeline's run marker (agent-workflow ADR-021, trusted only from `github-actions[bot]`) and maps them onto none / wait / retry / human with one documented table; a re-dispatch is only proposed for a transient or rate-limit run the pipeline's own attempt cap stopped, and anything unreadable asks a person instead. See `docs/dispatch.md` ("When a run fails"). (#367)

- **Breaking:** `bridge dispatch` requires an `## Implementation Plan` heading in the issue body and treats `❓ to-be-defined` as unenriched, so previously dispatchable issues without a plan are now skipped.
- `bridge dispatch`: the nightly cap now applies only while the covering window
  has `budget_rung: false`, and its counter resets at that window's own start
  instead of a hardcoded 12:00 pivot. Previously a spent night blocked the whole
  following morning with `night cap N/N` while the budget rung had full
  headroom (#254)
- `bridge dispatch`: dispatch hours moved from the systemd timer into
  `schedule.windows` in `dispatch.json`; the timer is now an hourly heartbeat.
  The retired `dispatch_at`/`retry_until` keys are ignored (#254)
- **BREAKING:** `bridge mcp serve` runs the Streamable HTTP transport stateless
  with JSON responses: no in-memory MCP session, so clients survive a server
  restart instead of getting 404 on a stale `Mcp-Session-Id`. `GET` no longer
  opens a standalone SSE stream and answers `405 Allow: POST` instead —
  spec-compliant clients fall back to POST-only, but a consumer pinned to that
  stream (the `mcp-remote` path in #232) breaks. (#313)
- `bridge mcp serve --no-auth` refuses cross-origin requests with `403`. With no
  bearer token to guess, the session handshake was the only thing stopping a page
  in the user's browser from reaching a mutating tool on `127.0.0.1`, and a
  stateless transport executes the tool on the first POST. (#313)

### Removed

- The `failed:*` and `attempt:N` labels, bridge's 2-attempt budget and the `attempts exhausted` eligibility reason (with the cockpit's Held badge for it). Nothing ever wrote those labels, and a second attempt counter could only disagree with the pipeline's cap, which parks the issue itself. (#367)

### Security

- `GET /api/overview` now requires the bearer token (`BRIDGE_API_TOKEN`, `503` when unset) and rejects a foreign `Origin`. Since it resolves per-owner direnv tokens, it can list issue titles and URLs from private repos, and it was the only data route mounted without a guard. Callers other than the cockpit page must now send `Authorization: Bearer <token>` (#324).
- The pipeline write endpoints (`refresh`, `enrich`, `dispatch`) require an Origin from an explicit allowlist (`localhost`/`127.0.0.1` on the serve port plus `BRIDGE_COCKPIT_ORIGINS`) as well as the bearer token, defending against DNS rebinding and CSRF. They fail closed with `503` when `BRIDGE_API_TOKEN` is unset.
- Forgejo: removed the silent `codeberg.org` default, which received a self-hosted token when `BRIDGE_FORGEJO_API` was unset. Token and API base are now resolved as a pair, and commands fail when the base is missing. **Codeberg users must now set `BRIDGE_FORGEJO_API=https://codeberg.org`** (#204).
- `forge.ListRepos` (GitHub, Forgejo, GitLab) now **returns archived repos with `Archived: true`** instead of silently dropping them, so callers decide. The `list_repos` MCP tool, `bridge list -r` (text and `--json`), the `bridge open -r` clone picker and nav's clone-on-select rows filter them explicitly, so all four behave exactly as before. (#292)

### Fixed

- `bridge dispatch`: an issue whose plan edits files under `.github/workflows/`
  is skipped with `plan edits workflow files` unless the repo's `agent.yml` sets
  `app-token-workflows-write: true`. The pipeline cannot push such files, so the
  run lost its finished work. The skip uses no slot, covers retries, and shows in
  the journal, `--dry-run` and the cockpit's Ready column. (#555)
- Under Herdr, launching a repo whose tab outlived its agent — the agent
  exited, the tab stayed open — now starts the requested agent instead of
  focusing an empty shell and reporting success. The agent starts in that tab;
  if the tab's only shell is the one bridge was called from, or has moved to
  another directory, it gets a new tab. A tab whose pane is busy is focused and
  reported as an error at once. Affects `bridge nav` and the `bridge <repo>`
  shell path alike; launching `code`, which is no Herdr agent, still only
  focuses the tab. (#274)
- `bridge mcp serve`: a confirmed write refused by a policy gate now leaves an
  audit entry (`"outcome":"refused"`) instead of no trace at all — `put_file`
  turned down by the path allowlist or the always-denied `.github/**`, and
  `update_repo` archiving without `--allow-destructive`. Drafts
  (`confirm: false`) stay unlogged, denied ones included. (#229)
- **ci:** `agent.yml` accepts the pipeline's retry dispatch (`workflow_dispatch` with `issue-number` and `attempt`), so a failed run is retried instead of dying on HTTP 422 (freaxnx01/agent-workflow#351)
- `repo-meta.json`: a description or topic cleared on GitHub (or a description
  cleared on GitLab or Forgejo) is now removed on refresh, instead of matching
  keyword lookups forever (#321).
- Cockpit dispatch preview evaluates only the repos the real dispatch tick
  sees, so its gates and verdicts match the timer (#402). The `age` ranking
  reason shows the time when both issues were created on the same day.
- `bridge dispatch`: `size:XL` issues now rank after `size:L`. The label was
  unknown to the size rung, so it counted as medium and dispatched ahead of
  `size:L`. The reason line and `ladder.size` now say `xl`. (#513)
- `bridge dispatch` resolves the GitHub token **per repo owner** — from that
  owner's own `.envrc` scope, the same lookup the MCP surface uses, falling back
  to `GH_TOKEN` from `dispatch.env`. Repos of a second GitHub account that the
  single env token cannot see returned 404 and were silently skipped, so they
  could never be dispatched even when a lane listed them. A second account is
  **opt-in**: lane `repos` entries now accept `owner/name` (a glob is allowed in
  the name part, e.g. `bob/game-*`), and an owner reached with a token other than
  `dispatch.env`'s only dispatches the repos a lane lists that way — never
  through a bare pattern such as `*`, and never through the implicit default
  lane. A bare entry keeps matching any owner, as before. The comparison is on
  the token, not the account: **an owner whose `.envrc` PAT differs from
  `dispatch.env`'s — even the same account's second PAT — stops dispatching its
  bare-listed repos** until the PATs match or a lane lists them as `owner/name`.
  The cockpit preview reads `dispatch.env`'s `GH_TOKEN` to judge this, so it
  matches the timer tick. An owner for which no
  token resolves at all is skipped with a log line naming forge, owner and repo
  (never the token), and the other repos still dispatch. The autonomous-lane
  `agent.yml` gate and its `lane-gate.json` memo are keyed by `owner/name` too,
  so two owners' same-named repos no longer share an ai-merge verdict. (#498)
- GitHub remote listings (`bridge nav` refresh, the picker's remote rows) now
  include **every** owned repo, not only the first 100 — `ListRepos` pages
  through `/user/repos` instead of reading a single page, so an owner past 100
  repos no longer loses the surplus without a word. (#193)
- Cockpit: hiding a repo by scope **no longer drops the sessions of a same-named
  repo on another forge**. The board matched hidden repos by `owner/name` alone,
  so hiding `github:o/foo` also removed the sessions of an in-scope `ado:o/foo`.
  (#530)
- `bridge dispatch` applies the host's `billing:team` / `billing:personal` label
  before `ai-implement`, for new dispatches and retries, and removes the opposite
  one. It reads `billing` from `~/.config/agent-workflow/host.conf`, like
  `/gh:implement`. An invalid value stops the dispatch; without the setting
  nothing changes. (#511)

- `bridge dispatch`: a **dispatched run that has not opened its PR yet now holds
  a WIP slot**. The caps counted only open agent PRs, so an issue dispatched on
  an earlier tick whose run was still implementing left its slot looking free
  and the next tick dispatched on top of it — three autonomous runs at once in
  one repo configured for one. An open issue carrying `ai-implement`, with
  neither `ai:done` nor `ai:failed` and no open PR closing it, now counts like
  an open agent PR: per repo always, globally unless its lane is autonomous. A
  red pipeline PR still releases its slot, and a hand-written closing PR still
  holds none. Displayed WIP and global figures (`bridge dispatch status`,
  `--json` gates, the cockpit gate strip) rise accordingly. (#431)

- `POST /api/capture/idea` **writes to a forgejo repo reached by alias** instead
  of failing with `no github token for owner …`. The closure built a GitHub
  client unconditionally, so an alias on a forgejo repo — usable for issue
  capture all along — answered a capture with a misleading token error. It now
  picks client and token from the resolved repo's forge, the way
  `issueCreatorFor` already did. The `--target` forms (`ideas-lab`, a bare name,
  `owner/name`) and the `bridge capture idea` CLI stay github-only by design; an
  alias on any other forge now says
  `forge "<name>" is not supported for idea capture`. (#246)

- `bridge dispatch`: the **usage-budget rung no longer counts one API call once
  per content block**. Claude Code writes a transcript row per content block of
  an assistant message, each repeating the same `message.usage`, so the rung's
  interactive sum measured about **twice** the real spend and blocked daytime
  dispatch at roughly half the configured line. It now reads the same
  deduplicating scanner the cockpit's Stats area uses — keyed on
  `(message.id, requestId)`, with id-less rows counted as they stand — so rung
  and Stats report one number. The defaults (`window_budget_usd` 12.0,
  `daytime_cap` 0.80) are unchanged placeholders, which moves the line the rung
  refuses at from about $4.8 of real spend to $9.60; `window_budget_usd: 6.0`
  restores the old trip point. See "Deduplication changed the unit" in
  `docs/dispatch.md`. (#456)
- `bridge dispatch`: the lane gate accepts a trailing YAML comment after
  `ai-review-ai-merge: true` (`true  # note`), the way YAML itself does, instead
  of downgrading the repo to `hitl` with `agent.yml lacks ai-review-ai-merge:
  true`. A commented-out line still opts out, and so does `true#note`, where the
  missing space before `#` means YAML reads no comment at all (#429).
- `bridge serve`: `POST /api/capture/idea` and `POST /api/capture/issue` report a
  repo-discovery failure as **500 `discover repos: …`** instead of swallowing the
  error and answering **404 `unknown alias`**. The capture closures resolved
  against an empty repo slice, so a filesystem-walk failure sent the operator
  looking for a missing alias rather than an unreadable repo root; the target /
  `owner`+`repo` path blamed the target in the same way. (#244)
- A repo cloned from the picker, from nav or via `bridge create` is now written
  to `repo-meta.json` at once, so `bridge open <keyword>` and tab completion
  find it by topic or description without waiting for the next
  `bridge list -r --refresh`. Only the full refresh wrote the cache, so a newly
  cloned repo stayed invisible to keyword lookup until then. The write is
  best-effort: a cache that cannot be read or written warns on stderr and never
  fails a clone that succeeded. Both writers — the clone-time update and the
  full refresh — now hold the cache's write lock while they rewrite it, so a
  clone that lands during a refresh is no longer silently dropped. (#281)
- `cross_forge_status` / `GET /api/overview`: issues now load with the per-owner
  direnv tokens the MCP tools use (they were always empty under `bridge-mcp`),
  falling back to the process environment (`GH_TOKEN` / `GITLAB_TOKEN` /
  `FORGEJO_TOKEN`) where direnv has no scope, so GitLab repos and
  env-configured deployments keep their issues. Repos with no token configured
  and repos whose listing failed are reported in `IssuesErr` / `IssuesSkipped`
  (and shown in nav's Overview) instead of vanishing from the ranked list. A
  fetch where every listing failed degrades the same way — `IssuesSkipped`
  equals the repo count — so the Inbox and Roadmap tiers still render instead
  of the whole overview failing (#324).

- `bridge dispatch`: the global and per-repo WIP caps count only open PRs
  opened by a trusted pipeline identity (`BRIDGE_PIPELINE_BOTS`). Hand-written
  PRs that close an issue no longer block the autonomous lane at `repo at WIP`.
  An agent PR whose required checks concluded red frees its slot too; it stays
  open for review. The cockpit preview reads the same (#433).

- Cockpit inbox: a failed comment read no longer adds a `comments <repo>#<n>`
  error row for an issue the inbox shows no card for. Those are the
  dispatch-eligible issues whose threads the collector reads for the preview,
  and their failures stay visible there as `comments unreadable` while the
  attempt cap is on. With `limits.max_attempts: 0` such a thread feeds no
  decision at all, so its read failure is now reported nowhere. (#420)
- `bridge nav`: a footer status notice now clears on the next keypress and gives the
  key hints back, on the picker, dashboard, overview and agents screens — `esc` and
  selection moves included, and the key still performs its normal action. Previously
  the first error displaced the hints until the next launch or a forward screen
  change. A notice the keypress itself produces (overview `⏎`, "cloning …", a launch
  error) is shown until the next key; async results and resizes do not clear. (#288)
- `bridge-mcp` (and the REST `/api/tools/` surface) recovers from a **rotated
  forge token** on the next call instead of needing a service restart: the
  cached GitHub and Forgejo clients now own their `Authorization` header and, on
  a `401`, re-resolve the token through the same direnv lookup used at creation
  and replay the request exactly once. A `403` (rate limit, missing scope) is
  passed through untouched, a refresh that yields the same or no token returns
  the original `401`, concurrent stale requests share a single re-resolve, and no
  TTL is involved — the normal path pays nothing. (#350)
- Cockpit repo filter: loading and load errors stay visible under an active filter, owner-only filter links work, comment-read warnings are no longer hidden, the repo list no longer rescans the disk on every board update, and the bar is gone from the Architecture tab (#394 review). (#395)
- `bridge dispatch`: a re-dispatch with no run report for 3 h now goes to a person (`re-dispatch never reported`) instead of being skipped as `retry pending` forever, and a failed issue with an open PR closing it is no longer retried (`open PR`). The cockpit inbox shows both the same way, because the dispatcher and the inbox now build their state through one `dispatch.StateFor`. (#390)
- Cockpit: Azure DevOps clones no longer fill the error strip; the board shows one muted line per unsupported forge (`skipped` in `/api/pipeline`). (#366)
- `bridge dispatch` no longer re-dispatches issues the pipeline parked: the pipeline parks with the ASCII label `parked`, while bridge recognised only `🧊 parked`, so every tick re-applied `ai-implement` and the pipeline's cap step parked the issue again with another comment. Both spellings are now read (in dispatch eligibility and on the cockpit board); bridge only ever writes `parked`. (#367)
- Cockpit: has its own favicon instead of keeping Authentik's from the login redirect.
- Cockpit: long issue titles no longer push the Ready column's buttons over Needs enrichment and its Enrich buttons off-screen.
- Cockpit: Running counts only active work; idle sessions and `enrichment-ongoing` labels unchanged for 6 h+ fold into their own collapsed rows.
- Go toolchain raised from 1.25.0 to **1.26.10**: Go 1.25 is end of life and
  has no fix for the 11 reachable `net/http` and other stdlib vulnerabilities
  that failed the required `govulncheck` check. CI now reads the Go version from
  `go.mod` (`go-version-file`) instead of a hard-coded `'1.25'`. (#352)
- Repos with a `.` (or `:`) in their name, e.g. `freaxnx01.github.io`, launch
  and are detected again: slot ids now replace those characters with `_`, the
  same way tmux rewrites session names. Previously `bridge launch` reported
  "exited during startup", scraped no RC link, and failed on re-launch with
  `duplicate session` (#337)
- Forgejo repo listing pages through every result page instead of stopping
  after the first 50, so owners with more repos no longer lose the rest from
  `bridge list -r` and the `nav` picker
- Capture-created issues are no longer dispatch-eligible without enrichment:
  every intake path (`POST /api/capture/issue`, MCP `create_issue`) now stamps
  `needs-enrichment`, and `bridge dispatch` rejects an issue with a blank body
  regardless of its labels (#303)
- `repo-meta.json` is **written again**. The README documented `list -r [--refresh]` as its writer, but no Go code wrote the file — it had been stale since the bash implementation, while `bridge open <keyword>` and `bridge nextgen<TAB>` kept reading it for description/topic search. Every remote refresh (`list -r --refresh`, `bridge --refresh`, nav's `r`/`ctrl+r`) now writes it, keyed by each clone's root-relative path. A repo whose forge fails that round keeps its previous entry rather than losing it, and entries for clones that are gone from disk are dropped. A field the forge does not report (ADO sends no description or topics, GitLab and Forgejo no topics) keeps its cached value instead of being blanked, and a repos root that cannot be enumerated skips the write entirely rather than truncating the file. Entries carry `fetched_at`. `bridge doctor` now points at the real writer when the file is missing. (#297)
- `bridge nav`: the status line is now rendered. `Model.status` is where every
  nav outcome already routed — backend launch/attach failures, clone and
  worktree-create failures, agent resolution, the overview's `⏎ show link/path`
  — but no screen ever drew it, so all of them were silent. Under the Herdr
  backend the entire launch runs inside the plan, which made a failed Enter on a
  dashboard row indistinguishable from a dead keypress. The notice replaces the
  hint text rather than adding a line, so the frame height is unchanged.
- `bridge nav` Herdr mode: attaching an existing session now focuses the pane
  hosting the agent (`agent focus`) instead of only its tab (`tab focus`).
  Focusing the tab moved nothing when that tab was already the focused one — the
  case when nav runs in another pane of the agent's own tab — so Enter on the row
  did nothing at all. The tab-label fallback for an agent-less tab (a `pane run`
  spec such as `code`) still uses `tab focus`, the only handle it has.

## [2.9.0] - 2026-07-26

### Added

- **`bridge mcp serve`** — a self-hosted, remote (Streamable HTTP) MCP endpoint exposing seven cross-forge tools (`list_repos`, `read_file`, `list_issues`, `list_git_forges`, `cross_forge_status`, `create_issue`, `create_repo`) over GitHub + Forgejo, guarded by a static `BRIDGE_MCP_TOKEN` bearer. `--read-only` omits both write tools (`create_issue`, `create_repo`) by construction; each returns a draft unless called with `confirm: true`. `list_repos` degrades gracefully — a target that's unconfigured or fails is reported in a `warnings` field rather than failing the whole call. `--no-auth` requires a loopback `--host`. (#195)
- `bridge nav`: **`ctrl+r`** refreshes the remote repo list from anywhere in the picker. `r` already refetched, but only under list focus — the picker opens with the filter focused, where `r` has to stay typeable, so refresh was unreachable from where the cursor actually lands. The hint line now reads `r/^r refresh`.
- WebUI: static **Architecture** section showing how `ai-instructions`, `bridge`, and `agent-pipeline` relate (convention sync + issue-label-to-PR flow), with an inline SVG diagram.
- `bridge mcp serve --auth=oauth`: OAuth 2.1 authorization-server mode so Claude
  custom connectors (web and mobile) can authenticate. Bridge performs dynamic
  client registration and PKCE itself, delegating the human login to authentik
  via OIDC. Tokens are opaque and stored hashed; `--auth=static` remains the
  default and is unchanged. (#205)
- `BRIDGE_MCP_ALLOWED_REDIRECT_URIS`: a required, comma-separated allowlist of
  redirect URIs for `--auth=oauth`, enforced at both `/oauth/register` and
  `/oauth/authorize`. Since dynamic client registration is unauthenticated by
  spec, without this an attacker could register a client pointing at a
  redirect URI they control and capture an authorization code by borrowing the
  authorized user's live login session. (#205)

### Changed

- Default repo-discovery base is now **`~/repos`** (was `~/projects/repos`). Only affects setups relying on the built-in default with no override; the precedence chain is unchanged (`-B`/`--base` → `BRIDGE_BASE` → `BRIDGE_REPOS_ROOT` → `$XDG_CONFIG_HOME/bridge/base` → default), so anyone pointing bridge elsewhere via env/flag/config file is unaffected.

### Fixed

- `bridge mcp serve --auth=oauth`: loopback redirect URIs in the
  `BRIDGE_MCP_ALLOWED_REDIRECT_URIS` allowlist now match **on any port** per
  RFC 8252 §7.3, while remote redirects stay byte-exact. Native MCP clients
  (e.g. Claude Code) bind a fresh random loopback port on every launch, so a
  byte-exact allowlist rejected them with `redirect_uri is not in the
  configured allowlist` on all but the one registered port. Only the port is
  relaxed, and only for loopback hosts (`127.0.0.1`/`[::1]`/`localhost`); the
  scheme, host, and path must still match an allowlisted entry. (#214)
- Repo discovery now lists only **git checkouts**: a directory under a forge/owner folder that has no `.git` entry (e.g. a OneDrive-synced LINQPad-query or notes folder) is skipped, so it no longer shows up as a repo in `bridge nav` and then fails worktree creation with a raw `git worktree list: fatal: not a git repository` error. (#145)

## [2.8.0] - 2026-06-05

### Changed

- `bridge nav` dashboard: **Open Issues**, **Ideas**, and **Todos** are now three separate, always-visible panes stacked in the right column (previously a single Notes pane combined `ideas.md` and `TODO.md`, and you had to Tab between Issues and Notes to see each). Each scrolls independently; missing sources show a placeholder. Tab cycles a fixed Worktrees → Issues → Ideas → Todos loop, and the worktree list keeps its Branches/Commits/Status detail column. (#146)

### Fixed

- `bridge nav`: the **Active sessions** list no longer renders nameless rows for live tmux sessions that have no matching slot record (e.g. sessions created outside bridge). The name column now falls back to the tmux session name instead of showing blank. (#148)

## [2.7.0] - 2026-06-03

### Added

- `bridge nav` dashboard: read-only **Branches**, **Recent commits**, and **Git status** panels for the highlighted worktree, in a master-detail layout beside the worktree list. Loaded lazily and cached per worktree; refreshed on detach-return. Terminals narrower than 90 columns keep the list-only view.
- `bridge nav` dashboard: per-worktree remote sync status — **ahead**, **behind**, and a distinct **no-upstream** marker — kept accurate by a non-blocking background `git fetch` on dashboard entry (last-known shown immediately; offline is a no-op). A worktree's modified-file count (`●N`) is shown alongside the no-upstream marker.

### Fixed

- `bridge nav` dashboard: the background `git fetch` on dashboard entry no longer leaks an interactive `Password for 'https://…@dev.azure.com'` prompt into the TUI for token-auth repos (ADO, GitHub). It now authenticates via the direnv-loaded PAT using the same inline credential helper as clone, and always runs with `GIT_TERMINAL_PROMPT=0` so a missing/invalid credential fails fast (last-known status is kept) instead of blocking on a prompt.
- Combined repo picker (`-r`): a locally-cloned repo no longer appears twice (once local, once remote `↓`). The remote dedup now compares forge/owner/name **case-insensitively** — GitHub logins are case-insensitive and on-disk owner dirs may be cased differently from the forge API, which previously let the remote duplicate survive. (#124)
- Repo pickers (`bridge nav` and the fzf `-r` picker): two **different** GitHub repos that share a name across owners (e.g. `freaxnx01/ai-instructions` and `contoso-ch/ai-instructions`) no longer render as an indistinguishable pair of `github/public/ai-instructions` rows that look like a duplicate. The GitHub label drops the owner; when names would otherwise collide, the owner is now injected (`github/<visibility>/<owner>/<name>`) for just the colliding rows, while uniquely-named repos keep the clean owner-less label. (Dedup of an actual local+remote clone is unchanged.)
- Local-only fzf picker (no remote rows): owner disambiguation now also applies here, so two local clones of the same repo name from different owners are distinguishable rather than rendering as identical `github/public/<name>` rows.
- ADO local-repo discovery now descends the `ado/<project>/<repo>` layout that clones actually use (owner = ADO project), instead of treating each top-level `ado/<project>` directory as a repo with no owner. A cloned ADO repo is now discovered locally, so it deduplicates against its remote `↓` row instead of being offered for a second clone that failed with `destination path already exists`.
- Cloning a remote repo now refuses a non-empty existing target and reports it as already present, rather than running `git clone` into it and then deleting the existing checkout during failure-cleanup (`os.RemoveAll`). This closes a data-loss path where re-selecting an already-cloned repo destroyed the local clone.

## [2.6.1] - 2026-06-01

### Changed

- `bridge nav`: the picker and dashboard hints now show `g/G first/last`, and `g`/`G` + `ctrl+u`/`ctrl+d` work on the dashboard list too. These terminal-independent jumps are the reliable alternative to Home/End, which Windows Terminal sends as SS3 sequences that the TUI input layer mis-decodes.

## [2.6.0] - 2026-06-01

### Added

- `bridge nav`: the bridge **version** (`vX.Y.Z`) is shown in the bottom-right corner; **Shift+Tab** cycles panes backwards (reverse of Tab); pressing **Enter** in the filter when exactly one repo matches opens it directly. New **`BRIDGE_NAV_DEBUG`** env var: set it to a file path (or `1` for a temp file) to append every key press (string/type/runes) for diagnosing key handling.

## [2.5.0] - 2026-06-01

### Added

- `bridge nav`: the **Active sessions** panel is now selectable — press **↑** from the filter (or **Tab**) to move into it and **Enter** to attach to the highlighted session. Claude sessions launched from nav are now **named** `<repo> [<worktree>]` (matching `bridge open`). Added terminal-independent list navigation: **`g`/`G`** (first/last) and **`ctrl+u`/`ctrl+d`** (page) alongside Home/End/PgUp/PgDown.

## [2.4.1] - 2026-06-01

### Fixed

- `bridge nav`: **Home/End/PgUp/PgDown** now jump the repo list even when focus is on the filter (the picker starts there). Previously the text input consumed them, so they appeared to do nothing until you stepped into the list with the down arrow. Home/PgUp jump to the first entry, End to the last, PgDown one page in.

## [2.4.0] - 2026-06-01

### Added

- `bridge nav` list navigation: pressing **↑** at the first entry returns focus to the filter, and **Home/End/PgUp/PgDown** are supported in both the repo picker and the per-repo dashboard (End on the dashboard lands on the *create new worktree* row; PgUp/PgDown move ~one screenful). The list no longer wraps at the top/bottom.

## [2.3.1] - 2026-06-01

### Fixed

- `bridge nav`: the repo picker now lists local and remote repos **alphabetically** (case-insensitive, ignoring the `↓ ` remote prefix) instead of in discovery/cache order. The picker list is also **windowed to the terminal height** around the selection (with `↑/↓ N more` indicators), so a large remote cache no longer overflows the screen and pushes the sessions/`Repos`/`filter:` header off the top. Selection resets to the top on filter change.

## [2.3.0] - 2026-06-01

### Added

- `bridge nav`: interactive two-screen navigator — repo picker (local + async remote, clone-on-select) and a per-repo dashboard of tmux sessions + worktrees with async git-dirty; attach/launch via tmux and return to the dashboard on detach. New `internal/nav` package; `internal/tui` and bare `bridge` unchanged.

## [2.2.1] - 2026-05-30

### Fixed

- `bridge list -r` now lists GitHub repos again — including private ones like `obsidian-it`. Two bugs stacked: remote target discovery looked for the token `.envrc` at `github/<owner>/.envrc`, but GitHub clones nest an extra visibility level (`github/<owner>/<public|private>/<repo>`), so the marker actually lives at `github/<owner>/<visibility>/.envrc` and no GitHub target was ever emitted; and the GitHub client queried `/users/{owner}/repos`, which only returns public repos even with a token. Discovery now accepts either the owner-level or visibility-nested `.envrc` (deduped to one target per owner), and `ListRepos` uses the authenticated-user endpoint `/user/repos?visibility=all&affiliation=owner` so private repos come through.
- `bridge open <name> -w <wt>` now **resolves real git worktrees** instead of blindly using the `<repo>/.worktrees/<wt>` path. It consults `git worktree list --porcelain`, so a worktree created anywhere — e.g. Claude Code's `<repo>/.claude/worktrees/<wt>` — is found and launched in. When no worktree named `<wt>` exists, bridge **creates one** via `git worktree add` (branch `worktree-<wt>`) under `<repo>/.worktrees/<wt>` and prints a one-line notice. Previously bridge pointed `tmux -c` at a nonexistent `.worktrees/<wt>` directory, which tmux silently resolved to `$HOME` — so the agent opened in the home dir and no worktree was made. Non-git directories fall back to the bare `.worktrees/<wt>` convention with a stderr banner. New `internal/worktree` package (closes the `git worktree list --porcelain` follow-up deferred in #36).
- Repo-name tab-completion now suggests the **canonical repo casing** (e.g. `FlowHub-CAS-AISE`) rather than splicing the user's typed casing onto the name (which produced `flowHub-CAS-AISE` for a `flow…` prefix). Surfacing canonical casing for a case-differing prefix requires `completion-ignore-case on` in your readline config — see `docs/setup.md`. Resolution stays case-insensitive, so either way the right repo opens.
- Tab-completing a **case-differing repo prefix** now works out of the box: `bridge open flowhub<tab>` completes to `FlowHub-CAS-AISE` (previously only the case-matching `FlowHub<tab>` did). Such prefixes fall into a gap — cobra's `compgen -W -- "$cur"` post-filter is case-sensitive and drops them, while the meta augmenter (`__complete-meta`) was skipping *all* case-insensitive prefix hits on the assumption cobra had handled them. It now skips only *case-matching* prefixes, so the case-differing ones it alone can recover are surfaced. This makes the `completion-ignore-case on` readline tweak optional rather than required (`docs/setup.md` updated).
- Launching a session over SSH no longer "falls through" to the local machine on exit/detach. The bash shim `exec`s tmux locally (terminal becomes the session) but now runs the launch as a child when an SSH session is detected (`SSH_CONNECTION`), so exiting or detaching returns you to the remote shell. New overrides: `BRIDGE_NO_EXEC=1` forces the child branch anywhere, `BRIDGE_FORCE_EXEC=1` forces `exec` even over SSH (`BRIDGE_NO_EXEC` wins if both set). PowerShell already runs launches as a child, so the knobs are bash-only.
- Launching under a terminal whose `$TERM` has no terminfo entry on the host (e.g. **kitty** → `xterm-kitty` on a Chromebook/Crostini box without kitty's terminfo) no longer fails with tmux's `missing or unsuitable terminal`. bridge now detects the unresolvable `$TERM` (via `infocmp`) and transparently launches tmux with `TERM=xterm-256color`, printing a one-line notice. Set `BRIDGE_NO_TERM_FALLBACK=1` to disable and surface the raw error. Unix-only; the Windows `wt.exe` path is unaffected (#104).

## [2.2.0] - 2026-05-29

### Added

- **`bridge tui` — live dashboard** (#64). The dashboard PoC is promoted to a first-class command; `bridge --dashboard` is an alias (#73). Panels are wired to real state: Open Issues reads the on-disk issue cache (#70), Sessions reflects live tmux + `slots.json` (#71), and Enter / slash-command actions are interactive (#72).
- **Repo-name tab-completion restored** (#65). `bridge open`/`bridge rm` and the bare `bridge <repo>` root complete on repo basenames, case-insensitively (#33dc336). Meta-keywords resolve and complete via a keyword resolver plus a tab-time augmenter shim (`shims/bridge-completion-meta.sh`), with substring-basename matching and cross-machine setup wired through `init`/`doctor` (#76). README documents the PowerShell completion install.
- **Azure DevOps forge support** (#118e628). `bridge list -r` lists ADO repos, triggered by `AZURE_DEVOPS_ORG_URL` + `AZURE_DEVOPS_EXT_PAT`/`ADO_PAT` (loaded via direnv). Clones land at `ado/<project>/<repo>`, matching the old bash layout.
- **Picker overhaul** (#4c8ba38). All fzf pickers render entries as `forge/visibility/name` (github) or `forge/project/name` (ado/gitlab), sorted by that key, with the filter bar moved to the top (`--layout=reverse`).
- **Claude session naming at launch** (#84). Launching a claude session now passes `-n <repo>` (or `<repo> [<worktree>]`), restoring the bash bridge's launch label across all picker and open call sites. Non-claude agents are unaffected.
- **`bridge <repo>` auto-launches `BRIDGE_DEFAULT_AGENT`** (#77) instead of only `cd`'ing, when the export is set.
- **Alias completion setup + checks** (#78). `bridge init --alias=br,brg` writes guarded `complete -F __start_bridge <name>` lines (one per alias), and `bridge doctor` reports which aliased completions are registered.
- `bridge init` now defaults the auto-launch agent to **claude** when `--agent` is omitted and no `BRIDGE_DEFAULT_AGENT` export exists yet, writing `BRIDGE_DEFAULT_AGENT=claude` and `BRIDGE_DEFAULT_AGENT_ARGS="--remote-control --dangerously-skip-permissions"` (#82). A plain `bridge init` now makes `bridge <repo>` open a tmux-wrapped claude session out of the box, matching the bash bridge's default. An existing export is never overwritten, so re-running init to refresh completion leaves a customized agent (e.g. opencode) intact. (bash only; the PowerShell `init` writer still does not emit agent exports.)

### Fixed

- `bridge --refresh` run from a single direnv scope no longer obliterates other forges' cache entries. Remote discovery now walks `.envrc` targets under the repos root and fetches each forge with `direnv exec <dir>`, so every forge keeps the right credentials regardless of the parent shell's direnv state (#eee6e6c).
- Picker now groups **private repos before public** via an explicit visibility rank, reads clone credentials inline via `git -c credential.helper` for ADO/GitHub HTTPS clones (PAT never persists to `.git/config` or argv), and uses `--tiebreak=index` so filtered results stay in pre-sorted order instead of fzf's length-bias scoring (#9f30202).
- Legacy bash-shape `~/.cache/bridge/slots.json` is silently migrated on first Go invocation — the file is renamed to `<path>.legacy-<UTC>.bak` and a fresh registry is used, eliminating the per-call `slot upsert failed` warning. Corrupt JSON recovers the same way (#79).
- `bridge sessions attach` / `bridge open` now fail loudly when the shell shim isn't loaded, instead of silently no-op'ing (#66, #67).
- ESC in the picker no longer dumps a raw text list (#63).
- `bridge init --alias=<name>` no longer skips an alias whose name is a prefix of an already-wired one (e.g. `br` vs an existing `brg`). Detection now matches the whole binding line instead of a bare substring (#81).
- `bridge-hooks` idle markers are written to `~/.cache/bridge` (#34).

### Documentation

- `go-migrate.md` drops the obsolete manual `rm ~/.cache/bridge/slots.json` step now that migration is automatic (#80).
- Post-cutover cross-shell parity rules and a PR template added; `CLAUDE.md` restructured with implementer-role framing.
- Design specs and implementation plans for completion restore (#65) and claude-launch-naming (#84).

### Internal

- Cross-platform CI matrix (ubuntu/macos/windows) plus an e2e test harness (#68); `justfile` build/test recipes. Windows build job greened (test-only fixes for shim env, nil-slice JSON, and `.exe`/build-constraint handling).

## [2.1.0] - 2026-05-26

### Removed

- **Phase 4 cleanup** (#35): deleted the frozen bash implementation.
  - Removed: `bridge.sh`, `bridge-watcher.sh`, `bridge-autosync.sh`, `bridge-unpushed-warn.sh`, `setup-claude-channels.sh`, `bridge-hooks/`, all bash tests under `tests/`.
  - Removed: `internal/core` bash-format read-compat for `slots.json` (the legacy `{"slots":{"<idx>":{...}}}` shape). Hosts that haven't run the Go binary since v2.0.0 should delete `~/.cache/bridge/slots.json` before upgrading.
  - Removed: the `mru_compat_test.go` redundancy (MRU shape was always shared between bash and Go).
  - Makefile pruned to Go targets only (`build-go`, `test-go`, `test-shim`, `install-go`, `install-shim`); shellcheck / bats / smoke targets gone.
  - CLAUDE.md guidance simplified — no more "do not edit frozen bash" rule.

### Notes

- bridge-bot's `config.py` still references `setup-claude-channels.sh` in an error message; the Python bot survives but its setup script doesn't. Tracked separately.

### Added

- `bridge slots prune` — drop slot entries whose tmux session is no longer live (#39). Refuses to run if tmux is unavailable (would otherwise wipe the registry on tmux-less hosts).
- `bridge slots` now marks live entries with `*` so staleness is visible without auto-mutating the file. `--json` output gains a `live` bool per slot.

### Fixed

- `bridge -r` / `bridge --refresh` now invoke the interactive picker instead of dumping text (regression vs bash bridge, #42). Bare `-r` opens the picker against local repos + cached remote refs immediately (no network); `--refresh` additionally warms the remote cache bounded by a 5s deadline. `bridge list -r` retains the text-output shape for scripts.
- Picker surfaces **remote-only** repos as `↓ <name>` rows alongside local ones (#54). Selecting a remote entry shells out to `direnv exec <parent-dir> git clone <url> <target>` so the per-dir forge token (from `.envrc`) is loaded; clone progress streams to stderr. Requires `direnv` on PATH. On clone failure the partial target dir is removed so a retry can succeed.
- `bridge -a` / `bridge --attach` are now legacy-mapped to `bridge sessions attach`, restoring the muscle-memory entry point for the live-session picker (#44).
- `bridge status` now includes a per-slot detail table (slot id, kind, repo[wt], agent, age, state, tmux) joining the slot registry with live tmux sessions. Restores the at-a-glance view bash `--status` provided (#43). The 4-line summary remains at top; pass `--slim` for summary-only. Tmux sessions running outside the slot registry are surfaced as `kind=tmux` rows only when at least one of their panes runs a known agent (`claude` / `copilot` / `opencode` / `code` / `node`); see `core.KnownAgentCommands` (#53).
- `bridge --status` is now legacy-mapped to `bridge status`, restoring the bash flag spelling (#43).
- `--json` output keeps the legacy flat shape (`sessions`, `presence`, `sync`, `version`) for backward compatibility, with a new `rows` field carrying the detail table.
- `bridge sync now` and `bridge sync --auto` now serialize against each other via a `sync.lock` flock around `runSyncNow`. Previously a concurrent overlap could let one writer's `sync.json` content overwrite the other's. Block-and-wait semantics match the bash bridge (#38).
- `bridge open <name> -w <wt>` now actually uses the worktree (#36). The slot name becomes `<repo>-wt-<wt>`, the working directory is `<repo>/.worktrees/<wt>` (bash bridge convention), and the recorded slot carries the worktree field. Without `--agent`, `cd` now lands inside the worktree. Non-default worktree layouts (`git worktree list --porcelain`) remain a follow-up.
- `bridge open <name> --json` now enriches the Repo with cached forge metadata (`desc`, `topics`, `default_branch`, `remote_url`) from `~/.cache/bridge/repo-meta.json`, populated by `bridge list -r [--refresh]` (#37). Missing or unreadable cache leaves fields empty — best-effort, never blocks. Populating `last_used` from MRU is a separate follow-up (MRU has no per-entry timestamps).

### Documentation

- `go-migrate.md` documents how to wire bash tab completion for user wrappers like `brg` (#45). Cobra registers completion under the literal program name only; aliases need an explicit `complete -o default -o nospace -F __start_bridge brg` after sourcing `bridge completion bash`.

## [2.0.0] - 2026-05-26

### Changed

- Complete Go-binary rewrite (`cmd/bridge`) replaces the ~3,600-line `bridge.sh`. All read paths (`list`, `slots`, `sessions`, `presence`, `sync`, `status`, `issues`) ship from Plan A; interactive paths (`open`, `rm`, presence writes, `sync now`, `sync --auto`, `watch`, `sessions attach`) plus tmux/WT launcher and shell shim ship from Plan B/B.1.
- `~/.bashrc` now sources `~/.local/share/bridge/bridge-shim.sh` instead of `bridge.sh`. The shim invokes the Go binary via the `__preflight` directive protocol and acts on `cd:` / `exec:` / `noop` responses.
- `bridge --status` decomposed into slim `bridge status` plus focused `bridge sessions` / `bridge slots` / `bridge presence` / `bridge sync` verbs. Each supports `--json`.
- Legacy flags `-r`, `--refresh`, `-D`, and bare `away|back|auto` are silently forwarded to the new verbs inside the binary. Muscle memory preserved.

### Added

- `bridge issues` — open issues across forges with TTL cache.
- `bridge tui` — reserved verb stub for a future dashboard spec.
- Cross-platform support: Linux + Windows from one codebase. tmux launcher on Linux, Windows Terminal launcher on Windows. Inside-tmux invocations use `tmux switch-client` instead of nesting.
- `--json` shape documented in `docs/cli-json-schema.md`.
- Structured logging (`log/slog` + JSON-lines `bridge.log` with rotation) for long-running `sync --auto` and `watch` daemons.

### Frozen / removed

- `bridge.sh`, `bridge-watcher.sh`, `bridge-autosync.sh`, `bridge-unpushed-warn.sh` remain in the repo for one release cycle but are no longer sourced or run. They will be deleted in a follow-up PR (Phase 4).
- `_BRIDGE_VERSION` retired. Go releases tagged `v2.0.0-go.N`.

### Migration notes

- Cache directory `~/.cache/bridge/` is shared between the old bash bridge and the Go binary. `slots.json` written by bash continues to be readable by Go via a read-compat shim; new entries written by Go use an array-shaped `slots` field.
- Bash-only files (`hooks.log`, `hooks.lock`, `meta-warm.lock`, `.channels-hinted`, `sessions/`, `watcher.pid`) remain on disk; Go does not read or write them. These will be cleaned up at Phase 4.
- Roll back the cutover by editing the `~/.bashrc` source line back to `bridge.sh` (a backup `~/.bashrc.bak-bridge-cutover-<timestamp>` is created when the shim is installed via Plan C).

## [1.41.11] - 2026-05-25

### Fixed

- `bridge --status` no longer spawns a stray `tmux new -s foo 'claude ...'` session before printing the slot table (#33). A comment inside `_bridge_slot_status`'s `python3 -c "..."` heredoc used backticks around an example command — `` `tmux new -s foo 'claude ...'` `` — and since the heredoc is double-quoted, bash treated those backticks as command substitution and actually executed the example on every `--status` call. The command launched a real Claude session in a tmux pane named `foo`, attaching the user's TTY until they exited; only then did the python proceed and print the status table. Replaced the backticks with plain quotes and added a warning comment for future editors.

## [1.41.10] - 2026-05-24

### Fixed

- `--status` now surfaces Claude sessions started outside the `bridge` launcher (#31). Two changes to `_bridge_slot_status`: (1) untagged tmux sessions whose pane command is `claude` are listed as `kind=unmanaged` instead of being silently dropped, using the pane's `current_path` basename as the repo label; (2) bridge lookup for non-slot rows now tries `~/.claude` first and then falls back to scanning every `~/.claude-s*/sessions/<pid>.json`, so RC URLs resolve even when a stray session was launched from a slot-specific home directory. Previously such sessions were invisible in `--status` and never produced a Remote Control URL.

## [1.41.9] - 2026-05-24

### Changed

- Tab completion no longer rescans the full repo tree on every keystroke. Basenames are cached at `$_BRIDGE_CACHE/local-repos.list` (built on first use, refreshed in the background after each completion). Previously each tab took 1-2s on a typical setup as `find` walked into every repo's working tree; now it's effectively instant. The cache converges within one tab press after any clone/delete, so no explicit invalidation is needed.

## [1.41.8] - 2026-05-24

### Fixed

- Tab completion no longer dilutes a clean basename match with description-only metadata hits. E.g. `bridge pipe<tab>` now completes to `claude-pipeline` instead of collapsing to the `claude-` common prefix shared with `claude-action-sandbox` (whose description mentions "claude-pipeline"). The meta-search fallback now only runs when basename matching produced nothing, mirroring the positional-arg path.

## [1.41.7] - 2026-05-21

### Changed

- `--dashboard` and `--issues` (`-i`): issue numbers (`#N`) are now OSC 8 terminal hyperlinks — clicking opens the issue URL directly in the browser. The raw URL second line previously printed below each `--issues` row is removed. Column alignment is preserved by padding the visible text manually (escape bytes are excluded from width calculation).

## [1.41.6] - 2026-05-21

### Changed

- `--dashboard` TITLE column now uses the available terminal width instead of a hardcoded 60-character cap. Fixed columns consume 48 chars; the remainder (minimum 40) goes to TITLE. On a typical 220-column terminal the full title is shown untruncated.

## [1.41.5] - 2026-05-21

### Fixed

- `--attach` now finds `no-channel` (and `--code`/`--opencode`) sessions, not only slot-backed ones. Previously it only read `slots.json`; it now also enumerates every tmux session tagged with `@bridge-repo` (the same source `--status` uses), deduplicating against slot rows. The fzf picker shows `LABEL / REPO / KIND / AGE` so sessions are clearly distinguishable.

## [1.41.4] - 2026-05-21

### Changed

- `--dashboard` now shows one row per open issue instead of one row per repo. Columns: `PLAT` / `VIS` (`pub`/`pri`) / `REPO` / `#` / `TITLE` (truncated to 60 chars). Sorted PLAT ASC → REPO ASC → issue number ASC. The `OPEN` count column is gone — issue count is now implicit from the number of rows per repo.

## [1.41.3] - 2026-05-21

### Fixed

- `--attach` no longer rejects `--no-channel`, `--no-sync`, `--slot`, or `--no-rc`. Those flags govern new session creation and are irrelevant when attaching to an existing session; silently ignoring them lets users who have `--no-channel` in a default alias or environment still reach `--attach`.

## [1.41.2] - 2026-05-21

### Changed

- `--dashboard` output is now a compact table. Repos with zero open issues are hidden. The full repo path is replaced by three short columns — `PLAT` (GH / FJ / ADO), `VIS` (pub / priv), and `REPO` (basename only).

## [1.41.1] - 2026-05-21

### Fixed

- `--dashboard` and `bridge -f` no longer print `[N] Done ...` job-completion lines in interactive shells. Background fan-out jobs were started directly from the interactive shell function; bash job control reported each one on completion. Fix: wrap each fan-out loop + `wait` in a non-interactive subshell so the outer shell never directly tracks the inner jobs. Affects `_bridge_dashboard` and both parallel phases of `_bridge_focus_list`.

## [1.41.0] - 2026-05-20

### Added

- Focus topic — full implementation (#9). Completes all remaining acceptance criteria from the feature issue on top of the MVP (PR #23).
  - **Forgejo support:** `--focus-add` and `--focus-rm` now work on Forgejo repos (`git-forgejo/*`) via `PUT/DELETE /api/v1/repos/freax/<name>/topics/focus`. `bridge -f` fetches focus repos from Forgejo via `/api/v1/repos/search?topic=true&q=focus`.
  - **Open-issue counts:** `-f` output shows `N open · M yours` per repo. Counts fetched in parallel via `gh issue list --repo` (GH) and `/api/v1/repos/.../issues` (FJ). Current user resolved once per run via `gh api user` / `GET /api/v1/user`.
  - **JSON cache:** focus list cached at `~/.cache/bridge/focus.json` with 1-hour TTL (tunable via `BRIDGE_FOCUS_TTL`). Cache written atomically. `--focus-add` and `--focus-rm` invalidate it on success.
  - **`--no-cache`:** bypass the cache for one run; only meaningful with `-f`.
  - **`bridge -f <name>`:** opens any local repo by name (tab-completes only focus repos; resolution is against all local repos).
  - **Tab completion:** `bridge -f <TAB>` completes from the cached focus basenames. Falls back to all-repo completion when cache is absent.
  - **Partial-failure handling:** if Forgejo is unreachable or `FORGEJO_TOKEN` is missing, GH results are still shown and a `[!]` warning appears in the footer. Per-repo count failures show `? open` for that row.
  - **Output format:** two lines per repo — name + count row, then URL. Summary footer with totals.

## [1.40.2] - 2026-05-20

### Fixed

- Tab completion now offers `-i` / `--repo-issues`. The flag was added in 1.35.0 (#11) but never made it into the `_bridge()` completion's flag string, so `bridge --r<TAB>` only offered `--remote` / `--remote-control` / `--refresh`. Pre-existing gap.

## [1.40.1] - 2026-05-20

### Fixed

- `-B/--base` no longer leaks across invocations (#5). The flag was mutating the global `_BRIDGE_BASES` / `_BRIDGE_BASE` via `_bridge_collect_bases_with` with no save/restore, so the override silently persisted across subsequent `bridge` calls in the same shell — directly breaking the "for this invocation only" contract. Fix: `bridge()` now shadows both names with `local` declarations on entry, so bash dynamic scoping confines the override (and any helper that touches the same names) to the function's own scope. Regression test at `tests/test_base_flag_scope.sh`.

## [1.40.0] - 2026-05-20

### Added

- `-B` / `--base <dir>` — per-invocation override for the base dir(s) (#5). Highest precedence (above `BRIDGE_BASE` env var, `$_BRIDGE_CONFIG/base` config file, and the default), accepts a `:`-separated list like `BRIDGE_BASE` itself. Affects every base-touching subcommand (`--status`, `--pick`, picker, `--clone`, `.`-launch, `--doctor`, `--worktree-status`, `--issues`, `--dashboard`, `-i`).
  - Implemented as a pre-pass at the top of `bridge()` that extracts the flag before the main dispatch loop runs — this matters because many flags early-return in the main loop, so processing `-B` there would leave the override too late for those paths.
  - New `_bridge_collect_bases_with <value>` helper resets `_BRIDGE_BASES` and re-runs `_bridge_collect_bases` as if `BRIDGE_BASE` were the flag value. All the existing `~`/`$HOME` expansion, trailing-`/` normalisation, dedupe, and missing-dir warn-and-skip apply uniformly.
  - `bridge --help` updated to show the four-step precedence chain.

## [1.39.0] - 2026-05-20

### Added

- Windows / PowerShell support (#8). `bridge.sh` stays canonical and runs under Git Bash; PowerShell users invoke a thin shim.
  - `bridge.ps1` shim — locates `bash.exe` (via `$env:BRIDGE_BASH`, `git --exec-path`, well-known Git for Windows install paths, then `Get-Command`), sources `bridge.sh`, forwards `@args` faithfully, mirrors `$LASTEXITCODE`.
  - Platform helpers `_bridge_is_windows`, `_bridge_norm_path`, `_bridge_display_path` and `_bridge_display_bases` — no-ops on POSIX hosts.
  - `_bridge_norm_path` is applied per-entry inside `_bridge_collect_bases` so `BRIDGE_BASE='C:\Develop\Repos'`, `'C:/Develop/Repos'`, and `'/c/Develop/Repos'` all resolve to the same POSIX path internally. The same normalization is extended to `_BRIDGE_CACHE` and `_BRIDGE_CONFIG` for symmetry on Windows.
  - User-facing "under any of: …" / "under …" error messages route through `_bridge_display_bases` / `_bridge_display_path` so Windows users see `C:\…` paths in errors.
  - Self-contained Bash test at `tests/test_norm_path.sh` covers POSIX passthrough, `cygpath`-driven Windows conversion, the pure-Bash cygpath-less fallback, and display normalization. 11 assertions, runs offline.
  - README: new "Windows / PowerShell" section with prerequisites, PowerShell setup snippet, and the `cd`-doesn't-survive-back-to-PS caveat.

## [1.38.0] - 2026-05-20

### Added

- Focus topic MVP (#9). New flags scope a repository's `focus` topic on GitHub as the source of truth — no local index file.
  - `-f` / `--focus-list`: enumerate every configured GitHub owner via `_bridge_targets`, run `gh repo list <owner> --topic focus` in parallel under each owner's direnv context, print a `[GH]`-tagged table.
  - `--focus-add <name>` / `--focus-rm <name>`: resolve `<name>` locally, then `gh api -X PUT /repos/:nwo/topics` with the merged or filtered topic list. Idempotent.
  - ADO repos surface a clear unsupported-error pointing at `bridge -c <name>`; Forgejo repos show a deferred-to-#9 message.
  - Smoke test at `tests/test_focus_dedup.sh` covers the (forge, owner) dedup so an owner with both `public/` and `private/` subdirs spawns one job, not two.

### Fixed

- `_bridge_focus_list` dedupes targets on (forge, owner) — matching the sibling `_bridge_issues` helper — so an owner with both visibility prefixes no longer double-fans-out and concurrently overwrites the same tmpfile. Tmpfile naming uses a monotonic counter, eliminating any `/` or ` ` collapse-to-`_` collision risk. Name resolution escapes ERE metacharacters before grep so repo names containing `.`, `+`, etc. don't match unintended rows.

## [1.37.0] - 2026-05-20

### Added

- `--cd`: pure-navigation mode. Resolves a repo through the normal picker / fuzzy-lookup / MRU / `.` path, cd's into it (and into the matching git worktree if `-w NAME` is passed), and returns to the shell prompt — no claude / VS Code / copilot / opencode / slot / Telegram / tmux. Sibling of `-c` / `-p` / `-o` in the editor switch; mutually exclusive with them. MRU and `~/.cache/bridge/last` are still updated. Closes #20.

## [1.36.0] - 2026-05-20

### Added

- Multi-base support (#4). `_BRIDGE_BASE` becomes the first element of a new internal array `_BRIDGE_BASES`; existing code reading `$_BRIDGE_BASE` keeps working unchanged on single-base setups.
  - `BRIDGE_BASE` env var now accepts a `:`-separated list (PATH-style). Empty elements ignored.
  - `$_BRIDGE_CONFIG/base` config file (introduced in 1.33.0) now accepts one absolute path per line; every non-empty, non-`#` line becomes a base.
  - Precedence is whole-list (sources never merged): env > file > `["$HOME/projects/repos"]` default.
  - `~` / `$HOME` expansion, trailing-`/` normalisation, dedupe, and missing-dir warn-and-skip apply uniformly.
  - Discovery (`_bridge_targets`, picker-list, worktree-status, bash tab completion) iterates every base. CWD launch finds the owning base. The `_bridge_base_for_rel` helper resolves a rel path to its owning base for cd-style call sites — used by `_bridge_launch`, `_bridge_fetch_target`, status-row fetch, issues-fetch, and `_bridge_delete` (so repos in non-primary bases delete from the right tree and read the right per-dir credentials).
  - "No targets discovered" / "no repos found" messages now list every configured base.
  - `bridge --help` documents the list semantics.

  Deferred to follow-ups (still tracked on #4): picker/`--status` row labels when multi-base is active (cosmetic — single-base output is unchanged either way); updating `bridge-watcher.sh` / `bridge-autosync.sh` to iterate `_BRIDGE_BASES` (they read `_BRIDGE_BASE` directly today and keep working for the first base).

## [1.35.0] - 2026-05-20

### Added

- `-i` / `--repo-issues [name]`: list open GitHub issues for one repo via `gh issue list`. With no name, resolves from `$PWD` when inside a repo under `$_BRIDGE_BASE`. Thin wrapper — `gh` auto-detects the repo's remote once `cd`'d in, with direnv evaluated first so per-repo tokens load. Closes #6.

## [1.34.0] - 2026-05-20

### Added

- `--dashboard`: cross-repo overview. Fans out `gh issue list` over every local repo under `$_BRIDGE_BASE` and prints a table with open-issue count and top 2 issue titles per repo, sorted by count descending. Repos without a GitHub remote are silently skipped — use `--issues` for the cross-forge overview. Closes #7.

## [1.33.0] - 2026-05-19

### Added

- `$_BRIDGE_CONFIG/base` config file: a single absolute path that overrides the default `$HOME/projects/repos` base dir. Precedence: `BRIDGE_BASE` env var > config file > default. `~` and `$HOME` are expanded so users can write `~/work/repos` literally; lines starting with `#` and blank lines are ignored. The first non-empty, non-comment line wins. Foundation for multi-base support (#4). Closes #3.
- `bridge --help` now documents the base-dir precedence chain (previously undocumented — see #3).

## [1.30.0] - 2026-05-19

### Added

- `_bridge_sync` now captures `git fetch` stderr to
  `~/.cache/bridge/sync.log` (auto-rotated at 400 lines) whenever the
  fetch fails, so opaque "fetch failed" messages can finally be
  diagnosed (timeout vs. DNS vs. auth, etc.).
- `BRIDGE_SYNC_TIMEOUT` env var (default `20`s, up from a hardcoded
  `10`s) tunes the fetch timeout for slow links.
- When startup sync skips for a non-trivial reason (fetch failure, no
  upstream, dirty tree, or divergence), bridge now writes a structured
  note to `<repo>/.bridge/sync-status.md` (auto-gitignored via
  `.bridge/.gitignore`), prints a yellow banner to stderr, and — for
  Claude launches — passes the note via `claude --append-system-prompt`
  so the agent knows the branch state is off before the first prompt.

### Changed

- `BRIDGE_AUTOSYNC` now defaults to **on** for feature branches. To opt
  out, set `export BRIDGE_AUTOSYNC=0` in your shell env or the repo's
  `.envrc`. `main`/`master` protection is unchanged: pushes from those
  branches still require `BRIDGE_AUTOSYNC_ALLOW_MAIN=1`.

### Fixed

- The "fetch failed or timed out" warning was discarding the actual
  error. The new log file + `rc=<N>` distinction in the stderr message
  surface timeouts (`rc=124`), DNS errors, auth errors, etc.

## [1.29.0] - 2026-05-19

### Added

- `bridge --pick` (alias `--connect`) — interactive fzf picker over the
  unified `--status` overview. Selecting a row dispatches by transport:
  tmux-backed rows attach via `tmux attach-session`; RC-only rows print
  the `https://claude.ai/code/<bridgeSessionId>` URL (and copy it to the
  clipboard via `xclip` or `wl-copy` when available). Sessions that have
  neither tmux nor an RC bridge are listed with a ✗ marker; selecting
  one prints "not attachable". Read-only `bridge --status` is unchanged,
  so scripts and status checks are unaffected. Sits alongside
  `bridge --attach` (which remains the zero-arg fast-path for slot-bound
  tmux sessions). Closes #2.

## [1.28.0] - 2026-05-19

### Added

- `bridge --status` now lists every bridge-managed Claude session on the
  host: slot sessions, `--no-channel` tmux sessions, and `--code` /
  `--opencode` tmux sessions. Discovery uses `@bridge-*` tmux
  user-options set at session creation; no new persistent state file.
- `bridge --status` now merges Remote Control URLs into a footer block
  when at least one session has an active `bridgeSessionId`.

### Changed

- `bridge --status` output format: new `KIND`, `TMUX`, and
  `RC` columns. The bot-token availability ✓/— column has been
  removed — it was slot configuration state, not session state, and
  not strictly tied to whether a Claude session is running.

### Deprecated

- `bridge --status-rc` — RC info is now part of `bridge --status`. The
  flag still works and prints a deprecation notice; removal is planned
  for a follow-up minor release.

## [1.27.0] - 2026-05-18

### Changed

- Enable `mouse on` and `history-limit 50000` on every tmux session
  bridge creates (claude, copilot, opencode). Mouse wheel now scrolls
  scrollback directly, and the buffer is deep enough to review long
  agent runs. Options are scoped per-session, so the user's other tmux
  sessions and `~/.tmux.conf` are untouched. README documents the
  Shift-drag escape for native-clipboard text selection.

## [1.26.2] - 2026-05-18

### Fixed

- Disable `expand_aliases` while sourcing `bridge.sh` so an interactive
  `alias bridge='bridge --no-channel'` defined after the source line in
  `~/.bashrc` no longer clobbers the `bridge()` function definition on
  re-source. Extends the protection that already existed inside
  `_bridge_update` to the initial sourcing path.

## [1.26.1] - 2026-05-16

### Fixed

- Replace stale hook entries on install instead of appending duplicates.

## [1.26.0] - 2026-05-15

### Changed

- Pass `--dangerously-skip-permissions` in the `--no-channel` branch.

## [1.25.1] - 2026-05-14

### Changed

- Adjust paths and self-update URL for standalone repo layout.

## [1.25.0] - 2026-05-07

### Added

- Warn on unpushed commits when exiting the coding agent.

## [1.24.0] - 2026-05-06

### Added

- OpenCode support via `-o`/`--opencode`.

## [1.23.0] - 2026-05-05

### Added

- `--doctor` diagnostics (#5).
- `--worktree-status` / `--ws` (#7).
- `--issues` overview across GitHub + Forgejo forges (#8).
- Admin slash commands for slot 0 (#10).
- Admin bot (#0) title management (#19).
- Session label restore after `/clear` (#20).

### Fixed

- Resolve accumulated merge conflict markers in `bridge.sh`.

## [1.17.0] - 2026-05-04

### Added

- `--status-rc` command (#9).

## [1.16.1] - 2026-05-04

### Fixed

- Include slot 0 (admin) in `--status` table (#17).

## [1.16.0] - 2026-05-04

### Added

- `-a`/`--attach` session picker (#18).

## [1.15.2] - 2026-05-04

### Changed

- Extract `_bridge_attach_pick` helper.

## [1.15.1] - 2026-05-04

### Changed

- Extract `_bridge_reconcile_slots` helper.

## [1.15.0] - 2026-05-04

### Added

- Pre-launch slot credential sanity check.

## [1.14.0] - 2026-05-04

### Changed

- Include worktree in claude display name.

## [1.13.5] - 2026-05-04

### Fixed

- Prune stale out-of-range slot keys from `--status`.

## [1.13.4] - 2026-05-04

### Fixed

- Write worktree path (not main repo) to last cache (#12).

## [1.13.3] - 2026-05-03

### Fixed

- Surface claude startup errors on tmux launch (#11).

## [1.13.2] - 2026-05-03

### Fixed

- Honor `BRIDGE_CACHE` env var.

## [1.13.1] - 2026-05-03

### Added

- Local-first update check (#6).

## [1.13.0] - 2026-05-03

### Added

- `setup-claude-channels.sh` plus one-time setup hint.

## [1.12.0] - 2026-05-03

### Added

- Self-init `slots.json` on first use.

## [1.11.1] - 2026-05-03

### Fixed

- Show all configured slots in `--status` (#4).

## [1.11.0] - 2026-05-03

### Changed

- **BREAKING:** Enable `--remote-control` by default.

## [1.10.0] - 2026-05-03

### Added

- `--remote-control` switch for Claude Remote Control.
- `away`/`back`/`here`/`presence` sub-commands.
- Presence gate function and per-slot liveness probe.
- Usage-limit watcher daemon.
- Hook install + watcher start wired into slot allocation.
- `_bridge_telegram_page` helper and presence-page marker cleanup.

### Fixed

- Stop autosync from leaking `set -u` into the user's shell.
- Start watcher after slot record to avoid a race.
- Create cache dir before opening the hooks lock.
- Silence stderr when the presence file is missing.

## [1.9.0] - 2026-05-02

### Added

- Presence file helpers (groundwork for `away`/`back`/`here`).

## [1.8.3] - 2026-05-02

### Fixed

- Warn when falling into legacy (no-channel) mode.

## [1.8.2] - 2026-04-29

### Fixed

- Use tmux session as the slot liveness signal.

## [1.8.1] - 2026-04-29

### Added

- Opt-in autosync (commit & push on session close).

### Fixed

- Disable `expand_aliases` during update re-source.

## [1.8.0] - 2026-04-29

### Added

- `bridge update` sub-command with stale-version hint.
- `--no-sync` flag and tab completion.
- `_bridge_sync` safe ff-pull on launch.
- `_bridge_warn` helper for yellow stderr warnings.

### Changed

- Extract `_bridge_tmux_session_name` helper; reused in copilot launch.

## [1.7.1] - 2026-04-28

### Fixed

- Make `-r`/`--refresh` always show the picker.

## [1.7.0] - 2026-04-28

### Added

- Background-warm `repo-meta.json` so tab keyword search works without `-r`.

## [1.6.0] - 2026-04-27

### Added

- `-p`/`--copilot` flag to launch `copilot --yolo`.

## [1.5.0] - 2026-04-27

### Added

- Tab completion via topics/description metadata.

## [1.4.0] - 2026-04-27

### Changed

- Discover forge targets from owner-level `.envrc`.

## [1.3.2] - 2026-04-21

### Fixed

- Print path and remote URL after session ends instead of before.

## [1.3.1] - 2026-04-21

### Fixed

- Keep repo path and remote URL visible despite Claude's screen takeover.

## [1.3.0] - 2026-04-21

### Added

- Print local path and remote URL on repo selection.

## [1.2.2] - 2026-04-21

### Fixed

- Use substring matching for positional arg and tab completion.

## [1.2.1] - 2026-04-21

### Added

- `-c` as short form for `--code`.

## [1.2.0] - 2026-04-21

### Added

- `--code` flag to open repo in VS Code.

## [1.1.1] - 2026-04-21

### Fixed

- Sort remote repos alphabetically per forge.

## [1.1.0] - 2026-04-21

### Added

- ADO project filter via `~/.config/bridge/ado-projects`.

## [1.0.0] - 2026-04-21

### Added

- Introduce semantic versioning. Baseline includes the repo picker,
  `-r`/`--remote` uncloned discovery, Ctrl-N create, Ctrl-D delete,
  `-w`/`--worktree`, SSH-persistence via tmux, multi-slot Telegram
  channels, and auto-cleanup on tmux session exit.
