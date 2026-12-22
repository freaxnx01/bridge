# Plan approval: flow

Proposed 2026-12-22 for #370. Wireframe: [`wireframe.md`](wireframe.md).

## Issue

```mermaid
stateDiagram-v2
    [*] --> Enriched
    Enriched --> Dispatched: lane is auto
    Enriched --> Awaiting: lane is approve, live tick
    Awaiting --> Approved: Approve, or label added on GitHub
    Awaiting --> Parked: Park
    Approved --> Awaiting: body edited after the label
    Approved --> Dispatched: window, budget and caps allow
    Parked --> Enriched: parked removed by hand
```

## Card

```mermaid
stateDiagram-v2
    [*] --> idle
    idle --> confirm: Approve or Park, token present
    confirm --> idle: Cancel or Esc
    confirm --> working: confirmed
    working --> done: 200
    working --> failed: error
    failed --> idle: dismiss
```
