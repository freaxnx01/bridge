# Multi-host weekly usage — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The cockpit's weekly usage view covers every machine that uses the subscription: each one pushes token counts to the bridge host with its own token.

**Architecture:** `bridge usage push` scans local transcripts, labels each turn and posts a gzipped 15-day snapshot to `POST /usage/push` on `bridge mcp serve`. That process stores one file per machine; `bridge serve` merges those files with its own transcripts, deduplicates, and reports per machine. `usage.hosts` in `dispatch.json` is the registry both read.

**Tech Stack:** Go stdlib (`net/http`, `compress/gzip`, `crypto/sha256`), Cobra; Svelte 5, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-18-cockpit-multi-host-usage-design.md`

## Global Constraints

- Only token counts and metadata leave a machine: never message text, never a raw `cwd`.
- A machine's name comes from the token it presents, never from the request.
- Push token and MCP token are separate: neither opens the other's route. The push route needs its token under `--no-auth` too.
- Tokens are never logged, never a command-line argument, never stored in plain text on the server.
- Snapshot window 15 days; stale after 24 h; body limits 16 MiB compressed, 128 MiB decompressed.
- With no `usage.hosts`, the response keeps `thisHostOnly: true` and the page looks as it does today. Existing tests pass unmodified.
- No new Go modules or npm packages. No edits under `.github/workflows/`.
- Anchor edits on code snippets, not line numbers. Do not change `registerUsageRoutes` or its test (#518 does). PRs #311 and #312 also edit `cmd/bridge/mcp.go`.
- `bridge` must still build for Windows: `GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/bridge`.
- After every task: `gofmt -l .` empty, `go vet ./...` and `golangci-lint run` clean.
- Examples use `example.com` and invented names. This repo is public.

## Review Focus

- A client whose transcript path is wrong must send nothing; an empty snapshot would erase good data (Task 5).
- A login proxy that answers a push with a `302` to an HTML page must read as a failure, not as success (Task 5).
- A Windows `C:\...` path must never be classified on the Linux server (Tasks 1, 2).
- One corrupt snapshot file must not take the whole Stats page down (Task 6).
- Two registry entries with the same digest must not make a machine's name depend on map order (Task 3).

---

### Task 1: Wire rows and pre-resolved labels

**Files:** `internal/usage/remote.go`, `internal/usage/remote_test.go`, `internal/usage/scan.go`, `internal/usage/classify.go`, `internal/usage/report.go`, `internal/api/usage.go`

**Interfaces:**
- Consumes: `Entry`, `Tokens`, `Classifier`, `Worktree(cwd)`, `BuildReport`; test helper `reportFixture()`.
- Produces:
  - `type Labels struct { Source, Project, Worktree string }`
  - `Entry` gains `Host string` and `Labels Labels` (non-empty `Labels.Source` means already resolved)
  - `func (c Classifier) Labels(e Entry) Labels`: returns `e.Labels` when resolved, else computes from `cwd`
  - `func DefaultClassifier(home string) Classifier`: `AutopilotRoot` is `<home>/.cache/agent-workflow/autopilot`
  - `type Row struct` with JSON keys `at, model, input, output, cacheRead, cacheWrite, sessionId, source, project, worktree, subagent, messageId, requestId`
  - `func RowOf(e Entry, c Classifier) Row`, `func (r Row) Entry(host string) Entry`, `func (r Row) Validate() error`

- [ ] **Step 1: Write the failing tests** in `internal/usage/remote_test.go`:

```go
func TestRowOf_RoundTrip_KeepsLabelsDropsCwd(t *testing.T) {
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	e := Entry{At: at, Model: "claude-opus-5-5", Tokens: Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4},
		SessionID: "s1", Cwd: "/home/u/repos/a/.worktrees/w1", Subagent: true, MessageID: "m1", RequestID: "r1"}
	row := RowOf(e, DefaultClassifier("/home/u"))
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "/home/u") || strings.Contains(strings.ToLower(string(b)), "cwd") {
		t.Fatalf("raw cwd leaves the machine: %s", b)
	}
	got := row.Entry("wsl2")
	want := Entry{At: at, Model: e.Model, Tokens: e.Tokens, SessionID: "s1", Subagent: true, MessageID: "m1", RequestID: "r1",
		Host: "wsl2", Labels: Labels{Source: SourceInteractive, Project: "repos/a", Worktree: "w1"}}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestRowValidate(t *testing.T) {
	ok := Row{At: time.Unix(1, 0), Source: SourceAutopilot, Input: 1}
	cases := []struct {
		name    string
		mutate  func(*Row)
		wantErr bool
	}{
		{"valid", func(*Row) {}, false},
		{"zero time", func(r *Row) { r.At = time.Time{} }, true},
		{"negative count", func(r *Row) { r.CacheRead = -1 }, true},
		{"pipeline is not a transcript source", func(r *Row) { r.Source = SourcePipeline }, true},
		{"empty source", func(r *Row) { r.Source = "" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ok
			tc.mutate(&r)
			if err := r.Validate(); (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// A pushed row was labelled on the machine it came from. The server's own home
// and path separator must not get a say.
func TestBuildReport_ResolvedLabels_WinOverTheClassifier(t *testing.T) {
	_, _, o := reportFixture()
	e := Entry{At: o.From.Add(time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{Output: 1_000_000}, SessionID: "w",
		Host: "win11", Labels: Labels{Source: SourceAutopilot, Project: "repos/x", Worktree: "w9"}}
	r := BuildReport([]Entry{e}, nil, DefaultPricing(), o)
	if r.BySource[0].Key != SourceAutopilot || r.ByProject[0].Key != "repos/x" {
		t.Fatalf("source %+v project %+v", r.BySource, r.ByProject)
	}
	if s := r.TopSessions[0]; s.Source != SourceAutopilot || s.Project != "repos/x" || s.Worktree != "w9" {
		t.Fatalf("session %+v", s)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/usage -run 'TestRow|ResolvedLabels'`. Expected: build failure, `undefined: Row`.
- [ ] **Step 3: Implement.** `Row`, `RowOf`, `Row.Entry`, `Validate` go in `remote.go`; `Labels`, `Classifier.Labels` and `DefaultClassifier` in `classify.go`; the two fields in `scan.go`. In `report.go`, `addEntry` calls `Classifier.Labels(e)` once and passes the result to `addSession` and `labelSession`, which stop calling `Source`, `Project` and `Worktree` themselves. In `internal/api/usage.go`, `options` uses `usage.DefaultClassifier(h.Home)`; delete `autopilotCacheDir`.
- [ ] **Step 4: Run** `go test -race ./internal/usage ./internal/api`. Expected: PASS, existing tests included.
- [ ] **Step 5: Commit** `feat(usage): add wire rows with pre-resolved labels`.

---

### Task 2: Snapshots, merge and cost per machine

**Files:** `internal/usage/remote.go`, `internal/usage/remote_test.go`, `internal/usage/report.go`

**Interfaces:**
- Consumes: Task 1; `store.AtomicWrite(path, data)`; `appendFresh(out, entries, since, seen)`.
- Produces:
  - `const SnapshotWindow = 15 * 24 * time.Hour`
  - `type Snapshot struct { ReceivedAt time.Time; Rows []Row }` (JSON `receivedAt`, `rows`)
  - `type SnapshotStore struct { Dir string }` with `Save(host string, s Snapshot) error` and `Load(host string) (s Snapshot, found bool, err error)`; file `<Dir>/<host>.json`; a missing file is `found == false`, no error
  - `type HostEntries struct { Host string; Entries []Entry }`, `func (s Snapshot) Entries(host string) []Entry`
  - `func MergeHosts(hosts []HostEntries, since time.Time) []Entry`: stamps `Host`, drops entries before `since`, first machine wins a duplicate
  - `Report.ByHost []Slice` (JSON `byHost`), transcripts only

- [ ] **Step 1: Write the failing tests** in `internal/usage/remote_test.go`:

```go
func TestSnapshotStore_SaveLoad_ReplacesWhole(t *testing.T) {
	s := SnapshotStore{Dir: filepath.Join(t.TempDir(), "usage-hosts")}
	if _, found, err := s.Load("wsl2"); found || err != nil {
		t.Fatalf("missing: found=%v err=%v", found, err)
	}
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	for _, rows := range [][]Row{{{At: at, Source: SourceInteractive}, {At: at, Source: SourceInteractive}}, {{At: at, Source: SourceInteractive, Model: "m"}}} {
		if err := s.Save("wsl2", Snapshot{ReceivedAt: at, Rows: rows}); err != nil {
			t.Fatal(err)
		}
	}
	got, found, err := s.Load("wsl2")
	if err != nil || !found || !got.ReceivedAt.Equal(at) || len(got.Rows) != 1 || got.Rows[0].Model != "m" {
		t.Fatalf("got %+v found=%v err=%v", got, found, err)
	}
}

func TestSnapshotStore_CorruptFile_Error(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "wsl2.json"), []byte("{"), 0o600)
	if _, _, err := (SnapshotStore{Dir: dir}).Load("wsl2"); err == nil {
		t.Fatal("want an error")
	}
}

func TestMergeHosts_DuplicateTurn_CountedOnceForTheFirstHost(t *testing.T) {
	since := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	turn := Entry{At: since.Add(time.Hour), MessageID: "m1", RequestID: "r1"}
	old := Entry{At: since.Add(-time.Hour), MessageID: "m0", RequestID: "r0"}
	noID := Entry{At: since.Add(2 * time.Hour)}
	got := MergeHosts([]HostEntries{
		{Host: "local", Entries: []Entry{turn, noID}},
		{Host: "wsl2", Entries: []Entry{turn, old, noID, {At: since.Add(time.Hour), MessageID: "m2", RequestID: "r2"}}},
	}, since)
	perHost := map[string]int{}
	for _, e := range got {
		perHost[e.Host]++
	}
	if len(got) != 4 || perHost["local"] != 2 || perHost["wsl2"] != 2 {
		t.Fatalf("perHost %v entries %+v", perHost, got)
	}
}

func TestBuildReport_ByHost_TranscriptsOnly(t *testing.T) {
	e, runs, o := reportFixture()
	for i := range e {
		e[i].Host = "local"
	}
	e[2].Host = "wsl2" // the $15 sonnet turn
	r := BuildReport(e, runs, DefaultPricing(), o)
	if len(r.ByHost) != 2 || r.ByHost[0].Key != "local" || r.ByHost[1].Key != "wsl2" || math.Abs(r.ByHost[1].USD-15) > 1e-9 {
		t.Fatalf("byHost %+v", r.ByHost)
	}
	if sum := r.ByHost[0].Share + r.ByHost[1].Share; math.Abs(sum-1) > 1e-9 {
		t.Fatalf("shares sum to %v; pipeline runs must not count", sum)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/usage -run 'Snapshot|MergeHosts|ByHost'`. Expected: build failure, `undefined: SnapshotStore`.
- [ ] **Step 3: Implement.** `MergeHosts` must not modify the slices it is given: the scanner hands out values the caller still owns. `byHost` follows `byModel` in the accumulator, with `transcriptUSD` as its total.
- [ ] **Step 4: Run** `go test -race ./internal/usage`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(usage): store machine snapshots and break cost down per machine`.

---

### Task 3: Machine registry and push handler

**Files:** `internal/dispatch/types.go`, `internal/dispatch/usagehosts.go`, `internal/dispatch/usagehosts_test.go`, `internal/api/usage_push.go`, `internal/api/usage_push_test.go`

**Interfaces:**
- Consumes: `usage.Row`, `usage.Snapshot` (Tasks 1, 2); `writeJSON`, `writeError` in `internal/api`.
- Produces:
  - `type UsageHost struct { TokenSHA256 string }` (JSON `token_sha256`); `UsageView.Hosts map[string]UsageHost` (JSON `hosts,omitempty`)
  - `func (u UsageView) ValidHosts() (digests map[string]string, warnings []string)`: name to lower-case hex digest
  - `type UsagePushHandler struct { Hosts func() (map[string]string, error); Save func(host string, s usage.Snapshot) error; Now func() time.Time }` implementing `http.Handler`

- [ ] **Step 1: Write the failing registry test** in `internal/dispatch/usagehosts_test.go`:

```go
func TestValidHosts_BadEntriesIgnoredWithWarning(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	u := UsageView{Hosts: map[string]UsageHost{
		"wsl2":  {TokenSHA256: strings.ToUpper(a)},
		"xdupe": {TokenSHA256: a}, // same token as wsl2; the first name in sort order keeps it
		"../up": {TokenSHA256: b},
		"short": {TokenSHA256: "abc"},
		"empty": {},
	}}
	for range 20 { // map order must not matter
		got, warnings := u.ValidHosts()
		if len(got) != 1 || got["wsl2"] != a || len(warnings) != 4 {
			t.Fatalf("hosts %v warnings %q", got, warnings)
		}
	}
}
```

- [ ] **Step 2: Write the failing handler tests** in `internal/api/usage_push_test.go`:

```go
const pushToken = "tok-wsl2"

func pushFixture(saved map[string]usage.Snapshot) *UsagePushHandler {
	sum := sha256.Sum256([]byte(pushToken))
	return &UsagePushHandler{
		Hosts: func() (map[string]string, error) { return map[string]string{"wsl2": hex.EncodeToString(sum[:])}, nil },
		Save:  func(h string, s usage.Snapshot) error { saved[h] = s; return nil },
		Now:   func() time.Time { return time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC) },
	}
}

func pushRequest(method, auth, encoding, body string) *http.Request {
	var buf bytes.Buffer
	if encoding == "gzip" {
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write([]byte(body))
		_ = zw.Close()
	} else {
		buf.WriteString(body)
	}
	r := httptest.NewRequest(method, "/usage/push", &buf)
	r.Header.Set("Content-Encoding", encoding)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	return r
}

func TestUsagePush(t *testing.T) {
	const row = `{"at":"2026-12-20T09:00:00Z","source":"interactive","input":1}`
	good := "Bearer " + pushToken
	cases := []struct {
		name, method, auth, encoding, body string
		want                               int
	}{
		{"stored", http.MethodPost, good, "gzip", `{"rows":[` + row + `]}`, http.StatusOK},
		{"idle machine", http.MethodPost, good, "gzip", `{"rows":[]}`, http.StatusOK},
		{"no token", http.MethodPost, "", "gzip", `{"rows":[]}`, http.StatusUnauthorized},
		{"wrong token", http.MethodPost, "Bearer nope", "gzip", `{"rows":[]}`, http.StatusUnauthorized},
		{"get", http.MethodGet, good, "gzip", "", http.StatusMethodNotAllowed},
		{"not gzip", http.MethodPost, good, "", `{"rows":[]}`, http.StatusUnsupportedMediaType},
		{"rows missing", http.MethodPost, good, "gzip", `{}`, http.StatusBadRequest},
		{"not json", http.MethodPost, good, "gzip", `<html>`, http.StatusBadRequest},
		{"one bad row rejects all", http.MethodPost, good, "gzip", `{"rows":[` + row + `,{"source":"interactive"}]}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			saved := map[string]usage.Snapshot{}
			w := httptest.NewRecorder()
			pushFixture(saved).ServeHTTP(w, pushRequest(tc.method, tc.auth, tc.encoding, tc.body))
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
			if _, stored := saved["wsl2"]; stored != (tc.want == http.StatusOK) {
				t.Fatalf("stored = %v for status %d", stored, w.Code)
			}
		})
	}
}

func TestUsagePush_NameAndTimeComeFromTheServer(t *testing.T) {
	saved := map[string]usage.Snapshot{}
	h := pushFixture(saved)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, pushRequest(http.MethodPost, "Bearer "+pushToken, "gzip", `{"host":"other","receivedAt":"2020-01-01T00:00:00Z","rows":[]}`))
	if len(saved) != 1 || !saved["wsl2"].ReceivedAt.Equal(h.Now()) {
		t.Fatalf("saved %+v", saved)
	}
	if !strings.Contains(w.Body.String(), `"host":"wsl2"`) {
		t.Fatalf("body %s", w.Body)
	}
}
```

  Also add `TestUsagePush_OverLimit_413`: give the handler unexported fields `maxBody, maxDecoded int64` (0 means the 16 MiB / 128 MiB defaults), and assert `413` and nothing saved once with `maxBody: 10` and once with `maxDecoded: 10`. Add `TestUsagePush_SaveOrConfigFails_500`, one subtest per failing func, asserting that the response body does not contain the underlying error text.
- [ ] **Step 3: Run** `go test ./internal/dispatch ./internal/api -run 'ValidHosts|UsagePush'`. Expected: build failure.
- [ ] **Step 4: Implement.** Name pattern `^[a-z0-9][a-z0-9_-]{0,31}$`; iterate names sorted. Handler order: method, token, encoding, body. Compare the hex SHA-256 of the presented token with `subtle.ConstantTimeCompare` against every digest. Compressed limit via `http.MaxBytesReader` (detect with `errors.As` on `*http.MaxBytesError`), decompressed via `io.LimitReader` at limit+1. On success log `slog.Info("usage push stored", "host", host, "rows", n)`; never log a header or token.
- [ ] **Step 5: Run** `go test -race ./internal/dispatch ./internal/api`. Expected: PASS.
- [ ] **Step 6: Commit** `feat(usage): accept usage pushes from registered machines`.

---

### Task 4: Mount the route on `bridge mcp serve`

**Files:** `cmd/bridge/mcp.go`, `cmd/bridge/mcp_test.go`

**Interfaces:**
- Consumes: `api.UsagePushHandler`, `UsageView.ValidHosts`, `usage.SnapshotStore`, `loadDispatchConfig()`, `cacheRoot()`, `buildMCPHandler`.
- Produces: `const usagePushPath = "/usage/push"`, `func withUsagePush(mcp, push http.Handler) http.Handler`, `func newUsagePushHandler() *api.UsagePushHandler`, `func usageSnapshots() usage.SnapshotStore` (dir `<cacheRoot>/usage-hosts`; Task 6 uses it).

- [ ] **Step 1: Write the failing test** `TestWithUsagePush_TokensAreNotInterchangeable` in `cmd/bridge/mcp_test.go`. Set `XDG_CONFIG_HOME` and `XDG_CACHE_HOME` to temp dirs, write `bridge/dispatch.json` with one host `wsl2` whose digest is the SHA-256 of `push-tok`, and serve `withUsagePush(h, newUsagePushHandler())` with `httptest`, where `h` is `buildMCPHandler(imcp.NewServer(imcp.Deps{ReadOnly: true}), "mcp-tok", false)`. Assert:

| Request | Token | Want |
|---|---|---|
| `POST /usage/push`, gzipped `{"rows":[]}` | `push-tok` | 200, and `usage-hosts/wsl2.json` exists below the cache root |
| the same | `mcp-tok` | 401 |
| `POST /` with `listGitForgesCall` | `mcp-tok` | 200 with `listGitForgesResult` |
| the same, and also at `/mcp` | `push-tok` | 401 |
| `POST /usage/push` after rewriting `dispatch.json` without `hosts` | `push-tok` | 401, no restart |

  Add `TestWithUsagePush_NoAuth_PushStillNeedsItsToken`: with `buildMCPHandler(srv, "", true)`, a push without a token answers 401.
- [ ] **Step 2: Run** `go test ./cmd/bridge -run TestWithUsagePush`. Expected: build failure, `undefined: withUsagePush`.
- [ ] **Step 3: Implement.** `withUsagePush` is a `ServeMux` with `usagePushPath` and `/`. In `runMCPServe`, wrap `handler` once after the auth-mode switch and its error check, so both modes get the route. `newUsagePushHandler` reloads the config on every request.
- [ ] **Step 4: Run** `go test -race ./cmd/bridge -run 'UsagePush|MCP|OAuth|Streamable'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(mcp): mount POST /usage/push beside the MCP endpoint`.

---

### Task 5: `bridge usage push`

**Files:** `cmd/bridge/usage.go`, `cmd/bridge/usage_test.go`

**Interfaces:**
- Consumes: `usage.Scanner`, `usage.SnapshotWindow`, `usage.DefaultClassifier`, `usage.RowOf`, `transcriptRoot()`, `isLoopbackHost(host)`; test helper `bridgeCmd(args...)`.
- Produces: command `bridge usage push` with flags `--url`, `--token-file`; `func pushUsage(ctx context.Context, o pushOptions) (int, error)` with `type pushOptions struct { URL, Token, Root, Home string; Now time.Time; Client *http.Client }`; `func resolvePushToken(flagFile string, getenv func(string) string) (string, error)`.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/usage_test.go`, each against an `httptest.Server` that counts requests:
  - `TestPushUsage_SendsLabelledRowsWithoutContent`: a transcript below `Root` with one assistant row (`cwd` `<Home>/repos/a`, text `SECRET-PROMPT`), the same row repeated, and one 20 days old. The server sees `Authorization: Bearer tok`, `Content-Encoding: gzip`, and after decompression exactly one row with `project` `repos/a`. The decompressed body contains neither `SECRET-PROMPT` nor `Home`. The result is `1, nil`.
  - `TestPushUsage_MissingTranscriptRoot_SendsNothing`: error naming the path, zero requests.
  - `TestPushUsage_EmptyRoot_SendsEmptyArray`: body is `{"rows":[]}`, not `null`.
  - `TestPushUsage_Redirect_IsAnError`: server answers `302` to a page that answers `200`; want an error containing `302`, and the page is never requested.
  - `TestPushUsage_ServerRefuses_ErrorCarriesStatusAndMessage`: `401` with `{"error":"unauthorized"}`; the error contains `401` and `unauthorized`, not the token.
  - `TestPushUsage_URL`: table of `http://example.com/usage/push` (error, no request), `""` (error naming `BRIDGE_USAGE_URL`), `not a url` (error). The loopback `http://127.0.0.1:…` of the test server is what the other tests already use.
  - `TestResolvePushToken_Precedence`: the flag file beats `BRIDGE_USAGE_TOKEN`, which beats `BRIDGE_USAGE_TOKEN_FILE`; file content is trimmed; an empty file and nothing configured are both errors.
- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'PushUsage|ResolvePushToken'`. Expected: build failure.
- [ ] **Step 3: Implement.** `os.Stat` the root before scanning, because `Scanner.Scan` answers a missing root with no error. Marshal a non-nil slice. `CheckRedirect` returns `http.ErrUseLastResponse`; any status but 200 is an error with at most 1 KiB of the body. HTTP timeout 60 s. On success print `pushed <n> turns` to stdout. `--url` falls back to `BRIDGE_USAGE_URL`. The parent `usage` command has no `RunE`, so it prints its help.
- [ ] **Step 4: Run** `go test -race ./cmd/bridge -run 'PushUsage|ResolvePushToken'`, then `GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/bridge`. Expected: PASS and a clean build.
- [ ] **Step 5: Commit** `feat(usage): add bridge usage push`.

---

### Task 6: Merge the machines into the weekly report

**Files:** `internal/api/usage.go`, `internal/api/usage_test.go`, `cmd/bridge/serve.go`

**Interfaces:**
- Consumes: Tasks 1–4; test helpers `usageHandler(t, cfg, entries, scans)`, `getWeekly(h)`.
- Produces: `UsageSources.Snapshot func(host string) (usage.Snapshot, bool, error)`, called only for registered machines; response field `hosts`, an array of `{"name": string, "local": bool, "lastReportAt": string|null, "stale": bool}`.

- [ ] **Step 1: Write the failing tests** in `internal/api/usage_test.go`. The fixture's clock is 2026-12-17 10:00 UTC and its host is `h`; machine digests are 64-character hex strings.
  - `TestUsageHandler_NoHostsConfigured_OnlyThisHost`: `"thisHostOnly":true` and `hosts` is just `h` with `local: true`, `stale: false`.
  - `TestUsageHandler_Hosts` (table over `wsl2` and `win11`):

| Case | `wsl2` | `win11` | `thisHostOnly` | Also |
|---|---|---|---|---|
| all fresh | received 1 h ago | 23 h ago | false | `current.byHost` holds every machine with turns |
| one stale | 1 h ago | 25 h ago | true | `win11` has `stale: true`, and its turns still count in `totalUsd` |
| never reported | 1 h ago | not found | true | `win11` has `lastReportAt: null`, `stale: true` |
| unreadable | 1 h ago | error | true | status 200, `win11` stale, a warning names `win11` |

  - `TestUsageHandler_SameTurnOnTwoHosts_CountedOnce`: the local entry and a `wsl2` row share both IDs; `totalUsd` equals the cost of one turn and `byHost` has only `h`.
  - `TestUsageHandler_BadHostEntries_Warned`: an entry with a short digest appears in `warnings` and not in `hosts`.
  - `TestUsageHandler_HostNamedLikeThisHost_Warned`: a registered machine called `h` is left out of `hosts` and named in `warnings`, so two machines never share a row.
- [ ] **Step 2: Run** `go test ./internal/api -run TestUsageHandler`. Expected: the new tests FAIL, the old ones pass.
- [ ] **Step 3: Implement.** In `build`, resolve the machines after the config, load their snapshots in name order, and pass `usage.MergeHosts` the local entries first. `const hostStaleAfter = 24 * time.Hour`. Log a snapshot error with `slog.Error`; the warning text names the machine, not the path. Keep this in its own function so `build` stays short. In `cmd/bridge/serve.go` change only `newUsageHandler`: add `Snapshot: usageSnapshots().Load`. Update the comments that say the view covers this host only.
- [ ] **Step 4: Run** `go test -race ./internal/api ./cmd/bridge -run Usage`. Expected: PASS, `TestUsageRoutes_MountedAndOpen` unmodified.
- [ ] **Step 5: Commit** `feat(cockpit): include other machines in the weekly usage report`.

---

### Task 7: Stats area, units and docs

**Files:** `web/src/routes/Stats.svelte`, `web/src/routes/Stats.test.js`, `docs/systemd/bridge-usage-push.service`, `docs/systemd/bridge-usage-push.timer`, `docs/cockpit.md`, `docs/dispatch.md`, `docs/mcp-cheatsheet.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: the response of Task 6; the existing `shares(title, rows)` snippet, `when(iso)` and the `banner` class.
- Produces: nothing later tasks use.

- [ ] **Step 1: Write the failing tests** in `web/src/routes/Stats.test.js`:

```js
  const host = (name, extra = {}) => ({ name, local: false, lastReportAt: '2026-12-20T17:00:00Z', stale: false, ...extra })
  const local = host('bridge-host', { local: true })
  const byHost = [{ key: 'bridge-host', usd: 373, share: 0.61 }, { key: 'wsl2', usd: 239, share: 0.39 }]

  it('drops the this-host label once every machine reports', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: false, hosts: [local, host('wsl2')], resetConfigured: true, warnings: [], current: report(612, { byHost }), previous: report(1) })
    render(Stats)
    expect(await screen.findByText(/across 2 machines/)).toBeTruthy()
    expect(screen.queryByText(/this host only/i)).toBeNull()
    expect(screen.getByText('Machine (transcripts only)')).toBeTruthy()
    expect(screen.getByText('wsl2')).toBeTruthy()
  })

  it('names a stale machine and one that never reported', async () => {
    const hosts = [local, host('wsl2', { stale: true }), host('win11', { stale: true, lastReportAt: null })]
    loadUsage.mockResolvedValue({ thisHostOnly: true, hosts, resetConfigured: true, warnings: [], current: report(612, { byHost }), previous: report(1) })
    render(Stats)
    expect(await screen.findByText(/incomplete: 1 of 3 machines reporting/)).toBeTruthy()
    expect(screen.getByText(/wsl2 has not reported since/)).toBeTruthy()
    expect(screen.getByText(/win11 has never reported/)).toBeTruthy()
    expect(screen.queryByText(/this host only/i)).toBeNull()
  })

  it('shows no machine table on a single host', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, hosts: [local], resetConfigured: true, warnings: [], current: report(1), previous: report(1) })
    render(Stats)
    expect(await screen.findByText(/this host only/i)).toBeTruthy()
    expect(screen.queryByText('Machine (transcripts only)')).toBeNull()
  })
```

- [ ] **Step 2: Run** `cd web && npm ci && npx vitest run src/routes/Stats.test.js`. Expected: the three new tests FAIL.
- [ ] **Step 3: Implement in `Stats.svelte`.** The subtitle's `this host only` becomes a derived scope: no non-local machine (or no `hosts`, or no data yet) gives `this host only`; any stale one gives `incomplete: <fresh> of <all> machines reporting`; otherwise `across <all> machines`. One `banner` per stale machine: `<name> has not reported since <when> — its usage since then is missing.` or `<name> has never reported — its usage is missing.` The machine table is `shares('Machine (transcripts only)', window_?.byHost ?? [])` as the first item of the `grid`, only with a non-local machine.
- [ ] **Step 4: Run** `npx vitest run`. Expected: PASS, existing tests unmodified.
- [ ] **Step 5: Add the units**, modelled on `docs/systemd/bridge-dispatch.*`. Service: `Type=oneshot`, `EnvironmentFile=%h/.config/bridge/usage-push.env`, `ExecStart=%h/.local/bin/bridge usage push`. Timer: `OnCalendar=hourly`, `RandomizedDelaySec=5min`, `Persistent=true`, `WantedBy=timers.target`.
- [ ] **Step 6: Write the docs.**
  - `docs/cockpit.md`: replace the "This host only" bullet; add `hosts` and `byHost` to the `/api/usage/weekly` section with the stale rule; extend the "Auth" bullet on `/api/usage/weekly` to say that names from every machine appear. Add a section "Adding a machine" with these steps:
    1. On the machine, make a token: `openssl rand -hex 32`, or in PowerShell 5.1 fill a 32-byte array with `[Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)` and join it as hex. Save it with `Set-Content -Encoding ascii -NoNewline`, because the default `>` writes UTF-16, which is not a usable token.
    2. On the bridge host, `printf %s "$TOKEN" | sha256sum`, and put the hash under `usage.hosts.<name>.token_sha256` in `~/.config/bridge/dispatch.json`.
    3. WSL2: put `BRIDGE_USAGE_URL` and `BRIDGE_USAGE_TOKEN` in `~/.config/bridge/usage-push.env` (`chmod 600`), copy the units, `systemctl --user enable --now bridge-usage-push.timer`.
    4. Win11: `Register-ScheduledTask`, hourly, running `wscript.exe //B //NoLogo run-hidden.vbs <bridge.exe> usage push --url … --token-file …` (the script is in `contrib/claude-desktop/`).
    5. Check: `pushed <n> turns` on the machine, then its row in the Stats area.
    6. Revoke: delete the entry, and `~/.cache/bridge/usage-hosts/<name>.json` if the numbers should go too.
  - The same section says that the push URL must reach the bridge host, user and cache directory that `bridge serve` reads, otherwise pushes succeed and never appear; and that a reverse proxy with a small body limit answers `413`.
  - `docs/dispatch.md`: a `usage.hosts` row in the config table.
  - `docs/mcp-cheatsheet.md`: the route, its separate token, and that `--no-auth` and `--read-only` do not affect it.
  - `CHANGELOG.md`: one entry under `[Unreleased]` / `Added`, ending `(#454)`.
- [ ] **Step 7: Run the full gate:** `just test`, `go test -race ./...`, `gofmt -l .`, `go vet ./...`, `golangci-lint run`, and the Windows build. Expected: all clean. Do not commit built files under `internal/web/dist`.
- [ ] **Step 8: Commit** `feat(webui): show usage per machine in the Stats area`.
