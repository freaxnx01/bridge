# `bridge init` on PowerShell writes the default-agent env lines (#290)

Status: approved (headless quick-mode enrichment, 2026-12-17)

## Intent

`bridge init --shell powershell` accepts `--agent` / `--agent-args` but
`initPowerShell` (`cmd/bridge/init.go:257`) ignores them, so on Windows
`BRIDGE_DEFAULT_AGENT` is never set, `bridge <repo>` / `bridge nav` never
auto-launch an agent, and `bridge doctor`'s own remediation
(`cmd/bridge/doctor.go:216`) is a no-op. The PowerShell path must mirror what
`initBash` (`cmd/bridge/init.go:93-189`) already does.

## Goals

- `initPowerShell` takes `agent` and `agentArgs`; the cobra `RunE` passes them
  (`cmd/bridge/init.go:70`).
- Same claude default-fill as bash (`init.go:134-139`): when `--agent` is empty
  and the profile has no `$env:BRIDGE_DEFAULT_AGENT =` assignment, use
  `claude` + `--remote-control --dangerously-skip-permissions` (args only
  defaulted when `--agent-args` is also empty).
- Upsert `$env:BRIDGE_DEFAULT_AGENT` and `$env:BRIDGE_DEFAULT_AGENT_ARGS` with
  replace-in-place semantics; unchanged value → no change; empty value → line
  left untouched.
- `--dry-run` prints the lines it would set and writes nothing.
- The paste output (non-Windows host, or `$PROFILE` unset) includes the
  `$env:` lines, so pasting it yields a working setup.

## Non-goals

- `--alias` for PowerShell (bash-only today).
- The profile-path resolution (`os.Getenv("PROFILE")`, `init.go:270`) and the
  existing source-line presence check (`init.go:277-283`) — unchanged.
- Doctor changes: its hint becomes correct once init works.

## Approaches

1. **Pure helper + thin I/O wrapper (chosen).** Extract
   `planPowerShellProfile(content, agent, agentArgs string)` returning the new
   content, the source block and a summary of set lines; `initPowerShell` only
   reads/writes/prints. Testable on Linux CI, where `initPowerShell` never
   touches a file (`init.go:265`) and there is no Windows runner
   (`README.md:261`).
2. Make `initPowerShell` write on any GOOS when `$PROFILE` is set, and test it
   via the binary like the bash tests. Rejected: changes the documented
   non-Windows "print to paste" behaviour.
3. Generalise `upsertExport` with a line-format parameter. Rejected: the bash
   matcher is a fixed prefix; PowerShell needs case-insensitive, whitespace
   flexible matching and different quoting — a shared abstraction would be
   the wrong one.

## Design

- `psQuote(v)`: always single-quoted, embedded `'` doubled (`''`). Always
  quoted because a bare word on the right of `$env:X =` is a command call.
- `upsertPSEnv(content, name, value)`: target line
  `$env:NAME = 'value'`. Matches an existing line with
  `(?i)^\s*\$env:NAME\s*=` (name regexp-quoted; the `\s*=` anchor keeps
  `BRIDGE_DEFAULT_AGENT` from matching `BRIDGE_DEFAULT_AGENT_ARGS`). Compares
  with any trailing `\r` trimmed and preserves that `\r` on replace, so a CRLF
  profile is not reported as changed on every run. Appends with `\n` when no
  line matches.
- Default-fill detection uses the same matcher, not a substring check.
- Write path becomes a whole-file `os.WriteFile` (as bash, `init.go:177`)
  instead of `O_APPEND`, because replace-in-place needs it. Order: upserted
  `$env:` lines in the content, then the source block appended (as bash,
  `init.go:165`).
- Messages mirror bash: `✓ <profile> already configured for bridge; nothing to
  add.`, `Would append to …`, `Would set in <profile>: $env:X = '…'`,
  `✓ Updated <profile> (N source line(s) added, M env var(s) set)`.

## Left to the builder

Exact helper names/signatures and message wording, within the above.
