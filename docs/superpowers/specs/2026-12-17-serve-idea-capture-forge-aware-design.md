# Serve idea capture: forge-aware for aliases (#246)

**Status:** approved (headless `/enrich --quick`, no human gate)
**Size:** small change

## Intent

`POST /api/capture/idea` with an `alias` that resolves to a **forgejo** repo
fails with a misleading 500 `no github token for owner …`. The Idea closure in
`cmd/bridge/serve.go:170-191` resolves the alias (`core.ResolveAlias`, which
returns a `core.Repo` carrying `Forge`) but then drops the forge and
unconditionally builds a GitHub client from a GitHub token
(`serve.go:186-190`). The Issue closure right below it already branches on the
forge via `issueCreatorFor` (`cmd/bridge/capture.go:80-97`), so the two
endpoints disagree on the same alias.

`*forge.ForgejoClient` already implements `capture.FileWriter`
(`GetFile`/`PutFile`, `internal/forge/forgejo.go:428,460`; `PutFile` is already
used in production by the MCP `put_file` tool, #228). So the fix is routing,
not new forge code.

## Goals / non-goals

- Goal: an idea captured via an alias that resolves to a forgejo repo is written
  to that repo's `ideas.md` with the Forgejo client and Forgejo token.
- Goal: an alias resolving to a github repo, and every `target` request
  (`ideas-lab`, bare name, `owner/name`), behave exactly as today.
- Goal: an alias resolving to any other forge returns a clear error naming the
  forge and saying it is not supported for idea capture (500, like the issue
  path's equivalent).
- Non-goal: making the `target` path forge-aware. `resolveCaptureTarget`
  (`capture.go:153-177`) is GitHub-only by design (bare names match only github
  repos; `owner/name` is taken literally with no forge lookup), and ideas-lab is
  a GitHub repo configured by `BRIDGE_IDEAS_LAB_REPO`.
- Non-goal: the CLI `bridge capture idea` (`capture.go:179-204`) — target-only,
  no alias, stays GitHub-only.
- Non-goal: changing `internal/api`, `internal/capture`, or `internal/forge`.

## Approaches

1. **Branch on the resolved forge, reusing the `issueCreatorFor` pattern**
   (chosen — the issue's first option). Extract the client selection into a
   shared `captureClientFor(forgeName, owner, purpose)` returning a client that
   satisfies both `capture.FileWriter` and `capture.IssueCreator`;
   `issueCreatorFor` keeps its signature and delegates; a new `ideaWriterFor`
   delegates too. Extract the alias/target resolution of the Idea closure into
   `resolveIdeaDestination(p, ideasLabRepo, repos) (capture.Target, string, error)`
   so the routing is unit-testable without tokens or a running server.
2. **Reject non-github aliases** with a clear message (the issue's second
   option). Smaller, but leaves the asymmetry the issue calls surprising, while
   the Forgejo client already supports the needed calls.
3. Duplicate `issueCreatorFor`'s switch in a new `ideaWriterFor`. Works, but
   copies the token lookup and error text a second time (DRY).

## Design

- `cmd/bridge/capture.go`:
  - `type captureClient interface { capture.FileWriter; capture.IssueCreator }`
  - `func captureClientFor(forgeName, owner, purpose string) (captureClient, error)`
    — body is today's `issueCreatorFor` switch; default branch:
    `forge %q is not supported for <purpose>`.
  - `issueCreatorFor(f, o)` → `captureClientFor(f, o, "issue capture")`
    (error texts unchanged).
  - `ideaWriterFor(f, o) (capture.FileWriter, error)` →
    `captureClientFor(f, o, "idea capture")`.
  - `resolveIdeaDestination(p api.IdeaParams, ideasLabRepo string, repos []core.Repo) (capture.Target, string, error)`:
    alias set → `core.ResolveAlias` (errors returned unwrapped so the handler's
    `errors.Is` 404/409 mapping still works), forge = `r.Forge`; otherwise
    `resolveCaptureTarget`, forge = `"github"`.
- `cmd/bridge/serve.go` Idea closure becomes: discover → `resolveIdeaDestination`
  → `ideaWriterFor` → `capture.CaptureIdea`.
- **Collision with #244** (same closure, enriched, not yet merged): #244 lifts
  the handler into `newCaptureHandler(discover, notify)` and changes the
  closure's first line to check the discovery error. Whichever lands second
  applies its change on top of the other: keep #244's discovery check, replace
  only the resolution + client lines.

## Tests

- `TestResolveIdeaDestination` (table): forgejo alias → forge `forgejo` +
  owner/repo; github alias → `github`; `target` bare name → `github`;
  `ideas-lab` → `github` + `IdeasLab`; unknown alias → `errors.Is(err, core.ErrAliasNotFound)`.
- `TestCaptureClientFor` with an empty repos root (`BRIDGE_BASE=t.TempDir()`,
  `baseFlag=nil`): `forgejo` → error mentions `no forgejo token` and not
  `github`; `github` → `no github token`; `azdo` + `idea capture` →
  `not supported for idea capture`.

## Left to the builder

Test helper names, table layout, doc-comment wording.
