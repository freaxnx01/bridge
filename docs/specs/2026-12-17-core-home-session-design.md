# core: start a session in the home directory — Design

Issue: #192

## Intent

Every way `bridge` starts a session today is anchored to a repo: the fzf picker
lists only discovered repos (`cmd/bridge/picker.go:20`), `bridge <name>` resolves
a repo by name (`cmd/bridge/launch_target.go:41`), and `bridge launch` requires
one (`cmd/bridge/launch.go:50`, `cobra.ExactArgs(1)`). The user sometimes wants an
agent session with no repo context, such as general questions or work across
several repos. Today that means leaving bridge and starting the agent by hand. This change makes `$HOME` a
first-class launch target next to the repos.

## Goals

- The fzf picker (`bridge`, `bridge -r`, `bridge --refresh`) shows a pinned
  first row `~ (home)`. Picking it starts the configured agent in `$HOME`, or
  `cd`s there when no agent is configured. This is the same agent/cd rule that
  repo rows follow.
- `bridge --home [--agent <name>]` starts the home session directly, without the
  picker.
- `bridge launch --home [--agent …] [--rc] [--prompt …] [--json]` starts it
  detached, for scripts and the Telegram admin session.
- The home session gets its own reserved tmux slot `~home`. That slot cannot
  collide with any repo slot, and launching it again reattaches like any other
  slot.

## Non-goals

- **`bridge nav` TUI.** Its picker leads into a per-repo dashboard
  (`internal/nav/update.go:1084`). A home row there has no dashboard to open, so it
  needs its own design. Follow-up issue.
- Telegram bot picker (`bridge-bot/`), web cockpit, MCP tools.
- Herdr backend mapping. `internal/herdr/path.go:23` maps a cwd to a slot by
  basename, so a home agent running under herdr maps to `<user>`, not `~home`.
- Arbitrary directories (`bridge --dir <path>`). Only `$HOME`.
- `bridge ~`. The shell expands `~` to `/home/<user>` before bridge sees it, so
  supporting it means treating a path argument as a target. That is a separate
  feature.

## Anti-goals

- **Never `git pull` `$HOME`.** If `$HOME` is a dotfiles checkout,
  `maybePreLaunchSync` (`cmd/bridge/preflight.go:307`) would fast-forward the
  user's home directory. The home path skips the sync unconditionally.
- Never record `$HOME` in the MRU (`~/.cache/bridge/mru`). MRU consumers assume
  repo paths.

## Approaches

1. **A dedicated home `launchTarget` built by `resolveHomeTarget`** (chosen).
   `launchTarget` (`cmd/bridge/launch_target.go:19`) already carries everything
   the launchers need (slot, workdir, agent spec). A sibling constructor fills it
   for `$HOME` with `IsHome: true`. `finalizeLaunch` then skips the sync for home
   targets. Agent resolution is extracted from `resolveLaunchTarget` into a
   shared helper so both constructors resolve `--agent` /
   `BRIDGE_DEFAULT_AGENT` identically.
2. **Fake a `core.Repo` for `$HOME` and push it through `resolveLaunchTarget`.**
   Rejected: that function does a repo lookup, an MRU touch, worktree resolution
   and a sync, and each one would need an `if home` escape hatch.
3. **A positional pseudo-repo `bridge home`.** Rejected: a real repo named
   `home` would shadow it or be shadowed by it, and keyword fallback
   (`cmd/bridge/open.go:126`) would match it on substrings such as `hom`.

## Design

- `core.HomeSlotID = "~home"` (in `internal/core/slot.go`). `~` is not a legal
  forge repo-name character, so no `core.SlotID(repo, wt)` can produce it.
  tmux accepts it as a session name (verified: `new-session -s '~home'` +
  `has-session -t '~home'`). `launcher.shellQuote` quotes it.
- `launchTarget` gains `IsHome bool`. `resolveHomeTarget(agentName)` returns
  `Repo{Name: "home", Path: $HOME}`, `WorkDir: $HOME`, `Slot: core.HomeSlotID`,
  plus the resolved agent. `$HOME` comes from `os.UserHomeDir()`, and an error
  there is returned.
- `finalizeLaunch` skips `maybePreLaunchSync` when `IsHome`. It still applies the
  claude `-n home` label and relabel hook, and upserts the slot with
  `Repo: "home"`, so `bridge status` / `bridge slots` show it.
- Preflight: `--home` as the first argument routes to `preflightHome`. It accepts
  `--agent` and ignores `--no-sync` / `--rc` / `--json` the way `preflightOpen`
  does. `-w`/`--worktree` is rejected with exit 2
  (`bridge: --home cannot be combined with --worktree`). The launch emission
  shared with `preflightOpen` (nested vs. plain tmux argv, cd fallback) is
  extracted into one helper.
- Picker: both pickers prepend a `~ (home)` row that is never sorted.
  Selecting it routes to the same home launch. The test fixture
  `BRIDGE_PICKER_FIXTURE=~home` selects it.
- `bridge launch --home`: `Args` becomes `MaximumNArgs(1)`. Exactly one of
  `<repo>` or `--home` must be given, and `--home` with `-w` is rejected. Both
  errors exit 2 before any side effect. JSON output reports
  `"slot":"~home","repo":"home","dir":$HOME`.

## Left to the builder

- Exact wording of the README lines and the CHANGELOG entry.
- Whether the helper extraction lives in `launch_target.go` or a new `home.go`.
  The plan suggests `home.go`.
