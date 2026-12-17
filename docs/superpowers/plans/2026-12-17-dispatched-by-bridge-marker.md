# Post the `dispatched-by: bridge` marker (#457) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` posts a comment carrying `<!-- dispatched-by: bridge -->` immediately before it applies `ai-implement`, on both a new dispatch and a retry, so `/ai-stats` (agent-workflow#843) can attribute the dispatch to bridge.

**Architecture:** One constant plus one comment builder in `internal/dispatch`. In `cmd/bridge`, a small best-effort `postDispatchMarker` helper runs before `AddLabels` (new dispatch, replacing the old post-label comment) and before `Redispatch` (retry). No change to `Redispatch` itself.

**Tech Stack:** Go, stdlib `testing`, `net/http/httptest` fakes already used by `cmd/bridge/dispatch_test.go`.

**Spec:** `docs/superpowers/specs/2026-12-17-dispatched-by-bridge-marker-design.md`

## Global Constraints

- Lands after freaxnx01/agent-workflow#843; do not edit agent-workflow.
- The marker line is exactly `<!-- dispatched-by: bridge -->`, in its own paragraph at the end of the comment.
- Never change `internal/dispatch/redispatch.go` or the `Re-dispatched by` comment (`RedispatchCommentPrefix` keys the 3 h retry guard).
- A failing marker comment must not stop or un-book a dispatch.
- Stdlib `testing` only; no testify.
- After every task: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`.
- Do not apply `ai-implement` to anything and run no real dispatch against GitHub; tests use the httptest fakes.

## Review Focus

- Ordering: marker write strictly before the first label write, on both paths.
- The marker failure path: warn, still label, still book, no error.
- The rewritten `TestRunDispatchBooksTheRunWhenTheCommentFails` and the retry tests that assert the exact write sequence.

---

### Task 1: Marker constant and comment builder

**Files:** `internal/dispatch/marker.go`, `internal/dispatch/marker_test.go`

**Interfaces:**
- Produces: `const DispatchedByMarker = "<!-- dispatched-by: bridge -->"`, `func DispatchComment() string`

- [ ] **Step 1: Write the failing test** in `internal/dispatch/marker_test.go`:

```go
package dispatch

import (
	"strings"
	"testing"
)

// The text is the contract agent-workflow#843's /ai-stats reads: the hidden
// marker is its own trailing paragraph, byte for byte.
func TestDispatchComment_CarriesTheBridgeMarker(t *testing.T) {
	want := "🚀 Dispatched to `ai-implement` by `bridge dispatch`.\n\n<!-- dispatched-by: bridge -->"
	if got := DispatchComment(); got != want {
		t.Fatalf("DispatchComment() = %q, want %q", got, want)
	}
	if DispatchedByMarker != "<!-- dispatched-by: bridge -->" {
		t.Fatalf("DispatchedByMarker = %q", DispatchedByMarker)
	}
}

// The retry guard keys on RedispatchCommentPrefix; the marker comment must
// never be mistaken for a re-dispatch comment.
func TestDispatchComment_IsNotARedispatchComment(t *testing.T) {
	if strings.HasPrefix(DispatchComment(), RedispatchCommentPrefix) {
		t.Fatal("marker comment collides with the re-dispatch prefix")
	}
}
```

- [ ] **Step 2: Run, expect failure.** `go test ./internal/dispatch -run DispatchComment`
- [ ] **Step 3: Implement** `internal/dispatch/marker.go`:

```go
package dispatch

// DispatchedByMarker is the hidden line agent-workflow's /ai-stats reads to
// attribute a dispatch to bridge (freaxnx01/agent-workflow#843: value set
// manual | autopilot | bridge; paired with the ai-implement event when posted
// from 10 min before to 2 min after it).
const DispatchedByMarker = "<!-- dispatched-by: bridge -->"

// DispatchComment is the comment bridge posts immediately before it applies
// ai-implement. The visible sentence is free text; the marker is the contract.
func DispatchComment() string {
	return "🚀 Dispatched to `ai-implement` by `bridge dispatch`.\n\n" + DispatchedByMarker
}
```

- [ ] **Step 4: Run, expect pass.** `go test ./internal/dispatch`
- [ ] **Step 5: Commit.** `feat(dispatch): add the dispatched-by: bridge comment text (#457)`

### Task 2: New dispatch posts the marker before the label

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_test.go`

**Interfaces:**
- Consumes: `dispatch.DispatchComment()` (Task 1), `forge.GithubClient.CommentIssue`
- Produces: `postDispatchMarker(ctx context.Context, gh *forge.GithubClient, owner, repo string, num int)` (best-effort, logs on failure; also used by Task 3)

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/dispatch_test.go`.
  - In `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel` (`:207`), record the order of the two POSTs for #41 and the comment body, and assert: exactly one comment, its body contains `<!-- dispatched-by: bridge -->`, and it was received **before** the label POST. For example keep a `var order []string` appended with `"comment"` / `"label"` in the two handler cases and capture the comment's `body` from `json.NewDecoder(r.Body)`; then `if !slices.Equal(order, []string{"comment", "label"})` fails.
  - Rewrite `TestRunDispatchBooksTheRunWhenTheCommentFails` (`:518`) as `TestRunDispatchBooksTheRunWhenTheMarkerCommentFails`: the comment endpoint still returns 500, but now `runDispatch` must return **nil**, `labelCalls == 1`, `commentCalls == 1`, the ledger holds one booked run for #41, and `LastTick` is set. Update its leading doc comment: a failed marker no longer un-dispatches or errors; the label is the only fatal write.
  - Add `TestApplyDecisions_DryRunLanePostsNoMarker` beside `TestApplyDecisionsPersistsTheDryRunLaneCounter` (`:735`) only if that test does not already prove no forge call is made; if it already uses a fake that fails on any request, extend it with a one-line comment instead.
- [ ] **Step 2: Run, expect failure.** `go test ./cmd/bridge -run 'FullPipeline|MarkerComment|DryRun'`
- [ ] **Step 3: Implement in `cmd/bridge/dispatch.go`.**
  - Add the helper near `applyDecisionsBooked`:

    ```go
    // postDispatchMarker posts the dispatched-by comment that /ai-stats (#843)
    // pairs with the ai-implement event that follows. Best-effort: a missing
    // statistic is cheaper than a stalled dispatch lane, so a failure is logged
    // and the caller carries on.
    func postDispatchMarker(ctx context.Context, gh *forge.GithubClient, owner, repo string, num int) {
    	if _, err := gh.CommentIssue(ctx, owner, repo, num, dispatch.DispatchComment()); err != nil {
    		slog.Warn("dispatch: marker comment failed — dispatching anyway, /ai-stats will read source: unknown",
    			"repo", repo, "issue", num, "error", err)
    	}
    }
    ```

  - In the new-dispatch path call `postDispatchMarker(ctx, gh, owner, repo, num)` immediately before `gh.AddLabels(...)` (`:454`).
  - Delete the post-label `gh.CommentIssue(... "Dispatched by \`bridge dispatch\`.")` block (`:466-470`) and its `dispatchErr`/`break`; update the surrounding comment ("The label is the pipeline's trigger ...") so it no longer mentions a follow-up comment.
- [ ] **Step 4: Run, expect pass.** `go test -race ./cmd/bridge`
- [ ] **Step 5: Commit.** `feat(dispatch): post the dispatched-by marker before ai-implement (#457)`

### Task 3: Retry posts the marker before the label swap

**Files:** `cmd/bridge/dispatch_retry.go`, `cmd/bridge/dispatch_retry_test.go`

**Interfaces:**
- Consumes: `postDispatchMarker` (Task 2)

- [ ] **Step 1: Update and extend the tests** in `cmd/bridge/dispatch_retry_test.go`.
  - `TestRunDispatch_RetryCandidate_SwapsLabelsInOrder` (`:500`): the expected write sequence becomes `POST .../43/comments` (marker), the four label calls, then `POST .../43/comments` (`Re-dispatched by`). Assert `bodies[0]` contains `<!-- dispatched-by: bridge -->` and the last body starts with `dispatch.RedispatchCommentPrefix`.
  - The two "no comment after a failed swap" loops (`:737`, `:808`): a comment is now allowed **only** if its body contains the bridge marker, and none may start with the `Re-dispatched by` prefix. Use the parallel `bodies` slice from `log.snapshot()`.
  - Add a case: the marker comment fails (`failWrite: "POST /repos/freaxnx01/bridge/issues/43/comments"` fails both comments, so pick a fixture where only the first fails, or count calls) and the swap still runs and the run is booked; the tick returns no error from the marker.
- [ ] **Step 2: Run, expect failure.** `go test ./cmd/bridge -run Retry`
- [ ] **Step 3: Implement.** In `applyRetry` (`cmd/bridge/dispatch_retry.go:133`), call `postDispatchMarker(ctx, gh, owner, repo, num)` as the first statement after the `owner, repo, num` line, before `dispatch.Redispatch`. Leave the post-swap `RedispatchComment` call and `internal/dispatch/redispatch.go` untouched.
- [ ] **Step 4: Run, expect pass.** `go test -race ./cmd/bridge ./internal/dispatch`
- [ ] **Step 5: Commit.** `feat(dispatch): post the dispatched-by marker before a retry swap (#457)`

### Task 4: Document the marker

**Files:** `docs/dispatch.md`

- [ ] **Step 1: Edit `docs/dispatch.md`.**
  - Line ~493 (the `dispatched` status row) and ~522 (`bridge dispatch` default): replace the follow-up-comment wording with: bridge posts one comment carrying `<!-- dispatched-by: bridge -->` immediately **before** it applies `ai-implement`; a failed marker comment is logged and does not stop or un-book the dispatch.
  - Add a short subsection "Dispatch marker" near the retry section: purpose (agent-workflow `/ai-stats` splits manual / autopilot / bridge, #843), ordering (marker, then label; for a retry, marker, then the label swap, then the `Re-dispatched by` comment), pairing window (10 min before to 2 min after the label event), and that hand-applied `ai-implement` (MCP `add_labels`, GitHub UI) writes no bridge marker.
- [ ] **Step 2: Commit.** `docs(dispatch): document the dispatched-by marker (#457)`

### Task 5: Verify

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` prints nothing; `go vet ./...`; `golangci-lint run`; `go test -race ./...` all pass.
- [ ] **Step 2:** `grep -rn 'Dispatched by `bridge dispatch`' cmd internal` finds nothing (the old comment is gone); `grep -rn 'dispatched-by' cmd internal` shows only the marker constant and the tests.
- [ ] **Step 3:** Open the PR; do not apply `ai-implement` or dispatch anything. Note in the PR body that it lands after freaxnx01/agent-workflow#843.
