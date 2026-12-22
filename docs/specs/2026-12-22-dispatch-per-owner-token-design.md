# Dispatch: resolve the GitHub token per owner, opt-in for a second account — Design

Issue: #498 · Status: approved (headless `/enrich --quick`) · Date: 2026-12-22

## Intent

`bridge dispatch` reads every discovered GitHub repo with one client built from
the single `GH_TOKEN` in `dispatch.env` (`clientFor`, `cmd/bridge/issues.go:80-96`).
Repos of a second GitHub account that this token cannot see return 404 and are
skipped, so they can never be dispatched, even when a lane lists them. The MCP
surface already resolves a token per owner (`clientForMCPWith`,
`cmd/bridge/mcp.go:386-411`, backed by `remote.GitHubToken`,
`internal/remote/remote.go:257-274`). Dispatch should use the same lookup.

The owner's comment on #498 adds a safety requirement: once tokens resolve per
owner, every readable repo of the second account would fall into the implicit
`default` lane (`DefaultLane()`, `internal/dispatch/config.go:68-70`) at once. A
newly reachable owner must be **opt-in**: only its repos that a lane lists
dispatch.

## Every dispatch-path client today

All of these call `clientFor("github")`, which uses the env token for every owner:

| Site | Use |
|---|---|
| `fetchRepoInputs` (`cmd/bridge/dispatch.go:319-375`) | issues, milestones, PRs, red PRs, candidate comments |
| `applyDecisionsBooked` (`cmd/bridge/dispatch.go:435`) | the dispatch label + comment, and `applyRetry` |
| `collectRetriesForTick` (`cmd/bridge/dispatch_retry.go:118-125`) | one client for every repo's retry reads |
| `fetchAgentWorkflow` (`cmd/bridge/lane_gate.go:27-34`) | the autonomous lane's `agent.yml` gate read, also used by the cockpit preview (`cmd/bridge/pipeline.go:208`) |

All four move to the per-owner resolver. Leaving the gate read on the env token
would make a second-account repo's gate read fail every time.

## Design

### 1. A per-tick, per-owner client resolver

`newDispatchClients(roots, envToken, apiBase, lookup)` returns a resolver that
answers, per owner:

- **client**: built from `lookup(roots, owner)` (production: `remote.GitHubToken`)
  when that finds a token; otherwise from the env `GH_TOKEN` when it is set or
  `BRIDGE_GITHUB_API` is set (today's behaviour); otherwise none.
- **newOwner**: true when the owner's token came from the lookup and **differs**
  from the env `GH_TOKEN`. That is exactly "not reachable with the single token
  dispatch used before". The env-fallback path is never new.

Results are cached per owner for the life of the tick, because `GitHubToken`
spawns one `direnv exec` per discovered target. The client gets the same
`WithTokenRefresh` re-lookup `clientForMCPWith` uses, logging forge and owner
only. Tokens are compared in memory and never logged.

### 2. Opt-in for a new owner

A repo whose owner is **new** dispatches only if a configured lane lists it with
an **owner-qualified** pattern (`owner/name`, with `path.Match` globs allowed in
the name part, so `owner/*` opts in the whole owner deliberately). A bare
pattern, including `*`, never opts a new owner in, and neither does the implicit
default lane. An unlisted new-owner repo is dropped before any issue is fetched,
with one `slog.Info` line naming forge, owner and repo.

The same filter runs in `previewTick`, so the cockpit board does not show
candidates the real tick would skip.

Once opted in, a repo resolves its lane by the usual first-match rule.

### 3. Owner-qualified lane patterns

`matchesRepo(patterns, owner, name)`: a pattern containing `/` matches against
`owner/name`, and a bare pattern matches against `name` as today. `ResolveLane`,
`AnyAutonomousLaneMatches` and `AssignLanes` take the owner.

### 4. The lane gate keyed by `owner/name`

`GateState` and the `lane-gate.json` memo key on the bare repo name today
(`internal/dispatch/lane.go:46`, `internal/dispatchrun/gate.go:92-115`). With two
owners, `alice/foo` opting into ai-merge would hand `bob/foo` `gate=true`. That
is a fail-open path into unattended merge, so the gate is re-keyed by
`dispatch.RepoKey(owner, name)` = `owner/name`. Old bare-name cache entries just
miss once and are re-fetched.

### 5. No token: skip with a log line

A repo whose owner resolves no client is skipped with
`slog.Warn("dispatch: no GitHub token for owner — skipping repo", "forge", "github", "owner", o, "repo", n)`
and the other repos still dispatch. The tick-level warning "no GitHub client
available" stays and names both sources (`dispatch.env` `GH_TOKEN` and the owner's
`.envrc`).

## Assumptions

- **A1** [med] A newly reachable owner is detected by comparing the
  per-owner token with the env `GH_TOKEN`. Rejected: a new `dispatch.json` key
  listing "home" owners (new configuration the owner did not ask for), and a
  `GET /user` probe (one more API call per tick). Evidence: the issue says
  dispatch uses "the single `GH_TOKEN` in `dispatch.env`" (`cmd/bridge/issues.go:82-84`),
  so "reachable before" is "readable with that token". The comment asks for opt-in
  for exactly the owners that become reachable.
- **A2** [med] Opting in needs an owner-qualified lane pattern. A bare name or
  `*` does not count. Rejected: letting any matching pattern opt in, because an
  existing `"repos": ["*"]` lane (`docs/dispatch.md:125`) would then claim the
  whole second account at once, which is what the comment forbids.
- **A3** [med] `owner/*` counts as listing. Rejected: literal names only.
  Writing the owner is the deliberate act, and `path.Match` is already the lane
  syntax (`internal/dispatch/lane.go:85-92`).
- **A4** [high] The env `GH_TOKEN` stays as the fallback when no per-owner
  token resolves. Rejected: per-owner only. `docs/dispatch.md:571-573` documents
  `dispatch.env` `GH_TOKEN` as the setup, and the existing `applyDecisions` tests
  run with no `.envrc` (`cmd/bridge/dispatch_test.go:781`). On a host without
  `direnv` on PATH, `envFromDirenv` returns the process env
  (`internal/remote/remote.go:215-220`), so every owner resolves to the env token
  and is not new. That is exactly today's behaviour.
- **A5** [high] The gate re-key is in scope. Rejected: noting it as a
  consequence. It fails open (see §4).
- **A6** [high] The resolver is cached per tick, not across ticks. Each tick
  is a fresh `oneshot` process (`docs/systemd/bridge-dispatch.service`).

## Consequences

- These stay keyed by bare repo name and can collide between two owners'
  same-named repos: `limits.overrides`, `repo_priority`, `CountOpenAgentPRs`'
  per-repo count, and the ledger's `Repo`. They all fail closed (a shared
  count means fewer dispatches, never more).
- A tick does one `direnv exec` per discovered target dir for each distinct owner.
- If the `.envrc` token for the primary owner is rotated and `dispatch.env` is
  not, that owner reads as new: its unlisted repos stop dispatching, with an
  `Info` line per repo. This fails closed, and fixing `dispatch.env` restores it.
- An opted-in repo can still be claimed by an earlier bare-pattern lane under
  first-match.
