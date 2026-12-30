# Dispatch: skip issues whose plan edits workflow files — design

<!-- enrich-basis: 365023f4a8d85fe5c7c95c70a7810d66a51da396d892be0080c4aead0b47a30f -->

Issue: freaxnx01/bridge#555. Written by a headless `/enrich` run; no human reviewed it.

## Problem

The pipeline's App token cannot push files under `.github/workflows/` unless the repo's
`agent.yml` sets `app-token-workflows-write: true` (freaxnx01/agent-workflow#469).
`bridge dispatch` does not check this, so it labels such issues `ai-implement`, the run
does all its work, and GitHub rejects the push. `/gh:implement` already stops on these
plans; the dispatcher must skip them too.

## Goals

- A candidate whose `## Implementation Plan` writes a path under `.github/workflows/` is
  skipped with reason `plan edits workflow files`, unless the repo opted in.
- The skip spends no slot and no cap, and shows in the journal, `--dry-run`, `--json` and
  the cockpit preview.
- Bridge and `/gh:implement` agree on which plans count.

Non-goals: changing token scope, writing labels (`parked` stays a human's call), rewriting
plans, reading the committed plan file, a config switch for the check.

## Approaches

1. **A pure pass beside the attempt cap (chosen).** `Evaluate` drops held candidates before
   `ApplyCaps` and reports them the way attempt-cap skips are reported.
2. A rule in `dispatch.Eligible`. Rejected: `CollectCandidates` discards ineligible issues
   silently (`internal/dispatch/tick.go:42`), so nothing would reach the journal or
   `--dry-run`, and the board would drop the card (`internal/cockpit/board.go:276`).
3. A check just before the label write. Rejected: the caps have already been spent there,
   and neither `--dry-run` nor the preview would show it.

## Design

**Detection** (`internal/dispatch/workflow_plan.go`): `PlanWritesWorkflows(body) bool`, a port
of `plan_section` and `plan_workflow_paths` from agent-workflow's
`scripts/lib/plan-workflows.sh`. It reads only file-list lines (`Create:`, `Modify:`, `Edit:`,
`Delete:`, `Rename:`) and `**Files:**` blocks, outside code fences and inside the plan
section. Prose, `Test:`, `Read:` and `Do not …:` entries, and commentary after ` — ` are not
writes. Two deliberate differences:

- The section opens at h2 to h6, because `Eligible` accepts those headings.
- CRLF is normalised first, so a fence closes in a body edited on Windows.

**Opt-in** (`internal/dispatchrun/workflow_push.go`): a port of `agent_yml_sets_workflows_write`.
The input must sit in the job whose `uses:` names `agent-implement.yml` or
`claude-implement.yml`; if no job names either, any uncommented opt-in counts.

**Fetching.** `agent.yml` is read once per repo per tick, and only when a fresh or retry
candidate's plan writes workflow files. The read uses the repo owner's client and is not cached.

**Decision.** `TickInput.WorkflowPush` maps `RepoKey` to denied (the zero value), allowed or
unreadable. `HoldWorkflowPlans` turns denied into `plan edits workflow files` and unreadable
into `agent.yml unreadable`. It runs on the retry pass and on fresh candidates that survived
the attempt cap, so every issue has exactly one decision.

**Callers.** `runTick` and `newPreviewTick` both resolve the state, so the board and the tick agree.

## Error handling

A missing `agent.yml` means not opted in. A failed read holds the candidate for this tick,
logs a warning and is retried on the next tick; it never fails the tick.

## Testing

Table tests for the parser (upstream's cases), the opt-in reader and the pass; command-level
tests against the fake GitHub server for skip, slot, opt-in, unreadable, retry and dry-run;
one preview test.

## Assumptions

- **A1** [high] The check is a separate pass, not an `Eligible` rule.
  Rejected: extending `Eligible`. `internal/dispatch/tick.go:42` drops its reasons silently,
  while `internal/dispatch/evaluate.go` reports attempt-cap skips through `lanedSkips`.
- **A2** [med] Retry candidates are held too, although the issue only names dispatching.
  Rejected: fresh candidates only. `Redispatch` re-adds `ai-implement`
  (`internal/dispatch/redispatch.go:37`), so a retry would lose its work at the same push.
- **A3** [med] An unreadable `agent.yml` holds the candidate with its own reason.
  Rejected: dispatching anyway. The lane gate fails closed on the same read
  (`internal/dispatchrun/gate.go:107`), and a lost run costs more than one tick.
- **A4** [med] No caching of the opt-in. Rejected: reusing `lane-gate.json`, whose 6 h TTL
  (`internal/dispatchrun/gate.go:20`) would hide a new opt-in.
- **A5** [high] The scanner is ported to Go. Rejected: running the shell script, which a
  bridge host need not have, and which does not run on Windows.

## Consequences

- The scanner now exists in two repos. A change to agent-workflow's rules has to be ported by
  hand, or the two will disagree.
- Affected issues reappear in every tick's journal record until they are opted in, re-planned
  or parked.
- Each affected repo costs one extra forge read per tick and per preview refresh.
- Once this is deployed, the `parked` workaround labels in agent-workflow can be removed by hand.
- The cockpit inbox keeps showing a held retry as a `retry` card, although every tick skips
  it. Only the attempt cap has a rule that moves such a card to Parked
  (`internal/cockpit/inbox.go:182`).
