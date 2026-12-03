# MCP / REST request log (#327) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Emit exactly one `slog` line per MCP JSON-RPC request and per REST `/api/tools/` request: method, tool, forge/owner/repo, duration, outcome (plus HTTP status on REST).

**Architecture:** A go-sdk receiving middleware registered in `imcp.NewServer` covers both MCP auth modes. `restHandler.ServeHTTP` wraps its own dispatch with a status recorder. Both share one record/log helper and one argument extractor in a new file `internal/mcp/requestlog.go`.

**Tech Stack:** Go, `log/slog`, go-sdk v1.6.1, stdlib `testing`.

**Spec:** `docs/superpowers/specs/2026-12-03-mcp-request-log-design.md`

## Global Constraints

- Test-Driven Development for every task: failing test first, watch it fail, implement minimally, verify green.
- **Never log arguments wholesale, bodies or tokens.** Only `forge`, `owner`, `repo` are copied out of arguments. Tool-error text is not logged; transport errors log `err`.
- Levels: `ok` Info, `tool_error` Warn, `transport_error` Error. Message is always `request`.
- Attribute names: `transport` (`mcp`|`rest`), `method`, `tool`, `forge`, `owner`, `repo`, `status` (REST only), `duration_ms`, `outcome`, `err`.
- Resolve the logger via `slog.LogAttrs(ctx, ...)` (the default logger) at log time. Do not add fields to `Deps`, change `cmd/bridge/logging.go`, or touch the bearer middleware.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green.

## Review Focus

- A sentinel secret placed in a non-target argument (and in a REST body) never appears in captured log output. Pinned in Tasks 2 and 3.
- The REST handler still receives the full, unmodified body after buffering (put_file round-trip tests must stay green).

## File Structure

- Create `internal/mcp/requestlog.go`: extractor, record, `requestLogMiddleware`, `statusRecorder`.
- Create `internal/mcp/requestlog_test.go`.
- Modify `internal/mcp/server.go`: register the middleware.
- Modify `internal/mcp/rest.go`: wrap `ServeHTTP`, mark `invoked` in `restCall`.
- Modify `docs/mcp-cheatsheet.md`, `CHANGELOG.md`.

---

### Task 1: Extractor, record and log helper

**Files:**
- Create: `internal/mcp/requestlog.go`
- Create: `internal/mcp/requestlog_test.go`

**Interfaces:**
```go
type target struct{ Forge, Owner, Repo string }
func targetFromArgs(raw []byte) target
type requestRecord struct {
    transport, method, tool string
    target   target
    duration time.Duration
    outcome  string // outcomeOK | outcomeToolError | outcomeTransportError
    status   int    // 0 = omit
    err      error
}
func (r requestRecord) log(ctx context.Context)
```

- [ ] **Step 1: Write the failing tests**

```go
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"
)

// captureLogs swaps the default logger for a JSON buffer logger and returns a
// func that parses the lines written so far.
func captureLogs(t *testing.T) func() []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func() []map[string]any {
		var out []map[string]any
		for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
			if len(line) == 0 {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				t.Fatalf("bad log line %q: %v", line, err)
			}
			out = append(out, m)
		}
		return out
	}
}

func TestTargetFromArgs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want target
	}{
		{"all three", `{"forge":"github","owner":"o","repo":"r","path":"secret"}`, target{"github", "o", "r"}},
		{"absent", `{"query":"x"}`, target{}},
		{"empty", ``, target{}},
		{"malformed", `{not json`, target{}},
		{"non-string ignored, others kept", `{"forge":1,"owner":"o"}`, target{Owner: "o"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := targetFromArgs([]byte(tc.raw)); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRequestRecordLog_LevelsAndFields(t *testing.T) {
	lines := captureLogs(t)
	requestRecord{transport: "mcp", method: "tools/call", tool: "get_issue",
		target: target{"github", "o", "r"}, duration: 1500 * time.Millisecond, outcome: outcomeOK}.log(context.Background())
	requestRecord{transport: "rest", method: "POST", tool: "read_file", status: 500,
		duration: time.Millisecond, outcome: outcomeToolError}.log(context.Background())
	requestRecord{transport: "mcp", method: "tools/call", duration: 0,
		outcome: outcomeTransportError, err: context.Canceled}.log(context.Background())

	got := lines()
	if len(got) != 3 {
		t.Fatalf("want 3 lines, got %d", len(got))
	}
	if got[0]["level"] != "INFO" || got[0]["msg"] != "request" || got[0]["duration_ms"] != float64(1500) ||
		got[0]["tool"] != "get_issue" || got[0]["forge"] != "github" || got[0]["owner"] != "o" || got[0]["repo"] != "r" {
		t.Errorf("ok line wrong: %v", got[0])
	}
	if _, has := got[0]["status"]; has {
		t.Errorf("status must be omitted when 0: %v", got[0])
	}
	if got[1]["level"] != "WARN" || got[1]["status"] != float64(500) || got[1]["outcome"] != "tool_error" {
		t.Errorf("tool_error line wrong: %v", got[1])
	}
	if _, has := got[1]["forge"]; has {
		t.Errorf("empty target fields must be omitted: %v", got[1])
	}
	if got[2]["level"] != "ERROR" || got[2]["err"] != "context canceled" {
		t.Errorf("transport_error line wrong: %v", got[2])
	}
}
```

- [ ] **Step 2: Run, expect compile failure**

Run: `go test ./internal/mcp/ -run 'TestTargetFromArgs|TestRequestRecordLog' -count=1`
Expected: FAIL (undefined: target, requestRecord, ...).

- [ ] **Step 3: Implement** `internal/mcp/requestlog.go`

```go
package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

const (
	outcomeOK             = "ok"
	outcomeToolError      = "tool_error"
	outcomeTransportError = "transport_error"
)

// target is the only part of a request's arguments that is ever logged.
type target struct{ Forge, Owner, Repo string }

// targetFromArgs pulls forge/owner/repo out of raw JSON arguments. Every other
// key is ignored and never copied: arguments must not be logged wholesale.
// Malformed JSON or a non-string value yields empty fields, never an error.
func targetFromArgs(raw []byte) target {
	var a struct {
		Forge string `json:"forge"`
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}
	// A type mismatch on one key aborts only that field; keep what decoded.
	_ = json.Unmarshal(raw, &a)
	return target{Forge: a.Forge, Owner: a.Owner, Repo: a.Repo}
}

type requestRecord struct {
	transport, method, tool string
	target                  target
	duration                time.Duration
	outcome                 string
	status                  int // 0 = not applicable (MCP)
	err                     error
}

// log emits the one line per request: Info for ok, Warn for tool_error, Error
// for transport_error. Callers leave err nil for tool errors so their text
// (which can echo caller input) is never logged.
func (r requestRecord) log(ctx context.Context) {
	attrs := []slog.Attr{slog.String("transport", r.transport), slog.String("method", r.method)}
	if r.tool != "" {
		attrs = append(attrs, slog.String("tool", r.tool))
	}
	if r.target.Forge != "" {
		attrs = append(attrs, slog.String("forge", r.target.Forge))
	}
	if r.target.Owner != "" {
		attrs = append(attrs, slog.String("owner", r.target.Owner))
	}
	if r.target.Repo != "" {
		attrs = append(attrs, slog.String("repo", r.target.Repo))
	}
	if r.status != 0 {
		attrs = append(attrs, slog.Int("status", r.status))
	}
	attrs = append(attrs, slog.Int64("duration_ms", r.duration.Milliseconds()), slog.String("outcome", r.outcome))
	if r.err != nil {
		attrs = append(attrs, slog.String("err", r.err.Error()))
	}
	level := slog.LevelInfo
	switch r.outcome {
	case outcomeToolError:
		level = slog.LevelWarn
	case outcomeTransportError:
		level = slog.LevelError
	}
	slog.LogAttrs(ctx, level, "request", attrs...)
}
```

- [ ] **Step 4: Run, expect PASS**, then commit: `feat(mcp): request-log record and argument extractor (#327)`

---

### Task 2: MCP receiving middleware

**Files:**
- Modify: `internal/mcp/requestlog.go`
- Modify: `internal/mcp/server.go` (right after `srv := mcp.NewServer(...)`: `srv.AddReceivingMiddleware(requestLogMiddleware)`)
- Modify: `internal/mcp/requestlog_test.go`

- [ ] **Step 1: Write the failing tests** (add to `requestlog_test.go`; add import `github.com/modelcontextprotocol/go-sdk/mcp`)

```go
// callTool connects an in-memory client to NewServer(deps) and calls one tool.
// A *protocol* error comes back as err; a tool error as res.IsError.
func callTool(t *testing.T, deps Deps, name string, args map[string]any) (*mcp.CallToolResult, error) {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := NewServer(deps).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "v0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	return cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
}

func linesFor(lines []map[string]any, method string) []map[string]any {
	var out []map[string]any
	for _, l := range lines {
		if l["method"] == method {
			out = append(out, l)
		}
	}
	return out
}

func TestRequestLog_MCP_OkToolErrorAndTransportError(t *testing.T) {
	lines := captureLogs(t)
	deps := Deps{ClientFor: func(string, string) ForgeReader { return nil }}

	// ok: list_git_forges makes no network call.
	if _, err := callTool(t, deps, "list_git_forges", nil); err != nil {
		t.Fatal(err)
	}
	// tool error: read_file on an unconfigured forge -> IsError result.
	res, err := callTool(t, deps, "read_file", map[string]any{
		"forge": "github", "owner": "o", "repo": "r", "path": "SECRET-PATH-SENTINEL"})
	if err != nil || !res.IsError {
		t.Fatalf("want tool error, got res=%v err=%v", res, err)
	}
	// transport error: unknown tool -> JSON-RPC error.
	if _, err := callTool(t, deps, "no_such_tool", nil); err == nil {
		t.Fatal("want protocol error for unknown tool")
	}

	calls := linesFor(lines(), "tools/call")
	if len(calls) != 3 {
		t.Fatalf("want 3 tools/call lines, got %d: %v", len(calls), calls)
	}
	byTool := map[string]map[string]any{}
	for _, c := range calls {
		byTool[c["tool"].(string)] = c
	}
	if c := byTool["list_git_forges"]; c["outcome"] != "ok" || c["level"] != "INFO" || c["transport"] != "mcp" {
		t.Errorf("ok line: %v", c)
	}
	if c := byTool["read_file"]; c["outcome"] != "tool_error" || c["level"] != "WARN" ||
		c["forge"] != "github" || c["owner"] != "o" || c["repo"] != "r" {
		t.Errorf("tool_error line: %v", c)
	}
	if c := byTool["no_such_tool"]; c["outcome"] != "transport_error" || c["level"] != "ERROR" || c["err"] == nil {
		t.Errorf("transport_error line: %v", c)
	}
	if _, has := byTool["list_git_forges"]["duration_ms"]; !has {
		t.Error("duration_ms missing")
	}
}

func TestRequestLog_MCP_NeverLogsArguments(t *testing.T) {
	lines := captureLogs(t)
	deps := Deps{ClientFor: func(string, string) ForgeReader { return nil }}
	_, _ = callTool(t, deps, "read_file", map[string]any{
		"forge": "github", "owner": "o", "repo": "r", "path": "SECRET-PATH-SENTINEL", "token": "SECRET-TOKEN-SENTINEL"})
	raw, _ := json.Marshal(lines())
	for _, s := range []string{"SECRET-PATH-SENTINEL", "SECRET-TOKEN-SENTINEL"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatalf("log output leaked %q: %s", s, raw)
		}
	}
}

func TestRequestLog_MCP_OneLinePerRequest(t *testing.T) {
	lines := captureLogs(t)
	deps := Deps{ClientFor: func(string, string) ForgeReader { return nil }}
	_, _ = callTool(t, deps, "list_git_forges", nil)
	got := lines()
	for _, l := range got {
		if l["msg"] != "request" {
			t.Errorf("unexpected non-request line: %v", l)
		}
	}
	if n := len(linesFor(got, "tools/call")); n != 1 {
		t.Fatalf("want exactly 1 tools/call line, got %d", n)
	}
}
```

- [ ] **Step 2: Run, expect FAIL** (no lines emitted): `go test ./internal/mcp/ -run TestRequestLog_MCP -count=1`

- [ ] **Step 3: Implement** — add import `github.com/modelcontextprotocol/go-sdk/mcp` to `requestlog.go` and append:

```go
// requestLogMiddleware logs one line per JSON-RPC request the server handles.
// Registered once in NewServer, so the static and OAuth handlers share it.
func requestLogMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		start := time.Now()
		res, err := next(ctx, method, req)

		rec := requestRecord{transport: "mcp", method: method, outcome: outcomeOK}
		if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil {
			rec.tool = p.Name
			rec.target = targetFromArgs(p.Arguments)
		}
		if err != nil {
			rec.outcome, rec.err = outcomeTransportError, err
		} else if r, ok := res.(*mcp.CallToolResult); ok && r != nil && r.IsError {
			rec.outcome = outcomeToolError
		}
		rec.duration = time.Since(start)
		rec.log(ctx)
		return res, err
	}
}
```

In `server.go`, after `srv := mcp.NewServer(...)`, add `srv.AddReceivingMiddleware(requestLogMiddleware)`.

If a test shows `tool` empty on `tools/call`, the server-side params type differs from `*mcp.CallToolParamsRaw`: print `req.GetParams()` with `%T` and adapt the type assertion (the one SDK detail not verified offline; `Server.AddReceivingMiddleware` itself exists at go-sdk v1.6.1 `mcp/server.go:1352`).

- [ ] **Step 4: Run, expect PASS**; also `go test ./cmd/bridge/ -count=1` (the stateless-contract test goes through `NewServer`). Commit: `feat(mcp): log one line per MCP request (#327)`

---

### Task 3: REST logging

**Files:**
- Modify: `internal/mcp/requestlog.go` (`statusRecorder`)
- Modify: `internal/mcp/rest.go`
- Modify: `internal/mcp/requestlog_test.go`

- [ ] **Step 1: Write the failing tests** (reuse `restRequest` from `rest_test.go`; add imports `net/http`, `net/http/httptest`, `strings`)

```go
func oneLine(t *testing.T, lines []map[string]any) map[string]any {
	t.Helper()
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 log line, got %d: %v", len(lines), lines)
	}
	return lines[0]
}

func TestRequestLog_REST(t *testing.T) {
	nilClient := Deps{ClientFor: func(string, string) ForgeReader { return nil }}
	cases := []struct {
		name      string
		deps      Deps
		tool      string
		body      string
		status    int
		outcome   string
		level     string
		wantForge string
	}{
		{"handler error is tool_error", nilClient, "read_file",
			`{"forge":"github","owner":"o","repo":"r","path":"p"}`, 500, "tool_error", "WARN", "github"},
		{"invalid input is tool_error", nilClient, "search_code", `{"owner":"x","query":"q"}`, 400, "tool_error", "WARN", ""},
		{"unknown tool is transport_error", nilClient, "nope", `{}`, 404, "transport_error", "ERROR", ""},
		{"malformed JSON is transport_error", nilClient, "read_file", `{not json`, 400, "transport_error", "ERROR", ""},
		{"read-only put_file is transport_error", Deps{ReadOnly: true}, "put_file", `{}`, 403, "transport_error", "ERROR", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := captureLogs(t)
			w := restRequest(t, tc.deps, tc.tool, tc.body)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.status, w.Body.String())
			}
			l := oneLine(t, lines())
			if l["transport"] != "rest" || l["method"] != "POST" || l["tool"] != tc.tool ||
				l["status"] != float64(tc.status) || l["outcome"] != tc.outcome || l["level"] != tc.level {
				t.Errorf("line wrong: %v", l)
			}
			if tc.wantForge != "" && l["forge"] != tc.wantForge {
				t.Errorf("forge = %v, want %s", l["forge"], tc.wantForge)
			}
		})
	}
}

func TestRequestLog_REST_OkAndWrongMethod(t *testing.T) {
	lines := captureLogs(t)
	deps := Deps{ClientFor: func(string, string) ForgeReader { return nil }}
	// search_code with empty DefaultOwners succeeds with no results. If it does
	// not in this codebase, use any REST tool that succeeds with the in-package
	// fakes rest_test.go already uses.
	w := restRequest(t, deps, "search_code", `{"query":"q"}`)
	if w.Code != 200 {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	l := oneLine(t, lines())
	if l["outcome"] != "ok" || l["level"] != "INFO" || l["status"] != float64(200) {
		t.Errorf("ok line: %v", l)
	}

	lines2 := captureLogs(t)
	r := httptest.NewRequest(http.MethodGet, "/api/tools/read_file", nil)
	RESTHandler(deps).ServeHTTP(httptest.NewRecorder(), r)
	l = oneLine(t, lines2())
	if l["method"] != "GET" || l["status"] != float64(405) || l["outcome"] != "transport_error" {
		t.Errorf("405 line: %v", l)
	}
}

func TestRequestLog_REST_NeverLogsBodyAndHandlerStillSeesIt(t *testing.T) {
	lines := captureLogs(t)
	deps := Deps{ClientFor: func(string, string) ForgeReader { return nil }}
	w := restRequest(t, deps, "read_file",
		`{"forge":"github","owner":"o","repo":"r","path":"SECRET-PATH-SENTINEL","token":"SECRET-TOKEN-SENTINEL"}`)
	// The handler decoded the buffered body: the error names the forge.
	if !strings.Contains(w.Body.String(), `forge \"github\" not configured`) {
		t.Fatalf("handler did not see the body: %s", w.Body.String())
	}
	raw, _ := json.Marshal(lines())
	for _, s := range []string{"SECRET-PATH-SENTINEL", "SECRET-TOKEN-SENTINEL"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatalf("log output leaked %q: %s", s, raw)
		}
	}
}
```

- [ ] **Step 2: Run, expect FAIL** (no lines).

- [ ] **Step 3: Implement**

`requestlog.go` addition (import `net/http`):

```go
// statusRecorder captures the status code and whether a tool handler ran.
type statusRecorder struct {
	http.ResponseWriter
	status  int
	invoked bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
```

`rest.go`: rename the existing `ServeHTTP` to `func (h *restHandler) serve(w http.ResponseWriter, r *http.Request)` (body unchanged) and add:

```go
func (h *restHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	tool := strings.TrimPrefix(r.URL.Path, "/api/tools/")

	// Buffer the body so forge/owner/repo can be read for the log line, then
	// hand the handler an identical copy. The body itself is never logged.
	var tgt target
	if r.Method == http.MethodPost && r.Body != nil {
		if body, err := io.ReadAll(r.Body); err == nil {
			tgt = targetFromArgs(body)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
	}

	rec := &statusRecorder{ResponseWriter: w}
	h.serve(rec, r)

	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	outcome := outcomeOK
	switch {
	case status < 400:
	case rec.invoked:
		outcome = outcomeToolError
	default:
		outcome = outcomeTransportError
	}
	requestRecord{transport: "rest", method: r.Method, tool: tool, target: tgt,
		duration: time.Since(start), outcome: outcome, status: status}.log(r.Context())
}
```

In `restCall`, immediately before `_, out, err := handle(r.Context(), nil, in)`, add:

```go
	if rr, ok := w.(*statusRecorder); ok {
		rr.invoked = true
	}
```
Imports in `rest.go`: `bytes`, `io`, `time`.

- [ ] **Step 4: Run** `go test ./internal/mcp/ ./cmd/bridge/ -race -count=1`, expect PASS (existing REST tests stay green). Commit: `feat(mcp): log one line per REST tool request (#327)`

---

### Task 4: Docs and changelog

**Files:**
- Modify: `docs/mcp-cheatsheet.md` (new short section after the audit-log paragraph, around lines 50-52)
- Modify: `CHANGELOG.md` (`## [Unreleased]` / `### Added`)

- [ ] **Step 1:** Add to the cheatsheet:

```markdown
### Request log

Every MCP request and every REST `/api/tools/` request writes one line when it
completes: `method`, `tool`, `forge`/`owner`/`repo` (when the call names them),
`duration_ms` and `outcome` (`ok` Info, `tool_error` Warn, `transport_error`
Error); REST adds `status`. Arguments, bodies and tokens are never logged.
Info lines need `-v` (`bridge -v mcp serve`): without it only Error lines are
written. Requests refused by bearer auth (401) are not logged.
```

- [ ] **Step 2:** CHANGELOG entry under Unreleased / Added:
`- \`bridge mcp serve\` / \`bridge serve\`: **one log line per request** — method, tool, forge/owner/repo, duration and outcome (ok / tool error / transport error) for MCP calls and the REST \`/api/tools/\` surface; never arguments, bodies or tokens. (#327)`

- [ ] **Step 3:** Final gate: `gofmt -l .` empty, `go vet ./...`, `go test -race ./...`. Commit: `docs(mcp): document the request log (#327)`
