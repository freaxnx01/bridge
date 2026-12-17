# Dispatch predecessor gate — design (#439)

## Problem

`bridge dispatch --auto` ignores dependencies between issues. `Eligible`
(`internal/dispatch/eligible.go:87`) checks labels, the active milestone and
open PRs only. On 2026-12-15 (game-rhyflitzer) the timer dispatched #2146,
whose body said "dispatch only after #2147 has merged", while #2147 was still
open. The run was cut off and left a branch built on the pre-#2147 code, which
had to be cleaned up and re-dispatched by hand.

## Goal

An issue whose body names a still-open same-repo predecessor is not
dispatched, and `bridge dispatch --dry-run` / `--json` show it as a skip with
reason `waits for #N`.

## Design

### 1. Parsing (pure, `internal/dispatch/predecessor.go`)

`Predecessors(body string, self int) []int` returns the same-repo issue numbers
the body says it lands after, in order of first appearance, deduplicated, with
`self` removed.

Recognised phrases (case-insensitive, any whitespace between words):

- `Lands after #N`
- `dispatch only after #N` / `dispatched only after #N`
- `Depends on #N`
- `Blocked by #N`

The `#` must follow the phrase after whitespace only. That makes a cross-repo
reference (`Depends on owner/repo#N`) not match at all. It is ignored, it does
not crash, and it is never misread as same-repo `#N`. Only the first number
directly after each phrase counts. `\b` after the digits stops `#2147` reading
as `#214`, as `closesRE` does (`eligible.go:60`).

Fenced code blocks (``` or ~~~ fences) are cut before matching. Enriched bodies
inline whole plans, and test tables contain fixture text such as a predecessor
phrase with a number. Left in, that text would hold the issue back on whichever
unrelated issue has that number. Inline code spans are not cut, because the
spec template writes the landing-order line in prose.

### 2. Gate (pure, same file)

`ApplyPredecessorGate(cs []Candidate, repos []RepoInput) ([]Candidate, []Decision)`
has the same shape as `ApplyAttemptCap` (`attempts.go:89`). A candidate is
skipped when at least one of its predecessors is **open** in its repo. The skip
reason lists every open predecessor: `waits for #N` or `waits for #N, #M`.

"Open" means the number is in that repo's `RepoInput.Issues` (every open issue,
all pages: `cmd/bridge/dispatch.go:338`, `internal/forge/github.go:639`) or in
`RepoInput.PRs` (open PRs; a predecessor can be a PR). Any other number is
closed, merged or nonexistent, and does not block. That is no extra forge call
at all, which satisfies "one lookup per predecessor per tick" and keeps the gate
pure.

### 3. Wiring (`internal/dispatch/evaluate.go`)

`orderedCandidates` runs the gate:

- on `in.Retries`, before the `RetryOnly` early return. A failed run of a
  waiting issue would otherwise be re-dispatched onto the same stale base.
- on the fresh candidates, **before** `ApplyAttemptCap`, so a waiting issue
  reports `waits for #N` rather than its attempt count.

Its skips are returned with the attempt-cap skips. `lanedSkips` resolves their
lanes, and they are appended to the decisions exactly as capped rows are. No
rendering change is needed: `renderDecisions` and `decisionsJSON` already print
every decision's reason (`SKIP (waits for #N)`, `SKIP retry (waits for #N)`).

`fillCandidateComments` (`cmd/bridge/dispatch.go:385`) also runs the gate, and
reads no thread for a waiting issue. It would only be skipped anyway.

### 4. Surfaces

- `bridge dispatch --dry-run` and `--json`: the skip row with its reason.
- The cockpit preview runs `Evaluate` (`internal/cockpit/collector.go:397`), so
  its decision carries the same reason with no cockpit change.
- `bridge dispatch status` is unchanged. It reads config and local state only
  and makes no forge reads (`cmd/bridge/dispatch.go:555`). The dry run is the
  per-issue surface.

### 5. Docs

- `docs/dispatch.md` gains a "Predecessor gate" subsection after "Attempt cap".
- `CHANGELOG.md` `[Unreleased]` → `Fixed`.

## Out of scope

- Resolving cross-repo predecessors (optional per the issue). They are parsed
  away, not looked up.
- The cockpit board's `gate()` (`internal/cockpit/board.go:259`). It switches on
  fixed `Eligible` reason strings, and `Eligible` is unchanged.
- Re-enabling the timers.

## Testing

- Table tests for `Predecessors`: each phrase, case and whitespace, word
  boundary, self-reference, duplicates, several phrases, cross-repo, fenced
  code.
- Table tests for `ApplyPredecessorGate`: open issue, open PR, closed
  predecessor, several open, other repo's numbers.
- `Evaluate` tests: a fresh waiting issue is skipped without spending the
  per-repo slot; a waiting retry is skipped; the lane is resolved on the skip;
  waiting beats attempt cap.
- `fillCandidateComments`: no thread read for a waiting issue.
