# Milestones area: flow

Proposed 2026-12-22 for #361, together with [`wireframe.md`](wireframe.md).

## Page states

```mermaid
stateDiagram-v2
    [*] --> NoRepo
    NoRepo --> Loading: pick repo (asks for the token when absent)
    Loading --> Listed: 200
    Loading --> LoadFailed: error
    LoadFailed --> Loading: pick again
    Listed --> Loading: pick another repo
    Listed --> Confirming: Close… / Move open issues…
    Confirming --> Listed: Cancel / Escape
    Confirming --> Working: confirm
    Working --> Loading: done or failed (reload, keep the result line)
```

## Server

```mermaid
flowchart TD
    A[POST /api/milestones/close] --> B{source and target valid?}
    B -- no --> X[404 / 409, nothing written]
    B -- yes --> C[list open issues of the source]
    C --> D{any not moved yet?}
    D -- yes --> E[move each to the target]
    E -- one fails --> Y[502, milestone stays open, retry continues]
    E -- all moved --> C
    D -- no --> F{source open?}
    F -- yes --> G[close milestone]
    F -- no --> H[200]
    G --> H
```
