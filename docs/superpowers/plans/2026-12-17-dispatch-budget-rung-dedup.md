# Budget Rung Deduplication Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The dispatch budget rung counts each `(message.id, requestId)` once, through the same `usage.Scanner` the Stats view uses, so rung and view report the same number. The budget constants are re-examined with a stated before/after.

**Architecture:**

- `dispatchrun.MeasureWindowUSD` switches from `usage.ScanTranscripts` + `usage.SumWindow` to `usage.Scanner.Scan` + a new `usage.SumEntries`.
- The old non-deduplicating scanner (`ScanTranscripts`, `scanFile`, `SumWindow`, `Turn`) is removed, so only one scanner exists.
- `docs/dispatch.md` states the before/after of the effective trip point.

**Tech Stack:** Go (stdlib).

**Spec:** [`docs/superpowers/specs/2026-12-17-dispatch-budget-rung-dedup-design.md`](../specs/2026-12-17-dispatch-budget-rung-dedup-design.md)

## Global Constraints

- **Lands after #452.** `internal/usage/scan.go` (`Scanner`, `Entry`) must be on `main`. Task 1 checks this first. If it is missing, stop and report; never write a second deduplicating scanner.
- Reuse #452's deduplication. Do not copy its logic.
- Logic lives in `internal/`. `cmd/bridge` only wires. No new Go modules.
- Stdlib `testing`, table-driven, hand-rolled fakes. `go test -race ./...`, `go vet ./...`, `gofmt -l .` (empty) and `golangci-lint run` must all be clean.
- `MeasureWindowUSD` keeps its signature and its fail-closed contract: an unreadable transcript root or ledger returns `0, false`, never a measured zero.
- The ledger side of the sum (`ledger.SumSince`) is unchanged.
- Do not change the default budget constants in `internal/dispatch/config.go`.

## Review Focus

1. **Fail closed:** a scan error still returns `(0, false)` (Task 2).
2. **Same number as the view:** the rung's sum for a fixture equals the Stats scanner's deduplicated sum (Task 2).
3. **No stray scanner:** `grep -rn "ScanTranscripts\|SumWindow\|usage.Turn"` finds nothing but docs history (Task 3).
4. **Before/after** in `docs/dispatch.md` matches the spec's table (Task 4).

---

### Task 1: `SumEntries`

**Files:** `internal/usage/sum.go`, `internal/usage/sum_test.go`

**Interfaces:**

```go
// SumEntries prices every entry in [from, to) — from inclusive, to exclusive.
func SumEntries(entries []Entry, p Pricing, from, to time.Time) float64
```

- [ ] **Step 0: Check the precondition.**

```bash
git fetch origin && git rebase origin/main
test -f internal/usage/scan.go && grep -q "type Scanner struct" internal/usage/scan.go
```

If this fails, #452 has not landed. Stop and report; do not continue.

- [ ] **Step 1: Write the failing test** in `internal/usage/sum_test.go`.

```go
package usage

import (
	"testing"
	"time"
)

func TestSumEntries_HalfOpenWindow_PricesFromInclusiveToExclusive(t *testing.T) {
	p := Pricing{"opus": {Output: 1e6}} // 1 USD per output token
	from := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	entries := []Entry{
		{At: from.Add(-time.Second), Model: "opus", Tokens: Tokens{Output: 1}}, // before
		{At: from, Model: "opus", Tokens: Tokens{Output: 1}},                   // inclusive
		{At: to.Add(-time.Second), Model: "opus", Tokens: Tokens{Output: 1}},   // inside
		{At: to, Model: "opus", Tokens: Tokens{Output: 1}},                     // exclusive
	}
	if got := SumEntries(entries, p, from, to); got != 2 {
		t.Errorf("want 2.0 (from inclusive, to exclusive), got %v", got)
	}
}

func TestSumEntries_AllFourTokenClasses_ArePriced(t *testing.T) {
	p := Pricing{"opus": {Input: 1e6, Output: 2e6, CacheRead: 3e6, CacheWrite: 4e6}}
	at := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	e := []Entry{{At: at, Model: "opus", Tokens: Tokens{Input: 1, Output: 1, CacheRead: 1, CacheWrite: 1}}}
	if got := SumEntries(e, p, at, at.Add(time.Second)); got != 10 {
		t.Errorf("want 1+2+3+4 = 10, got %v", got)
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/usage -run TestSumEntries`. Expected: FAIL (`undefined: SumEntries`).
- [ ] **Step 3: Implement** `internal/usage/sum.go`:

```go
package usage

import "time"

// SumEntries prices every entry in [from, to) — from inclusive, to exclusive.
// Entries are expected to come from Scanner.Scan, which has already
// deduplicated them, so each API call is priced once.
func SumEntries(entries []Entry, p Pricing, from, to time.Time) float64 {
	total := 0.0
	for _, e := range entries {
		if e.At.Before(from) || !e.At.Before(to) {
			continue
		}
		total += p.CostOf(e.Model, e.Tokens)
	}
	return total
}
```

- [ ] **Step 4:** Run `go test -race ./internal/usage`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(usage): SumEntries prices deduplicated scanner entries (#456)`.

### Task 2: Rung measures through the deduplicating scanner

**Files:** `internal/dispatchrun/budget.go`, `internal/dispatchrun/budget_test.go`

- [ ] **Step 1: Write the failing tests** appended to `internal/dispatchrun/budget_test.go` (reuse its imports; add `strings` if missing).

```go
func TestMeasureWindowUSD_DuplicateBlocks_CountedOnce(t *testing.T) {
	projects := t.TempDir()
	now := time.Now().UTC()
	// The same API call written as three content-block rows, two of them in a
	// second (forked) file: 1M output tokens of opus = 75 USD, once.
	line := `{"type":"assistant","timestamp":"` + now.Add(-time.Hour).Format(time.RFC3339) +
		`","requestId":"req_1","message":{"id":"msg_1","model":"claude-opus-4-7","usage":{"input_tokens":0,` +
		`"output_tokens":1000000,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	dir := filepath.Join(projects, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"a.jsonl": line + line, "b.jsonl": line} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, ok := MeasureWindowUSD(context.Background(), dispatch.DefaultConfig(),
		projects, filepath.Join(t.TempDir(), "usage.json"), now.Add(-5*time.Hour), now)

	if !ok {
		t.Fatal("measurement should be known")
	}
	if diff := got - 75.0; diff > 0.01 || diff < -0.01 {
		t.Errorf("want one call = 75, got %v (rows were double counted)", got)
	}
}

func TestMeasureWindowUSD_RowsWithoutIDs_AreEachCounted(t *testing.T) {
	projects := t.TempDir()
	now := time.Now().UTC()
	line := `{"type":"assistant","timestamp":"` + now.Add(-time.Hour).Format(time.RFC3339) +
		`","message":{"model":"claude-opus-4-7","usage":{"input_tokens":0,"output_tokens":1000000,` +
		`"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	dir := filepath.Join(projects, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(line+line), 0o600); err != nil {
		t.Fatal(err)
	}

	got, _ := MeasureWindowUSD(context.Background(), dispatch.DefaultConfig(),
		projects, filepath.Join(t.TempDir(), "usage.json"), now.Add(-5*time.Hour), now)

	if diff := got - 150.0; diff > 0.01 || diff < -0.01 {
		t.Errorf("rows with neither id are kept as they are: want 150, got %v", got)
	}
}
```

- [ ] **Step 2:** Run `go test ./internal/dispatchrun -run TestMeasureWindowUSD`. Expected: `DuplicateBlocks` FAILS with 225; the others pass.
- [ ] **Step 3: Implement.** In `MeasureWindowUSD` replace the scan and sum:

```go
	entries, err := (&usage.Scanner{Root: transcriptRoot}).Scan(ctx, from)
	// ... unchanged error handling and ledger load ...
	return usage.SumEntries(entries, pricing, from, to) + ledger.SumSince(from), true
```

  Rename the local `turns` to `entries`. Update the doc comment to say transcripts are deduplicated by `(message.id, requestId)` through the shared scanner, so the figure matches the cockpit Stats view.
- [ ] **Step 4:** Run `go test -race ./internal/dispatchrun ./cmd/bridge`. Expected: PASS, including the three pre-existing `TestMeasureWindowUSD_*` tests unmodified.
- [ ] **Step 5:** Commit `fix(dispatch): budget rung counts each transcript call once (#456)`.

### Task 3: Remove the non-deduplicating scanner

**Files:** `internal/usage/transcript.go`, `internal/usage/transcript_test.go`, `internal/usage/pricing.go`

- [ ] **Step 1: Confirm nothing else uses it.**

```bash
grep -rn "ScanTranscripts\|SumWindow\|usage\.Turn\|scanFile" --include=*.go .
```

Expected: only `internal/usage/transcript.go`, `transcript_test.go` and a comment in `pricing.go`.

- [ ] **Step 2: Port the tests.** In `internal/usage/transcript_test.go`, keep `writeTranscript` and `row` (#452's `scan_test.go` uses them). Rename the five tests `TestScanTranscripts*` to `TestScannerScan_*`, replacing `ScanTranscripts(ctx, root, since)` with `(&Scanner{Root: root}).Scan(ctx, since)`. `Entry` has the same `At`, `Model` and `Tokens` fields as `Turn`, so the assertions stay. Delete `TestSumWindowIsHalfOpen` (covered by `TestSumEntries_*`).
- [ ] **Step 3:** Run `go test ./internal/usage`. Expected: PASS against the scanner.
- [ ] **Step 4: Delete the dead code.** In `transcript.go` remove `Turn`, `transcriptRow`, `ScanTranscripts`, `scanFile` and `SumWindow`. Keep `maxLineBytes` and its comment, which `scan.go` uses. Drop the now-unused imports. In `pricing.go:5` change the comment's list to `LoadLedger and WriteLedger` and the scanner.
- [ ] **Step 5:** Run `go build ./... && go vet ./... && go test -race ./...`. Expected: green.
- [ ] **Step 6:** Commit `refactor(usage): drop the non-deduplicating transcript scanner (#456)`.

### Task 4: Recalibrate the constants and document before/after

**Files:** `docs/dispatch.md`, `CHANGELOG.md`, `TODO.md`, `docs/cockpit.md`

- [ ] **Step 1: `docs/dispatch.md`, "Usage-budget rung".** In the **Interactive** bullet add that rows are deduplicated by `(message.id, requestId)` because Claude Code writes one row per content block, each carrying the same usage, and that the Stats view uses the same scanner so both report one number.
- [ ] **Step 2: `docs/dispatch.md`, "Calibration".** Add a subsection "Deduplication changed the unit (#456)" with this table and text:

| | Before | After |
|---|---|---|
| Interactive sum for the same turns | raw, about 2.0 × real | real |
| `window_budget_usd` default | 12.0 | 12.0 (unchanged, never pinned) |
| `daytime_cap` / `mean_run_cost_usd` default | 0.80 / 2.0 | unchanged |
| Line the rung refuses at | $9.60 raw = about $4.8 real | $9.60 real |
| Setting that restores the old trip point | n/a | `window_budget_usd` = 12.0 / 2.0 = 6.0 |

  State the measurement: over the trailing 5 h, 24 h and 14 d on the dev host the raw sum was 2.02, 2.00 and 2.01 times the deduplicated one (#452 measured 1.93 over its own sample), and that `mean_run_cost_usd` is unaffected because the ledger counted each run once. State that the live `dispatch.json` runs with `budget_rung: false`, so nothing changes until the rung is switched on (#401). Step 2 of the existing procedure gets a note that `bridge dispatch status` now shows the deduplicated figure, so older readings in `TODO.md` are about 2× too high.
- [ ] **Step 3: `TODO.md`.** Under the "Calibrate `window_budget_usd`" item, add one line: readings before #456 were about 2× inflated (`$13.06` was about `$6.5` real); recalibrate against `/usage` with the deduplicated figure.
- [ ] **Step 4: `docs/cockpit.md`.** If the Stats section says the Stats numbers and the rung's differ because the rung does not deduplicate, delete that sentence (#452 spec "Consequences" carries it); otherwise nothing.
- [ ] **Step 5: `CHANGELOG.md`.** Under `[Unreleased]` → `Fixed`: the dispatch budget rung no longer counts one API call once per content block; it measured about twice the real usage (#456).
- [ ] **Step 6:** Commit `docs(dispatch): state the before/after of rung deduplication (#456)`.

### Task 5: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** Run `gofmt -l .` (expect empty), then `go vet ./...`, `golangci-lint run` and `go test -race ./...`. All must be green.
- [ ] **Step 2:** Run `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/bridge`. It must compile.
- [ ] **Step 3:** Run `grep -rn "ScanTranscripts\|SumWindow\|usage\.Turn" --include=*.go .`. It must print nothing.
- [ ] **Step 4:** Run `bridge dispatch status` against a copy of real transcripts (`BRIDGE_CLAUDE_PROJECTS`) and check that the used figure is about half of the one from the pre-change binary. Report both figures in the PR.
