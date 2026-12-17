# Windows-checkout test suite and gofmt Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make `gofmt -l .` and the known-failing `cmd/bridge` / `internal/nav` tests pass on a Windows checkout without changing Linux behaviour or production code.

**Architecture:** A `.gitattributes` forces LF in the working tree, which covers gofmt and the byte-compared golden files. Small test helpers in a new `cmd/bridge/testenv_test.go` do three things:
- set `USERPROFILE` next to `HOME`
- absolutise expected paths
- skip tests that assert the `!windows` tmux launcher

The failing tests then call these helpers.

**Tech Stack:** Go stdlib `testing`, `path/filepath`, `runtime`; git attributes.

**Spec:** `docs/superpowers/specs/2026-12-17-windows-test-suite-design.md`

## Global Constraints

- No production (non-`_test.go`) Go file changes.
- Linux expectations stay byte-identical. Every edited assertion checks the same behaviour as before. **Never weaken an assertion to make it pass.**
- `t.Skip` only for tests asserting the tmux launcher, always with the reason string `"asserts the tmux launcher; Windows uses wt.exe (internal/launcher/wt.go)"`.
- No new modules; no `.github/workflows/` changes (the `windows-latest` exclusion in `go.yml` stays).
- Out of scope:
  - the Windows hang (#340)
  - `dispatch*_test.go`, `merge_test.go`, `pipeline_test.go`, `list_test.go`
- The implementer runs on Linux. "Fails before" cannot be observed for Windows-only failures. The proof per task is a green Linux run plus `GOOS=windows go test -c` compiling.

## Review Focus

- **Real `~/.bashrc` clobbering:** every `cmd/bridge/init_test.go` subprocess env that sets `HOME=` must also set `USERPROFILE=` to the same fake home (17 sites). One missed site still writes the developer's real rc file on Windows. Task 2 Step 4's grep pins this.
- **`doctorEnv`** must also *strip* the inherited `USERPROFILE=`, not just append one. Otherwise the order of duplicate env entries decides which one wins. Task 2 covers this.
- **Golden files:** `.gitattributes` must actually apply to `internal/nav/testdata/*.golden`. Task 1 checks this with `git check-attr`.
- **Absolutised expectations:** on Linux `filepath.Abs("/a") == "/a"`. The helper must not change Linux output. Task 3 runs the Linux suite.

---

### Task 1: Pin LF line endings with `.gitattributes`

**Files:** `.gitattributes`

- [ ] **Step 1: Create `.gitattributes`** with exactly:

```text
# Keep LF in the working tree on every platform: gofmt rejects CRLF, and
# internal/nav golden tests compare raw bytes (#319).
* text=auto eol=lf
```

- [ ] **Step 2: Verify the attributes apply**

Run: `git check-attr text eol -- cmd/bridge/main.go internal/nav/testdata/agents.golden shims/bridge-shim.sh`
Expected: every file reports `text: auto` and `eol: lf`.

- [ ] **Step 3: Verify renormalisation is a no-op**

Run: `git add --renormalize . && git status --porcelain`
Expected: only `A  .gitattributes` is listed. The index is already all LF.

- [ ] **Step 4: Commit**

```bash
git add .gitattributes
git commit -m "chore: pin LF line endings via .gitattributes (#319)"
```

### Task 2: Fake home also sets `USERPROFILE`

**Files:** `cmd/bridge/testenv_test.go`, `cmd/bridge/init_test.go`, `cmd/bridge/doctor_test.go`, `cmd/bridge/bases_test.go`

**Interfaces:**
- Produces (in `cmd/bridge/testenv_test.go`, package `main`):
  - `func homeEnv(home string) []string`, which returns `[]string{"HOME=" + home, "USERPROFILE=" + home}`
  - `func setTestHome(t *testing.T, home string)`, which runs `t.Setenv("HOME", home)` and `t.Setenv("USERPROFILE", home)`

- [ ] **Step 1: Write the failing test** in `cmd/bridge/testenv_test.go`:

```go
func TestHomeEnv_FakeHome_SetsHomeAndUserProfile(t *testing.T) {
	got := homeEnv("/fake")
	want := []string{"HOME=/fake", "USERPROFILE=/fake"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("homeEnv = %v, want %v", got, want)
	}
}

func TestSetTestHome_FakeHome_UserHomeDirResolvesIt(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	got, err := os.UserHomeDir()
	if err != nil || got != home {
		t.Errorf("UserHomeDir = %q, %v; want %q", got, err, home)
	}
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./cmd/bridge -run 'TestHomeEnv|TestSetTestHome'`
Expected: build failure, `undefined: homeEnv`.

- [ ] **Step 3: Implement `homeEnv` and `setTestHome`** in `cmd/bridge/testenv_test.go`.

- [ ] **Step 4: Use them at every site**
  - `init_test.go`: replace each `"HOME="+home` inside `append(os.Environ(), …)` with `homeEnv(home)...` spread. The `BRIDGE_SHIM_LOADED=1` entry stays as it is; append it in a second `append` if needed.
  - `doctor_test.go` `doctorEnv` (`:65-91`): add `"USERPROFILE=": true` to `stripped`, and append `homeEnv(home)...` in place of `"HOME="+home`.
  - `bases_test.go` `TestReposRootsDefault`: replace `t.Setenv("HOME", "/no/such/home")` with `setTestHome(t, "/no/such/home")`.

  Then run: `grep -n '"HOME="' cmd/bridge/init_test.go cmd/bridge/doctor_test.go`
  Expected: no output. The only remaining `HOME=` literal is in `testenv_test.go`.

- [ ] **Step 5: Run the package**

Run: `go test -race ./cmd/bridge`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add cmd/bridge/testenv_test.go cmd/bridge/init_test.go cmd/bridge/doctor_test.go cmd/bridge/bases_test.go
git commit -m "test(core): set USERPROFILE with HOME so Windows runs use the fake home (#319)"
```

### Task 3: Platform-native path expectations

**Files:** `cmd/bridge/testenv_test.go`, `cmd/bridge/bases_test.go`, `cmd/bridge/picker_remote_test.go`, `cmd/bridge/picker_test.go`, `cmd/bridge/preflight_test.go`

**Interfaces:**
- Consumes: `setTestHome` (Task 2).
- Produces: `func absPath(t *testing.T, p string) string`. It returns `filepath.Abs(filepath.FromSlash(p))` and calls `t.Fatal` on error.

- [ ] **Step 1: Write the failing test** in `cmd/bridge/testenv_test.go`:

```go
func TestAbsPath_SlashPath_MatchesFilepathAbs(t *testing.T) {
	want, err := filepath.Abs(filepath.FromSlash("/a/b"))
	if err != nil {
		t.Fatal(err)
	}
	if got := absPath(t, "/a/b"); got != want {
		t.Errorf("absPath = %q, want %q", got, want)
	}
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./cmd/bridge -run TestAbsPath`
Expected: build failure, `undefined: absPath`.

- [ ] **Step 3: Implement `absPath`**, then update the expectations:
  - `bases_test.go` `TestReposRoots*` (`:25-95`): wrap every expected path in `absPath(t, …)`. Example: `[]string{absPath(t, "/a"), absPath(t, "/b")}`. In `Default`, use `absPath(t, filepath.Join("/no/such/home", "repos"))`. Leave the inputs unchanged.
  - `picker_remote_test.go` `TestRemoteCloneDirs*` (`:72-117`): build the expected `parent`/`target` with `filepath.Join`. Example: `filepath.Join("/r", "github", "me", "public")`. For `InternalMapsToPrivate`, use `strings.Contains(target, filepath.Join("github", "me", "private", "x"))`.
  - `picker_test.go:49` and `preflight_test.go:108`: replace `strings.HasSuffix(s, "/bridge")` with `filepath.Base(strings.TrimPrefix(s, "cd:")) == "bridge"`, and keep the `cd:` prefix check.

- [ ] **Step 4: Run the package**

Run: `go test -race ./cmd/bridge`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/testenv_test.go cmd/bridge/bases_test.go cmd/bridge/picker_remote_test.go cmd/bridge/picker_test.go cmd/bridge/preflight_test.go
git commit -m "test(core): compare platform-native paths in roots, clone-dir and cd tests (#319)"
```

### Task 4: Skip tmux-launcher assertions on Windows

**Files:** `cmd/bridge/testenv_test.go`, `cmd/bridge/preflight_test.go`, `cmd/bridge/sessions_attach_test.go`, `cmd/bridge/sessions_attach_picker_test.go`

**Interfaces:**
- Produces: `func skipTmuxLauncherOnWindows(t *testing.T)`. When `runtime.GOOS == "windows"`, it calls `t.Helper()` and then `t.Skip("asserts the tmux launcher; Windows uses wt.exe (internal/launcher/wt.go)")`.

- [ ] **Step 1: Implement the helper** in `cmd/bridge/testenv_test.go`.

- [ ] **Step 2: Call it as the first statement** of each of these tests:
  - `preflight_test.go`:
    - `TestPreflightOpenWithAgentEmitsExec`
    - `TestPreflightOpenWithAgentInsideTmuxEmitsSwitchClient`
    - `TestPreflightOpenWithWorktreeAgent`
    - `TestPreflightOpenDefaultAgentClaudeNamesSession`
    - `TestPreflightOpenTermFallback`
  - `sessions_attach_test.go`:
    - `TestPreflightSessionsAttachEmitsExec`
    - `TestSessionsAttachUnknownExits2`
  - `sessions_attach_picker_test.go`:
    - `TestPreflightSessionsAttachPickerFixture`

  Then grep `cmd/bridge/*_test.go` for assertions on `exec:tmux`, `has-session`, `switch-client` or `tmux attach`. Add the call to any other test that asserts them. Do not add it to tests that only check the `exec:`/`cd:` prefix.

- [ ] **Step 3: Run the package**

Run: `go test -race ./cmd/bridge`
Expected: PASS. On Linux nothing is skipped: `go test ./cmd/bridge -v 2>&1 | grep -c SKIP` reports the same count as on `main`.

- [ ] **Step 4: Commit**

```bash
git add cmd/bridge/testenv_test.go cmd/bridge/preflight_test.go cmd/bridge/sessions_attach_test.go cmd/bridge/sessions_attach_picker_test.go
git commit -m "test(core): skip tmux-launcher assertions on Windows (#319)"
```

### Task 5: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** Run `test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run`. Expected: clean.
- [ ] **Step 2:** Run `go test -race ./...`. Expected: PASS for the full suite.
- [ ] **Step 3:** Run `GOOS=windows go vet ./... && GOOS=windows go test -c -o /dev/null ./cmd/bridge && GOOS=windows go test -c -o /dev/null ./internal/nav`. Expected: no output, exit 0.
- [ ] **Step 4:** In the PR body, state that the Windows run itself is a manual post-merge check on a Win11 host (`go test ./cmd/bridge ./internal/nav -timeout 3m` and `gofmt -l .`). Also state that the #340 hang may still mask results.
