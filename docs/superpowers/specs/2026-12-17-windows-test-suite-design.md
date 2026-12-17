# Test suite and gofmt pass on a Windows checkout (#319)

Status: approved (headless quick-mode enrichment, 2026-12-17)

## Intent

Make it possible to verify changes locally on a Windows 11 checkout (pwsh, Git
for Windows, `core.autocrlf=true`). Linux CI is green; on Windows, `gofmt -l .`
flags every file and many `cmd/bridge` tests fail on platform assumptions in the
**tests**, not on production bugs. Worse, `TestInitBash*` and `TestDoctor*` set
only `HOME`, while `os.UserHomeDir()` reads `USERPROFILE` on Windows
(`cmd/bridge/init.go:94`, `cmd/bridge/doctor.go:77`). On Windows those tests read
and write the developer's **real** `~/.bashrc`.

## Goals

- `.gitattributes` pins LF in the working tree: `* text=auto eol=lf`. The index
  is already 100% LF (`git ls-files --eol`: 776 `i/lf`, 3 empty), so
  renormalisation is a no-op. This fixes `gofmt -l .`, and it also fixes
  `internal/nav` golden tests. `assertGolden`
  (`internal/nav/navtest_test.go:119-138`) compares raw bytes, so a CRLF
  `testdata/*.golden` mismatches. `shortRepo` (`internal/nav/agents.go:28`) is
  pure string code and not the cause.
- Fix the known failing families by making the tests portable. Linux
  expectations stay byte-identical, and each assertion still checks the same
  behaviour:
  - `TestReposRoots*` (`cmd/bridge/bases_test.go:25-95`): `dedupeAbs` runs
    `filepath.Abs`, so `/a` becomes `C:\a`. Pass expectations through an
    `absPath` helper. `TestReposRootsDefault` also sets `USERPROFILE`.
  - `TestRemoteCloneDirs*` (`cmd/bridge/picker_remote_test.go:72-117`):
    `remoteCloneDirs` builds with `filepath.Join`. Build the expectations with
    `filepath.Join` too.
  - `TestInitBash*` (`cmd/bridge/init_test.go`, 17 `"HOME="+home` sites) and
    `TestDoctor*` (`doctorEnv`, `cmd/bridge/doctor_test.go:65-91`): also set
    `USERPROFILE` to the fake home.
  - `TestPickerFixtureCD` (`cmd/bridge/picker_test.go:49`) and
    `cmd/bridge/preflight_test.go:108`: compare `filepath.Base` of the `cd:`
    path, not a `/bridge` suffix.
  - Tests asserting the **tmux launcher** output (`exec:tmux …`,
    `has-session`, `switch-client`, `sh -c`) skip on Windows with a reason.
    `launcher.New()` is `WT` there (`internal/launcher/wt.go:16-36`), and the
    tmux launcher is `!windows`-tagged. Known set:
    - `TestPreflightOpenWithAgentEmitsExec`
    - `TestPreflightOpenWithAgentInsideTmuxEmitsSwitchClient`
    - `TestPreflightOpenWithWorktreeAgent`
    - `TestPreflightOpenDefaultAgentClaudeNamesSession`
    - `TestPreflightOpenTermFallback`
    - `TestPreflightSessionsAttachEmitsExec`
    - `TestSessionsAttachUnknownExits2`
    - `TestPreflightSessionsAttachPickerFixture`

## Non-goals

- **The >10-minute hang**: owned by #340.
- **Re-adding `windows-latest` to CI.** `.github/workflows/go.yml:13-17` says it
  was excluded "by request" (`db0781a`). Windows CI is #340 / #74's decision.
- **Production code changes.** Windows output (`C:\` paths, `wt.exe new-tab`)
  is the correct behaviour.
- **`dispatch*_test.go`, `merge_test.go`, `pipeline_test.go`, `list_test.go`.**
  These contain `/…` literals, but no failure was observed in them. Fix only
  what a Windows run proves broken, in a follow-up.

## Constraints

- No Windows runner, and the implementing agent runs on Linux. The fixes are
  inferred from code. Automated verification is limited to the following:
  - `GOOS=windows go vet ./...` compiles clean.
  - `GOOS=windows go test -c` builds the affected packages.
  - The full Linux suite stays green.
- `t.Skip` only for a genuinely platform-specific code path, with a reason
  string. There is precedent for `runtime.GOOS` branching in tests:
  `cmd/bridge/main_test.go:53` and `cmd/bridge/doctor_test.go:45`.
- No new dependencies.

## Approaches

1. **Portable tests plus `.gitattributes`** (chosen). This is the smallest
   change, and Linux expectations are unchanged.
2. **Skip all of `cmd/bridge` on Windows.** Rejected: it would hide the real
   `.bashrc` clobbering and make local Windows verification worthless.
3. **Normalise in production** (for example, emit `/` paths on Windows).
   Rejected: it changes user-visible behaviour to suit tests.

## Left to the builder

- Helper names and placement: a shared `cmd/bridge/testenv_test.go` is
  suggested.
- Whether a tmux-asserting test gets a Windows branch that asserts the
  `wt.exe new-tab` prefix instead of skipping. Skipping is the default.
