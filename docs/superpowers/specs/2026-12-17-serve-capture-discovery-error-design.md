# Serve capture: surface repo-discovery errors as 500 (#244)

**Status:** approved (headless `/enrich --quick`, no human gate)
**Size:** small change

## Intent

`bridge serve`'s capture closures (`cmd/bridge/serve.go:170-213`) call
`repos, _ := reposWithMeta()` and drop the error. When discovery fails (a
filesystem-walk error in `core.DiscoverRepos`, surfaced by `discoverAllRoots`,
`cmd/bridge/bases.go:74-77`), the closures resolve against an empty slice:

- alias path → `core.ResolveAlias` returns `ErrAliasNotFound` → `writeCaptureError`
  maps it to **404 "unknown alias"** (`internal/api/capture.go:105-106`);
- target path → `resolveCaptureTarget` / `resolveIssueTarget` return
  "no github repo named …" → 500, but with a message that blames the target.

An operator then debugs the wrong thing. Goal: a discovery failure is reported
as **500** with a message naming the discovery failure, on both capture
endpoints and both resolution paths.

## Goals / non-goals

- Goal: `POST /api/capture/idea` and `POST /api/capture/issue` return 500 with a
  `discover repos: …` message whenever repo discovery fails, before any alias
  or target resolution runs.
- Goal: behaviour on successful discovery is unchanged (404 / 409 / 200 paths).
- Non-goal: the CLI `bridge capture idea|issue` commands
  (`cmd/bridge/capture.go:114,180`) and `nav.go:112`, which have the same
  `_ =` pattern. Out of the issue's scope; noted for a follow-up.
- Non-goal: changing `writeCaptureError` or the `internal/api` package — its
  default branch already maps any non-sentinel error to 500.

## Approaches

1. **Extract the handler construction into `newCaptureHandler(discover, notify)`
   and check the error in each closure** (chosen). The discovery func is
   injected, so a test can pass a failing fake and drive the real handler end
   to end through `ServeHTTP`. Matches the "pass dependencies explicitly"
   rule and the existing `serve_test.go` style of testing wiring helpers
   (`registerInboxRoutes`, `restDeps`).
2. Inline fix inside `runServe` only. Smallest diff, but the closures stay
   untestable without starting the server — fails the TDD requirement.
3. Add a typed `ErrDiscovery` sentinel and map it in `writeCaptureError`.
   Unnecessary: the default branch already yields 500; a new sentinel adds API
   surface for no behavioural gain.

## Design

- New func in `cmd/bridge/serve.go`:
  `func newCaptureHandler(discover func() ([]core.Repo, error), notify func(string, any)) *api.CaptureHandler`
  holding the two existing closures verbatim except for the first line, which
  becomes:

  ```go
  repos, err := discover()
  if err != nil {
      return "", fmt.Errorf("discover repos: %w", err)   // forge.Issue{} in the Issue closure
  }
  ```

- `runServe` calls `newCaptureHandler(reposWithMeta, notify)`.
- Tests in `cmd/bridge/serve_test.go`: a failing `discover` fake; for idea and
  issue, both with `alias` and with `target`/`owner+repo`, assert status 500,
  body contains `discover repos`, and does **not** contain `unknown alias`.

## Left to the builder

Test helper names and table layout.
