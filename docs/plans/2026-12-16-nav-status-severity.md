# nav: status severity (error vs info) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `Model.status` carries a severity, every assignment site sets it, and the nav footer renders error notices in `stBad` and info notices in `stText`.

**Architecture:** Add a `statusKind` field (zero value = info) next to the existing `status string`, plus three pointer-receiver helpers that set text and kind together. Replace every bare `m.status = …` in `internal/nav/update.go` and `internal/nav/overview.go` with the matching helper. `hintLine` picks its style from a new `statusStyle()` query.

**Tech Stack:** Go, Bubble Tea, Lip Gloss, stdlib `testing`. No new dependencies.

**Spec:** [`docs/specs/2026-12-16-nav-status-severity-design.md`](../specs/2026-12-16-nav-status-severity-design.md)

## Global Constraints

- **No new Go modules.** No `testify`/`mockery`/`gomock`; hand-rolled fakes (`fakeBackend` in `backend_test.go`) only.
- **Do not change existing tests.** Existing tests assign `m.status = "…"` directly and assert on `.status`; the zero-value-info design keeps them valid as-is.
- **Clearing policy unchanged:** any keypress still clears every notice (confirmed rule from #288). Do not make errors persist.
- Two kinds only: `statusInfo` (zero value) and `statusError`. No warn kind, no glyph prefix.
- `"ready"` stays the settled sentinel that `statusNotice` suppresses (`internal/nav/view.go:881`).
- Frame height must not change with a notice (#256/#258).
- Table-driven tests with `t.Run`; names `TestFunc_StateUnderTest_ExpectedBehavior`.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `golangci-lint run` clean, `go test -race ./...` green.

## Review Focus

- **A stale error kind leaking into the next notice** — after an error, a keypress that then sets an info notice (overview Enter) must render as info. Covered by the keypress row in Task 1's table and the overview-enter row.
- **Clean `execDoneMsg` after a failure** must reset the kind to info, not only the text. Covered in Task 1.
- **Colour assertions that cannot fail** — tests have no colour profile (`view_test.go:341`), so `stBad.Render(x) == stText.Render(x)`. Assert on `GetForeground()`, never on rendered ANSI. Task 2.
- **The picker's session `Attach` error** (`update.go:511`) is not in the issue's list but is a failure; it must be `statusError`. Task 1.
- **Frame height with an error notice** stays equal to the quiet frame. Task 2.

---

### Task 1: Status kind, helpers, and every assignment site

**Files:** `internal/nav/model.go`, `internal/nav/update.go`, `internal/nav/overview.go`, `internal/nav/status_kind_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces (in `internal/nav/model.go`):
  - `type statusKind int` with constants `statusInfo statusKind = iota` (zero value) and `statusError`.
  - `Model` field `statusKind statusKind`, declared next to `status string`.
  - `func (m *Model) setStatusError(text string)` — sets `status = text`, `statusKind = statusError`.
  - `func (m *Model) setStatusInfo(text string)` — sets `status = text`, `statusKind = statusInfo`.
  - `func (m *Model) clearStatus()` — sets `status = "ready"`, `statusKind = statusInfo`.

- [ ] **Step 1: Write the failing test** in `internal/nav/status_kind_test.go`

Table-driven `TestUpdate_StatusSites_SetMatchingKind`. Each row builds a model via `initialModel(Config{Backend: &fakeBackend{}})` (width 120, height 40, `repo = core.Repo{Name: "bridge", Path: "/r"}`), optionally pre-sets `m.status`/`m.statusKind`, sends one message, and asserts `statusKind` (and, for clears, `status == "ready"`):

| row | setup | message | want kind | want status |
|---|---|---|---|---|
| clone failed | — | `cloneDoneMsg{err: errors.New("x")}` | `statusError` | contains `"clone failed"` |
| worktree failed, no modal | `m.modal = nil` | `wtCreatedMsg{err: errors.New("x")}` | `statusError` | contains `"worktree create failed"` |
| exec error | `screen = screenDash` | `execDoneMsg{err: errors.New("x")}` | `statusError` | `"x"` |
| exec clean clears error | `status="boom"`, `statusKind=statusError`, `screen=screenDash` | `execDoneMsg{}` | `statusInfo` | `"ready"` |
| overview unavailable | — | `overviewErrMsg{err: errors.New("x")}` | `statusError` | contains `"overview unavailable"` |
| agents unavailable | — | `agentsErrMsg{err: errors.New("x")}` | `statusError` | contains `"agents unavailable"` |
| keypress clears error | `status="boom"`, `statusKind=statusError`, `screen=screenDash` | `tea.KeyMsg{Type: tea.KeyDown}` | `statusInfo` | `"ready"` |
| overview enter after error | `screen=screenOverview`, `ovFocus=ovRankedPane`, `overview = overview.Snapshot{Ranked: []overview.RankedItem{{URL: "https://example.test/1"}}}`, `status="boom"`, `statusKind=statusError` | `tea.KeyMsg{Type: tea.KeyEnter}` | `statusInfo` | `"https://example.test/1"` |

Add two direct helper tests in the same file:

```go
func TestLaunchIssue_SetsInfoKind(t *testing.T) {
	m := initialModel(Config{Backend: &fakeBackend{}})
	m.repo = core.Repo{Name: "bridge", Path: "/r"}
	m.statusKind = statusError
	out, _ := m.launchIssue(issueRow{number: 7, title: "t"})
	got := out.(Model)
	if got.statusKind != statusInfo || !strings.Contains(got.status, "creating worktree for #7") {
		t.Errorf("status=%q kind=%v, want info progress", got.status, got.statusKind)
	}
}
```

and `TestEnterDash_ClearsErrorKind`: pre-set `status="boom"`, `statusKind=statusError`, call `out, _ := m.enterDash(core.Repo{Name: "bridge", Path: "/r"})` (returns `tea.Model`; use `out.(Model)`), assert `status == "ready"` and `statusKind == statusInfo`.

The `launchPlan` error (`update.go:989`), the picker `Attach` error (`update.go:511`) and `"cloning …"` (`update.go:1087`) are covered by Step 3's mechanical replacement and the grep in Step 5; add a row for any of them only if an existing test fake makes it reachable in one call (`fakeBackend` in `backend_test.go` — check whether it can return an `Attach`/launch error).

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/nav -run 'StatusSites|LaunchIssue_SetsInfoKind|EnterDash_ClearsErrorKind'`
Expected: FAIL to compile — `statusKind`, `statusError`, `statusInfo` undefined.

- [ ] **Step 3: Implement the kind and helpers in `internal/nav/model.go`; replace every site**

Exported-style doc comments on the type and helpers. Replace bare assignments:

- `setStatusError`: `update.go:121` (`"clone failed: " + …`), `:130` (`"worktree create failed: " + …`), `:152` (`msg.err.Error()`), `:209` (`"overview unavailable: " + …`), `:223` (`"agents unavailable: " + …`), `:511` (`err.Error()`, picker `Attach`), `:989` (`err.Error()`, `launchRow`).
- `setStatusInfo`: `update.go:840` (`"creating worktree for #%d…"`), `:1087` (`"cloning " + row.label + "…"`), `overview.go:62` (`m.ovSelectedTarget()`).
- `clearStatus()`: `update.go:156`, `:236`, `:921`.
- `model.go:82` initial `status: "ready"` stays (zero kind is info).

Line numbers are as of commit `82851d5`; locate by the quoted text if they moved. Update the comment above the keypress clear (`update.go:~231-235`): replace `Severity-aware clearing is #287.` with a line saying the clear resets severity too and that keeping errors until acknowledged is not implemented (#287 added the severity only).

- [ ] **Step 4: Run to verify it passes**

Run: `go test -race ./internal/nav`
Expected: PASS (new and all existing tests).

- [ ] **Step 5: Verify no bare assignment remains**

Run: `grep -n 'm\.status = ' internal/nav/*.go | grep -v _test.go`
Expected: no output (only the helpers in `model.go` assign `m.status`, via the receiver).

- [ ] **Step 6: Commit**

```bash
git add internal/nav/model.go internal/nav/update.go internal/nav/overview.go internal/nav/status_kind_test.go
git commit -m "feat(nav): record a severity with every status notice (#287)"
```

---

### Task 2: Render error notices in `stBad`

**Files:** `internal/nav/view.go`, `internal/nav/status_kind_test.go`

**Interfaces:**
- Consumes: `statusKind`, `statusInfo`, `statusError` from Task 1.
- Produces: `func (m Model) statusStyle() lipgloss.Style` in `internal/nav/view.go` — `stBad` for `statusError`, `stText` otherwise.

- [ ] **Step 1: Write the failing test** (append to `internal/nav/status_kind_test.go`)

```go
func TestStatusStyle_ByKind_PicksForeground(t *testing.T) {
	if stBad.GetForeground() == stText.GetForeground() {
		t.Fatal("precondition: stBad and stText must differ")
	}
	for name, tc := range map[string]struct {
		kind statusKind
		want lipgloss.TerminalColor
	}{
		"error": {statusError, stBad.GetForeground()},
		"info":  {statusInfo, stText.GetForeground()},
	} {
		t.Run(name, func(t *testing.T) {
			m := initialModel(Config{})
			m.status, m.statusKind = "something", tc.kind
			if got := m.statusStyle().GetForeground(); got != tc.want {
				t.Errorf("foreground = %v, want %v", got, tc.want)
			}
		})
	}
}
```

Plus `TestViewDash_ErrorNotice_KeepsFrameHeight`: base model as in `TestViewDash_StatusNotice_DoesNotChangeFrameHeight` (`view_test.go:575`); `quiet.status = "ready"`; `noisy.setStatusError("herdr: tab create failed")`; assert `lipgloss.Height` equal and the notice text is in `lastLine(noisy.View())`.

Do **not** assert `View()` contains `stBad.Render(text)` — without a colour profile it equals `stText.Render(text)` and the test could not fail.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/nav -run 'StatusStyle|ErrorNotice_KeepsFrameHeight'`
Expected: FAIL to compile — `m.statusStyle` undefined.

- [ ] **Step 3: Implement `statusStyle()` and use it in `hintLine`**

In `hintLine` (`internal/nav/view.go:857`), replace `stText.Render(notice)` with `m.statusStyle().Render(notice)`. Extend `hintLine`'s doc comment by one sentence: errors render in `stBad`, info in `stText`.

- [ ] **Step 4: Run full checks**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: `gofmt` prints nothing; all clean and green.

- [ ] **Step 5: Commit**

```bash
git add internal/nav/view.go internal/nav/status_kind_test.go
git commit -m "feat(nav): render error notices in the error colour (#287)"
```
