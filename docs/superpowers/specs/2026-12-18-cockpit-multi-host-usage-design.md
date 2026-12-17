# Cockpit weekly usage: include other machines (#454) — design (blocked)

Status: **blocked — needs a human decision before planning.** Written by a
headless `/enrich` run (2026-12-18). No implementation plan exists yet.

## Intent

#452 ships a weekly "where did my subscription go" view in the cockpit Stats
area that reads **this host's** transcripts only
(`docs/superpowers/specs/2026-12-17-cockpit-weekly-usage-design.md:36-44`,
`thisHostOnly: true` at `:230`). The same subscription is also used from WSL2
and Win11, whose `~/.claude/projects` transcripts never reach the bridge host,
so the view under-reports. #454 closes that gap.

## Goals

- The weekly report covers usage from every machine that uses the
  subscription, not just the bridge host.
- Rows are deduplicated across hosts on `message.id` + `requestId` (the #452
  scanner's key; both are globally unique).
- A per-host breakdown appears in the Stats area; the "this host only" label
  (and `thisHostOnly: true`) is dropped once all known hosts report.
- A host that has not reported recently is visible as stale, not silently
  missing.

## Non-goals

- The real weekly-limit percentage (still not exposed; unchanged from #452).
- Changing how the dispatch budget rung measures usage.

## Anti-goals

- **Transcript content leaving a machine.** Only token counts and metadata
  (timestamp, model, session id, project/cwd label, main/subagent, source,
  `message.id`, `requestId`, host) may be shipped. Never prompt or response text.
- A new internet-facing write surface without authentication.

## Constraints

- Depends on #452's scanner, report and `/api/usage/weekly` endpoint. Those
  live in PR #466, which is **open and blocked** (`ai:review-blocked`,
  `ai:checks-blocked`); `main` does not have them yet. Any plan must build on
  #466's merged shape, not on today's `main`.
- Win11 is Windows: whatever runs there must be a Go binary built for Windows
  (the `justfile` has a `[windows]` section) or PowerShell 5.1 per the base
  scripting rules.
- Machines are not always on, and Win11 is only reachable over VPN.

## Approaches

1. **Push pre-aggregated rows over the existing bridge MCP endpoint.**
   Each machine runs `bridge usage push` (the #452 scanner, emitting per-turn
   rows with metadata only) on a schedule and sends them to a new MCP tool or
   HTTP route on `https://bridge-mcp.home.freaxnx01.ch/`, authenticated with
   the existing static bearer token (`docs/client-connections.md:15-20`). The
   bridge host stores rows per host and merges them into the weekly report.
   Trade-off: reuses an authenticated channel every client already has, works
   when the bridge cannot reach the client (Win11 behind VPN, sleeping
   laptops). But the token currently lives only in `~/.claude.json` for Claude
   Code; a scheduled job would need its own copy, and the endpoint gains a
   **write** path.
2. **Bridge pulls from a small per-host agent/endpoint.** Each machine exposes
   pre-aggregated rows; bridge polls them. Trade-off: no write path on the
   public endpoint, but needs a listener and inbound reachability on every
   client (bad fit for Win11 and sleeping machines) plus a new credential per
   host.
3. **Periodic file sync of pre-aggregated rows** (e.g. rsync/scp of a JSONL
   export to `~/.cache/bridge/usage-hosts/<host>.jsonl` on the bridge host).
   Trade-off: simplest server side (just read more files), but needs SSH keys
   from each client to the bridge host and a scheduler on Windows.

Leaning: **Approach 1** — the only one that reuses an existing authenticated
channel and tolerates unreachable clients. Not decided: see Blocked items.

## Blocked items (need a human)

- ⛔ **Credentials.** Every approach puts a credential on each client that a
  non-Claude scheduled job can read (a copy of the bridge bearer token,
  a new per-host token, or an SSH key). That is a one-way door the headless
  run may not decide.
- ⛔ **Predecessor.** #452 (PR #466) is not merged and is review/checks-blocked.
  The plan cannot cite the scanner/report code until it lands.
- [low] Transport choice among the three approaches above.
- [low] Scheduling on clients: Windows Task Scheduler on Win11, cron/systemd
  user timer on WSL2 — or a Claude Code `Stop` hook that pushes after each
  session instead of a timer.

## Left to the builder (once unblocked)

- Storage layout for remote rows on the bridge host (per-host JSONL vs. one
  ledger) and retention (two windows suffice for current + previous).
- Stale-host threshold and how it is shown.
- The exact JSON additions to `/api/usage/weekly` (`hosts[]` with
  `lastReportAt`, per-host totals; `thisHostOnly` false once all configured
  hosts are fresh).
