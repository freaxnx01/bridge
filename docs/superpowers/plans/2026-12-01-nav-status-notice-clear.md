# Nav status notice clears on keypress Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Any keypress in the nav TUI clears `Model.status` back to `"ready"`, restoring the footer hints, without changing the frame height.

**Architecture:** One assignment in the `tea.KeyMsg` case of `Model.Update` (`internal/nav/update.go`), before screen routing. `statusNotice` already renders nothing for `"ready"`. Notices a keypress sets itself are set by the handler after the clear and survive until the next key.

**Tech Stack:** Go, Bubble Tea (`tea.KeyMsg`), tests drive `Model.Update` directly (package `nav`).

**Spec:** [`docs/superpowers/specs/2026-12-01-nav-status-notice-clear-design.md`](../specs/2026-12-01-nav-status-notice-clear-design.md)

## Global Constraints

- Use Test-Driven Development for every task: write a failing test first, watch it fail, implement minimally to pass, verify green.
- Do not implement severity (#287) or time-based expiry.
- Keep the frame-height invariant (#256/#258): do not touch `hintLine`, `statusNotice` or footer budgeting.
- Tests drive `Model.Update` / `View` directly (or via `newSession`); never launch the TUI in the foreground.
- Clear only on `tea.KeyMsg`; async messages and `tea.WindowSizeMsg` must not clear.
- The keypress that clears is not swallowed; it still runs its normal handler.
- Run tests with `go test ./internal/nav/...`, then `go test ./...` and `go vet ./...`.

## Files

- Create: `internal/nav/status_clear_test.go`
- Modify: `internal/nav/update.go` (the `case tea.KeyMsg:` block, ~line 227)

### Task 1: Clear the notice on every keypress

**Files:**
- Create: `internal/nav/status_clear_test.go`
- Modify: `internal/nav/update.go`

- [ ] **Step 1: Write the failing tests**

Create `internal/nav/status_clear_test.go`:

```go
package nav

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/overview"
)

func noticeModel(sc screen) Model {
	m := initialModel(Config{})
	m.width, m.height = 120, 40
	m.screen = sc
	m.repo = core.Repo{Name: "bridge", Path: "/r"}
	m.status = "herdr: pane never became available after 5 attempts"
	return m
}

func TestStatusClear_KeyClearsNoticeOnPicker(t *testing.T) {
	m := noticeModel(screenPicker)
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := out.(Model).status; got != "ready" {
		t.Errorf("status = %q, want it cleared to ready by a selection move", got)
	}
}

func TestStatusClear_EscAndSelectionMoveClearOnDash(t *testing.T) {
	for name, k := range map[string]tea.KeyMsg{
		"esc":  {Type: tea.KeyEsc},
		"down": {Type: tea.KeyDown},
		"j":    {Type: tea.KeyRunes, Runes: []rune("j")},
	} {
		t.Run(name, func(t *testing.T) {
			out, _ := noticeModel(screenDash).Update(k)
			if got := out.(Model).status; got != "ready" {
				t.Errorf("status = %q, want ready after %s", got, name)
			}
		})
	}
}

func TestStatusClear_RestoresHintLine(t *testing.T) {
	m := noticeModel(screenDash)
	if strings.Contains(m.View(), "attach/launch") {
		t.Fatal("precondition: the notice should have displaced the hints")
	}
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !strings.Contains(out.(Model).View(), "attach/launch") {
		t.Error("hint line must be back after the clearing keypress")
	}
}

func TestStatusClear_KeepsFrameHeight(t *testing.T) {
	m := noticeModel(screenDash)
	before := lipgloss.Height(m.View())
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if after := lipgloss.Height(out.(Model).View()); after != before {
		t.Errorf("frame height %d -> %d on clear; must stay fixed (#256/#258)", before, after)
	}
}

func TestStatusClear_OverviewEscClears(t *testing.T) {
	out, _ := noticeModel(screenOverview).Update(tea.KeyMsg{Type: tea.KeyEsc})
	got := out.(Model)
	if got.status != "ready" || got.screen != screenPicker {
		t.Errorf("status=%q screen=%d, want ready and picker (key must not be swallowed)", got.status, got.screen)
	}
}

// A notice the keypress itself produces must survive the clear.
func TestStatusClear_NoticeSetByTheKeySurvives(t *testing.T) {
	m := noticeModel(screenOverview)
	m.ovFocus = ovRankedPane
	m.overview = overview.Snapshot{Ranked: []overview.RankedItem{{URL: "https://example.test/1"}}}
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := out.(Model).status; got != "https://example.test/1" {
		t.Errorf("status = %q, want the target set by enter, not cleared", got)
	}
	out2, _ := out.(Model).Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := out2.(Model).status; got != "ready" {
		t.Errorf("status = %q, want the next key to clear it", got)
	}
}

func TestStatusClear_NonKeyMessagesDoNotClear(t *testing.T) {
	m := noticeModel(screenDash)
	out, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if got := out.(Model).status; got != m.status {
		t.Errorf("status = %q, want it untouched by a resize", got)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/nav/ -run TestStatusClear -v`
Expected: FAIL (status stays the herdr message after a key). Fix any compile error in the test first; the failure must be the behaviour, not a compile error.

- [ ] **Step 3: Implement**

In `internal/nav/update.go`, in `case tea.KeyMsg:` right after the `DebugKeys` block and before `if m.screen == screenOverview`, add:

```go
		// A notice is seen once: any keypress gives the hint line back, esc and
		// selection moves included. This runs before the handlers so a notice the
		// key itself produces (overview enter, "cloning …", a launch error) is set
		// afterwards and survives until the next key. The key is not swallowed.
		// Severity-aware clearing is #287.
		m.status = "ready"
```

- [ ] **Step 4: Verify green**

Run: `go test ./internal/nav/... && go vet ./internal/nav/...`
Expected: PASS, including the existing view/backend/flow/golden tests. If an existing test sets `m.status`, sends a key and expects the notice to persist, it encodes the old behaviour: update it to the new rule with a comment; do not weaken other tests.

- [ ] **Step 5: Full suite and commit**

Run: `go test ./... && go vet ./...`

```bash
git add internal/nav/update.go internal/nav/status_clear_test.go
git commit -m "fix(nav): clear the footer status notice on the next keypress (#288)"
```
