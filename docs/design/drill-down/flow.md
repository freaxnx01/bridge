# Drill-down from all repos to issue: flow

**PROPOSED, NOT APPROVED.** Drafted 2026-12-22 for #386, together with
[`wireframe.md`](wireframe.md).

## Navigation

```mermaid
stateDiagram-v2
    [*] --> Repos: #repos
    Repos --> Repo: tap a row
    Repo --> Repos: ← Repos
    Repo --> Issue: tap an issue
    Issue --> Repo: ← or Esc
    Repo --> CloseDialog: Close… (dialog from #361)
    CloseDialog --> Repo: cancel, or done (reload)
```

Every arrow except the dialog changes the URL hash, so Back, Forward, reload and
shared links work. An invalid hash falls back to the Inbox, as today.

## Loading the repo screen

```mermaid
flowchart TD
    A[open repo screen] --> B{forge has issue support?}
    B -- no --> C[quiet line: not available for this forge]
    B -- yes --> D{token entered?}
    D -- no --> E[ask for token]
    E -- declined --> F[token needed line]
    E -- entered --> G[load milestones and issues]
    D -- yes --> G
    G --> H{both loaded?}
    H -- yes --> I[group issues under milestones]
    H -- milestones failed --> J[warning, flat issue list]
    H -- issues failed --> K[warning, milestones only]
    H -- request failed --> L[error with Retry]
```

## Milestone state (derived by #180, only displayed here)

```mermaid
stateDiagram-v2
    Active --> Awaiting: last open issue closes
    Awaiting --> Active: a fix issue is added
    Awaiting --> Verified: operator closes the milestone
```
