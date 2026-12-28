# Ideas

## Dispatch REST API + WebUI exposure
- id: 2026-07-28-dispatch-rest-api-webui-exposure · captured: 2026-07-28 · status: raw
- value: Lets the WebUI/MCP consumers surface dispatch status without shelling out to the CLI
Follow the existing internal/api handler pattern (OverviewHandler, ReposHandler, etc.) served by internal/web — e.g. an internal/api/dispatch.go handler wrapping internal/dispatch, and possibly an mcp__bridge__dispatch_status MCP tool. Not in scope for the current 2026-07-27-bridge-dispatcher-plan.md (Tasks 1-9), which is CLI-only (bridge dispatch --dry-run/now/pause/resume/status) with state in forge labels + local JSON — follow-up once that plan lands.

## Configurable repo-priority list for dispatch
- id: 2026-07-30-configurable-repo-priority-list-for-dispatch · captured: 2026-07-30 · status: done (PR #227, https://github.com/freaxnx01/bridge/pull/227)
- value: Lets operators steer which repos get dispatched first (e.g. software factory > non-game > game repos), instead of relying only on the milestone/type/size/age ladder
Example priority order given: 1) software factory repos, 2) non game-* repos, 3) game-* repos. Would sit alongside (or extend) the existing 4-rung dispatch priority ladder (milestone due date → type → size → age) — likely as a new top-level rung or a tiebreaker, configurable via dispatch.json.

## Idea capture is GitHub-only — make it forge-aware for aliases
- id: 2026-08-18-idea-capture-forge-aware · captured: 2026-08-18 · status: filed (#246, https://github.com/freaxnx01/bridge/issues/246)
- value: An alias that resolves to a forgejo repo can be used for issue capture but not idea capture — closes that asymmetry
The `/api/capture/idea` closure in cmd/bridge/serve.go unconditionally builds a GitHub client + fetches a GitHub token for the target owner, so an alias resolving to a **forgejo** repo yields a confusing 500 (`no github token for owner`) instead of writing the idea. Pre-existing behavior (idea capture was GitHub-only before alias routing), surfaced by the 2026-08-18 alias-capture-routing branch's final review. Fix: branch on the resolved repo's `Forge` like the issue path does (reuse `issueCreatorFor`'s pattern), or explicitly reject a non-github alias with a clear message. Out of scope for the alias-routing branch.

## serve.go capture closures swallow the repo-discovery error
- id: 2026-08-18-serve-discovery-error-swallowed · captured: 2026-08-18 · status: filed (#244, https://github.com/freaxnx01/bridge/issues/244)
- value: A filesystem-walk failure during discovery would misreport as 404 (unknown alias) instead of 500, hiding the real cause
`repos, _ := discoverAllRoots()` in the cmd/bridge/serve.go capture closures discards the discovery error, so if discovery fails, `core.ResolveAlias` sees an empty slice and returns `ErrAliasNotFound` → 404, masking the actual failure. Pre-existing pattern (the old inline closures did the same); noted in the 2026-08-18 alias-capture-routing final review. Fix: surface the discovery error as a 500. Low urgency (walk failures are rare/local).

## Cockpit: "What next?" recommendation
- id: 2026-12-28-cockpit-what-next-recommendation · captured: 2026-06-24 · status: raw (from #168, https://github.com/freaxnx01/bridge/issues/168)
- value: Turns the ranked overview into one short suggestion of what to work on, with the reasoning
An action in the WebUI that sends the current `overview.Snapshot` (ranked items, roadmap, inbox) to Claude and shows a short ranked recommendation. Written before the cockpit existed, so decide first where it belongs there.

## Cockpit: stale issue detector
- id: 2026-12-28-cockpit-stale-issue-detector · captured: 2026-06-24 · status: raw (from #169, https://github.com/freaxnx01/bridge/issues/169)
- value: Makes forgotten issues visible before a manual backlog cleanup is needed
Highlight issues untouched for more than 30 days in the WebUI. Optionally let Claude write a short "still relevant?" note per stale item.

## Cockpit: live run state on the card that launched the run
- id: 2026-12-28-cockpit-live-run-state-on-launching-card · captured: 2026-07-12 · status: raw (from #201, https://github.com/freaxnx01/bridge/issues/201)
- value: The card tracks its own run instead of a separate Running card
Show working / awaiting review / auto-merge pending on the board card whose Enrich or Dispatch button started the run. No drag-and-drop: the buttons already launch in one click, and drag works poorly on mobile. Evaluation: `docs/specs/2026-12-17-orchestration-ux-ideas-evaluation-design.md`, idea 1.

## Bot: say that /kill keeps the transcript
- id: 2026-12-28-bot-kill-close-and-keep-wording · captured: 2026-07-12 · status: raw (from #201, https://github.com/freaxnx01/bridge/issues/201)
- value: The confirm text states what is lost and what is kept
`/kill` only ends the tmux session; the Claude transcript stays and the session can be resumed. Re-word the command and its confirm text accordingly. No purge action. Evaluation: `docs/specs/2026-12-17-orchestration-ux-ideas-evaluation-design.md`, idea 2.

## Graduate a captured idea into an issue
- id: 2026-12-28-graduate-captured-idea-into-issue · captured: 2026-07-12 · status: raw (from #201, https://github.com/freaxnx01/bridge/issues/201)
- value: Captured ideas get a path into the backlog instead of staying raw text
A step that takes a captured idea, with optional context, constraints and "what done looks like", and files it as a GitHub issue labelled `needs-enrichment`, building on the existing `/issue` capture path. Optionally it also spawns a session. Evaluation: `docs/specs/2026-12-17-orchestration-ux-ideas-evaluation-design.md`, idea 3.
