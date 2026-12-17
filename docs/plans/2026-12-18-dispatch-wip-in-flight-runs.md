# In-flight runs hold a WIP slot Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A dispatched issue whose pipeline run has not opened a PR yet counts toward the per-repo WIP cap (and the global open total, unless its lane is autonomous), so the next tick does not fill the same slot again.

**Architecture:** One unexported helper `inFlightIssues(r RepoInput) []forge.Issue` in `internal/dispatch/tick.go`; `CountOpenAgentPRs` adds its count next to the agent-PR count on the same per-repo / `skipGlobal` path. Both the CLI tick and the cockpit preview go through `Evaluate` → `CountOpenAgentPRs`, so no caller changes.

**Tech Stack:** Go, stdlib `testing` (table-driven, hand-rolled fixtures — no testify).

**Spec:** [`docs/specs/2026-12-18-dispatch-wip-in-flight-runs-design.md`](../specs/2026-12-18-dispatch-wip-in-flight-runs-design.md)

## Global Constraints

- No new forge calls, no new fields on `RepoInput`, no new dependency.
- In flight = has `LabelAIImplement` (`ai-implement`) **and** has neither `LabelAIDone` (`ai:done`) nor `LabelAIFailed` (`ai:failed`) **and** `!HasOpenPR(r.PRs, issue.Number)`.
- Keep the names `CountOpenAgentPRs`, `Gates.OpenByRepo`, `Gates.GlobalOpen` and the skip reason `repo at WIP n/m` unchanged.
- After the change: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all clean.

## Review Focus

- An `ai-implement` issue whose only closing PR is a **red** pipeline PR must not be counted as in flight — otherwise the red-PR slot release is undone (test in Task 1).
- An `ai-implement` issue with an open **pipeline** PR must count once, not twice (test in Task 1).
- An `ai-implement` issue with a **hand-written** closing PR counts zero — the PR holds no slot and the issue is not in flight (test in Task 1).
- An in-flight issue in an **autonomous** repo counts per repo but not in the global total (test in Task 1).
- An issue still carrying `needs-enrichment` or no labels at all is never in flight (test in Task 1).

---

### Task 1: Count in-flight issues in `CountOpenAgentPRs`

**Files:** `internal/dispatch/tick.go`, `internal/dispatch/tick_test.go`, `docs/dispatch.md`

**Interfaces:**
- Consumes: `HasOpenPR(prs []forge.PullRequest, issueNumber int) bool` (`internal/dispatch/eligible.go`), `hasLabel`, `LabelAIImplement`, `LabelAIDone`, `LabelAIFailed`.
- Produces: `func inFlightIssues(r RepoInput) []forge.Issue` (unexported); `CountOpenAgentPRs` signature unchanged.

- [ ] **Step 1: Write the failing test**

Append to `internal/dispatch/tick_test.go` (reuses the file's `notAutonomous` helper and `DefaultPipelineBot`):

```go
func TestCountOpenAgentPRs_InFlightIssueWithoutPR_HoldsASlot(t *testing.T) {
	bot := DefaultPipelineBot
	tests := []struct {
		name       string
		issues     []forge.Issue
		prs        []forge.PullRequest
		red        map[int]bool
		autonomous bool
		wantRepo   int
		wantGlobal int
	}{
		{"dispatched, no PR yet, counts",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}}, nil, nil, false, 1, 1},
		{"ai:done frees the slot",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement, LabelAIDone}}}, nil, nil, false, 0, 0},
		{"ai:failed frees the slot",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement, LabelAIFailed}}}, nil, nil, false, 0, 0},
		{"not dispatched does not count",
			[]forge.Issue{{Number: 147, Labels: []string{LabelNeedsEnrichment}}, {Number: 148}}, nil, nil, false, 0, 0},
		{"pipeline PR open counts once",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}},
			[]forge.PullRequest{{Number: 500, Body: "Closes #147", Author: bot}}, nil, false, 1, 1},
		{"red pipeline PR keeps the slot released",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}},
			[]forge.PullRequest{{Number: 500, Body: "Closes #147", Author: bot}}, map[int]bool{500: true}, false, 0, 0},
		{"hand-written closing PR: neither counts",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}},
			[]forge.PullRequest{{Number: 500, Body: "Closes #147", Author: "freaxnx01"}}, nil, false, 0, 0},
		{"autonomous repo counts per repo, not global",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}}, nil, nil, true, 1, 0},
		{"three dispatched runs in one repo count three",
			[]forge.Issue{
				{Number: 147, Labels: []string{LabelAIImplement}},
				{Number: 347, Labels: []string{LabelAIImplement}},
				{Number: 449, Labels: []string{LabelAIImplement}},
			}, nil, nil, false, 3, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repos := []RepoInput{{Forge: "github", Owner: "o", Name: "game-rhyflitzer",
				Issues: tc.issues, PRs: tc.prs, RedPRs: tc.red}}
			autonomous := func(string) bool { return tc.autonomous }

			byRepo, global := CountOpenAgentPRs(repos, nil, autonomous)

			if byRepo["game-rhyflitzer"] != tc.wantRepo || global != tc.wantGlobal {
				t.Errorf("byRepo=%v global=%d, want %d/%d", byRepo, global, tc.wantRepo, tc.wantGlobal)
			}
		})
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/dispatch/ -run TestCountOpenAgentPRs_InFlightIssueWithoutPR_HoldsASlot -v`
Expected: FAIL on `dispatched, no PR yet, counts`, `autonomous repo counts per repo, not global` and `three dispatched runs in one repo count three` (got 0); the other subtests already pass.

- [ ] **Step 3: Implement `inFlightIssues(r RepoInput) []forge.Issue` in `internal/dispatch/tick.go` and use it in `CountOpenAgentPRs`**

`inFlightIssues` returns `r.Issues` filtered by the in-flight rule in Global Constraints. Doc comment: a dispatched run holds its slot from dispatch, not from the moment its PR opens (#431); the dedup is on *any* open closing PR so a red pipeline PR's released slot stays released.

In `CountOpenAgentPRs`, after the PR loop for each repo, add `len(inFlightIssues(r))` to `byRepo[r.Name]` and, unless `skipGlobal`, to `total`. Extend the function's doc comment with one paragraph: a dispatched issue with no PR yet and no `ai:done`/`ai:failed` counts like an open agent PR.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/dispatch/ -v -run 'TestCountOpenAgentPRs|TestEvaluate'`
Expected: PASS, including every pre-existing `TestCountOpenAgentPRs_*` and `TestEvaluate*` test unchanged.

- [ ] **Step 5: Update `docs/dispatch.md` "Caps" section**

In the paragraph that starts "An **open agent PR**, for both the global and the per-repo cap, …", append:

> A **dispatched run that has not opened its PR yet** holds a slot too: an open issue carrying `ai-implement`, with neither `ai:done` nor `ai:failed` and no open PR closing it, counts exactly like an open agent PR (per repo always, globally unless its lane is autonomous). Without this, a tick fired while an earlier dispatch is still implementing sees a free slot and dispatches on top of it (#431). A run that dies without posting a report keeps its slot until the issue is relabelled; a re-dispatched retry keeps `ai:failed` and so does not hold one.

- [ ] **Step 6: Run the full checks**

Run: `test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run && go test -race ./...`
Expected: all exit 0, no output from `gofmt -l`. `internal/cockpit/collector_test.go` and `board_test.go` build fixtures with `ai-implement` issues; if one of them now fails on a WIP/global count, its fixture is an in-flight issue and the new count is the intended behaviour — name the test and the changed figure in the PR body instead of weakening the rule.

- [ ] **Step 7: Commit**

```bash
git add internal/dispatch/tick.go internal/dispatch/tick_test.go docs/dispatch.md
git commit -m "fix(dispatch): count in-flight runs without a PR toward WIP" -m "Closes #431"
```
