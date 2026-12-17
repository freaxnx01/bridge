# Evaluate process/UX ideas from a similar orchestration tool — design (#201)

**Issue:** [#201](https://github.com/freaxnx01/bridge/issues/201) ·
**Kind:** `chore` — an evaluation, not a feature. No Go, Python or Svelte code changes.

## Problem

#201 lists eight process/UX ideas seen in another self-hosted agent-orchestration
tool. They are only candidates. Nobody has checked them against what bridge already
ships, and they have no verdict. The owner's first comment ranks three of them first:

- board-as-spawn-trigger
- resumable-close vs purge-delete
- mission-to-project scaffold

It calls the other five polish. A second comment notes that idea 8 is already done
(#382).

## Goal

Write one evaluation record with a verdict per idea, checked against the current
code. Then put every idea that is adopted but not yet built into the repo's idea
backlog, so it can be filed as an issue later. This replaces the open candidate
list with decided, traceable items.

## Deliverables

1. **`docs/ai-notes/2026-12-17-orchestration-ux-ideas-evaluation.md`** — the
   evaluation record. For each of the 8 ideas it gives:
   - a verdict, which is one of `already have`, `adopt`, `adapt`, `defer` or `reject`
   - evidence (`file:line` or doc section) of what bridge does today
   - the remaining gap, if any
   - for `adopt`/`adapt`, a one-paragraph follow-up scope
2. **`docs/ideas.md`** — one new entry per `adopt`/`adapt` follow-up, in the
   existing entry format (`## Title`, then an `- id: … · captured: … · status: raw`
   line, a `- value: …` line and a body paragraph). Each entry links back to #201.

## Verdicts (decided here; the implementer transcribes them)

| # | Idea | Verdict | Evidence today | Remaining gap / follow-up |
|---|---|---|---|---|
| 1 | Board-as-spawn-trigger | **adapt** (mostly already have) | The cockpit board already launches work: Needs-enrichment cards offer **Enrich**, Ready cards offer **Dispatch**, via `POST /api/pipeline/enrich` / `POST /api/pipeline/dispatch` (`docs/cockpit.md:352`). Running shows live agent sessions and pipeline runs (`docs/cockpit.md:144-150`). | Drag-and-drop is not adopted: button-per-card already gives a one-click launch, and drag is poor on mobile. Follow-up: show the live agent state on the card that launched it (working / awaiting review / auto-merge pending), so the card tracks its own run instead of a separate Running card. This ties into the planned agent-indicator blip (`docs/history.md` roadmap #4). |
| 2 | Resumable-close vs purge-delete | **adapt** | The only destructive session action is bot `/kill`, which runs `tmux kill-session` (`bridge-bot/bridge_bot.py:45-54`). That leaves the Claude transcript under `~/.claude/projects`, so `/kill` already *is* close-and-keep, and a closed session can be resumed. The confirm text only says "This will terminate the Claude session." (`bridge-bot/handlers.py:162`). | No purge-delete action: deleting transcripts is irreversible and nobody asked for it. Follow-up: rename and re-word so the semantics are explicit: confirm copy that says the tmux session ends and the transcript is kept and resumable (idea 8 style). |
| 3 | Mission-to-project scaffold flow | **adopt** | Bot `/idea` captures raw text to a repo's `ideas.md` or the `ideas-lab` target (`bridge-bot/handlers.py:170-186`, `internal/capture/capture.go:17,56`). Nothing graduates a captured idea further. | Follow-up: a graduation step from a captured idea, with optional context, constraints and "what done looks like", into a GitHub issue labelled `needs-enrichment`. Optionally it also spawns a session. This builds on the existing `/issue` capture path. |
| 4 | Proposal gate with mandatory sections | **already have** | `/enrich` writes AC + plan into the issue body. The dispatcher refuses an issue without an `## Implementation Plan` heading (`internal/dispatch/eligible.go:57,112-113`). | None in bridge. Rejection-reason feedback belongs to the agent-workflow pipeline, not bridge. |
| 5 | Idea-scoring pipeline | **defer** | `ideas-lab` capture exists (`bridge-bot/handlers.py:170`). Ideas carry a free-form `status:` line (`docs/ideas.md`). | AI pitch, red-team and numeric score add process overhead for a single-user tool. Revisit after idea 3 ships, because scoring only pays off once ideas graduate. No backlog entry. |
| 6 | Reusable roles roster | **reject** | Agent role briefs live in agent-workflow (skills, agents) and per-repo `CLAUDE.md`/`AGENT-NOTES.md`, which bridge does not own. | Out of bridge's scope. No backlog entry. |
| 7 | Per-project overview persisted in repo git | **already have** | Every repo carries `PROJECT-OVERVIEW.md` at its root (this repo: `PROJECT-OVERVIEW.md`). The base instructions tell agents to read it. | Adopt explicitly as the convention: nothing to build. |
| 8 | Precise danger-zone copy | **already have** | Applied in the cockpit merge confirm (#382, `docs/superpowers/specs/2026-11-11-cockpit-today-design.md`), per the issue's second comment. | Its remaining use is the `/kill` copy, which idea 2's follow-up covers. |

Backlog entries to add (exactly three):

- idea 1: live run state on the launching board card
- idea 2: explicit close-and-keep wording for `/kill`
- idea 3: idea → issue graduation flow

## Non-goals

- No code changes. The implementer does not build any follow-up.
- No GitHub issues are filed for the follow-ups. They go into `docs/ideas.md` as
  `status: raw`, and the owner files them with `/new` when they schedule them.
- No change to `docs/history.md`'s roadmap.

## Acceptance Criteria

- [ ] `docs/ai-notes/2026-12-17-orchestration-ux-ideas-evaluation.md` exists and has
  a verdict, evidence and gap for each of the 8 ideas, matching the table above.
- [ ] Every evidence `file:line` reference in that record resolves to the cited
  content at the commit the PR is based on. Fix line numbers that drifted; do not
  change verdicts.
- [ ] `docs/ideas.md` gains exactly three new entries (ideas 1, 2, 3) in the
  existing format, each `status: raw` and linking #201.
- [ ] No files outside `docs/` change.
- [ ] `CHANGELOG.md` is not touched (a docs-only chore does not bump the version).
