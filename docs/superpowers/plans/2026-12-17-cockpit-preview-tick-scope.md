# Cockpit preview tick scope (#402) Implementation Plan

> **For agentic workers:** implement task-by-task, TDD. Steps use checkbox (`- [ ]`) syntax.

**Goal:** The cockpit's live dispatch preview evaluates only the repos the latest fetching dispatch tick decided on, and the `age` ranking rung shows a time when both dates are equal.

**Architecture:** `previewTick` (`cmd/bridge/pipeline.go`) reads the dispatch journal, takes the `repos` list of the newest record that has one, and filters its `[]dispatch.RepoInput` to that set before `dispatch.Evaluate`. Two pure helpers in a new `cmd/bridge/dispatch_scope.go` do the work. Out-of-scope repos then produce no decision and no gate counts; the board already renders such Ready cards without a verdict. Separately, `decidingRung` in `internal/dispatch/rank.go` uses a UTC timestamp when both creation dates format the same.

**Tech Stack:** Go, stdlib `testing` (table-driven, no testify).

**Spec:** `docs/superpowers/specs/2026-12-17-cockpit-preview-tick-scope-design.md`

## Global Constraints

- Do not change `internal/dispatch/evaluate.go`, `internal/cockpit/*`, the board JSON, or `web/` — not needed (see spec).
- Do not change the tick's client resolution (`clientFor`, `fetchRepoInputs`).
- Do not change the journal record shape.
- After every task: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` green.

---

### Task 1: Same-day `age` rung shows a time

**Files:** `internal/dispatch/rank.go`, `internal/dispatch/rank_test.go`

- [ ] **Step 1: Write the failing test**

Add a case to the `tests` table in `TestExplain_AdjacentCandidates_NamesFirstDifferingRung` (`internal/dispatch/rank_test.go`), after the existing `"age"` case (leave that case unchanged):

```go
		{
			name: "age on the same day shows time",
			a: Candidate{Repo: "bridge", Issue: forge.Issue{Number: 1,
				Created: time.Date(2026, 10, 9, 8, 15, 3, 0, time.UTC)}},
			b: Candidate{Repo: "bridge", Issue: forge.Issue{Number: 2,
				Created: time.Date(2026, 10, 9, 14, 2, 59, 0, time.UTC)}},
			want: "age: 2026-10-09T08:15:03Z vs 2026-10-09T14:02:59Z",
		},
```

Add `"time"` to the test file's imports if missing.

- [ ] **Step 2: Run it, expect FAIL**

Run: `go test ./internal/dispatch -run TestExplain_AdjacentCandidates_NamesFirstDifferingRung`
Expected: FAIL, got `age: 2026-10-09 vs 2026-10-09`.

- [ ] **Step 3: Implement**

In `internal/dispatch/rank.go` add next to `dueLayout`:

```go
// sameDayLayout breaks a tie that dueLayout would hide: two issues created on
// the same day are ordered by timestamp, so the label must show it.
const sameDayLayout = "2006-01-02T15:04:05Z"
```

Replace the age branch of `decidingRung` with a call to a helper:

```go
	if a.Issue.Created.Compare(b.Issue.Created) != 0 {
		return ageReason(a.Issue.Created, b.Issue.Created)
	}
```

```go
// ageReason labels the age rung, with a UTC time when both dates are equal.
func ageReason(a, b time.Time) string {
	if a.Format(dueLayout) != b.Format(dueLayout) {
		return fmt.Sprintf("age: %s vs %s", a.Format(dueLayout), b.Format(dueLayout))
	}
	return fmt.Sprintf("age: %s vs %s", a.UTC().Format(sameDayLayout), b.UTC().Format(sameDayLayout))
}
```

- [ ] **Step 4: Run the package, expect PASS**

Run: `go test -race ./internal/dispatch`

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/rank.go internal/dispatch/rank_test.go
git commit -m "fix(dispatch): show time in the age rung when dates are equal"
```

---

### Task 2: Scope helpers

**Files:** `cmd/bridge/dispatch_scope.go`, `cmd/bridge/dispatch_scope_test.go`

**Interfaces:**

```go
func lastTickRepos(records []dispatch.JournalRecord) ([]string, bool)
func scopeToTick(inputs []dispatch.RepoInput, scope []string) []dispatch.RepoInput
```

- [ ] **Step 1: Write the failing tests**

Create `cmd/bridge/dispatch_scope_test.go`:

```go
package main

import (
	"slices"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

func TestLastTickRepos_Records_NewestWithReposWins(t *testing.T) {
	t0 := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		records []dispatch.JournalRecord
		want    []string
		wantOK  bool
	}{
		{name: "no records", records: nil, want: nil, wantOK: false},
		{
			name: "no record has repos",
			records: []dispatch.JournalRecord{
				{At: t0, Outcome: dispatch.OutcomeOutsideWindow},
			},
			want: nil, wantOK: false,
		},
		{
			name: "newest with repos wins, later record without repos skipped",
			records: []dispatch.JournalRecord{
				{At: t0, Repos: []string{"freaxnx01/old"}},
				{At: t0.Add(30 * time.Minute), Repos: []string{"freaxnx01/agent-workflow", "freaxnx01/bridge"}},
				{At: t0.Add(60 * time.Minute), Outcome: dispatch.OutcomeOutsideWindow},
			},
			want: []string{"freaxnx01/agent-workflow", "freaxnx01/bridge"}, wantOK: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := lastTickRepos(tc.records)
			if ok != tc.wantOK || !slices.Equal(got, tc.want) {
				t.Errorf("lastTickRepos = %v, %v; want %v, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestScopeToTick_Inputs_KeepsOnlyInScopeInOrder(t *testing.T) {
	inputs := []dispatch.RepoInput{
		{Owner: "anim-bossinfo-ch", Name: "ArchiveRestApiNextGen"},
		{Owner: "freaxnx01", Name: "agent-workflow"},
		{Owner: "anim-bossinfo-ch", Name: "BI-ArchiveUploader"},
		{Owner: "freaxnx01", Name: "ai-instructions"},
	}
	tests := []struct {
		name  string
		scope []string
		want  []string
	}{
		{
			name:  "drops repos the tick never saw",
			scope: []string{"freaxnx01/ai-instructions", "freaxnx01/agent-workflow"},
			want:  []string{"freaxnx01/agent-workflow", "freaxnx01/ai-instructions"},
		},
		{name: "empty scope keeps nothing", scope: []string{}, want: []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := repoNames(scopeToTick(inputs, tc.scope))
			if !slices.Equal(got, tc.want) {
				t.Errorf("scopeToTick = %v, want %v", got, tc.want)
			}
		})
	}
}
```

(`repoNames` already exists in `cmd/bridge/dispatch_journal.go:66` and returns `"owner/name"`.)

- [ ] **Step 2: Run, expect FAIL (undefined: lastTickRepos, scopeToTick)**

Run: `go test ./cmd/bridge -run 'TestLastTickRepos|TestScopeToTick'`

- [ ] **Step 3: Implement**

Create `cmd/bridge/dispatch_scope.go`:

```go
package main

import "github.com/freaxnx01/bridge/internal/dispatch"

// lastTickRepos returns the repo set the newest fetching tick decided on: the
// repos list of the newest record that has one. A tick outside every window,
// or paused, returns before fetching and journals no list, so those records
// are skipped. ok is false when no record carries a list.
func lastTickRepos(records []dispatch.JournalRecord) ([]string, bool) {
	for i := len(records) - 1; i >= 0; i-- {
		if len(records[i].Repos) > 0 {
			return records[i].Repos, true
		}
	}
	return nil, false
}

// scopeToTick keeps the inputs whose "owner/name" is in scope, in input order.
// The preview runs on serve's per-owner clients, which reach repos the timer's
// single token cannot; filtering to the tick's set keeps their PRs out of the
// gates and their issues out of the verdicts.
func scopeToTick(inputs []dispatch.RepoInput, scope []string) []dispatch.RepoInput {
	in := make(map[string]bool, len(scope))
	for _, r := range scope {
		in[r] = true
	}
	out := make([]dispatch.RepoInput, 0, len(inputs))
	for _, r := range inputs {
		if in[r.Owner+"/"+r.Name] {
			out = append(out, r)
		}
	}
	return out
}
```

`lastTickRepos` relies on `dispatch.ReadJournal` returning records oldest first (`internal/dispatch/journal.go:191`).

- [ ] **Step 4: Run, expect PASS**

Run: `go test -race ./cmd/bridge -run 'TestLastTickRepos|TestScopeToTick'`

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/dispatch_scope.go cmd/bridge/dispatch_scope_test.go
git commit -m "feat(cockpit): add helpers to scope the preview to the last tick's repos"
```

---

### Task 3: Wire the scope into `previewTick`

**Files:** `cmd/bridge/dispatch_scope.go`, `cmd/bridge/pipeline.go`

- [ ] **Step 1: Add the journal-reading wrapper**

Append to `cmd/bridge/dispatch_scope.go` (add imports `fmt`, `time`):

```go
// tickScopeLookback bounds how far back the preview looks for a fetching tick.
// Past it the timer is not running, and there is no tick to agree with.
const tickScopeLookback = 7 * 24 * time.Hour

// previewScope narrows the preview's inputs to the newest fetching tick's
// repos. With no such tick in the lookback the inputs are returned unscoped.
func previewScope(repos []dispatch.RepoInput, journalDir string, now time.Time) ([]dispatch.RepoInput, error) {
	records, err := dispatch.ReadJournal(journalDir, now.Add(-tickScopeLookback))
	if err != nil {
		return nil, fmt.Errorf("dispatch journal: %w", err)
	}
	scope, ok := lastTickRepos(records)
	if !ok {
		return repos, nil
	}
	return scopeToTick(repos, scope), nil
}
```

- [ ] **Step 2: Add a test for the wrapper** (in `cmd/bridge/dispatch_scope_test.go`; uses `t.TempDir()` and `dispatch.AppendJournal`; `"time"` is already imported)

```go
func TestPreviewScope_Journal_ScopesOrPassesThrough(t *testing.T) {
	now := time.Date(2026, 11, 17, 13, 14, 0, 0, time.UTC)
	inputs := []dispatch.RepoInput{
		{Owner: "anim-bossinfo-ch", Name: "ArchiveRestApiNextGen"},
		{Owner: "freaxnx01", Name: "agent-workflow"},
	}

	t.Run("no journal passes through", func(t *testing.T) {
		got, err := previewScope(inputs, t.TempDir(), now)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(repoNames(got), repoNames(inputs)) {
			t.Errorf("got %v, want all inputs", repoNames(got))
		}
	})

	t.Run("journaled tick scopes", func(t *testing.T) {
		dir := t.TempDir()
		rec := dispatch.JournalRecord{At: now.Add(-14 * time.Minute), Outcome: dispatch.OutcomeDecided,
			Repos: []string{"freaxnx01/agent-workflow"}}
		if err := dispatch.AppendJournal(dir, rec); err != nil {
			t.Fatal(err)
		}
		got, err := previewScope(inputs, dir, now)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"freaxnx01/agent-workflow"}; !slices.Equal(repoNames(got), want) {
			t.Errorf("got %v, want %v", repoNames(got), want)
		}
	})
}
```

`pruneJournal` (`internal/dispatch/journal.go:157`) prunes relative to the record's `At`, so the fixed `now` is safe.

- [ ] **Step 3: Run, expect PASS**

Run: `go test -race ./cmd/bridge -run TestPreviewScope`

- [ ] **Step 4: Call it from `previewTick`**

In `cmd/bridge/pipeline.go` `previewTick`, after `now := time.Now()` and before `resolveGate`:

```go
	repos, err = previewScope(repos, dispatchJournalDir(), now)
	if err != nil {
		return dispatch.Tick{}, err
	}
```

Extend `previewTick`'s doc comment with one sentence: "It evaluates only the repos the newest fetching tick decided on (from the journal), because serve's per-owner clients reach repos the timer's token cannot."

- [ ] **Step 5: Full checks**

Run: `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`, `go test -race ./...`

- [ ] **Step 6: Commit**

```bash
git add cmd/bridge/dispatch_scope.go cmd/bridge/dispatch_scope_test.go cmd/bridge/pipeline.go
git commit -m "fix(cockpit): scope the dispatch preview to the repos the tick sees

Closes #402"
```

---

### Task 4: Docs and changelog

**Files:** `docs/cockpit.md`, `CHANGELOG.md`

- [ ] **Step 1:** In `docs/cockpit.md`, in the live-preview paragraph (around line 160), add: "The preview evaluates only the repos the newest fetching dispatch tick decided on (its journaled `repos`), so repos `serve` can read but the timer's token cannot get no verdict and do not count toward the gates. Before the first fetching tick (or after 7 days without one) the preview is unscoped."
- [ ] **Step 2:** In `CHANGELOG.md` under `[Unreleased]` → `### Fixed` (create the subsection if missing): "Cockpit dispatch preview evaluates only the repos the real dispatch tick sees, so its gates and verdicts match the timer (#402). The `age` ranking reason shows the time when both issues were created on the same day."
- [ ] **Step 3: Commit**

```bash
git add docs/cockpit.md CHANGELOG.md
git commit -m "docs(cockpit): document the preview's tick scope"
```

---

### Task 5: Verification

**Files:** none (verification only)

- [ ] `gofmt -l .` empty; `go vet ./...`; `golangci-lint run`; `go test -race ./...` all green.
- [ ] Every acceptance criterion in the issue body is covered by a test or a doc line above.
