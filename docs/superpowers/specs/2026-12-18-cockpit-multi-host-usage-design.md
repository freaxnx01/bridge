# Cockpit weekly usage: include other machines (#454) — design

Status: approved (headless enrich, 2026-12-22). Replaces the blocked draft of
2026-12-18; the operator settled the open items in the issue comment of
2026-12-22.

## Intent

The cockpit's Stats area (#452) reads the transcripts of the bridge host only.
The same Claude subscription is also used on WSL2 and Win11, so the weekly
view under-reports. This closes the gap.

## Goals

- The weekly report covers every machine that uses the subscription.
- Turns are deduplicated across machines on `(message.id, requestId)`.
- The Stats area shows cost per machine, and drops "this host only" once every
  configured machine reports.
- A machine that stopped reporting shows as stale, never silently missing.

## Non-goals

- The real weekly-limit percentage. Figures stay API-equivalent.
- Any change to the dispatch budget rung.
- Pushing another machine's dispatch ledger: only the bridge host dispatches.
- A CLI for managing machine tokens.

## Anti-goals

- **Transcript content leaving a machine.** A push carries token counts and
  metadata only, never prompt or response text and never a raw `cwd`.
- A push token that can do anything but push usage for its own machine.
- A failed or misconfigured push erasing what a machine reported before.

## Approaches

1. **Push from each machine to a new route on the bridge MCP endpoint**
   (picked, confirmed). Works for machines the bridge cannot reach: Win11 is
   behind a VPN, laptops sleep.
2. Bridge pulls from an agent on each machine. Needs a listener and inbound
   reachability on every client.
3. File sync (rsync/scp). Needs SSH keys to the bridge host, no gain over push.

Within approach 1 each push is a **full snapshot of the last 15 days** that
replaces the machine's previous one. Incremental pushes were rejected: they
need a cursor on the client and a merge and retention rule on the server. A
busy host has about 27,000 assistant rows per fortnight before deduplication
(measured 2026-12-22), roughly half that after it, so a snapshot is a few MB of
JSON and well under 1 MB gzipped.

## Design

```
WSL2 / Win11                              bridge host
bridge usage push  ──HTTPS, own token──▶  bridge mcp serve   POST /usage/push
 (hourly timer)                             │ writes ~/.cache/bridge/usage-hosts/<name>.json
 scan → label → rows                        ▼
                                          bridge serve       GET /api/usage/weekly
                                            local transcripts + snapshots, deduplicated
```

### Machine registry

`usage.hosts` in `dispatch.json`, read by both processes on every request:

```json
"usage": { "hosts": { "wsl2": { "token_sha256": "<64 hex>" }, "win11": { "token_sha256": "<64 hex>" } } }
```

- Only the SHA-256 of a token is stored. The token is 32 random bytes, so a
  plain hash is enough.
- Deleting an entry revokes the machine at once, without a restart, and takes
  its usage out of the report.
- Names match `^[a-z0-9][a-z0-9_-]{0,31}$`; they become file names. An entry
  with a bad name, a bad digest, or a digest another entry already uses is
  ignored and listed in `warnings`.
- The machine's name comes from the entry its token matches, never from the
  request: WSL2 and Windows usually share one hostname.

### `POST /usage/push` (on `bridge mcp serve`)

- Mounted beside the MCP handler in both auth modes. It checks its own token:
  the MCP bearer token does not open it, and a push token opens nothing else.
- It needs its token under `--no-auth` too. `--read-only` does not disable it:
  that flag governs MCP tools, and the route is inert until `usage.hosts` has
  an entry.
- Body: gzipped JSON `{"rows": [...]}`, at most 16 MiB compressed and 128 MiB
  decompressed.

| Status | When |
|---|---|
| 200 `{"host","rows"}` | stored |
| 400 | not JSON, `rows` missing, or an invalid row; nothing is stored |
| 401 | missing or unknown token; the body is not read |
| 405 | not `POST` |
| 413 | over a size limit |
| 415 | not `Content-Encoding: gzip` |
| 500 | config unreadable or the write failed |

A row: `at`, `model`, `input`, `output`, `cacheRead`, `cacheWrite`,
`sessionId`, `source`, `project`, `worktree`, `subagent`, `messageId`,
`requestId`. A row is invalid with a zero `at`, a negative count, or a `source`
other than `interactive` / `autopilot`.

**The client labels, the server prices.** `source`, `project` and `worktree`
depend on the client's home directory and path separators, which a Linux server
cannot interpret. Model and token counts are priced with the server's table.

### `bridge usage push` (client)

- `--url` or `BRIDGE_USAGE_URL`: the full push URL. No default. `https` is
  required unless the host is loopback (the SSH-tunnel setup).
- Token: `--token-file`, else `BRIDGE_USAGE_TOKEN`, else
  `BRIDGE_USAGE_TOKEN_FILE`. Never an argument.
- A missing transcript directory is an error and nothing is sent; otherwise a
  wrong path would replace good data with nothing.
- Redirects are not followed: a login proxy's `302` must read as a failure.
- Runs hourly: a systemd user timer on WSL2, Task Scheduler on Win11.

### `GET /api/usage/weekly`

- `hosts`: `[{"name","local","lastReportAt","stale"}]`, the bridge host first,
  then the configured machines by name. `lastReportAt` is server time, `null`
  for a machine that never reported.
- `stale`: no push within 24 h. A stale machine's stored turns still count.
- `current.byHost` / `previous.byHost`: cost per machine from transcripts only,
  like `byModel`; pipeline runs belong to no machine.
- `thisHostOnly` is `false` only when at least one machine is configured and
  none is stale.
- An unreadable snapshot is a warning and a stale machine, not a `502`.
- Deduplication: the bridge host's own row wins, then machines by name.

### Stats area

```
Subscription usage
Cost shown is API-equivalent — … , across 3 machines. It is not your …

! win11 has not reported since 12/20/2026, 6:00 PM — its usage since then is missing.

Machine (transcripts only)
  bridge-host   61%   $373
  win11         27%   $165
  wsl2          12%    $74
```

| State | Subtitle says |
|---|---|
| no machine configured | `this host only` (as today, no machine table) |
| at least one stale | `incomplete: 2 of 3 machines reporting` + one banner per stale machine |
| all fresh | `across 3 machines` |

## Assumptions

- **B1** [confirmed] A new per-host token: dedicated, revocable, scoped to the
  push route. Not the MCP bearer token (operator, 2026-12-22).
- **B2** [confirmed] The predecessor #466 is merged (operator, 2026-12-22).
- **A1** [confirmed] Clients push to a new route on the existing bridge
  endpoint (operator, 2026-12-22).
- **A2** [confirmed] A scheduled `bridge usage push` (operator, 2026-12-22).
- **A3** [high] The route lives on `bridge mcp serve`, not `bridge serve`.
  Rejected: the cockpit's port, which is published behind Authentik
  forward-auth (`docs/cockpit.md`, "Rollout") that a scheduled job cannot pass.
- **A4** [high] The client resolves the labels. Rejected: sending `cwd`.
  `internal/usage/classify.go:116-122` compares paths with the server's own
  separator and home.
- **A5** [med] Token hashes live in `usage.hosts` in `dispatch.json`. Rejected:
  an environment variable; the two services have separate environment files, so
  the list would drift. The Stats settings already live there
  (`internal/dispatch/types.go:59-75`).
- **A6** [med] Every push is a full 15-day snapshot. Rejected: incremental.
- **A7** [med] Stale after 24 h, with an hourly push. A constant, not a setting.
- **A8** [med] `thisHostOnly` turns `false` only when every configured machine
  is fresh. Rejected: as soon as one reports, which would hide a gap.
- **A9** [high] `byHost` covers transcripts only, following `byModel`
  (`internal/usage/report.go:86-88`).
- **A10** [high] No raw `cwd` leaves a machine; `project` is home-relative, and
  absolute only for work outside the home directory, as #452 already reports it.

## Consequences

- The MCP endpoint gains its first write route outside the MCP tools. A leaked
  push token can falsify one machine's usage figures and nothing more.
- Project and worktree names from every machine, work machines included, reach
  the bridge host and appear in the Stats area to whoever can read it. #518
  puts that route behind the API token.
- The same home-relative path on two machines counts as one project.
- Totals climb late when a machine was offline, so the projection can jump.
- A powered-off laptop shows as stale after a day although nothing is missing.
- Each client needs a bridge binary and a scheduled job.

## Relation to other work

- **#518** changes `registerUsageRoutes` and its test in `cmd/bridge/serve.go`;
  this work touches only `newUsageHandler` there.
- **PR #311** and **PR #312** also edit `cmd/bridge/mcp.go`; expect small
  conflicts.
