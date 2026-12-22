# Drill-down from all repos to issue: wireframe

**PROPOSED, NOT APPROVED.** Drafted 2026-12-22 by a headless `/enrich` run for
#386 as the starting point for the operator's review. Dispatching #386 does not
approve it: the operator says so on the issue, or runs `/ui:brainstorm`.
Spec: [`2026-12-22-drill-down-design.md`](../../superpowers/specs/2026-12-22-drill-down-design.md).

Three screens. Milestones are sections of the repo screen, not a screen of their own.

## 1. Repos (`#repos`)

```text
◆ bridge cockpit   Inbox 4  Pipeline  [Repos]  Dispatcher  Stats  Arch    🔑
────────────────────────────────────────────────────────────────────────────
Forge: (●All) (GitHub 14) (Forgejo 6) (ADO 10)     Repos: [ All repos ▾ ]
────────────────────────────────────────────────────────────────────────────
GitHub · freaxnx01
  bridge            Repo/session cockpit and dispatcher          ⚑ 3    ›
  agent-workflow    Issue-to-PR pipeline                         ⚑ 1    ›
Forgejo · freax
  homelab           Compose files                                       ›
ADO · personal
  sandbox                                                               ›
```

- `⚑ 3`: inbox cards for this repo. No number for 0.
- The whole row is a link. The existing repo filter bar applies.

## 2. Repo (`#repos/<forge>/<owner>/<name>`)

```text
← Repos    github · freaxnx01/bridge

┌ ⚠ AWAITING MANUAL TEST ────────────────────────────────────────────┐
│ v0.2 · Inbox                                  17/17 closed         │
│ ████████████████████  All issues are closed. Test it, then close   │
│                       the milestone.                    [Close…]   │
└────────────────────────────────────────────────────────────────────┘
▾ v0.3 · Milestone view    Active    due 2026-12-31    12/17   [Close…]
  ██████████████░░░░░░
    #242  render milestone state          area:webui                 ›
    #215  issue/milestone hierarchy       area:webui                 ›
▸ backlog                  Active    no due date        8/51   [Close…]
▾ No milestone (2)
    #415  repo filter: named groups       area:webui                 ›
    #199  delete MRU entries              area:nav                   ›
▸ Verified (6)
```

- Order: awaiting manual test, then open milestones by due date (undated last),
  then **No milestone**, then the collapsed **Verified** group of closed ones.
- Awaiting manual test differs by icon, text and border, not by colour alone.
- Dated milestones and **No milestone** start open; undated ones start closed.
- Counts are the forge's own and can include pull requests.

States:

```text
No milestones, issues exist   issue list only, no headings
Nothing open                  No open issues.
Milestones failed             ⚠ Could not load milestones.  (issues in one flat list)
Issues failed                 ⚠ Could not load issues.      (milestones still shown)
ADO, GitLab                   Issues are not available here for this forge.
No token entered              An API token is needed to read this repo.  [Enter token]
```

## 3. Issue (`#repos/<forge>/<owner>/<name>/issues/<n>`)

```text
←  bridge#415   repo filter: only repos with entries            open
labels: area:webui          milestone: –              [Open on forge ↗]

RUNS (NEWEST FIRST)
#2  success       done     $16.07
claude · claude-opus-5 · 148 t
PR #378 ↗   run ↗                                                 41d
```

- #368's detail panel, plus state, milestone and forge link.
- An issue the pipeline never touched shows `No run reports.`
- `←` and Esc return to the repo screen, not to the Inbox.

## Phone (360 px)

```text
┌──────────────────────────────┐
│ ← Repos                      │
│ github · freaxnx01/bridge    │
│ ┌──────────────────────────┐ │
│ │ ⚠ AWAITING MANUAL TEST   │ │
│ │ v0.2 · Inbox      17/17  │ │
│ │                 [Close…] │ │
│ └──────────────────────────┘ │
│ ▾ v0.3 · Milestone view      │
│   Active · 2026-12-31 12/17  │
│   #242 render milestone… ›   │
└──────────────────────────────┘
```

Rows are at least 44 px high; the issue panel covers the full screen.
