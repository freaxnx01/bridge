package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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

func TestTargetFromArgs_VariousArguments_KeepsOnlyForgeOwnerRepo(t *testing.T) {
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

func TestRequestRecordLog_EachOutcome_LevelsAndFields(t *testing.T) {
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
		name, _ := c["tool"].(string)
		byTool[name] = c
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

func TestRequestLog_MCP_NonTargetArguments_NeverLogged(t *testing.T) {
	lines := captureLogs(t)
	deps := Deps{ClientFor: func(string, string) ForgeReader { return nil }}
	_, _ = callTool(t, deps, "read_file", map[string]any{
		"forge": "github", "owner": "o", "repo": "r", "path": "SECRET-PATH-SENTINEL", "token": "SECRET-TOKEN-SENTINEL"})
	raw, err := json.Marshal(lines())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"SECRET-PATH-SENTINEL", "SECRET-TOKEN-SENTINEL"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatalf("log output leaked %q: %s", s, raw)
		}
	}
}

func TestRequestLog_MCP_OneCall_LogsExactlyOneLine(t *testing.T) {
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
