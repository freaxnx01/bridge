# One log line per MCP / REST tool request (#327) — design

## Why

`bridge mcp serve` logs nothing per request: the journal holds only the startup
line (`cmd/bridge/mcp.go:348`). On 2026-10-01 `get_issue` / `list_issues` hung
125-131 s for a Claude Desktop client and nobody could tell whether the calls
ever reached the server. The audit log covers confirmed writes only
(`docs/mcp-cheatsheet.md:50`).

## Goals

1. Every request that reaches the MCP server emits **one** `slog` line on
   completion: method, tool name (for `tools/call`), forge/owner/repo where the
   arguments carry them, duration, outcome.
2. The same line for the REST `/api/tools/{name}` surface, plus the HTTP status.
3. Static and OAuth auth modes behave identically (both build the server via
   `imcp.NewServer`).
4. Nothing sensitive is logged: no arguments, no bodies, no tokens.

## Non-goals

- No new log destination, level flag or format. The line goes through the
  default `slog` logger like every other line.
- No request logging for requests the bearer middleware rejects (401) or for
  the OAuth/discovery routes.
- No metrics, tracing or in-flight ("started") line.

## Design

### MCP path

`imcp.NewServer` (`internal/mcp/server.go`) registers one receiving middleware,
`requestLogMiddleware`, via `srv.AddReceivingMiddleware`. It wraps every
JSON-RPC method the server handles (`initialize`, `tools/list`, `tools/call`,
`ping`, notifications). It times `next`, then logs once:

| attr          | value |
|---------------|-------|
| msg           | `request` |
| `transport`   | `mcp` |
| `method`      | JSON-RPC method, e.g. `tools/call` |
| `tool`        | tool name, only for `tools/call` |
| `forge`, `owner`, `repo` | only when present as top-level string arguments |
| `duration_ms` | integer milliseconds |
| `outcome`     | `ok`, `tool_error` or `transport_error` |
| `err`         | only on `transport_error` |

Outcome and level:

- `next` returned an error (protocol-level: unknown tool, invalid params,
  JSON-RPC error) -> `transport_error`, **Error**, with `err`.
- `next` returned a `*CallToolResult` with `IsError` -> `tool_error`, **Warn**.
  The go-sdk turns a handler's returned error into `IsError=true`
  (`server.go:343-349` in go-sdk v1.6.1), so this is where forge failures land.
  The error text is not logged (it can echo caller input).
- otherwise -> `ok`, **Info**.

Forge/owner/repo are read by decoding the raw `tools/call` arguments into a
three-field struct of strings. Any other key is ignored and never copied.

### REST path

`restHandler.ServeHTTP` (`internal/mcp/rest.go`) buffers the request body under
an `http.MaxBytesReader` cap (1 MiB — buffering is what the streaming decoder
used to make unnecessary, so the bound replaces its fail-on-first-bad-byte),
restores it for the handler, wraps the `ResponseWriter` in a status recorder,
and logs once after the switch returns: `transport=rest`, `method=POST`,
`tool` (from the path), `forge/owner/repo` (same extractor), `status`,
`duration_ms`, `outcome`.

- 2xx -> `ok`, **Info**.
- The handler ran and returned an error (400 invalid input, 500) ->
  `tool_error`, **Warn**.
- The request never reached a tool (405 method, 404 unknown tool, 403
  read-only put_file, 400 malformed or over-cap body) -> `transport_error`,
  **Warn** (see A8: a 4xx is the caller's mistake; Error is for the rest).

Distinguishing the two 400s: the status alone is not enough, so `restCall`
marks the status recorder `invoked` right before it calls the shared handler.
The log line never carries the error text.

### Where the line is emitted

Both transports resolve the logger as `slog.Default()` at log time, so the
logger installed by `rootCmd.PersistentPreRunE` (`cmd/bridge/root.go:48`) is the
one used. Tests inject a logger.

## Assumptions

- **A1** [confirmed] Request paths: static and OAuth MCP handlers and the REST
  `/api/tools/` surface, same fields, REST adds the HTTP status. Answer:
  "MCP + REST: log the static and OAuth MCP handlers and the REST /api/tools/
  surface the same way (same fields; REST adds the HTTP status)."
- **A2** [confirmed] Levels. Answer: "Info for all: every request at Info, tool
  errors at Warn, transport errors at Error."
- **A3** [high] Implemented as a go-sdk receiving middleware in `NewServer`,
  not an `http.Handler` wrapper around `newStreamableHandler`.
  Rejected: HTTP wrapper — it would have to parse JSON-RPC bodies itself, and
  a batch or a notification would need special-casing. `cmd/bridge/mcp.go:158`
  and `:199` both reach `NewServer` callers, so one registration covers both
  auth modes; `Server.AddReceivingMiddleware` exists at go-sdk v1.6.1
  `mcp/server.go:1352`.
- **A4** [high] Only forge/owner/repo are extracted from arguments; no other
  argument key is ever logged. Rejected: logging a redacted argument map. The
  issue says "never log arguments wholesale".
- **A5** [med] One line on completion, no "started" line. Rejected: a start line
  plus an end line, which would show a hung call that never returns. The issue
  asks for one line; forge clients time out at 15 s
  (`internal/forge/github.go:30`), so a call that never completes at all is
  unlikely, and a completion line still carries the duration of a slow one.
- **A6** [med] Every JSON-RPC method is logged (initialize, tools/list, ping,
  notifications), not only `tools/call`. Rejected: tools/call only. The 2026-10-01
  diagnosis needed to know whether requests arrived at all; the stateless
  transport (`cmd/bridge/mcp.go:139`) makes `initialize` per-request noise, but
  a uniform rule is simpler and the volume is small.
- **A7** [med] Tool-error text is not logged; transport errors log `err`.
  Rejected: logging every error text. Tool errors can echo caller input
  (invalid-input messages), which the "no arguments" rule forbids; the audit log
  already records confirmed-write errors.
- **A8** [med] REST requests rejected before a tool runs (404/405/403/malformed
  JSON) are `transport_error` — but at **Warn**, not Error: a caller mistake must
  not reach journal-based alerting as a server fault. Error is kept for a
  transport failure that is not a 4xx (an MCP protocol error, a 5xx). Rejected:
  a fourth outcome, which would have split one failure class across two names.
- **A9** [med] Requests refused by the bearer middleware (401) are not logged.
  Rejected: wrapping outermost. The middleware sits outside the code this change
  touches (`sdkauth.RequireBearerToken`, `cmd/bridge/mcp.go:158,199`) and the
  issue is about requests that reached the server.
- **A10** [med] No change to log-level wiring. Without `-v` the default logger
  is **silent at every level** (`cmd/bridge/logging.go:20-26` sets the stderr
  threshold above Error), so the whole request log — Error lines included —
  appears only under `bridge -v mcp serve` / `bridge -v serve`. The startup line
  is Info too and was visible in the 2026-10-01 journal, so the deployment
  already passes `-v`. Rejected: forcing Info for the MCP server. The docs say
  plainly that an empty journal means the flag is missing.
- **A11** [high] Field names are snake_case (`duration_ms`, `transport`) to match
  existing lines such as `read_only` and `auth_mode` (`cmd/bridge/mcp.go:348`).

## Consequences

- Journal volume grows by one line per request; Claude Desktop sessions in
  stateless mode add `initialize` and `tools/list` lines per tool call.
- REST bodies are now read into memory before dispatch to extract
  forge/owner/repo (put_file bodies included); the handler previously streamed
  them. Sizes are small (file contents for put_file) and bounded by the
  server's 30 s `ReadTimeout`, but there is still no body-size cap.
- 401s stay invisible in the journal (A9).

## Testing

- Unit: argument extractor (present, absent, non-string values, malformed JSON,
  extra keys ignored).
- MCP: an in-memory client calls a read tool, a failing tool and an unknown tool
  against `NewServer`; a buffer logger captures the lines. Assert fields,
  outcomes, levels, and that a sentinel argument value never appears.
- REST: ok, handler error, invalid input, unknown tool, wrong method, read-only
  put_file; assert status, outcome, level and that body content never appears.
