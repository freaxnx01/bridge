# Quota meter in the cockpit header: wireframe

Proposed 2026-12-22 by a headless `/enrich` run for #371. **Not reviewed yet**:
dispatching #371 approves it. Extends the header from
[`../cockpit/wireframe.md`](../cockpit/wireframe.md). The wording follows the
quota line in [`../cockpit-today/wireframe.md`](../cockpit-today/wireframe.md).

## Desktop

```text
┌──────────────────────────────────────────────────────────────────────────────────────┐
│ ◆ bridge cockpit   [Inbox 3] Pipeline  Dispatcher  Stats  Repos·  Arch               │
│             quota weekly 41% / 80% · 5h 3%   ⚠ 1 source stale   ⏸ dispatch paused [🔑]│
└──────────────────────────────────────────────────────────────────────────────────────┘
```

The meter is the first of the header signals. It shows weekly usage, the cap at
which dispatch stops, then the 5-hour figure.

## Phone

```text
┌──────────────────────────────────┐
│ ◆ bridge cockpit                 │
│ [Inbox 3] Pipeline  Dispatcher … │
│ quota weekly 41% / 80% · 5h 3% 🔑│
└──────────────────────────────────┘
```

The signals wrap as they do today. Nothing is hidden.

## States

```text
ok        quota weekly 41% / 80% · 5h 3%
blocked   ⚠ quota weekly 83% / 80% · 5h 3% · dispatch blocked      (warn colour)
unknown   ⚠ quota unreadable: token expired · dispatch blocked     (warn colour)
stale     quota weekly 41% / 80% · 5h 3%  ⚠ 6m                     (muted, with age)
no 5h     quota weekly 41% / 80%
off       (nothing)
loading   (nothing)
```

- The tooltip names the reset time when there is one.
- Percentages show at most one decimal, so 79.9% never reads as 80%.
