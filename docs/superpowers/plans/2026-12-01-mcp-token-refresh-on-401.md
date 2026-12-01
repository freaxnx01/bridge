# bridge-mcp token refresh on 401 Implementation Plan

> For agentic workers: implement task by task, in order. Steps use checkbox syntax.

**Goal:** After a PAT rotation, `bridge-mcp` (and the REST `/api/tools/` surface) recovers on the next call: a 401 makes the forge client re-resolve its token and retry once, with no restart and no TTL.

**Architecture:** An `http.RoundTripper` in `internal/forge` owns the `Authorization` header, swaps in a re-resolved token on a 401 and replays the request once. `GithubClient` and `ForgejoClient` get a `WithTokenRefresh` option. `cmd/bridge/mcp.go` only wires the refresher to the existing `remote.GitHubToken` / `remote.ForgejoToken` lookups.

**Tech Stack:** Go 1.26, `net/http`, `net/http/httptest`, standard `testing` (hand-rolled fakes, no testify).

## Global Constraints

- Use Test-Driven Development for every task: write a failing test first, watch it fail, implement minimally to pass, verify green.
- Logic belongs in `internal/`; `cmd/` only wires.
- Hand-rolled fakes and `httptest`; no testify.
- Never log a token (not even partially). Log only forge name and owner.
- Only `401` triggers a refresh. At most one retry per request.
- Do not change `internal/mcp` or any tool handler; do not change the `forge.Client` interface or the `NewGithubClient` / `NewForgejoClient` signatures.
- Do not add a TTL.
- Spec: `docs/superpowers/specs/2026-12-01-mcp-token-refresh-on-401-design.md`.

## File Structure

- Create `internal/forge/refresh.go` — `TokenRefresher`, `refreshTransport`, `WithTokenRefresh` on both clients.
- Create `internal/forge/refresh_test.go` — transport and client tests.
- Modify `cmd/bridge/mcp.go` — `forgeTokenLookup` seam, `clientForMCPWith`, refreshers, comment on `newCachingClientResolver`.
- Modify `cmd/bridge/mcp_test.go` — wiring tests.

---

### Task 1: refreshTransport

**Files:**
- Create: `internal/forge/refresh.go`
- Create: `internal/forge/refresh_test.go`

**Interfaces:**
- `type TokenRefresher func() (token string, ok bool)`
- `newRefreshTransport(base http.RoundTripper, scheme, token string, refresh TokenRefresher) *refreshTransport`
- `(*refreshTransport).RoundTrip(*http.Request) (*http.Response, error)`

- [ ] **Step 1: Write the failing tests**

Create `internal/forge/refresh_test.go`:

```go
package forge

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// authServer answers 200 only when the Authorization header equals
// scheme+" "+valid, and 401 otherwise. It records every header it saw and the
// last request body.
type authServer struct {
	*httptest.Server
	mu       sync.Mutex
	headers  []string
	lastBody string
}

func newAuthServer(t *testing.T, scheme, valid string) *authServer {
	t.Helper()
	s := &authServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got := r.Header.Get("Authorization")
		s.mu.Lock()
		s.headers = append(s.headers, got)
		s.lastBody = string(b)
		s.mu.Unlock()
		if got != scheme+" "+valid {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *authServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.headers...)
}

func (s *authServer) body() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastBody
}

// countingRefresher returns a TokenRefresher that always yields (tok, ok) and
// counts its calls.
func countingRefresher(tok string, ok bool, calls *int32) TokenRefresher {
	return func() (string, bool) {
		atomic.AddInt32(calls, 1)
		return tok, ok
	}
}

func doGet(t *testing.T, rt http.RoundTripper, url string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestRefreshTransport_RetriesOnceWithNewToken(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	resp := doGet(t, rt, srv.URL)

	if resp.StatusCode != 200 {
		t.Fatalf("want 200 after refresh, got %d", resp.StatusCode)
	}
	if calls != 1 {
		t.Fatalf("want refresher called once, got %d", calls)
	}
	want := []string{"Bearer old", "Bearer new"}
	if got := srv.seen(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("want headers %v, got %v", want, got)
	}
}

func TestRefreshTransport_LaterRequestsUseRefreshedToken(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	doGet(t, rt, srv.URL)
	resp := doGet(t, rt, srv.URL)

	if resp.StatusCode != 200 {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	if calls != 1 {
		t.Fatalf("want a single refresh across both requests, got %d", calls)
	}
	if got := srv.seen(); len(got) != 3 || got[2] != "Bearer new" {
		t.Fatalf("second request must go straight out with the new token, got %v", got)
	}
}

func TestRefreshTransport_ReplaysRequestBody(t *testing.T) {
	srv := newAuthServer(t, "token", "new")
	var calls int32
	rt := newRefreshTransport(nil, "token", "old", countingRefresher("new", true, &calls))

	req, _ := http.NewRequestWithContext(context.Background(), "POST", srv.URL, strings.NewReader(`{"title":"x"}`))
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	if got := srv.body(); got != `{"title":"x"}` {
		t.Fatalf("retry must resend the full body, got %q", got)
	}
}

func TestRefreshTransport_RetriesAtMostOnce(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "never-valid")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	resp := doGet(t, rt, srv.URL)

	if resp.StatusCode != 401 {
		t.Fatalf("want the second 401 returned, got %d", resp.StatusCode)
	}
	if got := len(srv.seen()); got != 2 {
		t.Fatalf("want exactly 2 requests (original + one retry), got %d", got)
	}
	if calls != 1 {
		t.Fatalf("want refresher called once, got %d", calls)
	}
}

func TestRefreshTransport_SameTokenIsNotRetried(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "other")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("old", true, &calls))

	resp := doGet(t, rt, srv.URL)

	if resp.StatusCode != 401 {
		t.Fatalf("want original 401, got %d", resp.StatusCode)
	}
	if got := len(srv.seen()); got != 1 {
		t.Fatalf("an unchanged token must not be retried, got %d requests", got)
	}
}

func TestRefreshTransport_UnavailableRefresherReturnsOriginal401(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "other")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("", false, &calls))

	resp := doGet(t, rt, srv.URL)

	if resp.StatusCode != 401 {
		t.Fatalf("want original 401, got %d", resp.StatusCode)
	}
	if got := len(srv.seen()); got != 1 {
		t.Fatalf("want 1 request, got %d", got)
	}
}

func TestRefreshTransport_Non401IsNotRefreshed(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	resp := doGet(t, rt, srv.URL)

	if resp.StatusCode != 403 {
		t.Fatalf("want 403 passed through, got %d", resp.StatusCode)
	}
	if calls != 0 {
		t.Fatalf("403 (rate limit / scope) must not trigger a refresh, got %d", calls)
	}
}

func TestRefreshTransport_ConcurrentStaleRequestsRefreshOnce(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
			resp, err := (&http.Client{Transport: rt}).Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 {
				t.Errorf("want 200, got %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("want one re-resolve for a burst of stale requests, got %d", got)
	}
}
```

- [ ] **Step 2: Run the tests and watch them fail**

Run: `go test ./internal/forge/ -run TestRefreshTransport -race`
Expected: FAIL to compile — `undefined: newRefreshTransport`, `undefined: TokenRefresher`.

- [ ] **Step 3: Implement minimally**

Create `internal/forge/refresh.go`:

```go
package forge

import (
	"io"
	"net/http"
	"sync"
)

// TokenRefresher re-resolves a forge token from its source of truth (for the
// bridge, the direnv scope). ok=false means the token could not be resolved
// right now; the caller then keeps the original 401.
type TokenRefresher func() (token string, ok bool)

// refreshTransport owns the Authorization header of its client. A client built
// once at process start would otherwise keep sending a rotated-away token for
// the life of the process. On a 401 it asks refresh for a new token and replays
// the request exactly once; any other outcome returns the original response.
//
// Only 401 counts. 403 is GitHub's rate-limit / missing-scope answer, which a
// new token would not fix.
type refreshTransport struct {
	base    http.RoundTripper
	scheme  string
	refresh TokenRefresher

	renewMu sync.Mutex // serialises refresh calls (each may spawn direnv)
	mu      sync.RWMutex
	token   string
}

func newRefreshTransport(base http.RoundTripper, scheme, token string, refresh TokenRefresher) *refreshTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &refreshTransport{base: base, scheme: scheme, token: token, refresh: refresh}
}

func (t *refreshTransport) current() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.token
}

// send issues a copy of req carrying token. RoundTrip must not modify the
// caller's request, so the header is set on a clone.
func (t *refreshTransport) send(req *http.Request, token string) (*http.Response, error) {
	out := req.Clone(req.Context())
	if token != "" {
		out.Header.Set("Authorization", t.scheme+" "+token)
	}
	return t.base.RoundTrip(out)
}

// renew returns the token to retry with. If another request already replaced
// the one that just failed, that newer token is used without a second
// re-resolve. Otherwise refresh runs, and a result that is empty or equal to
// the stale token is rejected: retrying with it could not succeed.
func (t *refreshTransport) renew(stale string) (string, bool) {
	t.renewMu.Lock()
	defer t.renewMu.Unlock()
	if cur := t.current(); cur != stale {
		return cur, true
	}
	tok, ok := t.refresh()
	if !ok || tok == "" || tok == stale {
		return "", false
	}
	t.mu.Lock()
	t.token = tok
	t.mu.Unlock()
	return tok, true
}

// RoundTrip implements http.RoundTripper.
func (t *refreshTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	used := t.current()
	resp, err := t.send(req, used)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || used == "" {
		return resp, err
	}
	next, ok := t.renew(used)
	if !ok {
		return resp, nil
	}
	retry := req.Clone(req.Context())
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return resp, nil // body cannot be replayed; surface the 401
		}
		body, gerr := req.GetBody()
		if gerr != nil {
			return resp, nil
		}
		retry.Body = body
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return t.send(retry, next)
}
```

- [ ] **Step 4: Run the tests and verify green**

Run: `go test ./internal/forge/ -run TestRefreshTransport -race`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/forge/refresh.go internal/forge/refresh_test.go
git commit -m "fix(forge): add token-refreshing transport that retries once on 401 (#350)"
```

---

### Task 2: WithTokenRefresh on GithubClient and ForgejoClient

**Files:**
- Modify: `internal/forge/refresh.go`
- Modify: `internal/forge/refresh_test.go`

**Interfaces:**
- `func (c *GithubClient) WithTokenRefresh(refresh TokenRefresher) *GithubClient`
- `func (c *ForgejoClient) WithTokenRefresh(refresh TokenRefresher) *ForgejoClient`

- [ ] **Step 1: Write the failing tests**

Before writing, confirm the unexported helper signatures: `grep -n "func (c \*GithubClient) get\|func (c \*GithubClient) post\|func (c \*ForgejoClient) get" internal/forge/*.go`. At the time of planning they are `get(ctx, path, out)` and `post(ctx, path, body, out)` (GitHub, `internal/forge/github.go:36,72`) and `get(ctx, path, out)` (Forgejo, `internal/forge/forgejo.go:45`). Adapt the calls below if they differ.

Append to `internal/forge/refresh_test.go`:

```go
func TestGithubClient_WithTokenRefresh_HealsAfterRotation(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	c := NewGithubClient("old", srv.URL).WithTokenRefresh(countingRefresher("new", true, &calls))

	var out map[string]any
	if err := c.get(context.Background(), "/anything", &out); err != nil {
		t.Fatalf("get must succeed after the token is re-resolved: %v", err)
	}
	if calls != 1 {
		t.Fatalf("want one refresh, got %d", calls)
	}
	// A POST later goes out with the refreshed token straight away.
	if err := c.post(context.Background(), "/anything", map[string]string{"a": "b"}, &out); err != nil {
		t.Fatalf("post after refresh: %v", err)
	}
	if got := srv.seen(); len(got) != 3 || got[2] != "Bearer new" {
		t.Fatalf("want old, new, new in order, got %v", got)
	}
}

func TestForgejoClient_WithTokenRefresh_HealsAfterRotation(t *testing.T) {
	srv := newAuthServer(t, "token", "new")
	var calls int32
	c := NewForgejoClient("old", srv.URL).WithTokenRefresh(countingRefresher("new", true, &calls))

	var out map[string]any
	if err := c.get(context.Background(), "/anything", &out); err != nil {
		t.Fatalf("get must succeed after the token is re-resolved: %v", err)
	}
	if got := srv.seen(); len(got) != 2 || got[1] != "token new" {
		t.Fatalf("want a retry with `token new`, got %v", got)
	}
}

func TestWithTokenRefresh_NilRefresherOrEmptyTokenIsNoop(t *testing.T) {
	g := NewGithubClient("tok", "http://x").WithTokenRefresh(nil)
	if g.http.Transport != nil {
		t.Fatal("nil refresher must leave the transport alone")
	}
	f := NewForgejoClient("", "http://x").WithTokenRefresh(func() (string, bool) { return "t", true })
	if f.http.Transport != nil {
		t.Fatal("an empty initial token must leave the transport alone")
	}
}
```

- [ ] **Step 2: Run the tests and watch them fail**

Run: `go test ./internal/forge/ -run 'WithTokenRefresh' -race`
Expected: FAIL to compile — `c.WithTokenRefresh undefined`.

- [ ] **Step 3: Implement minimally**

Append to `internal/forge/refresh.go`:

```go
// WithTokenRefresh makes the client re-resolve its token on a 401 and retry
// the call once (see refreshTransport). A nil refresher, or a client built
// without a token, is left unchanged. Call it while constructing the client,
// not concurrently with requests.
func (c *GithubClient) WithTokenRefresh(refresh TokenRefresher) *GithubClient {
	if refresh == nil || c.token == "" {
		return c
	}
	c.http.Transport = newRefreshTransport(c.http.Transport, "Bearer", c.token, refresh)
	return c
}

// WithTokenRefresh is the Forgejo counterpart of GithubClient.WithTokenRefresh;
// Forgejo authenticates with the `token` scheme.
func (c *ForgejoClient) WithTokenRefresh(refresh TokenRefresher) *ForgejoClient {
	if refresh == nil || c.token == "" {
		return c
	}
	c.http.Transport = newRefreshTransport(c.http.Transport, "token", c.token, refresh)
	return c
}
```

- [ ] **Step 4: Run the tests and verify green**

Run: `go test ./internal/forge/ -race`
Expected: PASS (new and existing tests).

- [ ] **Step 5: Commit**

```bash
git add internal/forge/refresh.go internal/forge/refresh_test.go
git commit -m "fix(forge): WithTokenRefresh option for GitHub and Forgejo clients (#350)"
```

---

### Task 3: Wire the refreshers in cmd/bridge/mcp.go

**Files:**
- Modify: `cmd/bridge/mcp.go` (`clientForMCP`, doc comment of `newCachingClientResolver`)
- Modify: `cmd/bridge/mcp_test.go`

**Interfaces:**
- `type forgeTokenLookup struct { github func(roots []string, owner string) (string, bool); forgejo func(roots []string) (string, bool) }`
- `func clientForMCPWith(roots []string, lookup forgeTokenLookup) func(forgeName, owner string) forge.Client`
- `clientForMCP(roots)` keeps its signature and delegates with `remote.GitHubToken` / `remote.ForgejoToken`.

- [ ] **Step 1: Write the failing tests**

Append to `cmd/bridge/mcp_test.go` and add `"sync"` and `"sync/atomic"` to its imports:

```go
// rotatingLookup returns "old" on its first call and "new" afterwards,
// simulating a PAT rotation between the client's creation and a later call.
func rotatingLookup(calls *int32) func() (string, bool) {
	return func() (string, bool) {
		if atomic.AddInt32(calls, 1) == 1 {
			return "old", true
		}
		return "new", true
	}
}

// headerRecorder answers 401 to every Authorization header except want and
// records each header it sees.
func headerRecorder(t *testing.T, want string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		mu.Lock()
		seen = append(seen, got)
		mu.Unlock()
		if got != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func TestClientForMCPWith_GitHubReResolvesTokenOn401(t *testing.T) {
	var calls int32
	lookup := rotatingLookup(&calls)
	srv, seen := headerRecorder(t, "Bearer new")
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	resolve := clientForMCPWith(nil, forgeTokenLookup{
		github: func([]string, string) (string, bool) { return lookup() },
	})

	c := resolve("github", "acme")
	if c == nil {
		t.Fatal("want a client")
	}
	// The result of ListRepos is not what is under test; the headers the
	// server observed are.
	_, _ = c.ListRepos(context.Background(), "acme")

	got := seen()
	if len(got) < 2 || got[0] != "Bearer old" || got[1] != "Bearer new" {
		t.Fatalf("want a first call with the old token and a retry with the re-resolved one, got %v", got)
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Fatalf("want the lookup called at creation and once on the 401, got %d", n)
	}
}

func TestClientForMCPWith_ForgejoReResolvesTokenOn401(t *testing.T) {
	var calls int32
	lookup := rotatingLookup(&calls)
	srv, seen := headerRecorder(t, "token new")
	t.Setenv("BRIDGE_FORGEJO_API", srv.URL)
	resolve := clientForMCPWith(nil, forgeTokenLookup{
		forgejo: func([]string) (string, bool) { return lookup() },
	})

	c := resolve("forgejo", "freax")
	if c == nil {
		t.Fatal("want a client")
	}
	_, _ = c.ListRepos(context.Background(), "freax")

	got := seen()
	if len(got) < 2 || got[0] != "token old" || got[1] != "token new" {
		t.Fatalf("want a retry with the re-resolved token, got %v", got)
	}
}

func TestClientForMCPWith_UnconfiguredStaysNil(t *testing.T) {
	resolve := clientForMCPWith(nil, forgeTokenLookup{
		github:  func([]string, string) (string, bool) { return "", false },
		forgejo: func([]string) (string, bool) { return "", false },
	})
	if resolve("github", "acme") != nil || resolve("forgejo", "freax") != nil {
		t.Fatal("an unconfigured target must still resolve to nil")
	}
}
```

- [ ] **Step 2: Run the tests and watch them fail**

Run: `go test ./cmd/bridge/ -run ClientForMCPWith -race`
Expected: FAIL to compile — `undefined: clientForMCPWith`, `undefined: forgeTokenLookup`.

- [ ] **Step 3: Implement minimally**

In `cmd/bridge/mcp.go` replace `clientForMCP` (currently at line 365) with:

```go
// forgeTokenLookup is the seam for token resolution; production uses the
// direnv-backed internal/remote functions, tests inject fakes.
type forgeTokenLookup struct {
	github  func(roots []string, owner string) (string, bool)
	forgejo func(roots []string) (string, bool)
}

// clientForMCP builds the Deps.ClientFor resolver: per-owner GitHub tokens and
// the single Forgejo token come from their direnv scopes via internal/remote.
func clientForMCP(roots []string) func(forgeName, owner string) forge.Client {
	return clientForMCPWith(roots, forgeTokenLookup{
		github:  remote.GitHubToken,
		forgejo: remote.ForgejoToken,
	})
}

// clientForMCPWith is clientForMCP with injectable token lookups. Each client
// is built with a refresher that re-runs the same lookup, so a PAT rotated
// after the client was cached is picked up on the next 401 instead of after a
// service restart (#350). The refreshers log forge and owner only, never a
// token.
func clientForMCPWith(roots []string, lookup forgeTokenLookup) func(forgeName, owner string) forge.Client {
	return func(forgeName, owner string) forge.Client {
		switch forgeName {
		case "github":
			tok, ok := lookup.github(roots, owner)
			if !ok {
				return nil
			}
			return forge.NewGithubClient(tok, os.Getenv("BRIDGE_GITHUB_API")).
				WithTokenRefresh(func() (string, bool) {
					slog.Info("forge returned 401; re-resolving token", "forge", "github", "owner", owner)
					return lookup.github(roots, owner)
				})
		case "forgejo":
			tok, ok := lookup.forgejo(roots)
			if !ok {
				return nil
			}
			return forge.NewForgejoClient(tok, os.Getenv("BRIDGE_FORGEJO_API")).
				WithTokenRefresh(func() (string, bool) {
					slog.Info("forge returned 401; re-resolving token", "forge", "forgejo", "owner", owner)
					return lookup.forgejo(roots)
				})
		}
		return nil
	}
}
```

Extend the doc comment of `newCachingClientResolver` with one sentence: "The cached client heals a rotated token itself: its transport re-resolves on a 401 (see forge.WithTokenRefresh), so the cache needs no TTL or eviction."

- [ ] **Step 4: Run the tests and verify green**

Run: `go test ./cmd/bridge/ ./internal/forge/ -race`
Expected: PASS.

- [ ] **Step 5: Full verification**

Run: `gofmt -l . && go vet ./... && go test -race ./...`, then `golangci-lint run` if available (`just --list` shows the repo recipes).
Expected: `gofmt -l` prints nothing; everything else green.

- [ ] **Step 6: Manual check (optional, needs a live service)**

With a running `bridge-mcp`, rotate the PAT, let direnv pick it up and call `list_repos` from the client: it must succeed on the first call with no restart. The journal shows one `forge returned 401; re-resolving token` line and no token.

- [ ] **Step 7: Commit**

```bash
git add cmd/bridge/mcp.go cmd/bridge/mcp_test.go
git commit -m "fix(mcp): re-resolve forge tokens on 401 instead of caching for process lifetime (#350)"
```
