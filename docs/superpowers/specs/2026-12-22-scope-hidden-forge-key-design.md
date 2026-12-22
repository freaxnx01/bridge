# Cockpit: key the scope's hidden set by forge — design

Issue: freaxnx01/bridge#530. Found in the review of #526 (#414).

## Problem

`sessionCards` (`internal/cockpit/board.go:330`) drops the sessions of repos the scope
hides. It keys the hidden set by `owner/name` only. With `github:o/foo` hidden and an
in-scope Azure DevOps clone `o/foo`, `repoForCWD` attributes the session correctly to
`ado` and `o/foo`, but the lookup ignores the forge and drops it. Reproduced with a unit
test: `BuildBoard` returns no running cards at all.

## Goals

- A session in an in-scope repo stays on the board when a same-named repo on another forge
  is hidden.
- Sessions in hidden repos are still dropped, worktrees included.
- Sessions outside every known repo still show as unattributed cards.

Non-goals: the collector's own `owner/name` keys (`repoKey`, and `hiddenKey` in
`applyScope`), and any change to the `repo` field of the board's JSON.

## Approaches

1. **Key by `forge:owner/name` (chosen).** Same key shape as `Scope.Allows`, as the issue
   asks. `repoForCWD` already returns both parts.
2. Have `repoForCWD` return the matched repo and a hidden flag. Rejected: it changes a
   signature to avoid a one-line key.
3. Make `repoName` include the forge. Rejected: it feeds the JSON `repo` field and the
   collector's error keys.

## Design

`sessionCards` builds its hidden set from `forge + ":" + owner/name` and looks sessions up
with the same key. An unattributed session looks up `":"`, which no repo produces.

## Testing

One `BuildBoard` test with a hidden `github:o/foo` and a shown `ado:o/foo`, a session in
each. Only the shown one survives, attributed to `ado`. The two existing hidden-repo tests
stay unchanged.
