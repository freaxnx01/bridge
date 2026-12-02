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
