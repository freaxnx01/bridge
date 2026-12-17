# Blocked Sessions in the Inbox Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Interactive agent sessions waiting for input show as cards in the cockpit inbox, linked to an issue when known, with **Open in Claude** via the session's Remote Control URL.

**Architecture:** `claude agents --json` already reports `status: "waiting"` + `waitingFor`; the collector's 5 s sessions tick carries it into a new `Inbox.Sessions` slice. Herdr (when on `PATH`) adds blocked non-Claude agents and pane ids. The Remote Control URL is resolved lazily by a bearer-guarded `GET /api/inbox/session-link`: first the URL `bridge launch --rc` recorded under `<cacheRoot>/rc-urls/<slot>`, then a best-effort scrape of the session's Herdr or tmux pane.

**Tech Stack:** Go (stdlib `testing`, hand-rolled fakes), Svelte 5 + vitest.

**Spec:** `docs/superpowers/specs/2026-12-17-serve-inbox-blocked-sessions-design.md`

## Global Constraints

- No new Go modules or npm packages; no testify/mockery.
- `GET /api/inbox` stays open and must never carry a Remote Control URL; the URL is served only by `/api/inbox/session-link` behind `requireTokenConfigured` + `requireBearer`.
- Session cards: Claude sessions with `kind == "interactive"` and `status == "waiting"`; Herdr agents with `agent_status == "blocked"` and `agent != "claude"`.
- Issue link only from cwd `<repo>/.worktrees/enrich-<N>` or `<repo>/.worktrees/dispatch-<N>`.
- `Inbox.Sessions` always serializes as `[]`, never `null`.
- One `rcURLPattern` (`https://claude\.ai/code/session_[A-Za-z0-9]+`) shared by `bridge launch` and serve; the last match in the scraped text wins.
- `internal/web/dist` is not committed — do not commit a web build.
- After every task: `gofmt -l .` empty, `go vet ./...`, `go test -race ./...` (and `cd web && npx vitest run` for web tasks).

## Review Focus

- `claude agents --json` from an older Claude Code with no `waitingFor` key → session parses, `WaitingFor` empty, never a card unless `status == "waiting"` (Task 1 test).
- A waiting session whose cwd is in no known repo → card still shown with empty repo, hidden only when a repo filter is active (Tasks 3, 7 tests).
- Session-link request for an id not on the inbox (stale card, probing) → 404 `not on the inbox`, no subprocess run (Task 5 test).
- A slot relaunched without `--rc` → the recorded link of the previous session is deleted, never served (Task 6 `TestRecordRCURL_Table`).
- Herdr installed but its server not running → `herdr` board source error, Claude cards unaffected (Task 4 test).
- `waitingFor` missing on a waiting session → card shows "input needed" fallback text, not blank (Task 3 test).

---

### Task 1: agentview reports `waitingFor`

**Files:** `internal/agentview/agentview.go`, `internal/agentview/agentview_test.go`

**Interfaces:**
- Produces: `agentview.Session.WaitingFor string` (`json:"waitingFor,omitempty"`).

- [ ] **Step 1: Write the failing test**

```go
func TestList_WaitingSession_CarriesWaitingFor(t *testing.T) {
	raw := `[
	  {"pid":1,"cwd":"/r/a","kind":"interactive","startedAt":1000,"sessionId":"s-w","name":"a","status":"waiting","waitingFor":"input needed"},
	  {"pid":2,"cwd":"/r/b","kind":"interactive","startedAt":1000,"sessionId":"s-i","name":"b","status":"idle","waitingFor":null}
	]`
	got, err := List(context.Background(), fakeRunner{out: []byte(raw)})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	byID := map[string]Session{}
	for _, s := range got {
		byID[s.SessionID] = s
	}
	if byID["s-w"].WaitingFor != "input needed" {
		t.Errorf("waiting WaitingFor = %q, want %q", byID["s-w"].WaitingFor, "input needed")
	}
	if byID["s-i"].WaitingFor != "" {
		t.Errorf("idle WaitingFor = %q, want empty", byID["s-i"].WaitingFor)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/agentview -run TestList_WaitingSession` — expect FAIL (no field).
- [ ] **Step 3: Implement** — add `WaitingFor string \`json:"waitingFor"\`` to `dto` (a JSON `null` decodes to `""`) and `WaitingFor` to `Session`; copy it in `List`.
- [ ] **Step 4: Run** `go test -race ./internal/agentview` — expect PASS.
- [ ] **Step 5: Commit** `feat(agentview): report what a waiting session waits for`

### Task 2: Herdr exposes hosted agents and pane reads

**Files:** `internal/herdr/agents.go`, `internal/herdr/agents_test.go`

**Interfaces:**
- Produces:
  - `type HostedAgent struct { SessionID, Agent, Status, CWD, PaneID string }`
  - `func (c *Client) Agents(ctx context.Context) ([]HostedAgent, error)` — every `agent list` entry with non-empty `agent`; `SessionID` from `agent_session.value`. No workspace filter (serve is not pinned).
  - `func (c *Client) ReadPane(ctx context.Context, pane string, lines int) (string, error)` — runs `pane read <pane> --source recent-unwrapped --lines <n>` through `c.Run` directly and returns stdout as-is. Unlike every other subcommand, `pane read` prints **plain terminal text, not a JSON envelope** (probed 2026-12-17), so it must not go through `c.call`. A run error is returned wrapped with the pane id.

- [ ] **Step 1: Write the failing tests** (fake `Runner` like `backend_test.go`):

```go
func TestAgents_MapsSessionAndSkipsBarePanes(t *testing.T) {
	c := &Client{Run: func(_ context.Context, args ...string) ([]byte, error) {
		return []byte(`{"result":{"agents":[
		  {"agent":"claude","agent_session":{"value":"uuid-1"},"agent_status":"blocked","cwd":"/r/a","pane_id":"w:p1"},
		  {"agent":"","agent_status":"unknown","cwd":"/r/b","pane_id":"w:p2"}]}}`), nil
	}}
	got, err := c.Agents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []HostedAgent{{SessionID: "uuid-1", Agent: "claude", Status: "blocked", CWD: "/r/a", PaneID: "w:p1"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Agents = %+v, want %+v", got, want)
	}
}

func TestReadPane_PassesArgsAndReturnsText(t *testing.T) {
	var asked []string
	c := &Client{Run: func(_ context.Context, args ...string) ([]byte, error) {
		asked = args
		return []byte("hello https://claude.ai/code/session_AB1\n"), nil
	}}
	got, err := c.ReadPane(context.Background(), "w:p1", 200)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"pane", "read", "w:p1", "--source", "recent-unwrapped", "--lines", "200"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("args = %v, want %v", asked, want)
	}
	if !strings.Contains(got, "session_AB1") {
		t.Errorf("text = %q", got)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/herdr -run 'TestAgents_|TestReadPane_'` — expect FAIL.
- [ ] **Step 3: Implement** `Agents` on top of `c.agentList` and `ReadPane` on `c.Run`; extend `agentInfo` with `AgentSession struct{ Value string \`json:"value"\` } \`json:"agent_session"\``.
- [ ] **Step 4: Run** `go test -race ./internal/herdr` — expect PASS.
- [ ] **Step 5: Commit** `feat(herdr): list hosted agents and read pane text`

### Task 3: `BuildInbox` builds session cards

**Files:** `internal/cockpit/inbox_sessions.go`, `internal/cockpit/inbox_sessions_test.go`, `internal/cockpit/inbox.go`

**Interfaces:**
- Consumes: `agentview.Session.WaitingFor` (Task 1); `repoForCWD` (`internal/cockpit/board.go:323`).
- Produces:
  - `type HostedAgent struct { SessionID, Agent, Status, CWD, PaneID string }` in `cockpit` (mirror of Task 2; serve adapts).
  - `type SessionCard` exactly as in the spec (fields `SessionID, Agent, Name, WaitingFor, CWD, Forge, Repo, Number, Title, URL`).
  - `Inbox.Sessions []SessionCard \`json:"sessions"\``; `InboxInput.Sessions []agentview.Session`; `InboxInput.Hosted []HostedAgent`.
  - `func sessionCards(in InboxInput) []SessionCard` — called from `BuildInbox`; result non-nil, sorted by `Repo`, then `Name`.
  - `const waitingFallback = "input needed"`; Herdr cards use `WaitingFor: "blocked"`, `Name`: the cwd basename, `SessionID`: the pane id.

- [ ] **Step 1: Write the failing table test** `TestSessionCards_Table` in `inbox_sessions_test.go` using `inboxRepo` (path `/r/a`) with issue 375 (`inboxIssue(375)`):

| case | input | expected |
|---|---|---|
| waiting interactive in repo root | Session{Kind:"interactive", Status:"waiting", WaitingFor:"input needed", CWD:"/r/a", Name:"a", SessionID:"s1"} | one card, Repo "o/a", Forge "github", Number 0 |
| enrich worktree links issue | CWD "/r/a/.worktrees/enrich-375" | Number 375, Title "T", URL "https://x/375" |
| dispatch worktree, issue not in snapshot | CWD "/r/a/.worktrees/dispatch-999" | Number 999, Title "", URL "" |
| other worktree name | CWD "/r/a/.worktrees/feature-375" | Number 0 |
| busy / idle | Status "busy" / "idle" | no card |
| background waiting | Kind "background", Status "waiting" | no card |
| outside any repo | CWD "/tmp/x" | one card, Repo "" |
| missing waitingFor | Status "waiting", WaitingFor "" | WaitingFor "input needed" |
| herdr blocked copilot | Hosted{Agent:"copilot", Status:"blocked", CWD:"/r/a", PaneID:"w:p1"} | card SessionID "w:p1", Agent "copilot", WaitingFor "blocked", Name "a" |
| herdr blocked claude | Hosted{Agent:"claude", Status:"blocked"} | no card (covered by agentview) |
| herdr working copilot | Status "working" | no card |

Plus `TestBuildInbox_NoSessions_EmptyNonNilSlice`: `buildInbox()` → `Sessions != nil && len == 0`, and its JSON contains `"sessions":[]`.

- [ ] **Step 2: Run** `go test ./internal/cockpit -run 'TestSessionCards_|TestBuildInbox_NoSessions'` — expect FAIL.
- [ ] **Step 3: Implement** `sessionCards` and the issue-number parse `func linkedIssue(cwd string) int` (base dir name must match `^(enrich|dispatch)-([0-9]+)$` and its parent must be `.worktrees`); set `ib.Sessions = sessionCards(in)` in `BuildInbox`.
- [ ] **Step 4: Run** `go test -race ./internal/cockpit` — expect PASS (existing inbox tests unchanged).
- [ ] **Step 5: Commit** `feat(cockpit): build inbox cards for sessions waiting for input`

### Task 4: Collector feeds sessions and Herdr into the inbox

**Files:** `internal/cockpit/collector.go`, `internal/cockpit/collector_test.go`

**Interfaces:**
- Consumes: Task 3 types.
- Produces:
  - `Sources.Hosted func(ctx context.Context) ([]HostedAgent, error)` — optional, nil disables.
  - `const sourceHerdr = "herdr"` (board source error key).
  - `func (c *Collector) SessionCard(id string) (SessionCard, HostedAgent, bool)` — the card in the current inbox with that `SessionID`, plus the Herdr agent whose `SessionID` (or `PaneID`) equals it when known (zero value otherwise).

- [ ] **Step 1: Write the failing tests** (extend `fakeWorld` with `hosted []HostedAgent`, `hostedErr error`, `hostedOn bool`; `Hosted` set in `sources()` only when `hostedOn`):
  - `TestCollector_CollectSessions_WaitingSessionReachesInbox` — set `w.sessions` to one waiting interactive session, `CollectSessions`; `c.Inbox().Sessions` has 1 card and the `inbox-updated` event count is 1; a second `CollectSessions` with the same data fires no further `inbox-updated`.
  - `TestCollector_CollectSessions_HerdrErrorKeepsClaudeCards` — `hostedOn`, `hostedErr = errors.New("no server")`; Claude card still present; `c.Board().Errors` contains source `herdr`.
  - `TestCollector_CollectSessions_NilHosted_NoHerdrError` — `hostedOn` false; no `herdr` error.
  - `TestCollector_SessionCard_LooksUpCurrentInbox` — known id → ok true; unknown id → ok false; for a Herdr copilot card the returned `HostedAgent.PaneID` is set.
- [ ] **Step 2: Run** `go test ./internal/cockpit -run 'TestCollector_CollectSessions_|TestCollector_SessionCard_'` — expect FAIL.
- [ ] **Step 3: Implement** — store `hosted []HostedAgent` on the collector; in `CollectSessions` call `Hosted` when non-nil (error → `setErrLocked(sourceHerdr, err)`, keep previous list; success → clear the error); pass `Sessions: c.sessions, Hosted: c.hosted` into `BuildInbox` in `rebuildInboxLocked` (`internal/cockpit/collector.go:1024`).
- [ ] **Step 4: Run** `go test -race ./internal/cockpit` — expect PASS.
- [ ] **Step 5: Commit** `feat(cockpit): refresh inbox session cards on the sessions tick`

### Task 5: Guarded session-link API

**Files:** `internal/api/session_link.go`, `internal/api/session_link_test.go`, `internal/api/inbox.go`

**Interfaces:**
- Produces:
  - `var ErrNoSessionCard = errors.New("not on the inbox")`, `var ErrNoRCLink = errors.New("no remote control link")` in `api`.
  - `type SessionLinkHandler struct { Link func(ctx context.Context, sessionID string) (string, error) }` serving `GET /api/inbox/session-link?session=<id>` → `{"url": "..."}`.
  - `nonNilInbox` also turns a nil `Sessions` into `[]cockpit.SessionCard{}`.

- [ ] **Step 1: Write the failing tests** — `TestSessionLink_StatusMapping_Table`:

| case | request | Link returns | status / body |
|---|---|---|---|
| found | `GET ?session=s1` | `"https://claude.ai/code/session_AB"`, nil | 200, `{"url":"https://claude.ai/code/session_AB"}` |
| missing param | `GET` | not called | 400 `session is required` |
| not a card | `GET ?session=zz` | `ErrNoSessionCard` | 404 `not on the inbox` |
| no link | `GET ?session=s1` | `ErrNoRCLink` | 404 `no remote control link` |
| other error | `GET ?session=s1` | `errors.New("tmux: boom")` | 502 `session read failed` (message not leaked) |
| wrong method | `POST` | not called | 405, `Allow: GET` |

Plus `TestInbox_NilSessions_SerializesEmptyArray` in `internal/api/session_link_test.go`: handler with `Inbox` returning zero `cockpit.Inbox` → body contains `"sessions":[]`.
- [ ] **Step 2: Run** `go test ./internal/api -run 'TestSessionLink_|TestInbox_NilSessions'` — expect FAIL.
- [ ] **Step 3: Implement** the handler (reuse `allowGet`, `writeJSON`, `writeError`; log the unexpected error with `slog.Error`) and the `nonNilInbox` line.
- [ ] **Step 4: Run** `go test -race ./internal/api` — expect PASS.
- [ ] **Step 5: Commit** `feat(api): serve a blocked session's Remote Control link behind the token`

### Task 6: Wire serve — Herdr source, link resolver, route

**Files:** `internal/launcher/rcurl.go`, `internal/launcher/rcurl_test.go`, `cmd/bridge/launch.go`, `cmd/bridge/launch_test.go`, `cmd/bridge/rcstore.go`, `cmd/bridge/rcstore_test.go`, `cmd/bridge/session_link.go`, `cmd/bridge/session_link_test.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/serve.go`, `cmd/bridge/serve_test.go`, `docs/cockpit.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `herdr.Client.Agents/ReadPane` (Task 2), `Collector.SessionCard` (Task 4), `api.SessionLinkHandler`, `api.ErrNoSessionCard`, `api.ErrNoRCLink` (Task 5), `herdr.SlotIDForPath`.
- Produces:
  - `func launcher.LastRCURL(text string) string` — last `rcURLPattern` match or `""`; `cmd/bridge/launch.go` uses it instead of its own regex.
  - `func rcURLPath(slot string) string` = `filepath.Join(cacheRoot(), "rc-urls", slot)`; `func saveRCURL(slot, url string) error` (creates the dir, writes `url+"\n"`, 0o600); `func loadRCURL(slot string) (string, error)` (missing file → `"", nil`; content must match `launcher.LastRCURL` else `""`); `func forgetRCURL(slot string) error` (missing file is not an error).
  - `type sessionLinker struct { card func(id string) (cockpit.SessionCard, cockpit.HostedAgent, bool); recorded func(slot string) (string, error); tmux func(ctx context.Context, slot string) (string, error); herdrPane func(ctx context.Context, pane string) (string, error); mu sync.Mutex; cache map[string]string }` with `func (l *sessionLinker) Link(ctx context.Context, id string) (string, error)`.
  - `registerInboxRoutes` gains a `linkH *api.SessionLinkHandler` parameter.

- [ ] **Step 1: Write the failing tests**
  - `TestLastRCURL_Table`: no link → `""`; two links → the second; link followed by text → the link only.
  - `TestSessionLinker_Link_Table` (fakes for all three funcs):
    - unknown id → `api.ErrNoSessionCard`, no reader called;
    - recorded URL for the card's slot → returned, neither pane reader called;
    - `recorded` returns an error → returned wrapped (502 path), pane readers not called;
    - no recorded URL, card with Herdr pane `w:p1` → `herdrPane("w:p1")` called, tmux not; URL returned;
    - no recorded URL, card without Herdr pane, cwd `/r/bridge/.worktrees/enrich-375` → `tmux` called with slot `herdr.SlotIDForPath(cwd)`;
    - reader text without a link → `api.ErrNoRCLink`;
    - second call for a found id → served from cache (reader call count stays 1);
    - a not-found result is not cached (second call reads again).
  - `TestRCStore_RoundTrip` (`t.Setenv("XDG_CACHE_HOME", t.TempDir())` so `cacheRoot()` points into the temp dir): save then load returns the URL; load of an unknown slot → `"", nil`; a file holding garbage loads as `""`; forget then load → `""`; forget of a missing slot → nil.
  - In `cmd/bridge/launch_test.go`, `TestRecordRCURL_Table` for `func recordRCURL(slot string, rc, started bool, url string) error`: rc with url → saved; rc with empty url → file untouched; not rc and started → forgotten; not rc and not started (already running) → untouched.
  - In `serve_test.go`, `TestRegisterInboxRoutes_SessionLinkNeedsBearer`: without `Authorization` → 401; with the token → reaches the handler (fake `Link`).
- [ ] **Step 2: Run** `go test ./internal/launcher ./cmd/bridge -run 'TestLastRCURL_|TestSessionLinker_|TestRCStore_|TestRecordRCURL_|TestRegisterInboxRoutes_SessionLink'` — expect FAIL.
- [ ] **Step 3: Implement**
  - `launcher/rcurl.go` with the pattern from `cmd/bridge/launch.go:65`; switch `waitRCURL` to `launcher.LastRCURL`.
  - `cmd/bridge/rcstore.go` with the store functions; in `runLaunch` call `recordRCURL(t.Slot, launchRC, !running, res.RCURL)` after the RC wait — a failure is printed to stderr as a warning (`bridge: could not record remote control URL: …`) and does not fail the launch.
  - `cmd/bridge/session_link.go`: the `sessionLinker` (order: `recorded(herdr.SlotIDForPath(card.CWD))`, then Herdr pane, then tmux); production `recorded` = `loadRCURL`; production `tmux` = `exec.CommandContext(ctx, "tmux", "capture-pane", "-p", "-J", "-t", slot, "-S", "-200").Output()`; production `herdrPane` = `herdr.New().ReadPane(ctx, pane, 200)`.
  - `cockpitSources` (`cmd/bridge/pipeline.go:109`): set `Hosted` only when `exec.LookPath("herdr")` succeeds, adapting `herdr.HostedAgent` → `cockpit.HostedAgent`.
  - `serve.go`: build the linker from `collector.SessionCard`, register `mux.Handle("/api/inbox/session-link", requireTokenConfigured(token, requireBearer(token, linkH)))` in `registerInboxRoutes` next to the diff route, with a comment that it is the only read serving a session link.
  - `docs/cockpit.md`: a short "Waiting for you" paragraph (sources, link resolution, guard). `CHANGELOG.md` `[Unreleased]` → `Added`: "Inbox shows interactive sessions waiting for input, with Open in Claude (#375)".
- [ ] **Step 4: Run** `go test -race ./...` — expect PASS; `gofmt -l .` empty; `go vet ./...` clean.
- [ ] **Step 5: Commit** `feat(serve): blocked sessions in the inbox with Remote Control links`

### Task 7: Web — Waiting for you section

**Files:** `web/src/lib/components/SessionCard.svelte`, `web/src/lib/components/SessionCard.test.js`, `web/src/routes/Inbox.svelte`, `web/src/routes/Inbox.test.js`

**Interfaces:**
- Consumes: `/api/inbox` `sessions[]` (Task 3 shape), `GET /api/inbox/session-link?session=` (Task 5), `ensureToken`, `authedGet` (`web/src/lib/auth.js`), `shortRef` (`web/src/lib/inbox.js`).
- Produces: `<SessionCard {card} />`.

- [ ] **Step 1: Write the failing tests** (mock `../auth.js` like `MergeCard.test.js:9`; stub `window.open` with `vi.fn()`):
  - `shows repo, name and what it waits for` — card `{sessionId:'s1', agent:'claude', name:'bridge [enrich-375]', waitingFor:'input needed', repo:'freaxnx01/bridge', number:375, url:'https://github.com/freaxnx01/bridge/issues/375'}` → text `input needed`, link `bridge#375` with that href.
  - `does not fetch on render` — `authedGet` not called after render.
  - `opens the Remote Control link on click` — `ensureToken` → `'tok'`, `authedGet` → `{url:'https://claude.ai/code/session_AB'}`; click **Open in Claude** → `authedGet` called with `'/api/inbox/session-link?session=s1'`, `'tok'`; `window.open` called with the URL, `'_blank'`, `'noopener'`; an anchor `Open in Claude ↗` with that href is rendered.
  - `says when there is no link` — `authedGet` rejects `{status:404}` → text `no Remote Control link`, button gone.
  - `keeps the button on other errors` — rejects `{status:502, message:'session read failed'}` → error text shown, button still present.
  - `declined token does nothing` — `ensureToken` → `null` → `authedGet` not called.
  - `Inbox.test.js`: payload with `sessions:[card]` and empty `cards` → heading `Waiting for you` present and `Nothing needs you.` absent; payload with `sessions:[]` → heading absent; a repo filter on another repo hides a card with `repo:''` and one with a different repo.
- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/components/SessionCard.test.js src/routes/Inbox.test.js` — expect FAIL.
- [ ] **Step 3: Implement** `SessionCard.svelte` (style after `InboxCard.svelte`, key `card.sessionId`) and the section in `Inbox.svelte` above `.needs` cards; `const sessions = $derived(mineSessions(data?.sessions))` where a card with empty `repo` passes only when `!isFiltered($repoFilter)`; include `sessions.length === 0` in `hiddenByFilter` and the "Nothing needs you." condition.
- [ ] **Step 4: Run** `cd web && npx vitest run` — expect PASS (whole web suite).
- [ ] **Step 5: Commit** `feat(web): Waiting for you section on the inbox`

### Task 8: Final verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` → no output; `go vet ./...` → clean; `golangci-lint run` → clean.
- [ ] **Step 2:** `go test -race ./...` → all PASS.
- [ ] **Step 3:** `cd web && npm ci && npx vitest run && npm run build` → PASS (do not commit `internal/web/dist`).
- [ ] **Step 4:** `git status` shows no untracked build output.
