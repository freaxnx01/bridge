# Lane gate trailing YAML comment — Implementation Plan

**Goal:** `agentYAMLOptsIntoAIMerge` accepts `ai-review-ai-merge: true  # comment`
while still rejecting a commented-out line, fixing the spurious `auto→hitl`
downgrade (#429).

**Architecture:** One regex change in `internal/dispatchrun/gate.go`, driven by
new rows in the existing table-driven test. No new files, no dependencies.

**Global Constraints:** stdlib `testing` only; `gofmt -l .` empty, `go vet ./...`,
`golangci-lint run`, `go test -race ./...` all green.

---

### Task 1: Failing tests for trailing comments

**Files:** `internal/dispatchrun/gate_test.go`

- [ ] **Step 1: Write the failing test** — add these rows to the `tests` table in
  `TestAgentYAMLOptsIntoAIMerge`, after the `"mentioned in a comment"` row:

```go
		{"trailing comment", "    with:\n      ai-review-ai-merge: true  # flipped after #1429\n", true},
		{"trailing comment single space", "    with:\n      ai-review-ai-merge: true # note\n", true},
		{"hash without preceding space", "    with:\n      ai-review-ai-merge: true#note\n", false},
		{"disabled with trailing comment", "    with:\n      ai-review-ai-merge: false  # not yet\n", false},
```

- [ ] **Step 2: Run and confirm the two `true` rows fail**

Run: `go test ./internal/dispatchrun -run TestAgentYAMLOptsIntoAIMerge -v`
Expected: FAIL on `trailing_comment` and `trailing_comment_single_space`; the
other rows pass.

### Task 2: Accept an optional trailing comment

**Files:** `internal/dispatchrun/gate.go`

- [ ] **Step 1: Change the regex** at `gate.go:26`:

```go
var aiMergeRE = regexp.MustCompile(`(?m)^[^\S\n]*ai-review-ai-merge:[^\S\n]*true(?:[^\S\n]+#[^\n]*)?[^\S\n]*$`)
```

- [ ] **Step 2: Extend the doc comment** above `aiMergeRE` with one sentence:

```go
// A trailing YAML comment ("true  # note") is accepted, as YAML itself does;
// a commented-out line ("# ai-review-ai-merge: true") is not.
```

- [ ] **Step 3: Run the test**

Run: `go test ./internal/dispatchrun -run TestAgentYAMLOptsIntoAIMerge -v`
Expected: PASS, all rows.

- [ ] **Step 4: Commit**

```bash
git add internal/dispatchrun/gate.go internal/dispatchrun/gate_test.go
git commit -m "fix(dispatch): accept trailing YAML comment in lane gate" -m "Closes #429"
```

### Task 3: Full verification

**Files:** none (verification only)

- [ ] Run `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`,
  `go test -race ./...` — all clean.
