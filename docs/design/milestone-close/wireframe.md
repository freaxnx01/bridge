# Milestones area and close dialog: wireframe

Proposed 2026-12-22 by a headless `/enrich` run for #361. **Not reviewed yet**:
dispatching #361 approves it. Extends the cockpit from
[`../cockpit/wireframe.md`](../cockpit/wireframe.md).

## Page

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ ◆ bridge cockpit   Inbox  Pipeline  [Milestones]  Dispatcher  Stats  Arch   │
├────────────────────────────────────────────────────────────────────────────┤
│ (repo filter bar)                                                          │
├────────────────────────────────────────────────────────────────────────────┤
│ Repo  [ github · freaxnx01/bridge            ▾ ]                           │
│                                                                            │
│ Milestone                 Due          Open  Closed                        │
│ v0.3 · milestone view     2026-12-31      5      12   [Close…]             │
│ backlog                   –              43       8   [Close…]             │
│ general-september-2026    2026-09-30      2      20   [Move open issues…]  │
│   closed                                                                   │
│                                                                            │
│ ✓ Moved 5 issues to backlog · v0.3 · milestone view is closed              │
└────────────────────────────────────────────────────────────────────────────┘
```

- No repo picked: `Pick a repo to see its milestones.`
- Repo without milestones: `No open milestones.`
- Failure: `✗ <message>` in the result line, role `alert`.

## Dialog

```text
┌──────────────────────────────────────────────┐
│ Close v0.3 · milestone view?                 │
│                                              │
│ Move open issues to  [ backlog          ▾ ]  │
│                                              │
│ The forge counts 5 open items, pull requests │
│ included. Issues move; pull requests stay.   │
│                                              │
│ ⚠ This is the only open milestone with a due │
│ date. Once it is closed, the dispatcher no   │
│ longer filters this repo by milestone, so    │
│ any ready issue can be dispatched.           │
│                                              │
│                     [Cancel]  [Close ▶]      │
└──────────────────────────────────────────────┘
```

- The warning shows only in that case.
- With 0 open items the dropdown and the count are replaced by
  `It has no open issues.`
- A closed milestone: title `Move open issues out of <title>?`, button `Move ▶`.

On a phone the table scrolls sideways; the dialog uses the existing `.dialog`.
