# Overview: resolve forge clients like the MCP tools, surface per-repo failures — Design

Issue: #324 · Status: approved (headless `/enrich --quick`) · Date: 2026-12-17

## Intent

`cross_forge_status` (MCP) and `GET /api/overview` return `Ranked: null` and
`NeedsWeighting: null` while the Inbox is full. Every overview issue fetch goes
through `fetchAllOpenIssues` (`cmd/bridge/nav.go:125-145`). It resolves clients
with the env-only `clientFor` (`cmd/bridge/issues.go:80-96`), so in the
`bridge-mcp` process, where `GH_TOKEN` is unset, every repo gets a nil client
and is skipped silently. The MCP tools work because they resolve per-owner
direnv tokens through `newCachingClientResolver(clientForMCP(roots))`
(`cmd/bridge/mcp.go:283`). Two things must change:

1. The overview must use the same resolver as the MCP tools.
2. A failed fetch must stop looking like "no open issues".

## Goals

- MCP `cross_forge_status` and `GET /api/overview` use **the same resolver
  instance** as the MCP tools. It is built once in `buildMCPDeps`.
- Per-repo failures (no client, list error) are counted and reported in
  `overview.Snapshot` as `IssuesErr` and `IssuesSkipped`. This mirrors
  `RoadmapErr`.
- When every attempted repo fails, `overview.Build` returns an error.
- `internal/overview` stays token-free and forge-free.

## Non-goals

- Rendering `IssuesErr` in the nav TUI or the web UI. The AC only asks for it
  in the Snapshot. Follow-up work: the mobile Overview issue.
- Migrating the other `clientFor` callers:
  - `nav.go:61`
  - `serve.go:156`
  - `dispatch*.go`
  - `lane_gate.go`
- GitLab or Azure DevOps support in `clientForMCP`.
- Parallelising the per-repo fetch.

## Anti-goals

- A per-repo failure that empties or aborts the whole overview. A partial
  failure keeps the issues that did load, plus the Inbox and the Roadmap.
- An error text that could carry a token. Messages name only the forge, the
  owner/name and the client's error.

## Approaches

1. **Typed partial-failure error (chosen).** `Config.FetchIssues` keeps
   `func(ctx) ([]Issue, error)`. `fetchAllOpenIssues` returns its outcome in
   one of three ways:
   - the issues and `nil` when every repo succeeded;
   - the issues that loaded plus `*overview.PartialIssuesError` when some
     repos failed;
   - `nil` and a plain error when every attempted repo failed.

   `Build` checks for the typed error with `errors.As`, records it in the
   Snapshot and keeps going. Any other error aborts, as today
   (`internal/overview/overview.go:130-133`). The existing `build_test.go`
   callers stay unchanged.
2. **Result struct.** Change `FetchIssues` to return
   `(IssueFetch{Issues, Failed, Attempted}, error)`. This is more explicit,
   but it touches every `Config` literal in the tests and in the three
   callers, for the same behaviour.
3. **Move the fan-out into `overview.Build`.** Inject a per-repo
   `ListIssues(ctx, core.Repo)` instead. The counting then lives in
   `overview`, but nil-client handling would need an overview-level sentinel.
   It also moves more code than the fix needs.

Approach 1 is the smallest change that satisfies every AC.

## Design

### `internal/overview`

- `Snapshot` gains two fields:
  - `IssuesErr string`: a summary of the failed repos. Empty when all
    succeeded.
  - `IssuesSkipped int`: how many repos failed.
- New exported type:

  ```go
  // PartialIssuesError reports that some, but not all, repos failed to list
  // issues. Build keeps the issues that did load and records this in the Snapshot.
  type PartialIssuesError struct {
      Attempted int
      Failed    int
      First     string // "<forge>/<owner>/<name>: <reason>" of the first failure
  }
  func (e *PartialIssuesError) Error() string // "N of M repos failed; first: …"
  ```

- In `Build`, after `FetchIssues`:
  - `errors.As(err, &partial)`: set `IssuesErr = partial.Error()` and
    `IssuesSkipped = partial.Failed`, then rank the returned issues;
  - any other error: abort with `fetch issues: %w`, as today.

### `cmd/bridge`

- New signature:

  ```go
  fetchAllOpenIssues(ctx, repos []core.Repo, forges map[string]bool,
      resolve func(forgeName, owner string) imcp.ForgeReader)
  ```

  - `forges` names the forges this resolver can serve. A repo on any other
    forge (`ado`, and `gitlab` for the MCP resolver) is **not attempted**, so
    it is not counted as a failure.
  - A nil client counts as a failure: `"<forge>/<owner>/<name>: no client
    configured"`.
  - A list error counts as a failure: `"<forge>/<owner>/<name>: <err>"`.
  - Zero attempted repos returns `nil, nil`. All attempted repos failing
    returns `nil` and a plain error,
    `"all %d repos failed to list issues; first: %s"`.
- New `overviewBuilder(forges, resolve) func(ctx) (overview.Snapshot, error)`.
  It replaces the three identical `overview.Build` closures:
  - `buildOverviewSnapshot` in `mcp.go:453-462`
  - the closure in `serve.go:136-145`
  - the closure in `nav.go:74-85`
- `buildMCPDeps` builds `resolver := newCachingClientResolver(clientForMCP(roots))`
  once, and sets:
  - `ClientFor: resolver`
  - `BuildOverview: overviewBuilder(mcpForges, resolver)`, where
    `mcpForges = {"github", "forgejo"}`, mirroring the switch in
    `clientForMCPWith` (`mcp.go:386-410`)
- `runServe` calls `buildMCPDeps()` before it constructs `overviewH`, and sets
  `overviewH.Build = toolDeps.BuildOverview`. The `/api/tools/` handler keeps
  using the same `toolDeps`.
- nav keeps its env-based client: `overviewBuilder(envForges, envResolver)`.
  - `envResolver` adapts `clientFor`, returning a nil interface when there is
    no client (no typed-nil).
  - `envForges = {"github", "gitlab", "forgejo"}`, mirroring
    `clientFor`'s switch.

## Left to the builder

- The exact wording of the messages, as long as they keep the
  forge/owner/name prefix.
- The test fake's shape: a hand-rolled `imcp.ForgeReader` with per-repo
  issues and errors.
