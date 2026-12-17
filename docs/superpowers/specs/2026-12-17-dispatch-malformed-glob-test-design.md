# Pin `repoPriorityRank`'s malformed-glob soft-fail (#230) — Design

**Size:** small change (test-only).

## Intent

`repoPriorityRank` (`internal/dispatch/order.go:70-83`) deliberately treats a
malformed `path.Match` pattern as "does not match" so that a typo in the
repo-priority config never fails ordering. The doc comment states this
(`order.go:74-75`), but `TestRepoPriorityRank` (`internal/dispatch/order_test.go:60-82`)
has no case with a malformed pattern. A future refactor (e.g. dropping the
`err == nil` guard, or returning the error) would go unnoticed. Close the gap.

## Goals

- A table row in `TestRepoPriorityRank` with a malformed pattern ahead of a
  matching one, proving the malformed entry is skipped (rank = index of the
  next matching pattern) and nothing panics.
- A guard that the fixture really is malformed (`path.Match` returns
  `path.ErrBadPattern`), so the row cannot silently degrade into an ordinary
  "no match" case if someone edits the fixture.

## Non-goals

- No production code change — the implementation is correct by inspection.
- `matchesRepo` (`internal/dispatch/lane.go:82-92`) has the same soft-fail and
  no malformed-pattern test either; it is not named by #230 and stays out of
  scope (candidate follow-up).

## Approaches

1. **(Chosen) Add one row to the existing table + one tiny fixture-guard test.**
   Matches the issue's suggested row verbatim; the guard costs four lines.
2. Row only. Smallest, but if the fixture is ever changed to a valid pattern the
   row still passes and pins nothing.
3. New dedicated test function iterating several malformed patterns. More code
   than the gap warrants; the table already is the home for rank cases.

## Design

- Row: `{"malformed pattern does not match, does not panic", "repo", []string{"[bad", "repo"}, 1}`
- Guard test `TestRepoPriorityRank_MalformedFixture_IsBadPattern`: asserts
  `errors.Is(err, path.ErrBadPattern)` for `path.Match("[bad", "repo")`.
  (`[` opens a character class that never closes — `path.Match` reports
  `ErrBadPattern`.)

## Left to the builder

Nothing material. Imports (`errors`, `path`) added to `order_test.go` as needed.
