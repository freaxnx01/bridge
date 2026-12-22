# Milestone Lifecycle Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Derive a milestone's lifecycle (active, awaiting manual test, verified) from forge signals alone, the same for GitHub and Forgejo.

**Architecture:** One pure method on the existing cross-forge row `forge.Milestone`. No new package, no stored field, no consumer wiring.

**Tech Stack:** Go standard library only.

**Spec:** `docs/specs/2026-12-22-milestone-lifecycle-design.md`

## Global Constraints

- No new Go module; no change to the `go` line in `go.mod`.
- No I/O, clock or stored flag in the derivation.
- Do not add a field to `forge.Milestone` and do not change any MCP tool, the cockpit or the dispatcher.
- Values: `active`, `awaiting_manual_test`, `verified`.
- Tests use stdlib `testing` only.

## Review Focus

- Milestone closed while issues are still open: verified, not active.
- Open milestone without any issue: active, not awaiting.
- Fix issue added after completion: active again without any reset.
- Forgejo and GitHub reporting the same counts: same lifecycle.

All four are covered by the tests in Task 1.

### Task 1: Derive the milestone lifecycle

**Files:** `internal/forge/milestone_lifecycle.go`, `internal/forge/milestone_lifecycle_test.go`, `docs/glossary.md`, `CHANGELOG.md`

- Create: `internal/forge/milestone_lifecycle.go`
- Test: `internal/forge/milestone_lifecycle_test.go`
- Modify: `docs/glossary.md`
- Modify: `CHANGELOG.md`

**Interfaces:**

- Consumes: `forge.Milestone{State, OpenIssues, ClosedIssues}`; `NewGithubClient(token, baseURL)` and `NewForgejoClient(token, baseURL)`, both with `ListMilestones(ctx, owner, repo, state string) ([]Milestone, error)`.
- Produces: `type MilestoneLifecycle string`; constants `MilestoneActive`, `MilestoneAwaitingManualTest`, `MilestoneVerified`; `func (m Milestone) Lifecycle() MilestoneLifecycle`.

- [ ] **Step 1: Write the failing tests** in `internal/forge/milestone_lifecycle_test.go`

```go
package forge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestMilestoneLifecycle_ForgeSignals_ReturnsState(t *testing.T) {
	tests := []struct {
		name string
		m    Milestone
		want MilestoneLifecycle
	}{
		{"open issues remain", Milestone{State: "open", OpenIssues: 1, ClosedIssues: 4}, "active"},
		{"nothing closed yet", Milestone{State: "open", OpenIssues: 3}, "active"},
		{"all issues closed", Milestone{State: "open", ClosedIssues: 5}, "awaiting_manual_test"},
		{"no issues at all", Milestone{State: "open"}, "active"},
		{"closed milestone", Milestone{State: "closed", ClosedIssues: 5}, "verified"},
		{"closed with open issues left", Milestone{State: "closed", OpenIssues: 2, ClosedIssues: 5}, "verified"},
		{"closed without issues", Milestone{State: "closed"}, "verified"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.m.Lifecycle(); got != tc.want {
				t.Errorf("Lifecycle() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMilestoneLifecycle_FixIssueAddedAfterCompletion_ReturnsToActive(t *testing.T) {
	m := Milestone{State: "open", ClosedIssues: 5}
	if got := m.Lifecycle(); got != MilestoneAwaitingManualTest {
		t.Fatalf("complete milestone = %q, want %q", got, MilestoneAwaitingManualTest)
	}
	m.OpenIssues = 1
	if got := m.Lifecycle(); got != MilestoneActive {
		t.Fatalf("after adding a fix issue = %q, want %q", got, MilestoneActive)
	}
	m.OpenIssues, m.ClosedIssues = 0, 6
	if got := m.Lifecycle(); got != MilestoneAwaitingManualTest {
		t.Fatalf("after closing the fix issue = %q, want %q", got, MilestoneAwaitingManualTest)
	}
}

func TestMilestoneLifecycle_SamePayloadFromBothForges_SameStates(t *testing.T) {
	const payload = `[
		{"id":1,"number":1,"title":"a","state":"open","open_issues":2,"closed_issues":3},
		{"id":2,"number":2,"title":"b","state":"open","open_issues":0,"closed_issues":5},
		{"id":3,"number":3,"title":"c","state":"closed","open_issues":0,"closed_issues":5}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	want := []MilestoneLifecycle{MilestoneActive, MilestoneAwaitingManualTest, MilestoneVerified}
	clients := map[string]interface {
		ListMilestones(ctx context.Context, owner, repo, state string) ([]Milestone, error)
	}{
		"github":  NewGithubClient("T", srv.URL),
		"forgejo": NewForgejoClient("T", srv.URL),
	}
	for name, c := range clients {
		t.Run(name, func(t *testing.T) {
			ms, err := c.ListMilestones(context.Background(), "o", "r", "all")
			if err != nil {
				t.Fatal(err)
			}
			if len(ms) != len(want) {
				t.Fatalf("len = %d, want %d", len(ms), len(want))
			}
			for i, m := range ms {
				if got := m.Lifecycle(); got != want[i] {
					t.Errorf("milestone %q = %q, want %q", m.Title, got, want[i])
				}
			}
		})
	}
}

// Every bridge state path hangs off one of these variables, so an empty
// directory afterwards means the derivation persisted nothing.
func TestMilestoneLifecycle_AllStates_PersistsNothing(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "BRIDGE_CACHE"} {
		t.Setenv(key, dir)
	}
	states := map[MilestoneLifecycle]Milestone{
		MilestoneActive:             {State: "open", OpenIssues: 1},
		MilestoneAwaitingManualTest: {State: "open", ClosedIssues: 1},
		MilestoneVerified:           {State: "closed", ClosedIssues: 1},
	}
	for want, m := range states {
		if got := m.Lifecycle(); got != want {
			t.Errorf("Lifecycle() = %q, want %q", got, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("deriving the lifecycle wrote %v", entries)
	}
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/forge -run TestMilestoneLifecycle`
Expected: build failure, `undefined: MilestoneLifecycle`

- [ ] **Step 3: Implement** in `internal/forge/milestone_lifecycle.go`

Declare the type, the three constants with the values from Global Constraints, and `func (m Milestone) Lifecycle() MilestoneLifecycle`. First matching rule wins:

1. `State == "closed"`: `MilestoneVerified`, whatever the counts.
2. `OpenIssues > 0`: `MilestoneActive`.
3. `ClosedIssues > 0`: `MilestoneAwaitingManualTest`.
4. Otherwise (no issues at all): `MilestoneActive`.

Give every exported identifier a doc comment. The method's comment says that closing the milestone is the operator's sign-off, and that an empty milestone has nothing to test.

- [ ] **Step 4: Run them and see them pass**

Run: `go test -race ./internal/forge -run TestMilestoneLifecycle`
Expected: `ok`

- [ ] **Step 5: Document the term.** Append to `docs/glossary.md`:

```markdown
## Milestone lifecycle

What bridge reads out of a milestone's state and issue counts, on GitHub and
Forgejo alike (`forge.Milestone.Lifecycle`). Derived on every read, never stored.

- **Active** (`active`): open, with open issues left, or without any issue yet.
- **Awaiting manual test** (`awaiting_manual_test`): open, and every issue in it
  is closed. The operator's turn. Adding a fix issue makes it active again.
- **Verified** (`verified`): closed. Closing the milestone in the forge is the
  operator's sign-off; bridge never does it.
```

Add to `CHANGELOG.md`, as the first entry under `[Unreleased]` / `### Added`:

```markdown
- `forge.Milestone.Lifecycle()` derives a milestone's state from forge signals
  alone, the same for GitHub and Forgejo: `active`, `awaiting_manual_test` (open,
  every issue closed) or `verified` (closed). Not shown anywhere yet; the WebUI
  rendering is #242. (#180)
```

- [ ] **Step 6: Run the full gates**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./... && go run golang.org/x/vuln/cmd/govulncheck@latest ./...`
Expected: no `gofmt` output, every command exits 0

- [ ] **Step 7: Commit**

```bash
git add internal/forge/milestone_lifecycle.go internal/forge/milestone_lifecycle_test.go docs/glossary.md CHANGELOG.md
git commit -m "feat(forge): derive the milestone lifecycle from forge signals"
```
