# Dispatch: rank `size:XL` after `size:L` — design

Issue: freaxnx01/bridge#513. Decided in freaxnx01/agent-workflow#578: support XL in
bridge instead of relabelling.

## Problem

`sizeRank` (`internal/dispatch/order.go:56`) knows `size:s`, `size:m` and `size:l`.
A `size:XL` label matches nothing, falls through to the unlabelled default (rank 1,
medium) and so dispatches **ahead** of `size:L`. freaxnx01/game-rhyflitzer has 21 open
issues labelled `size:XL`.

## Goals

- `size:XL`, in any case, ranks after `size:L`.
- The reason and ladder shown to the operator name `xl`, not `m`.
- Unlabelled and unknown sizes keep rank 1 (`m`).

Non-goals: further sizes (XS, XXL), skipping or splitting XL issues, creating the label,
changing which label wins when an issue carries two sizes (the first one still does).

## Approaches

1. **A fourth rank, `size:xl` → 3 (chosen).** One case in `sizeRank`, one in `sizeLabel`.
2. Alias XL to L's rank. Rejected: XL would then tie with L and age would decide, which
   fails "ranks after `size:L`".
3. Relabel the XL issues. Rejected in agent-workflow#578.

## Design

- `sizeRank` returns 3 for `size:xl`. It already lowercases labels, so any case matches.
- `sizeLabel` (`internal/dispatch/rank.go:123`) switches on `sizeRank` and defaults to
  `"m"`. It returns `"xl"` for 3; otherwise the reason would read `size: l vs m` for an
  L/XL pair, and `ladder.size` in `--json` and the journal would say `m`.
- `docs/dispatch.md` and `CHANGELOG.md` record the new size.

No web change: `IssueCard.svelte:18` prints the raw `size:` label.

## Testing

A `sizeRank` table (S, M, L, XL in both cases, unknown, unlabelled), an `Order` test with
an XL issue older than an L issue, and `Explain` coverage for the reason and ladder value.
