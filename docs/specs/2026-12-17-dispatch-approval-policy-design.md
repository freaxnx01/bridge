# Dispatch approval policy — design (#370)

**Status:** ready to plan. Drafted 2026-12-17, revised 2026-12-22 after the operator
settled the three blocking decisions
([comment](https://github.com/freaxnx01/bridge/issues/370#issuecomment-7945792797)).

## Problem

`bridge dispatch` labels every eligible issue `ai-implement` unattended, and eligible
means enriched (`internal/dispatch/eligible.go:87`). There is no way to say "in these
repos, I want to read the plan first".

## Operator decisions

- **Default `auto`.** A lane opts into `approve`. Today's unattended dispatch is unchanged.
- **Per lane.** One `approval` field per lane in `dispatch.json`, reusing its `repos` list.
- **Park writes `parked`.** A click in the cockpit is a human action, like a merge.
  `docs/dispatch.md` is amended.

## Goal

An enriched issue in an `approve` lane is not dispatched until a person approves the plan
as it stands now. It shows as an inbox card with Approve, Edit and Park.

## Design

### 1. Config

```json
"lanes": [
  { "name": "reviewed", "repos": ["bridge", "agent-workflow"], "approval": "approve" }
]
```

`approval` is `auto` (also when absent) or `approve`. Any other value is a config load
error naming the lane: a typo read as `auto` would dispatch unapproved work. The implicit
default lane is `auto`.

**Approval survives a downgrade.** An autonomous lane whose repo fails the `agent.yml`
gate falls through to a later lane or the default (`internal/dispatch/lane.go:57`). If the
skipped lane says `approve`, the lane it lands in is treated as `approve` too. Otherwise
an unmet precondition would loosen the policy.

### 2. When an approval counts

The label `dispatch:approved` releases an issue only if it was added **after the last edit
of the issue body**. GitHub's GraphQL API gives both times in one call: `Issue.lastEditedAt`
(null when never edited) and the `LabeledEvent.createdAt` entries of the timeline.
Checked against this repo on 2026-12-22.

This replaces the draft's rule of dropping approval when `needs-enrichment` is seen. That
rule missed a re-enrich that starts and ends between two ticks, and any direct edit of the
body. On a public repo an outside author can edit their own issue, but only
collaborators can add labels.

| State | Result |
|---|---|
| no `dispatch:approved` | skip, `awaiting approval` |
| label newer than the last body edit | released |
| body edited at or after the label | skip, `awaiting approval: plan changed` |
| times unreadable | skip, `approval unreadable`; nothing is written |

The times are read only for eligible issues that carry `dispatch:approved`.
Adding the label by hand on GitHub works the same as clicking Approve.

### 3. The gate

`ApplyApprovalGate` is pure and has the shape of `ApplyAttemptCap`
(`internal/dispatch/attempts.go:89`). `orderedCandidates`
(`internal/dispatch/evaluate.go:143`) runs it on **fresh** candidates after the attempt
cap and `AssignLanes`, before ordering. So a waiting issue spends no cap slot, and
`--dry-run`, `--json`, the journal and the Ready column explain it with no further work.

- `Eligible` is unchanged. It does not know the lane, and `board.gate`
  (`internal/cockpit/board.go:271`) drops reasons it does not know.
- **Retries are exempt.** The issue was already released once.
- The gate applies in every window mode, `bridge dispatch now` included.
- Approval only opens this gate. Window, budget and all caps still apply.

### 4. Recording the decision

After a live tick's dispatches are applied, each issue that waits for approval gets
`dispatch:awaiting-approval`, an outdated `dispatch:approved` is removed, and one comment
is posted. Nothing is written when the labels are already right, so later ticks are silent.

- No writes for `--dry-run`, the cockpit preview or a `dry_run` lane.
- A failed write is logged and never stops or fails the tick. The next tick retries it.
- When an issue is dispatched while still carrying `dispatch:awaiting-approval` (approved
  by hand, or its lane switched to `auto`), the label is removed, best effort.

### 5. Inbox card

A new card kind `approval` with reason `awaiting approval`. It is driven by the label, not
by the preview, because an action refreshes one repo and not the preview
(`internal/cockpit/collector.go:539`). The card shows while the issue carries
`dispatch:awaiting-approval`, does not carry `dispatch:approved`, and `Eligible` accepts
it. It sorts in urgency group 2. The card carries `bodySha`, the SHA-256 of the issue body.
`GET /api/inbox` is open, so the plan text itself is never served.

The preview needs the same approval times as the tick. Both go through one helper, as
`redPipelinePRs` does for red PRs.

### 6. Endpoint

`POST /api/inbox/approval`, behind the same guard as the merge (token configured, bearer,
same origin):

```json
{"repo": "owner/name", "number": 12, "bodySha": "<64 hex>", "decision": "approve"}
```

`decision` is `approve` or `park`. The issue must be an `approval` card of the current
snapshot. The server re-reads the issue live, using the repo owner's own token.

- **Approve** refuses with 409 `plan changed` when the body hash differs, and with
  `Eligible`'s own reason when the issue is no longer dispatchable. Then it removes
  `dispatch:approved`, adds it again, removes `dispatch:awaiting-approval` and comments.
  The remove matters: re-adding a present label fires no event
  (`internal/dispatch/redispatch.go:32`), so an old approval could never be renewed.
- **Park** adds `parked` and removes `dispatch:awaiting-approval`. An issue that is already
  parked is a success without a write.

It is one route with a decision field, not `/api/inbox/park`, because #374 (enriched, not
built) defines that route for stopped runs. The two can land in either order.

### 7. UI

[Wireframe](../design/dispatch-approval/wireframe.md) and
[flow](../design/dispatch-approval/flow.md). **Edit** links to the issue on GitHub. Both
writes go through `ConfirmDialog` with their own text, since its fallback text announces a
paid Claude session. The dialog pins the `bodySha` it was opened with.

### 8. Docs

`docs/dispatch.md` (lane table, a section on the policy, label table, the "never writes
`parked`" passage), `docs/cockpit.md` (card, endpoint, known limits), `CHANGELOG.md`.

## Alternatives rejected

- **Dispatching from the Approve button.** It would skip the window, the budget and the caps.
- **A comment marker as proof of approval.** Anyone can comment on a public repo.
- **Rules over label, type or plan size.** The operator chose the per-lane field. Tuning
  data is freaxnx01/agent-workflow#585.

## Out of scope

- Paths other than bridge's tick that apply `ai-implement`: the board's Dispatch button and
  `/gh:implement`. A person starts both, which is the sign-off.
- Retry actions on stopped runs (#374).
- Forgejo and Azure DevOps: dispatch is GitHub-only.

## Testing

Table tests for the gate, lane resolution and config; `httptest` for the forge read and the
full tick; hand-rolled fakes for the endpoint; vitest for the card and dialog.
