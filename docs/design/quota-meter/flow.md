# Quota meter: flow

Proposed 2026-12-22 for #371, together with the [wireframe](wireframe.md).

```mermaid
stateDiagram-v2
    [*] --> Hidden
    Hidden --> Hidden: gate off, or nothing loaded yet
    Hidden --> Ok: below the cap
    Hidden --> Blocked: at or above the cap
    Hidden --> Unknown: usage unreadable
    Ok --> Blocked: poll
    Blocked --> Ok: poll after the reset
    Ok --> Unknown: poll
    Unknown --> Ok: poll
    Ok --> Stale: polls fail for over 2 minutes
    Stale --> Ok: poll succeeds
```

Every 60 seconds the page reads `GET /api/usage/quota`. A failed poll keeps the
last value, which turns stale after two intervals.
