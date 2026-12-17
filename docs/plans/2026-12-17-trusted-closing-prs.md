# Trusted closing PRs Implementation Plan (#410)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Only PRs opened by a trusted pipeline identity hold, gate or block an issue; foreign closing PRs are surfaced on cards and in the dispatch journal instead.

**Architecture:** One exported predicate `dispatch.TrustedAuthor` plus a splitter `dispatch.ClosingPRs` in the pure `internal/dispatch` package. `HasOpenPR`, `Eligible`, `StateFor` and `CollectCandidates` take the bot list explicitly (like `AttemptCount`/`AgentPRs` already do). The cockpit and the journal carry foreign PR numbers as an additive `[]int` field; the Svelte cards render a badge.

**Tech Stack:** Go (stdlib `testing`, table tests, no testify), Svelte 5 + vitest + @testing-library/svelte.

**Spec:** `docs/specs/2026-12-17-trusted-closing-prs-design.md`

## Global Constraints

- Empty bot list means `dispatch.DefaultPipelineBot` (`github-actions[bot]`) alone — everywhere, via `dispatch.TrustedAuthor` only.
- Login matching is case-insensitive (`strings.EqualFold`).
- Env parsing stays in `pipelineBots` (`cmd/bridge/merge.go`); no new config key, no package-level state.
- Journal and API JSON changes are add-only: `foreign_prs` (journal, `omitempty`), `foreignPRs` (cards, `omitempty`). Never rename existing fields.
- Nothing is written to a foreign PR (no comment, label, close).
- Hand-rolled fakes only; tests named `TestFunc_State_Expected`.
- After every task: `gofmt -l .` empty, `go vet ./...`, `go test -race ./...` green.

## Review Focus

- A PR whose author login differs only in case from a configured bot (`GitHub-Actions[bot]`) is trusted — covered in Task 1.
- A PR with an empty `Author` (forge returned none) is foreign, not trusted — covered in Task 1.
- `BRIDGE_PIPELINE_BOTS` unset: cockpit merge card still trusts `github-actions[bot]` after `isTrusted` is removed — covered in Task 2.
- One trusted and one foreign PR both closing a merge-candidate issue: Merge still renders, foreign PR shows as note — covered in Task 2.
- A foreign PR closing *another* issue (`Fixes #44` vs issue 43) produces no badge — covered in Task 1 (`ForeignPRNumbers`).

---

### Task 1: Trust predicate and author-aware HasOpenPR

**Files:** `internal/dispatch/attempts.go`, `internal/dispatch/eligible.go`, `internal/dispatch/eligible_test.go`, `internal/dispatch/retry.go`, `internal/dispatch/retry_test.go`, `internal/dispatch/tick.go`, `internal/dispatch/tick_test.go`, `internal/dispatch/order.go`, `internal/dispatch/evaluate.go`, `internal/dispatch/rank_test.go`, `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_test.go`, `cmd/bridge/dispatch_retry.go`, `cmd/bridge/dispatch_retry_test.go`, `internal/cockpit/board.go`, `internal/cockpit/inbox.go`, `internal/cockpit/collector.go`

**Interfaces:**
- Produces:
  - `func TrustedAuthor(bots []string, login string) bool` — empty `bots` ⇒ `[]string{DefaultPipelineBot}`; `EqualFold`. Replaces unexported `trustedAuthor`; `AttemptCount` and `AgentPRs` call it and drop their own fallback blocks.
  - `func ClosingPRs(prs []forge.PullRequest, issue int, bots []string) (trusted, foreign []forge.PullRequest)`
  - `func ForeignPRNumbers(prs []forge.PullRequest, issue int, bots []string) []int` — nil when none.
  - `func HasOpenPR(prs []forge.PullRequest, issueNumber int, bots []string) bool` — `len(trusted) > 0`.
  - `func Eligible(i forge.Issue, activeMilestone string, prs []forge.PullRequest, bots []string) (bool, string)`
  - `func StateFor(i forge.Issue, comments []forge.Comment, runs []forge.WorkflowRun, prs []forge.PullRequest, bots []string, now time.Time) IssueState`
  - `func CollectCandidates(repos []RepoInput, bots []string) []Candidate` — sets `Candidate.ForeignPRs`.
  - `Candidate.ForeignPRs []int` (new field in `order.go`).
  - `cockpit.Input.Bots []string` (new field, `board.go`).

- [ ] **Step 1: Write the failing tests** in `internal/dispatch/eligible_test.go`

```go
const pipelineBot = DefaultPipelineBot

func TestTrustedAuthor(t *testing.T) {
	cases := []struct {
		name  string
		bots  []string
		login string
		want  bool
	}{
		{"default when empty", nil, "github-actions[bot]", true},
		{"case-insensitive", []string{"freaxnx01-pipeline[bot]"}, "Freaxnx01-Pipeline[bot]", true},
		{"configured list replaces default", []string{"freaxnx01-pipeline[bot]"}, "github-actions[bot]", false},
		{"stranger", nil, "spammer", false},
		{"empty login is never trusted", nil, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := TrustedAuthor(c.bots, c.login); got != c.want {
				t.Errorf("TrustedAuthor(%v, %q) = %v, want %v", c.bots, c.login, got, c.want)
			}
		})
	}
}

func TestClosingPRs_SplitsByAuthor(t *testing.T) {
	prs := []forge.PullRequest{
		{Number: 1, Author: pipelineBot, Body: "Closes #41"},
		{Number: 2, Author: "spammer", Body: "Fixes #41"},
		{Number: 3, Author: "spammer", Body: "Fixes #44"},
		{Number: 4, Author: "", Body: "Resolves #41"},
	}
	trusted, foreign := ClosingPRs(prs, 41, nil)
	if len(trusted) != 1 || trusted[0].Number != 1 {
		t.Errorf("trusted = %+v, want [#1]", trusted)
	}
	if got := ForeignPRNumbers(prs, 41, nil); !slices.Equal(got, []int{2, 4}) {
		t.Errorf("ForeignPRNumbers = %v, want [2 4]", got)
	}
	if got := ForeignPRNumbers(prs, 99, nil); got != nil {
		t.Errorf("ForeignPRNumbers for unrelated issue = %v, want nil", got)
	}
}
```

In `TestEligible`, give the existing `"has open PR"` fixture `Author: pipelineBot` (deliberate spec change — spec A3: a PR without a trusted author no longer holds) and add:

```go
{"foreign PR only does not hold", base, "v2 search",
	[]forge.PullRequest{{Number: 409, Author: "spammer", Body: "Fixes #41"}},
	true, ""},
```

Change the loop call to `Eligible(c.issue, c.milestone, c.prs, nil)`.

In `internal/dispatch/retry_test.go` `TestStateFor_NextAction`: give `"an open PR already closes it"` `Author: DefaultPipelineBot`, add

```go
{"a foreign PR does not gate the retry",
	[]forge.Comment{botMarker(rateLimit, retryT0)}, nil,
	[]forge.PullRequest{{Number: 409, Author: "spammer", Body: "Closes #43"}},
	ActionRetry, "rate_limit, retries exhausted"},
```

and call `StateFor(issue, tc.comments, tc.runs, tc.prs, nil, retryNow)`.

In `internal/dispatch/tick_test.go` add:

```go
func TestCollectCandidates_ForeignPR_EligibleWithForeignPRs(t *testing.T) {
	r := RepoInput{Forge: "github", Owner: "o", Name: "r",
		Issues: []forge.Issue{{Number: 41, Body: "d\n## Implementation Plan\n- s"}},
		PRs:    []forge.PullRequest{{Number: 409, Author: "spammer", Body: "Fixes #41"}}}
	got := CollectCandidates([]RepoInput{r}, nil)
	if len(got) != 1 || !slices.Equal(got[0].ForeignPRs, []int{409}) {
		t.Fatalf("got %+v, want one candidate with ForeignPRs [409]", got)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/dispatch/`
Expected: build failure (`undefined: TrustedAuthor`, wrong argument count).

- [ ] **Step 3: Implement the Produces list above in `internal/dispatch`**

Rewrite the `HasOpenPR` doc comment: only trusted pipeline PRs hold; foreign closing PRs are reported via `ForeignPRNumbers` (issue #410). `evaluate.go:145` passes `in.Config.PipelineBots` to `CollectCandidates`. Update every other existing test call site in `internal/dispatch` (`rank_test.go`, and `cmd/bridge/dispatch_test.go` for `fillCandidateComments`) to pass `nil` bots; where a fixture PR is meant to hold, give it `Author: DefaultPipelineBot`.

- [ ] **Step 4: Thread bots through the callers so the module builds**

- `cmd/bridge/dispatch.go`: `fillCandidateComments(ctx, gh, in, bots)`; it calls `CollectCandidates(…, bots)`; `fetchRepoInputs` passes its `bots`.
- `cmd/bridge/dispatch_retry.go`: `StateFor(i, comments, runs, r.PRs, bots, now)`; `retryCandidate(r, i, reason, bots)` sets `ForeignPRs: dispatch.ForeignPRNumbers(r.PRs, i.Number, bots)`.
- `internal/cockpit/board.go`: `Input.Bots`; `classifyIssues`/`gate` take `bots` and call `Eligible(i, active, rd.PRs, bots)`.
- `internal/cockpit/inbox.go`: `StateFor(…, in.Bots, in.Now)`.
- `internal/cockpit/collector.go`: `rebuildLocked` sets `Bots: c.src.Bots` on `Input`; `commentTargets(rd, c.src.Bots)` passes them to `CollectCandidates`.

Add to `cmd/bridge/dispatch_retry_test.go` a case asserting a retry candidate built with a foreign PR on the repo carries `ForeignPRs` `[409]`.

- [ ] **Step 5: Run the full suite**

Run: `gofmt -l . && go vet ./... && go test -race ./...`
Expected: no gofmt output, all packages `ok`.

- [ ] **Step 6: Commit**

```bash
git add internal/dispatch cmd/bridge internal/cockpit
git commit -m "fix(dispatch): only trusted pipeline PRs hold or gate an issue"
```

### Task 2: Cockpit cards carry foreign PRs; one trust predicate

**Files:** `internal/cockpit/board.go`, `internal/cockpit/board_test.go`, `internal/cockpit/inbox.go`, `internal/cockpit/inbox_test.go`, `internal/cockpit/merge.go`, `internal/cockpit/merge_test.go`, `internal/cockpit/collector_test.go`

**Interfaces:**
- Consumes: `dispatch.TrustedAuthor`, `dispatch.ClosingPRs`, `dispatch.ForeignPRNumbers`, `Candidate.ForeignPRs`, `Input.Bots` (Task 1).
- Produces: `IssueCard.ForeignPRs []int \`json:"foreignPRs,omitempty"\``, `InboxCard.ForeignPRs []int \`json:"foreignPRs,omitempty"\``.

- [ ] **Step 1: Write the failing tests**

`board_test.go`:

```go
func TestBuildBoard_ForeignClosingPR_ReadyWithBadge(t *testing.T) {
	// wired GitHub repo, enriched issue 41, PR 409 by "spammer" with "Fixes #41"
	b := BuildBoard(Input{Repos: []RepoData{rd}})
	// want: issue 41 in b.Ready, card.ForeignPRs == []int{409}, not in b.Held
}

func TestBuildBoard_TrustedClosingPR_HeldWithOpenPR(t *testing.T) {
	// same, PR author dispatch.DefaultPipelineBot
	// want: issue 41 in b.Held with Reason "open PR", ForeignPRs nil
}
```

(Build `rd` with the existing helpers in `board_test.go` used by `TestBuildBoard_EligibleOnWiredGithub_InReady`.)

`inbox_test.go`:

```go
func TestBuildInbox_RetryWithForeignPR_RetryCardWithForeignPRs(t *testing.T) {
	// ai-implement + ai:failed issue 43, rate_limit marker, PR 409 by "spammer" "Closes #43"
	// want: card Kind retry (not human "open PR"), ForeignPRs [409]
}
```

`collector_test.go` (next to the existing `ReasonSeveralPRs` test at ~line 1094):

```go
func TestCollector_MergeCard_TrustedPlusForeignPR_MergeRendersWithNote(t *testing.T) {
	// ai:done issue, one trusted PR + one foreign PR both "Closes #N", evidence green
	// want: card.Reason != ReasonSeveralPRs, card.Merge.CanMerge == true, card.ForeignPRs == [foreign number]
}
```

`merge_test.go`:

```go
func TestLatestVerdict_NoBotsConfigured_TrustsDefaultBot(t *testing.T) {
	// verdict comment by "github-actions[bot]", bots nil → verdict returned (non-nil)
}
func TestClosingPipelinePRs_NoBotsConfigured_TrustsDefaultBot(t *testing.T) {
	// PR by "github-actions[bot]" "Closes #5", bots nil → 1 PR
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/cockpit/`
Expected: FAIL (`ForeignPRs` undefined; default-bot tests return nothing).

- [ ] **Step 3: Implement**

- Delete `isTrusted`; `LatestVerdict` uses `dispatch.TrustedAuthor`; `ClosingPipelinePRs` returns the `trusted` half of `dispatch.ClosingPRs`.
- `gate` sets `ForeignPRs: dispatch.ForeignPRNumbers(rd.PRs, i.Number, bots)` on Held/Needs cards; `readyCards` copies `c.ForeignPRs` onto each Ready card (both branches).
- `classify` and `mergeCard` set `InboxCard.ForeignPRs` from `dispatch.ForeignPRNumbers(rd.PRs, i.Number, in.Bots)` (`mergeCard` gains a `bots` parameter).

- [ ] **Step 4: Run the full suite**

Run: `gofmt -l . && go vet ./... && go test -race ./...`
Expected: all `ok`.

- [ ] **Step 5: Commit**

```bash
git add internal/cockpit
git commit -m "feat(cockpit): show foreign closing PRs on board and inbox cards"
```

### Task 3: Journal records foreign closing PRs per candidate

**Files:** `internal/dispatch/journal.go`, `cmd/bridge/dispatch_journal.go`, `cmd/bridge/dispatch_journal_test.go`

**Interfaces:**
- Consumes: `Candidate.ForeignPRs` (Task 1).
- Produces: `JournalDecision.ForeignPRs []int \`json:"foreign_prs,omitempty"\``.

- [ ] **Step 1: Write the failing test** in `cmd/bridge/dispatch_journal_test.go`

```go
func TestJournalDecisions_ForeignPRs_Carried(t *testing.T) {
	ds := []dispatch.Decision{
		{Candidate: dispatch.Candidate{Owner: "o", Repo: "r", Issue: forge.Issue{Number: 41}, ForeignPRs: []int{409}}},
		{Candidate: dispatch.Candidate{Owner: "o", Repo: "r", Issue: forge.Issue{Number: 42}}},
	}
	got := journalDecisions(ds, true)
	if !slices.Equal(got[0].ForeignPRs, []int{409}) || got[1].ForeignPRs != nil {
		t.Fatalf("got %v / %v", got[0].ForeignPRs, got[1].ForeignPRs)
	}
	raw, _ := json.Marshal(got[1])
	if bytes.Contains(raw, []byte("foreign_prs")) {
		t.Errorf("empty foreign_prs must be omitted: %s", raw)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./cmd/bridge/ -run TestJournalDecisions_ForeignPRs`
Expected: build failure (`ForeignPRs` unknown on `JournalDecision`).

- [ ] **Step 3: Add the field and map `c.ForeignPRs` in `journalDecisions`**

- [ ] **Step 4: Run the full suite**

Run: `go test -race ./...`
Expected: all `ok`.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/journal.go cmd/bridge/dispatch_journal.go cmd/bridge/dispatch_journal_test.go
git commit -m "feat(dispatch): journal foreign closing PRs per candidate"
```

### Task 4: Foreign-PR badge in the web cards

**Files:** `web/src/lib/components/IssueCard.svelte`, `web/src/lib/components/IssueCard.test.js`, `web/src/lib/components/InboxCard.svelte`, `web/src/lib/components/InboxCard.test.js`, `web/src/lib/components/MergeCard.svelte`, `web/src/lib/components/MergeCard.test.js`

**Interfaces:**
- Consumes: `card.foreignPRs: number[] | undefined` (Task 2); `prUrl(repo, pr)` from `web/src/lib/inbox.js`.

- [ ] **Step 1: Write the failing tests** (one pair per component, using each test file's existing `card(...)` factory)

```js
describe('foreign PR badge', () => {
  it('links each foreign closing PR', () => {
    render(IssueCard, { card: card({ foreignPRs: [409] }), action: 'dispatch' })
    const link = screen.getByText('foreign PR #409')
    expect(link.getAttribute('href')).toBe('https://github.com/o/r/pull/409')
    expect(link.closest('.foreign')).not.toBeNull()
  })
  it('renders nothing without foreign PRs', () => {
    render(IssueCard, { card: card(), action: 'dispatch' })
    expect(document.querySelector('.foreign')).toBeNull()
  })
})
```

Same two cases for `InboxCard` and `MergeCard` with their own render props.

- [ ] **Step 2: Run to verify failure**

Run: `cd web && npx vitest run src/lib/components`
Expected: FAIL (`Unable to find an element with the text: foreign PR #409`).

- [ ] **Step 3: Render** `{#if card.foreignPRs?.length}<div class="foreign">…</div>{/if}` with one `<a href={prUrl(card.repo, n)} target="_blank" rel="noopener noreferrer">foreign PR #{n}</a>` per number, styled muted/warning from existing CSS variables. In `InboxCard`/`MergeCard` place it outside the `<button>` (links inside a button are invalid).

- [ ] **Step 4: Run the web suite**

Run: `cd web && npx vitest run`
Expected: all pass.

- [ ] **Step 5: Commit**

```bash
git add web/src/lib/components
git commit -m "feat(ui): badge foreign closing PRs on cockpit cards"
```

### Task 5: Document the rule

**Files:** `docs/dispatch.md`, `docs/cockpit.md`, `CHANGELOG.md`

- [ ] **Step 1: `docs/dispatch.md`** — rule 7 (line ~73): only an open PR by a trusted pipeline identity (`BRIDGE_PIPELINE_BOTS`, unset = `github-actions[bot]`, case-insensitive) holds; a foreign closing PR (any other author, including a hand-written one) does not hold, shows as a `foreign PR #N` badge and as `foreign_prs` on the journal decision. Same note on row 15c and the retry paragraph (~line 331). Add `foreign_prs` to the journal field list.
- [ ] **Step 2: `docs/cockpit.md`** — Held definition (~line 150, ~202): `open PR` means a trusted PR; merge card (~line 99): foreign PRs never count toward `several open PRs` and appear as a note; card shapes (~line 253): `foreignPRs?` on `/api/pipeline` issue cards and `/api/inbox` cards; `BRIDGE_PIPELINE_BOTS` (~line 525) now also governs Held/retry gating.
- [ ] **Step 3: `CHANGELOG.md`** — under `[Unreleased]` → `### Fixed`: "Foreign PRs whose body says `Fixes #N` no longer hold dispatch, retry or merge of an issue; they show as a badge and in the dispatch journal (#410)."
- [ ] **Step 4: Commit**

```bash
git add docs/dispatch.md docs/cockpit.md CHANGELOG.md
git commit -m "docs(dispatch): only trusted pipeline PRs hold an issue"
```

### Task 6: Final verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` → no output
- [ ] **Step 2:** `go vet ./...` → clean
- [ ] **Step 3:** `golangci-lint run` → clean
- [ ] **Step 4:** `go test -race ./...` → all `ok`
- [ ] **Step 5:** `cd web && npx vitest run` → all pass
- [ ] **Step 6:** `grep -rn "isTrusted\|trustedAuthor(" --include=*.go internal cmd` → no hits (single predicate)
