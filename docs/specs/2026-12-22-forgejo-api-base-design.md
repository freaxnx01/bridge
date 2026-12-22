# Forgejo: no default API base, token and base resolved as a pair — Design

Issue: #204 · Status: approved (headless `/enrich --quick`) · Date: 2026-12-22

## Intent

A self-hosted Forgejo token must never reach a host the user did not configure.
Today `forge.NewForgejoClient` replaces an empty base URL with
`https://codeberg.org` (`internal/forge/forgejo.go:22-27`), and several callers
pair a direnv-sourced token with `os.Getenv("BRIDGE_FORGEJO_API")`.

## Reproduction (origin/main `63666bc`)

A temporary test put `FORGEJO_TOKEN` and `BRIDGE_FORGEJO_API` in a
`git-forgejo/.envrc` only, blanked both in the process env, and replaced
`http.DefaultTransport` with a recorder (nothing left the machine). Recorded:

| Path | Request | `Authorization` |
|---|---|---|
| `issueCreatorFor` (`cmd/bridge/capture.go:89-93`) | `https://codeberg.org/api/v1/repos/freax/x/issues` | the `.envrc` token |
| `clientForMCP` (`cmd/bridge/mcp.go:399-404`) | `https://codeberg.org/api/v1/…/issues?…` | the `.envrc` token |
| `clientFor` with the token in env, no base (`cmd/bridge/issues.go:90-92`) | `https://codeberg.org/api/v1/…/issues?…` | the env token |

Other sites on the same commit:

- `internal/remote/remote.go:328-334` (`fetchTargetRepos`) pairs correctly when
  `.envrc` has the base, and falls to codeberg.org when nothing has it.
- `cmd/bridge/create.go:65-81,129-132` already fails fast on an empty base, but
  falls back to the process env for token and base separately.
- `cmd/bridge/serve.go` has no constructor call any more (the issue cites
  `:115`). It reaches Forgejo through `clientFor` and `issueCreatorFor`.

## Goals

- No Forgejo request is sent when the API base is empty. The command fails with
  an error that names `BRIDGE_FORGEJO_API`.
- Token and base come from one resolution of one direnv scope.
- A rotated token is never sent to a base it was not resolved with.

## Non-goals

- The GitHub (`api.github.com`) and GitLab (`gitlab.com`) defaults.
- Migrating `clientFor` callers to direnv resolution (#324 covers the overview).
- A new client resolver. #324 reuses `clientForMCP`, so this fix reaches it.

## Anti-goals

- A missing base that shows up as "no client" or as an empty list.
- Breaking the `bridge-mcp` service, which sets `BRIDGE_FORGEJO_API` in its
  `EnvironmentFile` and takes the token from `.envrc`.

## Approaches

1. **Guard in the client, paired resolver in `internal/remote` (chosen).** The
   constructor keeps its signature and every request goes through one builder
   that refuses an empty base. `remote.ForgejoEnv` returns the pair. The guard
   covers callers nobody remembered.
2. **Constructor returns an error.** Stronger typing, but it changes ~40 call
   sites, most of them tests, and `clientFor` would still have to turn the error
   into something visible.
3. **Callers return no client when the base is empty** (what open PR #356 does).
   Nothing is sent, but the user sees "not configured" or an empty list, and the
   codeberg.org default stays in place for the next caller.

## Design

- `internal/forge`: remove the default. Add exported `ErrNoForgejoAPI`. All
  requests are built by one `newRequest` method that returns it for an empty
  base.
- `internal/remote`:
  - `ForgejoEnv(dir) (token, api string)`: both from one `direnv exec` of
    `dir`. `direnv exec` passes the process env through, so a base set on the
    service still resolves. If the scope yields no token, both come from the
    process env.
  - `ForgejoCredentials(roots) (token, api string, ok bool)`: the first
    `git-forgejo` scope with a token decides. A base is never borrowed from
    another root. It replaces `ForgejoToken`.
- `cmd/bridge`:
  - `clientForMCPWith`: with a token and no base it still returns a client, so
    each call reports `ErrNoForgejoAPI`. The 401 refresher returns `ok=false`
    when the re-resolved base differs from the client's.
  - `issueCreatorFor`: returns `forge.ErrNoForgejoAPI` up front.
  - `forgejoTargetDir` (`create`): uses `remote.ForgejoEnv`.
  - `clientFor`: unchanged. Both values come from the process env, and the
    client guard handles the empty base.

## Left to the builder

- The exact error wording, as long as it names `BRIDGE_FORGEJO_API`.

## Assumptions

- **A1** [confirmed] Question: what happens when the Forgejo API base is missing? Answer: "Fail fast, kein Default" (remove the codeberg.org default entirely; a missing base aborts with a clear error; no token may ever reach a foreign host).
- **A2** [med] Token and base come from one `direnv exec` scope, which passes the process env through; `.envrc` wins. Rejected: PR #356's env-wins order. `internal/remote/remote.go:295-306`.
- **A3** [med] Only the Forgejo default is removed; GitHub and GitLab defaults stay, though a self-hosted GitLab token would reach `gitlab.com` (`internal/forge/gitlab.go:20-27`). Rejected: widening to all forges.
- **A4** [med] `clientFor` stays env-only (`cmd/bridge/issues.go:80-96`): with no token in env, `bridge issues` and nav skip Forgejo silently. This narrows original AC 2; no token is found, so none can leak. Rejected: migrating to direnv.
- **A5** [med] "Abort" means the Forgejo operation: multi-forge commands keep other results and return the error (`cmd/bridge/issues.go:55-75`). Rejected: discarding all.
- **A6** [high] With a token and no base, the MCP resolver returns a client whose calls fail with the named error. Rejected: no client (PR #356), which reads as "not configured".

Depends on #324.
