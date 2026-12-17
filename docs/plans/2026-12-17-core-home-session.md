# core: start a session in the home directory — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `$HOME` is a launch target next to the repos. There is a pinned `~ (home)` picker row, a `bridge --home` shortcut, and `bridge launch --home`. All of them use a reserved tmux slot `~home` and never run a pre-launch `git pull`.

**Architecture:** A new `resolveHomeTarget` builds the existing `launchTarget` struct for `$HOME` (`IsHome: true`, `Slot: core.HomeSlotID`). `finalizeLaunch` skips the sync for home targets. Agent resolution and launch emission are extracted from the repo path into shared helpers, so the preflight `--home` route, the picker row and `bridge launch --home` reuse them unchanged.

**Tech Stack:** Go, Cobra, stdlib `testing`. No new dependencies.

**Spec:** [`docs/specs/2026-12-17-core-home-session-design.md`](../specs/2026-12-17-core-home-session-design.md)

## Global Constraints

- **No new Go modules.** No `testify`/`mockery`/`gomock`. Use subprocess tests via `bridgeCmd` (`cmd/bridge/main_test.go:98`) and the existing fakes `fakeTmux`/`launchEnv` (`cmd/bridge/launch_test.go:21`) and `writeFakeGit`.
- **Do not modify existing tests.** All existing preflight/picker/launch tests must stay green unchanged.
- **Never sync `$HOME`.** The home path must not invoke `git` at all, even without `BRIDGE_NO_SYNC`.
- **Never MRU-touch `$HOME`.**
- Slot id is exactly `~home` (`core.HomeSlotID`). The display/repo name is `home`.
- `--home` together with `-w/--worktree` → stderr message + exit 2, before any side effect.
- Lower layers return errors; only command/preflight entry points print to stderr and exit, matching the existing `preflightOpen` / `runLaunch` style.
- Tests are table-driven where there are several cases. Names follow `TestFunc_StateUnderTest_ExpectedBehavior`. Isolate `HOME` with `t.TempDir()` passed as `HOME=` in the subprocess env.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `golangci-lint run` clean, `go test -race ./...` green.
- Do not touch `.github/workflows/`, `internal/nav/`, `internal/herdr/` or `bridge-bot/`.

## Review Focus

- **A `git` call against `$HOME`.** Every home path (picker, `--home`, `launch --home`) must leave a fake-git log empty. Covered in Tasks 1, 2, 3.
- **Slot collision.** `~home` must never equal any `core.SlotID(repo, wt)`, and a repo named `home` must still launch in slot `home`. Covered in Task 1.
- **Picker regression.** Repo rows keep their order and labels. The home row is first and unsorted. Covered in Task 3.
- **`launch` arg validation happens before side effects.** No tmux call and no slot write on a rejected `--home` combination. Covered in Task 4.

---

### Task 1: Home slot id, home launch target, no-sync finalize

**Files:** `internal/core/slot.go`, `internal/core/slot_test.go`, `cmd/bridge/home.go`, `cmd/bridge/launch_target.go`, `cmd/bridge/home_test.go`

**Interfaces:**
- Produces in `internal/core/slot.go`: `const HomeSlotID = "~home"` with a doc comment explaining why `~` cannot collide with a repo slot.
- Produces in `cmd/bridge/launch_target.go`: field `IsHome bool` on `launchTarget`. Also `func resolveAgent(agentName string) (spec agents.AgentSpec, name string, ok bool, err error)`, extracted verbatim from the agent block of `resolveLaunchTarget` (explicit `--agent` wins, else `resolveDefaultAgent()`; an unknown explicit agent returns `errAgentLookup`). `resolveLaunchTarget` calls it, and its behaviour is unchanged.
- Produces in `cmd/bridge/home.go`: `const homeRepoName = "home"` and `func resolveHomeTarget(agentName string) (launchTarget, error)`, which returns `launchTarget{Repo: core.Repo{Name: homeRepoName, Path: home}, WorkDir: home, Slot: core.HomeSlotID, IsHome: true, …agent fields}`. `home` comes from `os.UserHomeDir()`, and its error is wrapped as `fmt.Errorf("resolve home directory: %w", err)`.
- Changes `finalizeLaunch` (`cmd/bridge/launch_target.go:98`): when `t.IsHome`, skip `maybePreLaunchSync`. Label, relabel hook and slot upsert are unchanged.

- [ ] **Step 1: Write the failing tests**

`internal/core/slot_test.go`: add `TestHomeSlotID_LegalRepoNames_NeverCollide`. It is table-driven over legal repo/worktree pairs, where repo names match `[A-Za-z0-9._-]+`: `("home","")`, `("home","x")`, `("_home","")`, `("a.b","")`, `("home","home")`. For each pair, assert `SlotID(repo, wt) != HomeSlotID`. Add one more assertion that a real repo named `home` keeps its own slot: `SlotID("home","") == "home"`.

`cmd/bridge/home_test.go`:

```go
func TestResolveHomeTarget_ExplicitAgent_TargetsHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BRIDGE_DEFAULT_AGENT", "")
	got, err := resolveHomeTarget("claude")
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkDir != home || got.Repo.Path != home || got.Repo.Name != "home" {
		t.Errorf("dir/repo: %+v", got)
	}
	if got.Slot != core.HomeSlotID || !got.IsHome || !got.HasAgent || got.AgentName != "claude" {
		t.Errorf("slot/agent: %+v", got)
	}
}

func TestResolveHomeTarget_NoAgentNoEnv_HasAgentFalse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BRIDGE_DEFAULT_AGENT", "")
	got, err := resolveHomeTarget("")
	if err != nil {
		t.Fatal(err)
	}
	if got.HasAgent {
		t.Errorf("want HasAgent=false, got %+v", got)
	}
}

func TestResolveHomeTarget_UnknownAgent_ErrAgentLookup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, err := resolveHomeTarget("nope")
	var al errAgentLookup
	if !errors.As(err, &al) {
		t.Fatalf("want errAgentLookup, got %v", err)
	}
}

func TestFinalizeLaunch_HomeTarget_NeverRunsGit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BRIDGE_NO_SYNC", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	bindir := t.TempDir()
	writeFakeGit(t, bindir)
	t.Setenv("PATH", bindir+":"+os.Getenv("PATH"))
	tgt, err := resolveHomeTarget("claude")
	if err != nil {
		t.Fatal(err)
	}
	finalizeLaunch(&tgt, false)
	if _, err := os.Stat(filepath.Join(bindir, "git.log")); !os.IsNotExist(err) {
		log, _ := os.ReadFile(filepath.Join(bindir, "git.log"))
		t.Errorf("home launch must not run git, got:\n%s", log)
	}
}
```

- [ ] **Step 2: Run and confirm they fail** with `go test ./internal/core ./cmd/bridge -run 'HomeSlotID|ResolveHomeTarget|FinalizeLaunch_Home'`. They fail to compile: `HomeSlotID` and `resolveHomeTarget` are undefined.
- [ ] **Step 3: Implement** the constant, the `IsHome` field, the `resolveAgent` extraction, `resolveHomeTarget`, and the `finalizeLaunch` guard.
- [ ] **Step 4: Run the full suite** (`go test -race ./...`) plus fmt/vet/lint, and confirm green.
- [ ] **Step 5: Commit** `feat(core): add home launch target with reserved ~home slot`

---

### Task 2: `bridge --home` preflight route

**Files:** `cmd/bridge/preflight.go`, `cmd/bridge/home.go`, `cmd/bridge/preflight_home_test.go`

**Interfaces:**
- Consumes: `resolveHomeTarget`, `finalizeLaunch` (Task 1).
- Produces in `cmd/bridge/preflight.go`: `func emitTargetLaunch(out io.Writer, t launchTarget, noSync bool) error`, extracted from the tail of `preflightOpen` (`preflight.go:229-246`). With no agent it emits `cd:<WorkDir>`. Otherwise it calls `finalizeLaunch`, then uses `LaunchArgvNested` when `$TMUX` is set and `LaunchArgv` when it is not, then calls `emitLaunch`. `preflightOpen` calls it, and its behaviour is unchanged.
- Produces in `cmd/bridge/home.go`: `func preflightHome(out io.Writer, args []string) error`. It parses `--agent <n>` and `-w/--worktree <wt>`, and ignores `--no-sync`/`--rc`/`--remote-control`/`--json`. A worktree prints `bridge: --home cannot be combined with --worktree` to stderr and exits 2. Agent lookup errors print and exit 2, like `preflightOpen`.
- Changes `dispatchPreflight` (`preflight.go:47`): when `args[0] == "--home"`, return `preflightHome(out, args[1:])`. Place this check after `rewriteLegacyPreflight` and before the `-r` check.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/preflight_home_test.go`. Each is a subprocess via `bridgeCmd("__preflight", "--home", …)` with env `HOME=<tempdir>`, `XDG_CACHE_HOME=<tempdir>`, `CLAUDE_CONFIG_DIR=<tempdir>`, `BRIDGE_NO_TERM_FALLBACK=1`, built from `envWithout("TMUX","BRIDGE_DEFAULT_AGENT","BRIDGE_DEFAULT_AGENT_ARGS","BRIDGE_NO_SYNC")`. Use a table `TestPreflightHome_Args_EmitDirective` with rows:
  - `--home` (no agent, no env) → output `cd:<home>`.
  - `--home --agent claude` → output starts `exec:tmux new-session -A -s '~home' -c <home>` (assert with `strings.Contains` on `-s '~home'` and on `<home>`), contains ` claude` and `-n home`.
  - `--home` with `BRIDGE_DEFAULT_AGENT=claude` → exec directive as above.
  - `--home --agent claude` with `TMUX=/tmp/x,1,0` → contains `switch-client`.

  Separate tests:
  - `TestPreflightHome_WithWorktree_Exits2`: `--home -w x` gives exit code 2, and stderr contains `cannot be combined with --worktree`.
  - `TestPreflightHome_UnknownAgent_Exits2`.
  - `TestPreflightHome_Agent_NeverRunsGit`: fake git on PATH via `writeFakeGit`, `--home --agent claude`, and `BRIDGE_TMUX_FIXTURE=writeEmptyTmuxFixture(t)`. Assert that no `git.log` exists.
  - `TestPreflightHome_Agent_RecordsHomeSlot`: after `--home --agent claude`, `<cache>/bridge/slots.json` holds a slot with `id == "~home"` and `repo == "home"`. Mirror `TestPreflightOpenWithAgentRecordsSlot` (`preflight_test.go:224`) for the path and read logic.
  - `TestPreflightHome_DoesNotTouchMRU`: `<cache>/bridge/mru` either does not exist or does not contain `<home>`.
- [ ] **Step 2: Run and confirm the tests fail.** Today `--home` returns `noop`.
- [ ] **Step 3: Implement** `emitTargetLaunch` (refactor `preflightOpen` onto it), `preflightHome`, and the dispatch route.
- [ ] **Step 4: Run the full suite** plus fmt/vet/lint, and confirm green. That includes all existing `TestPreflightOpen*` tests, unchanged.
- [ ] **Step 5: Commit** `feat(core): add bridge --home to start a session in $HOME`

---

### Task 3: Pinned `~ (home)` row in both fzf pickers

**Files:** `cmd/bridge/picker.go`, `cmd/bridge/picker_remote.go`, `cmd/bridge/preflight.go`, `cmd/bridge/home.go`, `cmd/bridge/picker_home_test.go`

**Interfaces:**
- Consumes: `resolveHomeTarget`, `emitTargetLaunch` (Tasks 1–2).
- Produces in `cmd/bridge/home.go`: `const homePickerLabel = "~ (home)"`.
- Changes `PickerChoice` (`picker_remote.go:22`): add `Home bool`. `Local`, `Remote` and `Home` are mutually exclusive.
- Changes `pickRepo` (`picker.go:20`) signature to `func pickRepo(repos []core.Repo, home string) (PickerChoice, bool, error)`. It returns `Local` for a repo row and `Home: true` for the home row. Its only caller is `preflightPicker`.
- Changes `localPickerRows` to `func localPickerRows(repos []core.Repo, home string) string`. The first line is `homePickerLabel + "\t" + home + "\n"`, followed by the existing repo lines in unchanged order. When `home == ""`, no home line is emitted.
- Changes `pickRepoOrRemote` to `(local []core.Repo, remote []forge.RepoRef, home string)`. The home row `homePickerLabel\thome\t<home>` is written **before** the sorted rows and is not part of the sort. A selection whose kind column is `home` returns `PickerChoice{Home: true}`.
- Fixture: in both pickers, `BRIDGE_PICKER_FIXTURE == core.HomeSlotID` (`~home`) returns `PickerChoice{Home: true}`. Check it before the repo-name lookup.
- Changes `preflightPicker` / `preflightPickerWithRemote`: pass `home` from `os.UserHomeDir()`. If that call fails, pass `""` and the picker shows no home row. On `choice.Home`, call `resolveHomeTarget("")` and then `emitTargetLaunch(out, t, false)`. Repo choices keep their existing code path untouched.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/picker_home_test.go`:
  - `TestLocalPickerRows_WithHome_HomeRowFirst`: the first line is `"~ (home)\t/h"`, and the remaining lines equal the current output for the same repos (build the expectation from `localPickerRows(repos, "")`).
  - `TestLocalPickerRows_EmptyHome_NoHomeRow`.
  - Table `TestPreflightPicker_HomeFixture_EmitsHomeDirective`, run as a subprocess over `__preflight`, `__preflight -r` and `__preflight --refresh`, with `BRIDGE_PICKER_FIXTURE=~home`, `HOME=<tempdir>`, `BRIDGE_REPOS_ROOT=writeFakeRepos(t)`. Without an agent, assert `cd:<home>`. With `BRIDGE_DEFAULT_AGENT=claude`, assert that it contains `-s '~home'` and `<home>`.
  - `TestPreflightPicker_HomeFixture_NeverRunsGit`: fake git, `BRIDGE_DEFAULT_AGENT=claude`, `BRIDGE_TMUX_FIXTURE` empty; assert no `git.log`.
  - Existing `TestPickerFixtureCD` / `TestPickerFixtureCancel` / `TestLocalPickerRows_SameNameDifferentOwners_OwnerQualified` must stay unchanged and green. The last one calls `localPickerRows(repos)`. **Do not edit it.** Instead keep a one-argument helper with the original name semantics: rename the two-argument version to `pickerRowsWithHome(repos, home)`, keep `localPickerRows(repos)` returning exactly the repo lines, and have `pickerRowsWithHome` prepend the home line to `localPickerRows(repos)`. Write the new tests above against `pickerRowsWithHome`.
- [ ] **Step 2: Run and confirm the tests fail.**
- [ ] **Step 3: Implement** the row, the `Home` choice, the fixture, and the preflight routing.
- [ ] **Step 4: Run the full suite** plus fmt/vet/lint, and confirm green.
- [ ] **Step 5: Commit** `feat(core): pin a ~ (home) row at the top of the repo picker`

---

### Task 4: `bridge launch --home`

**Files:** `cmd/bridge/launch.go`, `cmd/bridge/launch_home_test.go`

**Interfaces:**
- Consumes: `resolveHomeTarget`, `finalizeLaunch` (Task 1).
- Changes `launchCmd` (`launch.go:41`): `Use: "launch <repo> | --home"` and `Args: cobra.MaximumNArgs(1)`. A new flag `launchHome bool` is registered as `--home`, with help text "start the session in $HOME instead of a repo".
- Changes `runLaunch`, with validation placed **before** `resolveLaunchTarget`/`resolveHomeTarget` and next to the existing `--rc`/`--prompt` checks. Each failure exits 2 through the existing `fail` closure:
  - neither `<repo>` nor `--home` → `bridge: launch needs <repo> or --home`
  - both → `bridge: pass either <repo> or --home, not both`
  - `--home` with `-w` → `bridge: --home cannot be combined with --worktree`
  - Target: `--home` uses `resolveHomeTarget(launchAgent)`; otherwise behaviour is unchanged. Everything after target resolution (`--rc`, `--prompt`, `sessionLive`, `finalizeLaunch`, detached argv, JSON) is reused as is. `launchResult.Repo` is `t.Repo.Name` (`home`).
- `launch_windows.go` stays untouched. It is a unix-only stub.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/launch_home_test.go`, using `fakeTmux` + `launchEnv` (which sets `BRIDGE_NO_SYNC=1`; override `HOME=<tempdir>` via `extra`):
  - `TestLaunchHome_JSON_StartsDetachedHomeSlot`: `launch --home --agent claude --json`. The result has `Slot == "~home"`, `Repo == "home"`, `Dir == <home>` and `!AlreadyRunning`. The tmux log contains `new-session -d -s ~home -c <home>`.
  - `TestLaunchHome_AlreadyRunning_NoNewSession`: `FAKE_TMUX_LIVE="~home|0|1700000000|1700000000"` gives `AlreadyRunning == true`, and the log has no `new-session`.
  - Table `TestLaunchHome_InvalidArgs_Exit2BeforeSideEffects` with rows: `launch --agent claude` (no target), `launch bridge --home --agent claude`, `launch --home -w x --agent claude`. Each exits 2 with the matching stderr message. The tmux log has no `new-session`, and `<XDG_CACHE_HOME>/bridge/slots.json` does not exist.
  - `TestLaunchHome_NoSyncEnvUnset_NeverRunsGit`: build the env from `launchEnv`, then drop `BRIDGE_NO_SYNC` (filter the slice) and put `writeFakeGit` first on PATH. Assert no `git.log`.
- [ ] **Step 2: Run and confirm the tests fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the full suite** plus fmt/vet/lint, and confirm green. That includes all existing `TestLaunch*`, unchanged.
- [ ] **Step 5: Commit** `feat(core): support bridge launch --home`

---

### Task 5: Docs

**Files:** `README.md`, `CHANGELOG.md`

- [ ] **Step 1:** In `README.md` § *CLI surface* (around lines 30–39), add these lines next to the existing picker lines, matching the column style:
  - `bridge --home [--agent <name>]   # start (or reattach) a session in $HOME — slot ~home; never git-pulls $HOME`
  - Extend the `bridge launch` line to show `launch <name>|--home`.
  - One sentence under the picker line: the picker's first row `~ (home)` launches in `$HOME`.
- [ ] **Step 2:** In `CHANGELOG.md` under `## [Unreleased]` → `### Added`, add one bullet. It covers the `~ (home)` picker row, `bridge --home`, `bridge launch --home`, the reserved `~home` slot, and the fact that `$HOME` is never synced (#192).
- [ ] **Step 3:** Run `gofmt -l .` (empty) and `go test -race ./...` (green) as a final full check.
- [ ] **Step 4: Commit** `docs(core): document home-directory sessions`

---

### Task 6: Manual verification hand-off

**Files:** none (verification only)

- [ ] In the PR body, state that the fzf UI path (real `fzf`, real tmux attach) and Windows (`bridge.ps1` shim → `__preflight --home`, Windows Terminal launcher) were not exercised by CI. Ask the reviewer to run `bridge`, pick `~ (home)`, detach, run `bridge --home` and confirm it reattaches the same `~home` session.
