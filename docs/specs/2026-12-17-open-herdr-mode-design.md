# `bridge <repo>` under Herdr: one session model, not two (#274)

Status: approved (headless quick-mode enrichment, 2026-12-17)
Follow-up 1 of #260. Builds on `docs/specs/2026-09-03-nav-herdr-mode-design.md`.

## Intent

Inside a Herdr pane, `br nav` opens agents as **Herdr tabs**, but `br <repo>`
still emits a tmux `exec:` directive and replaces the calling shell with a tmux
session. The two routes cannot see each other: a session from one is invisible
to the other's discovery, and the second route opens a duplicate instead of
reusing the first. `br <repo>` is the most-used entry point, so this has a
visible effect every day.

Goal: under Herdr, every shell-path launch (`br <repo>`, `br open <repo>`, the
bare picker `br`, the remote picker `br -r` / `br --refresh`) goes through the
same `herdr.Client` backend nav uses. The result is one slot, one tab, and the
calling shell survives.

## Goals

- `HERDR_ENV=1` (or `BRIDGE_LAUNCHER=herdr`): the shell path launches through
  `herdr.Client.Launch`. That gives the same slot id as nav
  (`core.SlotID(repo, worktree)`), the same attach-first idempotency and the same
  `singleflight` collapse.
- The calling shell is not replaced. Bridge runs the launch itself, then tells
  the shim to do nothing more.
- No silent fallback to tmux. A Herdr failure exits non-zero with the error on
  stderr.

## Non-goals

- `bridge sessions`, `sessions attach`, the WebUI catalogue and the legacy TUI
  (follow-ups 2/3 of #260). They stay tmux-only.
- `bridge launch` (detached, scripted launch). It is not the shell path and stays
  tmux-only.
- PowerShell shim changes. Herdr is a unix multiplexer.
- Any change to `internal/herdr`. Its `Launch` already does the right thing.

## Anti-goals

- Changing a single byte of output when neither `HERDR_ENV=1` nor
  `BRIDGE_LAUNCHER=herdr` is set.
- Re-running the command after a successful launch (see the directive choice
  below).

## Key finding: `noop` is the wrong directive

The issue suggests emitting `noop` after a Herdr launch. But in
`shims/bridge-shim.sh:40` a `noop` makes the shim run `command bridge "$@"`
again. After a successful launch that would re-run `bridge <repo>` through
cobra, a second action. `cancel` (`shims/bridge-shim.sh:41-44`) is a silent
`return 0` that does not re-run anything, which is exactly "launch done, leave
the shell alone". It is already emitted by `shellbridge.EmitCancel`. Inventing
a new directive (say `done`) would need every installed shim redeployed, and an
old shim would print `unknown directive`. That would change a public interface
for no gain.

## Approaches considered

1. **Insert a Herdr branch ahead of the existing tmux code (chosen).** Add a
   helper `herdrSelected(getenv, warn) bool`, extracted from `selectBackend` so
   the precedence lives in one place. Each shell-path entry point checks it
   first and, if it is true, launches through a `launcher.Backend` and returns.
   The tmux / Windows Terminal code below is not edited at all, so "unchanged
   when HERDR_ENV is unset" holds by construction.
2. **Route the tmux path through `launcher.Backend` too.** That would be one
   code path for both backends. Rejected: `tmuxBackend` has no notion of
   `LaunchArgvNested` (the `$TMUX` switch-client branch, `preflight.go:236-240`).
   So either the Backend interface grows a nested variant, or the existing
   preflight tests change. Both break the "tmux path untouched" and "tests pass
   unedited" criteria.
3. **Emit `exec:` of a `herdr …` command line for the shim to run.** Rejected:
   Herdr's launch is a multi-call sequence with retries, attach-first lookup and
   `singleflight`, not one argv. Flattening it into a shell line duplicates
   `internal/herdr` in shell.

## Design

### Backend selection (`cmd/bridge/backend.go`)

Extract the body of `selectBackend` into
`herdrSelected(getenv func(string) string, warn io.Writer) bool`, which keeps
the existing precedence and the bogus-value warning. `selectBackend` becomes
"`herdr.New()` if `herdrSelected`, else `launcher.NewBackend()`". Its behaviour
and tests are unchanged.

### Shell-path consumer (new `cmd/bridge/preflight_herdr.go`)

- `launchViaBackend(ctx, out, b launcher.Backend, slot, dir, spec) error`:
  - calls `b.Launch` and branches on the plan;
  - for an exec plan, runs `emitLaunch(out, argv)`;
  - for a run plan, runs it, then `shellbridge.EmitCancel(out)`;
  - when the run fails, returns the wrapped error and emits nothing;
  - when the plan has neither form, returns an error.
- `backendSlotLive(b launcher.Backend, slot string) bool` reports whether
  `b.Live()` lists `slot`. **If `Live` fails it returns `true`**, so an unknown
  state skips the pre-launch `git pull` rather than pulling under a possibly
  live agent.
- `runHerdrLaunch(out, b, slot, dir, spec) error` wraps `launchViaBackend` with
  a context that Ctrl-C cancels (`signal.NotifyContext(…, os.Interrupt)`) and a
  60 s timeout.
- `herdrOpen(out, b, t launchTarget, noSync bool) error` runs
  `finalizeLaunch(&t, noSync || backendSlotLive(b, t.Slot))`, then
  `runHerdrLaunch`.
- `herdrPickerLaunch(out, b, repo core.Repo) error` mirrors the picker tail:
  1. Run `maybePreLaunchSync(repo.Path, slot, backendSlotLive(b, slot))`.
  2. With no default agent, emit `EmitCD`, the same as today's picker.
  3. Otherwise apply `withClaudeName` and `ensureClaudeRelabel`, then call
     `runHerdrLaunch`.

### Wiring (`cmd/bridge/preflight.go`)

Add three insertions and nothing else:

- `preflightOpen`: right after the `!t.HasAgent` → `EmitCD` guard and before
  `finalizeLaunch`, `if herdrSelected(os.Getenv, os.Stderr) { return herdrOpen(out, herdr.New(), t, noSync) }`.
  Selection therefore happens before the `$TMUX` branch.
- `preflightPicker` and `preflightPickerWithRemote`: right after the MRU touch,
  `if herdrSelected(...) { return herdrPickerLaunch(out, herdr.New(), repo) }`.

### Why the pre-launch sync needs the backend's view

`maybePreLaunchSync` skips the `git pull` for a live slot via `sessionLive`,
which asks **tmux** (`preflight.go:337-348` → `loadSessions`). Under Herdr that
always returns false, so `br <repo>` on a repo nav already opened would pull
under the running agent, the very thing #90 guards against. The Herdr branch
passes `noSync = true` when Herdr reports the slot live.
`maybePreLaunchSync` itself is not edited.

### Test isolation

`TestMain` (`cmd/bridge/main_test.go`) unsets `HERDR_ENV`, `BRIDGE_LAUNCHER`,
`HERDR_WORKSPACE_ID` and `HERDR_BIN_PATH`. Without this, running the suite
inside a Herdr pane would send every existing `exec:tmux …` preflight test down
the new branch. That would break "existing tests pass unedited" for whoever
runs them in Herdr, which is the main dev environment.

### Tests

- **In-process**, with a hand-rolled fake `launcher.Backend`:
  - each of `launchViaBackend`'s branches;
  - `backendSlotLive`, including the error case;
  - a `herdrSelected` table.
- **Subprocess** (`!windows`), with a fake `herdr` shell script via
  `HERDR_BIN_PATH` that logs its argv and returns Herdr JSON envelopes:
  - a fresh launch creates a tab and starts the agent, and the directive is
    `cancel`;
  - a live agent for the slot is focused, with no `tab create` (reuse);
  - a failing herdr exits non-zero with no `exec:` (no fallback);
  - `BRIDGE_LAUNCHER=tmux` with `HERDR_ENV=1` still emits `exec:tmux`.

## Left to the builder

Exact error wording and helper placement inside the new file.

## Verification

CI has no Herdr server. Someone must run it manually inside Herdr before calling
this done (the last plan task), as in #260.
