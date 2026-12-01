# bridge-mcp: re-resolve a cached forge token after a 401 — design

Issue: [#350](https://github.com/freaxnx01/bridge/issues/350). Status: approved 2026-12-01 (headless enrich).

## Problem

`newCachingClientResolver` (`cmd/bridge/mcp.go:393`) caches each forge client, and
with it the token it was built with, for the life of the process. After a PAT
rotation the cached client keeps sending the old token, so every tool call fails
with `401 Bad credentials` until `systemctl --user restart bridge-mcp.service`.
The same holds for the Forgejo token. `buildMCPDeps` (`cmd/bridge/mcp.go:283`) is
shared with the REST `/api/tools/` surface of `bridge serve`, so both surfaces are
affected.

## Decision (confirmed)

"Evict + retry on 401": on a 401, drop the stale token, re-resolve it and retry the
call once. It heals the moment a rotation happens, with no periodic cost. No TTL.
It applies to the GitHub and Forgejo tokens alike.

## Design

The retry lives in the HTTP layer of the forge clients, not in the tool handlers.

- New `internal/forge/refresh.go`: an `http.RoundTripper` (`refreshTransport`) that
  owns the `Authorization` header of its client. It sends each request with its
  current token. On a `401` it asks a `TokenRefresher` for a fresh token; if that
  yields a different non-empty token, it swaps it in and replays the request exactly
  once (body via `Request.GetBody`). Any other outcome returns the original 401.
- `(*GithubClient).WithTokenRefresh(TokenRefresher)` and
  `(*ForgejoClient).WithTokenRefresh(TokenRefresher)` install the transport
  (schemes `Bearer` and `token` respectively). A `nil` refresher or an empty token
  is a no-op.
- `cmd/bridge/mcp.go` wires it: `clientForMCP` passes a refresher that re-runs the
  same direnv resolution (`remote.GitHubToken(roots, owner)` /
  `remote.ForgejoToken(roots)`). A small seam (`forgeTokenLookup`) lets a test inject
  fake lookups. The cache stays as it is, so the per-call direnv cost is still paid
  once per target; only a 401 re-pays it.

Why the transport and not a wrapper around the cached `ForgeReader`: tool handlers
discover capabilities by type-asserting the client (`internal/mcp/tools.go:22-125`);
a wrapper would have to re-implement every capability interface or silently hide
them. Why not a per-handler retry: `d.ClientFor` is called from about 20 sites
(`internal/mcp/tools_read.go`, `tools_write.go`, `tools_prs.go`, `milestone.go`).
The transport sees every request of every method with one change.

### Behaviour details

- Only `401` triggers a refresh. `403` is deliberately excluded: GitHub uses it for
  rate limits (`internal/forge/github.go:785`) and for missing scopes, where a new
  token would not help.
- At most one retry per request. If the retry is also 401, that response goes back
  to the caller unchanged.
- If the refresher returns the same token, nothing, or `ok=false` (direnv
  unavailable), the original 401 goes back and nothing is retried.
- Concurrent 401s: refreshes are serialized; a request whose failed token is no
  longer the current one just retries with the current token without a second
  re-resolve.
- Every later request uses the refreshed token with no extra round trip.
- Tokens are never logged. The refresher in `cmd/` logs only forge name and owner.

## Out of scope

- A TTL (explicitly rejected).
- Re-resolving an unconfigured target: a nil result is still cached for the process
  lifetime.
- GitLab and Azure DevOps clients: `clientForMCP` does not build them.

## Testing

Hand-rolled fakes and `httptest` only, no testify. `internal/forge/refresh_test.go`
covers the transport and both clients (retry, body replay, single retry, same
token, unavailable refresher, non-401, concurrency under `-race`, later requests).
`cmd/bridge/mcp_test.go` covers the wiring through `clientForMCPWith` with fake
lookups against an `httptest` server.
