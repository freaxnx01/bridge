package nav

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/freaxnx01/bridge/internal/forge"
)

// authErr is the shape remote.Refresh returns for a rejected token: the
// target's label wrapping a *forge.AuthError.
func authErr() error {
	return fmt.Errorf("github/acme: %w", &forge.AuthError{
		Forge: "github", Host: "api.github.com", Status: 401, Message: "Bad credentials",
	})
}

func TestUpdate_RemoteAuth_SetAndCleared(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(m Model) Model
		msg      tea.Msg
		want     string // substring the notice must contain ("" = notice must be empty)
		wantEnd  string
		wantPart bool // remoteState must be loadPartial
	}{
		{
			name: "total failure names the owner",
			msg:  remoteErrMsg{err: authErr()},
			want: "github/acme",
		},
		{
			name:     "partial results still name the owner",
			msg:      remoteErrMsg{err: authErr(), rows: []repoRow{{label: "x"}}},
			want:     "github/acme",
			wantPart: true,
		},
		{
			name:    "several rejected tokens are counted",
			msg:     remoteErrMsg{err: errors.Join(authErr(), authErr())},
			want:    "github/acme",
			wantEnd: "(+1 more)",
		},
		{
			name: "a transport failure sets no notice",
			msg:  remoteErrMsg{err: errFake},
		},
		{
			name:  "a later success clears the notice",
			setup: func(m Model) Model { m.remoteAuth = "old"; return m },
			msg:   remoteMsg{},
		},
		{
			name: "r clears the notice",
			setup: func(m Model) Model {
				m.remoteAuth = "old"
				m.pickerFocus = focusList
				m.remoteRepos = []repoRow{{label: "a"}}
				return m
			},
			msg: tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")},
		},
		{
			name:  "ctrl+r clears the notice",
			setup: func(m Model) Model { m.remoteAuth = "old"; return m },
			msg:   tea.KeyMsg{Type: tea.KeyCtrlR},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := initialModel(Config{})
			if tc.setup != nil {
				m = tc.setup(m)
			}
			out, _ := m.Update(tc.msg)
			got := out.(Model)
			if tc.want == "" {
				if got.remoteAuth != "" {
					t.Fatalf("remoteAuth = %q, want empty", got.remoteAuth)
				}
				return
			}
			if !strings.Contains(got.remoteAuth, tc.want) {
				t.Errorf("remoteAuth = %q, want it to contain %q", got.remoteAuth, tc.want)
			}
			if tc.wantEnd != "" && !strings.HasSuffix(got.remoteAuth, tc.wantEnd) {
				t.Errorf("remoteAuth = %q, want suffix %q", got.remoteAuth, tc.wantEnd)
			}
			if tc.wantPart && got.remoteState != loadPartial {
				t.Errorf("remoteState = %d, want loadPartial", got.remoteState)
			}
		})
	}
}

func TestViewPicker_RemoteAuth_TitleNamesToken(t *testing.T) {
	tests := []struct {
		name    string
		msg     remoteErrMsg
		want    string
		notWant string
	}{
		{
			name:    "rejected token replaces the generic notice",
			msg:     remoteErrMsg{err: authErr()},
			want:    "token rejected",
			notWant: "remote unavailable",
		},
		{
			name: "transport failure keeps the generic notice",
			msg:  remoteErrMsg{err: errFake},
			want: "remote unavailable (cached rows shown)",
		},
		{
			name: "partial transport failure keeps its own notice",
			msg:  remoteErrMsg{err: errFake, rows: []repoRow{{label: "x"}}},
			want: "some remotes unavailable (partial results shown)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := initialModel(Config{})
			m.width, m.height = 120, 40
			out, _ := m.Update(tc.msg)
			view := out.(Model).View()
			if !strings.Contains(view, tc.want) {
				t.Errorf("view does not contain %q:\n%s", tc.want, view)
			}
			if tc.notWant != "" && strings.Contains(view, tc.notWant) {
				t.Errorf("view still contains %q:\n%s", tc.notWant, view)
			}
		})
	}
}

func TestViewPicker_RemoteAuth_LongNoticeKeepsFrameHeight(t *testing.T) {
	plain := initialModel(Config{})
	plain.width, plain.height = 120, 40
	plain.remoteState = loadErr

	noticed := plain
	noticed.remoteAuth = strings.Repeat("x", 300)

	want := strings.Count(plain.View(), "\n")
	if got := strings.Count(noticed.View(), "\n"); got != want {
		t.Errorf("frame height with a long notice = %d lines, want %d", got, want)
	}
}
