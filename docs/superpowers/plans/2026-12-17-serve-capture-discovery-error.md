# Serve Capture Discovery Error Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `POST /api/capture/idea` and `POST /api/capture/issue` answer 500 with a `discover repos: …` message when repo discovery fails, instead of 404 "unknown alias".

**Architecture:** Lift the `api.CaptureHandler` literal out of `runServe` into `newCaptureHandler(discover, notify)` in `cmd/bridge/serve.go`, with the repo-discovery func injected. Each closure checks the discovery error first and wraps it; `writeCaptureError`'s default branch (`internal/api/capture.go:108-110`) already maps it to 500.

**Tech Stack:** Go, stdlib `net/http`/`httptest`, stdlib `testing` (hand-rolled fakes only).

**Spec:** `docs/superpowers/specs/2026-12-17-serve-capture-discovery-error-design.md`

## Global Constraints

- No new modules; no changes to `internal/api` or `internal/core`.
- Error wrap text is exactly `discover repos: %w` (lower-case, no trailing punctuation).
- CLI `bridge capture` (`cmd/bridge/capture.go`) and `nav.go` are out of scope — do not touch them.
- `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all green.

## Review Focus

- Discovery fails on the **target** path (no alias) → must also be 500 `discover repos`, not "no github repo named …" (covered: table rows with `target` / `owner+repo`).
- Discovery fails → the injected forge/token code must never run (covered: a 500 without a token configured proves resolution stopped early).
- Discovery succeeds, alias unknown → still 404 (covered: regression row).
- `Notify` must not fire on a discovery failure (covered: notify counter asserted 0).
- `runServe` still wires the production `reposWithMeta` (covered by review; `go build` + existing tests).

---

### Task 1: Surface discovery errors from the serve capture closures

**Files:** `cmd/bridge/serve.go`, `cmd/bridge/serve_test.go`

**Interfaces:**
- Consumes: `reposWithMeta() ([]core.Repo, error)` (`cmd/bridge/open.go:142`), `api.CaptureHandler`, `api.IdeaParams`, `api.IssueParams`.
- Produces: `func newCaptureHandler(discover func() ([]core.Repo, error), notify func(eventType string, data any)) *api.CaptureHandler` in `cmd/bridge/serve.go`.

- [ ] **Step 1: Write the failing test** in `cmd/bridge/serve_test.go` (add imports `errors`, `github.com/freaxnx01/bridge/internal/core`):

```go
func TestNewCaptureHandler_DiscoveryFails_500NotUnknownAlias(t *testing.T) {
	failing := func() ([]core.Repo, error) { return nil, errors.New("walk /repos: permission denied") }
	cases := []struct{ name, path, body string }{
		{"idea alias", "/api/capture/idea", `{"alias":"br","text":"x"}`},
		{"idea target", "/api/capture/idea", `{"target":"bridge","text":"x"}`},
		{"issue alias", "/api/capture/issue", `{"alias":"br","title":"x"}`},
		{"issue owner+repo", "/api/capture/issue", `{"owner":"freaxnx01","repo":"bridge","title":"x"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			notified := 0
			h := newCaptureHandler(failing, func(string, any) { notified++ })
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body %s", w.Code, w.Body)
			}
			if !strings.Contains(w.Body.String(), "discover repos") || !strings.Contains(w.Body.String(), "permission denied") {
				t.Errorf("body = %s, want the wrapped discovery error", w.Body)
			}
			if strings.Contains(w.Body.String(), "unknown alias") {
				t.Errorf("body = %s, discovery failure reported as unknown alias", w.Body)
			}
			if notified != 0 {
				t.Errorf("notify called %d times on failure, want 0", notified)
			}
		})
	}
}

func TestNewCaptureHandler_DiscoveryOK_UnknownAliasStill404(t *testing.T) {
	ok := func() ([]core.Repo, error) { return []core.Repo{{Owner: "o", Name: "n", Forge: "github"}}, nil }
	h := newCaptureHandler(ok, func(string, any) {})
	req := httptest.NewRequest(http.MethodPost, "/api/capture/issue", strings.NewReader(`{"alias":"nope","title":"x"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body %s", w.Code, w.Body)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./cmd/bridge -run TestNewCaptureHandler`
Expected: FAIL to compile — `undefined: newCaptureHandler`.

- [ ] **Step 3: Implement `newCaptureHandler` in `cmd/bridge/serve.go`**

Move the `captureH := &api.CaptureHandler{…}` literal from `runServe` (currently `serve.go:169-215`) into `newCaptureHandler`, unchanged except: `repos, _ := reposWithMeta()` in each closure becomes `repos, err := discover()` followed by `if err != nil { return "", fmt.Errorf("discover repos: %w", err) }` (`forge.Issue{}` in the Issue closure); `Notify: notify`. The inner `err` declarations that follow then become `=` or stay shadowed as the compiler requires. In `runServe`: `captureH := newCaptureHandler(reposWithMeta, notify)`. Doc comment starts with `newCaptureHandler`.

- [ ] **Step 4: Run tests and checks**

Run: `go test ./cmd/bridge -run TestNewCaptureHandler -v` → both PASS.
Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...` → no gofmt output, all green.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/serve.go cmd/bridge/serve_test.go
git commit -m "fix(serve): report capture repo-discovery failures as 500

Closes #244"
```
