# Cockpit: close a milestone and carry its open issues — Design

Issue: #361 · Status: approved (headless `/enrich --quick`) · Date: 2026-12-22

## Intent

Closing a milestone that still has open issues strands them: they stay attached
to a closed milestone. Today the operator moves them by hand, one by one. The
cockpit and its API get one action that moves a milestone's open issues to
another milestone (default `backlog`) and then closes it.

The issue first asked for a month rollover. The milestone convention has since
dropped monthly buckets, and the operator chose this generic action instead
(comment on #361, 2026-12-22, "A1: reading (b)"). It cleans up leftover month
buckets and also serves versioned milestones at release time.

## What already exists

- Both forge clients have `ListMilestones`, `ListOpenIssuesInMilestone` and
  `SetMilestone`. Neither can close a milestone.
- `forge.Milestone.Number` is the value the issues API takes: GitHub's milestone
  number, Forgejo's milestone id.
- The cockpit has no milestone view. #215 (read-only issue/milestone hierarchy)
  and #242 (milestone state rendering) are open and not enriched.
- Guards: `/api/pipeline/*` writes need a configured token, the bearer and an
  allowed origin. `/api/overview` is the model for a guarded read.

## Design

### Forge

`CloseMilestone(ctx, owner, repo string, milestone int) (Milestone, error)` on
both clients: `PATCH {"state":"closed"}` to `/repos/{o}/{r}/milestones/{number}`
(GitHub) and `/api/v1/repos/{o}/{r}/milestones/{id}` (Forgejo).

### Carry logic: `internal/milestone`

`Close(ctx, client, Request) (Result, error)`:

1. List milestones of all states and find the source by number.
2. Resolve the target. Explicit: it must exist, be open and differ from the
   source. Omitted: the open milestone titled `backlog`, ignoring case.
3. List the source's open issues, move each, and list again until nothing new
   comes back.
4. Close the source, unless it is already closed.

Rules:

- **Move first, close last.** The first failed move stops the run and leaves the
  milestone open. Running the action again continues where it stopped, because
  moved issues are no longer in the source.
- **List again until drained.** Forgejo's issue listing returns one page of 50,
  so a single pass would strand issue 51. A round limit of 100 stops a forge that
  never drains; the milestone then stays open.
- **Already-moved issues are skipped**, so a listing that lags behind the writes
  neither loops nor moves twice.
- **Only issues whose milestone title is the source's are moved.** Forgejo's
  `milestones=` filter resolves names before ids (see `keepMilestoneTitle` in
  `internal/mcp/tools_read.go`).
- **A move counts only when the forge confirms it.** GitHub answers 200 and
  silently drops a milestone change when the token has no push access, so the
  milestone title in the response must be the target's.
- **A closed source is allowed.** `general-september-2026` is closed and still
  holds open issues; the action then only moves them.
- **No target and nothing to move** is fine: the milestone is closed. No target
  with open issues is refused before any write. `backlog` is never created.
- **Issues only.** Open pull requests keep their milestone.

### API

`GET /api/milestones?forge=github&repo=owner/name` answers
`{"milestones": [forge.Milestone…]}`: every open milestone, plus closed ones that
the forge still counts open items in. Guarded like `/api/overview`, because it
reads private repos with the owner's token.

`POST /api/milestones/close` takes
`{"forge":"github","repo":"owner/name","milestone":1,"target":6}`. `target` is
optional. Guarded like `/api/pipeline/*`. Success is `200`:
`{"moved":[287,321],"target":"backlog","closed":true}`. `moved` is `[]` and
`target` is `""` when nothing moved. `closed` is always true on success.

| Status | Meaning |
|---|---|
| 400 | Invalid JSON, `forge` empty, `repo` not `owner/name`, `milestone` not positive, `target` negative |
| 401 / 403 / 503 | Bearer, origin, token not configured (existing guards) |
| 404 | `unknown repo` or `milestone not found` |
| 405 | Wrong method (`Allow` set) |
| 409 | Target closed, missing or equal to the source; no `backlog` and none given; a close already running for this repo |
| 422 | `no token for this owner`, or `milestones are not supported for this forge` |
| 502 | The forge failed. After a partial run the message says how many issues moved, what failed, and that a retry continues |

`forge` is part of the request because the same `owner/name` can exist on both
forges. The write runs detached from the request with its own two-minute limit,
so a closed browser tab does not stop it halfway. Afterwards, also after a partial
failure, the repo is re-collected in the background.

### Web UI

A new cockpit area `#milestones`: pick a repo, see its milestones, press
**Close…**, choose the target, confirm. Wireframe and flow:
[`docs/design/milestone-close/`](../../design/milestone-close/).

- The repo dropdown lists GitHub and Forgejo repos that pass the repo filter.
  Nothing loads until one is picked.
- The dialog preselects `backlog`. Without it nothing is preselected, and Confirm
  stays disabled while the forge counts open items.
- When the source is the repo's only open milestone with a due date, the dialog
  warns that the dispatcher will then stop filtering that repo by milestone.
- For a closed milestone the button reads **Move open issues…**.

## Approaches

1. **One server-side action behind one POST** (chosen). The order (move, then
   close) and the recovery rule live in one tested place for UI and API callers.
2. **The browser calls set-milestone per issue, then close.** Rejected: a closed
   tab leaves the job half done, and every API client would repeat the logic.
3. **A month rollover that creates the next `general-*` bucket.** Rejected by the
   operator; it contradicts the milestone convention.
4. **A button on the Pipeline board.** Rejected: the board has no milestones, reads
   them for GitHub only, and only for repos with a ready or held issue.

## Non-goals

- An MCP tool or CLI command for this action.
- Creating, reopening, renaming or re-dating milestones.
- Several milestones or repos at once; any automatic or scheduled run.
- Nested issues (#215) and lifecycle state (#180, #242). Both can extend this page.
- Moving the existing stragglers: the operator does that with the finished action.

## Testing

Table tests with hand-rolled fakes for the carry rules; `httptest` for both forge
clients and the handler; guard tests on the mux; Vitest for the page and dialog.
