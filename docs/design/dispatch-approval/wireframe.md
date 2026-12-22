# Plan approval card: wireframe

Proposed 2026-12-22 by a headless `/enrich` run for #370. **Not reviewed yet**: dispatching
#370 approves it. Extends the inbox from
[`../cockpit-today/wireframe.md`](../cockpit-today/wireframe.md).

## Card

```text
┌──────────────────────────────────┐
│ ◇ bridge#351                  2h │
│ feat(nav): group the rail        │   ← tap: issue detail
│ awaiting approval                │
│ [Edit ↗]       [Park] [Approve]  │
└──────────────────────────────────┘
```

- `◇` marks a plan waiting for a decision. The other glyphs are taken (`✓` `●` `↻`).
- **Edit ↗** opens the issue on GitHub, where the plan can be read and changed.
- The card sits in the same list as the other cards, on phone and desktop.

## Confirm

```text
┌─── Approve the plan of bridge #351? ───┐   ┌──────── Park bridge #351? ────────┐
│ Adds dispatch:approved. The next       │   │ Adds parked. The dispatcher skips │
│ dispatch tick decides when it runs:    │   │ the issue until the label is      │
│ window, budget and caps still apply.   │   │ removed.                          │
│ Editing the issue body cancels the     │   │                                   │
│ approval.                              │   │                                   │
│               [Cancel]  [Approve ▶]    │   │              [Cancel]  [Park ▶]   │
└────────────────────────────────────────┘   └───────────────────────────────────┘
```

## States

```text
Working:         both buttons disabled, the clicked one reads "working…"
Approved:        ✓ Approved · runs when the dispatcher picks it
Parked:          ✓ Parked
Plan changed:    ✗ Not saved: plan changed   [dismiss]     (card reloads)
Token rejected:  ✗ Token rejected            [dismiss]
```

After a success the buttons are gone. The card leaves with the next inbox update.
