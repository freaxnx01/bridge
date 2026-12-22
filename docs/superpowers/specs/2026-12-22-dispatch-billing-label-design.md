# `bridge dispatch` applies the host's billing label — design

Issue: #511. Related: #401, #432.

## Problem

The pipeline picks its Claude OAuth secret from the issue's `billing:team` /
`billing:personal` label. `bridge dispatch` applies `ai-implement` without one,
so a run bills whatever the repo's default `CLAUDE_CODE_OAUTH_TOKEN` holds
instead of the subscription of the host that dispatched it. `/gh:implement`
already reads the host's choice from `host.conf`.

## Goals and non-goals

- Every issue `bridge dispatch` hands over, new or retried, carries the host's
  billing label before the trigger lands.
- A misconfigured host dispatches nothing. A silent fallback is the failure this
  issue exists to remove.
- A host without the setting behaves as today.
- Not covered: labels applied by hand or through the MCP `add_labels` tool,
  per-subscription budgets (#401), and showing the billing label in the cockpit.

## Approaches

1. **Read `host.conf` in Go (chosen).** A small parser with the same rules as
   agent-workflow's `scripts/lib/host-billing.sh`. Works on Windows and needs
   nothing installed. Cost: the rules exist twice, pinned here by a table test.
2. **Call `host-billing.sh`.** One implementation, but needs bash and an
   installed agent-workflow, which breaks bridge's PowerShell parity rule.
3. **A `billing` key in bridge's `dispatch.json`.** Simplest to read, but a second
   source of truth next to `host.conf`, and the issue asks for the same file.

## Reading the setting

Path: `$AGENT_WORKFLOW_HOST_CONF` when non-empty, else
`~/.config/agent-workflow/host.conf`. `XDG_CONFIG_HOME` is ignored, because the
script ignores it. An unresolvable home directory is an error.

| `host.conf` | Result |
|---|---|
| file missing, or no `billing` key | no label |
| `billing=team` / `billing=personal` | that label |
| `billing=` | error |
| any other value, including `Team` | error |
| not a regular file, or unreadable | error |

Syntax: `key=value`. Whitespace around line, key and value is trimmed (including
CR). Blank lines, `#` lines, lines without `=` and other keys are ignored. The
last `billing` line wins. Errors name the file and the value.

## Applying it

- The setting is resolved once per tick. The error surfaces on the first live
  dispatch, so a tick with nothing to dispatch and a `dry_run` lane are unaffected.
- For each live dispatch, before the trigger: add the host's label, then remove
  the opposite one. GitHub's REST API has no combined call. Removing a label the
  issue does not carry already counts as success.
- One call site covers both paths. It runs before the retry's label swap, so a
  billing failure never leaves `ai:retrying` behind, and the swap's four step
  numbers, which decide booking, stay as they are.
- Any billing failure sends no trigger, books no run and stops the tick with an
  error naming the issue. The ledger, state and lane counters are still written.

## Testing

- Parser table for every row above, plus duplicates, comments and CRLF.
- Full ticks against the fake forge: new dispatch and retry with `team`, invalid
  value, no `host.conf`, and each of the two billing calls failing.
- `TestMain` points `AGENT_WORKFLOW_HOST_CONF` at a missing file. Otherwise the
  existing dispatch tests would read the developer's real `host.conf`.

## Assumptions

- **A1** [high] Retries get the label too. Rejected: new dispatches only. A retry
  also hands the issue to the pipeline (`cmd/bridge/dispatch.go:439`), and the
  issue says "every issue".
- **A2** [high] The rules are reimplemented in Go. Rejected: calling
  `host-billing.sh`; bridge must also work under PowerShell (`AGENT-NOTES.md:75`).
- **A3** [high] An invalid value stops the tick at the first live dispatch, like
  any label failure today (`cmd/bridge/dispatch.go:453-456`). Rejected: carrying
  on, because the setting is host-wide and every later issue would fail the same way.
- **A4** [high] `XDG_CONFIG_HOME` is not honoured, although `dispatch.json` honours
  it (`cmd/bridge/dispatch.go:188-194`). Rejected: following it, since bridge and
  `/gh:implement` could then read different files.
- **A5** [med] The labels are not created up front. Rejected: a label-creation
  client method. bridge already adds `ai:retrying` without creating it
  (`internal/dispatch/redispatch.go:42-45`), relying on GitHub to create missing
  labels. A label created that way has the default colour and no description.
- **A6** [med] `--dry-run` does not report the billing label or a bad setting.
  Rejected: a new output field; the issue asks only about real dispatches.

## Consequences

- Each dispatch costs two more GitHub calls on a host with the setting.
- A bad `host.conf` stops all live dispatching on that host until it is fixed. The
  tick's error and the dispatch journal say why.
- A repo without the matching `_TEAM` / `_PERSONAL` secret still depends on how
  agent-workflow handles that; bridge does not check it.
- A lane whose explicit `labels` list contains a `billing:*` entry can still put
  both labels on an issue.
