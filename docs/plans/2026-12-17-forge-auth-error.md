# Forge auth failures as an explicit "token rejected" message — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A 401 (or non-rate-limit 403) from any forge surfaces in `bridge nav` and `bridge list --remote` as `<forge>/<owner>: token rejected by <host> (<status> <message>) — check the token in <dir>/.envrc`, distinct from an offline failure.

**Architecture:** The four forge clients' `get()` helpers classify credential rejections into a typed `*forge.AuthError`. `remote.Refresh` wraps every per-target failure in `*remote.TargetError` (forge, owner, `.envrc` dir) and returns them all via `errors.Join`. nav finds auth members with `forge.AuthFailures` and renders the first one in the Repos panel title; the CLI already prints the error.

**Tech Stack:** Go, stdlib `net/http`/`errors`, Bubble Tea + Lip Gloss, stdlib `testing` with `httptest`. No new dependencies.

**Spec:** [`docs/specs/2026-12-17-forge-auth-error-design.md`](../specs/2026-12-17-forge-auth-error-design.md)

## Global Constraints

- **No new Go modules.** No `testify`/`mockery`/`gomock`; `httptest` servers and hand-rolled fakes only.
- **Do not modify existing tests.** Before changing any `get()` error text, `grep -rn` the `*_test.go` files for the old `"<forge> <path>: <status>"` wording; none matched at planning time — if one does now, stop and report.
- **Never put the token in any error text.** `authError` does not take the token as an input.
- `AuthError.Error()` format: `<forge> token rejected by <host> (<status> <message>)`; `Message` truncated to 200 runes.
- `TargetError.Error()` auth format: `<forge>/<owner>: token rejected by <host> (<status> <message>) — check the token in <dir>/.envrc`; non-auth: `<forge>/<owner>: <err>`; empty owner → label is `<forge>` alone.
- 401 → auth always. 403 → auth unless `X-RateLimit-Remaining: 0` or the message contains "rate limit" (reuse `isRateLimitMessage`, `internal/forge/github.go:757`). Every other status → not auth.
- Only the `get()` helpers change in the forge clients. Do **not** touch `GithubClient.ListRepos` (owned by #193's plan) or any other request path.
- nav: the auth notice goes in the Repos panel **title**, never `m.status` (`internal/nav/update.go:54-59`; #287 owns `m.status`). Existing non-auth title texts stay byte-identical.
- Frame height must not change with a notice (#256/#258).
- Table-driven tests with `t.Run`; names `TestFunc_StateUnderTest_ExpectedBehavior`.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `golangci-lint run` clean, `go test -race ./...` green.

## Review Focus

- **GitHub rate-limit 403 misread as a dead token** — would send the user to rotate a working PAT. Rows in Task 1's classifier table (message and header variants).
- **An auth failure masked by an earlier transport failure** — `Refresh` must report both. Task 3 test with one unreachable and one 401 target.
- **Stale auth notice after the token is fixed** — a successful `remoteMsg` and `r`/`ctrl+r` must clear it. Task 4 rows.
- **Partial results hiding the auth reason** — `loadPartial` must show the auth notice too. Task 4 row.
- **A long message/path wrapping the title** and growing the frame. Task 4 height test with a 300-char notice. Assert on text and line counts, never ANSI (tests have no colour profile, `internal/nav/view_test.go:341`).

---

### Task 1: `forge.AuthError`, classifier, and `AuthFailures`

**Files:** `internal/forge/auth.go`, `internal/forge/auth_test.go`

**Interfaces:**
- Consumes: `apiMessage(body []byte) string` (`internal/forge/client.go:36`), `isRateLimitMessage(body []byte) bool` (`internal/forge/github.go:757`).
- Produces (package `forge`):
  - `type AuthError struct { Forge, Host string; Status int; Message string }` with `func (e *AuthError) Error() string`.
  - `func authError(forgeName, baseURL string, status int, header http.Header, body []byte) error` — returns `*AuthError` or `nil` (untyped nil, so `err != nil` checks work).
  - `func AuthFailures(err error) []error` — flattens one `errors.Join` level (`interface{ Unwrap() []error }`), returns the members for which `errors.As(member, new(*AuthError))` holds; `nil` for nil/no match.

- [ ] **Step 1: Write the failing tests** in `internal/forge/auth_test.go`

`TestAuthError_StatusAndBody_ClassifiesCredentialRejection` — table, `baseURL = "https://api.github.com"`:

| name | status | header | body | want auth |
|---|---|---|---|---|
| 401 bad credentials | 401 | — | `{"message":"Bad credentials"}` | yes, Message `"Bad credentials"` |
| 403 missing scope | 403 | — | `{"message":"Resource not accessible by personal access token"}` | yes |
| 403 rate limit message | 403 | — | `{"message":"API rate limit exceeded for user"}` | no |
| 403 rate limit header | 403 | `X-RateLimit-Remaining: 0` | `{"message":"forbidden"}` | no |
| 429 | 429 | — | `{}` | no |
| 404 | 404 | — | `{"message":"Not Found"}` | no |
| 500 | 500 | — | `oops` | no |

For "yes" rows also assert `Forge == "github"`, `Host == "api.github.com"`, `Status` matches.

`TestAuthError_Host_FromBaseURL` — `"https://git.home.freaxnx01.ch"` → `"git.home.freaxnx01.ch"`; `"https://dev.azure.com/contoso"` → `"dev.azure.com"`.

`TestAuthError_Error_NamesForgeHostStatusMessage` — `(&AuthError{Forge:"forgejo", Host:"git.home.freaxnx01.ch", Status:401, Message:"user does not exist [uid: 0, name: ]"}).Error()` equals `forgejo token rejected by git.home.freaxnx01.ch (401 user does not exist [uid: 0, name: ])`.

`TestAuthError_LongBody_MessageTruncatedTo200Runes` — 401 with a 1000-char non-JSON body → `utf8.RuneCountInString(Message) <= 200`.

`TestAuthFailures_JoinedErrors_ReturnsOnlyAuthMembers` — table: `nil` → len 0; `errors.New("x")` → 0; `fmt.Errorf("t: %w", &AuthError{...})` → 1; `errors.Join(errors.New("dial"), fmt.Errorf("t: %w", &AuthError{...}))` → 1 and that member's `Error()` starts with `"t: "`.

- [ ] **Step 2: Run** `go test ./internal/forge -run 'TestAuthError|TestAuthFailures'` — expected FAIL (undefined).

- [ ] **Step 3: Implement** the three items in `internal/forge/auth.go`. Host via `url.Parse(baseURL)`, falling back to `baseURL` when `Host` is empty. Header check: `header.Get("X-RateLimit-Remaining") == "0"`.

- [ ] **Step 4: Run** `go test ./internal/forge` — PASS.

- [ ] **Step 5: Commit** `feat(forge): classify credential rejections as AuthError (#194)`.

### Task 2: Wire `authError` into the four `get()` helpers

**Files:** `internal/forge/github.go`, `internal/forge/gitlab.go`, `internal/forge/forgejo.go`, `internal/forge/ado.go`, `internal/forge/auth_get_test.go`

**Interfaces:**
- Consumes: `authError` from Task 1.
- Produces: every `get()` returns `*AuthError` on a credential rejection; all other behaviour unchanged.

- [ ] **Step 1: Write the failing test** in `internal/forge/auth_get_test.go` (new file — keeps clear of `github_test.go`, which #193 edits)

`TestGet_Unauthorized_ReturnsAuthError` — table over the four clients, each row an `httptest.Server` answering every request with `401` + `{"message":"Bad credentials"}`, and a constructor:
- `NewGithubClient("tok", srv.URL).ListRepos(ctx, "acme")`
- `NewGitlabClient("tok", srv.URL).ListRepos(ctx, "acme")`
- `NewForgejoClient("tok", srv.URL).ListRepos(ctx, "acme")`
- `NewADOClient("tok", srv.URL).ListRepos(ctx, "")`

Assert `errors.As(err, &ae)`, `ae.Forge` is `github`/`gitlab`/`forgejo`/`ado`, `ae.Host == strings.TrimPrefix(srv.URL, "http://")`, `ae.Status == 401`, and `!strings.Contains(err.Error(), "tok")`.

`TestGet_ServerError_IsNotAuthError` — same four clients against a `500` server: `err != nil` and `errors.As(err, &ae)` is false.

- [ ] **Step 2: Run** `go test ./internal/forge -run TestGet_` — FAIL.

- [ ] **Step 3: Implement.** In each `get()` (`github.go:36`, `gitlab.go:28`, `forgejo.go:45`, `ado.go:29`), inside the `resp.StatusCode >= 400` branch after reading the body: `if aerr := authError("<forge>", <c.baseURL | c.orgURL>, resp.StatusCode, resp.Header, body); aerr != nil { return aerr }`, then the existing `fmt.Errorf` unchanged.

- [ ] **Step 4: Run** `go test -race ./internal/forge` — PASS (existing tests untouched).

- [ ] **Step 5: Commit** `feat(forge): return AuthError from get() on 401/403 (#194)`.

### Task 3: `remote.TargetError` and joined refresh errors

**Files:** `internal/remote/remote.go`, `internal/remote/target_error_test.go`

**Interfaces:**
- Consumes: `forge.AuthError` (Task 1), `get()` behaviour (Task 2).
- Produces (package `remote`):
  - `type TargetError struct { Forge, Owner, Dir string; Err error }` with `Error() string` and `Unwrap() error`.
  - `Refresh` returns `errors.Join` of one `*TargetError` per failing target (nil when none). Signature unchanged.

- [ ] **Step 1: Write the failing tests** in `internal/remote/target_error_test.go`

`TestTargetError_Error_FormatsByCause` — table:
- auth: `&TargetError{Forge:"github", Owner:"freaxnx01", Dir:"/r/github/freaxnx01", Err: fmt.Errorf("list: %w", &forge.AuthError{Forge:"github", Host:"api.github.com", Status:401, Message:"Bad credentials"})}` → `github/freaxnx01: token rejected by api.github.com (401 Bad credentials) — check the token in /r/github/freaxnx01/.envrc`
- non-auth: `Err: errors.New("dial tcp: timeout")` → `github/freaxnx01: dial tcp: timeout`
- ADO auth, `Owner:""`, `Dir:"/r/ado"` → starts with `ado: token rejected by`
- `errors.As(te, new(*forge.AuthError))` true for the auth row.

`TestRefresh_OneTargetUnauthorized_ReturnsOthersAndNamesEnvrc` — `root := t.TempDir()`; `mustMkdirEnvrc` for `github/acme` and `git-forgejo`; a GitHub `httptest` server returning 401 `{"message":"Bad credentials"}`; a Forgejo server returning one repo on page 1 and `[]` on page 2. `t.Setenv` `GH_TOKEN`, `FORGEJO_TOKEN`, `BRIDGE_GITHUB_API`, `BRIDGE_FORGEJO_API` (process-env fallback, as `TestRefresh_NoToken_WritesCacheNoNetwork` relies on). Assert: 1 repo returned; `err.Error()` contains `github/acme`, `token rejected`, `401`, and `filepath.Join(root, "github", "acme", ".envrc")`; `len(forge.AuthFailures(err)) == 1`.

`TestRefresh_TransportAndAuthFailures_ReportsBoth` — same layout, Forgejo API pointed at a closed server (`srv.Close()` before Refresh), GitHub at a 401 server. Assert `err.Error()` contains both `forgejo/freax` and `github/acme: token rejected`.

- [ ] **Step 2: Run** `go test ./internal/remote -run 'TestTargetError|TestRefresh_OneTarget|TestRefresh_Transport'` — FAIL.

- [ ] **Step 3: Implement.** `TargetError.Error()` uses `errors.As(e.Err, &ae)` to choose the format; `filepath.Join(e.Dir, ".envrc")` for the path. In `Refresh` (`remote.go:46-55`) replace `firstErr` with `var errs []error`, append `&TargetError{Forge: t.Forge, Owner: t.Owner, Dir: t.Dir, Err: err}`, return `errors.Join(errs...)`. Update the `Refresh` doc comment ("every per-target error is returned, joined").

- [ ] **Step 4: Run** `go test -race ./internal/remote ./cmd/...` — PASS.

- [ ] **Step 5: Commit** `feat(remote): report every target failure with forge, owner and .envrc (#194)`.

### Task 4: nav Repos title names the rejected token

**Files:** `internal/nav/model.go`, `internal/nav/update.go`, `internal/nav/view.go`, `internal/nav/remote_auth_test.go`

**Interfaces:**
- Consumes: `forge.AuthFailures` (Task 1); `remoteErrMsg.err` now carrying joined `TargetError`s (Task 3).
- Produces: `Model.remoteAuth string`; `func authNotice(err error) string` in `update.go` (first auth member's `Error()`, plus ` (+N more)` for N further members; `""` when none).

- [ ] **Step 1: Write the failing tests** in `internal/nav/remote_auth_test.go`

Helper: `authErr := fmt.Errorf("github/acme: %w", &forge.AuthError{Forge:"github", Host:"api.github.com", Status:401, Message:"Bad credentials"})`.

`TestUpdate_RemoteAuth_SetAndCleared` — table, each from `initialModel(Config{})`:

| row | setup | msg | want `remoteAuth` |
|---|---|---|---|
| total failure | — | `remoteErrMsg{err: authErr}` | contains `github/acme` |
| partial | — | `remoteErrMsg{err: authErr, rows: []repoRow{{label:"x"}}}` | contains `github/acme`, `remoteState == loadPartial` |
| two auth failures | — | `remoteErrMsg{err: errors.Join(authErr, authErr)}` | ends with `(+1 more)` |
| non-auth | — | `remoteErrMsg{err: errFake}` | `""` |
| success clears | `remoteAuth = "old"` | `remoteMsg{}` | `""` |
| r clears | `remoteAuth="old"`, `pickerFocus = focusList`, `remoteRepos = []repoRow{{label:"a"}}` | `tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")}` | `""` |
| ctrl+r clears | `remoteAuth="old"` | `tea.KeyMsg{Type: tea.KeyCtrlR}` | `""` |

`TestViewPicker_RemoteAuth_TitleNamesToken` — width 120, height 40; after `remoteErrMsg{err: authErr}` the `View()` contains `token rejected` and does **not** contain `remote unavailable`; after `remoteErrMsg{err: errFake}` it contains `remote unavailable (cached rows shown)`; partial non-auth still contains `some remotes unavailable (partial results shown)`.

`TestViewPicker_RemoteAuth_LongNoticeKeepsFrameHeight` — `m.remoteState = loadErr`, `m.remoteAuth = strings.Repeat("x", 300)`; `strings.Count(View(), "\n")` equals the same model with `remoteAuth = ""`.

- [ ] **Step 2: Run** `go test ./internal/nav -run 'RemoteAuth'` — FAIL.

- [ ] **Step 3: Implement.**
  - `model.go`: add `remoteAuth string` next to `remoteState`.
  - `update.go`: in `remoteErrMsg` set `m.remoteAuth = authNotice(msg.err)` before branching (`update.go:43`); in `remoteMsg` set `m.remoteAuth = ""` (`update.go:36`); at both `m.remoteState = loadPending` refresh sites (`update.go:480`, `:649`) also clear it. Keep the existing comment at `update.go:54-59`.
  - `view.go:261-267`: for `loadErr` and `loadPartial`, when `m.remoteAuth != ""` use `"Repos   " + stWarn.Render(trunc(m.remoteAuth, max(w-16, 10)))`; otherwise the current strings unchanged.

- [ ] **Step 4: Run** `go test -race ./internal/nav` — PASS, including the existing `TestUpdate_RemoteErrMsg_*` tests.

- [ ] **Step 5: Commit** `feat(nav): name the rejected forge token in the Repos title (#194)`.

### Task 5: Changelog and full verification

**Files:** `CHANGELOG.md`

**Interfaces:**
- Consumes: Tasks 1–4.
- Produces: nothing new.

- [ ] **Step 1:** Under `## [Unreleased]` → `### Added`, add: ``- `bridge nav` / `bridge list --remote`: a forge token the API rejects (401, or a 403 that is not a rate limit) is reported as `<forge>/<owner>: token rejected by <host> (…) — check the token in <dir>/.envrc` instead of a generic "remote unavailable"; every failing forge is reported, not only the first (#194).``

- [ ] **Step 2: Verify** — `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`, `go test -race ./...` all clean/green. `bridge list --remote` needs no code change: `cmd/bridge/list.go:68-70` prints the joined error with `%v`.

- [ ] **Step 3: Commit** `docs(changelog): note explicit forge auth failures (#194)`.
