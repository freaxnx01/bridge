# Post the `dispatched-by: bridge` marker when applying `ai-implement` (#457)

**Size:** small change.

**Lands after freaxnx01/agent-workflow#843.** That issue defines the marker and
the pairing window and teaches `/ai-stats` to read them. This change is safe to
merge earlier (the extra comment is harmless), but until #843 ships nothing reads
it and every bridge dispatch still reads `source: unknown`.

## Intent

`/ai-stats` (#843) splits dispatches by **source**: `manual | autopilot | bridge`.
The source is read from a hidden marker in a comment posted immediately before
`ai-implement` is applied. `scripts/autopilot.sh` and `/gh:implement` write theirs;
bridge does not yet, so every `bridge dispatch` reads `source: unknown`. The bridge
cockpit Stats tab is the main consumer of `ai-stats.sh --json`, so the gap shows
up where the operator looks.

## The contract (owned by agent-workflow#843, followed verbatim)

Every dispatcher posts one comment immediately **before** it applies `ai-implement`:

```markdown
🚀 Dispatched to `ai-implement` by <who>.

<!-- dispatched-by: bridge -->
```

- Value set `manual | autopilot | bridge`; bridge writes `bridge`.
- Pairing window (A9): `/ai-stats` pairs a marker with the dispatch it precedes
  when the marker is from **10 min before to 2 min after** the `ai-implement`
  labeled event. No marker gives `unknown`; an orphan marker is ignored.
- Visible text is free; only the hidden `<!-- dispatched-by: bridge -->` line is
  the contract. The operator confirmed the visible dispatch comment is fine.

## Where bridge applies the label

`internal/dispatch/config.go:75` is only `Lane.EffectiveLabels()`, which computes
the labels. The writes are in `cmd/bridge/`:

- **New dispatch**: `applyDecisionsBooked`, `cmd/bridge/dispatch.go:454`
  `gh.AddLabels(... lane.EffectiveLabels())`, followed at `:466` by a comment
  `"Dispatched by \`bridge dispatch\`."` posted **after** the label.
- **Retry**: `applyRetry`, `cmd/bridge/dispatch_retry.go:133`
  `dispatch.Redispatch(...)`. Its step 3 (`internal/dispatch/redispatch.go:50`)
  re-adds `ai-implement`, which is a fresh `labeled` event and therefore a
  dispatch as far as `/ai-stats` is concerned. The retry then posts
  `Re-dispatched by \`bridge dispatch\` (retry: ...)` after the swap
  (`dispatch_retry.go:138-139`); `LastRedispatch` (`internal/dispatch/retry.go:29`) keys
  on that prefix.

A `dry_run` lane applies nothing (`dispatch.go:426`) and so posts no marker.
Non-GitHub forges are skipped (ai-implement runs on GitHub Actions).

## Design

1. New `internal/dispatch/marker.go`: constant `DispatchedByMarker =
   "<!-- dispatched-by: bridge -->"` and `DispatchComment()` returning
   ``"🚀 Dispatched to `ai-implement` by `bridge dispatch`.\n\n" + DispatchedByMarker``.
   One place defines the contract text; tests pin it byte for byte.
2. New dispatch path: post the marker comment, **then** `AddLabels`. The old
   post-label `"Dispatched by \`bridge dispatch\`."` comment is replaced, not
   kept: one comment per dispatch, same count as today, no duplicated noise.
3. Retry path: post the same marker comment **before** `Redispatch`. The existing
   `Re-dispatched by ...` comment stays exactly as is, after the swap.
4. A marker failure is **best-effort**: `slog.Warn` and carry on with the
   dispatch, as autopilot does. A missing statistic is cheaper than a stalled lane.
   Consequence: the post-label comment failure that used to surface as a
   `comment ...` error (and still book the run) no longer exists on the new-dispatch
   path; the label failure is the only fatal write there.
5. Docs: `docs/dispatch.md` states the marker and its ordering.

## Non-goals

- Not touching agent-workflow, `/ai-stats`, or the cockpit Stats tab.
- The MCP `add_labels` tool and any manual `ai-implement` label applied outside
  `bridge dispatch` post no bridge marker; they pair with whatever marker exists
  or read `unknown`. Not part of this issue (candidate follow-up).
- No change to dispatch eligibility, ordering, caps, the ledger or the journal.

## Acceptance criteria

- A live new dispatch posts exactly one comment, containing
  `<!-- dispatched-by: bridge -->`, **before** the `ai-implement` label write.
- A live retry posts the marker comment before the swap's first write and still
  posts the `Re-dispatched by` comment after the swap.
- A `dry_run` lane and a skipped decision post no comment.
- A failing marker comment logs a warning, the label is still applied, the run is
  still booked, and the tick returns no error.
- The comment text matches the #843 contract (marker line exact, own paragraph).
- `docs/dispatch.md` documents the marker.

## Assumptions

- **A1** [high] Replace the existing post-label comment with the marker comment
  posted before the label, rather than adding a second comment. Rejected: keep
  both. `cmd/bridge/dispatch.go:466-467` already posts one comment per dispatch
  whose only content is "Dispatched by `bridge dispatch`."; the new text says the
  same thing and nothing reads the old text (grep of `internal/` and `cmd/`
  finds it only there). `LastRedispatch` keys on the distinct `Re-dispatched by`
  prefix (`internal/dispatch/retry.go:12`).
- **A2** [confirmed] The marker comment is best-effort: a failure logs `slog.Warn` and
  the dispatch proceeds. Rejected: abort the issue's dispatch on failure, which
  would stall the lane for a statistic; #843's autopilot writer is best-effort for
  the same reason. This changes behaviour pinned by
  `TestRunDispatchBooksTheRunWhenTheCommentFails` (`cmd/bridge/dispatch_test.go:518`),
  which expects a comment failure to surface as an error; that test is rewritten.
  Confirmed 2026-12-17 by the operator: "Best-effort".
- **A3** [med] A bridge retry also posts the marker, before the label swap,
  because the swap re-adds `ai-implement` and is a new `labeled` event that
  `/ai-stats` counts as a dispatch (`internal/dispatch/redispatch.go:50`).
  Rejected: fold the marker into the existing `Re-dispatched by` comment, which
  is posted after the swap, outside "right before", and whose timing feeds the
  3 h retry guard (`internal/dispatch/retry.go:29`). If #843 turns out to treat a
  retry swap as a non-dispatch, the extra marker is an ignored orphan.
- **A4** [high] The visible wording is "🚀 Dispatched to `ai-implement` by
  `bridge dispatch`." Only the hidden line is contract. The operator confirmed
  a visible comment is fine.
- **A5** [med] The pre-swap retry marker is posted even if the swap then fails.
  Rejected: post it only after step 1 succeeds. A failed swap leaves an orphan
  marker, which #843 ignores, and `redispatch.go` stays untouched.
- **A6** [med] Outside scope: dispatches made by hand (MCP `add_labels`, the
  GitHub UI) post no bridge marker. Rejected: hooking the MCP tool; it is a
  generic label tool (`internal/mcp/tools_write.go:369`), not a dispatcher.

## Consequences

- Issue threads on bridge-dispatched issues carry one hidden-marker comment per
  dispatch and per retry; retries show two bridge comments (marker, then
  `Re-dispatched`) instead of one.
- The retry tests that assert the exact write sequence
  (`cmd/bridge/dispatch_retry_test.go:518`) and "no comment after a failed swap"
  gain one leading marker comment and need updating.
- Until #843 ships, `/ai-stats` ignores the marker; sources stay `unknown`.
