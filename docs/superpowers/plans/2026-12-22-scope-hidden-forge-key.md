# Scope Hidden-Set Forge Key Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Hiding `github:o/foo` no longer drops the sessions of an in-scope `o/foo` on another forge from the cockpit board.

**Architecture:** `sessionCards` builds a set of hidden repos and drops sessions that resolve into it. The set's key gains the forge, on the build side and on the lookup side. `repoForCWD` already returns both parts.

**Tech Stack:** Go, stdlib `testing`.

**Spec:** `docs/superpowers/specs/2026-12-22-scope-hidden-forge-key-design.md`

## Global Constraints

- Key format is `forge + ":" + owner/name`, the shape `Scope.Allows` matches against.
- Do not change `repoName`, `repoKey`, `cardKey` or the signature of `repoForCWD`: `repoName` feeds the board's JSON `repo` field.
- Do not touch `internal/cockpit/collector.go`.
- No new dependencies; no change to `go.mod`.

## Review Focus

- Session in a hidden repo's worktree: still dropped. Pinned by the existing `TestBuildBoard_SessionInHiddenRepo_Dropped`.
- Session outside every repo: still shown, unattributed. Pinned by session `c` in the same test.
- Shown clone nested under a hidden one: keeps its sessions. Pinned by the existing `TestBuildBoard_SessionInShownRepoNestedUnderHidden_Kept`.

---

### Task 1: Key the hidden set by forge

**Files:** `internal/cockpit/board.go`, `internal/cockpit/board_test.go`, `CHANGELOG.md`

- Modify: `internal/cockpit/board.go` (`sessionCards`, line 330)
- Modify: `CHANGELOG.md`
- Test: `internal/cockpit/board_test.go`

**Interfaces:**
- Consumes: `repoName(rd RepoData) string`, `repoForCWD(repos []RepoData, cwd string) (repo, forgeName string)` (existing, unchanged)
- Produces: nothing new for other code

- [ ] **Step 1: Write the failing test**

Append to `internal/cockpit/board_test.go`:

```go
// A hidden repo's namesake on another forge is a different repo: hiding
// github:o/foo must not take the sessions of the shown ado:o/foo with it.
func TestBuildBoard_SessionInShownNamesakeOnOtherForge_Kept(t *testing.T) {
	in := Input{
		Repos:  []RepoData{{Forge: "ado", Owner: "o", Name: "foo", Path: "/r/ado/foo"}},
		Hidden: []RepoData{{Forge: "github", Owner: "o", Name: "foo", Path: "/r/github/foo"}},
		Sessions: []agentview.Session{
			{SessionID: "shown", CWD: "/r/ado/foo"},
			{SessionID: "hidden", CWD: "/r/github/foo"},
		},
	}

	running := BuildBoard(in).Running

	if len(running) != 1 || running[0].SessionID != "shown" {
		t.Fatalf("running = %+v, want only session \"shown\"", running)
	}
	if running[0].Forge != "ado" || running[0].Repo != "o/foo" {
		t.Errorf("card = %s:%s, want ado:o/foo", running[0].Forge, running[0].Repo)
	}
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./internal/cockpit -run TestBuildBoard_SessionInShownNamesakeOnOtherForge_Kept -v`
Expected: FAIL with `running = [], want only session "shown"`

- [ ] **Step 3: Add the forge to the key in `sessionCards`**

Fill the set with `hidden[rd.Forge+":"+repoName(rd)] = true` and test it with `if hidden[forgeName+":"+repo]`. Extend the function's comment with one sentence: the key carries the forge because the same `owner/name` can exist on two forges.

- [ ] **Step 4: Run the package tests**

Run: `go test -race ./internal/cockpit`
Expected: PASS, with the two existing hidden-repo tests unmodified

- [ ] **Step 5: Add the changelog entry**

Under `## [Unreleased]` → `### Fixed` in `CHANGELOG.md`, as the first entry:

```markdown
- Cockpit: hiding a repo by scope **no longer drops the sessions of a same-named
  repo on another forge**. The board matched hidden repos by `owner/name` alone,
  so hiding `github:o/foo` also removed the sessions of an in-scope `ado:o/foo`.
  (#530)
```

- [ ] **Step 6: Run the full checks**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, everything else clean and passing

- [ ] **Step 7: Commit**

```bash
git add internal/cockpit/board.go internal/cockpit/board_test.go CHANGELOG.md
git commit -m "fix(cockpit): key the scope's hidden set by forge" -m "Closes #530"
```
