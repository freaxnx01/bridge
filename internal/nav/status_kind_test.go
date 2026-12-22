package nav

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/overview"
)

// TestUpdate_StatusSites_SetMatchingKind pins the severity every notice site
// records: a failure is statusError so the footer can read as a failure, and
// progress is statusInfo. Clears reset both text and kind, so an earlier error
// never colours the next info notice.
func TestUpdate_StatusSites_SetMatchingKind(t *testing.T) {
	boom := errors.New("x")

	tests := map[string]struct {
		setup      func(m *Model)
		msg        tea.Msg
		wantKind   statusKind
		wantStatus string // exact match
		wantSubstr string // substring match
	}{
		"clone failed": {
			msg:        cloneDoneMsg{err: boom},
			wantKind:   statusError,
			wantSubstr: "clone failed",
		},
		"worktree create failed without modal": {
			setup:      func(m *Model) { m.modal = nil },
			msg:        wtCreatedMsg{err: boom},
			wantKind:   statusError,
			wantSubstr: "worktree create failed",
		},
		"exec error": {
			setup:      func(m *Model) { m.screen = screenDash },
			msg:        execDoneMsg{err: boom},
			wantKind:   statusError,
			wantStatus: "x",
		},
		"clean exec clears an earlier error": {
			setup: func(m *Model) {
				m.screen = screenDash
				m.status, m.statusKind = "boom", statusError
			},
			msg:        execDoneMsg{},
			wantKind:   statusInfo,
			wantStatus: "ready",
		},
		"overview unavailable": {
			msg:        overviewErrMsg{err: boom},
			wantKind:   statusError,
			wantSubstr: "overview unavailable",
		},
		"agents unavailable": {
			msg:        agentsErrMsg{err: boom},
			wantKind:   statusError,
			wantSubstr: "agents unavailable",
		},
		"picker attach failure": {
			setup: func(m *Model) {
				m.screen = screenPicker
				m.pickerFocus = focusSessions
				m.sessions = []sessionRow{{slotID: "bridge"}}
				m.cfg.Backend = &fakeBackend{err: boom}
			},
			msg:        tea.KeyMsg{Type: tea.KeyEnter},
			wantKind:   statusError,
			wantStatus: "x",
		},
		"keypress clears an error": {
			setup: func(m *Model) {
				m.screen = screenDash
				m.status, m.statusKind = "boom", statusError
			},
			msg:        tea.KeyMsg{Type: tea.KeyDown},
			wantKind:   statusInfo,
			wantStatus: "ready",
		},
		"overview enter after an error": {
			setup: func(m *Model) {
				m.screen = screenOverview
				m.ovFocus = ovRankedPane
				m.overview = overview.Snapshot{
					Ranked: []overview.RankedItem{{URL: "https://example.test/1"}},
				}
				m.status, m.statusKind = "boom", statusError
			},
			msg:        tea.KeyMsg{Type: tea.KeyEnter},
			wantKind:   statusInfo,
			wantStatus: "https://example.test/1",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m := initialModel(Config{Backend: &fakeBackend{}})
			m.width, m.height = 120, 40
			m.repo = core.Repo{Name: "bridge", Path: "/r"}
			if tc.setup != nil {
				tc.setup(&m)
			}

			out, _ := m.Update(tc.msg)
			got := out.(Model)

			if got.statusKind != tc.wantKind {
				t.Errorf("statusKind = %v, want %v (status %q)", got.statusKind, tc.wantKind, got.status)
			}
			if tc.wantStatus != "" && got.status != tc.wantStatus {
				t.Errorf("status = %q, want %q", got.status, tc.wantStatus)
			}
			if tc.wantSubstr != "" && !strings.Contains(got.status, tc.wantSubstr) {
				t.Errorf("status = %q, want it to contain %q", got.status, tc.wantSubstr)
			}
		})
	}
}

// TestLaunchIssue_SetsInfoKind covers the progress notice on a path Update
// cannot reach in one message: an earlier error must not tint it.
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

// TestEnterDash_ClearsErrorKind: entering a dashboard settles the footer, so it
// must drop the severity along with the text.
func TestEnterDash_ClearsErrorKind(t *testing.T) {
	m := initialModel(Config{Backend: &fakeBackend{}})
	m.status, m.statusKind = "boom", statusError
	out, _ := m.enterDash(core.Repo{Name: "bridge", Path: "/r"})
	got := out.(Model)
	if got.status != "ready" || got.statusKind != statusInfo {
		t.Errorf("status=%q kind=%v, want %q/info", got.status, got.statusKind, "ready")
	}
}

// TestStatusStyle_ByKind_PicksForeground: the footer reads an error as an
// error. Tests run without a colour profile, so stBad.Render(x) equals
// stText.Render(x) — asserting on rendered ANSI could not fail. Assert on the
// style's foreground instead.
func TestStatusStyle_ByKind_PicksForeground(t *testing.T) {
	if stBad.GetForeground() == stText.GetForeground() {
		t.Fatal("precondition: stBad and stText must differ")
	}
	tests := map[string]struct {
		kind statusKind
		want lipgloss.TerminalColor
	}{
		"error": {statusError, stBad.GetForeground()},
		"info":  {statusInfo, stText.GetForeground()},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			m := initialModel(Config{})
			m.status, m.statusKind = "something", tc.kind
			if got := m.statusStyle().GetForeground(); got != tc.want {
				t.Errorf("foreground = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestViewDash_ErrorNotice_KeepsFrameHeight: colouring a notice must not cost a
// row — the frame stays as tall as the quiet one (#256/#258).
func TestViewDash_ErrorNotice_KeepsFrameHeight(t *testing.T) {
	base := initialModel(Config{})
	base.width, base.height = 120, 40
	base.screen = screenDash
	base.repo = core.Repo{Name: "bridge", Path: "/r"}

	quiet := base
	quiet.status = "ready"
	noisy := base
	noisy.setStatusError("herdr: tab create failed")

	qv, nv := quiet.View(), noisy.View()
	if h1, h2 := lipgloss.Height(qv), lipgloss.Height(nv); h1 != h2 {
		t.Errorf("frame height changed with an error notice: %d -> %d", h1, h2)
	}
	if got := lastLine(nv); !strings.Contains(got, "herdr: tab create failed") {
		t.Errorf("footer = %q, want it to show the error notice", got)
	}
}
