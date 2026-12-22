# Dispatch `size:XL` Ranking Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` ranks `size:XL` issues after `size:L` and names the size `xl` in its reason and ladder output.

**Architecture:** `sizeRank` is the ladder's size rung and `sizeLabel` renders that rank for the operator. Both get one new case. `Order` and `Explain` already go through them and need no change.

**Tech Stack:** Go, stdlib `testing`.

**Spec:** `docs/superpowers/specs/2026-12-22-dispatch-size-xl-design.md`

## Global Constraints

- Label matching is case-insensitive: `size:XL` and `size:xl` behave the same.
- Unlabelled and unknown sizes keep rank 1, rendered `m`.
- Ranks of `size:s` (0), `size:m` (1) and `size:l` (2) do not change.
- No new dependencies; no change to `go.mod`.

## Review Focus

- `size:XL` older than `size:L`: L must still come first (age must not decide). Pinned by `TestOrder_XLOlderThanL_SortsAfterL`.
- Operator output for an L/XL pair must read `size: l vs xl`, not `l vs m`. Pinned by the new `Explain` row.
- Unknown size such as `size:huge` must stay medium. Pinned by `TestSizeRank`.

---

### Task 1: Rank and render `size:XL`

**Files:** `internal/dispatch/order.go`, `internal/dispatch/rank.go`, `internal/dispatch/order_test.go`, `internal/dispatch/rank_test.go`, `docs/dispatch.md`, `CHANGELOG.md`

- Modify: `internal/dispatch/order.go`
- Modify: `internal/dispatch/rank.go`
- Modify: `docs/dispatch.md`
- Modify: `CHANGELOG.md`
- Test: `internal/dispatch/order_test.go`
- Test: `internal/dispatch/rank_test.go`

**Interfaces:**
- Consumes: `sizeRank(labels []string) int`, `sizeLabel(labels []string) string`, `Order`, `Explain` (all existing, signatures unchanged)
- Produces: `sizeRank` may return 3; `Ladder.Size` may be `"xl"`

- [ ] **Step 1: Write the failing tests**

Append to `internal/dispatch/order_test.go`:

```go
func TestSizeRank(t *testing.T) {
	tests := []struct {
		name   string
		labels []string
		want   int
	}{
		{"S is rank 0", []string{"size:S"}, 0},
		{"M is rank 1", []string{"size:M"}, 1},
		{"L is rank 2", []string{"size:L"}, 2},
		{"XL is rank 3", []string{"size:XL"}, 3},
		{"xl is case-insensitive", []string{"size:xl"}, 3},
		{"unknown size falls back to medium", []string{"size:huge"}, 1},
		{"no labels falls back to medium", nil, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sizeRank(tt.labels); got != tt.want {
				t.Errorf("sizeRank(%v) = %d, want %d", tt.labels, got, tt.want)
			}
		})
	}
}

func TestOrder_XLOlderThanL_SortsAfterL(t *testing.T) {
	cs := []Candidate{
		{Repo: "a", Issue: forge.Issue{Number: 1, Labels: []string{"feat", "size:XL"}, Created: day("2026-01-01")}},
		{Repo: "b", Issue: forge.Issue{Number: 2, Labels: []string{"feat", "size:L"}, Created: day("2026-06-01")}},
	}
	got := Order(cs, nil)
	if got[0].Issue.Number != 2 {
		t.Fatalf("position 0: got #%d, want #2 (full order %v)", got[0].Issue.Number, numbers(got))
	}
}
```

In `internal/dispatch/rank_test.go`, add this row after the `"size"` row in the table of `TestExplain_AdjacentCandidates_NamesFirstDifferingRung`:

```go
		{
			name: "size xl renders as xl",
			a:    Candidate{Repo: "bridge", Issue: forge.Issue{Number: 1, Labels: []string{"size:L"}}},
			b:    Candidate{Repo: "bridge", Issue: forge.Issue{Number: 2, Labels: []string{"size:XL"}}},
			want: "size: l vs xl",
		},
```

and append this test, which pins the ladder value in `--json` and the journal:

```go
func TestExplain_XLCandidate_LadderSizeIsXL(t *testing.T) {
	c := Candidate{Repo: "bridge", Issue: forge.Issue{Number: 1, Labels: []string{"size:XL"}}}

	got := Explain([]Candidate{c}, nil)[0].Ladder.Size

	if got != "xl" {
		t.Errorf("Ladder.Size = %q, want %q", got, "xl")
	}
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/dispatch -run 'TestSizeRank|TestOrder_XL|TestExplain'`
Expected: FAIL. `sizeRank([size:XL]) = 1, want 3`, the same for `size:xl`; `position 0: got #1, want #2`; `Reason = "size: l vs m", want "size: l vs xl"`; `Ladder.Size = "m", want "xl"`.

- [ ] **Step 3: Implement the new size**

In `internal/dispatch/order.go`, add to the switch in `sizeRank`, after the `size:l` case:

```go
		case "size:xl":
			return 3
```

and change the first line of its doc comment to say `size:s|m|l|xl`.

In `internal/dispatch/rank.go`, add to the switch in `sizeLabel`, after `case 2`:

```go
	case 3:
		return "xl"
```

and change the `Ladder.Size` field comment to `// "s" | "m" | "l" | "xl"`.

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/dispatch`
Expected: `ok`

- [ ] **Step 5: Update the docs**

In `docs/dispatch.md`, replace the Size rung under `## Priority` with:

```markdown
4. **Size** — Issues labeled `size:s` sort first (rank 0), then `size:m` (rank 1), then `size:l` (rank 2), then `size:xl` (rank 3). Matching is case-insensitive. Unlabeled issues and unknown sizes default to rank 1 (medium).
```

and the size row of the label table with:

```markdown
| `size:s`, `size:m`, `size:l`, `size:xl` | Issue complexity estimate (small, medium, large, extra large) | Manual (operator) |
```

In `CHANGELOG.md`, add as the first entry under `## [Unreleased]` → `### Fixed`:

```markdown
- `bridge dispatch`: `size:XL` issues now rank after `size:L`. The label was
  unknown to the size rung, so it counted as medium and dispatched ahead of
  `size:L`. The reason line and `ladder.size` now say `xl`. (#513)
```

- [ ] **Step 6: Run the full checks**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, no vet or lint findings, every package `ok`.

- [ ] **Step 7: Commit**

```bash
git add internal/dispatch docs/dispatch.md CHANGELOG.md
git commit -m "fix(dispatch): rank size:XL after size:L" -m "Closes #513"
```
