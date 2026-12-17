# Forge auth failures surface as an explicit "token rejected" message — Design

Issue: [#194](https://github.com/freaxnx01/bridge/issues/194)

## Problem

When a forge token is expired, revoked or lacks scope, a remote refresh in
`bridge nav` (`r` / `ctrl+r`) fails exactly like being offline:

- The forge clients' `get()` helpers turn every status ≥ 400 into an untyped
  `fmt.Errorf("<forge> <path>: <status>: <body>")`
  (`internal/forge/github.go:50-53`, `gitlab.go:41-44`, `forgejo.go:51-54`,
  `ado.go:44-47`). Nothing downstream can tell a 401 from a 500 or a dial error.
- `remote.Refresh` keeps only the **first** per-target error
  (`internal/remote/remote.go:46-55`), so an auth failure on a later target is
  masked by an earlier transport failure, and the error does not say which
  owner or which `.envrc` it came from.
- nav ignores `remoteErrMsg.err` entirely (`internal/nav/update.go:43-61`); the
  Repos panel title shows a fixed `remote unavailable (cached rows shown)` or
  `some remotes unavailable (partial results shown)` (`internal/nav/view.go:261-267`).

The owner hit this twice: an expired GitHub PAT (`401 Bad credentials`) that
silently hid newly created repos, and a stale `FORGEJO_TOKEN`
(`401 user does not exist [uid: 0, name: ]`) that was misdiagnosed as a
wrong-host problem.

## Goal

An auth failure names the forge, the owner, the API host, the status, and the
`.envrc` holding the token — in nav and in `bridge list --remote` — and is
visibly different from an offline/transport failure.

## Design

### 1. Forge layer — `forge.AuthError`

New file `internal/forge/auth.go`:

```go
// AuthError is a forge rejecting the request's credentials: 401, or a 403 that
// is not a rate limit. Host is the API host the token was sent to.
type AuthError struct {
	Forge   string // "github" | "gitlab" | "forgejo" | "ado"
	Host    string // e.g. "api.github.com", "git.home.freaxnx01.ch"
	Status  int
	Message string // the forge's own message, trimmed, ≤ 200 runes
}

func (e *AuthError) Error() string // "<forge> token rejected by <host> (<status> <message>)"

// authError returns an *AuthError when status/header/body describe a
// credential rejection, nil otherwise.
func authError(forgeName, baseURL string, status int, header http.Header, body []byte) error

// AuthFailures returns the members of err (flattening one errors.Join level)
// that wrap an *AuthError. nil/no match → nil.
func AuthFailures(err error) []error
```

Classification (`authError`):

| status | condition | result |
|---|---|---|
| 401 | always | `*AuthError` |
| 403 | `X-RateLimit-Remaining: 0` header, or message contains "rate limit" (`isRateLimitMessage`, `github.go:757`) | `nil` (not auth) |
| 403 | otherwise (missing scope, SSO, Forgejo scope refusal) | `*AuthError` |
| anything else | — | `nil` |

`Host` is `url.Parse(baseURL).Host`, falling back to `baseURL` when that is
empty. `Message` is `apiMessage(body)` (`client.go:36`) truncated to 200 runes so
a proxy's HTML page cannot flood the title. The token never appears: it is not
an input.

Each client's `get()` calls `authError(...)` before its existing generic error
and returns it when non-nil:

- `github.go:36` `GithubClient.get` — `forgeName "github"`, `c.baseURL`
- `gitlab.go:28` `GitlabClient.get` — `"gitlab"`, `c.baseURL`
- `forgejo.go:45` `ForgejoClient.get` — `"forgejo"`, `c.baseURL`
- `ado.go:29` `ADOClient.get` — `"ado"`, `c.orgURL`

Only `get()` changes. Other request paths (`doGet` callers like `GetFile`,
`post`, pulls) keep their own status handling.

### 2. Remote layer — `remote.TargetError` and joined errors

```go
// TargetError is one discovered forge target's refresh failure.
type TargetError struct {
	Forge, Owner, Dir string
	Err               error
}
func (e *TargetError) Error() string
func (e *TargetError) Unwrap() error { return e.Err }
```

`Error()`:

- `Err` wraps `*forge.AuthError` →
  `github/freaxnx01: token rejected by api.github.com (401 Bad credentials) — check the token in /home/u/repos/github/freaxnx01/.envrc`
- otherwise → `github/freaxnx01: <Err>`
- empty `Owner` (ADO) → label is just `ado`.

`Refresh` wraps each failing target's error in `*TargetError` and returns
`errors.Join(errs...)` (nil when none failed) instead of `firstErr`. The repos
contract is unchanged: successful targets' repos are still returned alongside.

### 3. nav — the Repos panel title says which token

- `Model` gets `remoteAuth string` (`internal/nav/model.go`).
- `remoteErrMsg` (both the partial and the total branch) sets
  `m.remoteAuth = authNotice(msg.err)`: the first `forge.AuthFailures` member's
  `Error()`, plus ` (+N more)` when there are several; `""` when none.
- `remoteMsg` and both refresh keys (`r` at `update.go:649`, `ctrl+r` at
  `update.go:480`) clear it, so a fixed token stops showing the warning.
- `viewPicker` (`view.go:261-267`): when `remoteState` is `loadErr` or
  `loadPartial` and `remoteAuth != ""`, the title is
  `"Repos   " + stWarn.Render(trunc(m.remoteAuth, max(w-16, 10)))`; otherwise the
  existing texts are unchanged. The title stays on one line so the frame height
  does not change (#256/#258).
- Nothing goes through `m.status` (see A1).

### 4. CLI — `bridge list --remote`

No code change: `cmd/bridge/list.go:68-70` already prints the returned error with
`%v`, so the `TargetError` text reaches stderr, one line per failing target.

## Acceptance Criteria

- A forge `get()` answering 401 returns an error for which `errors.As(err, *forge.AuthError)` holds, with the right `Forge`, `Host` and `Status` — for GitHub, GitLab, Forgejo and ADO.
- A GitHub 403 whose message mentions a rate limit, or with `X-RateLimit-Remaining: 0`, is **not** an `*AuthError`; any other 403 is.
- 404, 429 and 5xx responses are not `*AuthError`.
- `AuthError.Error()` names forge, host, status and the forge's message, and never contains the token.
- `remote.Refresh` with one target answering 401 and another succeeding returns the successful repos and an error whose text names `<forge>/<owner>`, the API host, `401`, and the target's `.envrc` path.
- `remote.Refresh` with a transport failure on one target and a 401 on another reports both (the auth failure is not masked).
- In nav, a `remoteErrMsg` carrying an auth failure renders a Repos title containing `token rejected` and the owner, for both total failure and partial results; a non-auth error keeps the existing `remote unavailable (cached rows shown)` / `some remotes unavailable (partial results shown)` texts.
- A later successful `remoteMsg`, or pressing `r` / `ctrl+r`, clears the auth notice.
- The picker frame height with an auth notice equals the height without one.
- `bridge list --remote` prints the auth message on stderr (via the existing warning line).
- `gofmt -l .` empty, `go vet ./...`, `golangci-lint run` clean, `go test -race ./...` green.

## Out of scope

- The GitHub `ListRepos` pagination loop (#193).
- A target whose token variable is empty is still skipped silently
  (`remote.go` `fetchTargetRepos` returns `nil, nil`) — a separate discovery.
- `Refresh` writing the cache with only the successful targets' repos
  (`remote.go:58`), which drops a failed forge's repos from `remote.list`.
- Status-line severity (#287).
