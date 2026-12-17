# MCP write tools: idempotency key and request_id (#405)

## Why

A write through `bridge mcp serve` can hang until the client times out. Two
observed cases (issue #405 and its comments):

- **(a)** the write landed, only the response was lost (`add_labels` on #403,
  2026-11-23);
- **(b)** the call never reached the forge (`add_labels` 2026-11-24,
  `put_file` 2026-11-25).

For naturally idempotent writes a blind retry is harmless. For `create_issue`
and `comment_issue` it is not — a retry after (a) creates a duplicate. Unattended
callers (flowhub `IForgeSink`, the bot, autopilot sessions) have no human to
notice. The caller needs (1) a way to retry safely and (2) a way to find out
afterwards whether a call arrived at all.

## Goals

- `create_issue` and `comment_issue` accept an optional `idempotency_key`. A
  repeat with the same key returns the recorded result with `replayed: true`
  and makes no forge call.
- Every write tool's response carries a `request_id`; the same id is in the
  request log line (#327) and in an audit entry written **before** the forge
  call, so a hung call leaves a trace.
- Tool descriptions say which writes are safe to retry and which need the key.

## Non-goals

- Root cause of the hang itself.
- Keys on `put_file` (guarded by `sha`), `add_labels`, `set_milestone`,
  `close_issue`, `update_issue`, `update_repo`, `create_repo` — all are
  naturally idempotent or already refuse a repeat (`create_repo` fails with
  `ErrRepoExists`).
- A configurable TTL or a key-listing tool.

## Anti-goals

- A replay that silently returns a *different* call's result (same key, other
  arguments).
- A key that is only remembered in memory: the 2026-11-24 incident needed a
  connector restart, which would forget every key and reopen case (a).

## Approaches considered

1. **In-memory map in `Deps`.** Smallest. Rejected: lost on restart (anti-goal),
   and `bridge serve` and `bridge mcp serve` are separate processes that both
   build `Deps` via `buildMCPDeps` (`cmd/bridge/mcp.go:262-285`).
2. **One JSON file beside the audit log, guarded by `store.AcquireLock`.**
   Survives restarts, shared by both processes, reuses existing helpers
   (`internal/store/files.go:11` `AtomicWrite`, `internal/store/lock_unix.go:25`
   `AcquireLock`, with a Windows twin). **Chosen.**
3. **Look the result up on the forge** (search for an issue with the same
   title / a marker in the body). Rejected: needs a forge read per write, a
   marker in user-visible content, and search indexing lag makes it racy.

## Design

### Package `internal/idempotency`

A file-backed store: `<state-dir>/idempotency.json`, lock file
`<state-dir>/idempotency.lock`, where `<state-dir>` is the directory of the
audit log (`auditLogPath()`, `cmd/bridge/mcp.go:230`). Every operation takes
the lock, reads the file, mutates, prunes expired entries, `AtomicWrite`s,
releases.

Record, keyed by `scope + "\x00" + key` where scope is
`forge/owner/repo/tool`:

```go
type Record struct {
    State       string          // "pending" | "done"
    Fingerprint string          // sha256 hex of the call's arguments
    RequestID   string          // request that reserved/completed it
    Result      json.RawMessage // tool output, set when done
    Expires     time.Time
}
```

API (clock injected for tests):

```go
func Open(dir string, ttl time.Duration, now func() time.Time) (*Store, error)
func (s *Store) Reserve(scope Scope, key, fingerprint, requestID string) (Reservation, error)
func (s *Store) Complete(scope Scope, key string, result json.RawMessage) error
func (s *Store) Abandon(scope Scope, key string) error
```

`Reserve` outcomes:

| Existing record | Result |
|---|---|
| none, or expired | writes `pending`, returns `Reservation{Fresh: true}` |
| `done`, same fingerprint | `Reservation{Replay: true, Result, RequestID}` — no write |
| `pending`, same fingerprint | `ErrInProgress` — the first call is still running or its outcome is unknown |
| any state, other fingerprint | `ErrKeyReused` |

TTL: 24 h (constant `DefaultTTL`). A `pending` record left behind by a crash
expires with the same TTL; until then the key refuses to write, which is the
safe direction.

### Handler flow (`create_issue`, `comment_issue`)

Only when `confirm=true` and `idempotency_key != ""`:

1. Validate key: 1–64 bytes, else `invalidInput(...)` (REST → 400).
2. If `Deps.Idempotency == nil` → error "idempotency_key given but this server
   has no idempotency store" (fail closed; never write unguarded when the caller
   asked for a guard).
3. `Reserve`. Replay → unmarshal the stored output, set `Replayed: true`,
   `OriginalRequestID`, current `RequestID`, audit `outcome: "replayed"`,
   return. `ErrInProgress` / `ErrKeyReused` → return wrapped error, no forge
   call.
4. Forge call. On error → `Abandon` (so a retry may write), return the error.
5. On success → `Complete` with the marshalled output. If `Complete` fails,
   still return the success (the write happened); log `slog.Warn`. The record
   stays `pending`, so a retry gets `ErrInProgress` rather than a duplicate.

Fingerprint inputs: `create_issue` → title, body, milestone; `comment_issue` →
issue_number, body. Draft calls (`confirm=false`) ignore the key entirely.

Without a key, behaviour is unchanged apart from the additive `request_id`.

### request_id

- Generated as 16 random bytes hex (`crypto/rand`) by `requestLogMiddleware`
  (MCP) and `restHandler.ServeHTTP` (REST), stored on the context
  (`withRequestID` / `requestIDFrom`), and added as `request_id` to the request
  log line.
- `requestIDFrom` generates a fresh id if none is on the context, so handlers
  called directly (tests) still get one.
- Every write tool output gains `request_id` (all nine: `create_issue`,
  `create_repo`, `update_repo`, `close_issue`, `update_issue`, `set_milestone`,
  `add_labels`, `comment_issue`, `put_file`), drafts included.

### Audit

`audit.Entry` gains `RequestID` and `IdempotencyKey`; both are written **only
when non-empty**, so existing lines and `internal/audit/audit_test.go` keep
their shape. Every confirmed write emits `outcome: "started"` immediately
before the forge call, then its existing success/error/partial entry with the
same `request_id`. The key is logged because it is the one identifier a client
that lost the response still knows.

### Tool descriptions

- `add_labels`, `set_milestone`, `close_issue`, `update_issue`, `update_repo`:
  append "Naturally idempotent: safe to retry after a timeout."
- `create_issue`, `comment_issue`: append "Not idempotent: pass
  idempotency_key (≤64 chars) to make a retry after a timeout safe; a repeat
  returns the first result with replayed=true."
- All write tools: "The response carries request_id, also in the server log."

### Docs

`docs/mcp-cheatsheet.md` gains a "Retrying after a timeout" section. The
FACTORY-MAP "Known bridge quirks" entry lives in
`freaxnx01/agent-workflow` and cannot be edited from this repo's PR; it is a
manual post-merge step.

## Reversibility

No one-way door: the new input is optional, the response and audit fields are
additive, the store is a local cache file that can be deleted at any time.

## Left to the builder

Exact helper names, error message wording, and whether the fingerprint helper
lives in `internal/mcp` or `internal/idempotency`.
