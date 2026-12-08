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
