# Dispatch predecessor gate — implementation plan (#439)

> **For agentic workers:** implement task by task, TDD: write the failing test,
> watch it fail, write the minimum code, watch it pass, commit. Steps use
> checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` skips an issue whose body names a still-open
same-repo predecessor (`Lands after #N`, `dispatch only after #N`,
`Depends on #N`, `Blocked by #N`), with skip reason `waits for #N`, visible in
`--dry-run` and `--json`.

**Architecture:** add a pure parser and a pure gate in
`internal/dispatch/predecessor.go`, shaped like `ApplyAttemptCap`. Wire them
into `orderedCandidates` (`internal/dispatch/evaluate.go`) for retries and for
fresh candidates, before the attempt cap. "Open" is read from data the tick
already fetched (`RepoInput.Issues` + `RepoInput.PRs`), so there is no new
forge call. `fillCandidateComments` skips the waiting issues so it reads no
wasted thread.

**Tech stack:** Go, stdlib `testing` (table-driven, hand-rolled fakes).

**Spec:** `docs/specs/2026-12-18-dispatch-predecessor-gate-design.md`

## Global constraints

- Do not change `Eligible`'s signature or reason strings. `internal/cockpit/board.go:259` switches on them.
- No new modules. No `testify`.
- After every task: `gofmt -l .` is empty, `go vet ./...` is clean, and `go test -race ./...` passes.

---

### Task 1: Parse predecessors from an issue body

**Files:** `internal/dispatch/predecessor.go`, `internal/dispatch/predecessor_test.go`

**Interfaces:**

```go
// Predecessors returns the same-repo issue numbers body says the issue lands
// after, in order of first appearance, deduplicated, self excluded.
func Predecessors(body string, self int) []int
```

- [ ] **Step 1: Write the failing test**

Create `internal/dispatch/predecessor_test.go`:

```go
package dispatch

import (
	"reflect"
	"testing"
)

func TestPredecessors_Table(t *testing.T) {
	fence := "```"
	cases := []struct {
		name string
		body string
		self int
		want []int
	}{
		{"none", "a plain description", 10, nil},
		{"lands after", "Lands after #7: both edit game.js", 10, []int{7}},
		{"dispatch only after", "dispatch only after #2147 has merged", 2146, []int{2147}},
		{"dispatched only after", "Dispatched only after #5.", 10, []int{5}},
		{"depends on", "Depends on #3", 10, []int{3}},
		{"blocked by", "blocked by #4", 10, []int{4}},
		{"case and whitespace", "LANDS   AFTER\t#8", 10, []int{8}},
		{"word boundary keeps all digits", "Lands after #2147", 10, []int{2147}},
		{"self ignored", "Depends on #10", 10, nil},
		{"duplicates once", "Depends on #3\nBlocked by #3", 10, []int{3}},
		{"several phrases in order", "Blocked by #9\nLands after #2", 10, []int{9, 2}},
		{"cross-repo ignored", "Depends on owner/repo#3", 10, nil},
		{"cross-repo beside same-repo", "Depends on owner/repo#3\nBlocked by #4", 10, []int{4}},
		{"bare reference is no dependency", "see #3", 10, nil},
		{"phrase without number", "Lands after #N: placeholder", 10, nil},
		{"fenced code ignored", "desc\n" + fence + "go\n\"Lands after #7\"\n" + fence + "\n", 10, nil},
		{"tilde fence ignored", "desc\n~~~\nDepends on #7\n~~~\n", 10, nil},
		{"after a fence still read", fence + "\nx\n" + fence + "\nDepends on #6", 10, []int{6}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Predecessors(c.body, c.self); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Predecessors = %v, want %v", got, c.want)
			}
		})
	}
}
```

- [ ] **Step 2: Run it and watch it fail**

Run `go test ./internal/dispatch -run TestPredecessors`. Expected: a compile error, `undefined: Predecessors`.

- [ ] **Step 3: Write the minimal implementation**

Create `internal/dispatch/predecessor.go`:

```go
package dispatch

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// predecessorRE matches a dependency phrase followed directly by a same-repo
// reference. Requiring whitespace before '#' is what leaves owner/repo#N
// unmatched instead of misreading it as #N; \b keeps #2147 from reading as #214.
var predecessorRE = regexp.MustCompile(
	`(?i)\b(?:lands\s+after|dispatch(?:ed)?\s+only\s+after|depends\s+on|blocked\s+by)\s+#(\d+)\b`)

// Predecessors returns the same-repo issue numbers body says the issue lands
// after, in order of first appearance, deduplicated, self excluded. Fenced
// code is not read: enriched bodies inline whole plans, whose fixtures would
// otherwise hold the issue on unrelated numbers.
func Predecessors(body string, self int) []int {
	var out []int
	for _, m := range predecessorRE.FindAllStringSubmatch(withoutFencedCode(body), -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil || n == self || slices.Contains(out, n) {
			continue
		}
		out = append(out, n)
	}
	return out
}

// withoutFencedCode drops every line inside a ``` or ~~~ fence, the fences
// included.
func withoutFencedCode(body string) string {
	var kept []string
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if !inFence {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}
```

- [ ] **Step 4: Run it and watch it pass**

Run `go test ./internal/dispatch -run TestPredecessors -v`. Expected: PASS, all subtests.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/predecessor.go internal/dispatch/predecessor_test.go
git commit -m "feat(dispatch): parse predecessor references from issue bodies"
```

---

### Task 2: Gate candidates on open predecessors

**Files:** `internal/dispatch/predecessor.go`, `internal/dispatch/predecessor_test.go`

**Interfaces:**

```go
// ApplyPredecessorGate splits candidates into those free to dispatch and skip
// decisions ("waits for #N[, #M]") for those with an open predecessor.
func ApplyPredecessorGate(cs []Candidate, repos []RepoInput) ([]Candidate, []Decision)
```

- [ ] **Step 1: Write the failing test**

Append to `internal/dispatch/predecessor_test.go`. Add `"github.com/freaxnx01/bridge/internal/forge"` to its imports.

```go
func TestApplyPredecessorGate_Table(t *testing.T) {
	repos := []RepoInput{
		{Owner: "o", Name: "a",
			Issues: []forge.Issue{{Number: 1}, {Number: 2}, {Number: 3}},
			PRs:    []forge.PullRequest{{Number: 50}}},
		{Owner: "o", Name: "b", Issues: []forge.Issue{{Number: 9}}},
	}
	cand := func(repo string, n int, body string) Candidate {
		return Candidate{Owner: "o", Repo: repo, Issue: forge.Issue{Number: n, Body: body}}
	}
	cases := []struct {
		name       string
		c          Candidate
		wantKeep   bool
		wantReason string
	}{
		{"no predecessor", cand("a", 1, "desc"), true, ""},
		{"open issue", cand("a", 1, "Lands after #2"), false, "waits for #2"},
		{"open PR", cand("a", 1, "Depends on #50"), false, "waits for #50"},
		{"closed predecessor", cand("a", 1, "Depends on #77"), true, ""},
		{"several open", cand("a", 1, "Blocked by #3\nLands after #2"), false, "waits for #3, #2"},
		{"only open ones named", cand("a", 1, "Blocked by #77\nLands after #2"), false, "waits for #2"},
		{"other repo's number does not count", cand("a", 1, "Depends on #9"), true, ""},
		{"own repo's open issue", cand("b", 5, "Depends on #9"), false, "waits for #9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			keep, skips := ApplyPredecessorGate([]Candidate{c.c}, repos)
			if c.wantKeep {
				if len(keep) != 1 || len(skips) != 0 {
					t.Fatalf("keep=%v skips=%v, want kept", keep, skips)
				}
				return
			}
			if len(keep) != 0 || len(skips) != 1 {
				t.Fatalf("keep=%v skips=%v, want one skip", keep, skips)
			}
			if skips[0].Dispatch || skips[0].Reason != c.wantReason {
				t.Errorf("skip = %+v, want reason %q", skips[0], c.wantReason)
			}
			if skips[0].Candidate.Issue.Number != c.c.Issue.Number {
				t.Errorf("skip candidate = #%d, want #%d", skips[0].Candidate.Issue.Number, c.c.Issue.Number)
			}
		})
	}
}

func TestApplyPredecessorGate_NoCandidates_ReturnsNothing(t *testing.T) {
	keep, skips := ApplyPredecessorGate(nil, nil)
	if keep != nil || skips != nil {
		t.Errorf("keep=%v skips=%v, want nil, nil", keep, skips)
	}
}
```

- [ ] **Step 2: Run it and watch it fail**

Run `go test ./internal/dispatch -run TestApplyPredecessorGate`. Expected: a compile error, `undefined: ApplyPredecessorGate`.

- [ ] **Step 3: Write the minimal implementation**

Append to `internal/dispatch/predecessor.go`. Add `"fmt"` to its imports.

```go
// ApplyPredecessorGate splits candidates into those free to dispatch and skip
// decisions for those whose body names a predecessor still open in the same
// repo. Open means listed in the repo's open issues or open PRs, both of which
// the tick has already fetched, so the gate costs no forge call. A number in
// neither list is closed, merged or nonexistent and does not block.
func ApplyPredecessorGate(cs []Candidate, repos []RepoInput) ([]Candidate, []Decision) {
	open := openNumbersByRepo(repos)
	var keep []Candidate
	var skips []Decision
	for _, c := range cs {
		if reason, wait := waitReason(c.Issue.Body, c.Issue.Number, open[c.Owner+"/"+c.Repo]); wait {
			skips = append(skips, Decision{Candidate: c, Reason: reason})
			continue
		}
		keep = append(keep, c)
	}
	return keep, skips
}

func waitReason(body string, self int, open map[int]bool) (string, bool) {
	var waiting []string
	for _, n := range Predecessors(body, self) {
		if open[n] {
			waiting = append(waiting, fmt.Sprintf("#%d", n))
		}
	}
	if len(waiting) == 0 {
		return "", false
	}
	return "waits for " + strings.Join(waiting, ", "), true
}

// openNumbersByRepo is every open issue and PR number, keyed by owner/name.
func openNumbersByRepo(repos []RepoInput) map[string]map[int]bool {
	out := make(map[string]map[int]bool, len(repos))
	for _, r := range repos {
		set := make(map[int]bool, len(r.Issues)+len(r.PRs))
		for _, i := range r.Issues {
			set[i.Number] = true
		}
		for _, p := range r.PRs {
			set[p.Number] = true
		}
		out[r.Owner+"/"+r.Name] = set
	}
	return out
}
```

- [ ] **Step 4: Run it and watch it pass**

Run `go test ./internal/dispatch -run 'TestApplyPredecessorGate|TestPredecessors' -v`. Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/predecessor.go internal/dispatch/predecessor_test.go
git commit -m "feat(dispatch): skip candidates waiting for an open predecessor"
```

---

### Task 3: Wire the gate into Evaluate (fresh and retry)

**Files:** `internal/dispatch/evaluate.go`, `internal/dispatch/evaluate_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/dispatch/evaluate_test.go`. `evalRepo()` has issues #1 and #2 open in `freaxnx01/bridge`, and `DefaultConfig` has `per_repo` 1. `attemptReport` and `decisionFor` already exist in this file.

```go
func TestEvaluate_FreshIssueWaitingForOpenPredecessor_SkippedWithoutSpendingSlot(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues[0].Body += "\n\nLands after #2: both edit game.js"

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Dispatch || d.Reason != "waits for #2" {
		t.Errorf("#1 = %+v, want skip with waits for #2", d)
	}
	// per_repo is 1: #2 dispatches only if the waiting #1 took no slot.
	if d := decisionFor(t, tick, 2); !d.Dispatch {
		t.Errorf("#2 = %+v, want dispatch", d)
	}
}

func TestEvaluate_PredecessorClosed_Dispatches(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues[0].Body += "\n\nDepends on #99"

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); !d.Dispatch {
		t.Errorf("#1 = %+v, want dispatch: #99 is not open", d)
	}
}

func TestEvaluate_WaitingAndAtAttemptCap_ReportsWaiting(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues[0].Body += "\n\nBlocked by #2"
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Reason != "waits for #2" {
		t.Errorf("#1 reason = %q, want waits for #2", d.Reason)
	}
}

func TestEvaluate_WaitingSkip_HasLaneResolved(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues[0].Body += "\n\nBlocked by #2"

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Candidate.Lane.Name != "default" {
		t.Errorf("lane = %q, want default", d.Candidate.Lane.Name)
	}
}

func TestEvaluate_RetryWaitingForOpenPredecessor_Skipped(t *testing.T) {
	repos := evalRepo()
	retry := Candidate{
		Owner: "freaxnx01", Repo: "bridge", Retry: true, RetryReason: "error_agent_cut_off",
		Issue: forge.Issue{Number: 3, Title: "third", Body: "desc\nLands after #2\n## Implementation Plan\n- step"},
	}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Retries: []Candidate{retry},
		RetryOnly: true, Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 3); d.Dispatch || d.Reason != "waits for #2" {
		t.Errorf("#3 = %+v, want retry skip with waits for #2", d)
	}
}
```

- [ ] **Step 2: Run them and watch them fail**

Run `go test ./internal/dispatch -run 'TestEvaluate_.*(Waiting|Predecessor)'`. Expected: the waiting tests FAIL because the issue dispatches. `TestEvaluate_PredecessorClosed_Dispatches` passes already, which is fine: it guards against over-blocking.

- [ ] **Step 3: Write the minimal implementation**

In `internal/dispatch/evaluate.go`, replace `orderedCandidates` with:

```go
// orderedCandidates is the tick's work in ladder order: the retry pass first,
// then the new dispatches, each ordered on its own. Retries lead because a
// failed issue already carries a run's worth of sunk cost, so finishing it
// beats starting something new under the same caps. Both passes go through the
// predecessor gate first: a re-dispatch onto a still-open predecessor repeats
// the failure, and a waiting issue reports why it waits, not its attempt count.
func orderedCandidates(in TickInput) ([]Candidate, []Decision) {
	retries, skips := ApplyPredecessorGate(in.Retries, in.Repos)
	AssignLanes(retries, in.Config.Lanes, in.Gate)
	ordered := Order(retries, in.Config.RepoPriority)
	if in.RetryOnly {
		return ordered, skips
	}
	fresh, waiting := ApplyPredecessorGate(CollectCandidates(in.Repos), in.Repos)
	fresh, capped := ApplyAttemptCap(fresh, in.Repos,
		in.Config.Limits.MaxAttempts, in.Config.PipelineBots)
	AssignLanes(fresh, in.Config.Lanes, in.Gate)
	skips = append(append(skips, waiting...), capped...)
	return append(ordered, Order(fresh, in.Config.RepoPriority)...), skips
}
```

`ApplyPredecessorGate` builds new slices, so `in.Retries` is never written through. That replaces the old `slices.Clone`. If `slices` is now unused in `evaluate.go`, check the import: `lanedSkips` still uses `slices.Clone`, so keep it.

- [ ] **Step 4: Run them and watch them pass, then run the full package**

Run `go test ./internal/dispatch -run 'TestEvaluate' -v`, then `go test -race ./internal/dispatch`. Expected: PASS, including `TestEvaluate_DoesNotMutateInputState`.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/evaluate.go internal/dispatch/evaluate_test.go
git commit -m "fix(dispatch): hold issues and retries that wait for an open predecessor

Closes #439"
```

---

### Task 4: Read no thread for a waiting issue

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_test.go`

- [ ] **Step 1: Write the failing test**

Append to `cmd/bridge/dispatch_test.go`, next to `TestFillCandidateComments_ReadsOnlyEligibleIssues`:

```go
func TestFillCandidateComments_WaitingIssue_NotRead(t *testing.T) {
	body := "desc\n## Implementation Plan\n- step"
	in := dispatch.RepoInput{Forge: "github", Owner: "o", Name: "r", Issues: []forge.Issue{
		{Number: 1, Body: "Lands after #2\n" + body},
		{Number: 2, Body: body},
	}}
	gh := &fakeCommentReader{}

	fillCandidateComments(context.Background(), gh, &in)

	if gh.calls[1] != 0 || gh.calls[2] != 1 {
		t.Errorf("calls = %v, want only #2", gh.calls)
	}
}
```

- [ ] **Step 2: Run it and watch it fail**

Run `go test ./cmd/bridge -run TestFillCandidateComments_WaitingIssue_NotRead`. Expected: FAIL, `calls = map[1:1 2:1]`.

- [ ] **Step 3: Write the minimal implementation**

In `cmd/bridge/dispatch.go`, change `fillCandidateComments`'s loop head and doc comment:

```go
// fillCandidateComments reads the thread of every issue that would otherwise
// dispatch, so Evaluate can count its prior pipeline attempts. Only eligible
// issues with no open predecessor cost a read: a waiting issue is skipped
// before the attempt cap looks at it. A failed read is recorded, never fatal to
// the repo.
func fillCandidateComments(ctx context.Context, gh commentReader, in *dispatch.RepoInput) {
	repo := []dispatch.RepoInput{*in}
	free, _ := dispatch.ApplyPredecessorGate(dispatch.CollectCandidates(repo), repo)
	for _, c := range free {
```

The rest of the loop body stays as it is.

- [ ] **Step 4: Run it and watch it pass, then run the package**

Run `go test -race ./cmd/bridge`. Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/dispatch.go cmd/bridge/dispatch_test.go
git commit -m "perf(dispatch): skip the thread read for issues waiting on a predecessor"
```

---

### Task 5: Document the gate

**Files:** `docs/dispatch.md`, `CHANGELOG.md`

- [ ] **Step 1: Add a subsection to `docs/dispatch.md`**

Put it directly after the `### Attempt cap` section, before the next `##`/`###` heading:

```markdown
### Predecessor gate

An issue whose body says it must land after another issue of the same repo is
not dispatched while that issue (or PR) is open. Recognised phrases, any case:
`Lands after #N` (what `/enrich-batch` writes for a landing order),
`dispatch only after #N`, `Depends on #N`, `Blocked by #N`. The skip reason
names every open predecessor: `waits for #N` or `waits for #N, #M`, shown by
`--dry-run`, `--json` and the cockpit preview.

- **Open** means listed in the repo's open issues or open PRs, which the tick
  already reads, so the gate adds no API call. Any other number counts as
  merged or closed.
- **Same repo only.** `owner/repo#N` is not matched, so it neither blocks nor
  errors.
- **Fenced code is not read.** A plan inlined in the body can quote the
  phrases in its fixtures.
- It applies to retries too, and runs before the attempt cap: a waiting issue
  spends no slot and reports why it waits.
```

- [ ] **Step 2: Add a CHANGELOG entry**

Under `## [Unreleased]`, in the first `### Fixed` section (create one after `### Added` if `[Unreleased]` has none), add:

```markdown
- `bridge dispatch` no longer dispatches an issue whose body names a still-open
  same-repo predecessor (`Lands after #N`, `dispatch only after #N`,
  `Depends on #N`, `Blocked by #N`); it is skipped with reason
  `waits for #N` (#439).
```

- [ ] **Step 3: Commit**

```bash
git add docs/dispatch.md CHANGELOG.md
git commit -m "docs(dispatch): document the predecessor gate"
```

---

### Task 6: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` prints nothing.
- [ ] **Step 2:** `go vet ./...` is clean.
- [ ] **Step 3:** `golangci-lint run` is clean.
- [ ] **Step 4:** `go test -race ./...` passes the full suite.
