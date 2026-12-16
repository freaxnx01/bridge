# nav: give `Model.status` a severity so errors read as errors — Design

Issue: #287 (follow-up from #286, sibling of #288)

## Intent

Since #286 the nav footer renders `Model.status` in place of the key hints. The
field carries two kinds of message — failures and progress/info — with nothing
to tell them apart, so #286 renders both in the neutral `stText`. A real failure
should read as a failure (`stBad`); progress should not.

## Goals

- `Model` records a **kind** alongside the status text: *error* or *info*.
- Every assignment site sets the kind that matches its message.
- `hintLine` renders an error notice in `stBad`, an info notice in `stText`.

## Non-goals

- **Clearing policy is unchanged.** #288 shipped the user-confirmed rule "any
  keypress clears the notice" (its A1). This change does not make errors persist
  until acknowledged; it only makes the distinction exist so a later change can.
- No third (warn) kind, no glyph prefix, no new text — colour only.
- No change to `statusNotice` clamping or frame budgeting (#256/#258 invariant).

## Approaches

1. **Add a `statusKind` field next to `status string`** (chosen). Zero value is
   the info kind, so every existing test that assigns `m.status = "…"` keeps its
   meaning and no unrelated test changes. Three small pointer-receiver helpers
   (`setStatusError`, `setStatusInfo`, `clearStatus`) replace the bare
   assignments, so the kind cannot be forgotten at a site.
2. Replace `status string` with a `statusMsg{text, kind}` struct. Cleaner type,
   but forces edits to ~20 existing test assertions that are not about severity.
3. Infer severity from the text (prefix matching "failed", "unavailable").
   Fragile: `execDoneMsg` and `launchPlan` errors are arbitrary `err.Error()`
   text with no common prefix.

## Design

- `internal/nav/model.go`: `type statusKind int` with `statusInfo` (zero) and
  `statusError`; field `statusKind statusKind` on `Model`.
- Helpers (`internal/nav/model.go`):
  - `func (m *Model) setStatusError(text string)` — text + `statusError`.
  - `func (m *Model) setStatusInfo(text string)` — text + `statusInfo`.
  - `func (m *Model) clearStatus()` — `"ready"` + `statusInfo`.
- Site classification (current line numbers):
  - **error:** `update.go:121` clone failed, `:130` worktree create failed,
    `:152` execDoneMsg error, `:209` overview unavailable, `:223` agents
    unavailable, `:511` picker session `Attach` error, `:989` `launchPlan` error.
  - **info:** `update.go:840` creating worktree, `:1087` cloning,
    `overview.go:62` overview Enter target.
  - **clear:** `update.go:156` clean execDoneMsg, `:236` keypress clear,
    `:921` `enterDash`. `model.go:82` initial `"ready"` already has the zero kind.
- `internal/nav/view.go`: `func (m Model) statusStyle() lipgloss.Style` returns
  `stBad` for `statusError`, `stText` otherwise; `hintLine` uses it.
- The keypress-clear comment "Severity-aware clearing is #287." becomes accurate
  about what #287 did not do.

## Testing

Tests render without a colour profile (`view_test.go:341`), so
`stBad.Render(x) == stText.Render(x)` there — asserting on rendered ANSI would
pass regardless. Assert on `statusStyle().GetForeground()` instead (the pattern at
`view_test.go:511`), plus a table-driven test that feeds each message/key and
asserts the resulting `statusKind`.

## Left to the builder

Exact test names and table layout; helper doc comments.
