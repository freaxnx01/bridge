# Budget rung measures pipeline spend only — Implementation Plan

> **For agentic workers:** implement task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The dispatch usage-budget rung counts only the runs `bridge dispatch` booked in its ledger. Claude Code transcripts on the host no longer count.

**Architecture:** `dispatchrun.MeasureWindowUSD` shrinks to "load ledger, sum since `from`". `cmd/bridge` stays thin wiring. `usage.SumEntries` loses its caller and goes. `usage.Scanner` stays for the Stats view.

**Tech Stack:** Go (stdlib `testing`, hand-rolled fakes), Cobra.

**Spec:** [`docs/superpowers/specs/2026-12-22-dispatch-budget-pipeline-spend-design.md`](../specs/2026-12-22-dispatch-budget-pipeline-spend-design.md)

## Global Constraints

- **Depends on #456.** Task 1 checks that it is on `main` and stops if not. Do not redo or revert its deduplication.
- Unchanged: config keys and default values, window and shoulder timing, skip reason strings, `dispatch status` text format, JSON field names.
- Fail closed: an unreadable ledger returns `(0, false)`, never a measured zero.
- No new Go modules. Logic in `internal/`, `cmd/bridge` only wires.
- The test changes below follow from a confirmed behaviour change (#432). Change no other existing assertion.
- Before the PR: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all clean.

---

### Task 1: Measure the ledger only

**Files:** `internal/dispatchrun/budget.go`, `internal/dispatchrun/budget_test.go`, `cmd/bridge/dispatch.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/dispatch_test.go`

**Interfaces:**

- Produces: `dispatchrun.MeasureWindowUSD(ledgerPath string, from time.Time) (float64, bool)`
- Produces: `measureWindowUSD(from time.Time) (float64, bool)` and `previewBudget(cfg dispatch.Config, at, now time.Time) (float64, bool)` in `cmd/bridge`

- [ ] **Step 0: Precondition.** Run `grep -n 'usage.SumEntries' internal/dispatchrun/budget.go`. If it prints nothing, #456 is not on this branch: **stop, change nothing, and report "blocked on #456"**.

- [ ] **Step 1: Write the failing test** in `cmd/bridge/dispatch_test.go`:

```go
func TestRunDispatchStatus_HostTranscripts_DoNotCountAgainstBudget(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	projects := t.TempDir()
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", projects)
	now := time.Now().UTC()

	// An interactive turn worth 75 USD: 1M opus output tokens.
	line := `{"type":"assistant","timestamp":"` + now.Add(-time.Hour).Format(time.RFC3339) +
		`","message":{"model":"claude-opus-4-7","usage":{"input_tokens":0,"output_tokens":1000000,` +
		`"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	if err := os.MkdirAll(filepath.Join(projects, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "proj", "a.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dispatchLedgerPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	var l usage.Ledger
	l.Append(usage.Run{At: now, Repo: "bridge", Issue: 432, EstUSD: 2})
	if err := usage.WriteLedger(dispatchLedgerPath(), l); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatal(err)
	}

	if out := buf.String(); !strings.Contains(out, "used $2.00 of $9.60") {
		t.Errorf("only the dispatched run may count:\n%s", out)
	}
}
```

- [ ] **Step 2: Run it and confirm it fails.** `go test ./cmd/bridge -run HostTranscripts`. Expected: FAIL, the output shows `used $77.00`.

- [ ] **Step 3: Replace `internal/dispatchrun/budget_test.go`** with:

```go
package dispatchrun

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/usage"
)

func TestMeasureWindowUSD_LedgerRuns_SumsThoseSinceFrom(t *testing.T) {
	ledgerPath := filepath.Join(t.TempDir(), "usage.json")
	now := time.Now().UTC()
	var l usage.Ledger
	l.Append(usage.Run{At: now.Add(-6 * time.Hour), Repo: "bridge", Issue: 1, EstUSD: 100})
	l.Append(usage.Run{At: now.Add(-time.Hour), Repo: "bridge", Issue: 2, EstUSD: 2})
	l.Append(usage.Run{At: now.Add(-time.Minute), Repo: "bridge", Issue: 3, EstUSD: 3})
	if err := usage.WriteLedger(ledgerPath, l); err != nil {
		t.Fatal(err)
	}

	got, ok := MeasureWindowUSD(ledgerPath, now.Add(-5*time.Hour))

	if !ok || got != 5 {
		t.Errorf("want 5 from the two runs inside the window, got=%v ok=%v", got, ok)
	}
}

func TestMeasureWindowUSD_MissingLedger_IsZeroNotUnknown(t *testing.T) {
	got, ok := MeasureWindowUSD(filepath.Join(t.TempDir(), "absent.json"), time.Now().Add(-5*time.Hour))

	if !ok || got != 0 {
		t.Errorf("a fresh install has measured zero usage, not unknown: got=%v ok=%v", got, ok)
	}
}

func TestMeasureWindowUSD_UnreadableLedger_IsUnknown(t *testing.T) {
	// Corrupt ledger: readable file, invalid JSON.
	ledgerPath := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(ledgerPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, ok := MeasureWindowUSD(ledgerPath, time.Now().Add(-5*time.Hour))

	if ok {
		t.Error("a corrupt ledger must report unknown so the rung fails closed")
	}
}
```

- [ ] **Step 4: Replace `internal/dispatchrun/budget.go`** with:

```go
package dispatchrun

import (
	"log/slog"
	"time"

	"github.com/freaxnx01/bridge/internal/usage"
)

// MeasureWindowUSD sums the pipeline spend booked in the run ledger at or after
// from. Host transcripts do not count: interactive sessions are not what a
// dispatch costs (#432). The bool reports whether the number can be trusted:
// false means fail closed, and is never the same as a measured zero.
func MeasureWindowUSD(ledgerPath string, from time.Time) (float64, bool) {
	ledger, err := usage.LoadLedger(ledgerPath)
	if err != nil {
		slog.Warn("dispatch: cannot read the usage ledger — guarded dispatch will be blocked", "error", err)
		return 0, false
	}
	return ledger.SumSince(from), true
}
```

- [ ] **Step 5: Rewire `cmd/bridge/dispatch.go`.** Replace the `measureWindowUSD` function and its comment with:

```go
// measureWindowUSD sums the pipeline spend this host booked since from.
func measureWindowUSD(from time.Time) (float64, bool) {
	return dispatchrun.MeasureWindowUSD(dispatchLedgerPath(), from)
}
```

In `runTick` the call becomes `usedUSD, usedKnown = measureWindowUSD(timing.MeasureFrom)`.
In `runDispatchStatus` it becomes `usedUSD, usedKnown := measureWindowUSD(measureFrom)`, and in that function's doc comment `local sources only (transcripts + the run ledger)` becomes `the local run ledger only`.

- [ ] **Step 6: Rewire `cmd/bridge/pipeline.go`.** Change the signature to `func previewBudget(cfg dispatch.Config, at, now time.Time) (float64, bool)`, its last line to `return measureWindowUSD(from)`, and the caller in `previewTick` to `previewBudget(cfg, dispatch.NextActingInstant(cfg, now), now)`.

- [ ] **Step 7: Run** `go build ./... && go test -race ./internal/dispatchrun ./cmd/bridge`. Expected: PASS. `transcriptRoot` stays: `serve.go` uses it.

- [ ] **Step 8: Commit.** `fix(dispatch): budget rung counts pipeline spend only (#432)`

### Task 2: Remove the unused sum and correct the comments

**Files:** `internal/usage/sum.go`, `internal/usage/sum_test.go`, `internal/usage/scan.go`, `internal/usage/pricing.go`, `internal/dispatch/budget.go`

- [ ] **Step 1:** Run `git grep -n 'SumEntries' -- '*.go'`. Only `sum.go` and `sum_test.go` may match. If another caller exists, keep both files and skip to Step 3.

- [ ] **Step 2:** `git rm internal/usage/sum.go internal/usage/sum_test.go`

- [ ] **Step 3:** In `internal/usage/scan.go`, the last sentence of the `Entry` comment ("It is also what the dispatch budget rung measures, so rung and report price the same turns.") is removed.

- [ ] **Step 4:** In `internal/usage/pricing.go`, replace the first paragraph of the package comment with:

```go
// Package usage measures Claude subscription consumption. It has two sources:
// Claude Code's local transcripts, which the cockpit's Stats view reports, and a
// ledger of pipeline runs bridge dispatched itself, which the dispatch budget
// rung measures.
```

- [ ] **Step 5:** In `internal/dispatch/budget.go`, change the `UsedUSD` field comment to `// trailing-window pipeline spend from the run ledger`.

- [ ] **Step 6: Run** `gofmt -l . ; go vet ./... && go test -race ./internal/...`. Expected: no gofmt output, PASS.

- [ ] **Step 7: Commit.** `refactor(usage): drop the unused transcript sum (#432)`

### Task 3: Documentation

**Files:** `docs/dispatch.md`, `docs/cockpit.md`, `CHANGELOG.md`, `TODO.md`

- [ ] **Step 1: `docs/dispatch.md`, section "Usage-budget rung".** Replace everything from the first paragraph up to "The rung runs **ahead of**" with:

```markdown
The usage-budget rung limits how much pipeline spend `bridge dispatch` puts into one 5-hour subscription window.

It measures one local source: the ledger of runs `bridge dispatch` itself dispatched, each priced at a calibrated `mean_run_cost_usd`. It lives at `~/.cache/bridge/usage.json` and keeps **15 days** of runs: the rung sums only its trailing `window_hours`, but the cockpit's weekly usage view reads the previous weekly window, which reaches up to 14 days back.

Claude Code sessions on the dispatch host (interactive work, `/enrich`, autopilot) do **not** count (#432). Counting them kept the rung exhausted all day on a busy host. The rung therefore no longer reserves headroom for the operator, even where both share one subscription.
```

- [ ] **Step 1b:** In the same file, reword the text that still says the rung protects the operator. The timing rules do not change.
  - In the paragraph "The rung runs **ahead of**", replace "it protects the operator, not the machine, so once" with "once".
  - In the paragraph "The shoulder exists because", replace "hands the operator a window that is already spent — exactly the headroom the rung is meant to reserve." with "carries its spend into the daytime window." and replace "are budgeted against the operator's morning." with "are budgeted as part of the daytime window."

- [ ] **Step 1c:** In the same file, in the `budget.pricing` row of the config table, append to the description: "; affects the cockpit's Stats view only, the rung prices runs at `mean_run_cost_usd` (#432)".

- [ ] **Step 2:** In the same file, in "**Fail closed.**", replace `(unreadable transcripts, a corrupt ledger, or nonsensical budget config)` with `(a corrupt or unreadable ledger, or nonsensical budget config)`.

- [ ] **Step 3:** Replace the whole "## Calibration" section, including "### Deduplication changed the unit (#456)", up to the next `##` heading with:

```markdown
## Calibration

`window_budget_usd` and `mean_run_cost_usd` are empirical constants. There is no API reporting the subscription window's remaining headroom.

1. Compare the `**Cost:**` figures in recent run-report comments with `mean_run_cost_usd` and adjust.
2. Set `window_budget_usd` to the pipeline spend you accept per window. The rung refuses at `window_budget_usd × daytime_cap`, so that line divided by `mean_run_cost_usd` is the number of dispatches per window. The defaults (12.0, 0.80, 2.0) allow four.
3. Change both together: a `mean_run_cost_usd` above the line refuses every dispatch.

Readings noted before #432 included host transcripts and are not comparable.
```

- [ ] **Step 4:** In "## Known approximations", in the "Hand-labelled" bullet, replace "The operator doing that by hand is present and aware." with "`/gh:implement` is such a hand label." and add this bullet:

```markdown
- **A run is booked at the estimate, not its real cost.** Real costs can be several times `mean_run_cost_usd`.
```

- [ ] **Step 5: `docs/cockpit.md`.** In the "Turns are deduplicated" bullet, remove the sentence starting "The dispatch budget rung reads the same scanner (#456)" and replace it with `The dispatch budget rung does not read transcripts (#432), so its figure is not comparable with these.`

- [ ] **Step 6: `CHANGELOG.md`, `[Unreleased]`.** Add under `### Changed` (create the heading if missing):

```markdown
- `bridge dispatch`: the usage-budget rung counts **pipeline spend only**, the
  runs in its ledger. Claude Code sessions on the host no longer count, so they
  can no longer refuse every dispatch with `budget-exhausted`. Config keys and
  defaults are unchanged. (#432)
```

In the same section, in the #452 entry replace "the dispatch budget rung reads the same scanner since #456, so the two report one number." with "the dispatch budget rung does not read them (#432).", and delete the unreleased #456 entry under `### Fixed`.

- [ ] **Step 7: `TODO.md`.** Delete the two open calibration items about the usage-budget rung (the `/usage` comparison and "Decide whether the rung is too tight for a working day") and add in their place:

```markdown
- [ ] **Calibrate `mean_run_cost_usd` and `window_budget_usd`** from run-report
      costs (`docs/dispatch.md`, "Calibration"), then turn `budget_rung` back on
      in the host's `dispatch.json`.
```

- [ ] **Step 8: Run** `grep -rn -i 'transcript' docs/dispatch.md`. Every remaining match must say transcripts do not count.

- [ ] **Step 9: Commit.** `docs(dispatch): rung measures pipeline spend only (#432)`

### Task 4: Final verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` prints nothing.
- [ ] **Step 2:** `go vet ./...` and `golangci-lint run` are clean.
- [ ] **Step 3:** `go test -race ./...` passes.
- [ ] **Step 4:** `GOOS=windows go build ./...` compiles.
