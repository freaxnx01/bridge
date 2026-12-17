# Cockpit Weekly Subscription Usage Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `#stats` cockpit area showing where this host's Claude subscription went in the current and previous weekly window. API-equivalent cost is broken down by source, project, session, model, main/subagent, token class, context size and day, with a burn-rate projection.

**Architecture:**

- The new pure code lives in `internal/usage`:
  - reset-window arithmetic
  - a deduplicating, caching transcript scanner
  - classification
  - a report builder
- `internal/api/usage.go` serves `GET /api/usage/weekly`, memoized for 60 s.
- `dispatch.json` gains a `usage` object.
- The Svelte cockpit gets a Stats route.
- The existing budget-rung measurement (`ScanTranscripts`, `SumWindow`, `MeasureWindowUSD`) is untouched.

**Tech Stack:** Go (stdlib), Svelte 5 + Vitest in `web/`.

**Spec:** [`docs/superpowers/specs/2026-12-17-cockpit-weekly-usage-design.md`](../specs/2026-12-17-cockpit-weekly-usage-design.md)

## Global Constraints

- Logic lives in `internal/`. `cmd/bridge` only wires. No new Go modules, no new npm packages. `time/tzdata` is stdlib.
- Stdlib `testing`, table-driven, hand-rolled fakes. `go test -race ./...`, `go vet ./...`, `gofmt -l .` (empty) and `golangci-lint run` must all be clean.
- Frontend: `cd web && npm test` and `npm run build` must be green. `internal/web/dist` tracks only `placeholder`, so do not commit build output.
- **Budget rung byte-identical:** do not change `usage.ScanTranscripts`, `usage.SumWindow`, `usage.Turn` or `dispatchrun.MeasureWindowUSD`. Their existing tests must pass unmodified.
- The new endpoint is an open `GET`. No new `POST`s.
- JSON field names are camelCase. Slices are always `[]`, never `null`.
- `App.svelte`, `Header.svelte` and `route.js` edits are limited to adding one area (`stats`).
- Every figure in the UI is labelled "API-equivalent" and "this host only". Never call a figure the quota or limit.

## Review Focus

1. **Duplicate rows:** the same `(message.id, requestId)` in two rows or two files is counted once (Task 2).
2. **Autopilot trap:** a `cwd` of `~/repos/…/agent-workflow/.worktrees/autopilot` is `interactive` (Task 3).
3. **DST:** a window spanning 2026-10-25 is anchored at the configured local time on both ends (Task 1).
4. **Fresh install:** no transcripts and no ledger give 200 with zero totals and `[]` arrays (Task 7).
5. **Pipeline runs** count in source and days, but not in model, agent or token class (Task 4).

---

### Task 1: Weekly reset window

**Files:** `internal/usage/window.go`, `internal/usage/window_test.go`

**Interfaces:**

```go
type WeeklyReset struct {
    Weekday time.Weekday
    Hour, Minute int
    Loc *time.Location
}
func ParseWeeklyReset(s string) (WeeklyReset, error) // "Sun 18:00 Europe/Zurich"
func (r WeeklyReset) Window(now time.Time) (from, to time.Time)
func RollingWindow(now time.Time) (from, to time.Time) // [now-7d, now)
```

- [ ] **Step 1: Write the failing test**

```go
package usage

import (
	"testing"
	"time"
)

func TestParseWeeklyReset_Inputs_ParsesOrRejects(t *testing.T) {
	ok := []string{"Sun 18:00 Europe/Zurich", "mon 00:00 UTC", "Fri 23:59 America/New_York"}
	for _, s := range ok {
		if _, err := ParseWeeklyReset(s); err != nil {
			t.Errorf("%q: unexpected error %v", s, err)
		}
	}
	bad := []string{"", "Sun", "Sun 18:00", "Xyz 18:00 UTC", "Sun 25:00 UTC", "Sun 18:60 UTC", "Sun 18:00 Mars/Base"}
	for _, s := range bad {
		if _, err := ParseWeeklyReset(s); err == nil {
			t.Errorf("%q: want error", s)
		}
	}
}

func TestWeeklyResetWindow_Now_AnchorsOnLatestReset(t *testing.T) {
	r, err := ParseWeeklyReset("Sun 18:00 Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	zh := r.Loc
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, zh) }
	cases := []struct {
		name     string
		now      time.Time
		from, to time.Time
	}{
		{"mid-week", at(2026, 12, 17, 11, 0), at(2026, 12, 13, 18, 0), at(2026, 12, 20, 18, 0)},
		{"exactly at reset", at(2026, 12, 13, 18, 0), at(2026, 12, 13, 18, 0), at(2026, 12, 20, 18, 0)},
		{"one minute before reset", at(2026, 12, 13, 17, 59), at(2026, 12, 6, 18, 0), at(2026, 12, 13, 18, 0)},
		// DST ends 2026-10-25 03:00 → 02:00 in Zurich; window is 169h long but still 18:00 local at both ends.
		{"spans DST end", at(2026, 10, 27, 9, 0), at(2026, 10, 25, 18, 0), at(2026, 11, 1, 18, 0)},
		{"DST in window", at(2026, 10, 24, 9, 0), at(2026, 10, 18, 18, 0), at(2026, 10, 25, 18, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to := r.Window(c.now)
			if !from.Equal(c.from) || !to.Equal(c.to) {
				t.Fatalf("got [%v, %v), want [%v, %v)", from, to, c.from, c.to)
			}
		})
	}
}

func TestWeeklyResetWindow_PreviousWindow_IsAdjacent(t *testing.T) {
	r, _ := ParseWeeklyReset("Sun 18:00 Europe/Zurich")
	from, _ := r.Window(time.Date(2026, 12, 17, 11, 0, 0, 0, r.Loc))
	pFrom, pTo := r.Window(from.Add(-time.Nanosecond))
	if !pTo.Equal(from) || !pFrom.Equal(time.Date(2026, 12, 6, 18, 0, 0, 0, r.Loc)) {
		t.Fatalf("previous = [%v, %v)", pFrom, pTo)
	}
}

func TestRollingWindow_Now_IsTrailingSevenDays(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	from, to := RollingWindow(now)
	if !to.Equal(now) || !from.Equal(now.AddDate(0, 0, -7)) {
		t.Fatalf("got [%v, %v)", from, to)
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/usage -run 'WeeklyReset|RollingWindow'`. Expected: FAIL (undefined).
- [ ] **Step 3: Implement.**
  - Add `import _ "time/tzdata"` in `window.go`, with a comment that the Windows build has no system zoneinfo.
  - Parse with `strings.Fields` (exactly 3 fields).
  - Map weekdays case-insensitively over the 3-letter prefixes.
  - Read `HH:MM` with `fmt.Sscanf` plus range checks, and the zone with `time.LoadLocation`. Wrap errors as `fmt.Errorf("usage.weekly_reset %q: …", s)`.
  - `Window`:
    - `n := now.In(r.Loc)`
    - `cand := time.Date(n.Year(), n.Month(), n.Day(), r.Hour, r.Minute, 0, 0, r.Loc)`
    - Step `cand` back one calendar day at a time with `time.Date(y, m, d-1, …)` until `cand.Weekday() == r.Weekday && !cand.After(n)`.
    - `to` = `time.Date(y, m, d+7, r.Hour, r.Minute, 0, 0, r.Loc)` from `cand`.
    - Never add `168*time.Hour`.
- [ ] **Step 4:** Run the same tests. Expected: PASS.
- [ ] **Step 5:** Commit `feat(usage): weekly reset window arithmetic (#452)`.

### Task 2: Deduplicating, caching transcript scanner

**Files:** `internal/usage/scan.go`, `internal/usage/scan_test.go`

**Interfaces:**

```go
type Entry struct {
    At         time.Time
    Model      string
    Tokens     Tokens
    SessionID  string
    Cwd        string
    ProjectDir string // first path segment under Root
    Subagent   bool   // a "subagents" path segment, or isSidechain
    MessageID  string
    RequestID  string
}
func (e Entry) Context() int // Input + CacheRead + CacheWrite

type Scanner struct { Root string; mu sync.Mutex; files map[string]cachedFile }
type cachedFile struct { size int64; mtime time.Time; entries []Entry }
func (s *Scanner) Scan(ctx context.Context, since time.Time) ([]Entry, error)
```

- [ ] **Step 1: Write the failing test.** Reuse `writeTranscript` from `transcript_test.go`.

```go
func fullRow(ts, model, msgID, reqID, session, cwd string, sidechain bool, in, out, cr, cw int) string {
	b, _ := json.Marshal(map[string]any{
		"type": "assistant", "timestamp": ts, "requestId": reqID, "sessionId": session,
		"cwd": cwd, "isSidechain": sidechain,
		"message": map[string]any{"id": msgID, "model": model, "usage": map[string]int{
			"input_tokens": in, "output_tokens": out,
			"cache_read_input_tokens": cr, "cache_creation_input_tokens": cw}},
	})
	return string(b) + "\n"
}

func TestScannerScan_DuplicateBlocksAcrossFiles_CountedOnce(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339)
	r := fullRow(ts, "claude-opus-5-5", "msg_1", "req_1", "s1", "/h/repo", false, 1, 2, 3, 4)
	writeTranscript(t, filepath.Join(root, "p1"), "s1.jsonl", r+r+"{corrupt\n", now)
	writeTranscript(t, filepath.Join(root, "p1"), "s1-fork.jsonl", r, now)
	s := &Scanner{Root: root}
	got, err := s.Scan(context.Background(), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 deduplicated entry, got %d", len(got))
	}
	if got[0].ProjectDir != "p1" || got[0].SessionID != "s1" || got[0].Cwd != "/h/repo" || got[0].Context() != 1+3+4 {
		t.Fatalf("fields: %+v", got[0])
	}
}

func TestScannerScan_SubagentPathOrSidechain_MarkedSubagent(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339)
	writeTranscript(t, filepath.Join(root, "p1", "s1", "subagents"), "agent-a.jsonl",
		fullRow(ts, "claude-opus-5-5", "m1", "r1", "s1", "/h/repo", false, 1, 1, 1, 1), now)
	writeTranscript(t, filepath.Join(root, "p1"), "s1.jsonl",
		fullRow(ts, "claude-opus-5-5", "m2", "r2", "s1", "/h/repo", true, 1, 1, 1, 1)+
			fullRow(ts, "claude-opus-5-5", "m3", "r3", "s1", "/h/repo", false, 1, 1, 1, 1), now)
	got, err := (&Scanner{Root: root}).Scan(context.Background(), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sub := map[string]bool{}
	for _, e := range got {
		sub[e.MessageID] = e.Subagent
		if e.ProjectDir != "p1" {
			t.Errorf("%s: ProjectDir %q, want p1", e.MessageID, e.ProjectDir)
		}
	}
	if !sub["m1"] || !sub["m2"] || sub["m3"] {
		t.Fatalf("subagent flags: %v", sub)
	}
}

func TestScannerScan_MissingRoot_ReturnsEmpty(t *testing.T) {
	got, err := (&Scanner{Root: filepath.Join(t.TempDir(), "nope")}).Scan(context.Background(), time.Now().Add(-time.Hour))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestScannerScan_OldRowsAndOldFiles_Skipped(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour)
	writeTranscript(t, filepath.Join(root, "p"), "old.jsonl",
		fullRow(now.Add(-48*time.Hour).Format(time.RFC3339), "m", "a", "a", "s", "/c", false, 1, 1, 1, 1), now.Add(-48*time.Hour))
	writeTranscript(t, filepath.Join(root, "p"), "mixed.jsonl",
		fullRow(now.Add(-48*time.Hour).Format(time.RFC3339), "m", "b", "b", "s", "/c", false, 1, 1, 1, 1)+
			fullRow(now.Add(-time.Hour).Format(time.RFC3339), "m", "c", "c", "s", "/c", false, 1, 1, 1, 1), now)
	got, _ := (&Scanner{Root: root}).Scan(context.Background(), since)
	if len(got) != 1 || got[0].MessageID != "c" {
		t.Fatalf("got %+v", got)
	}
}

func TestScannerScan_UnchangedFile_NotReparsed_AppendedFile_Reparsed(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339)
	path := writeTranscript(t, filepath.Join(root, "p"), "s.jsonl",
		fullRow(ts, "m", "a", "a", "s", "/c", false, 1, 1, 1, 1), now.Add(-time.Minute))
	s := &Scanner{Root: root}
	since := now.Add(-24 * time.Hour)
	if got, _ := s.Scan(context.Background(), since); len(got) != 1 {
		t.Fatalf("first scan: %d", len(got))
	}
	// Corrupt the cached entry in place: an unchanged file must be served from cache.
	s.files[path] = cachedFile{size: s.files[path].size, mtime: s.files[path].mtime, entries: nil}
	if got, _ := s.Scan(context.Background(), since); len(got) != 0 {
		t.Fatalf("unchanged file was re-parsed")
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(fullRow(ts, "m", "b", "b", "s", "/c", false, 1, 1, 1, 1))
	_ = f.Close()
	if got, _ := s.Scan(context.Background(), since); len(got) != 2 {
		t.Fatalf("appended file not re-parsed: %d", len(got))
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/usage -run Scanner`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Walk the tree like `ScanTranscripts`: missing root → `nil, nil`; honour `ctx`; skip files whose mtime is before `since`.
  - For each file, compare its size and mtime with the cache, and re-parse only on a change. After the walk, drop cache keys not seen.
  - Line loop:
    - `bufio.Scanner` with `maxLineBytes`
    - skip the line unless `bytes.Contains(line, []byte("\"usage\""))`
    - unmarshal into a row struct with `type`, `timestamp`, `requestId`, `sessionId`, `cwd`, `isSidechain`, `message.{id,model,usage}`
    - keep only `type == "assistant"` with usage and a non-zero timestamp
  - Cache all parsed entries for a file. Filter by `At >= since` at return time.
  - `ProjectDir` = the first element of `filepath.Rel(Root, path)`. `Subagent` = `isSidechain` or any path element equal to `"subagents"`.
  - Dedupe across all files in walk order with a `map[[2]string]bool`, skipping the check when both ids are empty.
  - Guard `files` with `mu` for the whole Scan.
- [ ] **Step 4:** Run `go test -race ./internal/usage`. Expected: PASS, and the existing `transcript_test.go` is unchanged and green.
- [ ] **Step 5:** Commit `feat(usage): deduplicating cached transcript scanner (#452)`.

### Task 3: Classification

**Files:** `internal/usage/classify.go`, `internal/usage/classify_test.go`

**Interfaces:**

```go
const (SourceInteractive = "interactive"; SourceAutopilot = "autopilot"; SourcePipeline = "pipeline")
type Classifier struct { Home, AutopilotRoot string } // AutopilotRoot default: Home/.cache/agent-workflow/autopilot
func (c Classifier) Source(e Entry) string
func (c Classifier) Project(e Entry) string
func Worktree(cwd string) string
```

- [ ] **Step 1: Write the failing test**

```go
func TestClassifier_Cwd_SourceProjectWorktree(t *testing.T) {
	c := Classifier{Home: "/home/u", AutopilotRoot: "/home/u/.cache/agent-workflow/autopilot"}
	cases := []struct {
		name, cwd, projectDir, source, project, worktree string
	}{
		{"plain repo", "/home/u/repos/gh/o/bridge", "-home-u-repos-gh-o-bridge", "interactive", "repos/gh/o/bridge", ""},
		{"project worktree", "/home/u/repos/gh/o/bridge/.worktrees/bc81867f", "x", "interactive", "repos/gh/o/bridge", "bc81867f"},
		{"claude agent worktree", "/home/u/repos/o/app/.claude/worktrees/agent-a1", "x", "interactive", "repos/o/app", "agent-a1"},
		{"autopilot trap: worktree named autopilot", "/home/u/repos/o/agent-workflow/.worktrees/autopilot", "x", "interactive", "repos/o/agent-workflow", "autopilot"},
		{"autopilot session", "/home/u/.cache/agent-workflow/autopilot/o__bridge/clone", "x", "autopilot", "autopilot/o__bridge", ""},
		{"autopilot root prefix but sibling dir", "/home/u/.cache/agent-workflow/autopilot-old/x", "x", "interactive", ".cache/agent-workflow/autopilot-old/x", ""},
		{"empty cwd, autopilot project dir", "", "-home-u--cache-agent-workflow-autopilot-o--bridge", "autopilot", "-home-u--cache-agent-workflow-autopilot-o--bridge", ""},
		{"empty cwd, other project dir", "", "-home-u-repos-x", "interactive", "-home-u-repos-x", ""},
		{"outside home", "/srv/work", "x", "interactive", "/srv/work", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := Entry{Cwd: tc.cwd, ProjectDir: tc.projectDir}
			if got := c.Source(e); got != tc.source {
				t.Errorf("Source = %q, want %q", got, tc.source)
			}
			if got := c.Project(e); got != tc.project {
				t.Errorf("Project = %q, want %q", got, tc.project)
			}
			if got := Worktree(tc.cwd); got != tc.worktree {
				t.Errorf("Worktree = %q, want %q", got, tc.worktree)
			}
		})
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/usage -run Classifier`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Use a path-prefix test on `filepath.Clean` values: `p == root || strings.HasPrefix(p, root+string(filepath.Separator))`.
  - Mangled fallback: `strings.NewReplacer("/", "-", ".", "-").Replace(AutopilotRoot)`, compared with `strings.HasPrefix(ProjectDir, mangled)`.
  - Project:
    - autopilot: `"autopilot/" +` the first segment after the root
    - otherwise: cut at the first `/.worktrees/` or `/.claude/worktrees/`, then make it relative to `Home` when under it (absolute otherwise)
    - empty cwd: `ProjectDir`
  - `Worktree`: the segment right after either marker.
- [ ] **Step 4:** Run `go test ./internal/usage`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(usage): classify transcript turns by source, project and worktree (#452)`.

### Task 4: Report builder and projection

**Files:** `internal/usage/report.go`, `internal/usage/report_test.go`

**Interfaces:**

```go
type Slice struct { Key string `json:"key"`; USD float64 `json:"usd"`; Share float64 `json:"share"` }
type Day struct { Date string `json:"date"`; USD float64 `json:"usd"`; BySource map[string]float64 `json:"bySource"` }
type ContextStats struct { Threshold int `json:"threshold"`; Turns int `json:"turns"`; HeavyTurns int `json:"heavyTurns"`; HeavyUSD float64 `json:"heavyUsd"` }
type SessionRow struct {
    ID string `json:"id"`; Project string `json:"project"`; Worktree string `json:"worktree"`; Source string `json:"source"`
    Start time.Time `json:"start"`; USD float64 `json:"usd"`; Turns int `json:"turns"`; SubagentUSD float64 `json:"subagentUsd"`; PeakContext int `json:"peakContext"`
}
type Projection struct {
    ElapsedHours float64 `json:"elapsedHours"`; RemainingHours float64 `json:"remainingHours"`
    PaceUSDPerDay float64 `json:"paceUsdPerDay"`; ProjectedUSD float64 `json:"projectedUsd"`; PreviousUSD float64 `json:"previousUsd"`
    BudgetUSD float64 `json:"budgetUsd,omitempty"`; ReachesBudgetAt *time.Time `json:"reachesBudgetAt"`; Warning bool `json:"warning"`
}
type Report struct {
    From time.Time `json:"from"`; To time.Time `json:"to"`; TotalUSD float64 `json:"totalUsd"`
    BySource, ByProject, ByModel, ByAgent, ByTokenClass []Slice  // json: bySource, byProject, byModel, byAgent, byTokenClass
    Context ContextStats `json:"context"`; Days []Day `json:"days"`; TopSessions []SessionRow `json:"topSessions"`
    Projection *Projection `json:"projection"`
}
type Options struct {
    From, To, Now time.Time; Loc *time.Location; Classifier Classifier
    ContextThreshold, TopSessions, TopProjects int
}
func BuildReport(entries []Entry, runs []Run, p Pricing, o Options) Report
func Project(r Report, previousUSD, budgetUSD float64, now time.Time) *Projection
```

- [ ] **Step 1: Write the failing test**

```go
func reportFixture() ([]Entry, []Run, Options) {
	loc := time.UTC
	from := time.Date(2026, 12, 13, 18, 0, 0, 0, loc)
	o := Options{From: from, To: from.AddDate(0, 0, 7), Now: from.Add(60 * time.Hour), Loc: loc,
		Classifier: Classifier{Home: "/h", AutopilotRoot: "/h/.cache/agent-workflow/autopilot"},
		ContextThreshold: 200000, TopSessions: 10, TopProjects: 1}
	e := []Entry{
		// opus: output 1M tok = $75
		{At: from.Add(time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{Output: 1_000_000}, SessionID: "s1", Cwd: "/h/repos/a"},
		// opus cache read 300k → heavy context, $0.45
		{At: from.Add(26 * time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{CacheRead: 300_000}, SessionID: "s1", Cwd: "/h/repos/a/.worktrees/w1", Subagent: true},
		// sonnet output 1M = $15, autopilot
		{At: from.Add(27 * time.Hour), Model: "claude-sonnet-4-6", Tokens: Tokens{Output: 1_000_000}, SessionID: "s2", Cwd: "/h/.cache/agent-workflow/autopilot/o__b/x"},
		// outside the window
		{At: from.Add(-time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{Output: 1_000_000}, SessionID: "s0", Cwd: "/h/repos/a"},
	}
	runs := []Run{{At: from.Add(2 * time.Hour), Repo: "bridge", Issue: 1, EstUSD: 10}, {At: from.Add(-time.Hour), EstUSD: 99}}
	return e, runs, o
}

func TestBuildReport_Fixture_BreaksDownCost(t *testing.T) {
	e, runs, o := reportFixture()
	r := BuildReport(e, runs, DefaultPricing(), o)
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if !near(r.TotalUSD, 75+0.45+15+10) {
		t.Fatalf("total %v", r.TotalUSD)
	}
	want := map[string]float64{"interactive": 75.45, "autopilot": 15, "pipeline": 10}
	for _, s := range r.BySource {
		if !near(s.USD, want[s.Key]) {
			t.Errorf("source %s = %v", s.Key, s.USD)
		}
	}
	if r.BySource[0].Key != "interactive" {
		t.Errorf("bySource not sorted desc: %+v", r.BySource)
	}
	sum := 0.0
	for _, s := range r.BySource {
		sum += s.Share
	}
	if !near(sum, 1) {
		t.Errorf("shares sum %v", sum)
	}
	// model/agent/token class exclude pipeline
	modelTotal := 0.0
	for _, s := range r.ByModel {
		modelTotal += s.USD
	}
	if !near(modelTotal, 90.45) {
		t.Errorf("byModel total %v, want transcript-only 90.45", modelTotal)
	}
	// TopProjects=1 → top project + "other"
	if len(r.ByProject) != 2 || r.ByProject[1].Key != "other" {
		t.Errorf("byProject %+v", r.ByProject)
	}
	if r.Context.Turns != 3 || r.Context.HeavyTurns != 1 || !near(r.Context.HeavyUSD, 0.45) {
		t.Errorf("context %+v", r.Context)
	}
	// Days from From to Now in Loc: 13, 14, 15, 16 Dec (Now = 16 Dec 06:00)
	if len(r.Days) != 4 || r.Days[0].Date != "2026-12-13" || r.Days[3].Date != "2026-12-16" {
		t.Errorf("days %+v", r.Days)
	}
	if !near(r.Days[0].BySource["pipeline"], 10) {
		t.Errorf("pipeline missing from day 1: %+v", r.Days[0])
	}
	s1 := r.TopSessions[0]
	if s1.ID != "s1" || s1.Turns != 2 || !near(s1.SubagentUSD, 0.45) || s1.PeakContext != 300_000 || !s1.Start.Equal(o.From.Add(time.Hour)) {
		t.Errorf("top session %+v", s1)
	}
}

func TestBuildReport_NoData_EmptySlicesNotNil(t *testing.T) {
	_, _, o := reportFixture()
	r := BuildReport(nil, nil, DefaultPricing(), o)
	b, _ := json.Marshal(r)
	for _, k := range []string{`"bySource":[]`, `"topSessions":[]`, `"byModel":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("missing %s in %s", k, b)
		}
	}
}

func TestProject_PaceAndBudget_ProjectsAndWarns(t *testing.T) {
	from := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	r := Report{From: from, To: from.AddDate(0, 0, 7), TotalUSD: 300}
	now := from.Add(72 * time.Hour) // 3 days → $100/day, 4 days left
	p := Project(r, 650, 0, now)
	if p == nil || p.PaceUSDPerDay != 100 || p.ProjectedUSD != 700 || p.PreviousUSD != 650 || p.ReachesBudgetAt != nil || p.Warning {
		t.Fatalf("no budget: %+v", p)
	}
	p = Project(r, 650, 500, now)
	want := now.Add(48 * time.Hour)
	if p.ReachesBudgetAt == nil || !p.ReachesBudgetAt.Equal(want) || !p.Warning {
		t.Fatalf("budget 500: %+v", p)
	}
	p = Project(r, 650, 2000, now)
	if p.ReachesBudgetAt != nil || p.Warning {
		t.Fatalf("budget beyond reset: %+v", p)
	}
	if Project(r, 650, 0, from.Add(5*time.Hour)) != nil {
		t.Fatal("projection under 6h must be nil")
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/usage -run 'BuildReport|Project_'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Filter entries and runs to `[From, To)`.
  - Price each entry with `p.CostOf`. Accumulate maps per dimension:
    - Model key = `e.Model`.
    - Agent = `main`/`subagent`.
    - Token class = per-class cost using `p.RateFor(e.Model)` term by term: `input`, `output`, `cache_read`, `cache_write`.
    - Context heavy when `e.Context() > ContextThreshold`.
  - Runs go to source `pipeline`, to project `pipeline/<repo>`, and to the day of `r.At.In(Loc)`.
  - `toSlices(map)` sorts by USD descending, then key ascending, and computes the share against the slice set's own total. That is the grand total for source and project, and the transcript total for the others. Return `[]Slice{}` when empty.
  - Projects: the top `TopProjects`, with the rest summed into `"other"` when non-zero.
  - Days: iterate calendar dates with `time.Date(y, m, d+i, 0, 0, 0, 0, Loc)` from `From` to `min(To, Now)`, formatted `2006-01-02`.
  - Sessions: group by `SessionID`, sort by USD descending, cut at `TopSessions`. Project, worktree and source come from the session's first entry.
  - `Project()`:
    - return `nil` if `now - From < 6h`
    - `pace = Total / elapsedDays`, `projected = Total + pace*remainingDays`
    - if `budget > 0 && pace > 0 && Total < budget`: `at = now + (budget-Total)/pace days`, and set `ReachesBudgetAt`/`Warning` only when `at.Before(To)`
    - if `Total >= budget > 0`: `ReachesBudgetAt = now`, `Warning = true`
- [ ] **Step 4:** Run `go test -race ./internal/usage`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(usage): weekly usage report and burn-rate projection (#452)`.

### Task 5: `usage` config in dispatch.json

**Files:** `internal/dispatch/types.go`, `internal/dispatch/config.go`, `internal/dispatch/config_test.go`

**Interfaces:**

```go
type UsageView struct {
    WeeklyReset            string  `json:"weekly_reset,omitempty"`
    WeeklyBudgetUSD        float64 `json:"weekly_budget_usd,omitempty"`
    ContextThresholdTokens int     `json:"context_threshold_tokens,omitempty"`
}
// Config gains: Usage UsageView `json:"usage"`
```

- [ ] **Step 1: Write the failing test**

```go
func TestLoadConfig_UsageBlock_ReadOverDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dispatch.json")
	if err := os.WriteFile(path, []byte(`{"usage":{"weekly_reset":"Sun 18:00 Europe/Zurich","weekly_budget_usd":900}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Usage.WeeklyReset != "Sun 18:00 Europe/Zurich" || c.Usage.WeeklyBudgetUSD != 900 || c.Usage.ContextThresholdTokens != 200000 {
		t.Fatalf("usage = %+v", c.Usage)
	}
	if c.Budget.WindowHours != 5 {
		t.Fatalf("budget defaults lost: %+v", c.Budget)
	}
}

func TestDefaultConfig_Usage_UnsetResetDefaultThreshold(t *testing.T) {
	u := DefaultConfig().Usage
	if u.WeeklyReset != "" || u.WeeklyBudgetUSD != 0 || u.ContextThresholdTokens != 200000 {
		t.Fatalf("defaults = %+v", u)
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/dispatch -run Usage`. Expected: FAIL.
- [ ] **Step 3:** Add the type and field. In `DefaultConfig()` set `Usage: UsageView{ContextThresholdTokens: 200000}`. The dispatcher must not read `Usage` anywhere. Add a doc comment saying it configures the cockpit's usage view only.
- [ ] **Step 4:** Run `go test -race ./internal/dispatch`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(dispatch): usage view settings in dispatch.json (#452)`.

### Task 6: Ledger retention 15 days

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_test.go`

- [ ] **Step 1: Write the failing test** (add to `dispatch_test.go`):

```go
// The weekly usage view reads the previous weekly window, up to 14 days back.
func TestRecordRuns_TenDayOldRun_Retained(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	now := time.Now().UTC()
	path := dispatchLedgerPath()
	if err := usage.WriteLedger(path, usage.Ledger{Runs: []usage.Run{
		{At: now.AddDate(0, 0, -10), Repo: "kept", Issue: 1, EstUSD: 2},
		{At: now.AddDate(0, 0, -16), Repo: "dropped", Issue: 2, EstUSD: 2},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := recordRuns(path, []usage.Run{{At: now, Repo: "bridge", Issue: 3, EstUSD: 2}}, now); err != nil {
		t.Fatal(err)
	}
	got, _ := usage.LoadLedger(path)
	if len(got.Runs) != 2 {
		t.Fatalf("want 10-day run kept and 16-day dropped, got %+v", got.Runs)
	}
}
```

- [ ] **Step 2:** Run `go test ./cmd/bridge -run RecordRuns`. Expected: FAIL (10-day run pruned).
- [ ] **Step 3:** In `recordRuns`, add `const ledgerRetentionDays = 15` and call `ledger.Prune(now.AddDate(0, 0, -ledgerRetentionDays))`. Update the comment: the budget rung sums 5 h, and the weekly usage view needs the previous window.
- [ ] **Step 4:** Run `go test -race ./cmd/bridge`. Expected: PASS, including the existing `TestRecordRunsBooksEveryRunAndPrunesOldHistory`.
- [ ] **Step 5:** Commit `feat(dispatch): keep 15 days of usage ledger for the weekly view (#452)`.

### Task 7: `GET /api/usage/weekly`

**Files:** `internal/api/usage.go`, `internal/api/usage_test.go`, `cmd/bridge/serve.go`

**Interfaces:**

```go
type UsageSources struct {
    Entries func(ctx context.Context, since time.Time) ([]usage.Entry, error) // Scanner.Scan
    Runs    func() ([]usage.Run, error)                                       // LoadLedger(...).Runs
    Config  func() (dispatch.Config, error)                                   // loadDispatchConfig
}
type UsageHandler struct {
    Sources UsageSources
    Host string; Home string
    Now func() time.Time  // nil → time.Now
    TTL time.Duration      // 0 → 60s
    mu sync.Mutex; cached []byte; cachedAt time.Time
}
func (h *UsageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request)
```

Response shape:

```go
type weeklyUsageResponse struct {
    Host string `json:"host"`; ThisHostOnly bool `json:"thisHostOnly"`; Basis string `json:"basis"`
    ResetConfigured bool `json:"resetConfigured"`; Warnings []string `json:"warnings"`
    GeneratedAt time.Time `json:"generatedAt"`; Current usage.Report `json:"current"`; Previous usage.Report `json:"previous"`
}
```

- [ ] **Step 1: Write the failing test**

```go
func usageHandler(t *testing.T, cfg dispatch.Config, entries []usage.Entry, scans *int) *UsageHandler {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	return &UsageHandler{
		Host: "h", Home: "/h", Now: func() time.Time { return now },
		Sources: UsageSources{
			Entries: func(ctx context.Context, since time.Time) ([]usage.Entry, error) { *scans++; return entries, nil },
			Runs:    func() ([]usage.Run, error) { return nil, nil },
			Config:  func() (dispatch.Config, error) { return cfg, nil },
		},
	}
}

func TestUsageHandler_FreshInstall_ZeroTotalsEmptyArrays(t *testing.T) {
	scans := 0
	h := usageHandler(t, dispatch.DefaultConfig(), nil, &scans)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage/weekly", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{`"thisHostOnly":true`, `"basis":"api-equivalent"`, `"resetConfigured":false`, `"warnings":[]`, `"bySource":[]`, `"totalUsd":0`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}

func TestUsageHandler_ConfiguredReset_WindowsAndProjection(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	cfg.Usage.WeeklyReset = "Sun 18:00 UTC"
	scans := 0
	h := usageHandler(t, cfg, nil, &scans)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage/weekly", nil))
	var got struct {
		ResetConfigured bool
		Current         struct{ From, To time.Time; Projection *usage.Projection }
		Previous        struct{ From time.Time; Projection *usage.Projection }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.ResetConfigured || !got.Current.From.Equal(time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)) ||
		!got.Previous.From.Equal(time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("windows %+v", got)
	}
	if got.Current.Projection == nil || got.Previous.Projection != nil {
		t.Fatalf("projection current=%v previous=%v", got.Current.Projection, got.Previous.Projection)
	}
}

func TestUsageHandler_InvalidReset_RollingWithWarning(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	cfg.Usage.WeeklyReset = "Someday"
	scans := 0
	rec := httptest.NewRecorder()
	usageHandler(t, cfg, nil, &scans).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage/weekly", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"resetConfigured":false`) || !strings.Contains(rec.Body.String(), "weekly_reset") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestUsageHandler_SecondCallWithinTTL_NoRescan(t *testing.T) {
	scans := 0
	h := usageHandler(t, dispatch.DefaultConfig(), nil, &scans)
	for i := 0; i < 2; i++ {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/usage/weekly", nil))
	}
	if scans != 1 {
		t.Fatalf("scans = %d, want 1", scans)
	}
}

func TestUsageHandler_Post_405(t *testing.T) {
	scans := 0
	rec := httptest.NewRecorder()
	usageHandler(t, dispatch.DefaultConfig(), nil, &scans).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/usage/weekly", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestUsageHandler_ScanError_502(t *testing.T) {
	scans := 0
	h := usageHandler(t, dispatch.DefaultConfig(), nil, &scans)
	h.Sources.Entries = func(context.Context, time.Time) ([]usage.Entry, error) { return nil, errors.New("boom") }
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage/weekly", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/api -run UsageHandler`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - `allowGet`, then return the cached bytes if younger than the TTL.
  - Otherwise `build(ctx)`:
    - Load the config (error → 502). Parse `Usage.WeeklyReset`. On error, append `err.Error()` to warnings and use `RollingWindow`. An empty value uses rolling with no warning.
    - Compute current and previous windows.
    - Scan entries since `previous.From` and load runs (errors → 502 via `writeError`).
    - `pricing := usage.DefaultPricing().Merge(cfg.Budget.Pricing)`.
    - Build both reports with `Classifier{Home: h.Home, AutopilotRoot: filepath.Join(h.Home, ".cache", "agent-workflow", "autopilot")}`, `TopSessions` 10, `TopProjects` 10, `Loc` (the reset's location, or `time.Local`) and `ContextThreshold`.
    - When the reset is configured: `current.Projection = usage.Project(current, previous.TotalUSD, cfg.Usage.WeeklyBudgetUSD, now)`.
  - Marshal, cache and write with `Content-Type: application/json`.
  - `Warnings` is initialized to `[]string{}`.
  - Wire in `serve.go`, next to `/api/dispatch/`:

```go
usageScanner := &usage.Scanner{Root: transcriptRoot()}
host, _ := os.Hostname()
home, _ := os.UserHomeDir()
apiMux.Handle("/api/usage/weekly", &api.UsageHandler{
	Host: host, Home: home,
	Sources: api.UsageSources{
		Entries: usageScanner.Scan,
		Runs: func() ([]usage.Run, error) {
			l, err := usage.LoadLedger(dispatchLedgerPath())
			return l.Runs, err
		},
		Config: loadDispatchConfig,
	},
})
```

- [ ] **Step 4:** Run `go test -race ./internal/api ./cmd/bridge`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(api): GET /api/usage/weekly (#452)`.

### Task 8: Stats area in the cockpit

**Files:** `web/src/lib/route.js`, `web/src/lib/route.test.js`, `web/src/lib/stores/usage.js`, `web/src/routes/Stats.svelte`, `web/src/routes/Stats.test.js`, `web/src/lib/components/Header.svelte`, `web/src/App.svelte`

- [ ] **Step 1: Write the failing tests**

`route.test.js`: add `['#stats', 'stats']` to the `it.each` table.

`web/src/routes/Stats.test.js`:

```js
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/svelte'
import Stats from './Stats.svelte'
vi.mock('../lib/stores/usage.js', () => ({ loadUsage: vi.fn() }))
import { loadUsage } from '../lib/stores/usage.js'

const report = (total, extra = {}) => ({
  from: '2026-12-13T18:00:00Z', to: '2026-12-20T18:00:00Z', totalUsd: total,
  bySource: [{ key: 'interactive', usd: total, share: 1 }], byProject: [], byModel: [],
  byAgent: [], byTokenClass: [], context: { threshold: 200000, turns: 0, heavyTurns: 0, heavyUsd: 0 },
  days: [], topSessions: [], projection: null, ...extra,
})

describe('Stats', () => {
  beforeEach(() => loadUsage.mockReset())

  it('labels figures as this host only and API-equivalent', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(612), previous: report(1050) })
    render(Stats)
    expect(await screen.findByText(/this host only/i)).toBeTruthy()
    expect(screen.getByText(/API-equivalent/i)).toBeTruthy()
  })

  it('shows the reset banner when no reset is configured', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: false, warnings: [], current: report(1), previous: report(2) })
    render(Stats)
    expect(await screen.findByText(/usage\.weekly_reset/)).toBeTruthy()
  })

  it('shows the warning when the projection reaches the budget before reset', async () => {
    const projection = { elapsedHours: 60, remainingHours: 108, paceUsdPerDay: 160, projectedUsd: 1120, previousUsd: 1050, budgetUsd: 900, reachesBudgetAt: '2026-12-19T13:00:00Z', warning: true }
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(612, { projection }), previous: report(1050) })
    render(Stats)
    expect(await screen.findByRole('alert')).toBeTruthy()
  })

  it('switches to the previous window', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(612), previous: report(1050) })
    render(Stats)
    await fireEvent.click(await screen.findByRole('button', { name: /previous window/i }))
    expect(screen.getByText(/1,?050/)).toBeTruthy()
  })

  it('shows an error with a retry button', async () => {
    loadUsage.mockRejectedValue(new Error('/api/usage/weekly: 502'))
    render(Stats)
    expect(await screen.findByRole('button', { name: /retry/i })).toBeTruthy()
  })
})
```

(Same `vi.mock` + `@testing-library/svelte` pattern as `web/src/routes/Dispatcher.test.js`.)

- [ ] **Step 2:** Run `cd web && npm test`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - `route.js`: add `'stats'` to `views` and to the header comment.
  - `stores/usage.js`: `export async function loadUsage() { return apiGet('/api/usage/weekly') }`.
  - `Header.svelte`: a `<a class="nav" href="#stats" …>Stats</a>` before `Arch`, in the same pattern as the other links.
  - `App.svelte`: import `Stats`, add an `{:else if area === 'stats'}` branch, and extend the filter-bar exclusion to `area !== 'stats'`.
  - `Stats.svelte`, laid out per the spec wireframe:
    - subtitle "Subscription usage · this host only · API-equivalent cost, not your quota"
    - two toggle buttons "Current window" / "Previous window" and the window range
    - a reset-not-configured banner with the `usage.weekly_reset` hint
    - `warnings` listed
    - a projection card (`role="alert"` when `projection.warning`), with text "At this pace you reach $X on <day> (before reset)" and "Previous window $Y"
    - per-day rows with CSS-width stacked bars per source
    - share tables for source, model, main/subagent and token class
    - a context line: `heavyTurns/turns` over `threshold` → `heavyUsd` share of transcript cost
    - top projects and top sessions tables (session id shortened to 8 chars, with the full id in `title`)
    - money via `Intl.NumberFormat(undefined, { style: 'currency', currency: 'USD', maximumFractionDigits: 0 })`, dates via `toLocaleString`
    - loading text "Scanning transcripts…"; on error the message plus a Retry button
    - existing CSS variables from `app.css` only
- [ ] **Step 4:** Run `cd web && npm test && npm run build`. Expected: PASS. Then `go test ./internal/web`.
- [ ] **Step 5:** Commit `feat(cockpit): Stats area with weekly subscription usage (#452)`.

### Task 9: Docs and changelog

**Files:** `docs/cockpit.md`, `docs/dispatch.md`, `CHANGELOG.md`

- [ ] **Step 1: `docs/cockpit.md`.**
  - Add `#stats` to the URLs section.
  - Add a `## Stats area` section covering:
    - sources
    - this-host-only
    - API-equivalent, not quota
    - deduplication
    - autopilot classification by cwd
    - pipeline = ledger estimate
    - Enrich-button sessions counted as interactive
  - Add a `### GET /api/usage/weekly` section with the response shape from the spec.
- [ ] **Step 2: `docs/dispatch.md`.** In the config table, add rows for `usage.weekly_reset`, `usage.weekly_budget_usd` and `usage.context_threshold_tokens`, with a note that they only affect the cockpit view. Note the ledger's 15-day retention where the ledger is described.
- [ ] **Step 3: `CHANGELOG.md`.** Under `[Unreleased]` → `Added`: the cockpit Stats area with weekly subscription usage (#452). Under `Changed`: usage ledger retention 7 → 15 days.
- [ ] **Step 4:** Commit `docs(cockpit): document the Stats area and usage settings (#452)`.

### Task 10: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** Run `gofmt -l .` (expect empty), then `go vet ./...`, `golangci-lint run`, and `go test -race ./...`. All must be green.
- [ ] **Step 2:** Run `cd web && npm test && npm run build`. Both must be green.
- [ ] **Step 3:** Run `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/bridge`. It must compile.
- [ ] **Step 4:** Run `git diff origin/main -- internal/usage/transcript.go internal/dispatchrun/budget.go`. It must be empty (budget rung untouched).
