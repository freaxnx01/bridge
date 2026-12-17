# Pin `repoPriorityRank` malformed-glob soft-fail (#230) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Close the test-coverage gap for `repoPriorityRank`'s deliberate "malformed pattern does not match" behaviour.

**Architecture:** Test-only. One new row in the existing `TestRepoPriorityRank` table plus one small guard test proving the fixture pattern is genuinely malformed. No production change.

**Tech Stack:** Go, stdlib `testing`.

**Spec:** `docs/superpowers/specs/2026-12-17-dispatch-malformed-glob-test-design.md`

## Global Constraints

- Do **not** modify `internal/dispatch/order.go` — the implementation is correct (`order.go:78` `err == nil && ok`).
- Stdlib `testing` only; no testify.
- After every change: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`.

## Review Focus

- The new tests pass against the current implementation by design — this pins existing behaviour, so there is no red phase. A green run on first try is expected, not a sign the test is wrong.
- The row pins "malformed entry is skipped, later entries still match, no panic"; the guard test pins that the fixture really is malformed.

---

### Task 1: Add malformed-pattern row and fixture guard

**Files:** `internal/dispatch/order_test.go`

**Interfaces:**
- Consumes: `repoPriorityRank(repo string, patterns []string) int` (`internal/dispatch/order.go:76`)
- Produces: none

- [ ] **Step 1: Write the tests.** In `internal/dispatch/order_test.go`, add this row at the end of the `tests` table in `TestRepoPriorityRank` (after the `"empty pattern list ranks every repo 0"` row, `order_test.go:72`):

```go
		{"malformed pattern does not match, does not panic", "repo", []string{"[bad", "repo"}, 1},
```

Then add, directly after `TestRepoPriorityRank`:

```go
// The malformed-pattern row above only pins the soft-fail if its fixture is
// genuinely malformed; guard that so an edit can't turn it into a plain miss.
func TestRepoPriorityRank_MalformedFixture_IsBadPattern(t *testing.T) {
	if _, err := path.Match("[bad", "repo"); !errors.Is(err, path.ErrBadPattern) {
		t.Fatalf("path.Match(%q, %q) err = %v, want path.ErrBadPattern", "[bad", "repo", err)
	}
}
```

Add `"errors"` and `"path"` to the file's import block (keep `goimports` ordering: stdlib group `errors`, `path`, `testing`, `time`).

- [ ] **Step 2: Run the package tests**

Run: `go test -race ./internal/dispatch -run 'TestRepoPriorityRank' -v`
Expected: PASS, including subtest `malformed_pattern_does_not_match,_does_not_panic` and `TestRepoPriorityRank_MalformedFixture_IsBadPattern`.

- [ ] **Step 3: Full checks**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no gofmt output, all clean, all tests pass.

- [ ] **Step 4: Commit**

```bash
git add internal/dispatch/order_test.go
git commit -m "test(dispatch): pin repoPriorityRank malformed-glob soft-fail

Closes #230"
```
