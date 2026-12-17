# Serve Mux Bearer-Wiring Test Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A test proves that the mux `runServe` builds gates `/api/capture/*` and `/api/tools/*` behind the bearer token, while `/api/repos`, `/api/overview` and `/api/agents` stay open.

**Architecture:** Move the six core `apiMux.Handle` registrations out of `runServe` into `registerCoreAPIRoutes(mux, coreRoutes{…}, token)` in `cmd/bridge/serve.go`, using the same pattern as the existing `registerInboxRoutes`. The function applies `requireBearer` itself. A table-driven test drives it with `okHandler()` fakes.

**Tech Stack:** Go, stdlib `net/http`/`httptest`, stdlib `testing` (hand-rolled fakes only).

**Spec:** `docs/superpowers/specs/2026-12-17-serve-mux-bearer-wiring-test-design.md`

## Global Constraints

- Pure refactor plus a test. Routes, methods, guards and status codes stay exactly as they are today.
- No new modules. No changes outside `cmd/bridge/serve.go` and `cmd/bridge/serve_test.go`.
- `os.Getenv("BRIDGE_API_TOKEN")`, `buildMCPDeps()` and all handler construction stay in `runServe`.
- #244 may already have landed and replaced the inline `captureH := &api.CaptureHandler{…}` literal with `captureH := newCaptureHandler(…)`. Either form is fine. Pass whatever `captureH` is as `Capture`, and don't touch its construction.
- Anchor edits on the code snippets below, not on line numbers, because they shift.
- `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all green.

## Review Focus

- **`registerCoreAPIRoutes` must wrap capture and tools with `requireBearer` internally.** `runServe` must pass the raw handlers. If the wrapping moves back to the caller, the test passes but proves nothing. Reject that "simplification".
- `runServe` must no longer call `apiMux.Handle` for `/api/overview`, `/api/repos`, `/api/repos/`, `/api/capture/`, `/api/tools/` or `/api/agents`. Otherwise a duplicate pattern makes `ServeMux` panic at startup. `go test` won't catch this because it never runs `runServe`, so review it.
- The empty-token row keeps the dev/LAN pass-through (`requireBearer` returns `next` unchanged).

---

### Task 1: Extract `registerCoreAPIRoutes` and test the auth boundary

**Files:** `cmd/bridge/serve.go`, `cmd/bridge/serve_test.go`

**Interfaces:**
- Consumes: `requireBearer(token string, next http.Handler) http.Handler` (`cmd/bridge/serve.go`) and `okHandler()` (`cmd/bridge/serve_test.go`).
- Produces:
  - `type coreRoutes struct { Overview, Repos, Capture, Tools, Agents http.Handler }`
  - `func registerCoreAPIRoutes(mux *http.ServeMux, h coreRoutes, token string)`

  Both go in `cmd/bridge/serve.go`.

- [ ] **Step 1: Write the failing test.** Append to `cmd/bridge/serve_test.go`. No new imports are needed: `net/http`, `httptest` and `testing` are already imported.

```go
// The core API routes as runServe registers them: driven through the real
// registration with fake handlers, so it proves the bearer guard wraps capture
// and tools while the read endpoints stay open — the auth boundary, not just
// requireBearer in isolation.
func TestRegisterCoreAPIRoutes_CaptureGated_ReadsOpen(t *testing.T) {
	cases := []struct {
		name, token, method, path, auth string
		want                            int
	}{
		{"repos open", "secret", http.MethodGet, "/api/repos", "", http.StatusOK},
		{"repos subtree open", "secret", http.MethodGet, "/api/repos/o/r", "", http.StatusOK},
		{"overview open", "secret", http.MethodGet, "/api/overview", "", http.StatusOK},
		{"agents open", "secret", http.MethodGet, "/api/agents", "", http.StatusOK},
		{"capture issue gated", "secret", http.MethodPost, "/api/capture/issue", "", http.StatusUnauthorized},
		{"capture idea gated", "secret", http.MethodPost, "/api/capture/idea", "", http.StatusUnauthorized},
		{"tools gated", "secret", http.MethodPost, "/api/tools/read_file", "", http.StatusUnauthorized},
		{"capture with bearer", "secret", http.MethodPost, "/api/capture/issue", "Bearer secret", http.StatusOK},
		{"tools with bearer", "secret", http.MethodPost, "/api/tools/read_file", "Bearer secret", http.StatusOK},
		{"capture no token configured", "", http.MethodPost, "/api/capture/issue", "", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			registerCoreAPIRoutes(mux, coreRoutes{
				Overview: okHandler(),
				Repos:    okHandler(),
				Capture:  okHandler(),
				Tools:    okHandler(),
				Agents:   okHandler(),
			}, tc.token)
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("%s %s = %d, want %d (%s)", tc.method, tc.path, w.Code, tc.want, w.Body)
			}
		})
	}
}
```

- [ ] **Step 2: Run it and confirm it fails.** Run `go test ./cmd/bridge -run TestRegisterCoreAPIRoutes`. Expected: a build failure with `undefined: registerCoreAPIRoutes` / `undefined: coreRoutes`.

- [ ] **Step 3: Add the function.** In `cmd/bridge/serve.go`, add it directly above `registerInboxRoutes` (after `const diffCacheSize = 32`):

```go
// coreRoutes are the raw, unguarded handlers registerCoreAPIRoutes mounts.
type coreRoutes struct {
	Overview, Repos, Capture, Tools, Agents http.Handler
}

// registerCoreAPIRoutes mounts the overview, repos, capture, tools and agents
// endpoints. The reads stay open; capture and tools are bearer-gated here rather
// than by the caller, so the auth boundary lives in one tested place.
func registerCoreAPIRoutes(mux *http.ServeMux, h coreRoutes, token string) {
	mux.Handle("/api/overview", h.Overview)
	mux.Handle("/api/repos/", h.Repos)
	mux.Handle("/api/repos", h.Repos)
	mux.Handle("/api/capture/", requireBearer(token, h.Capture))
	mux.Handle("/api/tools/", requireBearer(token, h.Tools))
	mux.Handle("/api/agents", h.Agents)
}
```

- [ ] **Step 4: Rewire `runServe`.** In `cmd/bridge/serve.go`, replace this block:

```go
	apiMux := http.NewServeMux()
	apiMux.Handle("/api/overview", overviewH)
	apiMux.Handle("/api/repos/", reposH)
	apiMux.Handle("/api/repos", reposH)
	apiToken := os.Getenv("BRIDGE_API_TOKEN")
	apiMux.Handle("/api/capture/", requireBearer(apiToken, captureH))
	// /api/tools/ shares the same Deps construction as bridge mcp serve so the
	// two transports cannot drift on PathAllowlist, ReadOnly, or the client
	// resolver. See buildMCPDeps in mcp.go and internal/mcp/rest.go.
	toolDeps, err := buildMCPDeps()
	if err != nil {
		return err
	}
	apiMux.Handle("/api/tools/", requireBearer(apiToken, imcp.RESTHandler(restDeps(toolDeps, serveAllowWrites))))
	apiMux.Handle("/api/agents", agentsH)
```

with:

```go
	apiToken := os.Getenv("BRIDGE_API_TOKEN")
	// /api/tools/ shares the same Deps construction as bridge mcp serve so the
	// two transports cannot drift on PathAllowlist, ReadOnly, or the client
	// resolver. See buildMCPDeps in mcp.go and internal/mcp/rest.go.
	toolDeps, err := buildMCPDeps()
	if err != nil {
		return err
	}
	apiMux := http.NewServeMux()
	registerCoreAPIRoutes(apiMux, coreRoutes{
		Overview: overviewH,
		Repos:    reposH,
		Capture:  captureH,
		Tools:    imcp.RESTHandler(restDeps(toolDeps, serveAllowWrites)),
		Agents:   agentsH,
	}, apiToken)
```

Leave everything after it (collector, `registerInboxRoutes`, dispatch, pipeline routes) unchanged.

- [ ] **Step 5: Run the new test and confirm it passes.** Run `go test ./cmd/bridge -run TestRegisterCoreAPIRoutes -v`. Expected: all 10 subtests PASS.

- [ ] **Step 6: Run the full gate.**

```bash
gofmt -l .
go vet ./...
golangci-lint run
go test -race ./...
go build ./...
```

Expected: `gofmt -l` prints nothing and everything else is clean or green.

- [ ] **Step 7: Commit.**

```bash
git add cmd/bridge/serve.go cmd/bridge/serve_test.go
git commit -m "test(serve): integration-test the /api/capture bearer wiring

Extract registerCoreAPIRoutes from runServe so a test drives the real
registration: capture and tools are bearer-gated, repos/overview/agents
stay open.

Closes #245"
```
