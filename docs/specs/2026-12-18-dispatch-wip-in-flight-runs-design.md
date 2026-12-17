# Dispatch WIP counts in-flight runs without a PR — design (#431)

## Intent

The per-repo WIP cap counts only open pipeline PRs (`CountOpenAgentPRs`,
`internal/dispatch/tick.go:100`). An issue dispatched on an earlier tick whose
run is still implementing has no PR yet, so the next tick sees a free slot and
fills it again. Seen on game-rhyflitzer 2026-12-06: #147 still implementing
when #347 and #449 were dispatched on top — three concurrent runs in one repo.

Goal: a dispatched run holds its WIP slot from the moment of dispatch, not
from the moment its PR opens.

## Rule

An issue is **in flight** when all of these hold:

- it carries `ai-implement`,
- it carries neither `ai:done` nor `ai:failed`,
- no open PR closes it (`HasOpenPR`, `internal/dispatch/eligible.go:75`, any
  author).

An in-flight issue counts toward the per-repo WIP exactly like an open agent
PR, and toward the global open total unless the repo's lane is autonomous —
the same `skipGlobal` path `CountOpenAgentPRs` already uses.

## Non-goals

- No new forge calls. `RepoInput.Issues` already holds every open issue with
  its labels (`cmd/bridge/dispatch.go:338`, `internal/cockpit/collector.go:403`,
  `ListOpenIssues` paginates unfiltered, `internal/forge/github.go:639`).
- No workflow-run lookup (`InFlight`, `internal/dispatch/inflight.go:10`):
  `RepoInput` carries no runs and the label rule is what the issue asks for.
- No rename of `CountOpenAgentPRs`, `OpenByRepo`/`GlobalOpen`, or the
  `repo at WIP n/m` skip reason.
- Re-dispatched retries (they keep `ai:failed`) are out of scope.

## Approaches

1. **Fold an in-flight issue count into `CountOpenAgentPRs`** (chosen). One
   place feeds both the CLI tick and the cockpit preview (`Evaluate`,
   `internal/dispatch/evaluate.go:92`), so they cannot drift.
2. Add a separate `InFlightByRepo` count to `Counts` and check it in
   `ApplyCaps`. Rejected: two counts for one bound, and the global total would
   need the same split.
3. Count queued/in-progress workflow runs. Rejected: needs a runs fetch per
   repo on every tick, and a run names its issue only by title.

## Design

- New unexported helper in `tick.go`:
  `inFlightIssues(r RepoInput) []forge.Issue` applying the rule above.
- `CountOpenAgentPRs` adds `len(inFlightIssues(r))` to `byRepo[r.Name]`, and
  to `total` unless `skipGlobal`. Doc comment updated.
- Dedup uses *any* open closing PR, not the counted PRs: an issue whose agent
  PR is red has an open PR, so it is not counted as in flight, and the red-PR
  slot release (`RedPRs`) keeps working.
- `docs/dispatch.md` "Caps" section: describe the in-flight run as holding a
  slot.

## Left to the builder

Test names and table shape, following `internal/dispatch/tick_test.go`.
