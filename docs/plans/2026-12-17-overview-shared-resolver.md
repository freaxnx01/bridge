# Overview shared resolver + surfaced fetch failures Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fill the overview's issue tiers in `bridge-mcp` and `bridge serve`:
1. Resolve forge clients with the same caching resolver as the MCP tools.
2. Report per-repo failures in the Snapshot instead of dropping them.
3. Return an error when every repo fails.

**Architecture:** `internal/overview` gains `PartialIssuesError` and the
Snapshot fields `IssuesErr` / `IssuesSkipped`. `Build` records a partial
failure and aborts on any other error. In `cmd/bridge`:
- `fetchAllOpenIssues` takes a resolver and the set of forges that resolver
  serves.
- `overviewBuilder` replaces three duplicated `overview.Build` closures.
- `buildMCPDeps` builds one resolver and uses it for both `ClientFor` and
  `BuildOverview`.
- `runServe` reuses those `toolDeps` for `/api/overview`.
- nav stays on the env-based `clientFor`, through an adapter.

**Tech Stack:** Go stdlib, `testing` with hand-rolled fakes.

**Spec:** `docs/specs/2026-12-17-overview-shared-resolver-design.md`

## Global Constraints

- `internal/overview` must not import `internal/forge`, `internal/mcp` or
  `internal/remote`. It stays token-free.
- No new modules. Use hand-rolled fakes only (no testify, mockery or gomock).
- Error and message text never contains a token. It names only
  `<forge>/<owner>/<name>` and the client's error.
- `mcpForges = {"github", "forgejo"}` mirrors `clientForMCPWith`'s switch
  (`cmd/bridge/mcp.go:386-410`). `envForges = {"github", "gitlab", "forgejo"}`
  mirrors `clientFor`'s switch (`cmd/bridge/issues.go:80-96`).
- Leave these other `clientFor` callers untouched:
  - `nav.go` FetchIssues
  - `serve.go` ReposHandler.Issues
  - `dispatch*.go`
  - `lane_gate.go`
- Gates: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`,
  `go test -race ./...`, `govulncheck ./...`.

## Review Focus

- **Context cancelled mid-fetch.** Every list call errors, so every attempted
  repo fails. Expect an "all repos failed" error, not a hang or a
  partial-success snapshot. Pinned by `all fail` in Task 2.
- **Only ado/unsupported repos.** Zero repos are attempted. Expect `nil, nil`,
  so `Build` succeeds with an empty issues tier and the Inbox intact, not an
  error. Pinned by `unsupported forge skipped` / `zero repos` in Task 2.
- **The env adapter returns a typed nil.** If `envResolver` wraps a nil
  `forge.Client` into a non-nil `imcp.ForgeReader`, the nil check misses and
  the code panics on a nil client. Pinned by
  `TestEnvResolver_NoClient_ReturnsNilInterface` in Task 2.
- **A partial failure drops the issues that loaded.** `Build` must rank the
  issues returned alongside a `PartialIssuesError`. Pinned in Task 1.
- **A non-partial error is swallowed as partial.** A plain error must still
  abort `Build`. Pinned in Task 1.

---

### Task 1: overview — PartialIssuesError and Snapshot failure fields

**Files:** `internal/overview/overview.go`, `internal/overview/build_test.go`

**Interfaces:**
- Produces:
  - `type PartialIssuesError struct { Attempted, Failed int; First string }`
    with a pointer-receiver `Error() string` that returns
    `fmt.Sprintf("%d of %d repos failed to list issues; first: %s", Failed, Attempted, First)`
  - `Snapshot.IssuesErr string` and `Snapshot.IssuesSkipped int`, placed
    beside `RoadmapErr`, each with a doc comment

- [ ] **Step 1: Write the failing tests** in `internal/overview/build_test.go`

```go
func TestBuild_PartialIssuesError_KeepsIssuesAndRecordsFailure(t *testing.T) {
	now := time.Now()
	cfg := Config{
		Now: func() time.Time { return now },
		FetchIssues: func(_ context.Context) ([]Issue, error) {
			return []Issue{{Repo: "o/a", Title: "kept", Labels: []string{"bug"}, Updated: now}},
				&PartialIssuesError{Attempted: 3, Failed: 2, First: "github/o/b: no client configured"}
		},
	}
	snap, err := Build(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(snap.NeedsWeighting) != 1 || snap.NeedsWeighting[0].Title != "kept" {
		t.Errorf("needs-weighting = %+v, want [kept]", snap.NeedsWeighting)
	}
	if snap.IssuesSkipped != 2 {
		t.Errorf("IssuesSkipped = %d, want 2", snap.IssuesSkipped)
	}
	want := "2 of 3 repos failed to list issues; first: github/o/b: no client configured"
	if snap.IssuesErr != want {
		t.Errorf("IssuesErr = %q, want %q", snap.IssuesErr, want)
	}
}

func TestBuild_FetchIssuesPlainError_Aborts(t *testing.T) {
	sentinel := errors.New("all 2 repos failed to list issues")
	cfg := Config{FetchIssues: func(_ context.Context) ([]Issue, error) { return nil, sentinel }}
	if _, err := Build(context.Background(), cfg); !errors.Is(err, sentinel) {
		t.Fatalf("Build err = %v, want wrapping %v", err, sentinel)
	}
}

func TestBuild_NoFetchFailure_LeavesIssuesErrEmpty(t *testing.T) {
	cfg := Config{FetchIssues: func(_ context.Context) ([]Issue, error) { return nil, nil }}
	snap, err := Build(context.Background(), cfg)
	if err != nil || snap.IssuesErr != "" || snap.IssuesSkipped != 0 {
		t.Fatalf("snap=%+v err=%v, want no failure recorded", snap, err)
	}
}
```

- [ ] **Step 2: Run and confirm they fail**

Run: `go test ./internal/overview -run 'TestBuild_(PartialIssuesError|FetchIssuesPlainError|NoFetchFailure)'`
Expected: a compile failure (`undefined: PartialIssuesError`, no field `IssuesErr`).

- [ ] **Step 3: Implement.**
  - Add the type and the fields.
  - In `Build`, declare `var partial *PartialIssuesError`. When
    `errors.As(err, &partial)` is true, set `snap.IssuesErr = partial.Error()`
    and `snap.IssuesSkipped = partial.Failed`, then rank `issues` as usual.
  - Any other non-nil error keeps today's `return snap, fmt.Errorf("fetch issues: %w", err)`.
  - Update `Build`'s doc comment to say that a partial failure degrades and
    any other forge error aborts.

- [ ] **Step 4: Run the package tests**

Run: `go test -race ./internal/overview`
Expected: PASS, including the existing tests, which stay unchanged.

- [ ] **Step 5: Commit**

```bash
git add internal/overview/overview.go internal/overview/build_test.go
git commit -m "feat(overview): record partial issue-fetch failures in Snapshot (#324)"
```

### Task 2: cmd/bridge — resolver-driven fetchAllOpenIssues and shared overview wiring

**Files:** `cmd/bridge/nav.go`, `cmd/bridge/mcp.go`, `cmd/bridge/serve.go`, `cmd/bridge/overview_fetch_test.go`

**Interfaces:**
- Consumes: `overview.PartialIssuesError` (Task 1).
- Produces, in `cmd/bridge/nav.go` beside the existing `fetchAllOpenIssues`:
  - `func fetchAllOpenIssues(ctx context.Context, repos []core.Repo, forges map[string]bool, resolve func(forgeName, owner string) imcp.ForgeReader) ([]overview.Issue, error)`
  - `func overviewBuilder(forges map[string]bool, resolve func(forgeName, owner string) imcp.ForgeReader) func(context.Context) (overview.Snapshot, error)`.
    It discovers repos with `overviewRepos()` and calls `overview.Build` with
    the same `Environment`, `IdeasLabDir` and `FetchRoadmap` values used today.
  - `func envResolver(forgeName, _ string) imcp.ForgeReader`. It wraps
    `clientFor` and returns a **nil interface** when `clientFor` returns nil.
  - Package vars:
    - `mcpForges = map[string]bool{"github": true, "forgejo": true}` (in `mcp.go`)
    - `envForges = map[string]bool{"github": true, "gitlab": true, "forgejo": true}` (in `nav.go`)

    Both are read-only lookup tables. Add a comment that names the switch each
    one mirrors.

`fetchAllOpenIssues` behaves as follows:
- A repo whose `Forge` is not in `forges` is skipped and not counted.
- Each remaining repo is "attempted".
- A failure is a nil reader (`"<forge>/<owner>/<name>: no client configured"`)
  or a `ListOpenIssues` error (`"<forge>/<owner>/<name>: <err>"`).
- Return values:
  - attempted == 0: `nil, nil`
  - failed == attempted: `nil, fmt.Errorf("all %d repos failed to list issues; first: %s", attempted, first)`
  - failed > 0: `out, &overview.PartialIssuesError{Attempted, Failed, First}`
  - otherwise: `out, nil`

- [ ] **Step 1: Write the failing table-driven test** in new
  `cmd/bridge/overview_fetch_test.go`.

  - Use a hand-rolled `fakeIssueReader` that implements `imcp.ForgeReader`
    (`Name`, `ListRepos`, `ListOpenIssues`), with these fields:
    - `issues map[string][]forge.Issue`, keyed by repo name
    - `errs map[string]error`
  - Build a resolver from `map[string]imcp.ForgeReader` keyed by owner, where
    a missing key returns a nil interface.

```go
func TestFetchAllOpenIssues(t *testing.T) {
	gh := func(owner, name string) core.Repo { return core.Repo{Forge: "github", Owner: owner, Name: name} }
	ok := &fakeIssueReader{issues: map[string][]forge.Issue{"a": {{Title: "a1", URL: "u", Labels: []string{"bug"}}}}}
	bad := &fakeIssueReader{errs: map[string]error{"b": errors.New("boom")}}
	tests := []struct {
		name        string
		repos       []core.Repo
		readers     map[string]imcp.ForgeReader // by owner; missing => nil client
		wantTitles  []string
		wantPartial *overview.PartialIssuesError // nil => no partial error
		wantAllFail bool
	}{
		{name: "zero repos", repos: nil},
		{name: "unsupported forge skipped", repos: []core.Repo{{Forge: "ado", Owner: "p", Name: "x"}}},
		{name: "nil client", repos: []core.Repo{gh("o", "a"), gh("none", "z")},
			readers:     map[string]imcp.ForgeReader{"o": ok},
			wantTitles:  []string{"a1"},
			wantPartial: &overview.PartialIssuesError{Attempted: 2, Failed: 1, First: "github/none/z: no client configured"}},
		{name: "list error", repos: []core.Repo{gh("o", "a"), gh("e", "b")},
			readers:     map[string]imcp.ForgeReader{"o": ok, "e": bad},
			wantTitles:  []string{"a1"},
			wantPartial: &overview.PartialIssuesError{Attempted: 2, Failed: 1, First: "github/e/b: boom"}},
		{name: "mixed success", repos: []core.Repo{gh("o", "a"), gh("e", "b"), gh("none", "z"), {Forge: "ado", Owner: "p", Name: "x"}},
			readers:     map[string]imcp.ForgeReader{"o": ok, "e": bad},
			wantTitles:  []string{"a1"},
			wantPartial: &overview.PartialIssuesError{Attempted: 3, Failed: 2, First: "github/e/b: boom"}},
		{name: "all fail", repos: []core.Repo{gh("e", "b"), gh("none", "z")},
			readers: map[string]imcp.ForgeReader{"e": bad}, wantAllFail: true},
	}
	// For each case: call fetchAllOpenIssues(ctx, tt.repos, mcpForges, resolverFrom(tt.readers)).
	// - wantAllFail: err != nil, errors.As(err, &partial) is false, issues is nil, and
	//   err.Error() starts with "all 2 repos failed to list issues".
	// - wantPartial != nil: errors.As succeeds and *partial == *tt.wantPartial.
	// - otherwise: err == nil.
	// Titles of the returned issues == tt.wantTitles (in order); Repo is "o/a" for a1.
}

func TestEnvResolver_NoClient_ReturnsNilInterface(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("BRIDGE_GITHUB_API", "")
	if r := envResolver("github", "anyone"); r != nil {
		t.Fatalf("envResolver = %#v, want nil interface", r)
	}
}
```

- [ ] **Step 2: Run and confirm it fails**

Run: `go test ./cmd/bridge -run 'TestFetchAllOpenIssues|TestEnvResolver'`
Expected: a compile failure (wrong argument count to `fetchAllOpenIssues`,
`undefined: envResolver`, `undefined: mcpForges`).

- [ ] **Step 3: Implement `fetchAllOpenIssues` (new signature), `envResolver`,
  `envForges`, `mcpForges` and `overviewBuilder`** as specified in the
  Interfaces block. Update the doc comment on `fetchAllOpenIssues`.

- [ ] **Step 4: Rewire the three call sites**
  - `mcp.go` `buildMCPDeps`:
    - build `resolver := newCachingClientResolver(clientForMCP(roots))` once
    - set `ClientFor: resolver` and `BuildOverview: overviewBuilder(mcpForges, resolver)`
    - delete `buildOverviewSnapshot`
  - `serve.go` `runServe`:
    - move `toolDeps, err := buildMCPDeps()` and its error check above the
      `overviewH` literal
    - set `overviewH := &api.OverviewHandler{Build: toolDeps.BuildOverview}`
    - keep the `/api/tools/` handler's `toolDeps` use, and its comment, where
      it is
  - `nav.go`: replace the `BuildOverview` closure with
    `BuildOverview: overviewBuilder(envForges, envResolver)`.

- [ ] **Step 5: Run the package tests**

Run: `go test -race ./cmd/bridge ./internal/...`
Expected: PASS. `grep -n buildOverviewSnapshot cmd/bridge/*.go` prints nothing.

- [ ] **Step 6: Commit**

```bash
git add cmd/bridge/nav.go cmd/bridge/mcp.go cmd/bridge/serve.go cmd/bridge/overview_fetch_test.go
git commit -m "fix(overview): resolve clients like the MCP tools and surface fetch failures (#324)"
```

### Task 3: Changelog and quality gates

**Files:** `CHANGELOG.md`

- [ ] **Step 1: Add an entry under `## [Unreleased]` → `### Fixed`.** Create
  the subsection if it is missing. Entry text:

  `cross_forge_status` / `GET /api/overview`: issues now load with the per-owner
  direnv tokens the MCP tools use (they were always empty under `bridge-mcp`);
  per-repo fetch failures are reported in `IssuesErr` / `IssuesSkipped`, and a
  fetch where every repo fails returns an error instead of an empty overview (#324).

- [ ] **Step 2: Run all gates**

Run:
`test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run && go test -race ./... && go run golang.org/x/vuln/cmd/govulncheck@latest ./...`
Expected: every command exits 0.

- [ ] **Step 3: Commit**

```bash
git add CHANGELOG.md
git commit -m "docs(changelog): note overview resolver fix (#324)"
```

### Task 4: Post-deploy verification (operator)

**Files:** none (verification only)

- [ ] **Step 1:** Do this after the release is deployed to the `bridge-mcp`
  host: call the MCP tool `cross_forge_status`.

  Expected:
  - `NeedsWeighting` is non-empty, because no `value/N` labels exist today.
  - `IssuesErr` is empty, or names only repos whose tokens are genuinely
    missing.

  Paste the counts into the PR or the issue.
