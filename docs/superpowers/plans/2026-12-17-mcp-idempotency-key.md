# MCP Idempotency Key and request_id Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let `create_issue` / `comment_issue` callers retry safely after a lost response via an optional `idempotency_key`, and give every write a `request_id` that is logged before the forge call.

**Architecture:** A new `internal/idempotency` package persists key → result records in one JSON file beside the audit log, guarded by `store.AcquireLock` so `bridge serve` and `bridge mcp serve` share it. A `request_id` is minted per request in the MCP middleware / REST handler, carried on the context, echoed in every write tool's output, the request log line, and a new `started` audit entry written before the forge call.

**Tech Stack:** Go (stdlib `crypto/rand`, `crypto/sha256`, `encoding/json`), existing `internal/store`, `internal/audit`, `github.com/modelcontextprotocol/go-sdk`.

**Spec:** [`docs/superpowers/specs/2026-12-17-mcp-idempotency-key-design.md`](../specs/2026-12-17-mcp-idempotency-key-design.md)

## Global Constraints

- No new Go modules; `go.mod` unchanged.
- `idempotency_key`: optional, 1–64 **bytes**; only honoured when `confirm=true`; only on `create_issue` and `comment_issue`.
- TTL: `24 * time.Hour` (`idempotency.DefaultTTL`), not configurable.
- Store files: `<dir of auditLogPath()>/idempotency.json` and `<same dir>/idempotency.lock`.
- Scope of a key: (forge, owner, repo, tool).
- Without a key, behaviour is unchanged apart from the additive `request_id` output field and audit lines.
- `audit.Entry.RequestID` / `IdempotencyKey` are written to the JSON line **only when non-empty**; `internal/audit/audit_test.go` must pass unmodified.
- Tool-error text and arguments are still never logged; `request_id` and `idempotency_key` are the only new logged values.
- Hand-rolled fakes only; table-driven tests; `go test -race ./...`, `gofmt -l .`, `go vet ./...`, `golangci-lint run` clean.

## Review Focus

1. **Key of exactly 64 bytes vs 65, multi-byte runes** — 64 bytes accepted, 65 rejected as invalid input, counted in bytes not runes. Test in Task 5.
2. **Two concurrent reserves of the same key** (client retry while first call is still in flight) — exactly one forge call; the other gets `ErrInProgress`. Test in Task 2 (goroutines, `-race`) and Task 5 (handler level, pending record).
3. **Same key, different arguments** (e.g. `comment_issue` on another issue number) — `ErrKeyReused`, no forge call, no replay of the wrong result. Test in Task 5.
4. **Corrupt / truncated `idempotency.json`** — keyed calls return an error and do not write; unkeyed calls never open the store and keep working. Test in Task 2 (store returns error) and Task 5 (unkeyed call with a corrupt store succeeds).
5. **Draft call (`confirm=false`) with a key** — no record is created, so a later confirmed call with that key writes. Test in Task 5.

---

### Task 1: Optional request_id / idempotency_key on audit entries

**Files:** `internal/audit/audit.go`, `internal/audit/audit_test.go`

**Interfaces:**
- Produces: `audit.Entry` gains `RequestID string` and `IdempotencyKey string`. `Outcome` doc comment gains `"started"` and `"replayed"`.

- [ ] **Step 1: Write the failing test** (new test, existing tests untouched)

```go
func TestLogger_Log_RequestIDAndKeyOnlyWhenSet(t *testing.T) {
    path := filepath.Join(t.TempDir(), "audit.jsonl")
    l, err := Open(path)
    if err != nil { t.Fatal(err) }
    l.Log(Entry{Tool: "create_issue", Outcome: "started", RequestID: "abc", IdempotencyKey: "k1"})
    l.Log(Entry{Tool: "close_issue", Outcome: "success"})
    // parse both lines
    // line 1: got["request_id"] == "abc", got["idempotency_key"] == "k1"
    // line 2: _, has := got["request_id"]; has == false; same for "idempotency_key"
}
```

- [ ] **Step 2: Run it** — `go test ./internal/audit -run TestLogger_Log_RequestIDAndKeyOnlyWhenSet` → FAIL (unknown fields).
- [ ] **Step 3: Implement** — add the two fields; in `Log`, `r.AddAttrs(slog.String("request_id", …))` / `"idempotency_key"` only when non-empty.
- [ ] **Step 4: Run** `go test ./internal/audit` → all PASS, including the unchanged 7-key test.
- [ ] **Step 5: Commit** `feat(audit): optional request_id and idempotency_key fields`

### Task 2: `internal/idempotency` file-backed store

**Files:** `internal/idempotency/store.go`, `internal/idempotency/store_test.go`

**Interfaces:**
- Consumes: `store.AcquireLock(path string) (store.Lock, error)`, `store.AtomicWrite(path string, data []byte) error`, `store.ReadFile(path string) ([]byte, error)` (missing file → nil, nil).
- Produces:

```go
const DefaultTTL = 24 * time.Hour
var ErrInProgress = errors.New("a call with this idempotency key is still in progress or its outcome is unknown")
var ErrKeyReused  = errors.New("idempotency key was already used with different arguments")

type Scope struct{ Forge, Owner, Repo, Tool string }

type Reservation struct {
    Replay    bool            // true: Result holds the recorded output; make no write
    Result    json.RawMessage
    RequestID string          // request that completed the recorded call (Replay only)
}

func Open(dir string, ttl time.Duration, now func() time.Time) (*Store, error) // MkdirAll(dir); no file read yet
func (s *Store) Reserve(scope Scope, key, fingerprint, requestID string) (Reservation, error)
func (s *Store) Complete(scope Scope, key string, result json.RawMessage) error
func (s *Store) Abandon(scope Scope, key string) error
func Fingerprint(parts ...string) string // sha256 hex over parts joined with "\x00"
```

Record on disk: `map[string]record` keyed by `forge + "\x00" + owner + "\x00" + repo + "\x00" + tool + "\x00" + key`; `record{State "pending"|"done", Fingerprint, RequestID, Result json.RawMessage, Expires time.Time}`. Every method: acquire `<dir>/idempotency.lock`, read `<dir>/idempotency.json`, drop entries with `Expires <= now()`, mutate, `AtomicWrite`, release (return the release error if nothing else failed). Undecodable file → return `fmt.Errorf("read idempotency store %s: %w", path, err)`, never overwrite it.

Reserve table (spec): none/expired → write pending with `Expires = now()+ttl`, return `Reservation{}`; done + same fingerprint → `Reservation{Replay: true, …}`; pending + same fingerprint → `ErrInProgress`; other fingerprint (any state) → `ErrKeyReused`. `Complete` sets `done` + `Result` and keeps `Expires`. `Abandon` deletes the entry (no-op if absent).

- [ ] **Step 1: Write the failing tests** — table-driven where it fits; inject `now` via a `*time.Time` the test advances.

```go
func TestStore_Reserve_FreshThenCompleteThenReplay(t *testing.T)
// Reserve → Replay false; Complete(result `{"n":42}`); Reserve same key/fp → Replay true,
// string(Result) == `{"n":42}`, RequestID == first request id.
func TestStore_Reserve_PendingSameFingerprint_ErrInProgress(t *testing.T)   // errors.Is(err, ErrInProgress)
func TestStore_Reserve_DifferentFingerprint_ErrKeyReused(t *testing.T)      // both after pending and after done
func TestStore_Reserve_AfterTTL_IsFreshAgain(t *testing.T)                  // advance now by DefaultTTL+time.Second
func TestStore_Abandon_AllowsNewReserve(t *testing.T)
func TestStore_Scope_KeysAreIndependentPerForgeOwnerRepoTool(t *testing.T)  // same key, 4 subtests each changing one field → all fresh
func TestStore_PersistsAcrossOpen(t *testing.T)                             // Open, Reserve+Complete, Open again same dir → Replay
func TestStore_Reserve_Concurrent_ExactlyOneFresh(t *testing.T)             // 8 goroutines, same key/fp: 1 fresh, 7 ErrInProgress
func TestStore_CorruptFile_ReturnsErrorAndKeepsFile(t *testing.T)           // write "{not json" → Reserve err != nil; file bytes unchanged
func TestFingerprint_SeparatesParts(t *testing.T)                           // Fingerprint("a","bc") != Fingerprint("ab","c")
```

- [ ] **Step 2: Run** `go test ./internal/idempotency` → FAIL (package missing).
- [ ] **Step 3: Implement** `store.go` per Interfaces above.
- [ ] **Step 4: Run** `go test -race ./internal/idempotency` → PASS.
- [ ] **Step 5: Commit** `feat(idempotency): file-backed key store with TTL`

### Task 3: request_id on the context and in the request log line

**Files:** `internal/mcp/requestid.go`, `internal/mcp/requestlog.go`, `internal/mcp/rest.go`, `internal/mcp/requestlog_test.go`

**Interfaces:**
- Produces:

```go
func newRequestID() string                                      // 16 bytes crypto/rand, hex (32 chars)
func withRequestID(ctx context.Context, id string) context.Context
func requestIDFrom(ctx context.Context) string                  // id on ctx, else newRequestID()
```

`requestRecord` gains `requestID string`, logged as `request_id` when non-empty. `requestLogMiddleware` mints the id **before** calling `next` and passes `withRequestID(ctx, id)` to `next`; `restHandler.ServeHTTP` does the same via `r.WithContext` before `h.serve`.

- [ ] **Step 1: Write the failing tests**

```go
func TestRequestID_FromContext_ReturnsStoredOrFresh(t *testing.T)
// withRequestID(ctx,"x") → "x"; background ctx → len 32, two calls differ.
func TestRequestLog_MCP_LineCarriesRequestIDSeenByHandler(t *testing.T)
// drive requestLogMiddleware with a next that records requestIDFrom(ctx);
// the logged line's "request_id" == recorded id, len 32.
func TestRequestLog_REST_LineCarriesRequestID(t *testing.T)
// POST /api/tools/read_file via RESTHandler; line has non-empty "request_id".
```

- [ ] **Step 2: Run** `go test ./internal/mcp -run 'RequestID|RequestLog_.*RequestID'` → FAIL.
- [ ] **Step 3: Implement** as in Interfaces. `newRequestID` = `hex.EncodeToString` of a `[16]byte` filled by `crypto/rand.Read`; since Go 1.24 that call is documented never to return an error, so state that in a comment instead of adding an error path.
- [ ] **Step 4: Run** `go test -race ./internal/mcp` → PASS.
- [ ] **Step 5: Commit** `feat(mcp): request_id per request, logged and on the context`

### Task 4: request_id in every write output and a `started` audit entry before the forge call

**Files:** `internal/mcp/tools_write.go`, `internal/mcp/milestone.go`, `internal/mcp/tools_write_test.go`, `internal/mcp/milestone_test.go`

**Interfaces:**
- Consumes: `requestIDFrom(ctx)` (Task 3), `audit.Entry.RequestID` (Task 1).
- Produces: `RequestID string \`json:"request_id,omitempty"\`` on `createIssueOutput`, `createRepoOutput`, `updateRepoOutput`, `closeIssueOutput`, `updateIssueOutput`, `setMilestoneOutput`, `addLabelsOutput`, `commentIssueOutput`, `putFileOutput` — set on drafts and results. Every confirmed write logs `audit.Entry{…, Outcome: "started", RequestID: id}` immediately before the forge write call (for `put_file`: before `PutFile`, after the `GetFile` check; for `update_repo`: once, before the first write), and sets `RequestID: id` on its existing success/error/partial/refused entries.

- [ ] **Step 1: Write the failing tests** — one table-driven test over all nine tools:

```go
func TestWriteTools_Confirm_StartedAuditBeforeOutcome_SameRequestID(t *testing.T)
// For each tool: ctx := withRequestID(context.Background(), "rid-1"); call with Confirm: true.
// out.RequestID == "rid-1"; audit file has exactly 2 lines for the tool:
// line[0].outcome == "started", line[1].outcome == "success"; both request_id == "rid-1".
func TestWriteTools_ForgeError_StartedThenError(t *testing.T)
// create_issue with createErr: lines "started","error", same request_id.
func TestWriteTools_Draft_HasRequestIDAndNoAudit(t *testing.T)
// each tool, Confirm false: out.RequestID != "", audit file empty.
```

To prove "before the forge call", give `fakeIssues.CreateIssue` an optional `onCreate func()` hook that reads the audit file and asserts one `started` line is already present.

- [ ] **Step 2: Run** `go test ./internal/mcp -run 'WriteTools_'` → FAIL.
- [ ] **Step 3: Implement** — a small helper `func (d Deps) auditStarted(in target-ish fields, tool, requestID, key string)` is fine; keep each handler's existing shape.
- [ ] **Step 4: Run** `go test -race ./internal/mcp` → PASS (existing audit tests use `strings.Contains`, so the extra `started` line does not break them; if one counts lines, it is asserting old behaviour this task changes on purpose — update its expected count and say so in the commit body).
- [ ] **Step 5: Commit** `feat(mcp): request_id on write outputs, started audit entry before the forge call`

### Task 5: `idempotency_key` on create_issue and comment_issue, wired into Deps

**Files:** `internal/mcp/tools.go`, `internal/mcp/tools_write.go`, `internal/mcp/idempotency.go`, `internal/mcp/idempotency_test.go`, `cmd/bridge/mcp.go`

**Interfaces:**
- Consumes: Task 2's `idempotency.Store`, `Scope`, `Reservation`, `ErrInProgress`, `ErrKeyReused`, `Fingerprint`, `DefaultTTL`; Task 3/4's `requestIDFrom`.
- Produces:
  - `Deps.Idempotency *idempotency.Store` (nil allowed).
  - `createIssueInput.IdempotencyKey` / `commentIssueInput.IdempotencyKey`: `json:"idempotency_key,omitempty" jsonschema:"optional, ≤64 chars: makes a retry after a timeout safe — a repeat with the same key returns the first result with replayed=true and writes nothing"`.
  - `createIssueOutput` / `commentIssueOutput` gain `Replayed bool \`json:"replayed,omitempty"\`` and `OriginalRequestID string \`json:"original_request_id,omitempty"\``.
  - `func validateIdempotencyKey(key string) error` — `len(key) > 64` → `invalidInput(fmt.Errorf("idempotency_key must be at most 64 bytes, got %d", len(key)))`.
  - `buildMCPDeps` opens `idempotency.Open(filepath.Dir(logPath), idempotency.DefaultTTL, time.Now)` and sets `Deps.Idempotency`.

Handler flow exactly as the spec's "Handler flow" section: validate → nil store with key → error → `Reserve` → replay / error / forge call → `Abandon` on forge error → `Complete` on success (`Complete` failure: `slog.Warn` with request_id, still return success). Replay audits `outcome: "replayed"`. Fingerprints: `Fingerprint(title, body, milestone)` and `Fingerprint(strconv.Itoa(issueNumber), body)`. The idempotency branch lives in `internal/mcp/idempotency.go` so both handlers call one generic helper, e.g.

```go
func withIdempotency[Out any](ctx context.Context, d Deps, scope idempotency.Scope, key, fingerprint string,
    write func() (Out, error)) (out Out, replay *idempotency.Reservation, err error)
```

- [ ] **Step 1: Write the failing tests** in `internal/mcp/idempotency_test.go` (store in `t.TempDir()`, controllable clock):

```go
func TestCreateIssue_SameKey_ReplaysWithoutSecondForgeCall(t *testing.T)
// two confirmed calls, same key: createCalled == 1; second out.Replayed, out.Issue.Number == 42,
// out.OriginalRequestID == first out.RequestID.
func TestCommentIssue_SameKey_ReplaysWithoutSecondForgeCall(t *testing.T)   // commentCalled == 1, out.Comment.ID == 7
func TestCreateIssue_KeyExpired_WritesAgain(t *testing.T)                   // advance clock DefaultTTL+1s → createCalled == 2
func TestCreateIssue_KeyScopedPerForgeOwnerRepoTool(t *testing.T)           // same key, other repo → 2 calls; comment_issue same key → own call
func TestCreateIssue_NoKey_UnchangedTwoCalls(t *testing.T)                  // createCalled == 2, Replayed false
func TestCreateIssue_PendingKey_ErrInProgressNoForgeCall(t *testing.T)      // Reserve the key directly first; errors.Is(err, idempotency.ErrInProgress); createCalled == 0
func TestCommentIssue_SameKeyOtherIssue_ErrKeyReused(t *testing.T)          // errors.Is(err, idempotency.ErrKeyReused); commentCalled == 1
func TestCreateIssue_ForgeError_AbandonsSoRetryWrites(t *testing.T)         // first createErr set → error; clear it; retry → createCalled == 2, success
func TestCreateIssue_KeyLength(t *testing.T)                                // table: 64×"a" ok; 65×"a" → errors.Is(err, ErrInvalidInput); 22×"é" (44 bytes) ok; 33×"é" (66 bytes) rejected
func TestCreateIssue_DraftWithKey_RecordsNothing(t *testing.T)              // draft then confirmed with same key → createCalled == 1, Replayed false
func TestCreateIssue_KeyWithoutStore_ErrorsAndDoesNotWrite(t *testing.T)    // Deps.Idempotency nil → err, createCalled == 0
func TestCreateIssue_CorruptStore_UnkeyedStillWorks(t *testing.T)           // corrupt idempotency.json; unkeyed call succeeds; keyed call errors, createCalled == 1
func TestCreateIssue_Replay_AuditsReplayedWithKey(t *testing.T)             // audit line outcome "replayed", idempotency_key set
```

- [ ] **Step 2: Run** `go test ./internal/mcp -run 'CreateIssue_|CommentIssue_'` → new tests FAIL.
- [ ] **Step 3: Implement** per Interfaces; wire `buildMCPDeps`.
- [ ] **Step 4: Run** `go test -race ./internal/mcp ./cmd/bridge` → PASS.
- [ ] **Step 5: Commit** `feat(mcp): idempotency_key for create_issue and comment_issue`

### Task 6: Tool descriptions and cheatsheet

**Files:** `internal/mcp/server.go`, `internal/mcp/server_test.go`, `docs/mcp-cheatsheet.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: tool names registered in `NewServer`.

Exact copy (spec "Tool descriptions"): append `" Naturally idempotent: safe to retry after a timeout."` to `add_labels`, `set_milestone`, `close_issue`, `update_issue`, `update_repo`; append `" Not idempotent: pass idempotency_key (≤64 chars) to make a retry after a timeout safe; a repeat returns the first result with replayed=true."` to `create_issue`, `comment_issue`; append `" The response carries request_id, also in the server log."` to all nine write tools.

- [ ] **Step 1: Write the failing test**

```go
func TestNewServer_WriteToolDescriptions_StateRetrySafety(t *testing.T)
// list tools via the existing in-memory client setup in server_test.go;
// table: tool → wantSubstring ("Naturally idempotent" | "idempotency_key"); every write tool contains "request_id".
```

- [ ] **Step 2: Run** `go test ./internal/mcp -run WriteToolDescriptions` → FAIL.
- [ ] **Step 3: Implement** the descriptions. In `docs/mcp-cheatsheet.md`: extend "### Request log" with `request_id`, and add a "### Retrying after a timeout" subsection directly after it: which tools are safe to retry, how `idempotency_key` works (24 h, scoped per forge/owner/repo/tool, `replayed`, in-progress and reused-key errors), the `started` audit line, and grepping the audit log (`~/.local/state/bridge/audit.jsonl` by default) for the key or `request_id`. Add an `[Unreleased]` → `Added` line to `CHANGELOG.md`.
- [ ] **Step 4: Run** `go test ./internal/mcp` → PASS.
- [ ] **Step 5: Commit** `docs(mcp): retry safety in tool descriptions and cheatsheet`

### Task 7: FACTORY-MAP quirk entry (manual, other repo)

**Files:** none (manual post-merge step in `freaxnx01/agent-workflow`, not part of this PR)

- [ ] **Step 1:** Do not edit anything for this task in the bridge PR. Add to the PR description under "Post-merge": "Update `docs/FACTORY-MAP.md` 'Known bridge quirks' in freaxnx01/agent-workflow: replace 'stop writing' with 'pass `idempotency_key` on `create_issue`/`comment_issue`; check `request_id` / the key in bridge's audit log'."

### Task 8: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` → no output.
- [ ] **Step 2:** `go vet ./...` → clean.
- [ ] **Step 3:** `golangci-lint run` → clean.
- [ ] **Step 4:** `just test` → full suite PASS (includes `go test -race`).
- [ ] **Step 5:** `GOOS=windows GOARCH=amd64 go build ./cmd/bridge` → builds (store lock has a Windows twin).
