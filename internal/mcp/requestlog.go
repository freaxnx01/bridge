package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// Outcomes a request can end in. They select the log level: ok → Info,
// tool_error → Warn, transport_error → Error.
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
