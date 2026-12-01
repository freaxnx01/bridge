# Dispatch Attempt Cap Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` (and the cockpit preview) skip an issue whose prior pipeline attempts reached the cap, with reason `attempt cap N/M`, counting attempts exactly as agent-workflow's `check-attempt-cap.sh` does.

**Architecture:** A pure counter in `internal/dispatch/attempts.go` ports the cap's rule (`## ai-implement run` reports by `github-actions[bot]`, minus non-starts with 0 turns and $0.00). `RepoInput` carries the comment threads of fresh candidates; `Evaluate` drops capped ones into skip decisions before ordering and caps. The CLI tick and the cockpit collector both fill those threads; the retry pass checks the thread it already reads. The cap value is `limits.max_attempts` (default 2), overridable by `BRIDGE_DISPATCH_MAX_ATTEMPTS`; `0` disables.

**Tech Stack:** Go (stdlib `testing`, hand-rolled fakes), Cobra. No new dependency.

**Spec:** [`docs/superpowers/specs/2026-12-01-dispatch-attempt-cap-design.md`](../specs/2026-12-01-dispatch-attempt-cap-design.md)

## Global Constraints

- Use Test-Driven Development for every task: write a failing test first, watch it fail, implement minimally to pass, verify green.
- Mirror `check-attempt-cap.sh`'s counting rule; do not invent a new one. Skip when `count >= max`; `max <= 0` disables the check.
- The skip reason string is exactly `attempt cap <count>/<max>` (e.g. `attempt cap 2/2`, `attempt cap 3/2`). An unreadable thread on a fresh candidate skips with exactly `comments unreadable`.
- Only comments whose `Author` is `github-actions[bot]` count (reuse the existing `pipelineReportAuthor` constant).
- `internal/dispatch` reads no environment variable. The env override lives in `cmd/bridge`.
- `Eligible`'s signature does not change.
- No new forge client method: fetch threads with the existing `GetIssue`.
- Some existing test fixtures change on purpose, because the spec adds comment reads for dispatch-eligible issues:
  - `TestCollector_CollectIssues_CommentsOnlyForWiredGithubCandidates` (`internal/cockpit/collector_test.go`) now expects `o/a#1` as well (Task 6).
  - Every fake GitHub server that `runDispatch` hits and that serves the eligible issue #41 gains two handlers, `GET /repos/freaxnx01/bridge/issues/41` (the issue JSON) and `GET /repos/freaxnx01/bridge/issues/41/comments` (`[]`), placed before its `default:` (Task 4). These are the servers in `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel`, `TestRunDispatchBooksTheRunWhenTheCommentFails` and `TestRunDispatchPersistsStateWhenTheLedgerWriteFails` (`cmd/bridge/dispatch_test.go`), `newJournalGithub` (`cmd/bridge/dispatch_journal_test.go`), and the shared fake server in `cmd/bridge/dispatch_retry_test.go` (serve `eligibleIssueJSON` for the issue path).
  Change nothing else in those tests. If any other existing test fails, fix the implementation, not the test.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green for the touched packages; full `just test` before the PR.

## Review Focus

1. **Rule parity with the pipeline:** non-start needs both `Turns:** 0` and `Cost:** $0…` present; a report missing either field counts as an attempt (the cap fails closed the same way). Pinned in Task 1.
2. **Skips spend no slot:** a capped fresh issue must not consume `per_repo`, the night cap or a lane counter. Pinned in Task 2.
3. **Preview/tick parity:** the cockpit preview must see the same threads the CLI tick reads. Pinned in Tasks 4 and 6.
4. **Retry pass:** a retry at the cap is skipped with no extra API call. Pinned in Task 5.

## Files

- Create: `internal/dispatch/attempts.go`, `internal/dispatch/attempts_test.go`
- Create: `cmd/bridge/dispatch_config.go`, `cmd/bridge/dispatch_config_test.go`
- Modify: `internal/dispatch/types.go` (`Limits.MaxAttempts`)
- Modify: `internal/dispatch/config.go` (default 2), `internal/dispatch/config_test.go`
- Modify: `internal/dispatch/tick.go` (`RepoInput` fields)
- Modify: `internal/dispatch/evaluate.go`, `internal/dispatch/evaluate_test.go`
- Modify: `cmd/bridge/dispatch.go` (config loader, `fetchRepoInputs`, retry call), `cmd/bridge/dispatch_test.go`, `cmd/bridge/dispatch_journal_test.go` (fixture handlers only)
- Modify: `cmd/bridge/pipeline.go` (config loader)
- Modify: `cmd/bridge/dispatch_retry.go`, `cmd/bridge/dispatch_retry_test.go`
- Modify: `internal/cockpit/collector.go`, `internal/cockpit/collector_test.go`
- Modify: `docs/dispatch.md`

---

### Task 1: Attempt counter

**Files:**
- Create: `internal/dispatch/attempts.go`
- Test: `internal/dispatch/attempts_test.go`

**Interfaces:**
- Produces: `IsNonStartReport(body string) bool`, `AttemptCount(comments []forge.Comment) int`, `AttemptCapReason(count, max int) (string, bool)`.

- [ ] **Step 1: Write the failing tests**

```go
package dispatch

import (
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

func report(turns, cost string) string {
	return "## ai-implement run\n\n**Status:** :x: failed\n\n**Duration:** 1m · **Turns:** " + turns + " · **Cost:** $" + cost
}

func TestIsNonStartReport_Table(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"zero turns zero cost", report("0", "0.00"), true},
		{"zero turns, cost", report("0", "0.12"), false},
		{"turns, zero cost", report("5", "0.00"), false},
		{"turns with cap text", report("12 / cap 40", "1.80"), false},
		{"zero turns with cap text", report("0 / cap 40", "0.00"), true},
		{"no turns field", "## ai-implement run\n\n**Cost:** $0.00", false},
		{"no cost field", "## ai-implement run\n\n**Turns:** 0", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsNonStartReport(c.body); got != c.want {
				t.Errorf("IsNonStartReport = %v, want %v", got, c.want)
			}
		})
	}
}

func bot(body string) forge.Comment { return forge.Comment{Author: "github-actions[bot]", Body: body} }

func TestAttemptCount_CountsRealPipelineReportsOnly(t *testing.T) {
	comments := []forge.Comment{
		bot(report("31", "2.40")),                          // attempt
		bot(report("0", "0.00")),                           // non-start
		bot("## ai-implement paused\n\n**Turns:** 3 · **Cost:** $0.10"), // pause: not a run report
		{Author: "someone", Body: report("9", "1.00")},     // untrusted author
		bot("Re-dispatched by `bridge dispatch` (retry: x)."),
		bot(report("44", "3.10") + "\n\n<!-- ai-run: {\"v\":1,\"counts\":true} -->"), // with marker
	}
	if got := AttemptCount(comments); got != 2 {
		t.Errorf("AttemptCount = %d, want 2", got)
	}
}

// agent-workflow#366's two reports (2026-09-18) predate the run marker: the
// count must not depend on it.
func TestAttemptCount_ReportsWithoutMarker_Counted(t *testing.T) {
	comments := []forge.Comment{bot(report("40 / cap 40", "4.02")), bot(report("17", "1.33"))}
	if got := AttemptCount(comments); got != 2 {
		t.Errorf("AttemptCount = %d, want 2", got)
	}
}

func TestAttemptCount_NoComments_Zero(t *testing.T) {
	if got := AttemptCount(nil); got != 0 {
		t.Errorf("AttemptCount(nil) = %d", got)
	}
}

func TestAttemptCapReason_Table(t *testing.T) {
	cases := []struct {
		count, max int
		want       string
		capped     bool
	}{
		{1, 2, "", false},
		{2, 2, "attempt cap 2/2", true},
		{3, 2, "attempt cap 3/2", true},
		{5, 0, "", false},
		{5, -1, "", false},
	}
	for _, c := range cases {
		got, capped := AttemptCapReason(c.count, c.max)
		if got != c.want || capped != c.capped {
			t.Errorf("AttemptCapReason(%d,%d) = (%q,%v), want (%q,%v)", c.count, c.max, got, capped, c.want, c.capped)
		}
	}
}
```

- [ ] **Step 2: Run and watch it fail**

Run: `go test ./internal/dispatch -run 'TestIsNonStartReport|TestAttemptCount|TestAttemptCapReason'`
Expected: build failure, `undefined: IsNonStartReport`.

- [ ] **Step 3: Implement**

```go
package dispatch

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/freaxnx01/bridge/internal/forge"
)

// runReportHeading opens every report check-attempt-cap.sh counts. A paused
// run is headed "## ai-implement paused" and is excluded by construction.
const runReportHeading = "## ai-implement run"

// These mirror the cap's jq `capture` calls; like capture, the first match wins.
var (
	reportTurnsRE = regexp.MustCompile(`Turns:\*\* ([0-9]+)`)
	reportCostRE  = regexp.MustCompile(`Cost:\*\* \$([0-9.]+)`)
)

// IsNonStartReport reports whether a run report states 0 turns AND $0.00: the
// run never reached the agent, so the cap does not count it as an attempt. A
// report missing either field fails closed and counts, exactly as the cap does.
func IsNonStartReport(body string) bool {
	turns := reportTurnsRE.FindStringSubmatch(body)
	cost := reportCostRE.FindStringSubmatch(body)
	if turns == nil || cost == nil {
		return false
	}
	t, terr := strconv.Atoi(turns[1])
	c, cerr := strconv.ParseFloat(cost[1], 64)
	return terr == nil && cerr == nil && t == 0 && c == 0
}

// AttemptCount counts the pipeline's run reports that were real attempts —
// agent-workflow check-attempt-cap.sh's prior_attempts. Only the pipeline's
// own identity counts (ADR-021): bridge may undercount a forged report, which
// costs one wasted tick, but never overcounts, which would stall an issue.
func AttemptCount(comments []forge.Comment) int {
	n := 0
	for _, c := range comments {
		if c.Author != pipelineReportAuthor || !strings.HasPrefix(c.Body, runReportHeading) {
			continue
		}
		if !IsNonStartReport(c.Body) {
			n++
		}
	}
	return n
}

// AttemptCapReason returns the skip reason when count has reached max. A max
// of zero or less disables the cap, like the pipeline's max-attempts: 0.
func AttemptCapReason(count, max int) (string, bool) {
	if max <= 0 || count < max {
		return "", false
	}
	return fmt.Sprintf("attempt cap %d/%d", count, max), true
}
```

- [ ] **Step 4: Run and verify green**

Run: `go test ./internal/dispatch -run 'TestIsNonStartReport|TestAttemptCount|TestAttemptCapReason'`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/attempts.go internal/dispatch/attempts_test.go
git commit -m "feat(dispatch): count pipeline attempts like check-attempt-cap.sh"
```

---

### Task 2: Config value and the fresh-candidate skip in `Evaluate`

**Files:**
- Modify: `internal/dispatch/types.go`, `internal/dispatch/config.go`, `internal/dispatch/tick.go`, `internal/dispatch/evaluate.go`
- Test: `internal/dispatch/config_test.go`, `internal/dispatch/evaluate_test.go`

**Interfaces:**
- Consumes: `AttemptCount`, `AttemptCapReason` (Task 1).
- Produces: `Limits.MaxAttempts int` (`json:"max_attempts"`, default 2); `RepoInput.Comments map[int][]forge.Comment`, `RepoInput.CommentErrs map[int]string`; `ApplyAttemptCap(cs []Candidate, repos []RepoInput, max int) ([]Candidate, []Decision)`.

- [ ] **Step 1: Write the failing tests**

Append to `internal/dispatch/config_test.go`:

```go
func TestLoadConfig_MaxAttempts_DefaultsToTwo(t *testing.T) {
	c, err := LoadConfig(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Limits.MaxAttempts != 2 {
		t.Errorf("MaxAttempts = %d, want 2", c.Limits.MaxAttempts)
	}
}

func TestLoadConfig_MaxAttemptsAbsentKey_KeepsDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dispatch.json")
	os.WriteFile(path, []byte(`{"limits":{"per_repo":2}}`), 0o600)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Limits.MaxAttempts != 2 {
		t.Errorf("MaxAttempts = %d, want 2", c.Limits.MaxAttempts)
	}
}

func TestLoadConfig_MaxAttemptsZero_Disables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dispatch.json")
	os.WriteFile(path, []byte(`{"limits":{"max_attempts":0}}`), 0o600)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Limits.MaxAttempts != 0 {
		t.Errorf("MaxAttempts = %d, want 0", c.Limits.MaxAttempts)
	}
}
```

Append to `internal/dispatch/evaluate_test.go`:

```go
func attemptReport(turns string) forge.Comment {
	return forge.Comment{Author: "github-actions[bot]",
		Body: "## ai-implement run\n\n**Turns:** " + turns + " · **Cost:** $1.20"}
}

func decisionFor(t *testing.T, tick Tick, number int) Decision {
	t.Helper()
	for _, d := range tick.Decisions {
		if d.Candidate.Issue.Number == number {
			return d
		}
	}
	t.Fatalf("no decision for #%d in %+v", number, tick.Decisions)
	return Decision{}
}

func TestEvaluate_FreshIssueAtAttemptCap_SkippedWithoutSpendingSlot(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Dispatch || d.Reason != "attempt cap 2/2" {
		t.Errorf("#1 = %+v, want skip with attempt cap 2/2", d)
	}
	// per_repo is 1: #2 dispatches only if the capped #1 took no slot.
	if d := decisionFor(t, tick, 2); !d.Dispatch {
		t.Errorf("#2 = %+v, want dispatch", d)
	}
}

func TestEvaluate_FreshIssueBelowCap_Dispatches(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); !d.Dispatch {
		t.Errorf("#1 = %+v, want dispatch", d)
	}
}

func TestEvaluate_FreshIssueCommentsUnreadable_Skipped(t *testing.T) {
	repos := evalRepo()
	repos[0].CommentErrs = map[int]string{1: "boom"}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Dispatch || d.Reason != "comments unreadable" {
		t.Errorf("#1 = %+v, want skip with comments unreadable", d)
	}
}

func TestEvaluate_MaxAttemptsZero_IgnoresCap(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}
	cfg := nightOnlyConfig()
	cfg.Limits.MaxAttempts = 0

	tick := Evaluate(TickInput{Repos: repos, Config: cfg, Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); !d.Dispatch {
		t.Errorf("#1 = %+v, want dispatch with the cap off", d)
	}
}

func TestEvaluate_CappedSkip_HasLaneResolved(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Candidate.Lane.Name != "default" {
		t.Errorf("lane = %q, want default", d.Candidate.Lane.Name)
	}
}
```

- [ ] **Step 2: Run and watch it fail**

Run: `go test ./internal/dispatch -run 'TestLoadConfig_MaxAttempts|TestEvaluate_FreshIssue|TestEvaluate_MaxAttemptsZero|TestEvaluate_CappedSkip'`
Expected: build failure (`c.Limits.MaxAttempts undefined`, `repos[0].Comments undefined`).

- [ ] **Step 3: Implement**

`internal/dispatch/types.go`, in `Limits`:

```go
	// MaxAttempts mirrors agent-workflow's MAX_ATTEMPTS: an issue whose prior
	// pipeline attempts reach it is skipped rather than dispatched into a
	// certain park. Zero disables the check.
	MaxAttempts int `json:"max_attempts"`
```

`internal/dispatch/config.go`, in `DefaultConfig`'s `Limits`: `MaxAttempts: 2,`.

`internal/dispatch/tick.go`, in `RepoInput`:

```go
	// Comments are the threads of the repo's dispatch-eligible issues, keyed
	// by issue number, and CommentErrs the reads that failed. The attempt cap
	// counts from them; a missing entry counts as no prior attempt.
	Comments    map[int][]forge.Comment
	CommentErrs map[int]string
```

`internal/dispatch/attempts.go`, append:

```go
// ApplyAttemptCap splits fresh candidates into those still dispatchable and
// skip decisions for the ones whose prior attempts reached max. An unreadable
// thread skips the issue for this tick rather than guessing it is under the cap.
func ApplyAttemptCap(cs []Candidate, repos []RepoInput, max int) ([]Candidate, []Decision) {
	if max <= 0 {
		return cs, nil
	}
	byRepo := make(map[string]RepoInput, len(repos))
	for _, r := range repos {
		byRepo[r.Owner+"/"+r.Name] = r
	}
	var keep []Candidate
	var skips []Decision
	for _, c := range cs {
		if reason, skip := attemptSkip(byRepo[c.Owner+"/"+c.Repo], c.Issue.Number, max); skip {
			skips = append(skips, Decision{Candidate: c, Reason: reason})
			continue
		}
		keep = append(keep, c)
	}
	return keep, skips
}

func attemptSkip(r RepoInput, number, max int) (string, bool) {
	if _, failed := r.CommentErrs[number]; failed {
		return "comments unreadable", true
	}
	return AttemptCapReason(AttemptCount(r.Comments[number]), max)
}
```

`internal/dispatch/evaluate.go`:

- `orderedCandidates` returns the cap skips too:

```go
func orderedCandidates(in TickInput) ([]Candidate, []Decision) {
	retries := slices.Clone(in.Retries)
	AssignLanes(retries, in.Config.Lanes, in.Gate)
	ordered := Order(retries, in.Config.RepoPriority)
	if in.RetryOnly {
		return ordered, nil
	}
	fresh, capped := ApplyAttemptCap(CollectCandidates(in.Repos), in.Repos, in.Config.Limits.MaxAttempts)
	AssignLanes(fresh, in.Config.Lanes, in.Gate)
	return append(ordered, Order(fresh, in.Config.RepoPriority)...), capped
}
```

- In `Evaluate`: `ordered, capped := orderedCandidates(in)` and replace the retry-skip append with
  `decisions = append(decisions, lanedSkips(in, capped)...)`.
- `lanedSkips` resolves lanes over the retry skips followed by the cap skips:

```go
func lanedSkips(in TickInput, capped []Decision) []Decision {
	out := append(slices.Clone(in.RetrySkips), capped...)
	for i := range out {
		out[i].Candidate.Lane, out[i].Candidate.LaneReason =
			ResolveLane(in.Config.Lanes, out[i].Candidate.Repo, in.Gate)
	}
	return out
}
```

Update the comment above the append in `Evaluate` to say the attempt-cap skips, like the retry skips, never reached `ApplyCaps`.

- [ ] **Step 4: Run and verify green**

Run: `go test -race ./internal/dispatch`
Expected: PASS, including every pre-existing test.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch
git commit -m "feat(dispatch): skip fresh candidates at the pipeline attempt cap"
```

---

### Task 3: `BRIDGE_DISPATCH_MAX_ATTEMPTS` override

**Files:**
- Create: `cmd/bridge/dispatch_config.go`
- Test: `cmd/bridge/dispatch_config_test.go`
- Modify: `cmd/bridge/dispatch.go` (`runDispatch`, `runDispatchStatus`), `cmd/bridge/pipeline.go` (`previewTick`)

**Interfaces:**
- Consumes: `Limits.MaxAttempts` (Task 2).
- Produces: `applyDispatchEnv(cfg dispatch.Config, getenv func(string) string) (dispatch.Config, error)`, `loadDispatchConfig() (dispatch.Config, error)`.

- [ ] **Step 1: Write the failing tests**

```go
package main

import (
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestApplyDispatchEnv_Unset_KeepsConfig(t *testing.T) {
	cfg, err := applyDispatchEnv(dispatch.DefaultConfig(), envOf(nil))
	if err != nil || cfg.Limits.MaxAttempts != 2 {
		t.Errorf("got (%d, %v), want (2, nil)", cfg.Limits.MaxAttempts, err)
	}
}

func TestApplyDispatchEnv_Set_Overrides(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want int
	}{{"3", 3}, {"0", 0}, {" 4 ", 4}} {
		cfg, err := applyDispatchEnv(dispatch.DefaultConfig(),
			envOf(map[string]string{"BRIDGE_DISPATCH_MAX_ATTEMPTS": tc.val}))
		if err != nil || cfg.Limits.MaxAttempts != tc.want {
			t.Errorf("%q: got (%d, %v), want (%d, nil)", tc.val, cfg.Limits.MaxAttempts, err, tc.want)
		}
	}
}

func TestApplyDispatchEnv_Invalid_Errors(t *testing.T) {
	for _, val := range []string{"two", "-1", "1.5"} {
		_, err := applyDispatchEnv(dispatch.DefaultConfig(),
			envOf(map[string]string{"BRIDGE_DISPATCH_MAX_ATTEMPTS": val}))
		if err == nil || !strings.Contains(err.Error(), "BRIDGE_DISPATCH_MAX_ATTEMPTS") {
			t.Errorf("%q: err = %v, want one naming the variable", val, err)
		}
	}
}

func TestLoadDispatchConfig_EnvOverridesFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_DISPATCH_MAX_ATTEMPTS", "5")
	cfg, err := loadDispatchConfig()
	if err != nil || cfg.Limits.MaxAttempts != 5 {
		t.Errorf("got (%d, %v), want (5, nil)", cfg.Limits.MaxAttempts, err)
	}
}
```

- [ ] **Step 2: Run and watch it fail**

Run: `go test ./cmd/bridge -run 'TestApplyDispatchEnv|TestLoadDispatchConfig'`
Expected: build failure, `undefined: applyDispatchEnv`.

- [ ] **Step 3: Implement**

```go
package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

// envMaxAttempts overrides limits.max_attempts, for a fleet whose pipeline
// runs with a MAX_ATTEMPTS other than agent-workflow's default.
const envMaxAttempts = "BRIDGE_DISPATCH_MAX_ATTEMPTS"

// loadDispatchConfig is the single place the dispatcher's config is read:
// the file over the defaults, then the environment over the file.
func loadDispatchConfig() (dispatch.Config, error) {
	cfg, err := dispatch.LoadConfig(dispatchConfigPath())
	if err != nil {
		return cfg, err
	}
	return applyDispatchEnv(cfg, os.Getenv)
}

// applyDispatchEnv applies the dispatcher's environment overrides. A value
// that is set but not a non-negative integer is an error, never ignored.
func applyDispatchEnv(cfg dispatch.Config, getenv func(string) string) (dispatch.Config, error) {
	raw := strings.TrimSpace(getenv(envMaxAttempts))
	if raw == "" {
		return cfg, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return cfg, fmt.Errorf("%s=%q: want a non-negative integer", envMaxAttempts, raw)
	}
	cfg.Limits.MaxAttempts = n
	return cfg, nil
}
```

Replace `dispatch.LoadConfig(dispatchConfigPath())` with `loadDispatchConfig()` in `runDispatch` (`cmd/bridge/dispatch.go`), `runDispatchStatus` (`cmd/bridge/dispatch.go`) and `previewTick` (`cmd/bridge/pipeline.go`; keep its `"dispatch config: %w"` wrap).

- [ ] **Step 4: Run and verify green**

Run: `go test -race ./cmd/bridge -run 'TestApplyDispatchEnv|TestLoadDispatchConfig|TestRunDispatch'`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/dispatch_config.go cmd/bridge/dispatch_config_test.go cmd/bridge/dispatch.go cmd/bridge/pipeline.go
git commit -m "feat(dispatch): BRIDGE_DISPATCH_MAX_ATTEMPTS overrides limits.max_attempts"
```

---

### Task 4: CLI tick reads the threads of eligible issues

**Files:**
- Modify: `cmd/bridge/dispatch.go` (`fetchRepoInputs`; new `fillCandidateComments`)
- Test: `cmd/bridge/dispatch_test.go`

**Interfaces:**
- Consumes: `RepoInput.Comments`/`CommentErrs` (Task 2); the existing `retryReader`-style `GetIssue` surface.
- Produces: `commentReader` interface (`GetIssue` only) and `fillCandidateComments(ctx context.Context, gh commentReader, in *dispatch.RepoInput)`.

- [ ] **Step 1: Write the failing tests**

Append to `cmd/bridge/dispatch_test.go` (add `"errors"` to its imports):

```go
type fakeCommentReader struct {
	comments map[int][]forge.Comment
	errs     map[int]error
	calls    map[int]int
}

func (f *fakeCommentReader) GetIssue(_ context.Context, _, _ string, number int) (forge.Issue, []forge.Comment, error) {
	if f.calls == nil {
		f.calls = map[int]int{}
	}
	f.calls[number]++
	if err := f.errs[number]; err != nil {
		return forge.Issue{}, nil, err
	}
	return forge.Issue{Number: number}, f.comments[number], nil
}

func TestFillCandidateComments_ReadsOnlyEligibleIssues(t *testing.T) {
	body := "desc\n## Implementation Plan\n- step"
	in := dispatch.RepoInput{Forge: "github", Owner: "o", Name: "r", Issues: []forge.Issue{
		{Number: 1, Body: body},
		{Number: 2, Body: body, Labels: []string{"needs-enrichment"}},
		{Number: 3, Body: body, Labels: []string{"ai-implement"}},
	}}
	gh := &fakeCommentReader{comments: map[int][]forge.Comment{1: {{Body: "x"}}}}

	fillCandidateComments(context.Background(), gh, &in)

	if len(gh.calls) != 1 || gh.calls[1] != 1 {
		t.Errorf("calls = %v, want only #1", gh.calls)
	}
	if len(in.Comments[1]) != 1 {
		t.Errorf("Comments = %v", in.Comments)
	}
}

func TestFillCandidateComments_ReadError_Recorded(t *testing.T) {
	in := dispatch.RepoInput{Forge: "github", Owner: "o", Name: "r", Issues: []forge.Issue{
		{Number: 1, Body: "desc\n## Implementation Plan\n- step"},
	}}
	gh := &fakeCommentReader{errs: map[int]error{1: errors.New("boom")}}

	fillCandidateComments(context.Background(), gh, &in)

	if in.CommentErrs[1] == "" {
		t.Errorf("CommentErrs = %v, want an entry for #1", in.CommentErrs)
	}
}
```

Add an end-to-end test next to `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel`, built the same way (copy its setup), named `TestRunDispatch_FullPipeline_SkipsIssueAtAttemptCap`: the issue list returns only #41 (eligible); `GET /repos/freaxnx01/bridge/issues/41` returns `{"number":41,"title":"t","body":"b","labels":[]}`; `GET /repos/freaxnx01/bridge/issues/41/comments` returns two comments with `"user":{"login":"github-actions[bot]"}` whose bodies are `"## ai-implement run\n\n**Turns:** 30 · **Cost:** $2.00"`; any `POST` is a `t.Errorf`. Assert `runDispatch` returns nil and the output contains `SKIP (attempt cap 2/2)` (`renderDecisions` prints a skip as `SKIP (<reason>)` via `decisionStatus`).

In each fake server listed in Global Constraints, add (on purpose) two cases before `default:`:

```go
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[{"name":"feat"}]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[]`))
```

- [ ] **Step 2: Run and watch it fail**

Run: `go test ./cmd/bridge -run 'TestFillCandidateComments|TestRunDispatch_FullPipeline'`
Expected: build failure, `undefined: fillCandidateComments`.

- [ ] **Step 3: Implement**

In `cmd/bridge/dispatch.go`:

```go
// commentReader is the forge surface the attempt cap reads a thread through.
type commentReader interface {
	GetIssue(ctx context.Context, owner, repo string, number int) (forge.Issue, []forge.Comment, error)
}

// fillCandidateComments reads the thread of every issue that would otherwise
// dispatch, so Evaluate can count its prior pipeline attempts. Only eligible
// issues cost a read. A failed read is recorded, never fatal to the repo.
func fillCandidateComments(ctx context.Context, gh commentReader, in *dispatch.RepoInput) {
	for _, c := range dispatch.CollectCandidates([]dispatch.RepoInput{*in}) {
		n := c.Issue.Number
		_, comments, err := gh.GetIssue(ctx, in.Owner, in.Name, n)
		if err != nil {
			slog.Warn("dispatch: cannot read issue comments — skipping it this tick",
				"repo", in.Name, "issue", n, "error", err)
			if in.CommentErrs == nil {
				in.CommentErrs = map[int]string{}
			}
			in.CommentErrs[n] = err.Error()
			continue
		}
		if in.Comments == nil {
			in.Comments = map[int][]forge.Comment{}
		}
		in.Comments[n] = comments
	}
}
```

In `fetchRepoInputs`, call `fillCandidateComments(ctx, gh, &in)` right before `out = append(out, in)`.

- [ ] **Step 4: Run and verify green**

Run: `go test -race ./cmd/bridge -run 'TestFillCandidateComments|TestRunDispatch'`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/dispatch.go cmd/bridge/dispatch_test.go cmd/bridge/dispatch_journal_test.go cmd/bridge/dispatch_retry_test.go
git commit -m "feat(dispatch): read eligible issues' threads for the attempt cap"
```

---

### Task 5: Retry pass respects the cap

**Files:**
- Modify: `cmd/bridge/dispatch_retry.go`, `cmd/bridge/dispatch.go` (call site)
- Test: `cmd/bridge/dispatch_retry_test.go`

**Interfaces:**
- Consumes: `AttemptCount`, `AttemptCapReason` (Task 1); `cfg.Limits.MaxAttempts` (Tasks 2-3).
- Produces: `collectRetries(ctx, gh, repos, now, maxAttempts int)`, `retriesForRepo(ctx, gh, r, now, maxAttempts int)`, `collectRetriesForTick(ctx, repos, now, maxAttempts int)`.

- [ ] **Step 1: Write the failing test**

Append to `cmd/bridge/dispatch_retry_test.go`:

```go
func TestCollectRetries_AtAttemptCap_SkippedWithoutExtraCall(t *testing.T) {
	report := func(turns string) forge.Comment {
		return forge.Comment{Author: "github-actions[bot]", Created: retryMarkerAt.Add(-time.Hour),
			Body: "## ai-implement run\n\n**Turns:** " + turns + " · **Cost:** $1.00"}
	}
	gh := &fakeRetryReader{issues: map[int][]forge.Comment{
		43: {report("20"), report("25"), markerComment(rateLimitMarker, retryMarkerAt)},
	}}

	cands, skips := collectRetries(context.Background(), gh,
		[]dispatch.RepoInput{githubRepoInput(failedIssue(43))}, retryTickNow(), 2)

	if len(cands) != 0 {
		t.Fatalf("cands = %+v, want none", cands)
	}
	if len(skips) != 1 || skips[0].Reason != "attempt cap 2/2" {
		t.Errorf("skips = %+v, want one with attempt cap 2/2", skips)
	}
	if gh.issueCalls[43] != 1 {
		t.Errorf("issue reads = %d, want 1", gh.issueCalls[43])
	}
}
```

Add `, 2` as the last argument to every existing `collectRetries(...)` / `retriesForRepo(...)` call in this file. Their fixtures carry no `## ai-implement run` report, so their expectations do not change.

- [ ] **Step 2: Run and watch it fail**

Run: `go test ./cmd/bridge -run TestCollectRetries`
Expected: build failure, too many arguments to `collectRetries`.

- [ ] **Step 3: Implement**

Thread `maxAttempts int` through `collectRetries` → `retriesForRepo`, and through `collectRetriesForTick` (call site in `runDispatch`: `collectRetriesForTick(ctx, repos, now, cfg.Limits.MaxAttempts)`). In `retriesForRepo`, after the `a.Kind != dispatch.ActionRetry` block and before appending the candidate:

```go
		if reason, capped := dispatch.AttemptCapReason(dispatch.AttemptCount(comments), maxAttempts); capped {
			skips = append(skips, skipRetry(retryCandidate(r, i, ""), reason))
			continue
		}
```

- [ ] **Step 4: Run and verify green**

Run: `go test -race ./cmd/bridge -run 'TestCollectRetries|TestRunDispatch'`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/dispatch_retry.go cmd/bridge/dispatch_retry_test.go cmd/bridge/dispatch.go
git commit -m "feat(dispatch): retry pass skips issues at the attempt cap"
```

---

### Task 6: Cockpit preview sees the same threads

**Files:**
- Modify: `internal/cockpit/collector.go` (`fetchIssues`, `fetchComments`, `dispatchInputs`)
- Test: `internal/cockpit/collector_test.go`

**Interfaces:**
- Consumes: `RepoInput.Comments`/`CommentErrs` (Task 2), `dispatch.CollectCandidates`.
- Produces: `commentTargets(rd RepoData) map[int]bool`; `fetchComments(ctx, r, issues, want map[int]bool)`.

- [ ] **Step 1: Write the failing tests**

Change, on purpose, the expectation in `TestCollector_CollectIssues_CommentsOnlyForWiredGithubCandidates` to:

```go
	want := map[string]int{"o/a#1": 1, "o/a#2": 1}
	if len(w.detailCalls) != len(want) || w.detailCalls["o/a#1"] != 1 || w.detailCalls["o/a#2"] != 1 {
		t.Errorf("detailCalls = %v, want %v", w.detailCalls, want)
	}
```

Add:

```go
func TestDispatchInputs_CarriesCommentsAndErrors(t *testing.T) {
	rd := RepoData{Forge: "github", Owner: "o", Name: "a",
		Comments:    map[int][]forge.Comment{1: {{Body: "x"}}},
		CommentErrs: map[int]string{2: "boom"}}

	in := dispatchInputs([]RepoData{rd})

	if len(in) != 1 || len(in[0].Comments[1]) != 1 || in[0].CommentErrs[2] != "boom" {
		t.Errorf("dispatchInputs = %+v", in)
	}
}

func TestCollector_CollectIssues_ReadyIssueNotReady_NoCommentFetch(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelNeedsEnrichment)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if got := w.calls(w.detailCalls, "o/a#1"); got != 0 {
		t.Errorf("detail calls for a needs-enrichment issue = %d, want 0", got)
	}
}
```

- [ ] **Step 2: Run and watch it fail**

Run: `go test ./internal/cockpit -run 'TestCollector_CollectIssues_CommentsOnly|TestDispatchInputs_Carries|TestCollector_CollectIssues_ReadyIssueNotReady'`
Expected: the first two FAIL (`o/a#1` not fetched; `Comments` not copied).

- [ ] **Step 3: Implement**

In `internal/cockpit/collector.go`:

```go
// commentTargets is every issue whose thread the collector reads: the inbox
// candidates, and the issues the dispatcher would consider, whose prior
// pipeline attempts the preview must count exactly as the CLI tick does.
func commentTargets(rd RepoData) map[int]bool {
	want := map[int]bool{}
	for _, i := range rd.Issues {
		if isInboxCandidate(i.Labels) {
			want[i.Number] = true
		}
	}
	for _, c := range dispatch.CollectCandidates(dispatchInputs([]RepoData{rd})) {
		want[c.Issue.Number] = true
	}
	return want
}
```

- `fetchComments` takes `want map[int]bool` and replaces `if !isInboxCandidate(i.Labels) { continue }` with `if !want[i.Number] { continue }`; update its doc comment ("every inbox candidate and dispatch-eligible issue").
- In `fetchIssues`: `rd.Comments, rd.CommentErrs = c.fetchComments(ctx, r, issues, commentTargets(rd))` (rd already holds Issues, PRs and Milestones at that point).
- `dispatchInputs` copies `Comments: rd.Comments, CommentErrs: rd.CommentErrs`.

- [ ] **Step 4: Run and verify green**

Run: `go test -race ./internal/cockpit`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cockpit
git commit -m "feat(cockpit): preview counts attempts from the same threads as the tick"
```

---

### Task 7: Docs

**Files:**
- Modify: `docs/dispatch.md`

- [ ] **Step 1: Add the config row** after `limits.max_dispatches_per_night` in the config table:

```markdown
| `limits.max_attempts` | int | 2 | Skip an issue whose prior pipeline attempts reached this many (`attempt cap N/M`), counted as agent-workflow's `check-attempt-cap.sh` counts them. `0` disables. Overridden by `BRIDGE_DISPATCH_MAX_ATTEMPTS` |
```

- [ ] **Step 2: Add a short "Attempt cap" paragraph** near the eligibility rules: bridge counts `## ai-implement run` reports by `github-actions[bot]`, minus non-starts (0 turns and $0.00); a fresh or retry candidate at the cap is skipped with `attempt cap N/M`; an unreadable thread skips a fresh candidate for that tick with `comments unreadable`; set the value to the pipeline's `MAX_ATTEMPTS` when a repo raises it.

- [ ] **Step 3: Full verification**

Run: `gofmt -l . && go vet ./... && just test`
Expected: no gofmt output, vet clean, all tests PASS.

- [ ] **Step 4: Commit**

```bash
git add docs/dispatch.md
git commit -m "docs(dispatch): document limits.max_attempts and the attempt-cap skip"
```
