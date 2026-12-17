# `bridge <repo>` under Herdr Implementation Plan (#274)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Under Herdr, every shell-path launch (`br <repo>`, `br open <repo>`, `br`, `br -r`) opens or reuses a Herdr tab through the same backend `bridge nav` uses. The calling shell survives, and nothing falls back to tmux.

**Architecture:** A new `herdrSelected` predicate, extracted from `selectBackend`, gates a Herdr branch. That branch is inserted ahead of the existing tmux code in the three preflight entry points. It runs `herdr.Client.Launch`'s run plan in-process and then emits the `cancel` directive. `cancel` is a silent exit 0 in the shim. `noop` would make the shim re-run `bridge "$@"` (`shims/bridge-shim.sh:40`). No existing tmux code line is edited.

**Tech Stack:** Go, Cobra, stdlib `testing` with hand-rolled fakes, existing `internal/herdr` and `internal/launcher` packages.

**Spec:** [`docs/specs/2026-12-17-open-herdr-mode-design.md`](../specs/2026-12-17-open-herdr-mode-design.md)

## Global Constraints

- With neither `HERDR_ENV=1` nor `BRIDGE_LAUNCHER=herdr` set, preflight output must be byte-for-byte unchanged. Do not edit any existing line of the tmux / Windows Terminal branches in `cmd/bridge/preflight.go`. Only insert the Herdr branches.
- Existing tests are not edited: no assertion in `preflight_test.go`, `preflight_worktree_test.go` or `backend_test.go` changes. Changing the `TestMain` harness is allowed (Task 1).
- After a successful Herdr launch the directive is **`cancel`** (`shellbridge.EmitCancel`), never `noop`.
- No fallback from Herdr to tmux. A Herdr error is returned up to cobra, which gives a non-zero exit, the message on stderr and no directive on stdout.
- Herdr launch context: cancelled by `os.Interrupt`, with a timeout of **60 s**.
- No new Go modules. No edits to `internal/herdr`, `internal/launcher`, `internal/shellbridge` or `shims/`.
- Gates: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` (full suite).

## Review Focus

1. **A repo already open from nav, launched again with `br <repo>`**: Herdr focuses the existing pane, creates no new tab and runs no `git pull`. Pinned by the Task 3 reuse subprocess test and the `backendSlotLive` tests in Task 2.
2. **Herdr binary missing or server down**: non-zero exit, error on stderr, no `exec:` line. Pinned by two Task 3 subprocess tests: a failing script, and a nonexistent `HERDR_BIN_PATH`.
3. **`HERDR_ENV=1` and `$TMUX` both set** (tmux run inside a Herdr pane): Herdr wins over `switch-client`. Pinned by a Task 3 subprocess test.
4. **Picker under Herdr with no `BRIDGE_DEFAULT_AGENT`**: emits `cd:<path>` as today and launches nothing. Pinned by a Task 3 in-process test.
5. **Ctrl-C or a timeout while Herdr retries a busy pane**: the error is returned and no directive is written. Pinned by a Task 2 test where the run plan returns `context.Canceled`.

---

### Task 1: Test isolation + `herdrSelected` predicate

**Files:** `cmd/bridge/backend.go`, `cmd/bridge/backend_test.go`, `cmd/bridge/main_test.go`

**Interfaces:**
- Produces: `func herdrSelected(getenv func(string) string, warn io.Writer) bool` in `cmd/bridge/backend.go`. It returns true when Herdr should host launches, using the same precedence as today's `selectBackend`: `BRIDGE_LAUNCHER=tmux` → false, `=herdr` → true, any other non-empty value → a warning on `warn`, then autodetect. Autodetect is `HERDR_ENV == "1"`.
- `selectBackend` keeps its signature. Its body becomes: `if herdrSelected(getenv, warn) { return herdr.New() }; return launcher.NewBackend()`. Move the doc comment's precedence and no-fallback paragraphs onto `herdrSelected` and leave a one-line summary on `selectBackend`.

- [ ] **Step 1: Isolate the package tests from a Herdr host.** In `TestMain` (`cmd/bridge/main_test.go`), next to the existing `os.Setenv("BRIDGE_NO_SYNC", "1")`, add `os.Unsetenv` for `HERDR_ENV`, `BRIDGE_LAUNCHER`, `HERDR_WORKSPACE_ID` and `HERDR_BIN_PATH`. Add a comment: subprocess tests inherit `os.Environ()`, so a suite run inside a Herdr pane would otherwise send every `exec:tmux` preflight test down the Herdr branch.

- [ ] **Step 2: Write the failing test** in `cmd/bridge/backend_test.go` (append, don't touch existing tests):

```go
func TestHerdrSelected_ResolvesFromTheEnvironment(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		want     bool
		wantWarn bool
	}{
		{"nothing set", map[string]string{}, false, false},
		{"inside herdr", map[string]string{"HERDR_ENV": "1"}, true, false},
		{"inside herdr but opted out", map[string]string{"HERDR_ENV": "1", "BRIDGE_LAUNCHER": "tmux"}, false, false},
		{"opted in from outside", map[string]string{"BRIDGE_LAUNCHER": "herdr"}, true, false},
		{"HERDR_ENV set to something else", map[string]string{"HERDR_ENV": "0"}, false, false},
		{"unknown override autodetects and warns", map[string]string{"HERDR_ENV": "1", "BRIDGE_LAUNCHER": "bogus"}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var warn strings.Builder
			got := herdrSelected(func(k string) string { return tt.env[k] }, &warn)
			if got != tt.want {
				t.Errorf("herdrSelected = %v, want %v", got, tt.want)
			}
			if (warn.Len() > 0) != tt.wantWarn {
				t.Errorf("warn = %q, wantWarn %v", warn.String(), tt.wantWarn)
			}
		})
	}
}
```

- [ ] **Step 3: Run it to verify it fails.** Run `go test ./cmd/bridge -run TestHerdrSelected`. Expected: FAIL to compile, `undefined: herdrSelected`.

- [ ] **Step 4: Implement `herdrSelected` and slim `selectBackend`** as described in Interfaces.

- [ ] **Step 5: Run the backend tests.** Run `go test ./cmd/bridge -run 'TestHerdrSelected|TestSelectBackend'`. Expected: PASS. The existing `TestSelectBackend_*` tests must pass unedited.

- [ ] **Step 6: Commit**

```bash
git add cmd/bridge/backend.go cmd/bridge/backend_test.go cmd/bridge/main_test.go
git commit -m "refactor(cmd): extract herdrSelected from selectBackend (#274)"
```

### Task 2: Plan consumer for the shell path

**Files:** `cmd/bridge/preflight_herdr.go`, `cmd/bridge/preflight_herdr_test.go`

**Interfaces:**
- Consumes: `launcher.Backend`, `launcher.Plan` (`Argv()`, `Run()`), `emitLaunch(out io.Writer, argv []string) error` (`preflight.go`), `shellbridge.EmitCancel`.
- Produces, all in `cmd/bridge/preflight_herdr.go`:
  - `const herdrLaunchTimeout = 60 * time.Second`
  - `func launchViaBackend(ctx context.Context, out io.Writer, b launcher.Backend, slot, dir string, spec agents.AgentSpec) error`:
    - a `b.Launch` error is returned as is;
    - an exec plan calls `emitLaunch(out, argv)`;
    - a run plan calls `run(ctx)`; on error it returns `fmt.Errorf("launch %s: %w", slot, err)` and writes nothing, on success it calls `shellbridge.EmitCancel(out)`;
    - a plan with neither form returns an error naming the slot.
  - `func backendSlotLive(b launcher.Backend, slot string) bool`: true if any `b.Live()` session has `SlotID == slot`. **Also true when `Live` returns an error**: unknown state must skip the pre-launch pull.
  - `func runHerdrLaunch(out io.Writer, b launcher.Backend, slot, dir string, spec agents.AgentSpec) error`: builds `signal.NotifyContext(context.Background(), os.Interrupt)` wrapped in `context.WithTimeout(…, herdrLaunchTimeout)`, defers both cancels, and calls `launchViaBackend`.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/preflight_herdr_test.go`, using a hand-rolled fake:

```go
type fakeBackend struct {
	plan      launcher.Plan
	launchErr error
	live      []core.Session
	liveErr   error
	launched  []string // slots passed to Launch
}

func (f *fakeBackend) Launch(slot, dir string, spec agents.AgentSpec) (launcher.Plan, error) {
	f.launched = append(f.launched, slot)
	return f.plan, f.launchErr
}
func (f *fakeBackend) Attach(string) (launcher.Plan, error) { return f.plan, nil }
func (f *fakeBackend) Live() ([]core.Session, error)        { return f.live, f.liveErr }

var testSpec = agents.AgentSpec{Name: "claude", Bin: "claude"}

func TestLaunchViaBackend_RunPlanSucceeds_RunsThenEmitsCancel(t *testing.T) {
	ran := false
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { ran = true; return nil })}
	var out strings.Builder
	if err := launchViaBackend(context.Background(), &out, b, "bridge", "/r/bridge", testSpec); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Error("run plan was not executed")
	}
	if out.String() != "cancel\n" {
		t.Errorf("directive = %q, want %q", out.String(), "cancel\n")
	}
}

func TestLaunchViaBackend_RunPlanFails_ReturnsErrorAndEmitsNothing(t *testing.T) {
	boom := errors.New("herdr down")
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { return boom })}
	var out strings.Builder
	err := launchViaBackend(context.Background(), &out, b, "bridge", "/r/bridge", testSpec)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapping %v", err, boom)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q on failure; the shim must get no directive", out.String())
	}
}

func TestLaunchViaBackend_RunPlanCancelled_ReturnsErrorAndEmitsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := &fakeBackend{plan: launcher.RunPlan(func(ctx context.Context) error { return ctx.Err() })}
	var out strings.Builder
	err := launchViaBackend(ctx, &out, b, "bridge", "/r/bridge", testSpec)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Errorf("err = %v, out = %q; want context.Canceled and no directive", err, out.String())
	}
}

func TestLaunchViaBackend_ExecPlan_EmitsExec(t *testing.T) {
	t.Setenv("BRIDGE_NO_TERM_FALLBACK", "1")
	b := &fakeBackend{plan: launcher.ExecPlan([]string{"tmux", "attach", "-t", "bridge"})}
	var out strings.Builder
	if err := launchViaBackend(context.Background(), &out, b, "bridge", "/r/bridge", testSpec); err != nil {
		t.Fatal(err)
	}
	if out.String() != "exec:tmux attach -t bridge\n" {
		t.Errorf("directive = %q", out.String())
	}
}

func TestLaunchViaBackend_LaunchError_ReturnedAndNothingEmitted(t *testing.T) {
	bad := errors.New("herdr: empty dir")
	var out strings.Builder
	err := launchViaBackend(context.Background(), &out, &fakeBackend{launchErr: bad}, "bridge", "", testSpec)
	if !errors.Is(err, bad) || out.Len() != 0 {
		t.Errorf("err = %v, out = %q", err, out.String())
	}
}

func TestLaunchViaBackend_EmptyPlan_ReturnsError(t *testing.T) {
	var out strings.Builder
	if err := launchViaBackend(context.Background(), &out, &fakeBackend{}, "bridge", "/r", testSpec); err == nil || out.Len() != 0 {
		t.Errorf("err = %v, out = %q; want an error and no directive", err, out.String())
	}
}

func TestBackendSlotLive(t *testing.T) {
	tests := []struct {
		name string
		b    *fakeBackend
		want bool
	}{
		{"slot live", &fakeBackend{live: []core.Session{{SlotID: "other"}, {SlotID: "bridge"}}}, true},
		{"slot not live", &fakeBackend{live: []core.Session{{SlotID: "other"}}}, false},
		{"nothing live", &fakeBackend{}, false},
		{"live lookup fails: assume live so the pull is skipped", &fakeBackend{liveErr: errors.New("down")}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := backendSlotLive(tt.b, "bridge"); got != tt.want {
				t.Errorf("backendSlotLive = %v, want %v", got, tt.want)
			}
		})
	}
}
```

- [ ] **Step 2: Run them to verify they fail.** Run `go test ./cmd/bridge -run 'TestLaunchViaBackend|TestBackendSlotLive'`. Expected: FAIL to compile, `undefined: launchViaBackend`.

- [ ] **Step 3: Implement** `herdrLaunchTimeout`, `launchViaBackend`, `backendSlotLive` and `runHerdrLaunch` in `cmd/bridge/preflight_herdr.go`, as specified in Interfaces. Doc comments must say why the directive is `cancel` and not `noop` (`shims/bridge-shim.sh:40` re-runs `bridge "$@"` on `noop`). `runHerdrLaunch` has no consumer yet, so the linter may flag it as unused. If it does, move `runHerdrLaunch` into Task 3 Step 3 instead of suppressing the warning.

- [ ] **Step 4: Run the tests to verify they pass.** Run `go test -race ./cmd/bridge -run 'TestLaunchViaBackend|TestBackendSlotLive'`. Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/preflight_herdr.go cmd/bridge/preflight_herdr_test.go
git commit -m "feat(cmd): consume launcher plans on the shell path (#274)"
```

### Task 3: Wire the Herdr branch into preflight

**Files:** `cmd/bridge/preflight.go`, `cmd/bridge/preflight_herdr.go`, `cmd/bridge/preflight_herdr_test.go`, `cmd/bridge/preflight_herdr_unix_test.go`

**Interfaces:**
- Consumes: `herdrSelected` (Task 1); `runHerdrLaunch`, `backendSlotLive` (Task 2); the existing `launchTarget`, `finalizeLaunch`, `maybePreLaunchSync`, `resolveDefaultAgent`, `withClaudeName`, `ensureClaudeRelabel`, `slotIDFor`; `herdr.New()`.
- Produces, in `cmd/bridge/preflight_herdr.go`:
  - `func herdrOpen(out io.Writer, b launcher.Backend, t launchTarget, noSync bool) error`: calls `finalizeLaunch(&t, noSync || backendSlotLive(b, t.Slot))`, then `runHerdrLaunch(out, b, t.Slot, t.WorkDir, t.Spec)`.
  - `func herdrPickerLaunch(out io.Writer, b launcher.Backend, repo core.Repo) error`:
    1. Set `slot := slotIDFor(repo, "")` and call `maybePreLaunchSync(repo.Path, slot, backendSlotLive(b, slot))`.
    2. If `resolveDefaultAgent()` is not ok, return `shellbridge.EmitCD(out, repo.Path)`.
    3. Otherwise apply `withClaudeName(spec, repo, "")` and `ensureClaudeRelabel(spec, repo, "")`, then call `runHerdrLaunch`.

- [ ] **Step 1: Write the failing in-process picker tests** (append to `cmd/bridge/preflight_herdr_test.go`):

```go
func TestHerdrPickerLaunch_NoDefaultAgent_EmitsCDAndLaunchesNothing(t *testing.T) {
	t.Setenv("BRIDGE_DEFAULT_AGENT", "")
	b := &fakeBackend{}
	var out strings.Builder
	if err := herdrPickerLaunch(&out, b, core.Repo{Name: "bridge", Path: "/r/bridge"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "cd:/r/bridge\n" || len(b.launched) != 0 {
		t.Errorf("out = %q, launched = %v", out.String(), b.launched)
	}
}

func TestHerdrPickerLaunch_DefaultAgent_LaunchesRepoSlotAndEmitsCancel(t *testing.T) {
	t.Setenv("BRIDGE_DEFAULT_AGENT", "claude")
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { return nil })}
	var out strings.Builder
	if err := herdrPickerLaunch(&out, b, core.Repo{Name: "bridge", Path: "/r/bridge"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "cancel\n" || len(b.launched) != 1 || b.launched[0] != "bridge" {
		t.Errorf("out = %q, launched = %v", out.String(), b.launched)
	}
}
```

- [ ] **Step 2: Write the failing subprocess tests** in a new `cmd/bridge/preflight_herdr_unix_test.go` with `//go:build !windows`. Add a helper `fakeHerdr(t *testing.T, agentListJSON string) (binPath, logPath string)`. It writes an executable `/bin/sh` script into `t.TempDir()` that:
  - appends `"$*"` to the log file;
  - prints by `"$1 $2"`:
    - `agent list` → `agentListJSON`
    - `tab list` → `{"result":{"tabs":[]}}`
    - `tab create` → `{"result":{"root_pane":{"pane_id":"w1:p9","tab_id":"w1:t9"},"tab":{"tab_id":"w1:t9","label":"bridge"}}}`
    - anything else (`agent start`, `tab focus`, `agent focus`) → `{"result":{}}`

  Every test runs `bridgeCmd("__preflight", "open", "bridge", "--agent", "claude")` with `cmd.Env = append(envWithout("TMUX"), "BRIDGE_REPOS_ROOT="+writeFakeRepos(t), "XDG_CACHE_HOME="+t.TempDir(), "BRIDGE_NO_TERM_FALLBACK=1", "HERDR_ENV=1", "HERDR_BIN_PATH="+bin, …)`. Use `cmd.Output()` so stdout and stderr stay separate. Tests:

  - `TestPreflightOpenUnderHerdr_NoLiveAgent_CreatesTabStartsAgentEmitsCancel`. Agent list is `{"result":{"agents":[]}}`. Assert: stdout is exactly `cancel`, err is nil, and the log contains a line starting `tab create`, a line starting `agent start` that contains `--kind claude`, and a line starting `tab focus w1:t9`.
  - `TestPreflightOpenUnderHerdr_LiveAgentForSlot_FocusesWithoutNewTab`. Agent list is one agent `{"agent":"claude","agent_status":"idle","cwd":"<root>/github/freaxnx01/public/bridge","pane_id":"w1:p1","tab_id":"w1:t1"}`. Assert: stdout is `cancel`, the log contains `agent focus w1:p1`, and **no** line starts with `tab create`.
  - `TestPreflightOpenUnderHerdr_HerdrFails_ExitsNonZeroWithoutTmux`. The script is just `exit 1`. Assert: err is non-nil (`*exec.ExitError`), and stdout contains neither `exec:` nor `cancel`.
  - `TestPreflightOpenUnderHerdr_HerdrBinaryMissing_ExitsNonZeroWithoutTmux`. `HERDR_BIN_PATH` is `filepath.Join(t.TempDir(), "nope")`. Same assertions as the previous test.
  - `TestPreflightOpenUnderHerdr_InsideTmuxToo_HerdrWins`. Same as the no-live-agent case but with `TMUX=/tmp/tmux-1000/default,1,0` added to the env. Assert: stdout is `cancel` and does not contain `switch-client`.
  - `TestPreflightOpenUnderHerdr_LauncherTmuxOptOut_EmitsTmuxExec`. Add `BRIDGE_LAUNCHER=tmux`. Assert: stdout has prefix `exec:tmux new-session -A -s ` and the herdr log file does not exist.

- [ ] **Step 3: Run them to verify they fail.** Run `go test ./cmd/bridge -run 'TestHerdrPickerLaunch|TestPreflightOpenUnderHerdr'`. Expected: FAIL. The in-process tests fail to compile (`undefined: herdrPickerLaunch`). The subprocess tests get `exec:tmux …` instead of `cancel`.

- [ ] **Step 4: Implement `herdrOpen` and `herdrPickerLaunch`** in `cmd/bridge/preflight_herdr.go`, as specified in Interfaces.

- [ ] **Step 5: Insert the three branches in `cmd/bridge/preflight.go`.** These are insertions only:
  - `preflightOpen`: directly after `if !t.HasAgent { return shellbridge.EmitCD(out, t.WorkDir) }` and before `finalizeLaunch(&t, noSync)`, add `if herdrSelected(os.Getenv, os.Stderr) { return herdrOpen(out, herdr.New(), t, noSync) }`. A comment says it must come before the `$TMUX` / `LaunchArgvNested` branch, because `$TMUX` is unset in a Herdr pane and Herdr must win even when it is set.
  - `preflightPicker`: directly after its `store.MRUTouch` line, add `if herdrSelected(os.Getenv, os.Stderr) { return herdrPickerLaunch(out, herdr.New(), r) }`.
  - `preflightPickerWithRemote`: directly after its `store.MRUTouch` line, add the same with `repo`.

- [ ] **Step 6: Run the new tests and the whole preflight family.** Run `go test -race ./cmd/bridge -run 'TestHerdrPickerLaunch|TestPreflightOpenUnderHerdr|TestPreflight|TestSelectBackend|TestHerdrSelected'`. Expected: PASS. Every pre-existing `TestPreflight*` must pass unedited.

- [ ] **Step 7: Commit**

```bash
git add cmd/bridge/preflight.go cmd/bridge/preflight_herdr.go cmd/bridge/preflight_herdr_test.go cmd/bridge/preflight_herdr_unix_test.go
git commit -m "feat(open): launch bridge <repo> into Herdr under HERDR_ENV (#274)"
```

### Task 4: Docs and full gates

**Files:** `README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: the behaviour shipped in Tasks 1–3.

- [ ] **Step 1: README.** In the `BRIDGE_LAUNCHER` bullet (`README.md`, the paragraph ending "Note that the shell `bridge open <repo>` path still uses tmux."), replace that last sentence with: under Herdr, `bridge <repo>`, `bridge open <repo>` and the picker also open (or reuse) the repo's Herdr tab and leave the calling shell in place; `bridge launch` and `bridge sessions` still use tmux. Rename the bullet's lead-in from "which multiplexer `bridge nav` launches agent sessions into" to "which multiplexer bridge launches agent sessions into".

- [ ] **Step 2: CHANGELOG.** Under `## [Unreleased]` → `### Added`, add one entry. Under Herdr (`HERDR_ENV=1` or `BRIDGE_LAUNCHER=herdr`), `bridge <repo>` / `bridge open <repo>` / the picker launch into a Herdr tab instead of a tmux session. They reuse a tab already opened from `bridge nav`, keep the calling shell, and report a Herdr failure as an error instead of falling back to tmux (#274).

- [ ] **Step 3: Run the full gates.** Run:

```bash
test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run && go test -race ./...
```

Expected: all four succeed with no output from `gofmt`.

- [ ] **Step 4: Commit**

```bash
git add README.md CHANGELOG.md
git commit -m "docs(open): document Herdr mode for the shell path (#274)"
```

### Task 5: Manual verification inside Herdr (human)

**Files:** none (verification only)

CI has no Herdr server, so this cannot be automated. The implementing agent must **not** claim it done. It lists these steps in the PR body for a human. Steps, inside a Herdr pane with the shim loaded and `BRIDGE_DEFAULT_AGENT=claude`:

- [ ] `br bridge` opens a new Herdr tab running claude in the repo. The calling shell remains at its prompt in the original pane. `herdr agent list` shows the agent.
- [ ] `br bridge` a second time focuses the same pane and opens no second tab.
- [ ] `br nav` shows the session as `● bridge · claude · …`. Enter on that row focuses the same pane and creates no duplicate.
- [ ] Start a fresh repo from `br nav`, then run `br <that-repo>`: it focuses nav's tab.
- [ ] `BRIDGE_LAUNCHER=tmux br bridge` still `exec`s tmux.
- [ ] `HERDR_BIN_PATH=/nonexistent br bridge` prints an error, exits non-zero and starts no tmux session.
