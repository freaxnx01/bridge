# Dispatch honours the per-instance repo scope Implementation Plan (#427)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` reads the same `repos.json` scope as `bridge serve`. It drops out-of-scope repos before any forge call, journals what it hid, and fails closed on a malformed file with no last good copy.

**Architecture:** `runTick` takes discovery over from `fetchRepoInputs`. It partitions the discovered repos with the helper serve already uses (`partitionRepos`, built on `scope.Scope.Allows` from #414) and fetches only the in-scope set. The retry pass, the lane gate and `--dry-run`/`--json` all consume that set. A last good copy of the scope is persisted in `cacheRoot()`, because each tick is a fresh process.

**Tech Stack:** Go stdlib (`encoding/json`, `os`, `path`, `log/slog`, `testing`, `net/http/httptest`), Cobra.

**Spec:** [`docs/specs/2026-12-17-dispatch-repo-scope-design.md`](../specs/2026-12-17-dispatch-repo-scope-design.md)

## Global Constraints

- **Prerequisite:** #414 must be merged. Use its `internal/scope` (`Scope{Exclude, Include}`, `Parse`, `Allows`, `Active`) and `cmd/bridge/serve_scope.go` (`repoScopePath`, `scopedRepos`) as they are. Do **not** create them.
- **Scope file:** the one `repoScopePath()` returns (`$XDG_CONFIG_HOME/bridge-serve/repos.json`, else `~/.config/bridge-serve/repos.json`).
- **Last good cache:** `filepath.Join(cacheRoot(), "repo-scope-last-good.json")`, holding the JSON of `scope.Scope`.
- **No file, or no `scope` key:** behaviour identical to today. No warnings, and `scope_hidden: 0`.
- **Malformed file:** use the last good cache if one exists, and warn. With no cache, `runTick` returns an error before any discovery or fetch, so the tick exits non-zero and journals `outcome: error`.
- **Journal fields (additive only):** `scope_path` (string, omitempty), `scope_hidden` (`*int`, omitempty, set on every tick that reached discovery), `warnings` (`[]string`, omitempty).
- **Copy:**
  - `lane "<name>" matches no in-scope repo`
  - `no scope: all discovered repos`
  - `repo scope <path> malformed (<err>) — using last good scope`
  - `repo scope <path> malformed (<err>) — ticks refuse to run` (status only)
- **Hidden count and lane warnings:** count GitHub repos only, since dispatch is GitHub-only. Lane warnings are emitted only when the scope is `Active()`.
- **Read-only paths:** `--dry-run` and `dispatch status` never write or remove the cache.
- **Checks:** no new modules and no testify. `gofmt -l .` must be empty, and `go vet ./...`, `golangci-lint run` and `go test -race ./...` must be clean.

## Review Focus

- A malformed file with an `--auto` tick outside every window: the tick must still be `outside_window` with no error. The scope is read after the window gate (Task 3 test `TestRunDispatch_OutsideWindow_MalformedScope_NoError`).
- A scope file that is deleted after a good read: the cache must be removed, so a later malformed file refuses to run instead of resurrecting the old scope (Task 2 test `TestRememberDispatchScope_None_RemovesCache`).
- `--dry-run` with a good file must not write the cache (Task 3 test `TestRunDispatch_DryRun_DoesNotWriteScopeCache`).
- An owner whose case differs (`FreaxNX01`): serve and dispatch must agree (Task 2 table row).
- The retry pass must never touch an out-of-scope repo. The counting fake fails on any request for a hidden repo's path (Task 3).

---

### Task 1: Prerequisite check — #414 is on main

**Files:** none (verification only)

- [ ] **Step 1:** Run `test -f internal/scope/scope.go && grep -q 'func repoScopePath' cmd/bridge/serve_scope.go && grep -q 'func scopedRepos' cmd/bridge/serve_scope.go && echo ok`. Expected: `ok`.
- [ ] **Step 2:** If it does not print `ok`, **stop**. Comment on the issue: "#414 (internal/scope + serve_scope.go) is not on main yet — #427 builds on it." Do not create those files here.

---

### Task 2: Shared partition and dispatch scope resolution

**Files:** `cmd/bridge/serve_scope.go`, `cmd/bridge/dispatch_scope.go`, `cmd/bridge/dispatch_scope_test.go`

**Interfaces:**
- Consumes: `scope.Parse`, `scope.Scope.Allows`, `scope.Scope.Active`, `repoScopePath()`, `scopedRepos(discover, allows)`, `cacheRoot()`.
- Produces:
  - `func partitionRepos(repos []core.Repo, allows func(forgeName, owner, name string) bool) (in, hidden []core.Repo)`. Order is preserved. #414's `scopedRepos` is rewritten to return `in` from this function, with unchanged behaviour.
  - `type dispatchScope struct { Scope scope.Scope; Path, Source, Warning string }`. `Source` is one of the consts `scopeSourceFile = "file"`, `scopeSourceNone = "none"`, `scopeSourceLastGood = "last-good"`.
  - `func dispatchScopeLastGoodPath() string`
  - `func resolveDispatchScope(path, lastGoodPath string) (dispatchScope, error)`. This is read-only. It uses `os.ReadFile`: `errors.Is(err, fs.ErrNotExist)` → none; otherwise `scope.Parse`. A parse or read failure falls back to the cache. With no usable cache it returns `fmt.Errorf("repo scope %s: %w (no last good scope — refusing to tick)", path, err)`.
  - `func rememberDispatchScope(lastGoodPath string, ds dispatchScope) error`. It writes the cache on `file` (atomic: temp file + rename, mkdir parent), removes it on `none` (ignoring not-exist), and does nothing on `last-good`.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/dispatch_scope_test.go`:

```go
func TestResolveDispatchScope_MissingFile_None(t *testing.T) {
	dir := t.TempDir()
	ds, err := resolveDispatchScope(filepath.Join(dir, "repos.json"), filepath.Join(dir, "lg.json"))
	if err != nil || ds.Source != scopeSourceNone || ds.Scope.Active() || ds.Warning != "" {
		t.Fatalf("got %+v, %v", ds, err)
	}
}

func TestResolveDispatchScope_Malformed_ColdStart_Errors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "repos.json")
	writeTestFile(t, p, `{`)
	if _, err := resolveDispatchScope(p, filepath.Join(dir, "lg.json")); err == nil {
		t.Fatal("cold start with a malformed file must refuse")
	}
}

func TestResolveDispatchScope_Malformed_WithLastGood_KeepsAndWarns(t *testing.T) {
	dir := t.TempDir()
	p, lg := filepath.Join(dir, "repos.json"), filepath.Join(dir, "lg.json")
	writeTestFile(t, p, `{"scope":{"exclude":["github:freaxnx01/*"]}}`)
	good, err := resolveDispatchScope(p, lg)
	if err != nil {
		t.Fatal(err)
	}
	if err := rememberDispatchScope(lg, good); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, p, `{`)
	ds, err := resolveDispatchScope(p, lg)
	if err != nil || ds.Source != scopeSourceLastGood || ds.Scope.Allows("github", "freaxnx01", "x") {
		t.Fatalf("got %+v, %v", ds, err)
	}
	if !strings.Contains(ds.Warning, "malformed") || !strings.Contains(ds.Warning, "using last good scope") {
		t.Fatalf("warning = %q", ds.Warning)
	}
}

func TestRememberDispatchScope_None_RemovesCache(t *testing.T) {
	dir := t.TempDir()
	p, lg := filepath.Join(dir, "repos.json"), filepath.Join(dir, "lg.json")
	writeTestFile(t, p, `{"scope":{"exclude":["github:o/*"]}}`)
	ds, err := resolveDispatchScope(p, lg)
	if err != nil {
		t.Fatal(err)
	}
	if err := rememberDispatchScope(lg, ds); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if ds, err = resolveDispatchScope(p, lg); err != nil || ds.Source != scopeSourceNone {
		t.Fatalf("got %+v, %v", ds, err)
	}
	if err := rememberDispatchScope(lg, ds); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, p, `{`)
	if _, err := resolveDispatchScope(p, lg); err == nil {
		t.Fatal("a deleted scope must not be resurrected from the cache")
	}
}

// TestScope_ServeAndDispatch_SameDecision is the AC's "one function" check.
func TestScope_ServeAndDispatch_SameDecision(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	writeTestFile(t, repoScopePath(), `{"scope":{"exclude":["github:freaxnx01/*"],
		"include":["github:freaxnx01/bridge","github:freaxnx01/ai-instructions","github:freaxnx01/agent-workflow"]}}`)
	all := []core.Repo{
		{Forge: "github", Owner: "freaxnx01", Name: "bridge"},
		{Forge: "github", Owner: "FreaxNX01", Name: "Agent-Workflow"},
		{Forge: "github", Owner: "freaxnx01", Name: "ai-instructions"},
		{Forge: "github", Owner: "freaxnx01", Name: "StringKing"},
		{Forge: "github", Owner: "acme", Name: "tool"},
		{Forge: "forgejo", Owner: "freaxnx01", Name: "StringKing"},
	}
	ds, err := resolveDispatchScope(repoScopePath(), filepath.Join(t.TempDir(), "lg.json"))
	if err != nil {
		t.Fatal(err)
	}
	dispatchIn, _ := partitionRepos(all, ds.Scope.Allows)
	s, _ := scope.Load(repoScopePath())
	serveIn, err := scopedRepos(func() ([]core.Repo, error) { return all, nil }, s.Allows)()
	if err != nil || !reflect.DeepEqual(dispatchIn, serveIn) || len(serveIn) != 5 {
		t.Fatalf("dispatch=%v serve=%v err=%v", dispatchIn, serveIn, err)
	}
}
```

`writeTestFile` is a helper that does `os.MkdirAll(filepath.Dir(p))` and `os.WriteFile`, failing the test on error. Reuse an existing helper in `cmd/bridge` if one exists.

- [ ] **Step 2:** Run `go test ./cmd/bridge -run 'DispatchScope|ServeAndDispatch'`. Expected: FAIL to compile.
- [ ] **Step 3:** Implement `partitionRepos` in `serve_scope.go` and make `scopedRepos` call it. Then implement `dispatch_scope.go` to match the Interfaces above.
- [ ] **Step 4:** Run `go test -race ./cmd/bridge -run 'Scope|Repos'`. Expected: PASS, with #414's `TestScopedRepos_*` still green.
- [ ] **Step 5:** Commit `feat(dispatch): resolve the repo scope with a persisted last good copy (#427)`.

---

### Task 3: Tick honours the scope; journal fields; lane warnings

**Files:** `internal/dispatch/lane.go`, `internal/dispatch/lane_test.go`, `internal/dispatch/journal.go`, `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_scope_test.go`

**Interfaces:**
- Consumes: Task 2's `resolveDispatchScope`, `rememberDispatchScope`, `dispatchScopeLastGoodPath`, `partitionRepos`, and `repoScopePath`.
- Produces:
  - `func UnmatchedLanes(lanes []Lane, repos []string) []string` in `internal/dispatch/lane.go`. It returns the names of lanes, in config order, for which `matchesRepo` is false against every bare name in `repos`.
  - `JournalRecord` gains `ScopePath string json:"scope_path,omitempty"`, `ScopeHidden *int json:"scope_hidden,omitempty"` and `Warnings []string json:"warnings,omitempty"`.
  - `fetchRepoInputs(ctx context.Context, repos []core.Repo, bots []string) ([]dispatch.RepoInput, error)`. Discovery moves out of this function into `runTick`.
  - `func laneScopeWarnings(lanes []dispatch.Lane, inScope []core.Repo, active bool) []string`. It returns `lane "<name>" matches no in-scope repo` per unmatched lane, considers only GitHub repos, and returns nil when `!active`.

- [ ] **Step 1: Write the failing tests.**

In `internal/dispatch/lane_test.go`:

```go
func TestUnmatchedLanes(t *testing.T) {
	lanes := []Lane{{Name: "auto", Repos: []string{"game-*"}}, {Name: "hitl", Repos: []string{"bridge", "x"}}}
	if got := UnmatchedLanes(lanes, []string{"bridge", "agent-workflow"}); !reflect.DeepEqual(got, []string{"auto"}) {
		t.Fatalf("got %v", got)
	}
	if got := UnmatchedLanes(lanes, nil); len(got) != 2 {
		t.Fatalf("no repos: every lane unmatched, got %v", got)
	}
}
```

In `cmd/bridge/dispatch_scope_test.go`, add an integration test modelled on `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel` (`dispatch_test.go:207`). It uses one repos root holding four fake clones under `github/freaxnx01/public/`: `bridge`, `ai-instructions`, `agent-workflow` and `StringKing`. Extend `writeFakeGithubRepo` or add a multi-repo variant.

```go
func TestRunDispatch_Scope_FetchesOnlyInScopeRepos(t *testing.T) {
	// the fake server counts requests per repo path segment and t.Errorf's on any
	// request under /repos/freaxnx01/StringKing/ (fresh, retry, lane gate alike);
	// each in-scope repo serves one eligible issue so labels are actually applied.
	// scope file: #414's example (exclude github:freaxnx01/*, include the three).
	// dispatch.json: lanes [{"name":"auto","repos":["game-*"]},{"name":"default","repos":["*"]}]
	// assertions after runDispatch (live, not dry-run):
	//   requests for StringKing == 0; each of the three in-scope repos got ≥1 issues GET
	//   no POST to any StringKing label endpoint
	//   journal record: scope_path == repoScopePath(), *scope_hidden == 1,
	//   repos lists exactly the three, warnings == [`lane "auto" matches no in-scope repo`]
	//   cache file dispatchScopeLastGoodPath() now exists
}

func TestRunDispatch_Scope_DryRunAndJSON_SameRepoSet(t *testing.T) {
	// same fixture, --dry-run --json: journal `repos` equals the live test's set,
	// every decision's owner/repo is in-scope, StringKing requests == 0
}

func TestRunDispatch_DryRun_DoesNotWriteScopeCache(t *testing.T) {
	// good scope file, --dry-run → dispatchScopeLastGoodPath() does not exist afterwards
}

func TestRunDispatch_MalformedScope_ColdStart_RefusesWithoutFetching(t *testing.T) {
	// scope file `{`, no cache; fake server t.Errorf's on ANY request
	// runDispatch returns non-nil; journal record outcome == "error", error mentions
	// "refusing to tick"; zero requests
}

func TestRunDispatch_MalformedScope_WithLastGood_KeepsAndWarns(t *testing.T) {
	// pre-write the cache with the example scope; scope file `{`
	// tick succeeds, StringKing requests == 0, journal warnings contains
	// "using last good scope"
}

func TestRunDispatch_OutsideWindow_MalformedScope_NoError(t *testing.T) {
	// --auto, schedule with no window covering now (copy the setup of
	// TestRunDispatchAutoOutsideWindowSkipsBeforeFetching, dispatch_test.go:355);
	// scope file `{` → runDispatch returns nil, outcome "outside_window"
}

func TestRunDispatch_NoScopeFile_Unchanged(t *testing.T) {
	// existing single-repo fixture, no repos.json: same labels as before,
	// journal *scope_hidden == 0, warnings empty, scope_path == repoScopePath()
}
```

Write these as real tests with the assertions listed in the comments. The comments say what to assert, not optional prose.

- [ ] **Step 2:** Run `go test ./internal/dispatch -run UnmatchedLanes` and `go test ./cmd/bridge -run 'RunDispatch_(Scope|DryRun_DoesNot|MalformedScope|OutsideWindow_Malformed|NoScopeFile)'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - `UnmatchedLanes` and the journal fields in `internal/dispatch`.
  - In `runTick`, after the window gate (`dispatch.go:255`) and before `fetchRepoInputs`:
    1. Resolve the scope. On error, return it.
    2. Set `rec.ScopePath`.
    3. Append the scope warning to `rec.Warnings` and print it to `cmd.ErrOrStderr()`.
    4. Call `discoverAllRoots()`, then `partitionRepos(all, ds.Scope.Allows)`.
    5. Set `rec.ScopeHidden` to the number of hidden repos with `Forge == "github"`.
    6. Call `laneScopeWarnings(cfg.Lanes, in, ds.Scope.Active())` and add each warning to `rec.Warnings` and stderr once.
    7. Call `fetchRepoInputs(ctx, in, cfg.PipelineBots)`.

    After `applyDecisionsBooked` on a live tick (not `dispatchDryRun`), call `rememberDispatchScope`. On error, `slog.Warn("dispatch: cannot remember repo scope", "error", err)` and leave the tick's result unchanged.
  - `fetchRepoInputs` drops its `discoverAllRoots()` call. Update its existing callers and tests.
- [ ] **Step 4:** Run `go test -race ./internal/dispatch ./cmd/bridge`. Expected: PASS, with every existing dispatch test unchanged.
- [ ] **Step 5:** Commit `feat(dispatch): drop out-of-scope repos before any forge call (#427)`.

---

### Task 4: `bridge dispatch status` shows the scope and lane warnings

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_scope_test.go`

**Interfaces:**
- Consumes: `resolveDispatchScope`, `partitionRepos`, `laneScopeWarnings`, `discoverAllRoots`.
- Produces: the status JSON gains `Scope *scopeStatusJSON json:"scope"` and `Warnings []string json:"warnings,omitempty"`. Here `scopeStatusJSON{Path, Source string; Exclude, Include []string; Hidden int; Error string}` uses the json names `path`, `source`, `exclude`, `include`, `hidden` and `error,omitempty`.

- [ ] **Step 1: Write the failing tests.**

```go
func TestRunDispatchStatus_Scope_TextAndWarnings(t *testing.T) {
	// fixture: 4 clones, the example scope, lane auto: game-*
	// text output contains "scope: " + repoScopePath(), "1 repos hidden" (or "1 repo hidden"),
	// and `warning: lane "auto" matches no in-scope repo`
}

func TestRunDispatchStatus_NoScope(t *testing.T) {
	// no repos.json → output contains "no scope: all discovered repos", no "warning:"
}

func TestRunDispatchStatus_MalformedColdStart_SaysTicksRefuse(t *testing.T) {
	// `{`, no cache → status returns nil and output contains "ticks refuse to run"
}

func TestRunDispatchStatusJSON_CarriesScope(t *testing.T) {
	// --json with the example scope → scope.source == "file", scope.hidden == 1,
	// warnings == [`lane "auto" matches no in-scope repo`]
}
```

- [ ] **Step 2:** Run `go test ./cmd/bridge -run 'RunDispatchStatus'`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement this in `runDispatchStatus` with a helper `dispatchScopeStatus(cfg dispatch.Config) (scopeStatusJSON, []string)` so the function stays short. A resolve error fills `Error` plus `Source: "refused"` and never fails the command. Status never calls `rememberDispatchScope`. Print the scope line before `last tick:` and the warnings after the lane lines.
- [ ] **Step 4:** Run `go test -race ./cmd/bridge`. Expected: PASS, with `TestRunDispatchStatusJSON` (`dispatch_test.go:87`) still green.
- [ ] **Step 5:** Commit `feat(dispatch): show the repo scope and unmatched lanes in status (#427)`.

---

### Task 5: Docs, spec addendum, changelog, full verification

**Files:** `docs/dispatch.md`, `docs/cockpit.md`, `docs/specs/2026-07-27-bridge-dispatcher-design.md`, `CHANGELOG.md`

- [ ] **Step 1:** Update `docs/dispatch.md`:
  - "What it does" (line ~13): "every GitHub repo" becomes "every GitHub repo in this instance's repo scope".
  - Under Config, add a "Repo scope" subsection covering:
    - the file path (shared with serve; link `docs/cockpit.md#repo-scope`)
    - that `dispatch.json` lanes and `repo_priority` only select among in-scope repos
    - the lane warning
    - the fail-closed rule
    - the cache file `~/.cache/bridge/repo-scope-last-good.json`, and that deleting `repos.json` clears it
  - Journal schema: describe `scope_path`, `scope_hidden` and `warnings`, and add them to the example record.
  - Subcommands: add the status scope line and warnings.
- [ ] **Step 2:** In `docs/cockpit.md` "Repo scope" (added by #414), replace any statement that dispatch is unaffected with: the scope bounds both serve and `bridge dispatch`. Serve fails open on a malformed file, while dispatch refuses on a cold start.
- [ ] **Step 3:** Append to `docs/specs/2026-07-27-bridge-dispatcher-design.md` a section `## Addendum 2026-12-17 — repo scope (#427)`. It should say that dispatch reads every GitHub repo **in the per-instance scope**, and link the new spec. Do not edit the original text.
- [ ] **Step 4:** Add a `CHANGELOG.md` `[Unreleased]` → `Added` entry: "`bridge dispatch` honours the per-instance repo scope from `repos.json` (#427)".
- [ ] **Step 5:** Run `gofmt -l .` (expect empty), `go vet ./...`, `golangci-lint run` and `go test -race ./...`. Expected: all clean.
- [ ] **Step 6:** Commit `docs(dispatch): document the repo scope bounding dispatch (#427)`.
