# Bridge TODO

## Session 2026-09-17/18 (#254 dispatch usage-budget rung) — merged

Enriched (#277), implemented by the pipeline (#293, +1899/-115 over 12 commits),
three review rounds, merged 2026-09-18. Issue closed as completed. Spec:
`docs/specs/2026-09-07-dispatch-usage-budget-design.md` (D4a + D6 record the
two post-review design amendments).

- [x] Night-cap/window interaction — the nightly cap is armed by
      `Counts.NightCapApplies` (only for a `budget_rung: false` window) and its
      counter resets at that window's own start. `NightBudgetUsed`, `nightOf`
      and the 12:00 pivot are gone.
- [x] Handover guard (D6) — the rung is also armed in the `window_hours`
      shoulder before a rung window, measuring
      `[window_start - window_hours, now]`, so night work cannot hand over an
      already-spent quota window at 07:00. AC #9 amended and ratified on the
      issue.
- [x] All 7 pre-preview concerns, plus 3 bugs the later rounds found: the
      DST duration-arithmetic boundary, its ambiguous-hour regression, and a
      clock-dependent test that only failed in CI.
- [x] `claude-timeout-minutes` (#291) and the self-fix opt-in (#298).
- [x] Merged branches and the `self-fix` worktree cleaned up.
- [ ] **Calibrate `window_budget_usd` and `mean_run_cost_usd`** — still the
      placeholders 12.00 and 2.00. **First reading taken 2026-09-20 14:08
      CEST:** `$9.15` then `$13.06` of a `$9.60` limit minutes apart, from one
      long interactive session, and `dispatch --dry-run` correctly refused all
      89 candidates with `budget-exhausted 13.06/9.60 USD`. So the machinery is
      verified end-to-end on real data; only the constants are unpinned.
      Outstanding half needs a human: read `/usage` in an interactive session
      at the same moment and compare against `bridge dispatch status`, since
      `/usage` is TUI-only and cannot be scripted. If one HITL session alone
      exceeds the 80% line, `window_budget_usd` is set too low.
      **Readings taken before #456 are about 2x inflated** — the rung counted
      one transcript row per content block, so the `$13.06` above was about
      `$6.5` real. Recalibrate against `/usage` using the deduplicated figure;
      the defaults stayed at 12.00 / 0.80 (see "Deduplication changed the
      unit" in `docs/dispatch.md`).
- [ ] **Decide whether the rung is too tight for a working day** — a single
      long session hit 136% of the limit, which would block daytime dispatch
      outright. That may be correct (the operator *is* using the window) or may
      mean the reserve should be a share of a larger budget. Needs the `/usage`
      comparison above before changing a number.
- [x] **Install the dispatch timer** — done 2026-11-11 on buildhost01, in
      **dry-run mode**: units in `~/.config/systemd/user/`, token in
      `~/.config/bridge/dispatch.env`, and a drop-in
      `bridge-dispatch.service.d/dry-run.conf` overriding `ExecStart` to
      `bridge dispatch --auto --dry-run`. Decisions land in
      `journalctl --user -u bridge-dispatch`. No `dispatch.json` yet (defaults).
- [x] **Go live with the dispatch timer** — done 2026-11-13 (Fri) for the
      weekend: `dry-run.conf` drop-in removed. `~/.config/bridge/dispatch.json`
      now sets `limits.per_repo: 2` with an override `ai-instructions: 1`
      (#56 is gated on the unmerged part-1 PR #57). bridge's past-due
      milestones `general-september-2026` / `general-october-2026` closed so
      #387/#328 are eligible. Simulated first night: agent-workflow #366 + #550,
      then global cap 3/3 (ai-instructions #57 counts toward it).
- [ ] **Calibrate `budget.window_budget_usd`** — still blocks every daytime
      tick while working ($82 used vs $9.60 allowed on 2026-11-13). See the
      `/usage` comparison item above.
- [x] Rebuild and install the binary carrying the rung — done 2026-09-20,
      `bridge v2.9.0-104-g0946f00`. The previously installed build predated
      the feature entirely.
- [x] **Audit whether #283 swept other issues closed** — done 2026-09-20,
      **clean**. Repo issue-events show exactly one close alongside its merge:
      #283 itself at 18:51:18 and #254 at 18:51:19. No other issue was
      affected, and #283 carries no closing keyword at all. (Query worth
      reusing: `gh api repos/OWNER/REPO/issues/events --paginate | jq` filtered
      on `.event=="closed"` — a state-based query misses it, because #254's
      `closedAt` now reflects its *re*-close.)
- [ ] **Consider per-window `max_dispatches`** — the spec rejected it (D4) and
      the scoping fix made D4 true without it, but splitting the night into two
      `budget_rung: false` windows still doubles the nightly cap. Documented as
      a footgun in `docs/dispatch.md` rather than fixed.

## Bridge MCP endpoint (#195, merged 2026-07-12)

- [x] Cheat sheet for starting/operating `bridge mcp serve` and integrating
      it with Claude Code / Claude Desktop: [`docs/mcp-cheatsheet.md`](docs/mcp-cheatsheet.md)
      — brought in line with the server in #341 (2026-10-07)
- [x] Spin up `bridge mcp serve` and test it end to end (real client
      connect, all four tools, read-only + write/confirm paths)
- [x] `bridge mcp serve` systemd unit for always-on access — runs as the
      `systemd --user` unit `bridge-mcp.service` on the deployed hosts
- [ ] Check the `bridge-mcp.service` unit file into `docs/systemd/` (only the
      dispatch units are there; the deployed one exists only on the hosts)
- [x] MCP test with Claude Desktop — works through the stdio proxy
      ([`docs/claude-desktop-setup.md`](docs/claude-desktop-setup.md)),
      verified on the Win11 work notebook 2026-10-05
- [ ] MCP test with the Claude web/mobile app — needs a custom connector,
      i.e. the public `--auth=oauth` deployment that hasn't been decided yet
      (see README, `--auth=oauth`)

## Bridge WebUI — Plan 2 (Svelte UI Components)

Plan 1 (backend + scaffold) is merged on `main` as of 2026-06-25.
Plan 2 covers the actual Svelte pages and components.

**Required gates before writing any component code:**

- [x] Superseded by `docs/design/cockpit/` (wireframe + flow approved; cockpit shell and Pipeline board shipped, see `docs/cockpit.md`). Remaining panels: spec section "Roadmap: the other panels" in `docs/superpowers/specs/2026-10-24-bridge-cockpit-design.md`. Original gates, now superseded:
  - Overview page (`/`): Radar + Word Cloud viz panel, Tier list, Capture bar
  - Repo dashboard (`/repos/:owner/:name`): Sessions, Worktrees, Branches, Git status, Issues, ArchViz stub
- [ ] Run `/ui-flow` → get Mermaid state diagrams approved (Svelte store states + transitions)
- [ ] Write Plan 2 (`docs/superpowers/plans/YYYY-MM-DD-bridge-webui-plan2.md`)

**Then implement (Plan 2 scope):**

- [ ] Promote `bridge-overview-directions.html` (Radar + Word Cloud) to Svelte components
  - `<Radar {components} {deps} {activeFeature} {agentId} />`
  - `<WordCloud {components} />`
- [ ] Overview page (`web/src/routes/Overview.svelte`) — viz + tier list + capture bar
- [ ] Repo dashboard (`web/src/routes/RepoDashboard.svelte`) — panels + ArchViz stub
- [ ] Shared components: `RepoCard`, `CaptureModal`, `CreateRepoModal`, `SseProvider`
- [ ] Wire Svelte router (page routing for `/` and `/repos/:owner/:name`)

**Follow-ups (deferred from Plan 1):**

- [ ] Extend `ai-instructions` Go stack overlay with a `## Svelte (WebUI)` section
- [ ] Add `just test` recipe to run both `go test -race ./...` and `cd web && npm test -- --run`
- [ ] Clean-arch resolver for real ArchViz data (currently stub)
- [ ] `bridge serve` systemd unit for always-on homelab access
- [ ] Auth via Traefik middleware (BasicAuth / ForwardAuth) — no app changes needed

**Overview/Dashboard ideas (uncommitted, not yet in Plan 2 wireframes):**

- [ ] RC sessions
- [ ] Open Issues (filter label)
- [ ] PRs to review
- [ ] Todos, Ideas
- [ ] GH Actions

## bridge dispatch — manual testing (merged main, 2026-07-28)

Full docs: [`docs/dispatch.md`](docs/dispatch.md). Spec: [`docs/specs/2026-07-27-bridge-dispatcher-design.md`](docs/specs/2026-07-27-bridge-dispatcher-design.md).

**Do this before enabling the systemd timer — dry-run only for the first week.**

- [x] Build and install: `just build` (confirm `bridge dispatch --help` shows
      `now`, `pause`, `resume`, `status` subcommands and `--dry-run`/`--json`/`--auto` flags)
- [x] `bridge dispatch --dry-run` against real repos — confirm it prints a
      decision table (repo, issue #, title, dispatch/SKIP + reason) and a
      summary line, and writes nothing (check no label/comment appeared on
      any real issue afterward)
- [x] `bridge dispatch --dry-run --json` — confirm valid JSON output (this
      exercises the persistent-flag fix; previously `--json` failed with
      "unknown flag" on subcommands)
- [x] `bridge dispatch status` and `bridge dispatch status --json` — confirm
      caps, paused flag, dispatched-tonight count, last tick render correctly
- [x] `bridge dispatch pause` then `bridge dispatch status` — confirm paused:
      true; `bridge dispatch resume` flips it back
- [x] `bridge dispatch now` while paused — confirm it still runs (only
      `--auto` should respect the pause flag)
- [x] Pick one low-stakes real issue, remove `needs-enrichment`, run
      `bridge dispatch now` for real (no `--dry-run`) — confirm exactly the
      `ai-implement` label + a "Dispatched by `bridge dispatch`" comment
      appear, and nothing else (no `agent:*`/`model:*` label)
      — done 2026-07-29 on `freaxnx01/agent-workflow#105`
- [x] Run `bridge dispatch now` again immediately on the same issue — confirm
      it is now skipped as "already dispatched" (the in-flight guard added in
      final review) rather than being re-labeled
      — confirmed: issue drops out of the candidate list entirely once
      `ai-implement` is set, comment count stayed at 1
- [x] Force a repo to its per-repo WIP cap (two eligible issues, `per_repo: 1`
      default) — confirm the second is skipped with `"repo at WIP 1/1"`
      — observed live (not forced): `bridge` repo already at 1/1 blocked #114
- [ ] Set `max_dispatches_per_night` low in `~/.config/bridge/dispatch.json`
      and confirm the nightly cap kicks in with `"night cap N/N"`
- [x] Confirm `~/.config/bridge/dispatch.json` overrides are picked up (e.g.
      a per-repo override) and `~/.cache/bridge/dispatch.json` state persists
      across runs (dispatched-tonight count, last tick)
      — bumped `global_open_prs` to 10 to unblock a live test (cap was
      already exceeded: 5 open agent PRs vs. default cap of 3 — worth a
      look separately), confirmed via `status`, then reverted
- [ ] Only after the above look right: install
      `docs/systemd/bridge-dispatch.service` + `.timer`, create
      `~/.config/bridge/dispatch.env` with `GH_TOKEN=...`, `systemctl --user
      enable --now bridge-dispatch.timer`, and confirm a real 22:00 tick (or
      `systemctl --user start bridge-dispatch.service` to trigger manually)
      dispatches as expected — watch for the new `slog.Warn` if the token
      env file is missing/misconfigured
      — **note:** PR #293 replaces this timer with a bare hourly heartbeat and
      moves the hours into `schedule.windows`; re-read the unit before installing

## Agent / Bot Integration (ideas captured 2026-06-24)

Full spec'd items filed as GitHub issues #163–#171 (bot `/ask`, `/status`, `/plan`,
session summaries, auto-labeling, WebUI panels — see issue tracker for these).

- [ ] Test starting a new Claude Code session via the Telegram bot
- [ ] Add support for Hermes Agent

### bridge-bot (Telegram admin session, `@agent_dev_ctl_bot`)

- [ ] How to call `/usage` + `/clear`, or other slash cmds from the chat so they are executed in the CC CLI session?

## Inbox
- [ ] Local golangci-lint on buildhost01 is built with go1.25 but go.mod targets go 1.26.11, so `golangci-lint run` fails ("Go language version (go1.25) used to build golangci-lint is lower than the targeted Go version"). Rebuild/upgrade golangci-lint with go ≥1.26 (seen 2026-11-11 while enriching #366).
- [x] Create a `backlog` milestone in bridge (`/milestone new backlog`) — bridge has none, so ADR-010's "every open issue has a milestone" can't be met; then assign #405 to it (2026-11-25).
- [x] Run `/enrich 382` (merge from cockpit) — still `needs-enrichment`, so dispatch skips it; most direct lever against the review bottleneck (2026-11-25).
- [x] Run `/enrich 383` (diff in the merge card) — same reason as #382 (2026-11-25).
- [ ] Merge card nit (#406): the spec doesn't say whether a head SHA may be given as a prefix — `mergePR` compares case-insensitively against the full 40-hex SHA; write down the rule (2026-11-26).
- [ ] Merge card nit (#406): a 5xx from `POST /api/inbox/merge` shows no toast — `MergeCard.svelte` surfaces 409/422 only (2026-11-26).
- [ ] Merge card nit (#406): the labels snapshot the card decides on (`ai-review-ai-merge`) can lag a label change until the next issues tick; document or shorten the window (2026-11-26).
- [ ] Merge card diff nit (#407): on a Forgejo card the diff error reads "merge is not supported for this forge" — it reuses `api.ErrMergeUnsupported`; give the diff its own wording (2026-11-26).
- [ ] Merge card diff nit (#407): `MergeCard.svelte` silently drops a diff response whose `headSha` differs from the card's — show "card moved, reload" instead (2026-11-26).
