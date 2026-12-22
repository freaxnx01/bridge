# Cockpit drill-down: repos → repo → issue — Design

Issue: #386 · Status: **DRAFT, not approved** (headless `/enrich --quick`) · Date: 2026-12-22

The UI workflow needs an approved wireframe and flow before a plan or code, and
[the Today spec](2026-11-11-cockpit-today-design.md) reserves this design for its
own `/ui:brainstorm` → `/ui:flow`. This draft gives that review something
concrete. There is no implementation plan yet.

## Intent

The Inbox shows what needs the operator and the Pipeline board shows what moves.
Neither answers "where does this repo stand?". The drill-down goes from all repos
to one repo's milestones and issues, and to one issue's runs. A milestone whose
issues are all closed but which nobody has tested yet must stand out.

#386 absorbs #215 (hierarchy) and #242 (milestone state), as the operator decided
on 2026-12-22.

## What exists (checked on `main` at `ee147ff`)

- `GET /api/repos` lists all discovered repos. `GET /api/repos/{owner}/{name}` has
  issues, but it is open without a token, drops issue errors, and matches by
  owner and name only, so the same name on two forges is ambiguous
  (`internal/api/repos.go`).
- Both forge clients have `ListMilestones` and `GetIssue`. #215's statement that
  Forgejo has no milestone code is out of date.
- Forgejo's `listOpenIssues` reads one page of 50 and silently drops the rest
  (`internal/forge/forgejo.go:669`). GitHub reads every page.
- `GET /api/inbox/{owner}/{repo}/{n}` answers 404 for every issue that is not an
  inbox candidate in a wired GitHub repo (`candidateIssue`,
  `internal/cockpit/collector.go:306`). #368's detail therefore cannot be reused
  unchanged: most issues would read "Not in the inbox."
- CI already runs the web tests (`.github/workflows/web.yml`). No workflow file
  has to change. A `just web-test` recipe is missing.
- Planned, not merged: `forge.Milestone.Lifecycle()` (#180), and the
  `#milestones` area with its close dialog (#361).

## Proposed design

### Screens

Three, in [`docs/design/drill-down/`](../../design/drill-down/): Repos, Repo,
Issue. Milestones are sections of the repo screen, so their issues are visible
without another tap. The `Repos` placeholder in the header becomes the link.

### Routes

- `#repos`
- `#repos/<forge>/<owner>/<name>`
- `#repos/<forge>/<owner>/<name>/issues/<n>`

They extend `parseHash` in `web/src/lib/route.js` with the same decoding and
`isRepoPart` checks. The forge is part of the route.

### API

Two new reads, guarded like `GET /api/overview`, because they read private repos:

- `GET /api/backlog?forge=<forge>&repo=<owner/name>`: all milestones, each with
  its `lifecycle`, plus all open issues without bodies. Milestones and issues
  fail separately, and each failure is reported in the answer.
- `GET /api/issue?forge=<forge>&repo=<owner/name>&number=<n>`: one issue without
  its body, plus the trusted runs from its comments, for any issue on GitHub or
  Forgejo.

Forge errors are logged and reach the browser only as a generic message, as in
`InboxHandler.detail`. Existing endpoints keep their behaviour.

### Rules

- `Lifecycle()` is the only source of the milestone state. The browser never
  derives it from counts.
- An issue whose milestone is not in the list goes under **No milestone**; no
  issue is ever dropped. Forgejo's issue listing gets paging for this.
- A repo on a forge without issue support gets one quiet line, not an error.
- Requests happen per visited screen. Nothing fans out over all repos.

## Approaches

1. **Three screens, milestones as sections** (recommended). One request per
   repo, and the hierarchy is visible at a glance.
2. **Four screens, one per level.** Matches the outline literally, but costs a tap
   and hides which milestone an issue belongs to while browsing.
3. **One expandable tree over all repos.** Rejected: it needs data for every repo
   at once, and it does not work on a phone.
4. **Extending `GET /api/repos/{owner}/{name}`**, as #215 proposed. Rejected: the
   endpoint is open and other tools read it. Adding a guard would break them, and
   adding private data without one would leak it.

## Decisions for the operator

1. **Approve the wireframe and flow**, or change them. This blocks the plan.
2. **What happens to #361's `#milestones` area?** Recommended: the repo screen
   takes over its **Close…** button and dialog, and the separate area goes away,
   so milestones live in one place. Alternative: keep both, with the repo screen
   read-only and linking to `#milestones`.

## Non-goals

- Editing issues, or creating or assigning milestones. Close is #361's action.
- New run or PR views, and linking sessions to issues: no reliable link exists.
- Milestones that span several repos; the WIP indicator (#179).
- Issues of Azure DevOps and GitLab repos.

## Testing (for the later plan)

`httptest` and table tests with hand-rolled fakes for both endpoints, including a
partial failure, the guards, the same name on two forges, and more than 50 Forgejo
issues. Vitest for the routes and the three screens, asserted through accessible
queries.
