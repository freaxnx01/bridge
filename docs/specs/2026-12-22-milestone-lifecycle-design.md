# Forge: milestone lifecycle state (manual-test gate) — Design

Issue: #180 · Status: approved (headless `/enrich --quick`) · Date: 2026-12-22

## Intent

A milestone whose issues are all closed is done by the agents, not yet accepted
by the operator. Neither forge names that gap. Bridge derives it, so that the
WebUI (#242) and the attention cap (#179) can show and count it.

This issue is the derivation only. The issue's scope note moved rendering to #242.

## What already exists

`forge.Milestone` (`internal/forge/client.go:168`) is the cross-forge row. Both
clients' `ListMilestones` fill it through `milestoneWire.toMilestone`, with
`State`, `OpenIssues` and `ClosedIssues`. Everything the derivation needs is
there; nothing interprets it.

## Design

A typed string `forge.MilestoneLifecycle` and a method
`func (m Milestone) Lifecycle() MilestoneLifecycle`, in
`internal/forge/milestone_lifecycle.go`. First matching rule wins:

| # | Milestone | Lifecycle | Value |
|---|---|---|---|
| 1 | closed, whatever the counts | `MilestoneVerified` | `verified` |
| 2 | open, at least one open issue | `MilestoneActive` | `active` |
| 3 | open, no open issue, at least one closed | `MilestoneAwaitingManualTest` | `awaiting_manual_test` |
| 4 | open, no issues at all | `MilestoneActive` | `active` |

Rule 1 comes first because closing the milestone is the sign-off. Live case:
bridge's milestone 1 is closed with 2 issues still open.

Rule 4: the issue's shorthand "0 open + still-open milestone" would call an empty
milestone awaiting, but its state model says "all child issues closed" and "the
last open child issue closes". An empty milestone has nothing to test.

The method is pure: no I/O, no clock, no stored flag. Both transitions between
Active and Awaiting therefore follow from the next forge read. "Detecting
completion" is reading `awaiting_manual_test`; bridge keeps no previous state to
compare with.

## Approaches

1. **Method on `forge.Milestone`** (chosen). Every consumer already imports
   `forge`, and one method serves both forges.
2. **A field filled in `toMilestone`.** Rejected: a stored copy can disagree with
   the counts beside it, and it would change the JSON of every MCP tool that
   returns a milestone.
3. **A new service package with a ledger interface.** Rejected: it would wrap one
   pure function, and `ListMilestones` is already that ledger.
4. **Also expose it on the `list_milestones` MCP tool.** Rejected: the scope note
   limits this issue to the derivation, and tool output is a public interface.

## Non-goals

- Rendering (#242).
- Notification on completion: open decision 4, deferred until agent-workflow#252
  reports. Nothing here depends on it.
- Closing the milestone from bridge (decision 1), an "in verification" state
  (decision 2), recording a failed test (decision 3).
- Grouping milestones across repos.
- Wiring the state into #179's attention count or into the cockpit collector.

## What consumers will have to do

The cockpit's present feed cannot supply this state. Its `Milestones` source is
GitHub-only and lists open milestones only (`cmd/bridge/pipeline.go`,
`cockpitSources`), and the collector reads it only for repos that still have a
Ready/Held candidate (`internal/cockpit/collector.go`, `fetchIssues`). A repo
whose milestone is complete is likely to have none. #242 needs its own read
through `ListMilestones`, and so does the `awaiting manual test` entry for #179.

## Testing

Table tests for the four rules and for Awaiting → Active → Awaiting when a fix
issue is added and closed; the same payload read through both real clients gives
the same lifecycle; deriving all three states writes nothing to bridge's home and
cache directories.
