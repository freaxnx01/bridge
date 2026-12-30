# Dispatch Workflow-File Guard Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` skips an issue whose plan edits workflow files, unless the repo's `agent.yml` lets the App token push them.

**Architecture:** A pure scanner and a pure pass in `internal/dispatch` hold such candidates before the caps run. `internal/dispatchrun` reads the opt-in from `agent.yml` through the existing `GateFetcher`. The tick and the cockpit preview both pass the result into `dispatch.Evaluate`.

**Tech Stack:** Go standard library only (`regexp`, `slices`, `strings`, `log/slog`).

**Spec:** `docs/superpowers/specs/2026-12-30-dispatch-workflow-file-plans-design.md`

## Global Constraints

- Skip reasons, verbatim: `plan edits workflow files` and `agent.yml unreadable`.
- Opt-in input, verbatim: `app-token-workflows-write: true`.
- `internal/dispatch` stays pure: no network, clock or filesystem.
- No new modules, no YAML parser, no testify; hand-rolled fakes only.
- `agent.yml` is fetched only for a repo with a candidate whose plan writes workflow files, once per tick, never cached.
- Do not change any file in the repo's own workflow directory.
- After each task: `gofmt -l .` is empty, `go vet ./...` and `golangci-lint run` are clean.

## Review Focus

- CRLF issue body with a code block above the file list: the write is still found (Task 1).
- `### Implementation Plan` heading, which `Eligible` accepts: the write is still found (Task 1).
- `limits.max_attempts: 0`, which switches the attempt cap off: the guard still holds (Task 2).
- Another job in `agent.yml` sets the input: that does not opt the implement job in (Task 3).
- A held issue is first in line in a repo with one slot: the next issue still dispatches (Task 4).

---

### Task 1: Detect plans that write workflow files

**Files:** `internal/dispatch/workflow_plan.go`, `internal/dispatch/workflow_plan_test.go`

**Interfaces:**
- Produces: `func PlanWritesWorkflows(body string) bool` in package `dispatch`

- [ ] **Step 1: Write the failing test**

```go
package dispatch

import (
	"strings"
	"testing"
)

func TestPlanWritesWorkflows_Table(t *testing.T) {
	const wf = ".github/workflows/a.yml"
	const q = "`" + wf + "`"
	const fence = "```"
	plan := func(lines ...string) string {
		return "## Implementation Plan\n\n" + strings.Join(lines, "\n") + "\n"
	}
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"create line", plan("- Create: " + q), true},
		{"modify line with a range", plan("- Modify: `" + wf + ":10-30`"), true},
		{"bold delete line", plan("**Delete:** " + q), true},
		{"rename target", plan("- Rename: `x.yml` → " + q), true},
		{"unquoted path", plan("- Create: " + wf), true},
		{"write with commentary", plan("- Create: " + q + " — the lint job"), true},
		{"one-line Files entry", plan("**Files:** "+q+", `x.go`"), true},
		{"bullet under Files", plan("**Files:**", "", "- "+q), true},
		{"unquoted bullet under Files", plan("**Files:**", "- "+wf), true},
		{"qualified label under Files", plan("**Files:**", "- Modify (docs only): "+q), true},
		{"nested under Create", plan("**Files:**", "- Create:", "  - "+q), true},
		{"after a closed fence", plan(fence, "x", fence, "- Create: "+q), true},
		{"after a nested shorter fence", plan("````", fence, fence, "````", "- Create: "+q), true},

		{"clean plan", plan("- Modify: `x.go`"), false},
		{"prose", plan("The goal mentions " + q + "."), false},
		{"commentary on another file", plan("- Modify: `x.md` — documents " + q), false},
		{"commentary on the Files line", plan("**Files:** `x.sh` — see " + q), false},
		{"test line", plan("- Test: " + q), false},
		{"none line", plan("**Files:** none (see " + q + ")"), false},
		{"read bullet", plan("**Files:**", "- Read: "+q), false},
		{"do-not bullet", plan("**Files:**", "- **Do not modify:** "+q), false},
		{"nested under Read", plan("**Files:**", "- Read:", "  - "+q), false},
		{"nested under Test", plan("**Files:**", "- Test:", "  - "+q), false},
		{"bullet after the block", plan("**Files:**", "- `x.sh`", "", "- "+q), false},
		{"checkbox ends the block", plan("**Files:**", "- [ ] "+q, "- "+q), false},
		{"inside a fence", plan(fence, "- Create: "+q, fence), false},

		{"empty body", "", false},
		{"no plan section", "- Create: " + q, false},
		{"above the plan", "- Create: " + q + "\n" + plan("- Modify: `x.go`"), false},
		{"after the Spec heading", plan("- Modify: `x.go`", "", "## Spec", "- Create: "+q), false},
		{"plan's own h2 keeps the section open", plan("## Global Constraints", "- Create: "+q), true},
		{"heading that only starts like Spec", plan("## Spec coverage", "- Create: "+q), true},
		{"h3 plan heading", "### Implementation Plan\n- Create: " + q, true},
		{"lower-case suffixed heading", "## implementation plan (revised)\n- Create: " + q, true},
		{"CRLF body after a fence", strings.ReplaceAll(plan(fence, "x", fence, "- Create: "+q), "\n", "\r\n"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := PlanWritesWorkflows(c.body); got != c.want {
				t.Errorf("PlanWritesWorkflows = %v, want %v\n%s", got, c.want, c.body)
			}
		})
	}
}
```

- [ ] **Step 2: Run it and see it fail**

Run: `go test ./internal/dispatch -run TestPlanWritesWorkflows`
Expected: build failure, `undefined: PlanWritesWorkflows`

- [ ] **Step 3: Implement the scanner**

This is a port of `plan_section` and `plan_workflow_paths` in agent-workflow's `scripts/lib/plan-workflows.sh`. The rule order in `scan` and `bullet` matters, so it is given in full:

```go
package dispatch

import (
	"regexp"
	"strings"
)

// The patterns below port plan_section and plan_workflow_paths from
// agent-workflow's scripts/lib/plan-workflows.sh, which /gh:implement stops on.
// Keep the two in step: a plan only one of them flags is dispatched by one door
// and refused at the other.
var (
	fenceLineRE = regexp.MustCompile("^[ \t]*(`{3,}|~{3,})(.*)$")
	// planOpenRE accepts every heading level Eligible does (planHeadingRE), not
	// just h2 like the script: otherwise an h3 plan is eligible and unscanned.
	planOpenRE  = regexp.MustCompile(`(?i)^#{2,6}\s*implementation plan`)
	planCloseRE = regexp.MustCompile(`^## (?:Acceptance Criteria|Assumptions|Consequences|Spec|Spec & Implementation Plan)\s*$`)

	fileLabelRE      = regexp.MustCompile(`^\s*[-*]?\s*\**(?:Create|Modify|Edit|Delete|Rename|Test)\**:`)
	qualifiedLabelRE = regexp.MustCompile(`^\**(?:Create|Modify|Edit|Delete|Rename|Test) \([^)]*\)\**:`)
	testLabelRE      = regexp.MustCompile(`^\**Test`)
	untouchedLabelRE = regexp.MustCompile(`^\**(?:Read|Do not )[^:]*:`)
	filesLabelRE     = regexp.MustCompile(`(?i)^\**files(?: \([^)]*\))?\**:`)
	labelRE          = regexp.MustCompile(`^[^:]*:\**\s*`)
	bulletRE         = regexp.MustCompile(`^\s*[-*]\s+`)
	checkboxRE       = regexp.MustCompile(`^\s*[-*]\s+\[[ xX]\]`)
	pathItemRE       = regexp.MustCompile("^(?:\\**`|[A-Za-z0-9_.*/-]+(?:\\s+(?:—|–|--)\\s.*)?$)")

	commentaryRE   = regexp.MustCompile(`\s(?:—|–|--)\s.*$`)
	codeSpanRE     = regexp.MustCompile("`[^`]+`")
	workflowPathRE = regexp.MustCompile(`\.github/workflows/[A-Za-z0-9._*/-]+`)
)

// PlanWritesWorkflows reports whether the implementation plan in an issue body
// creates, edits or deletes a file under .github/workflows/. Only file-list
// entries count; a path in prose, a code block or a Test: entry is not a write.
func PlanWritesWorkflows(body string) bool {
	s := fileEntryScanner{hiddenBelow: -1}
	for _, line := range planLines(body) {
		s.scan(line)
	}
	return s.found
}

// planLines returns the unfenced lines of the body's plan section. Only a
// heading /enrich writes around the plan closes it: the plan has h2 sections of
// its own.
func planLines(body string) []string {
	var out []string
	inPlan := false
	for _, line := range unfencedLines(body) {
		switch {
		case planOpenRE.MatchString(line):
			inPlan = true
		case planCloseRE.MatchString(line):
			inPlan = false
		}
		if inPlan {
			out = append(out, line)
		}
	}
	return out
}

// unfencedLines drops fenced code blocks. A fence closes only on the same
// character, at least as long as its opener and with nothing after it.
func unfencedLines(text string) []string {
	var out []string
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		m := fenceLineRE.FindStringSubmatch(line)
		switch {
		case m == nil && fence == "":
			out = append(out, line)
		case m == nil:
		case fence == "":
			fence = m[1]
		case m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(m[2]) == "":
			fence = ""
		}
	}
	return out
}

// fileEntryScanner walks a plan's lines and records whether a file-list entry
// writes a workflow file.
type fileEntryScanner struct {
	inFiles bool // under a **Files:** line
	listed  bool // that block already has an entry, so a blank line ends it
	// hiddenBelow is the indent of a Test:/Read:/Do not label; deeper bullets
	// belong to it and are not writes. -1 when there is none.
	hiddenBelow int
	found       bool
}

func (s *fileEntryScanner) scan(line string) {
	switch {
	case fileLabelRE.MatchString(line):
		s.listed = true
		s.labelled(line, strings.TrimLeft(bulletRE.ReplaceAllString(line, ""), " \t"))
	case filesLabelRE.MatchString(line):
		s.openFiles(labelRE.ReplaceAllString(line, ""))
	case !s.inFiles:
	case strings.TrimSpace(line) == "":
		s.inFiles = !s.listed
	case checkboxRE.MatchString(line):
		s.inFiles = false
	case bulletRE.MatchString(line):
		s.bullet(line)
	default:
		s.inFiles = indentOf(line) > 0
	}
}

func (s *fileEntryScanner) openFiles(rest string) {
	s.inFiles, s.listed, s.hiddenBelow = true, rest != "", -1
	if !strings.HasPrefix(strings.ToLower(rest), "none") {
		s.entry(rest)
	}
}

func (s *fileEntryScanner) labelled(line, text string) {
	if testLabelRE.MatchString(text) {
		s.hiddenBelow = indentOf(line)
		return
	}
	s.hiddenBelow = -1
	s.entry(labelRE.ReplaceAllString(text, ""))
}

func (s *fileEntryScanner) bullet(line string) {
	s.listed = true
	if s.hiddenBelow >= 0 && indentOf(line) > s.hiddenBelow {
		return
	}
	s.hiddenBelow = -1
	item := bulletRE.ReplaceAllString(line, "")
	switch {
	case qualifiedLabelRE.MatchString(item):
		s.labelled(line, item)
	case untouchedLabelRE.MatchString(item):
		s.hiddenBelow = indentOf(line)
	case pathItemRE.MatchString(item):
		s.entry(item)
	}
}

// entry reads one file entry. Without backticks the whole text counts: missing
// a real write is the unsafe direction.
func (s *fileEntryScanner) entry(text string) {
	text = commentaryRE.ReplaceAllString(text, "")
	if strings.Contains(text, "`") {
		text = strings.Join(codeSpanRE.FindAllString(text, -1), " ")
	}
	s.found = s.found || workflowPathRE.MatchString(text)
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }
```

- [ ] **Step 4: Run it and see it pass**

Run: `go test -race ./internal/dispatch`
Expected: `ok`

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/workflow_plan.go internal/dispatch/workflow_plan_test.go
git commit -m "feat(dispatch): detect plans that write workflow files"
```

### Task 2: Hold such candidates in Evaluate

**Files:** `internal/dispatch/workflow_hold.go`, `internal/dispatch/workflow_hold_test.go`, `internal/dispatch/evaluate.go`

**Interfaces:**
- Consumes: `PlanWritesWorkflows(body string) bool`
- Produces, all in package `dispatch`:
  - `const ReasonWorkflowPlan = "plan edits workflow files"` and `const ReasonAgentYAMLUnreadable = "agent.yml unreadable"`
  - `type WorkflowPush int` with `WorkflowPushDenied` (zero value), `WorkflowPushAllowed`, `WorkflowPushUnreadable`
  - `type WorkflowPushState map[string]WorkflowPush`, keyed by `RepoKey`
  - `func HoldWorkflowPlans(cs []Candidate, push WorkflowPushState) ([]Candidate, []Decision)`
  - field `WorkflowPush WorkflowPushState` on `TickInput`

- [ ] **Step 1: Write the failing tests**

`evalRepo`, `nightOnlyConfig` and `tickAt` already exist in `evaluate_test.go`. `evalRepo` returns issues #1 and #2 in `freaxnx01/bridge`, and the default `per_repo` is 1.

```go
package dispatch

import (
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

const workflowPlanBody = "desc\n## Implementation Plan\n- Create: `.github/workflows/a.yml`"

// workflowTick is evalRepo with #1's plan writing a workflow file.
func workflowTick(push WorkflowPushState) TickInput {
	repos := evalRepo()
	repos[0].Issues[0].Body = workflowPlanBody
	return TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNow, WorkflowPush: push}
}

func decisionsByIssue(t *testing.T, ds []Decision) map[int]Decision {
	t.Helper()
	out := map[int]Decision{}
	for _, d := range ds {
		if _, dup := out[d.Candidate.Issue.Number]; dup {
			t.Errorf("#%d has two decisions", d.Candidate.Issue.Number)
		}
		out[d.Candidate.Issue.Number] = d
	}
	return out
}

func TestEvaluate_WorkflowPlan_ByPushState(t *testing.T) {
	key := RepoKey("freaxnx01", "bridge")
	cases := []struct {
		name   string
		push   WorkflowPushState
		reason string // "" = #1 dispatches and takes the only slot
	}{
		{"no reading means denied", nil, "plan edits workflow files"},
		{"denied", WorkflowPushState{key: WorkflowPushDenied}, "plan edits workflow files"},
		{"unreadable", WorkflowPushState{key: WorkflowPushUnreadable}, "agent.yml unreadable"},
		{"allowed", WorkflowPushState{key: WorkflowPushAllowed}, ""},
		{"another owner's opt-in", WorkflowPushState{"bob/bridge": WorkflowPushAllowed}, "plan edits workflow files"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := decisionsByIssue(t, Evaluate(workflowTick(c.push)).Decisions)
			held := c.reason != ""
			if ds[1].Dispatch == held || ds[1].Reason != c.reason {
				t.Errorf("#1 = dispatch %v, reason %q; want reason %q", ds[1].Dispatch, ds[1].Reason, c.reason)
			}
			// A held #1 leaves the repo's one slot to #2.
			if ds[2].Dispatch != held {
				t.Errorf("#2 dispatch = %v, want %v (%s)", ds[2].Dispatch, held, ds[2].Reason)
			}
			if held && ds[1].Candidate.Lane.Name != DefaultLane().Name {
				t.Errorf("held decision has no lane: %+v", ds[1].Candidate.Lane)
			}
		})
	}
}

func TestEvaluate_WorkflowPlan_AttemptCapOff_StillHeld(t *testing.T) {
	in := workflowTick(nil)
	in.Config.Limits.MaxAttempts = 0
	if d := decisionsByIssue(t, Evaluate(in).Decisions)[1]; d.Dispatch || d.Reason != ReasonWorkflowPlan {
		t.Errorf("#1 = %+v", d)
	}
}

func TestEvaluate_WorkflowPlanRetry_Held(t *testing.T) {
	for _, retryOnly := range []bool{false, true} {
		in := TickInput{Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNow, RetryOnly: retryOnly,
			Retries: []Candidate{{Owner: "freaxnx01", Repo: "bridge", Retry: true, RetryReason: "x",
				Issue: forge.Issue{Number: 7, Body: workflowPlanBody}}}}
		d := decisionsByIssue(t, Evaluate(in).Decisions)[7]
		if d.Dispatch || d.Reason != ReasonWorkflowPlan || !d.Candidate.Retry {
			t.Errorf("retryOnly=%v: %+v", retryOnly, d)
		}
	}
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/dispatch -run WorkflowPlan`
Expected: build failure, `undefined: WorkflowPushState`

- [ ] **Step 3: Implement**

In `workflow_hold.go`, declare the names from the Interfaces block with doc comments. `HoldWorkflowPlans` returns fresh slices and never writes through `cs`. A candidate whose plan writes no workflow file, or whose repo is `WorkflowPushAllowed`, is kept; the others become `Decision{Candidate: c, Reason: …}`.

In `evaluate.go`, add the `WorkflowPush` field to `TickInput` below `Gate`; its comment says a missing repo counts as denied. Then replace `orderedCandidates`, and extend its doc comment and the "attempt-cap skips" comment in `Evaluate` to name the workflow holds:

```go
func orderedCandidates(in TickInput) ([]Candidate, []Decision) {
	retries, heldRetries := HoldWorkflowPlans(in.Retries, in.WorkflowPush)
	AssignLanes(retries, in.Config.Lanes, in.Gate)
	ordered := Order(retries, in.Config.RepoPriority)
	if in.RetryOnly {
		return ordered, heldRetries
	}
	fresh, capped := ApplyAttemptCap(CollectCandidates(in.Repos), in.Repos,
		in.Config.Limits.MaxAttempts, in.Config.PipelineBots)
	fresh, heldFresh := HoldWorkflowPlans(fresh, in.WorkflowPush)
	AssignLanes(fresh, in.Config.Lanes, in.Gate)
	return append(ordered, Order(fresh, in.Config.RepoPriority)...),
		slices.Concat(heldRetries, capped, heldFresh)
}
```

- [ ] **Step 4: Run the package tests**

Run: `go test -race ./internal/dispatch`
Expected: `ok`, with no existing test changed

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/workflow_hold.go internal/dispatch/workflow_hold_test.go internal/dispatch/evaluate.go
git commit -m "feat(dispatch): hold candidates whose plan edits workflow files"
```

### Task 3: Read the opt-in from agent.yml

**Files:** `internal/dispatchrun/workflow_push.go`, `internal/dispatchrun/workflow_push_test.go`

**Interfaces:**
- Consumes: `dispatch.PlanWritesWorkflows`, `dispatch.WorkflowPushState` and its three values, `dispatch.RepoKey`, and the existing `GateFetcher` (`func(ctx, owner, repo string) (content []byte, found bool, err error)`)
- Produces: `func ResolveWorkflowPush(ctx context.Context, cands []dispatch.Candidate, fetch GateFetcher) dispatch.WorkflowPushState`

- [ ] **Step 1: Write the failing tests**

```go
package dispatchrun

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
)

func TestAgentYAMLAllowsWorkflowPush_Table(t *testing.T) {
	const (
		implement = "    uses: freaxnx01/agent-workflow/.github/workflows/agent-implement.yml@v2"
		legacy    = "    uses: freaxnx01/agent-workflow/.github/workflows/claude-implement.yml@v1"
		local     = "    uses: ./.github/workflows/agent-implement.yml"
		chain     = "    uses: freaxnx01/agent-workflow/.github/workflows/chain-dispatch.yml@v2"
		optIn     = "      app-token-workflows-write: true"
	)
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"implement job opts in", []string{"jobs:", "  claude:  # x", implement, "    with:", optIn, "  other:", chain}, true},
		{"legacy workflow name", []string{"jobs:", "  claude:", legacy, "    with:", optIn}, true},
		{"local workflow", []string{"jobs:", "  claude:", local, "    with:", optIn}, true},
		{"trailing comment", []string{"jobs:", "  claude:", implement, "    with:", optIn + " # ok"}, true},
		{"no implement job", []string{"jobs:", "  x:", "    with:", optIn}, true},
		{"another job opts in", []string{"jobs:", "  claude:", implement, "  other:", chain, "    with:", optIn}, false},
		{"false", []string{"jobs:", "  claude:", implement, "    with:", "      app-token-workflows-write: false"}, false},
		{"commented out", []string{"jobs:", "  claude:", implement, "    with:", "      # app-token-workflows-write: true"}, false},
		{"input missing", []string{"jobs:", "  claude:", implement}, false},
		{"outside jobs", []string{"env:", optIn, "jobs:", "  claude:", implement}, false},
		{"empty", nil, false},
	}
	for _, c := range cases {
		for _, eol := range []string{"\n", "\r\n"} {
			if got := agentYAMLAllowsWorkflowPush([]byte(strings.Join(c.lines, eol))); got != c.want {
				t.Errorf("%s (eol %q): got %v, want %v", c.name, eol, got, c.want)
			}
		}
	}
}

func TestResolveWorkflowPush_ReadsOnlyAffectedReposOnce(t *testing.T) {
	cand := func(repo string, number int, entry string) dispatch.Candidate {
		return dispatch.Candidate{Owner: "alice", Repo: repo, Issue: forge.Issue{Number: number,
			Body: "## Implementation Plan\n- Modify: `" + entry + "`"}}
	}
	const wf = ".github/workflows/a.yml"
	calls := map[string]int{}
	fetch := func(_ context.Context, owner, repo string) ([]byte, bool, error) {
		calls[owner+"/"+repo]++
		switch repo {
		case "open":
			return []byte("jobs:\n  a:\n    with:\n      app-token-workflows-write: true\n"), true, nil
		case "closed":
			return []byte("jobs:\n"), true, nil
		case "absent":
			return nil, false, nil
		}
		return nil, false, errors.New("boom")
	}

	got := ResolveWorkflowPush(context.Background(), []dispatch.Candidate{
		cand("clean", 1, "main.go"),
		cand("open", 2, wf), cand("open", 3, wf),
		cand("closed", 4, wf), cand("absent", 5, wf), cand("broken", 6, wf),
	}, fetch)

	want := dispatch.WorkflowPushState{
		"alice/open":   dispatch.WorkflowPushAllowed,
		"alice/closed": dispatch.WorkflowPushDenied,
		"alice/absent": dispatch.WorkflowPushDenied,
		"alice/broken": dispatch.WorkflowPushUnreadable,
	}
	if !maps.Equal(got, want) {
		t.Errorf("state = %v, want %v", got, want)
	}
	if want := map[string]int{"alice/open": 1, "alice/closed": 1, "alice/absent": 1, "alice/broken": 1}; !maps.Equal(calls, want) {
		t.Errorf("fetches = %v, want %v", calls, want)
	}
}
```

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/dispatchrun -run 'WorkflowPush'`
Expected: build failure, `undefined: agentYAMLAllowsWorkflowPush`

- [ ] **Step 3: Implement**

`ResolveWorkflowPush` walks `cands`, skips a repo it has already answered or a body `PlanWritesWorkflows` rejects, and otherwise fetches. An error gives `WorkflowPushUnreadable` plus a `slog.Warn` with `owner`, `repo` and `error`; not found gives `WorkflowPushDenied`. Its doc comment says why there is no cache: an operator who opts in expects the next tick to see it.

The opt-in reader is scoped to a job, so its algorithm is given:

```go
var (
	implementUsesRE = regexp.MustCompile(`(?m)^\s*uses:\s*\S*(?:agent|claude)-implement\.yml`)
	workflowPushRE  = regexp.MustCompile(`(?m)^\s*app-token-workflows-write:[^\S\n]*true(?:\s|$)`)
)

// agentYAMLAllowsWorkflowPush reports whether the implement job opts into
// pushing workflow files, like agent-workflow's agent_yml_sets_workflows_write.
// Another job's opt-in does not count. When no job names the implement workflow
// the opt-in cannot be attributed, and any one counts.
func agentYAMLAllowsWorkflowPush(b []byte) bool {
	anyImplement, anyOptIn := false, false
	for _, job := range workflowJobs(string(b)) {
		implement, optIn := implementUsesRE.MatchString(job), workflowPushRE.MatchString(job)
		if implement && optIn {
			return true
		}
		anyImplement = anyImplement || implement
		anyOptIn = anyOptIn || optIn
	}
	return anyOptIn && !anyImplement
}

// workflowJobs splits a workflow file into the text of each job, comments
// dropped. It goes by indentation because bridge carries no YAML dependency.
func workflowJobs(content string) []string {
	var jobs []string
	inJobs, jobIndent := false, -1
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case indent == 0:
			inJobs, jobIndent = strings.HasPrefix(line, "jobs:"), -1
		case !inJobs:
		case jobIndent < 0 || indent == jobIndent:
			jobIndent = indent
			jobs = append(jobs, "")
		default:
			jobs[len(jobs)-1] += line + "\n"
		}
	}
	return jobs
}
```

- [ ] **Step 4: Run the package tests**

Run: `go test -race ./internal/dispatchrun`
Expected: `ok`

- [ ] **Step 5: Commit**

```bash
git add internal/dispatchrun/workflow_push.go internal/dispatchrun/workflow_push_test.go
git commit -m "feat(dispatch): read the workflow-push opt-in from agent.yml"
```

### Task 4: Wire the tick and the preview, and document it

**Files:** `cmd/bridge/lane_gate.go`, `cmd/bridge/dispatch.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/dispatch_retry_test.go`, `cmd/bridge/workflow_push_test.go`, `docs/dispatch.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `dispatchrun.ResolveWorkflowPush`, `dispatch.CollectCandidates`, `TickInput.WorkflowPush`, and the existing `fetchAgentWorkflowWith(clients)`
- Produces: `func resolveWorkflowPush(ctx context.Context, clients *dispatchClients, repos []dispatch.RepoInput, retries []dispatch.Candidate) dispatch.WorkflowPushState` in `lane_gate.go`

- [ ] **Step 1: Let the fake GitHub server serve agent.yml**

In `dispatch_retry_test.go`, add two fields to `retryFixture`:

```go
	agentYAML       string // served as agent.yml when agentYAMLStatus is 200
	agentYAMLStatus int    // 0: the tick must not read agent.yml at all
```

Add this case to the switch in `newRetryGithub`, above `default` (and import `encoding/base64`). With status 0 the request still falls through to `unexpected request`, so every existing test also proves that a clean plan costs no read:

```go
		case f.agentYAMLStatus != 0 && call == "GET /repos/freaxnx01/bridge/contents/.github/workflows/agent.yml":
			w.WriteHeader(f.agentYAMLStatus)
			json.NewEncoder(w).Encode(map[string]string{
				"content": base64.StdEncoding.EncodeToString([]byte(f.agentYAML))})
```

- [ ] **Step 2: Write the failing tests in `workflow_push_test.go`**

```go
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

const (
	workflowPlanBody = "desc\n## Implementation Plan\n- Create: `.github/workflows/a.yml`"
	optedInYAML      = "jobs:\n  claude:\n    uses: x/.github/workflows/agent-implement.yml@v2\n" +
		"    with:\n      app-token-workflows-write: true\n"
)

// workflowIssueJSON is #43 with a plan that writes a workflow file.
func workflowIssueJSON(t *testing.T, labels ...string) string {
	t.Helper()
	ls := []map[string]string{}
	for _, l := range labels {
		ls = append(ls, map[string]string{"name": l})
	}
	raw, err := json.Marshal(map[string]any{
		"number": 43, "title": "T", "body": workflowPlanBody, "html_url": "u43", "labels": ls,
		"updated_at": "2026-07-01T00:00:00Z", "created_at": "2026-05-01T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// #43 is older than the clean #41, so it leads the order in a repo with one slot.
func TestRunDispatch_WorkflowPlan_ByAgentYAML(t *testing.T) {
	const label41 = "POST /repos/freaxnx01/bridge/issues/41/labels"
	const label43 = "POST /repos/freaxnx01/bridge/issues/43/labels"
	cases := []struct {
		name      string
		yaml      string
		status    int
		reason    string // #43's skip reason, "" when it dispatches
		wantCall  string
		neverCall string
	}{
		{"not opted in", "jobs:\n", http.StatusOK, "plan edits workflow files", label41, label43},
		{"no agent.yml", "", http.StatusNotFound, "plan edits workflow files", label41, label43},
		{"unreadable", "", http.StatusInternalServerError, "agent.yml unreadable", label41, label43},
		{"opted in", optedInYAML, http.StatusOK, "", label43, label41},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{
				issues:    "[" + workflowIssueJSON(t, "bug") + "," + eligibleIssueJSON + "]",
				agentYAML: c.yaml, agentYAMLStatus: c.status,
			})
			retryTickEnv(t, srv)

			out, err := runRetryTick(t)
			if err != nil {
				t.Fatalf("runDispatch: %v", err)
			}
			calls, _ := log.snapshot()
			if !slices.Contains(calls, c.wantCall) || slices.Contains(calls, c.neverCall) {
				t.Errorf("writes = %v, want %s and not %s", calls, c.wantCall, c.neverCall)
			}
			d := decisionFor(t, onlyRecord(t), 43)
			if d.Reason != c.reason {
				t.Errorf("journal reason = %q, want %q", d.Reason, c.reason)
			}
			if c.reason != "" && (d.Decision != dispatch.DecisionSkipped || !strings.Contains(out, "SKIP ("+c.reason+")")) {
				t.Errorf("decision = %q, output:\n%s", d.Decision, out)
			}
		})
	}
}

func TestRunDispatch_WorkflowPlanDryRun_ShowsSkip(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{
		issues: "[" + workflowIssueJSON(t, "bug") + "]", agentYAMLStatus: http.StatusNotFound,
	})
	retryTickEnv(t, srv)
	setDispatchFlags(t, false, true)

	out, err := runRetryTick(t)
	if err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if !strings.Contains(out, "SKIP (plan edits workflow files)") {
		t.Errorf("output:\n%s", out)
	}
	if calls, _ := log.snapshot(); len(calls) != 0 {
		t.Errorf("dry-run wrote: %v", calls)
	}
}

func TestRunDispatch_WorkflowPlanRetry_NoLabelSwap(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{
		issues:          "[" + workflowIssueJSON(t, "ai-implement", "ai:failed") + "]",
		agentYAMLStatus: http.StatusNotFound,
	})
	retryTickEnv(t, srv)

	out, err := runRetryTick(t)
	if err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if !strings.Contains(out, "SKIP retry (plan edits workflow files)") {
		t.Errorf("output:\n%s", out)
	}
	if calls, _ := log.snapshot(); len(calls) != 0 {
		t.Errorf("a held retry wrote: %v", calls)
	}
}

// Denied is the zero value, so only the opted-in cases below prove that the
// state reaches Evaluate at all.
func TestRunDispatch_WorkflowPlanRetry_OptedIn_Redispatches(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{
		issues:    "[" + workflowIssueJSON(t, "ai-implement", "ai:failed") + "]",
		agentYAML: optedInYAML, agentYAMLStatus: http.StatusOK,
	})
	retryTickEnv(t, srv)

	out, err := runRetryTick(t)
	if err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if strings.Contains(out, "SKIP retry") || !strings.Contains(out, "retry: rate_limit, retries exhausted") {
		t.Errorf("output:\n%s", out)
	}
	if calls, _ := log.snapshot(); len(calls) == 0 {
		t.Error("an opted-in retry must swap its labels")
	}
}

func TestNewPreviewTick_WorkflowPlan_AgreesWithTheTick(t *testing.T) {
	for _, optedIn := range []bool{false, true} {
		t.Run(fmt.Sprintf("optedIn=%v", optedIn), func(t *testing.T) {
			weeklyEnv(t, "0.80", 20)
			writeDispatchEnv(t, "GH_TOKEN=\"tok-alice\"\n")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !optedIn || r.URL.Path != "/repos/alice/a/contents/.github/workflows/agent.yml" {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(map[string]string{
					"content": base64.StdEncoding.EncodeToString([]byte(optedInYAML))})
			}))
			t.Cleanup(srv.Close)
			t.Setenv("BRIDGE_GITHUB_API", srv.URL)
			repo := eligibleRepo("alice", "a", 1)
			repo.Issues[0].Body = workflowPlanBody

			tick, err := newPreviewTick(fetchWeeklyQuota, passthroughLookup)(context.Background(), []dispatch.RepoInput{repo})
			if err != nil {
				t.Fatalf("newPreviewTick: %v", err)
			}
			want := dispatch.ReasonWorkflowPlan
			if optedIn {
				want = ""
			}
			if len(tick.Decisions) != 1 || tick.Decisions[0].Dispatch != optedIn || tick.Decisions[0].Reason != want {
				t.Errorf("decisions = %+v", tick.Decisions)
			}
		})
	}
}
```

- [ ] **Step 3: Run them and see them fail**

Run: `go test ./cmd/bridge -run 'WorkflowPlan'`
Expected: FAIL. The unwired tick already treats every repo as denied, so "unreadable" reports the wrong reason, and the opted-in fresh, retry and preview cases do not dispatch. The other cases already pass through Task 2's fail-closed default.

- [ ] **Step 4: Wire it**

- `lane_gate.go`: `resolveWorkflowPush` passes `dispatch.CollectCandidates(repos)` plus `retries` to `dispatchrun.ResolveWorkflowPush` with `fetchAgentWorkflowWith(clients)`.
- `dispatch.go`, `runTick`: call it right after `collectRetriesForTick` and set `WorkflowPush` in the `TickInput`.
- `pipeline.go`, `newPreviewTick`: call it right after `resolveGate` with `nil` retries and set `WorkflowPush` in the `TickInput`.

- [ ] **Step 5: Document it**

In `docs/dispatch.md`:

- Insert this section after "Attempt cap" and before "Priority":

```markdown
### Plans that edit workflow files

The pipeline's App token cannot push files under `.github/workflows/` unless the repo's `agent.yml` sets `app-token-workflows-write: true` on its implement job (freaxnx01/agent-workflow#469). Without it a run finishes its work and loses it at the push. So a candidate, fresh or from the retry pass, whose `## Implementation Plan` creates, edits, renames or deletes such a file is skipped with reason `plan edits workflow files`. It consumes no `per_repo`, night or lane slot.

Bridge reads the plan by the same rules as `/gh:implement` (agent-workflow's `scripts/lib/plan-workflows.sh`): only the file-list lines and `**Files:**` blocks count, not prose, code blocks or `Test:` entries. The two are separate implementations, so a rule change there has to be ported to `internal/dispatch/workflow_plan.go`.

`agent.yml` is read once per tick, and only for a repo with such a candidate. The answer is not cached, so an opt-in takes effect on the next tick. If the read fails, the candidate is skipped for that tick with reason `agent.yml unreadable`.

Two ways forward: set the input (the App also needs the Workflows permission), or take the workflow files out of the plan and commit them by hand after the merge.
```

- In the "Retry pass" section, add one sentence: a retry whose plan edits workflow files is skipped as described in "Plans that edit workflow files".
- In the journal's **`decision`** table, change the `skipped` row to `a cap, the window, the workflow-file check or the retry pass declined it; "reason" says which`, keeping the row's backticks around `reason`.

In `CHANGELOG.md`, add as the first entry under `[Unreleased]` → `### Fixed`:

```markdown
- `bridge dispatch`: an issue whose plan edits files under `.github/workflows/`
  is skipped with `plan edits workflow files` unless the repo's `agent.yml` sets
  `app-token-workflows-write: true`. The pipeline cannot push such files, so the
  run lost its finished work. The skip uses no slot, covers retries, and shows in
  the journal, `--dry-run` and the cockpit's Ready column. (#555)
```

- [ ] **Step 6: Run everything**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, no findings, every package `ok`

- [ ] **Step 7: Commit**

```bash
git add cmd/bridge docs/dispatch.md CHANGELOG.md
git commit -m "fix(dispatch): skip issues whose plan edits workflow files" -m "Closes #555"
```
