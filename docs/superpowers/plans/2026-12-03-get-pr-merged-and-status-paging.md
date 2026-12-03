# get_pr merged:false and status paging (#334) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `get_pr` always emits `merged`; `ListCommitStatuses` fetches up to 100 contexts.

**Architecture:** Two independent one-line production changes, each driven by a failing test.

**Tech Stack:** Go, stdlib `testing`, `httptest`.

**Spec:** `docs/superpowers/specs/2026-12-03-get-pr-merged-and-status-paging-design.md`

## Global Constraints

- TDD: failing test first, watch it fail, then implement.
- No dispatch, cockpit or Forgejo changes.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green.

## Review Focus

- `merged` key present with value `false` in the marshaled `get_pr` output (not just the struct field).
- Status request URI is exactly `/repos/o/r/commits/abc/status?per_page=100`.

---

### Task 1: Serialize `merged:false`

**Files:**
- Modify: `internal/forge/client.go:250`
- Test: `internal/mcp/tools_prs_test.go`

- [ ] **Step 1: Write the failing test**

Add `encoding/json` to the imports of `internal/mcp/tools_prs_test.go`, then append:

```go
func TestHandleGetPR_SerializesMergedFalse(t *testing.T) {
	c := newFakePRs()
	c.pr = forge.PullRequest{Number: 90, HeadSHA: "abc"} // unmerged

	_, out, err := depsFor(c).handleGetPR(context.Background(), nil,
		getPRInput{Forge: "github", Owner: "o", Repo: "r", Number: 90})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		PR map[string]any `json:"pr"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	merged, present := decoded.PR["merged"]
	if !present || merged != false {
		t.Errorf("pr.merged = %v (present=%v), want false present in %s", merged, present, raw)
	}
}
```

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/mcp -run TestHandleGetPR_SerializesMergedFalse`
Expected: FAIL (`present=false`).

- [ ] **Step 3: Implement**

In `internal/forge/client.go` change the `Merged` field tag:

```go
	Merged         bool      `json:"merged"`
```

- [ ] **Step 4: Run the package tests**

Run: `go test -race ./internal/forge ./internal/mcp`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/forge/client.go internal/mcp/tools_prs_test.go
git commit -m "fix(mcp): serialize merged:false in get_pr (#334)"
```

---

### Task 2: Page commit statuses at 100

**Files:**
- Modify: `internal/forge/github_pulls.go` (`ListCommitStatuses`, doc comment)
- Test: `internal/forge/github_pulls_test.go:111`

- [ ] **Step 1: Write the failing test**

In `TestGithubListCommitStatuses_UsesCombinedStatus` change the URI assertion:

```go
	if uri != "/repos/o/r/commits/abc/status?per_page=100" {
		t.Errorf("uri: %s", uri)
	}
```

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/forge -run TestGithubListCommitStatuses_UsesCombinedStatus`
Expected: FAIL (uri without query).

- [ ] **Step 3: Implement**

In `ListCommitStatuses` replace the `c.get` call and update the doc comment to say "first page (100)":

```go
	path := repoPath(owner, repo) + "/commits/" + url.PathEscape(sha) + "/status?per_page=100"
	if err := c.get(ctx, path, &raw); err != nil {
		return nil, err
	}
```

- [ ] **Step 4: Run the full suite and gates**

Run: `gofmt -l . && go vet ./... && go test -race ./...`
Expected: no gofmt output, vet clean, all PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/forge/github_pulls.go internal/forge/github_pulls_test.go
git commit -m "fix(forge): request per_page=100 for commit statuses (#334)"
```
