# Cockpit dispatch preview: evaluate only the repos the tick sees (#402)

## Problem

`bridge serve`'s live dispatch preview (`previewTick`, `cmd/bridge/pipeline.go:202`)
and the real dispatch tick (`runTick`, `cmd/bridge/dispatch.go:206`) both call
`dispatch.Evaluate`, but on different repo sets:

- The tick fetches every discovered GitHub repo with **one** client built from
  `GH_TOKEN` (`clientFor`, `cmd/bridge/issues.go:80`; the timer gets it from
  `~/.config/bridge/dispatch.env`). Repos that token cannot read fail in
  `fetchRepoInputs` (`cmd/bridge/dispatch.go:323-372`) and are skipped. The set it
  actually decided on is journaled as `repos` (`rec.Repos = repoNames(repos)`,
  `cmd/bridge/dispatch.go:242`).
- `serve` resolves a client **per owner** from each forge directory's `.envrc`
  (`cockpitSources`, `cmd/bridge/pipeline.go:107`), so it also reads
  `anim-bossinfo-ch/*`. `dispatchInputs` (`internal/cockpit/collector.go:398`)
  passes every GitHub repo into the preview.

Result: the preview counts out-of-scope repos' agent PRs toward `globalOpen` /
`openByRepo` and gives their Ready issues a verdict, although the timer never
considers them.

Nit: when two candidates were created on the same day, the deciding rung reads
`age: 2026-10-09 vs 2026-10-09` (`internal/dispatch/rank.go:67-69`).

## Goal

1. The preview evaluates exactly the repo set the most recent fetching tick
   decided on. Repos outside it keep their Ready card, get no verdict, and do not
   count toward any gate.
2. The `age` rung shows a time when both dates are equal.

## Design

### Scope source: the dispatch journal

The journal is already the tick's record of what it saw, and it lives on the
host `serve` runs on (the cockpit's Dispatcher area reads it, `docs/cockpit.md`
"Dispatcher area"). Every tick that got as far as fetching writes a `repos`
list; out-of-window / paused ticks return earlier and write none.

New pure helpers in a new file `cmd/bridge/dispatch_scope.go`:

```go
// lastTickRepos returns the repos list of the newest record that has one.
// ok is false when no record carries a list.
func lastTickRepos(records []dispatch.JournalRecord) (repos []string, ok bool)

// scopeToTick keeps the inputs whose "owner/name" is in scope, in input order.
func scopeToTick(inputs []dispatch.RepoInput, scope []string) []dispatch.RepoInput
```

`previewTick` reads `dispatch.ReadJournal(dispatchJournalDir(), now.Add(-tickScopeLookback))`
with `tickScopeLookback = 7 * 24 * time.Hour`, and:

- a journal read error → returned as the preview error (same as a config or
  state read error today; the collector keeps the last good preview and shows the
  error under source `dispatch`);
- a record with `repos` found → `Evaluate` gets `scopeToTick(repos, scope)`;
- no such record (fresh install, timer never fetched in 7 days) → unscoped, as
  today. There is nothing to agree with yet.

Because out-of-scope repos never reach `Evaluate`, they produce no decision and
are not counted by `CountOpenAgentPRs`. `readyCards`
(`internal/cockpit/board.go:173-204`) already appends Ready cards the preview never
saw at the end, without a verdict, and `IssueCard.svelte` renders the verdict
line only `{#if card.verdict}`. So no board, API or web change is needed.

`internal/cockpit` stays unaware of scope.

### Age label

In `decidingRung`, when `a.Issue.Created` and `b.Issue.Created` format to the same
`dueLayout` date, render both in UTC with layout `"2006-01-02T15:04:05Z"`
(seconds included, since minutes can tie). Different days
keep today's date-only label.

## Rejected

- **Explicit owner/repo scope key in `dispatch.json`** applied by tick and
  preview. Agreement by construction, but unset it changes nothing, so the bug
  stays until the operator configures it, and it widens the #401 collision
  (`internal/dispatch/config.go`).
- **Per-owner tokens for the tick.** Would start dispatching into another org
  and spending its quota — a one-way door the issue does not ask for.
- **A new "not dispatched by the timer" marker.** The issue allows "no verdict";
  the board already renders that.

## Testing

- `cmd/bridge/dispatch_scope_test.go`: table tests for `lastTickRepos` (newest
  record with repos wins; records without repos skipped; none → `ok=false`) and
  `scopeToTick` (keeps in-scope, drops others, preserves order, empty scope →
  empty).
- `internal/dispatch/rank_test.go`: new same-day `age` case.
