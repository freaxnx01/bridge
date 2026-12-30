# Bridge MCP — cheat sheet

Quick reference for starting `bridge mcp serve` and wiring it into Claude
Code / Claude Desktop / a MetaMCP proxy. For the design rationale and full
implementation notes, see:

- Spec: [`docs/superpowers/specs/2026-07-11-mcp-cross-forge-endpoint-design.md`](superpowers/specs/2026-07-11-mcp-cross-forge-endpoint-design.md)
- Plan: [`docs/superpowers/plans/2026-07-11-mcp-cross-forge-endpoint.md`](superpowers/plans/2026-07-11-mcp-cross-forge-endpoint.md)
- Code: `cmd/bridge/mcp.go`, `internal/mcp/`

---

## What it is

`bridge mcp serve` runs a **Streamable HTTP MCP server** exposing the
cross-forge tools below over GitHub + Forgejo (a subset of them in
`--read-only` mode):

| Tool | Purpose | Notes |
|---|---|---|
| `list_repos` | List repos across configured (or requested) owners | Concurrent fan-out; partial failures land in a `warnings` field instead of failing the whole call |
| `read_file` | Read a file's content + blob sha | Default branch only (no `ref` pinning in this slice) |
| `list_tree` | List a directory's entries, or the full tree with `recursive: true` | Default branch only; a `truncated` flag surfaces when GitHub's recursive trees API cuts off past its size limit rather than silently returning a partial tree; an empty repo returns an empty list, not an error |
| `search_code` | Cross-repo code search across configured (or requested) owners | **GitHub-only** — Forgejo has no code-search REST API (only an HTML search page), so a Forgejo target lands in `warnings`, not a silent empty result. GitHub's search API reports matching files, not lines; each match is re-fetched via `read_file`'s underlying call to locate the actual line number. A rate-limited target (GitHub's search API has a much tighter limit than the rest) is called out by name in `warnings` too, distinct from "no matches" |
| `list_issues` | List open issues for a single repo, optionally only those in one `milestone` (title, or number as a string) | Without `milestone` it needs no capability assertion — part of the tier-1 `ForgeReader` surface, so it works on any wired forge. With `milestone` the forge must support milestone filtering; the reference is resolved against the repo's milestones of any state |
| `list_milestones` | List a repo's milestones: number, title, state, due date, open/closed issue counts | Read-only. `state` is `open` (default), `closed` or `all`. `number` is the value the issues API takes (GitHub milestone number, Forgejo milestone id) |
| `get_issue` | One issue's body and comment thread (author, body, created, in order) | Read-only. Comments are capped at the newest 20; `comments_truncated` and `total_comments` signal when there are more |
| `list_prs` | List a repo's pull requests (author, head/base branch, head SHA, draft, state, url) | **GitHub-only, read-only** — a Forgejo target returns a warning, not an empty list. `state` is `open` (default), `closed` or `all`; one page of the 100 most recently updated, with `truncated: true` when that page is full (set before the `closes` filter, so it survives filtering down to an empty result). `closes: N` keeps PRs whose body closes issue N, using the same rule dispatch uses to decide an issue already has a PR |
| `get_pr` | One PR's body, merged, mergeable_state, head SHA, changed files, and the checks on its head SHA | **GitHub-only, read-only.** Checks are check-runs (name, status, conclusion, app) plus commit statuses. Files are capped at 100 with `files_truncated` and carry path, status and line counts but **no patch** — the diff of 100 files is not something a tool result drops into an agent's context unasked. A failed files/check-runs/statuses fetch lands in `warnings` without failing the call |
| `list_runs` | List a repo's GitHub Actions runs with `actor` and `triggering_actor` | **GitHub-only, read-only.** Optional `branch` / `head_sha` filters; `limit` defaults to 20, max 100 |
| `list_git_forges` | List the configured `(forge, owner)` targets, whether each is configured, and which tools it supports | Read-only, no network requests — resolution is cached per process |
| `create_issue` | Create an issue, optionally in a `milestone` (title, or number as a string) | **Draft by default** — nothing is created unless called with `confirm: true`; the draft shows the resolved milestone. Not registered at all when `--read-only` |
| `close_issue` | Close an issue | **Draft by default**, same `confirm: true` gate. Not registered when `--read-only` |
| `update_issue` | Update an issue's title and/or body | **Draft by default**, same `confirm: true` gate. Not registered when `--read-only` |
| `add_labels` | Add labels to an issue | **Draft by default**, same `confirm: true` gate. Not registered when `--read-only` |
| `comment_issue` | Post a comment on an issue | **Draft by default**, same `confirm: true` gate. Not registered when `--read-only` |
| `set_milestone` | Assign, change or clear (`clear: true`) an issue's milestone by title, or number as a string | **Draft by default**, same `confirm: true` gate; the draft shows the resolved milestone. Exactly one of `milestone` or `clear` is required. Not registered when `--read-only` |
| `create_repo` | Create a repository | **Draft by default**, same `confirm: true` gate. Not registered at all when `--read-only`. The `owner` input selects which account's **token** to use, not the destination — both clients POST to `/user/repos`, so the repo is created under whichever account the token belongs to, which may differ from the requested owner |
| `update_repo` | Update description, topics, visibility, and/or archived state | **Draft by default**, same `confirm: true` gate. `topics` lives on a separate endpoint from the rest — if it fails after the description/private/archived PATCH already succeeded, that's reported as a partial result (`topics_error` alongside a populated `result`), not a top-level error that would discard the successful half. `archived: true` additionally requires the server to run with `--allow-destructive`, since archiving blocks all further writes to the repo |
| `put_file` | Create or update a file directly on the default branch | **Draft by default**, same `confirm: true` gate. No branch/PR — git history is the rollback. Path must fall within the server's path allowlist (default `docs/**/*.md` and `*.md`; configurable, `.github/**` always denied). Updating an existing file requires `sha` (read it via `read_file`/`list_tree` first) — an update without it is rejected before any write is attempted |
| `cross_forge_status` | The same cross-forge overview snapshot `bridge nav`/WebUI use | Read-only |

`list_prs`, `get_pr` and `list_runs` each bound the whole call to 30 s, so a stalled GitHub request fails fast instead of holding the MCP call. Merging, approving and re-running stay human acts — none of them is exposed.

The endpoint is guarded by a **static bearer token** (`BRIDGE_MCP_TOKEN`),
compared in constant time. Alternatively `--auth=oauth` makes bridge its own
OAuth 2.1 authorization server for Claude custom connectors; see the
README's [`--auth=oauth`](../README.md#--authoauth) section.

Every confirmed write (`confirm: true`) that reaches a policy gate or the forge
is appended to an audit log with outcome `success`, `error`, or `refused` — a
policy gate turned it down before the forge was called (`put_file`'s path
allowlist or missing `sha`, `update_repo`'s `archived: true` without
`--allow-destructive`). A call rejected before that — missing required
arguments, or a `forge` that isn't configured or can't write files — leaves no
entry at all. Drafts (`confirm: false`) are never logged, denied ones
included. Location:
`$BRIDGE_AUDIT_LOG_PATH`, else `$XDG_STATE_HOME/bridge/audit.jsonl`,
else `~/.local/state/bridge/audit.jsonl`.

### Request log

Every MCP request and every REST `/api/tools/` request writes one `request` line
when it completes: `method`, `tool`, `forge`/`owner`/`repo` (when the call names
them), `duration_ms` and `outcome` — `ok` at Info, `tool_error` at Warn,
`transport_error` at Error, or at Warn when it is a 4xx the server refused
before any tool ran (wrong method, unknown tool, write tool on a `--read-only`
server, undecodable body), since that is a caller mistake and not a server
fault; REST adds `status`. Arguments, bodies, tokens and tool-error text are
never logged. The line is written **when the request finishes**, so a call still
in flight has not logged yet.

**The request log needs `-v`** (`bridge -v mcp serve`): without it the server
logs nothing at all — not even `transport_error` — so an empty journal means the
verbosity flag is missing, not that the request never arrived. Requests refused
by bearer auth (401) are never logged — they don't reach the server.

---

## Starting the server

```bash
export BRIDGE_MCP_TOKEN="$(openssl rand -hex 24)"   # or your own secret
export BRIDGE_MCP_OWNERS="github:freaxnx01, forgejo:freax"

bridge mcp serve
```

Server logs `Bridge MCP addr=http://127.0.0.1:7788 read_only=false allow_destructive=false auth=true auth_mode=static`
and listens until `SIGINT`/`SIGTERM` (graceful shutdown, 10s drain).

### Flags

| Flag | Default | Purpose |
|---|---|---|
| `--port` | `7788` | Port to listen on |
| `--host` | `127.0.0.1` | Host to bind. Combining `--no-auth` with a non-loopback host is rejected at startup |
| `--read-only` | `false` | Omits all write tools entirely (`create_issue`, `close_issue`, `update_issue`, `add_labels`, `comment_issue`, `set_milestone`, `create_repo`, `update_repo`, `put_file`). They're never registered, not just gated |
| `--allow-destructive` | `false` | Lets confirmed destructive changes run. Today that's only `update_repo` with `archived: true` |
| `--auth` | `static` | `static` (bearer token from `BRIDGE_MCP_TOKEN`) or `oauth` (see the README). `--no-auth` with `--auth=oauth` is a startup error |
| `--no-auth` | `false` | Skips the bearer check. **Loopback only** — the server refuses to start otherwise |
| `--put-file-allowlist` | `docs/**/*.md,*.md` | Comma-separated path patterns `put_file` may write to. Each entry is `dir/**` (any path under `dir/`, at any depth, `dir` itself included), `dir/**/<glob>` (any path under `dir/`, at any depth, whose file name matches `<glob>` — as in the default `docs/**/*.md`), a root-level `*.ext` glob (no `/` in the path), or an exact path. `.github/**` is always denied regardless |

### Environment variables

| Var | Required? | Purpose |
|---|---|---|
| `BRIDGE_MCP_TOKEN` | yes, unless `--no-auth` | The bearer secret clients must send as `Authorization: Bearer <token>` |
| `BRIDGE_MCP_OWNERS` | no | Default `(forge:owner)` targets for `list_repos` when no `owner` is given in a tool call, e.g. `"github:freaxnx01, forgejo:freax"` (comma/space separated) |
| `BRIDGE_MCP_READONLY` | no | Set to `1` as an alternative to `--read-only` |
| `BRIDGE_MCP_ALLOW_DESTRUCTIVE` | no | Set to `1` as an alternative to `--allow-destructive` |
| `BRIDGE_MCP_PUT_FILE_ALLOWLIST` | no | Overrides `--put-file-allowlist` when set |
| `BRIDGE_AUDIT_LOG_PATH` | no | Where confirmed writes are logged (default `~/.local/state/bridge/audit.jsonl`, or under `$XDG_STATE_HOME`) |
| `BRIDGE_MCP_ISSUER`, `BRIDGE_OIDC_*`, … | with `--auth=oauth` | See the README's `--auth=oauth` section for the full list |
| `BRIDGE_GITHUB_API` | no | Override the GitHub API base URL (GitHub Enterprise); defaults to `api.github.com` |
| `BRIDGE_FORGEJO_API` | for any Forgejo access | The Forgejo instance's base URL, e.g. `https://git.example.com`. There is **no default**: without it every Forgejo call fails rather than send your token to a host you did not choose. Set it next to `FORGEJO_TOKEN` in the `git-forgejo` `.envrc`, or in the service's `EnvironmentFile` |

Per-owner **GitHub** tokens and the single **Forgejo** token are resolved the
same way the rest of `bridge` resolves them — via `direnv` in each repo's
scope under your configured repo roots (`internal/remote`). If a target's
token can't be resolved, that target is skipped with a warning rather than
failing the whole call (resolution is cached per process, so this only costs
a `direnv exec` once per `(forge, owner)`).

### Smoke-test it

```bash
# Missing bearer -> 401
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:7788/

# Valid bearer, initialize -> 200/202
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:7788/ \
  -H "Authorization: Bearer $BRIDGE_MCP_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  --data '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"c","version":"v0"},"protocolVersion":"2025-06-18","capabilities":{}}}'
```

### Running it long-term

The deployed instances run as a `systemd --user` service
(`bridge-mcp.service`), but that unit file isn't checked into this repo yet
(`docs/systemd/` only has the dispatch units). Elsewhere, run it in a `tmux`
pane or under any process supervisor, with a real token rather than
`--no-auth`. Since
`WriteTimeout` is intentionally unset (a single tool call can run long), don't
put a strict reverse-proxy timeout in front of it either.

### Stateless transport

The endpoint runs the Streamable HTTP transport **stateless, with JSON
responses**: every `POST` is a self-contained JSON-RPC round trip answered with
`application/json`. There is no server-side MCP session — an `Mcp-Session-Id`
header is accepted but not validated, so clients keep working across a server
restart without re-initialising. `GET` (a standalone SSE stream) answers `405`
with `Allow: POST`; `DELETE` answers `204`. Bearer auth still runs on every
request.

Because the first `POST` now executes a tool instead of being turned away for
lacking a session, `--no-auth` mode additionally refuses **cross-origin**
requests with `403` — otherwise a page open in your browser could fire a
mutating tool call at `127.0.0.1:7788` without a token to guess. Requests that
carry neither `Origin` nor `Sec-Fetch-Site` (`curl`, MCP clients) are
unaffected.

---

## Integrating with Claude Code

Claude Code talks to remote MCP servers over HTTP directly — add it once:

```bash
claude mcp add --transport http bridge http://127.0.0.1:7788 \
  --header "Authorization: Bearer $BRIDGE_MCP_TOKEN"
```

- Default scope is local (this machine only). Add `--scope project` to share
  the config via the repo's `.mcp.json`, or `--scope user` for all your
  projects.
- Verify it's connected: `claude mcp list` (or `/mcp` inside a Claude Code
  session).
- Remove it later with `claude mcp remove bridge`.
- Against a server running `--auth=oauth`, leave out `--header` and log in
  via `/mcp` instead. The server's `BRIDGE_MCP_ALLOWED_REDIRECT_URIS` must
  contain a port-less loopback entry (e.g. `http://localhost/callback`),
  because Claude Code's callback port changes on every launch.

---

## Integrating with Claude Desktop

There are two ways in, and only the first works today:

- **Local stdio proxy (use this).** `claude_desktop_config.json` launches
  `contrib/claude-desktop/bridge-mcp-proxy.mjs`, which turns each message
  into one HTTP POST with the bearer token. This works for a server on
  loopback, behind an SSH tunnel or on HTTPS. Setup:
  [`claude-desktop-setup.md`](claude-desktop-setup.md). Background:
  [`client-connections.md`](client-connections.md).

- **Custom connector (Settings → Connectors).** These aren't dialled from
  your machine but from Anthropic's servers, and they authenticate only via
  OAuth. A `127.0.0.1` URL can't be reached, and neither a static bearer
  header, a local header-adding reverse proxy nor `--no-auth` helps. The
  connector route needs a publicly reachable HTTPS endpoint running
  `--auth=oauth`, and that deployment hasn't been made yet (see the
  README).

---

## Integrating via MetaMCP (homelab proxy)

If MetaMCP is aggregating MCP servers behind a single endpoint in your
homelab, add `bridge mcp serve` as one of its backend servers rather than
pointing every client at it directly:

1. **Make bridge reachable from MetaMCP.** If MetaMCP runs in a different
   container/LXC than `bridge mcp serve`, loopback (`127.0.0.1`) won't be
   reachable — bind bridge to an address MetaMCP can reach instead (its own
   LXC's LAN IP, or a stable `*.home.freaxnx01.ch` hostname via the same
   Traefik dispatcher + PiHole pattern used for every other homelab service).
   A non-loopback `--host` **requires** a real `BRIDGE_MCP_TOKEN` — the
   server refuses `--no-auth` on anything but loopback (see Flags above), so
   don't disable auth for this path.
2. **Add it as an MCP Server in MetaMCP's admin UI.** Create a new server
   entry with transport **Streamable HTTP** (not stdio), URL pointing at
   `http://<bridge-host>:7788`, and set a custom header
   `Authorization: Bearer <BRIDGE_MCP_TOKEN>` so MetaMCP authenticates on
   bridge's behalf.
3. **Add it to a Namespace, then an Endpoint.** MetaMCP groups servers into
   namespaces and exposes them via an endpoint URL — that endpoint (not
   bridge's URL) is what you point Claude Code/Desktop at, giving one
   aggregated connection instead of a separate `claude mcp add` per backend
   server.

Exact field names/navigation in MetaMCP's UI can shift between versions —
if a step above doesn't match what you see, the underlying requirements
(Streamable HTTP transport, a reachable non-loopback address, the bearer
header) still apply regardless of the UI.

---

## Troubleshooting

| Symptom | Cause |
|---|---|
| Server refuses to start: `BRIDGE_MCP_TOKEN is required` | Set the env var or pass `--no-auth` |
| Server refuses to start: `--no-auth requires a loopback --host` | Don't combine `--no-auth` with `--host 0.0.0.0`/a public IP — use a real token instead |
| Server refuses to start: `--no-auth is incompatible with --auth=oauth` | OAuth mode always requires a token; drop `--no-auth` |
| Custom connector in Claude Desktop/web never connects | Connectors are dialled from Anthropic's servers, so a loopback or LAN URL is unreachable. Use the local stdio proxy instead (see "Integrating with Claude Desktop") |
| `list_repos` returns fewer repos than expected, with entries in `warnings` | A target's forge token couldn't be resolved (missing direnv scope) or its API call failed — check the warning text for which `(forge, owner)` and why |
| `read_file`/`list_repos` with an `owner` but no `forge` errors out | This is intentional — `forge` is required alongside an explicit `owner` to avoid silently guessing which forge |
| `create_issue` call "succeeds" but nothing shows up on GitHub/Forgejo | You didn't pass `confirm: true` — the response is a draft by design |

---

## REST API — the file toolset

`read_file`, `list_tree`, `search_code` and `put_file` are also reachable
over plain HTTP from `bridge serve` (the WebUI process), for clients that
don't speak MCP:

| Method | Path | Body |
|---|---|---|
| `POST` | `/api/tools/read_file` | same JSON as the MCP `read_file` tool |
| `POST` | `/api/tools/list_tree` | same JSON as the MCP `list_tree` tool |
| `POST` | `/api/tools/search_code` | same JSON as the MCP `search_code` tool |
| `POST` | `/api/tools/put_file` | same JSON as the MCP `put_file` tool |

Guarded by the same `BRIDGE_API_TOKEN` bearer that guards every other data
route of `bridge serve`: it is **mandatory**, and without `BRIDGE_API_TOKEN`
set on the server `/api/tools/` answers `503` before any tool is looked up
(#518). `put_file` returns **403** when the server was built
with `ReadOnly: true` — the exact behaviour MCP achieves by not
registering the tool. `put_file` without `confirm: true` returns the
handler's draft as a `200`, not an error. `search_code` is GitHub-only:
a Forgejo target returns its warning in the response body rather than a
silent empty result, so a caller can fall back to `list_tree` +
`read_file`.

Design and rationale:
[`docs/superpowers/specs/2026-09-09-rest-file-tools-design.md`](superpowers/specs/2026-09-09-rest-file-tools-design.md).

### Write access over REST

`/api/tools/put_file` is **off by default** on `bridge serve`. Enable it explicitly:

```bash
bridge serve --allow-writes
```

`BRIDGE_MCP_READONLY=1` always wins, whatever the flag says.

The default is deliberate. `bridge serve` had no write surface before `/api/tools/`
existed, and read-only keeps the blast radius of a leaked token to reads — the
route itself is unreachable without the token either way.
