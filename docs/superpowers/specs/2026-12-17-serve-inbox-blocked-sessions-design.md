# Blocked interactive sessions in the inbox — design (#375)

Status: approved (headless `/enrich --quick`, self-reviewed)
Issue: #375 — split out of #368 (inbox).

## Intent

The cockpit inbox (`bridge serve`, `#inbox`) is where a person sees every
decision point. Today it lists only pipeline issues. An interactive agent
session that stopped to ask a question (permission prompt, "input needed")
is invisible there, so the person has to walk terminals to find it. This
change puts each blocked session on the inbox as its own card, links it to
an issue when bridge can tell which one, and offers **Open in Claude** via
the session's Remote Control URL.

## What changed since the issue was written

The issue says only Herdr reports a blocked state and that
`claude agents --json` knows busy/idle only. That is no longer true. On
Claude Code 2.1.351 (probed 2026-12-17 on the agent box):

```json
{"pid":122401,"kind":"interactive","sessionId":"9729f4f3-…","name":"BI-ArchiveUploader [assl]",
 "status":"waiting","waitingFor":"input needed"}
```

`status` is one of `busy`, `idle`, `waiting`; `waitingFor` is a short
human string, `null` otherwise. The extra keys `id`/`state` are only set on
background sessions (`"id":"4511b05b","state":"done"`) and are not used here.

`herdr agent list` entries carry `agent_session.value`, which equals the
Claude `sessionId` for Claude panes, plus `pane_id`, `cwd`,
`agent_status` (`working|idle|blocked|done|unknown`).

## Goals

- Every interactive session that is waiting for input appears as a card in
  a new **Waiting for you** group at the top of the inbox.
- A card names the repo (when the session's cwd is inside a known repo), the
  session name, what it waits for, and the linked issue when known.
- **Open in Claude** opens the session's Remote Control URL when one can be
  found; the card renders without the button otherwise.
- Machines without Herdr show Claude sessions exactly the same; Herdr only
  adds non-Claude agents (copilot, opencode) that Herdr reports `blocked`.

## Non-goals

- Claude Code Notification/Stop hooks as a source (the issue says "later";
  `claude agents --json` makes them unnecessary for Claude for now).
- Answering the prompt from the web UI. The card only routes the person to
  the session.
- An age ("waiting since") — neither source reports when the wait began.
- Background (`kind: "background"`) sessions: they are dispatched agents
  with no person attached, so they never become waiting cards.

## Anti-goals

- Session links on an unauthenticated endpoint. `GET /api/inbox` is open
  (`cmd/bridge/serve.go:340`); the Remote Control URL is served only from a
  bearer-guarded endpoint, like the diff (`cmd/bridge/serve.go:355`).
- Scraping terminals on every 5 s tick. The URL is resolved lazily, once
  per session, when the card asks for it.

## Approaches

1. **agentview as the source, Herdr as a supplement (chosen).** The
   collector already polls `claude agents --json` every 5 s
   (`internal/cockpit/collector.go:99`, `:522`). Adding `waitingFor` to
   `agentview.Session` makes blocked cards nearly free and identical on
   every machine. Herdr (when the binary is on `PATH`) adds blocked
   non-Claude agents and the pane id used to read a Herdr-hosted session's
   Remote Control URL.
2. **Herdr as the primary source** (the issue's wording). Needs Herdr on
   every serve host, still misses tmux-hosted sessions, and duplicates what
   Claude already reports. Rejected.
3. **Claude Code hooks writing a state file.** Needs per-machine hook
   installation and a new on-disk protocol. Deferred; the issue itself
   calls it "later".

## Design

### Data

- `agentview.Session` gains `WaitingFor string` (`json:"waitingFor,omitempty"`),
  read from the raw `waitingFor` key.
- `herdr` gains an exported read: `(*Client).Agents(ctx) ([]HostedAgent, error)`,
  one entry per pane hosting an agent (entries with empty `agent` skipped,
  as `Live` does), with `SessionID` (`agent_session.value`), `Agent`,
  `Status`, `CWD`, `PaneID`. And `(*Client).ReadPane(ctx, pane string, lines int) (string, error)`
  wrapping `herdr pane read <pane> --source recent-unwrapped --lines <n>`, which prints plain terminal text rather than the JSON envelope the other subcommands use (probed 2026-12-17).
- `cockpit` gets a neutral `HostedAgent` mirror type so it does not import
  `herdr`; serve adapts.

### Inbox payload

`cockpit.Inbox` gains `Sessions []SessionCard \`json:"sessions"\``, always
non-nil:

```go
type SessionCard struct {
    SessionID  string `json:"sessionId"`  // Claude session id; Herdr pane id for non-Claude agents
    Agent      string `json:"agent"`      // "claude", "copilot", …
    Name       string `json:"name"`
    WaitingFor string `json:"waitingFor"` // "input needed"; "blocked" for Herdr-only cards
    CWD        string `json:"cwd"`
    Forge      string `json:"forge,omitempty"`
    Repo       string `json:"repo,omitempty"`   // owner/name via repoForCWD
    Number     int    `json:"number,omitempty"` // linked issue, 0 when unknown
    Title      string `json:"title,omitempty"`
    URL        string `json:"url,omitempty"`
}
```

A separate slice, not a new `Kind` in `Cards`: every consumer of `Cards`
assumes an issue (`cardKey` = `repo#number`, `open()` routes to the issue
detail — `web/src/routes/Inbox.svelte:43-48`).

`BuildInbox` takes `Sessions []agentview.Session` and `Hosted []HostedAgent`:

- A Claude session is a card when `Kind == "interactive"` and
  `Status == "waiting"`.
- A Herdr agent is a card when `Status == "blocked"`, `Agent != "claude"`
  (Claude is covered above, so no dedup puzzle), and it has a cwd.
- Repo via the existing `repoForCWD` (`internal/cockpit/board.go:323`); no
  wired/GitHub restriction — any known repo.
- Issue link: the cwd is `<repo>/.worktrees/<prefix>-<N>` with prefix
  `enrich` or `dispatch` — the names `launchArgs` gives the cockpit's own
  sessions (`cmd/bridge/pipeline.go:266-288`). When the repo snapshot holds
  issue N, Title/URL come from it; otherwise only the number is set.
- Sorted by repo, then name, for a stable payload.

The collector passes `c.sessions` and the latest hosted list into
`rebuildInboxLocked`, so `CollectSessions` now also refreshes the inbox and
fires `inbox-updated` when a session starts or stops waiting.

### Herdr source

`cockpit.Sources.Hosted func(ctx) ([]HostedAgent, error)` — optional (nil
turns it off). It is collected on the sessions tick. Serve sets it only when
`exec.LookPath("herdr")` succeeds at start. A failure from a present Herdr
is a board source error `herdr`, like every other source — visible, and the
previous list is kept.

### Remote Control link

New guarded route `GET /api/inbox/session-link?session=<id>` →
`{"url": "https://claude.ai/code/session_…"}`:

- Registered beside the diff with `requireTokenConfigured` + `requireBearer`
  (no Origin check — same reasoning as the diff).
- Refuses (`404 not on the inbox`) any id that is not a card in the current
  inbox, so it cannot be used to probe arbitrary sessions.
- Resolution, first hit wins, with `slot = herdr.SlotIDForPath(cwd)` (the
  slot naming `bridge launch` uses):
  1. **The URL `bridge launch --rc` recorded.** `waitRCURL`
     (`cmd/bridge/launch.go:155`) already finds the link at launch, while it
     is the newest thing in the pane. `bridge launch` now also writes it to
     `<cacheRoot>/rc-urls/<slot>` (one line). A launch of that slot without
     `--rc` that actually starts a session deletes the file, so a relaunch
     never serves the previous session's link. The cockpit's own enrich and
     dispatch sessions all launch with `--rc` (`cmd/bridge/pipeline.go:285-290`),
     so this covers them.
  2. **Pane scrape fallback**, for sessions started some other way: the
     Herdr pane via `ReadPane` when a Herdr agent with that session id is
     known (Herdr's `agent_session.value` equals the Claude `sessionId`,
     probed 2026-12-17: all 7 Herdr-hosted Claude sessions matched), otherwise
     `tmux capture-pane -p -J -t <slot> -S -200`. The last match of the shared
     `rcURLPattern` wins, as in `waitRCURL`. Whether a long-running session's
     link is still within the last 200 lines is unverified, so this is best
     effort only.
- No match → `404 no remote control link`. Found URLs are cached per
  session id for the process lifetime (a session's link does not change);
  a miss is not cached.
- The pattern moves to a shared spot both `launch.go` and serve use
  (`internal/launcher`), so there is one regex.

### Web

- `SessionCard.svelte`: repo short name (or cwd basename), session name,
  `waitingFor`, issue ref link (`shortRef`) when `number > 0`, and an
  **Open in Claude** button. Nothing is fetched on mount (no token prompt
  for merely viewing the inbox). On click: `ensureToken()` (as
  `MergeCard.svelte` does), `authedGet('/api/inbox/session-link?session=…')`,
  then `window.open(url, '_blank', 'noopener')`. The resolved URL also
  replaces the button with a plain `<a target="_blank" rel="noopener">Open in
  Claude ↗</a>`, which covers a browser that blocked the post-await popup.
  A 404 replaces the button with a muted "no Remote Control link" note; any
  other failure shows the error text and keeps the button.
- `Inbox.svelte`: a **Waiting for you** section above the needs cards,
  hidden when empty, filtered by the repo filter (a card without a repo is
  hidden only when a filter is active). "Nothing needs you." shows only when
  both lists are empty.

## Constraints

- Go conventions from CLAUDE.md: hand-rolled fakes, table tests, no new
  modules; `internal/web/dist` is not committed (only `placeholder`), so no
  dist rebuild is committed.
- Every subprocess call stays outside `View`/Update-like hot paths: link
  resolution happens only in the guarded handler.

## Left to the builder

- Exact CSS of the card; reuse `InboxCard.svelte` styling.
- Wording of the empty-link note.
