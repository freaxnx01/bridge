# Attention Cap Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Count what waits for the operator per state across GitHub and Forgejo, refuse new async dispatches while a capped state is full, and show count and cap in the cockpit.

**Architecture:** A pure counter in `internal/dispatch/attention.go` feeds `Evaluate`, which passes the result to `ApplyCaps` and `Gates`. The CLI tick and the cockpit preview both go through `Evaluate`. The cockpit's Dispatch button checks the board's gates before launching.

**Tech Stack:** Go stdlib (`testing` with hand-rolled fakes), Svelte 5 with vitest.

**Spec:** [`docs/specs/2026-12-22-dispatch-attention-cap-design.md`](../specs/2026-12-22-dispatch-attention-cap-design.md)

## Global Constraints

- No new Go module or npm package.
- State names are exactly `review` and `decision`, always in that order.
- Skip reason is exactly `attention cap <state> <count>/<cap>`.
- A cap of zero or less is shown but never enforced. Both caps are absent by default.
- Candidates of an autonomous lane are never refused by this cap.
- Do not change `CountOpenAgentPRs`, `global_open_prs` or any existing skip reason.
- After every task: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run` and `go test -race ./...` clean.

## Review Focus

- An issue that is both `needs-human` and `ai:done` with an open PR counts once, as `decision` (Task 1).
- A running issue (`ai-implement`, no outcome label) counts in no state (Task 1).
- A `dispatch.json` without `limits.attention` dispatches exactly as before (Tasks 1 and 2).
- A dead Forgejo leaves GitHub dispatch working (Task 3).
- A board without a preview yet (`Gates == nil`) still lets the Dispatch button work (Task 4).

---

### Task 1: Count attention per state

**Files:** `internal/dispatch/attention.go`, `internal/dispatch/attention_test.go`, `internal/dispatch/types.go`, `internal/dispatch/config_test.go`

**Interfaces:**
- Consumes: `AgentPRs`, `ClosesIssue`, `IsParked`, `hasLabel`, `blockedAction`, `RepoInput`, the `LabelAI*` constants; `notAutonomous` from `tick_test.go`.
- Produces:
  - `const LabelNeedsHuman = "needs-human"`, `AttentionReview = "review"`, `AttentionDecision = "decision"`
  - `type AttentionCaps struct { Review int; Decision int }` with JSON keys `review,omitempty` and `decision,omitempty`, plus `func (c AttentionCaps) Enabled() bool` (any cap above 0)
  - `Limits.Attention AttentionCaps`, tag `json:"attention,omitzero"`
  - `type AttentionGate struct { State string; Count int; Cap int }` with JSON keys `state`, `count`, `cap`
  - `func CountAttention(repos []RepoInput, bots []string, autonomous func(repo string) bool, caps AttentionCaps) []AttentionGate`, always two entries: review, then decision
  - `func AttentionBlock(gates []AttentionGate) (reason string, blocked bool)`, first gate at or over its cap

- [ ] **Step 1: Write the failing tests** in `attention_test.go`

```go
func doneWithPR(labels ...string) RepoInput {
	return RepoInput{Forge: "github", Owner: "o", Name: "a",
		Issues: []forge.Issue{{Number: 1, Labels: append([]string{LabelAIImplement}, labels...)}},
		PRs:    []forge.PullRequest{{Number: 9, Body: "Closes #1", Author: DefaultPipelineBot}}}
}

func TestCountAttention_States(t *testing.T) {
	issueOnly := func(forgeName string, labels ...string) RepoInput {
		return RepoInput{Forge: forgeName, Owner: "o", Name: "a",
			Issues: []forge.Issue{{Number: 1, Labels: labels}}}
	}
	red := doneWithPR(LabelAIDone)
	red.RedPRs = map[int]bool{9: true}
	hand := doneWithPR(LabelAIDone)
	hand.PRs[0].Author = "someone"

	tests := []struct {
		name             string
		repo             RepoInput
		review, decision int
	}{
		{"finished run with a PR waits for review", doneWithPR(LabelAIDone), 1, 0},
		{"running work costs no attention", doneWithPR(), 0, 0},
		{"red PR released its slot", red, 0, 0},
		{"hand-written PR", hand, 0, 0},
		{"ai-merge issue merges itself", doneWithPR(LabelAIDone, LabelAIReviewAIMerge), 0, 0},
		{"needs-human wins over review, counted once", doneWithPR(LabelAIDone, LabelNeedsHuman), 0, 1},
		{"review-blocked", issueOnly("github", LabelAIReviewBlocked), 0, 1},
		{"review-failed", issueOnly("github", LabelAIReviewFailed), 0, 1},
		{"runner-blocked", issueOnly("github", LabelAIRunnerBlocked), 0, 1},
		{"checks-blocked", issueOnly("github", LabelAIChecksBlocked), 0, 1},
		{"partial", issueOnly("github", LabelAIPartial), 0, 1},
		{"paused resumes by itself", issueOnly("github", LabelAIPaused, LabelAIPartial), 0, 0},
		{"failed belongs to the retry pass", issueOnly("github", LabelAIImplement, LabelAIFailed), 0, 0},
		{"parked", issueOnly("github", LabelParked, LabelNeedsHuman), 0, 0},
		{"forgejo decision", issueOnly("forgejo", LabelNeedsHuman), 0, 1},
		{"plain issue", issueOnly("github", "bug"), 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CountAttention([]RepoInput{tc.repo}, nil, notAutonomous, AttentionCaps{Review: 5, Decision: 7})
			want := []AttentionGate{
				{State: AttentionReview, Count: tc.review, Cap: 5},
				{State: AttentionDecision, Count: tc.decision, Cap: 7},
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %+v want %+v", got, want)
			}
		})
	}
}

func TestCountAttention_MixedForges_AreSummed(t *testing.T) {
	repos := []RepoInput{
		doneWithPR(LabelAIDone),
		{Forge: "github", Name: "b", Issues: []forge.Issue{{Number: 2, Labels: []string{LabelNeedsHuman}}}},
		{Forge: "forgejo", Name: "c", Issues: []forge.Issue{{Number: 3, Labels: []string{LabelNeedsHuman}}}},
	}
	got := CountAttention(repos, nil, notAutonomous, AttentionCaps{})
	if got[0].Count != 1 || got[1].Count != 2 {
		t.Errorf("got %+v", got)
	}
}

func TestCountAttention_AutonomousRepo_CountsDecisionsOnly(t *testing.T) {
	r := doneWithPR(LabelAIDone)
	r.Issues = append(r.Issues, forge.Issue{Number: 2, Labels: []string{LabelAIReviewBlocked}})
	got := CountAttention([]RepoInput{r}, nil, func(string) bool { return true }, AttentionCaps{})
	if got[0].Count != 0 || got[1].Count != 1 {
		t.Errorf("got %+v", got)
	}
}

func TestAttentionBlock_Thresholds(t *testing.T) {
	tests := []struct {
		name       string
		count, max int
		want       string
	}{
		{"under", 4, 5, ""},
		{"at", 5, 5, "attention cap decision 5/5"},
		{"over", 6, 5, "attention cap decision 6/5"},
		{"no cap", 99, 0, ""},
		{"negative cap", 99, -1, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reason, blocked := AttentionBlock([]AttentionGate{
				{State: AttentionReview, Count: 1, Cap: 5},
				{State: AttentionDecision, Count: tc.count, Cap: tc.max},
			})
			if reason != tc.want || blocked != (tc.want != "") {
				t.Errorf("reason=%q blocked=%v want %q", reason, blocked, tc.want)
			}
		})
	}
}
```

In `config_test.go`, add `TestLoadConfig_Attention_AbsentIsOffAndSetIsRead`: a missing file and a file holding `{"limits":{"per_repo":2}}` both give `Limits.Attention == AttentionCaps{}` with `Enabled()` false. A file holding `{"limits":{"attention":{"decision":10}}}` gives `AttentionCaps{Decision: 10}` with `Enabled()` true and `Limits.GlobalOpenPRs` still 3.

- [ ] **Step 2: Run them, expect a compile failure**

Run: `go test ./internal/dispatch -run 'Attention'`
Expected: FAIL, `undefined: CountAttention`

- [ ] **Step 3: Implement `attention.go` and the `Limits.Attention` field**

Apply the counting rules in this order: parked is never counted; `needs-human` is a decision; `ai:paused` is not; the four blocked labels (reuse `blockedAction`) and `ai:partial` are. `review` iterates `AgentPRs(r, bots)`, skips `r.RedPRs`, and counts a PR once if any open issue it closes has `ai:done`, no `ai-review-ai-merge`, is not parked and is not a decision. `autonomous(r.Name)` skips `review` for the repo.

- [ ] **Step 4: Run the tests, expect PASS**

Run: `go test -race ./internal/dispatch`

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch && git commit -m "feat(dispatch): count what waits for the operator per state"
```

---

### Task 2: Refuse dispatches at the cap

**Files:** `internal/dispatch/caps.go`, `internal/dispatch/caps_test.go`, `internal/dispatch/evaluate.go`, `internal/dispatch/evaluate_test.go`

**Interfaces:**
- Consumes: Task 1's `CountAttention`, `AttentionBlock`, `AttentionGate`.
- Produces:
  - `Counts.Attention []AttentionGate`
  - `TickInput.AttentionRepos []RepoInput`: repos counted but never dispatched to
  - `Gates.Attention []AttentionGate`, tag `json:"attention,omitempty"`

- [ ] **Step 1: Write the failing tests**

`caps_test.go`:

```go
func TestApplyCaps_AttentionCap(t *testing.T) {
	full := Counts{Attention: []AttentionGate{{State: AttentionDecision, Count: 5, Cap: 5}}}
	under := Counts{Attention: []AttentionGate{{State: AttentionDecision, Count: 4, Cap: 5}}}
	retry := cand("a", 1)
	retry.Retry = true

	tests := []struct {
		name   string
		cand   Candidate
		counts Counts
		reason string
	}{
		{"at cap refuses", cand("a", 1), full, "attention cap decision 5/5"},
		{"at cap refuses a retry too", retry, full, "attention cap decision 5/5"},
		{"under cap dispatches", cand("a", 1), under, ""},
		{"autonomous lane is exempt", laneCand("a", 1, Lane{Name: "auto", Autonomous: true}), full, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := ApplyCaps([]Candidate{tc.cand}, DefaultConfig(), tc.counts, BudgetState{})[0]
			if d.Reason != tc.reason || d.Dispatch != (tc.reason == "") {
				t.Errorf("%+v", d)
			}
		})
	}
}

// Running work costs no attention, so a dispatch must not use up the cap.
func TestApplyCaps_AttentionCap_DispatchDoesNotAdvanceIt(t *testing.T) {
	counts := Counts{Attention: []AttentionGate{{State: AttentionReview, Count: 4, Cap: 5}}}
	ds := ApplyCaps([]Candidate{cand("a", 1), cand("b", 2)}, DefaultConfig(), counts, BudgetState{})
	if !ds[0].Dispatch || !ds[1].Dispatch {
		t.Errorf("%+v", ds)
	}
}
```

`evaluate_test.go` (uses `evalRepo`, `nightOnlyConfig`, `tickAt`):

```go
func TestEvaluate_AttentionReposOnForgejo_FillTheCap(t *testing.T) {
	cfg := nightOnlyConfig()
	cfg.Limits.Attention.Decision = 1
	forgejo := []RepoInput{{Forge: "forgejo", Owner: "f", Name: "notes",
		Issues: []forge.Issue{{Number: 7, Labels: []string{LabelNeedsHuman}}}}}

	for _, mode := range []WindowMode{GateNow, GateNextWindow, GateNone} {
		tick := Evaluate(TickInput{Repos: evalRepo(), AttentionRepos: forgejo,
			Config: cfg, Now: tickAt(22, 0), Mode: mode})

		want := []AttentionGate{{State: AttentionReview}, {State: AttentionDecision, Count: 1, Cap: 1}}
		if !reflect.DeepEqual(tick.Gates.Attention, want) {
			t.Errorf("mode %v gates = %+v", mode, tick.Gates.Attention)
		}
		// Reaching Ready is never blocked: both issues are still candidates.
		if len(tick.Decisions) != 2 {
			t.Fatalf("mode %v got %d decisions", mode, len(tick.Decisions))
		}
		for _, d := range tick.Decisions {
			if d.Dispatch || d.Reason != "attention cap decision 1/1" {
				t.Errorf("mode %v #%d: %+v", mode, d.Candidate.Issue.Number, d)
			}
		}
	}
}

func TestEvaluate_InFlightIssue_DoesNotConsumeTheAttentionCap(t *testing.T) {
	repos := evalRepo()
	repos = append(repos, RepoInput{Forge: "github", Owner: "o", Name: "other",
		Issues: []forge.Issue{{Number: 9, Body: "b", Labels: []string{LabelAIImplement}}}})
	cfg := nightOnlyConfig()
	cfg.Limits.Attention = AttentionCaps{Review: 1, Decision: 1}

	tick := Evaluate(TickInput{Repos: repos, Config: cfg, Now: tickAt(22, 0), Mode: GateNow})

	if !tick.Decisions[0].Dispatch {
		t.Errorf("first decision: %+v", tick.Decisions[0])
	}
}

func TestEvaluate_AttentionUncapped_CountsWithoutRefusing(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues = append(repos[0].Issues, forge.Issue{Number: 3, Labels: []string{LabelNeedsHuman}})

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNow})

	if tick.Gates.Attention[1].Count != 1 || !tick.Decisions[0].Dispatch {
		t.Errorf("gates %+v first %+v", tick.Gates.Attention, tick.Decisions[0])
	}
}
```

- [ ] **Step 2: Run them, expect a compile failure**

Run: `go test ./internal/dispatch -run 'Attention'`
Expected: FAIL, `unknown field Attention`

- [ ] **Step 3: Implement**

In `ApplyCaps`, compute `AttentionBlock(counts.Attention)` once before the loop. Add the case `!lane.Autonomous && blocked` after the global cap case and before the per-repo case. Add an `attention` line to the function's bound list. In `Evaluate`, count over a new slice holding `in.Repos` followed by `in.AttentionRepos` (use `slices.Concat`; never append to `in.Repos`), with the same `autonomous` func `CountOpenAgentPRs` gets, and `in.Config.Limits.Attention`. Nothing else in `Evaluate` reads `AttentionRepos`.

- [ ] **Step 4: Run the tests, expect PASS**

Run: `go test -race ./internal/dispatch`

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch && git commit -m "feat(dispatch): refuse new dispatches at the attention cap"
```

---

### Task 3: The CLI tick counts Forgejo, status shows the caps

**Files:** `cmd/bridge/dispatch_attention.go`, `cmd/bridge/dispatch_attention_test.go`, `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_test.go`

**Interfaces:**
- Consumes: `clientResolver`, `repoClient`, `cachedClients`, `clientForMCP`, `reposRoots`, `discoverAllRoots` (all in `cmd/bridge`); `TickInput.AttentionRepos`; `AttentionCaps.Enabled()`.
- Produces:
  - `func fetchAttentionRepos(ctx context.Context, repos []core.Repo, resolve clientResolver) []dispatch.RepoInput`
  - `func attentionReposForTick(ctx context.Context, caps dispatch.AttentionCaps) []dispatch.RepoInput`
  - `func attentionCapsLine(caps dispatch.AttentionCaps) string`

- [ ] **Step 1: Write the failing tests** in `dispatch_attention_test.go`

Use a hand-rolled `fakeIssueLister` implementing `forge.Client` (`Name`, `ListRepos`, `ListOpenIssues`) that returns issues per `owner/repo`, or an error.

- `TestFetchAttentionRepos_ReadsForgejoOnly`: given one repo each on `github`, `forgejo` and `ado`, returns exactly the Forgejo repo with its `Forge`, `Owner`, `Name` and `Issues` set, and the resolver was asked for `forgejo` only.
- `TestFetchAttentionRepos_UnreadableRepo_IsLeftOut`: of two Forgejo repos the first errors; the result holds only the second.
- `TestFetchAttentionRepos_NoClient_ReturnsNone`: the resolver returns nil; the result is empty and nothing panics.
- `TestAttentionReposForTick_NoCap_ReadsNothing`: with `BRIDGE_REPOS_ROOT` pointing at a temp root holding a Forgejo repo and `BRIDGE_FORGEJO_API` pointing at an `httptest` server that calls `t.Errorf` on any request, `AttentionCaps{}` returns nil.
- `TestAttentionCapsLine`:

```go
{dispatch.AttentionCaps{}, "attention caps: review off, decision off"},
{dispatch.AttentionCaps{Review: 5}, "attention caps: review 5, decision off"},
{dispatch.AttentionCaps{Review: 5, Decision: 10}, "attention caps: review 5, decision 10"},
```

In `dispatch_test.go`, add `TestRunDispatch_AttentionCapReached_AppliesNothing`: copy the server and environment setup of `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel`, give issue 42 the label `needs-human` instead of `ai-implement`, write `bridge/dispatch.json` under `XDG_CONFIG_HOME` with `{"limits":{"attention":{"decision":1}}}` (path from `dispatchConfigPath()`), and fail the test on any `POST`. Expect no error and output containing `SKIP (attention cap decision 1/1)`.

- [ ] **Step 2: Run them, expect a compile failure**

Run: `go test ./cmd/bridge -run 'Attention'`
Expected: FAIL, `undefined: fetchAttentionRepos`

- [ ] **Step 3: Implement**

`fetchAttentionRepos` skips every forge except `forgejo`. A failed read is a `slog.Warn` naming the repo, and the repo is left out. `attentionReposForTick` returns nil unless `caps.Enabled()`. Otherwise it discovers the repos (an error is a `slog.Warn` and nil), builds `cachedClients(clientForMCP(reposRoots()))` and reads under a 30-second `context.WithTimeout` held in the const `attentionReadTimeout`. `runTick` sets `AttentionRepos: attentionReposForTick(ctx, cfg.Limits.Attention)`. `rec.Repos` does not change. `runDispatchStatus` prints `attentionCapsLine` on the line after `per-repo cap: …`. Its JSON already carries the caps through `limits`.

- [ ] **Step 4: Run the tests, expect PASS**

Run: `go test -race ./cmd/bridge -run 'Attention|RunDispatch'`

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge && git commit -m "feat(dispatch): count Forgejo decisions in the tick's attention cap"
```

---

### Task 4: Preview and Dispatch button use the same gate

**Files:** `internal/dispatch/attention.go`, `internal/dispatch/attention_test.go`, `internal/cockpit/collector.go`, `internal/cockpit/collector_test.go`, `internal/cockpit/board.go`, `internal/cockpit/board_test.go`, `internal/api/pipeline.go`, `internal/api/pipeline_test.go`, `cmd/bridge/pipeline.go`

**Interfaces:**
- Consumes: `Gates.Attention`, `AttentionBlock`, `TickInput.AttentionRepos`.
- Produces:
  - `func SplitAttentionRepos(repos []RepoInput) (dispatchable, attentionOnly []RepoInput)` in `internal/dispatch/attention.go`: `github` goes first, everything else second
  - `func (b Board) AttentionBlock(c IssueCard) (reason string, blocked bool)` in `internal/cockpit/board.go`

- [ ] **Step 1: Write the failing tests**

- `attention_test.go`, `TestSplitAttentionRepos`: repos `github a`, `forgejo b`, `github c` split into names `[a c]` and `[b]`.
- `collector_test.go`: **the contract of `TestCollector_PreviewReceivesOnlyGitHubRepos` changes with this issue**, because the cap counts both forges. Replace it with `TestCollector_PreviewReceivesForgejoIssuesOnly`: same setup, plus a third repo `core.Repo{Forge: "ado", Owner: "o", Name: "c", Path: "/r/c"}` with an issue. Expect the preview to receive `a` and `b` only, `b` with `Forge == "forgejo"`, one issue, and nil `PRs`, `Milestones` and `Comments`. This is the only existing test this plan may change.
- `collector_test.go`, `TestCollector_Board_AttentionGatesAreCopied`: with a preview returning `Gates.Attention` of one entry, changing the slice element on one `Board()` result does not show in the next.
- `board_test.go`, `TestBoard_AttentionBlock`:

```go
full := []dispatch.AttentionGate{{State: dispatch.AttentionDecision, Count: 5, Cap: 5}}
lanes := []dispatch.LaneGate{{Name: "auto", Autonomous: true}, {Name: "hitl"}}
// name, gates, card lane, want reason
{"no preview yet", nil, "hitl", ""},
{"at cap", &dispatch.Gates{Attention: full, Lanes: lanes}, "hitl", "attention cap decision 5/5"},
{"card without a lane", &dispatch.Gates{Attention: full, Lanes: lanes}, "", "attention cap decision 5/5"},
{"autonomous lane exempt", &dispatch.Gates{Attention: full, Lanes: lanes}, "auto", ""},
{"under cap", &dispatch.Gates{Attention: []dispatch.AttentionGate{{State: dispatch.AttentionDecision, Count: 4, Cap: 5}}}, "hitl", ""},
```

- `api/pipeline_test.go`:

```go
func TestPipelineHandler_DispatchAtAttentionCap_422(t *testing.T) {
	h, calls := newPipelineFixture(LaunchResult{})
	board := h.Board()
	board.Gates = &dispatch.Gates{Attention: []dispatch.AttentionGate{
		{State: dispatch.AttentionDecision, Count: 5, Cap: 5}}}
	h.Board = func() cockpit.Board { return board }

	w := doReq(h, http.MethodPost, "/api/pipeline/dispatch", `{"repo":"o/r","number":5}`)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "attention cap decision 5/5") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if len(*calls) != 0 {
		t.Errorf("launched anyway: %v", *calls)
	}

	// Enrichment is never gated.
	if w := doReq(h, http.MethodPost, "/api/pipeline/enrich", `{"repo":"o/r","number":7}`); w.Code != http.StatusOK {
		t.Errorf("enrich = %d %s", w.Code, w.Body)
	}
}
```

- [ ] **Step 2: Run them, expect failures**

Run: `go test ./internal/dispatch ./internal/cockpit ./internal/api`
Expected: FAIL, `undefined: SplitAttentionRepos` and `board.AttentionBlock undefined`

- [ ] **Step 3: Implement**

- `dispatchInputs`: keep GitHub repos as they are, add Forgejo repos with `Forge`, `Owner`, `Name` and `Issues` only, skip every other forge. Update its doc comment.
- `clonedGates`: clone `Attention` too.
- `previewTick`: split its `repos` with `SplitAttentionRepos`. Pass the first part to `resolveGate` and `TickInput.Repos`, the second to `TickInput.AttentionRepos`.
- `Board.AttentionBlock`: false when `Gates` is nil or the card's `Lane` names an autonomous entry of `Gates.Lanes`, otherwise `dispatch.AttentionBlock(b.Gates.Attention)`.
- `PipelineHandler.dispatch`: read `h.Board()` once. After the card is found, answer `422` with the reason when blocked.

- [ ] **Step 4: Run the tests, expect PASS**

Run: `go test -race ./internal/... ./cmd/bridge`

- [ ] **Step 5: Commit**

```bash
git add internal cmd/bridge && git commit -m "feat(cockpit): apply the attention cap to the preview and the Dispatch button"
```

---

### Task 5: Show count and cap, document

**Files:** `web/src/lib/components/GateStrip.svelte`, `web/src/lib/components/GateStrip.test.js`, `docs/dispatch.md`, `docs/cockpit.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `gates.attention`, an optional array of `{state, count, cap}`. Journal records written before this change do not have it.

- [ ] **Step 1: Write the failing tests** in `GateStrip.test.js`

```js
  it('shows each attention state and warns at or over its cap', () => {
    render(GateStrip, {
      gates: gates({
        attention: [
          { state: 'review', count: 4, cap: 5 },
          { state: 'decision', count: 10, cap: 10 },
        ],
      }),
    })
    expect(screen.getByText('waiting: review 4/5').classList.contains('warn')).toBe(false)
    expect(screen.getByText('waiting: decision 10/10').classList.contains('warn')).toBe(true)
  })

  it('shows an uncapped attention state as ∞ without warning', () => {
    render(GateStrip, { gates: gates({ attention: [{ state: 'decision', count: 27, cap: 0 }] }) })
    expect(screen.getByText('waiting: decision 27/∞').classList.contains('warn')).toBe(false)
  })

  it('renders old records without attention counts', () => {
    render(GateStrip, { gates: gates() })
    expect(screen.queryByText(/waiting:/)).toBeNull()
  })

  it('warns when the global PR cap is reached', () => {
    render(GateStrip, { gates: gates({ globalOpen: 3 }) })
    expect(screen.getByText('PRs 3/3').classList.contains('warn')).toBe(true)
  })
```

- [ ] **Step 2: Run them, expect failures**

Run: `cd web && npx vitest run src/lib/components/GateStrip.test.js`
Expected: FAIL, `Unable to find an element with the text: waiting: review 4/5`

- [ ] **Step 3: Implement the pills**

One `.gate` span per `gates.attention ?? []` entry, keyed by `state`, directly after the `PRs` span. `warn` when `cap > 0 && count >= cap`. The `PRs` span gets `class:warn={gates.globalOpen >= gates.globalCap}`. Update the component's header comment.

- [ ] **Step 4: Run the tests, expect PASS**

Run: `cd web && npx vitest run && npx vite build`
Do not commit anything `vite build` writes to `internal/web/dist`.

- [ ] **Step 5: Document**

- `docs/dispatch.md`, "Caps": "Four independent bounds" becomes five, with the attention cap as number 4 and the per-repo cap as 5; "All four must pass" becomes "All five". Describe the two states, what is not counted, the reason string, the autonomous exemption, that Forgejo is read only when a cap is set, that an unreadable Forgejo repo is left out, and that the journal's counts are therefore GitHub-only while no cap is set.
- `docs/dispatch.md`, config table: rows for `limits.attention.review` and `limits.attention.decision` (int, default 0 = shown, not enforced). Label table: a row for `needs-human` (set by the autopilot or by hand; counts as `decision`).
- `docs/cockpit.md`, "Dispatch verdicts and the gate strip": the new pills and the over-limit treatment, that the Dispatch button answers `422` with the reason at the cap, and that `gates` carries `attention: [{state, count, cap}]`.
- `CHANGELOG.md`, `[Unreleased]` / `Added`: one entry ending in `(#179)`, saying it is off until a cap is configured.

- [ ] **Step 6: Run the full checks**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no output from `gofmt`, everything else clean

- [ ] **Step 7: Commit**

```bash
git add web/src docs CHANGELOG.md && git commit -m "feat(webui): show the attention queue against its caps"
```
