# serve: every data route needs the API token — design

Issue: #518 · Status: approved (headless enrich, 2026-12-22)

## Intent

`bridge serve` answers several routes with private-repo data without asking for
anything. `bridge-serve.service` binds `0.0.0.0`, so anyone who reaches the port
reads it. One rule replaces the per-route choices:

> Every HTTP route that can return private-repo data requires a configured
> `BRIDGE_API_TOKEN` and the bearer. Without the token it answers `503`.

The chain is the one #501 introduced for `/api/overview`:
`requireTokenConfigured` → `requireBearer` → `requireAllowedOriginIfPresent`.

## Correction to the issue

`/api/tools/` does **not** serve `cross_forge_status` or `list_issues`:
`internal/mcp/rest.go:82-101` routes only `read_file`, `list_tree`,
`search_code` and `put_file`, and answers `404` for anything else. What it does
serve without a token is **source code** of private repos, which is worse. The
guard covers the whole prefix, so the issue's `cross_forge_status` test still
holds (`503` before routing) and keeps holding if the tool is added later.

## Route inventory

| Route | Mounted at | Private data | Today | After |
|---|---|---|---|---|
| `GET /api/overview` | `serve.go:144` | issue titles, URLs | guarded (#501) | unchanged |
| `/api/tools/` | `serve.go:205` | source code, file trees | bearer only if token set | guarded |
| `GET /api/repos`, `POST /api/repos` | `serve.go:199` | private repo names, descriptions, topics | open (POST creates a repo) | guarded |
| `GET /api/repos/{owner}/{name}` | `serve.go:198` | issue titles, URLs | open | guarded |
| `POST /api/capture/{idea,issue}` | `serve.go:201` | the created issue; alias errors | bearer only if token set | guarded |
| `GET /api/agents` | `serve.go:206` | session cwd and name | open | guarded |
| `GET /api/pipeline` | `serve.go:251` | issue titles, URLs | open | guarded |
| `POST /api/pipeline/*` | `serve.go:252-256` | writes | guarded (same Origin) | unchanged |
| `GET /api/inbox` | `serve.go:376` | issue titles, PR evidence | open | guarded |
| `GET /api/inbox/{owner}/{repo}/{n}` | `serve.go:381` | issue, run history | open | guarded |
| `POST /api/inbox/merge` | `serve.go:385` | write | guarded (same Origin) | unchanged |
| `GET /api/inbox/diff` | `serve.go:391` | source code | token + bearer | unchanged |
| `GET /api/dispatch/…` | `serve.go:245` | issue titles, repo names (`internal/dispatch/journal.go:94-99`) | open | guarded |
| `GET /api/usage/weekly` | `serve.go:409` | project and worktree names, session IDs | open | guarded |
| `GET /api/events` | `internal/web/server.go` | none: event type only, every `Broadcast` has nil data | open | stays open |
| `/` (SPA assets) | `internal/web/server.go` | none | open | stays open |

## Approaches

1. **Guard per route, registered in one function** (picked). Routes go through
   `registerAPIRoutes`, which takes raw handlers and wraps them itself, so a
   table test drives the real wiring.
2. One middleware over the whole `/api/` mux with an allow-list of open paths.
   Smaller, but it cannot express the different Origin rules of the writes and
   `/api/inbox/diff`, so two guard layers would overlap.
3. Bind to localhost when no token is set. Rejected by the confirmed decision.

## Design

### Server (`cmd/bridge/serve.go`)

- `guardData(token, origins, h)` returns the #501 chain.
  `registerOverviewRoute` uses it too.
- `apiRoutes` holds the raw handlers; `registerAPIRoutes(mux, routes, token,
  origins)` mounts all of them. `runServe` no longer calls `apiMux.Handle`.
- `registerInboxRoutes` wraps its two reads with `guardData`; merge and diff
  stay as they are. `registerUsageRoutes` gains `token, origins`.

### Cockpit (`web/src`)

- All reads move from `get` to a new `authedRead` in `lib/auth.js`; `get` is
  removed. `authedRead` always sends the request (with the bearer when one is
  stored), so the server's answer reaches the page: `503`
  `BRIDGE_API_TOKEN not set`, or `401`.
- It never prompts without a stored token: a `401` then reads "API token
  required: enter it with the 🔑 button". A rejected stored token is cleared and
  the dialog opens once; a late `401` for an old token leaves a newer one alone.
- Saving a token reloads the data at once (`onTokenSaved` in `lib/token.js`),
  instead of waiting for the next poll.
- With no inbox data and a load error, the Inbox shows the error and not
  "Nothing needs you.".

### Docs

`docs/cockpit.md`, `docs/mcp-cheatsheet.md`, `CHANGELOG.md` (Security) state the
rule; code comments that call these routes "open" are updated.

## Non-goals

No new auth mechanism, no token file, no change to `bridge mcp serve`, no
localhost binding, no change to the write guards.

## Relation to other work

- **#245** (serve mux bearer-wiring test) has a plan that pins `/api/repos` and
  `/api/overview` as *open*. It is stale after #501 and this change and must not
  be dispatched as written. `registerAPIRoutes` and its table test cover its
  intent.
- **PR #520** and **#414** also edit `cmd/bridge/serve.go`; expect conflicts.

## Assumptions

- **A1** [confirmed] "Ohne Token: 503 wie /api/overview": every HTTP data route
  that can return private-repo data requires a configured token plus the bearer;
  without `BRIDGE_API_TOKEN` those routes answer `503`. The cockpit then requires
  a token.
- **A2** [high] `/api/dispatch/` is guarded although the issue does not name it:
  journal decisions carry `Owner`, `Repo`, `Issue`, `Title`
  (`internal/dispatch/journal.go:94-99`).
- **A3** [high] The `GET /api/repos` list is guarded too. Rejected: keeping it
  open for FlowHub. FlowHub's `BridgeCatalog` already sends the bearer on that
  call (`freaxnx01/flowhub`, `source/FlowHub.Skills/Bridge/BridgeCatalog.cs`).
- **A4** [med] `/api/usage/weekly` is guarded. Rejected: keeping the deliberate
  "open" choice (`cmd/bridge/serve.go:395-406`); it names projects and worktrees
  of private repos, which the confirmed rule covers.
- **A5** [med] `/api/agents` is guarded: a session's `name` and `cwd`
  (`internal/agentview/agentview.go:17-25`) name private repos and work. The
  cockpit does not call it.
- **A6** [med] `/api/capture/*` is guarded too, although it is a write and the
  issue speaks of read routes. Left open, the issue's first criterion ("no HTTP route returns issue data
  from private repos to an unauthenticated caller") would not hold: it returns
  a private repo's issue
  (`internal/api/capture.go:80-99`) and is an unauthenticated write today when
  no token is set. FlowHub already needs the token for it when one is set.
- **A7** [med] The cockpit does not open the token dialog on its own; it shows
  the message and the 🔑 button does the rest, as #501 decided for the overview.
- **A8** [high] `/api/events` stays open: `EventSource` cannot send a bearer and
  the events carry no data.

## Consequences

- With `BRIDGE_API_TOKEN` **set**, these reads now need the bearer: the browser
  must have the token stored once, and any script that reads them must send it.
- Without the token the cockpit shows no data at all, and capture and repo
  creation stop working on that host.
- `POST /api/repos` is no longer unauthenticated.
- A FlowHub instance with a missing or different `ApiToken` gets an empty
  catalogue (it keeps its last cached one and logs a warning).
