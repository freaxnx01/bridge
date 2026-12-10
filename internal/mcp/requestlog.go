package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Outcomes a request can end in. They select the log level: ok → Info,
// tool_error → Warn, transport_error → Error, except for a 4xx refused before
// any tool ran, which is a caller mistake and logs at Warn.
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
	// A malformed body or a type mismatch on one key leaves that field at its
	// zero value and keeps whatever else decoded — which is exactly what the log
	// line wants. There is no caller to report this to: logging is observation,
	// not validation, and the request itself is decoded and rejected elsewhere.
	_ = json.Unmarshal(raw, &a)
	return target{Forge: a.Forge, Owner: a.Owner, Repo: a.Repo}
}

// requestRecord is one request's worth of log fields, filled in as the request
// completes and written by log.
type requestRecord struct {
	transport, method, tool string
	target                  target
	duration                time.Duration
	outcome                 string
	status                  int // 0 = not applicable (MCP)
	err                     error
}

// log emits the one line per request: Info for ok, Warn for tool_error, Error
// for transport_error — but Warn when that transport_error is a 4xx, because a
// wrong method, an unknown tool or an undecodable body is the caller's mistake
// and journal-based alerting must not read a routine probe as a server fault.
// Callers leave err nil for tool errors so their text (which can echo caller
// input) is never logged.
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
	switch {
	case r.outcome == outcomeToolError:
		level = slog.LevelWarn
	case r.outcome == outcomeTransportError && r.status >= 400 && r.status < 500:
		level = slog.LevelWarn
	case r.outcome == outcomeTransportError:
		level = slog.LevelError
	}
	slog.LogAttrs(ctx, level, "request", attrs...)
}

// requestLogMiddleware logs one line per JSON-RPC request the server handles —
// initialize, tools/list, tools/call, ping and notifications alike, so the
// journal shows that a request arrived at all, not only what it did. It is
// registered once in NewServer, which is how the static and OAuth handlers
// (cmd/bridge/mcp.go) end up sharing it.
func requestLogMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		start := time.Now()
		res, err := next(ctx, method, req)

		rec := requestRecord{transport: "mcp", method: method, outcome: outcomeOK}
		if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && params != nil {
			rec.tool = params.Name
			rec.target = targetFromArgs(params.Arguments)
		}
		// The go-sdk turns a tool handler's returned error into IsError, so that —
		// not err — is where a forge failure lands. Its text can echo caller
		// input, so only the outcome is logged. A non-nil err is protocol-level
		// (unknown tool, invalid params) and does carry its text.
		if result, ok := res.(*mcp.CallToolResult); ok && result != nil && result.IsError {
			rec.outcome = outcomeToolError
		}
		if err != nil {
			rec.outcome, rec.err = outcomeTransportError, err
		}
		rec.duration = time.Since(start)
		rec.log(ctx)
		return res, err
	}
}

// statusRecorder captures the response status for the REST log line, and
// whether a tool handler actually ran: a 400 from a tool's input validation and
// a 400 from an undecodable body are the same status but not the same outcome.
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
