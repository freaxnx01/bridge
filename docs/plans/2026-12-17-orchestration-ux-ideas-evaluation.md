# Orchestration UX ideas evaluation (#201) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Record a verdict for each of the eight ideas in #201, with evidence, and add the three adopted follow-ups to the idea backlog.

**Architecture:** This is a docs-only change. One new evaluation record goes in `docs/ai-notes/`, and three entries are appended to `docs/ideas.md`. No code changes, no tests: verification is a grep/link check.

**Tech Stack:** Markdown.

**Spec:** [`docs/specs/2026-12-17-orchestration-ux-ideas-evaluation-design.md`](../specs/2026-12-17-orchestration-ux-ideas-evaluation-design.md)

## Global Constraints

- Verdict vocabulary is exactly: `already have`, `adopt`, `adapt`, `defer`, `reject`.
- Verdicts per idea are fixed by the spec's table: 1 adapt, 2 adapt, 3 adopt, 4 already have, 5 defer, 6 reject, 7 already have, 8 already have. Do not change them.
- Only files under `docs/` change. `CHANGELOG.md` is not touched.
- No GitHub issues are filed. Follow-ups go to `docs/ideas.md` with `status: raw`.

## Review Focus

- A cited `file:line` has drifted since the spec was written. Re-open each cited location and fix the line number, not the verdict (Task 1 Step 2).
- The `docs/ideas.md` entries do not match the existing entry format, so later tooling or readers misparse them (Task 2 Step 2 checks the format).

---

### Task 1: Write the evaluation record

**Files:** `docs/ai-notes/2026-12-17-orchestration-ux-ideas-evaluation.md`

**Interfaces:**
- Produces: the record path above, which Task 2's backlog entries link to.

- [ ] **Step 1: Create the record**

Title: `# Orchestration UX ideas — evaluation (#201)`. Sections:
- a short context paragraph that links #201 and names the owner's top-3 ranking
- a `## Verdicts` table with the columns `#`, `Idea`, `Verdict`, `Evidence today`, `Remaining gap / follow-up`, carrying the spec's verdicts, evidence and gaps
- a `## Follow-ups` section listing the three backlog entries Task 2 adds (by title)

Transcribe the content from the spec's "Verdicts" table.

- [ ] **Step 2: Verify every cited reference**

For each `file:line` in the record, run `sed -n '<line>p' <file>` (or the range) and confirm the cited content is there:
- `bridge-bot/bridge_bot.py:45-54`: `_kill_slot` → `tmux kill-session`
- `bridge-bot/handlers.py:162`: the "This will terminate the Claude session." confirm copy
- `bridge-bot/handlers.py:170-186`: `IDEA_LAB_TARGET` and the idea target picker
- `internal/capture/capture.go:17,56`: the `Target` doc comment and `const path = "ideas.md"`
- `internal/dispatch/eligible.go:57,112-113`: `planHeadingRE` and `"no implementation plan"`
- `docs/cockpit.md:144-150,352`: Board columns and the enrich/dispatch endpoints

Expected: every location shows the cited content. On drift, update the number only.

- [ ] **Step 3: Commit**

```bash
git add docs/ai-notes/2026-12-17-orchestration-ux-ideas-evaluation.md
git commit -m "docs(webui): record verdicts on orchestration UX ideas (#201)"
```

### Task 2: Add the three follow-ups to the idea backlog

**Files:** `docs/ideas.md`

**Interfaces:**
- Consumes: the Task 1 record path (each entry links to it and to #201).

- [ ] **Step 1: Append three entries at the end of `docs/ideas.md`**

Use the existing format: a `## <Title>` heading, then
`- id: 2026-12-17-<slug> · captured: 2026-12-17 · status: raw`, then
`- value: <one line>`, then one body paragraph. The body paragraph cites #201 and the evaluation record. Titles and slugs:
1. `Live run state on the board card that launched it` / `board-card-live-run-state`. Body: the spec's idea 1 follow-up (no drag-and-drop).
2. `Explicit close-and-keep wording for /kill` / `kill-close-and-keep-copy`. Body: the spec's idea 2 follow-up (`/kill` keeps the transcript, so the session is resumable; the confirm copy says so; no purge action).
3. `Graduate a captured idea into an issue` / `idea-to-issue-graduation`. Body: the spec's idea 3 follow-up (intent plus optional context/constraints/done-criteria → GitHub issue labelled `needs-enrichment`, with an optional session spawn).

- [ ] **Step 2: Verify the format and count**

Run: `grep -c "captured: 2026-12-17 · status: raw" docs/ideas.md`
Expected: `3`

Run: `git diff --stat origin/main -- . ':!docs'`
Expected: empty (no changes outside `docs/`).

- [ ] **Step 3: Commit**

```bash
git add docs/ideas.md
git commit -m "docs(webui): add #201 follow-ups to the idea backlog"
```
