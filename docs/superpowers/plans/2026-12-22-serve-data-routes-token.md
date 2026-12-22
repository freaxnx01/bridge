# Serve data routes need the API token — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every `bridge serve` route that can return private-repo data requires a configured `BRIDGE_API_TOKEN` and the bearer, and the cockpit sends it.

**Architecture:** One `guardData` helper (the #501 chain) and one `registerAPIRoutes` function that takes raw handlers and wraps them, so a table test drives the real wiring. The cockpit's reads move to `authedRead`.

**Tech Stack:** Go stdlib `net/http` / `httptest`; Svelte 5, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-22-serve-data-routes-token-design.md` (route inventory and assumptions A1–A8)

## Global Constraints

- The guard chain is `requireTokenConfigured` → `requireBearer` → `requireAllowedOriginIfPresent`. Reuse these three; write no other auth code.
- Without `BRIDGE_API_TOKEN` a data route answers `503`; with it and no bearer, `401`.
- Unchanged: the guards of `/api/pipeline/*` POSTs, `/api/inbox/merge` and `/api/inbox/diff` (the diff keeps **no** Origin check). `/api/events` and `/` stay open.
- No new modules or npm packages. No edits under `.github/workflows/`.
- Anchor edits on code snippets, not line numbers: PR #520 and #414 also edit `cmd/bridge/serve.go`.
- Tests that pin the *open* behaviour are changed on purpose (named per task). Do not delete any other test.
- Task 1 alone leaves the cockpit unable to read; Tasks 1–3 ship in one PR.

## Review Focus

- A route mounted with `apiMux.Handle` directly in `runServe` bypasses the guard, and no test sees it: `runServe` must end up with none.
- A duplicate pattern between `registerAPIRoutes` and `runServe` panics `ServeMux` at startup, which `go test` does not catch.
- No stored token: the page must show a message, not an endless loading state or "Nothing needs you.", and must not open the dialog from a poller.
- Several parallel reads with a rejected token must open one dialog, and a late `401` must not clear a newly saved token.
- After saving the token the visible view fills without waiting for a poll.

---

### Task 1: Guard every data route

**Files:** `cmd/bridge/serve.go`, `cmd/bridge/serve_test.go`

**Interfaces:**
- Consumes: `requireTokenConfigured`, `requireBearer`, `requireAllowedOriginIfPresent`, `requireSameOrigin`, `originAllowlist`, test helpers `okHandler()`, `testAllowlist()`, `diffNoop()`.
- Produces:
  - `func guardData(token string, origins originAllowlist, h http.Handler) http.Handler`
  - `type apiRoutes struct { Overview, Repos, Capture, Tools, Agents, Dispatch, Pipeline http.Handler; Inbox *api.InboxHandler; Diff *api.DiffHandler; Usage *api.UsageHandler }`
  - `func registerAPIRoutes(mux *http.ServeMux, r apiRoutes, token string, origins originAllowlist)`
  - `func registerUsageRoutes(mux *http.ServeMux, h *api.UsageHandler, token string, origins originAllowlist)`

- [ ] **Step 1: Write the failing test.** Append to `cmd/bridge/serve_test.go`. Existing guard tests to mirror: `TestOverviewRoute_GuardedLikeTheDataRoutes`, `TestRequireAllowedOriginIfPresent`, `TestClearRoutes_GuardedLikeEnrich`, `TestInboxRoutes_DiffNeedsTheTokenButNoOrigin`.

```go
// Every data route as runServe registers it, driven through the real
// registration: without a configured token nothing is served (#518).
func TestAPIRoutes_DataRoutesNeedTheToken(t *testing.T) {
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/tools/cross_forge_status"},
		{http.MethodPost, "/api/tools/read_file"},
		{http.MethodGet, "/api/overview"},
		{http.MethodGet, "/api/repos"},
		{http.MethodPost, "/api/repos"},
		{http.MethodGet, "/api/repos/o/r"},
		{http.MethodPost, "/api/capture/issue"},
		{http.MethodPost, "/api/capture/idea"},
		{http.MethodGet, "/api/agents"},
		{http.MethodGet, "/api/pipeline"},
		{http.MethodGet, "/api/inbox"},
		{http.MethodGet, "/api/inbox/o/r/5"},
		{http.MethodGet, "/api/dispatch/history"},
		{http.MethodGet, "/api/dispatch/ticks/x"},
		{http.MethodGet, "/api/usage/weekly"},
	}
	cases := []struct {
		name, token, origin, auth string
		want                      int // 0 means: the guard let it through
	}{
		{"no token configured", "", "", "", http.StatusServiceUnavailable},
		{"no bearer", "secret", "", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "", "Bearer nope", http.StatusUnauthorized},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"bearer", "secret", "", "Bearer secret", 0},
		{"bearer, allowed origin", "secret", "http://localhost:7777", "Bearer secret", 0},
	}
	for _, rt := range routes {
		for _, tc := range cases {
			t.Run(rt.method+" "+rt.path+" "+tc.name, func(t *testing.T) {
				mux := http.NewServeMux()
				registerAPIRoutes(mux, fakeAPIRoutes(), tc.token, testAllowlist())
				req := httptest.NewRequest(rt.method, "http://localhost:7777"+rt.path, strings.NewReader("{}"))
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				if tc.want != 0 {
					if w.Code != tc.want {
						t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
					}
					return
				}
				switch w.Code {
				case http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable:
					t.Fatalf("status = %d, want the guard to let it through (%s)", w.Code, w.Body)
				}
			})
		}
	}
}
```

`fakeAPIRoutes()` returns an `apiRoutes` with `okHandler()` for every `http.Handler` field (`Tools` included), `Inbox` with non-nil `Inbox` and `Detail` funcs returning zero values, `Diff: diffNoop()`, and `Usage` built as in `TestUsageRoutes_MountedAndOpen`.

The issue's acceptance test drives the real REST handler:

```go
// #518: the tool route must refuse before any tool is looked up.
func TestAPIRoutes_CrossForgeStatusWithoutToken_503(t *testing.T) {
	r := fakeAPIRoutes()
	r.Tools = imcp.RESTHandler(imcp.Deps{})
	mux := http.NewServeMux()
	registerAPIRoutes(mux, r, "", testAllowlist())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/tools/cross_forge_status", strings.NewReader("{}")))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (%s)", w.Code, w.Body)
	}
}
```

The pipeline POSTs start paid sessions and keep their stricter guard (an Origin is required), so they get their own table through the real registration:

```go
func TestAPIRoutes_PipelineActionsNeedTokenAndOrigin(t *testing.T) {
	cases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "http://localhost:7777", "Bearer secret", http.StatusServiceUnavailable},
		{"no bearer", "secret", "http://localhost:7777", "", http.StatusUnauthorized},
		{"no origin", "secret", "", "Bearer secret", http.StatusForbidden},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"allowed", "secret", "http://localhost:7777", "Bearer secret", http.StatusOK},
	}
	for _, action := range []string{"refresh", "enrich", "dispatch", "clear-lock", "clear-reenrich"} {
		for _, tc := range cases {
			t.Run(action+" "+tc.name, func(t *testing.T) {
				mux := http.NewServeMux()
				registerAPIRoutes(mux, fakeAPIRoutes(), tc.token, testAllowlist())
				req := httptest.NewRequest(http.MethodPost, "http://localhost:7777/api/pipeline/"+action, nil)
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				if w.Code != tc.want {
					t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
				}
			})
		}
	}
}
```

- [ ] **Step 2: Run** `go test ./cmd/bridge/ -run TestAPIRoutes`. Expected: build failure, `registerAPIRoutes` undefined.

- [ ] **Step 3: Implement in `cmd/bridge/serve.go`.**
  - `guardData` returns the chain; `registerOverviewRoute` uses it.
  - `registerAPIRoutes` mounts: `/api/repos` and `/api/repos/`, `/api/capture/`, `/api/tools/`, `/api/agents`, `/api/dispatch/`, `/api/pipeline` wrapped in `guardData`; the five `/api/pipeline/...` POST patterns with the same raw `r.Pipeline` wrapped in `requireTokenConfigured` → `requireBearer` → `requireSameOrigin` (the `guarded` chain moves here from `runServe`); then calls `registerOverviewRoute`, `registerInboxRoutes`, `registerUsageRoutes`.
  - `registerInboxRoutes`: wrap `/api/inbox` and `/api/inbox/` in `guardData`; leave merge and diff as they are.
  - `registerUsageRoutes`: add `token, origins`, wrap in `guardData`.
  - `runServe`: build raw handlers, move `origins` above the call, call `registerAPIRoutes` once, remove every `apiMux.Handle` and the separate `register*` calls. `Tools` stays `imcp.RESTHandler(restDeps(toolDeps, serveAllowWrites))`.
  - Rewrite the comments that call these routes open or say auth is disabled for them (`restDeps`, `registerInboxRoutes`, `registerUsageRoutes`, the dispatch history).

- [ ] **Step 4: Change the two tests that pin the open behaviour.**
  - `TestInboxRoutes_MergeGuarded_ReadsOpen` → rename to `TestInboxRoutes_MergeAndReadsGuarded`; the subtest "inbox read stays open" becomes "inbox read needs the bearer" and wants `401`.
  - `TestUsageRoutes_MountedAndOpen` → `TestUsageRoutes_MountedAndGuarded`: register with `"secret"` and `testAllowlist()`, send `Authorization: Bearer secret`, keep the body assertions; add that the same request without it is `401` and does not reach the handler.

- [ ] **Step 5: Run** `gofmt -l . && go vet ./... && go test -race ./...`. Expected: no output from `gofmt`, all packages `ok`.

- [ ] **Step 6: Commit** `fix(serve): require the API token on every data route`

### Task 2: Cockpit reads send the bearer

**Files:** `web/src/lib/auth.js`, `web/src/lib/auth.test.js`, `web/src/lib/token.js`, `web/src/lib/api.js`, `web/src/lib/stores/inbox.js`, `web/src/lib/stores/inbox.test.js`, `web/src/lib/stores/pipeline.js`, `web/src/lib/stores/pipeline.test.js`, `web/src/lib/stores/repos.js`, `web/src/lib/stores/repos.test.js`, `web/src/lib/stores/dispatchHistory.js`, `web/src/lib/stores/dispatchHistory.test.js`, `web/src/lib/stores/usage.js`

**Interfaces:**
- Produces:
  - `authedRead(path): Promise<json>` and `TOKEN_NEEDED` in `auth.js`
  - `onTokenSaved(fn): () => void` in `token.js` (returns the unsubscribe; `setToken` calls every listener)

- [ ] **Step 1: Write the failing tests** in `auth.test.js`, mirroring the `authedGet` block and `stores/overview.test.js`:

```js
describe('authedRead', () => {
  // same beforeEach/afterEach and answers() helper as describe('authedGet')
  it('sends the stored bearer', async () => {
    setToken('tok')
    const f = answers(200, { cards: [] })
    await authedRead('/api/inbox')
    expect(f.mock.calls[0][1].headers.Authorization).toBe('Bearer tok')
  })

  it('without a token it does not prompt and says one is needed', async () => {
    answers(401, { error: 'unauthorized' })
    await expect(authedRead('/api/inbox')).rejects.toMatchObject({ status: 401, message: TOKEN_NEEDED })
    expect(get(tokenPrompt)).toBeNull()
  })

  it('passes the server message on a 503', async () => {
    answers(503, { error: 'BRIDGE_API_TOKEN not set' })
    await expect(authedRead('/api/inbox')).rejects.toThrow('BRIDGE_API_TOKEN not set')
  })

  it('a rejected token is cleared and prompts once', async () => {
    setToken('stale')
    answers(401, { error: 'unauthorized' })
    await expect(authedRead('/api/inbox')).rejects.toMatchObject({ status: 401 })
    expect(getToken()).toBeNull()
    expect(get(tokenPrompt)?.rejected).toBe(true)
  })

  it('a late 401 for an old token leaves the new one alone', async () => {
    setToken('old')
    vi.stubGlobal('fetch', vi.fn(async () => {
      setToken('new')
      return { ok: false, status: 401, statusText: 'x', json: async () => ({ error: 'unauthorized' }) }
    }))
    await expect(authedRead('/api/inbox')).rejects.toMatchObject({ status: 401 })
    expect(getToken()).toBe('new')
    expect(get(tokenPrompt)).toBeNull()
  })
})
```

Add to each of `inbox.test.js`, `pipeline.test.js` and `repos.test.js` one test named `reloads when a token is saved` (call `localStorage.clear()` before and after it, so no stored token breaks the `{ headers: {} }` assertions): stub a successful fetch, call `setToken('tok')`, and `await vi.waitFor` that fetch was called with the store's path and `headers.Authorization === 'Bearer tok'`.

- [ ] **Step 2: Run** `cd web && npm test -- --run`. Expected: the new tests FAIL.

- [ ] **Step 3: Implement.**
  - `authedRead`: read `getToken()` once, call `getAuthed(path, token)`. On `401`: with no token set `err.message = TOKEN_NEEDED` (`'API token required: enter it with the 🔑 button'`); with a token, only if `getToken() === token`, `clearToken()` and `requestToken({ rejected: true })`. Rethrow.
  - `token.js`: a listener `Set`; `setToken` notifies after storing (also when storage throws).
  - The five stores call `authedRead` in place of `apiGet`; `inbox.js`, `pipeline.js` and `repos.js` also subscribe `onTokenSaved(load…)` next to their `sseEvent.subscribe`.
  - Delete `get` from `api.js` (no caller left); fix the `authedGet` comment if it mentions it.

- [ ] **Step 4: Update the assertions that pin the old one-argument fetch.** `fetch` is now `fetch(path, { headers })`:
  - `inbox.test.js` and `repos.test.js`: `toHaveBeenCalledWith(path)` becomes `toHaveBeenCalledWith(path, { headers: {} })`.
  - `dispatchHistory.test.js`: same for both URL assertions; `propagates a failed request` gets `json: async () => ({})` on its stub and asserts `.rejects.toMatchObject({ status: 404 })`.

- [ ] **Step 5: Run** `cd web && npm test -- --run`. Expected: all pass.

- [ ] **Step 6: Commit** `fix(webui): send the bearer on every cockpit read`

### Task 3: Token states in the views

**Files:** `web/src/routes/Inbox.svelte`, `web/src/routes/Inbox.test.js`, `web/src/routes/Dispatcher.svelte`, `web/src/routes/Dispatcher.test.js`, `web/src/routes/Stats.svelte`, `web/src/routes/Stats.test.js`, `web/src/lib/components/IssueDetail.svelte`, `web/src/lib/components/IssueDetail.test.js`, `web/src/lib/components/TokenDialog.svelte`

**Interfaces:**
- Consumes: `onTokenSaved(fn)` from `lib/token.js`.

- [ ] **Step 1: Write the failing tests.**
  - `Inbox.test.js`, `shows no empty state when the inbox could not be read`: `renderInbox(null, 'BRIDGE_API_TOKEN not set')`; the message is visible and `queryByText('Nothing needs you.')` is null.
  - `Dispatcher.test.js` and `Stats.test.js`, `reloads when a token is saved`: render, wait for the first load, call `setToken('tok')`, expect a second load (fetch request count / `loadUsage` calls).
  - `IssueDetail.test.js`, `reloads when a token is saved`: first fetch answers `401`, call `setToken('tok')`, the next answers the detail; expect the runs to show and "Could not load issue." to be gone.

- [ ] **Step 2: Run** `cd web && npm test -- --run`. Expected: the new tests FAIL.

- [ ] **Step 3: Implement.**
  - `Inbox.svelte`: render the two card sections only when `loadError` is null (an `{:else if !loadError}` after the `hiddenByFilter` branch); the error line, comment warnings and the detail panel stay.
  - `Dispatcher.svelte`, `Stats.svelte`: `onMount` also returns `onTokenSaved(refresh)`.
  - `IssueDetail.svelte`: a `$state` counter bumped by `onTokenSaved`, read inside the loading `$effect` so it reruns.
  - `TokenDialog.svelte`: "Needed for actions." becomes "Needed to read and act.".

- [ ] **Step 4: Run** `cd web && npm test -- --run && npm run build`. Expected: all pass, build succeeds (`internal/web/dist` holds only a tracked placeholder; do not commit build output).

- [ ] **Step 5: Commit** `fix(webui): show the token state and reload after saving a token`

### Task 4: State the rule in the docs

**Files:** `docs/cockpit.md`, `docs/mcp-cheatsheet.md`, `CHANGELOG.md`, `internal/api/usage.go`, `internal/cockpit/merge.go`

- [ ] **Step 1: `docs/cockpit.md`.**
  - `## Auth` opens with the rule, verbatim: "Every HTTP route that can return private-repo data requires `BRIDGE_API_TOKEN` as `Authorization: Bearer <token>`. If the token is unset, those routes answer `503`. Only the page itself and `/api/events` (event names, no data) are open." List the routes from the spec's inventory.
  - Replace the statements that reads are open: the `## API` intro, `GET /api/inbox`, the inbox detail, the `files` paragraph ("this endpoint is open"), the rate-limit bullet, "This is the only token-guarded `GET`", the usage bullet, and "Reads are therefore LAN-open". Keep the reason the diff has no Origin check.
- [ ] **Step 2: `docs/mcp-cheatsheet.md`** REST section: the bearer is mandatory; without `BRIDGE_API_TOKEN` `/api/tools/` answers `503`. Replace the sentence that `requireBearer` disables auth.
- [ ] **Step 3: `CHANGELOG.md`**, `[Unreleased]` → `### Security`: one entry naming the routes, the `503`, that callers must now send the bearer, and that `POST /api/repos` and `/api/capture/*` are covered (#518).
- [ ] **Step 4:** Update the "open" wording in the `UsageHandler` comment (`internal/api/usage.go`) and the `withoutPatches` comment (`internal/cockpit/merge.go`): the inbox payload still carries no source code.
- [ ] **Step 5: Run** `rg -n -i 'stays? open|open like|is open|LAN-open|reads are' docs/cockpit.md cmd/bridge/serve.go internal/api internal/cockpit/merge.go` and check that no remaining hit describes a guarded route as open. Then `go test ./...`.
- [ ] **Step 6: Commit** `docs(serve): state that data routes need the API token`
