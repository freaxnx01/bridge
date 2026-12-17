# `cmd/bridge` test suite hangs on Windows (#340)

Status: **draft, blocked on a Windows reproduction** (headless quick-mode
enrichment, 2026-12-17). There is no implementation plan yet. See
*Blocked* below.

## Intent

`go test ./cmd/bridge` on Windows 11 runs into Go's default 10-minute timeout
(`FAIL … cmd/bridge 602.349s`). The same package passes on Linux CI in about
25 s. Only the tail of the output was kept, so nobody knows which test hangs.

## Blocked

The cause is unknown and cannot be reproduced here:

- The enrichment host is Linux and has no wine.
- The implementing agent also runs on Linux. The #319 spec states this
  constraint (`docs/superpowers/specs/2026-12-17-windows-test-suite-design.md`).
- CI has no Windows job. `windows-latest` was excluded "by request"
  (`.github/workflows/go.yml:13-17`, `db0781a`).

Any fix written now would guess at the hanging test. A human has to:

1. Run the suite on Windows **after #319 has landed**, so its `USERPROFILE`
   and path fixes do not muddy the result:
   `go test ./cmd/bridge -v -timeout 3m`. The timeout panic prints the running
   test and a goroutine dump. Attach both to #340.
2. Decide whether CI gets a `windows-latest` job again. That reverses an
   explicit earlier request, so it is the operator's call.

Once the failing test is known, re-run `/enrich 340` to produce the plan.

## Leads from static reading (hypotheses, unverified)

1. **Fake-`git` tests build `PATH` with `:`, not `os.PathListSeparator`.**
   - `cmd/bridge/sync_auto_test.go:19`
   - `cmd/bridge/sync_now_test.go:20`, `:49`
   - `cmd/bridge/sync_now_lock_test.go:28`
   - `cmd/bridge/launch_test.go:44`
   - `cmd/bridge/preflight_test.go:562`, `:593`, `:615`

   The shims are `#!/bin/sh` files with no extension, so Windows would not
   run them even with a correct separator. The **real** Git for Windows
   runs instead. The fake repos (`writeFakeRepos`,
   `cmd/bridge/list_test.go:35-60`) are empty `.git` directories, so git
   walks up from `%TEMP%`. Git Credential Manager can block on a GUI or
   console prompt, which would hang the subprocess, and `bridgeCmd`
   (`cmd/bridge/main_test.go:97-101`) has no deadline. This is the most
   likely candidate.
2. **Signals that Windows ignores.**
   - `watch --stop` sends `SIGTERM` (`cmd/bridge/watch.go:59`), which
     Windows does not support.
   - `watch` (`cmd/bridge/watch.go:102-103`) and `sync --auto`
     (`cmd/bridge/sync_auto.go:56-57`) loop until `SIGINT`/`SIGTERM`.

   A test that relies on stopping either loop by signal, rather than through
   `BRIDGE_TEST_MAX_ITERATIONS`, would never return.
3. **`TestSyncNowBlocksOnLock`** (`cmd/bridge/sync_now_lock_test.go`). The
   Windows lock (`internal/store/lock_windows.go`) uses a blocking
   `LockFileEx`, which matches the Unix semantics. The test bounds its own
   wait to 2 s, but the goroutine running `runSyncNow` calls the real git
   (lead 1). Lower likelihood.

## Likely shape of the fix (for the follow-up plan)

- Fake binaries become portable: `os.PathListSeparator`, plus either a `.bat`
  or `.cmd` shim or a tiny Go-built helper on Windows. Tests that need a POSIX
  shell skip on Windows with a reason.
- Give `bridgeCmd` subprocesses a deadline, such as `exec.CommandContext`
  bounded by `t.Deadline()`. A future hang then fails one named test instead
  of the whole package.
- No production behaviour changes unless the dump shows a production bug.

## Non-goals

- The platform-assumption test failures, `.gitattributes` and `gofmt`. Those
  belong to #319.
