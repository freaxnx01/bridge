# Per-instance repo scope Implementation Plan (#414)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A host file `~/.config/bridge-serve/repos.json` with a `scope` block hides repos from the whole cockpit and stops every forge call for them.

**Architecture:** A pure `internal/scope` package parses/matches the patterns and a `Reloader` re-reads the file keeping the last good scope. The cockpit collector filters in `listRepos` (the single funnel before any forge fan-out), records hidden repos for the header and for session filtering, and reports load errors under source `scope`. `/api/repos` and `/api/dispatch/` use the same reloader; the Svelte header and Dispatcher area surface what is hidden.

**Tech Stack:** Go (stdlib `path`, `encoding/json`, `log/slog`, `testing` with hand-rolled fakes), Svelte 5 + vitest.

**Spec:** [`docs/specs/2026-12-17-serve-repo-scope-design.md`](../specs/2026-12-17-serve-repo-scope-design.md)

## Global Constraints

- File: `$XDG_CONFIG_HOME/bridge-serve/repos.json`, else `~/.config/bridge-serve/repos.json`.
- Shape: `{"scope": {"exclude": [...], "include": [...]}}`; unknown top-level keys ignored.
- Key `forge:owner/name`, lower-cased; patterns lower-cased; `path.Match` globs.
- In scope unless an `exclude` matches **and** no `include` matches. No file / no `scope` key → all in scope.
- Malformed (bad JSON, `path.ErrBadPattern`, pattern without `forge:` prefix) → keep last good scope (zero before first success), warn, error under source `scope`.
- No forge call for an out-of-scope repo.
- Copy: header `N repos hidden by scope` (singular `1 repo hidden by scope`); dispatcher note `N entries from repos outside this instance's scope`.
- JSON: `/api/pipeline` → `scopeHidden` (int, always present), `scope` (`{exclude, include}`, omitted when inactive). `/api/dispatch/history` and `/api/dispatch/ticks/{at}` → `scopeHidden`; `?scope=all` reveals.
- No new Go modules or npm packages. No `testify`. `gofmt`, `go vet`, `golangci-lint run`, `go test -race ./...` clean.
- Do not change `bridge dispatch`, `/api/overview`, `/api/agents`, `/api/capture/`, `/api/tools/`.

## Review Focus

- Scope edited while serve runs so a repo becomes hidden: it must leave the board within one runs tick, not linger until the 10-minute issues tick (Task 2 test `TestCollectRuns_RepoNewlyHidden_DropsFromBoard`).
- A session running in `<hidden repo>/.worktrees/x` must disappear, not show as an unattributed card (Task 3 test).
- Owner case: `github:FreaxNX01/Bridge` vs pattern `github:freaxnx01/*` must match (Task 1 test).
- A malformed file at first start must not hide everything (fail open) and must not spam the log every minute (Task 1 tests).
- A hidden repo's `/api/repos/{owner}/{name}` detail must answer 404 without a forge call (Task 4 test).

---

### Task 1: `internal/scope` — parse, match, load, reload

**Files:** `internal/scope/scope.go`, `internal/scope/scope_test.go`

**Interfaces:**
- Produces:
  - `type Scope struct { Exclude, Include []string }` (json tags `exclude`, `include`); zero value allows everything.
  - `func Parse(data []byte) (Scope, error)` — reads `{"scope": {...}}`, lower-cases patterns, validates.
  - `func (s Scope) Allows(forgeName, owner, name string) bool`
  - `func (s Scope) Active() bool` — `len(Exclude) > 0`.
  - `func Load(path string) (Scope, error)` — missing file → `Scope{}, nil`.
  - `var ErrNoForgePrefix = errors.New("pattern must start with forge:")`
  - `type Reloader struct { Path string; Log *slog.Logger; mu sync.Mutex; last Scope; lastErr string }`
  - `func (r *Reloader) Current() (Scope, error)`
  - `func (r *Reloader) Allows(forgeName, owner, name string) bool` — `Current()`'s scope, error ignored.

- [ ] **Step 1: Write the failing tests**

```go
func TestAllows_Table(t *testing.T) {
	s := Scope{
		Exclude: []string{"github:freaxnx01/*"},
		Include: []string{"github:freaxnx01/bridge", "github:freaxnx01/ai-instructions"},
	}
	tests := []struct {
		name               string
		forge, owner, repo string
		want               bool
	}{
		{"included beats excluded", "github", "freaxnx01", "bridge", true},
		{"excluded by glob", "github", "freaxnx01", "StringKing", false},
		{"other owner untouched", "github", "acme", "x", true},
		{"forge prefix matters", "forgejo", "freaxnx01", "StringKing", true},
		{"azure devops untouched", "azdo", "org", "proj", true},
		{"case-insensitive", "github", "FreaxNX01", "Bridge", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.Allows(tt.forge, tt.owner, tt.repo); got != tt.want {
				t.Fatalf("Allows(%s:%s/%s) = %v, want %v", tt.forge, tt.owner, tt.repo, got, tt.want)
			}
		})
	}
}

func TestAllows_ZeroScope_AllowsAll(t *testing.T) {
	if !(Scope{}).Allows("github", "freaxnx01", "x") {
		t.Fatal("zero scope must allow everything")
	}
}

func TestParse_Errors(t *testing.T) {
	for name, in := range map[string]string{
		"bad json":       `{`,
		"bad pattern":    `{"scope":{"exclude":["github:["]}}`,
		"no forge prefix": `{"scope":{"exclude":["freaxnx01/*"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(in)); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestParse_NoScopeKey_AllowsAll(t *testing.T) {
	s, err := Parse([]byte(`{"groups":{}}`))
	if err != nil || s.Active() {
		t.Fatalf("got %+v, %v; want inactive, nil", s, err)
	}
}

func TestLoad_MissingFile_NoScope(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "repos.json"))
	if err != nil || s.Active() {
		t.Fatalf("got %+v, %v", s, err)
	}
}

func TestReloader_Malformed_KeepsLastGoodAndWarnsOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	var logBuf bytes.Buffer
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(&logBuf, nil))}
	writeFile(t, p, `{"scope":{"exclude":["github:o/*"]}}`)
	if _, err := r.Current(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p, `{`)
	s1, err1 := r.Current()
	s2, err2 := r.Current()
	if err1 == nil || err2 == nil {
		t.Fatal("malformed file must report an error")
	}
	if s1.Allows("github", "o", "x") || s2.Allows("github", "o", "x") {
		t.Fatal("must keep the last good scope")
	}
	if n := strings.Count(logBuf.String(), "level=WARN"); n != 1 {
		t.Fatalf("want 1 warning for an unchanged error, got %d", n)
	}
}

func TestReloader_MalformedAtStart_FailsOpen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	writeFile(t, p, `{`)
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := r.Current()
	if err == nil || s.Active() {
		t.Fatalf("want inactive scope plus error, got %+v, %v", s, err)
	}
}
```

(`writeFile` is a test helper using `os.WriteFile` + `t.Fatal`.)

- [ ] **Step 2: Run** `go test ./internal/scope/` — Expected: FAIL (package does not compile).

- [ ] **Step 3: Implement** `internal/scope/scope.go`. Match key is `strings.ToLower(forge+":"+owner+"/"+name)`; `path.Match` errors in `Allows` are impossible after `Parse` validated each pattern (validate with `path.Match(p, "")` and `errors.Is(err, path.ErrBadPattern)`). `Reloader.Current` logs `Warn("repo scope unreadable, keeping last good", "path", ..., "error", ...)` only when the error text differs from `lastErr`, and `Info("repo scope readable again")` on recovery. Wrap errors as `fmt.Errorf("repo scope %s: %w", path, err)`.

- [ ] **Step 4: Run** `go test -race ./internal/scope/` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(scope): parse and reload the per-instance repo scope (#414)`

---

### Task 2: Collector filters repos by scope before any forge call

**Files:** `internal/cockpit/collector.go`, `internal/cockpit/board.go`, `internal/cockpit/collector_test.go`

**Interfaces:**
- Consumes: `scope.Scope`, `Scope.Allows`, `Scope.Active` (Task 1).
- Produces:
  - `Sources.Scope func() (scope.Scope, error)` — may be nil.
  - `const sourceScope = "scope"`
  - `type ScopeInfo struct { Exclude []string \`json:"exclude"\`; Include []string \`json:"include"\` }`
  - `Board.ScopeHidden int \`json:"scopeHidden"\``, `Board.Scope *ScopeInfo \`json:"scope,omitempty"\``
  - `Input.Hidden []RepoData`, `Input.Scope *ScopeInfo` (consumed by Task 3 and by `BuildBoard`)
  - Collector fields `hidden []RepoData`, `scope scope.Scope`.

- [ ] **Step 1: Write the failing tests** (add a `scope` field + `scopeErr` to `fakeWorld` and wire `Scope` in `sources()` when non-nil)

```go
func TestCollectIssues_OutOfScope_NoForgeCall(t *testing.T) {
	in, out := ghRepo("bridge"), ghRepo("game")
	w := newWorld(in, out)
	w.wired[key(in)], w.wired[key(out)] = true, true
	w.issues[key(out)] = []forge.Issue{{Number: 1, Labels: []string{dispatch.LabelAIImplement}}}
	w.scope = &scope.Scope{Exclude: []string{"github:o/*"}, Include: []string{"github:o/bridge"}}
	c := NewCollector(w.sources(), Intervals{}, newClock(t0).now, nil)
	c.CollectIssues(context.Background())
	c.CollectRuns(context.Background())
	for name, m := range map[string]map[string]int{"issues": w.issueCalls, "prs": w.prCalls, "milestones": w.msCalls, "runs": w.runCalls} {
		if n := w.calls(m, key(out)); n != 0 {
			t.Fatalf("%s calls for out-of-scope repo = %d, want 0", name, n)
		}
	}
	b := c.Board()
	if b.ScopeHidden != 1 || b.Scope == nil || b.Scope.Exclude[0] != "github:o/*" {
		t.Fatalf("scopeHidden=%d scope=%+v", b.ScopeHidden, b.Scope)
	}
}

func TestCollectIssues_ScopeError_ShowsUnderErrorsAndUsesReturnedScope(t *testing.T) {
	w := newWorld(ghRepo("bridge"), ghRepo("game"))
	w.scope = &scope.Scope{Exclude: []string{"github:o/game"}}
	w.scopeErr = errors.New("repo scope: bad json")
	c := NewCollector(w.sources(), Intervals{}, newClock(t0).now, nil)
	c.CollectIssues(context.Background())
	b := c.Board()
	if !slices.ContainsFunc(b.Errors, func(e SourceError) bool { return e.Source == "scope" }) {
		t.Fatalf("want a scope error, got %+v", b.Errors)
	}
	if w.calls(w.issueCalls, "o/game") != 0 {
		t.Fatal("the last good scope must still apply")
	}
}

func TestCollectRuns_RepoNewlyHidden_DropsFromBoard(t *testing.T) {
	r := ghRepo("game")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{{Number: 1, Labels: []string{dispatch.LabelNeedsEnrichment}}}
	c := NewCollector(w.sources(), Intervals{}, newClock(t0).now, nil)
	c.CollectIssues(context.Background())
	if len(c.Board().NeedsEnrichment) != 1 {
		t.Fatal("precondition: the issue is on the board")
	}
	w.set(func() { w.scope = &scope.Scope{Exclude: []string{"github:o/game"}} })
	c.CollectRuns(context.Background())
	if b := c.Board(); len(b.NeedsEnrichment) != 0 || b.ScopeHidden != 1 {
		t.Fatalf("hidden repo still on the board: %+v", b)
	}
}

func TestWriteChecks_OutOfScopeRepo_Refused(t *testing.T) {
	// A merge candidate on a hidden repo is neither a MergeCard nor an issue detail.
	r := ghRepo("game")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{{Number: 3, Labels: []string{dispatch.LabelAIDone}}}
	w.scope = &scope.Scope{Exclude: []string{"github:o/*"}}
	c := NewCollector(w.sources(), Intervals{}, newClock(t0).now, nil)
	c.CollectIssues(context.Background())
	if _, ok := c.MergeCard("o", "game", 3); ok {
		t.Fatal("merge card for a hidden repo")
	}
	if _, err := c.IssueDetail(context.Background(), "o", "game", 3); !errors.Is(err, ErrUnknownRepo) {
		t.Fatalf("IssueDetail err = %v, want ErrUnknownRepo", err)
	}
}

func TestCollector_NilScope_AllInScope(t *testing.T) {
	w := newWorld(ghRepo("a"))
	c := NewCollector(w.sources(), Intervals{}, newClock(t0).now, nil)
	c.CollectIssues(context.Background())
	if b := c.Board(); b.ScopeHidden != 0 || b.Scope != nil {
		t.Fatalf("got %+v", b)
	}
}
```

(`t0` is a fixed `time.Time` test anchor; declare it if the file has none.)

- [ ] **Step 2: Run** `go test ./internal/cockpit/ -run 'Scope|OutOfScope|NewlyHidden'` — Expected: FAIL (no `Sources.Scope`).

- [ ] **Step 3: Implement.** In `listRepos` (collector.go:904), after `Repos()`: call `applyScope(repos)` which reads `c.src.Scope` (nil → all in), sets/clears `c.errs[sourceScope]` under `mu`, partitions into in-scope and hidden, stores `c.hidden` (`baseRepoData(r, false)`) and `c.scope`, and removes from `c.repos` every entry whose key is hidden. Return only in-scope repos. In `rebuildLocked`, pass `Hidden: c.hidden` and `Scope` (`&ScopeInfo{...}` when `c.scope.Active()`, else nil) into `Input`; `BuildBoard` copies `len(in.Hidden)` → `ScopeHidden` and `in.Scope` → `Scope`. Keep `ScopeInfo` slices non-nil (`[]` not `null`). Update `Board()` to clone `Scope`.

- [ ] **Step 4: Run** `go test -race ./internal/cockpit/` — Expected: PASS (full package).

- [ ] **Step 5: Commit** `feat(cockpit): drop out-of-scope repos before any forge call (#414)`

---

### Task 3: Board drops sessions in hidden repos

**Files:** `internal/cockpit/board.go`, `internal/cockpit/board_test.go`

**Interfaces:**
- Consumes: `Input.Hidden []RepoData` (Task 2).
- Produces: `sessionCards(in Input)` skips sessions whose longest-prefix repo is hidden.

- [ ] **Step 1: Write the failing test**

```go
func TestBuildBoard_SessionInHiddenRepo_Dropped(t *testing.T) {
	in := Input{
		Repos:  []RepoData{{Forge: "github", Owner: "o", Name: "bridge", Path: "/r/bridge"}},
		Hidden: []RepoData{{Forge: "github", Owner: "o", Name: "game", Path: "/r/game"}},
		Sessions: []agentview.Session{
			{SessionID: "a", CWD: "/r/bridge"},
			{SessionID: "b", CWD: "/r/game/.worktrees/wt-1"},
			{SessionID: "c", CWD: "/elsewhere"},
		},
	}
	var ids []string
	for _, c := range BuildBoard(in).Running {
		ids = append(ids, c.SessionID)
	}
	if !slices.Equal(ids, []string{"a", "c"}) {
		t.Fatalf("sessions = %v, want [a c]", ids)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/cockpit/ -run SessionInHiddenRepo` — Expected: FAIL (`b` present).

- [ ] **Step 3: Implement** in `sessionCards`: resolve with `repoForCWD` over `append(slices.Clone(in.Repos), in.Hidden...)`; skip when the match is one of `in.Hidden` (compare by `repoName`). Sessions outside any repo stay, as today.

- [ ] **Step 4: Run** `go test -race ./internal/cockpit/` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(cockpit): hide sessions running in out-of-scope repos (#414)`

---

### Task 4: Serve wiring — reloader, collector source, `/api/repos`

**Files:** `cmd/bridge/serve_scope.go`, `cmd/bridge/serve_scope_test.go`, `cmd/bridge/serve.go`, `cmd/bridge/pipeline.go`

**Interfaces:**
- Consumes: `scope.Reloader` (Task 1), `cockpit.Sources.Scope` (Task 2).
- Produces:
  - `func repoScopePath() string` — XDG rule as `dispatchConfigPath` (`cmd/bridge/dispatch.go:188`) with dir `bridge-serve`, file `repos.json`.
  - `func scopedRepos(discover func() ([]core.Repo, error), allows func(forgeName, owner, name string) bool) func() ([]core.Repo, error)`
  - `cockpitSources(resolve clientResolver, bots []string, sc *scope.Reloader) cockpit.Sources` (new parameter; `Scope: sc.Current`).

- [ ] **Step 1: Write the failing tests**

```go
func TestRepoScopePath_XDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x")
	if got := repoScopePath(); got != "/x/bridge-serve/repos.json" {
		t.Fatalf("got %s", got)
	}
}

func TestScopedRepos_FiltersOutOfScope(t *testing.T) {
	all := []core.Repo{
		{Forge: "github", Owner: "freaxnx01", Name: "bridge"},
		{Forge: "github", Owner: "freaxnx01", Name: "StringKing"},
		{Forge: "azdo", Owner: "org", Name: "p"},
	}
	s := scope.Scope{Exclude: []string{"github:freaxnx01/*"}, Include: []string{"github:freaxnx01/bridge"}}
	got, err := scopedRepos(func() ([]core.Repo, error) { return all, nil }, s.Allows)()
	if err != nil || len(got) != 2 || got[0].Name != "bridge" || got[1].Name != "p" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestReposDetail_HiddenRepo_404WithoutForgeCall(t *testing.T) {
	calls := 0
	all := []core.Repo{{Forge: "github", Owner: "freaxnx01", Name: "StringKing"}}
	s := scope.Scope{Exclude: []string{"github:freaxnx01/*"}}
	h := &api.ReposHandler{
		Discover: scopedRepos(func() ([]core.Repo, error) { return all, nil }, s.Allows),
		Issues: func(context.Context, string, string, string) ([]forge.Issue, error) {
			calls++
			return nil, nil
		},
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/repos/freaxnx01/StringKing", nil))
	if rec.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("code=%d calls=%d", rec.Code, calls)
	}
}
```

- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'RepoScopePath|ScopedRepos|ReposDetail_Hidden'` — Expected: FAIL.

- [ ] **Step 3: Implement.** In `runServe` build one `sc := &scope.Reloader{Path: repoScopePath(), Log: slog.Default()}` and use it for `reposH.Discover: scopedRepos(reposWithMeta, sc.Allows)` and `cockpitSources(clients, bots, sc)`. Leave `overviewRepos`, `captureH`, `agentsH`, `/api/tools/` and the write-path lookups (`pipelineHandler`, `mergeInboxCard`, `inboxDiff`) on `reposWithMeta` — they gate on the snapshot first. Update other `cockpitSources` callers/tests to pass the new argument (nil `*scope.Reloader` → `Scope: nil`).

- [ ] **Step 4: Run** `go test -race ./cmd/bridge -run 'Scope|Repos|Serve|Cockpit'` then `just test-fast` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(serve): wire the repo scope into the collector and /api/repos (#414)`

---

### Task 5: Dispatcher history/ticks honour the scope

**Files:** `internal/api/dispatch.go`, `internal/api/dispatch_test.go`, `cmd/bridge/serve.go`

**Interfaces:**
- Consumes: `scope.Reloader.Allows` (Task 1).
- Produces:
  - `DispatchHandler.InScope func(owner, name string) bool` — nil = all in scope.
  - History response: `dispatchrun.History` fields plus `scopeHidden int` (embed in `struct{ dispatchrun.History; ScopeHidden int \`json:"scopeHidden"\` }`).
  - Tick response: `dispatch.JournalRecord` fields plus `scopeHidden`.
  - Query `scope=all` disables filtering; `scopeHidden` = distinct out-of-scope `owner/repo#issue` across the records read, reported in both modes.

- [ ] **Step 1: Write the failing tests**

```go
func TestDispatchHistory_OutOfScope_FilteredAndCounted(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	recs := []dispatch.JournalRecord{{At: at, Trigger: dispatch.TriggerTimer, Decisions: []dispatch.JournalDecision{
		{Owner: "freaxnx01", Repo: "bridge", Issue: 1},
		{Owner: "freaxnx01", Repo: "game", Issue: 2},
		{Owner: "freaxnx01", Repo: "game", Issue: 3},
	}}}
	h := &DispatchHandler{
		Ticks:   func(time.Time) ([]dispatch.JournalRecord, error) { return recs, nil },
		Now:     func() time.Time { return at.Add(time.Hour) },
		InScope: func(owner, name string) bool { return name == "bridge" },
	}
	var got struct {
		Summary     []dispatchrun.IssueSummary `json:"summary"`
		ScopeHidden int                        `json:"scopeHidden"`
	}
	getJSON(t, h, "/api/dispatch/history", &got)
	if len(got.Summary) != 1 || got.ScopeHidden != 2 {
		t.Fatalf("summary=%+v scopeHidden=%d", got.Summary, got.ScopeHidden)
	}
	getJSON(t, h, "/api/dispatch/history?scope=all", &got)
	if len(got.Summary) != 3 || got.ScopeHidden != 2 {
		t.Fatalf("scope=all: summary=%d scopeHidden=%d", len(got.Summary), got.ScopeHidden)
	}
}

func TestDispatchTick_OutOfScope_DecisionsFiltered(t *testing.T) {
	// same records; GET /api/dispatch/ticks/<at> returns 1 decision and scopeHidden 2,
	// and with ?scope=all returns 3 decisions.
}

func TestDispatchHistory_NilInScope_Unfiltered(t *testing.T) {
	// InScope nil → 3 summary rows, scopeHidden 0.
}
```

(Write the two stubbed tests out in full in the same shape; `getJSON` is a small helper doing the request + `json.Unmarshal`, reuse an existing one in the package if present.)

- [ ] **Step 2: Run** `go test ./internal/api -run 'Dispatch.*Scope|NilInScope'` — Expected: FAIL.

- [ ] **Step 3: Implement** `func (h *DispatchHandler) scoped(recs []dispatch.JournalRecord, all bool) ([]dispatch.JournalRecord, int)` — copies each record with out-of-scope decisions removed (unless `all`), counting distinct hidden issues; `history` and `tick` call it before `Summarize` / before writing. Never mutate the slices `Ticks` returned. In `runServe` set `InScope: func(o, n string) bool { return sc.Allows("github", o, n) }` (dispatch is GitHub-only, `internal/cockpit/collector.go:394-400`).

- [ ] **Step 4: Run** `go test -race ./internal/api/` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(dispatch): hide out-of-scope entries in the dispatcher history (#414)`

---

### Task 6: Web — header indicator and dispatcher note

**Files:** `web/src/lib/components/Header.svelte`, `web/src/lib/components/Header.test.js`, `web/src/App.svelte`, `web/src/routes/Dispatcher.svelte`, `web/src/routes/Dispatcher.test.js`, `web/src/lib/stores/dispatchHistory.js`

**Interfaces:**
- Consumes: `scopeHidden`, `scope` on `/api/pipeline` (Task 2); `scopeHidden` + `?scope=all` on `/api/dispatch/*` (Task 5).
- Produces: `Header` props `scopeHidden = 0`, `scope = null`; `loadHistory(days, all = false)`, `loadTick(at, all = false)` appending `scope=all`.

- [ ] **Step 1: Write the failing tests**

```js
// Header.test.js
import { render, screen } from '@testing-library/svelte'
import { describe, it, expect } from 'vitest'
import Header from './Header.svelte'

describe('Header scope indicator', () => {
  it('shows the hidden count with the patterns as tooltip', () => {
    render(Header, { area: 'inbox', scopeHidden: 12,
      scope: { exclude: ['github:freaxnx01/*'], include: ['github:freaxnx01/bridge'] } })
    const s = screen.getByText('12 repos hidden by scope')
    expect(s.getAttribute('title')).toContain('exclude: github:freaxnx01/*')
    expect(s.getAttribute('title')).toContain('include: github:freaxnx01/bridge')
  })
  it('uses the singular for one repo', () => {
    render(Header, { area: 'inbox', scopeHidden: 1, scope: { exclude: ['github:x/*'], include: [] } })
    expect(screen.getByText('1 repo hidden by scope')).toBeTruthy()
  })
  it('shows nothing without hidden repos', () => {
    render(Header, { area: 'inbox' })
    expect(screen.queryByText(/hidden by scope/)).toBeNull()
  })
})

// Dispatcher.test.js — add
it('shows the out-of-scope note and reveals with scope=all', async () => {
  // mock fetch: first call returns history({ scopeHidden: 2 }); assert the URL has no scope=all
  // screen.getByText("2 entries from repos outside this instance's scope")
  // click the "show" button → next fetch URL contains "scope=all", button now reads "hide"
})
it('shows no note when scopeHidden is 0', async () => { /* history() → no note */ })
```

(Write the two Dispatcher tests in full with the file's existing fetch mocking.)

- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/components/Header.test.js src/routes/Dispatcher.test.js` — Expected: FAIL.

- [ ] **Step 3: Implement.** Header: a `<span class="signal">` in `.signals` when `scopeHidden > 0`, `title` = `exclude: a, b` and `include: c` on two lines. App.svelte: pass `scopeHidden={$pipeline?.scopeHidden ?? 0}` and `scope={$pipeline?.scope ?? null}`. Dispatcher: `let showAll = $state(false)`; the history load and the tick-detail load pass it; a `role="note"` line with the copy and a toggle button `show` / `hide` when `history?.scopeHidden > 0`. Run `just sync-build` only if the repo's flow requires committing `dist` (CI uses the placeholder — see AGENT-NOTES).

- [ ] **Step 4: Run** `cd web && npx vitest run` — Expected: all PASS.

- [ ] **Step 5: Commit** `feat(webui): show repos hidden by scope in header and dispatcher (#414)`

---

### Task 7: Docs and final verification

**Files:** `docs/cockpit.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: everything above.

- [ ] **Step 1: Document** in `docs/cockpit.md` a `## Repo scope` section: file path (XDG rule), JSON example from the spec, matching rule, re-read on every collect, malformed → last good + `errors` source `scope`, missing → no scope, what disappears (board, inbox, sessions, `/api/repos`, write endpoints' 409s), dispatcher note + `?scope=all`, and what stays unscoped (`/api/overview`, `/api/agents`, `/api/capture/`, `/api/tools/`, `bridge dispatch`). Add `scopeHidden` / `scope` to `GET /api/pipeline` and `scopeHidden` / `?scope=all` to the two dispatch endpoints. Add an `[Unreleased]` → `Added` line to `CHANGELOG.md`.

- [ ] **Step 2: Verify** — `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `cd web && npx vitest run`. Expected: all clean/PASS.

- [ ] **Step 3: Commit** `docs(cockpit): document the per-instance repo scope (#414)`
