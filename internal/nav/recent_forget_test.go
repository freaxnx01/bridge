package nav

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// mruFake records the MRU writes nav asks for, so the key handlers can be
// driven without touching disk.
type mruFake struct {
	forgot  []string
	cleared int
	err     error
}

func (f *mruFake) forget(p string) error { f.forgot = append(f.forgot, p); return f.err }
func (f *mruFake) clear() error          { f.cleared++; return f.err }

func recentFocused(f *mruFake) Model {
	m := recentModel() // mruPaths /r/b, /r/a; labels github/public/b, github/public/a
	m.cfg.ForgetRecent, m.cfg.ClearRecent = f.forget, f.clear
	m.pickerFocus = focusRecent
	m.filter.Blur()
	return m
}

func runCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a cmd")
	}
	out, _ := m.Update(cmd())
	return out.(Model)
}

func TestFocusRecent_X_ForgetsSelected(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	m.recentSel = 1 // /r/a
	out, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	got := runCmd(t, out.(Model), cmd)
	if len(f.forgot) != 1 || f.forgot[0] != "/r/a" {
		t.Fatalf("ForgetRecent calls = %v, want [/r/a]", f.forgot)
	}
	if len(got.mruPaths) != 1 || got.mruPaths[0] != "/r/b" {
		t.Errorf("mruPaths = %v, want [/r/b]", got.mruPaths)
	}
	if got.recentSel != 0 || got.status != "forgot github/public/a" {
		t.Errorf("sel=%d status=%q", got.recentSel, got.status)
	}
}

func TestFocusRecent_Delete_ForgetsSelected(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyDelete})
	runCmd(t, m, cmd)
	if len(f.forgot) != 1 || f.forgot[0] != "/r/b" {
		t.Errorf("delete key: ForgetRecent calls = %v, want [/r/b]", f.forgot)
	}
}

func TestFocusRecent_ForgetLastRow_FocusesFilter(t *testing.T) {
	m := recentFocused(&mruFake{})
	m.mruPaths = []string{"/r/a"}
	out, _ := m.Update(recentForgottenMsg{path: "/r/a", label: "github/public/a"})
	if got := out.(Model); got.pickerFocus != focusFilter {
		t.Errorf("focus = %d, want focusFilter", got.pickerFocus)
	}
}

func TestFocusRecent_ForgetError_KeepsPaths(t *testing.T) {
	m := recentFocused(&mruFake{})
	out, _ := m.Update(recentForgottenMsg{path: "/r/b", label: "github/public/b", err: errors.New("ro fs")})
	got := out.(Model)
	if len(got.mruPaths) != 2 || got.status != "forget recent failed: ro fs" {
		t.Errorf("paths=%v status=%q", got.mruPaths, got.status)
	}
	if got.statusKind != statusError {
		t.Errorf("a write failure should read as an error, kind=%d", got.statusKind)
	}
}

func TestFocusRecent_ShiftX_Y_ClearsAll(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	out, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	if cmd != nil || !out.(Model).confirmClearRecent || f.cleared != 0 {
		t.Fatalf("X must only arm: armed=%v cleared=%d", out.(Model).confirmClearRecent, f.cleared)
	}
	out, cmd = out.(Model).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	got := runCmd(t, out.(Model), cmd)
	if f.cleared != 1 || got.mruPaths != nil || got.confirmClearRecent {
		t.Errorf("cleared=%d paths=%v armed=%v", f.cleared, got.mruPaths, got.confirmClearRecent)
	}
	if got.status != "recent list cleared" || got.pickerFocus != focusFilter {
		t.Errorf("status=%q focus=%d", got.status, got.pickerFocus)
	}
}

func TestFocusRecent_ShiftX_OtherKey_CancelsAndSwallows(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	out, cmd := out.(Model).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	got := out.(Model)
	if cmd != nil || got.confirmClearRecent || f.cleared != 0 || got.pickerFocus != focusRecent {
		t.Errorf("cancel: cmd=%v armed=%v cleared=%d focus=%d", cmd != nil, got.confirmClearRecent, f.cleared, got.pickerFocus)
	}
}

func TestFocusRecent_ShiftX_Esc_CancelsWithoutMovingCursor(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	m.recentSel = 1
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	out, cmd := out.(Model).Update(tea.KeyMsg{Type: tea.KeyEsc})
	got := out.(Model)
	if cmd != nil || got.confirmClearRecent || got.recentSel != 1 {
		t.Errorf("esc cancel: cmd=%v armed=%v sel=%d", cmd != nil, got.confirmClearRecent, got.recentSel)
	}
}

func TestClearRecentError_KeepsPaths(t *testing.T) {
	m := recentFocused(&mruFake{})
	out, _ := m.Update(recentClearedMsg{err: errors.New("ro fs")})
	got := out.(Model)
	if len(got.mruPaths) != 2 || got.status != "clear recent failed: ro fs" {
		t.Errorf("paths=%v status=%q", got.mruPaths, got.status)
	}
	if got.statusKind != statusError {
		t.Errorf("a write failure should read as an error, kind=%d", got.statusKind)
	}
}

func TestFocusRecent_NilFuncs_NoOp(t *testing.T) {
	m := recentModel()
	m.pickerFocus = focusRecent
	m.filter.Blur()
	for _, r := range []rune{'x', 'X'} {
		out, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if cmd != nil || out.(Model).confirmClearRecent {
			t.Errorf("%c with nil funcs must be a no-op", r)
		}
	}
}

func TestViewPicker_RecentHints(t *testing.T) {
	m := recentFocused(&mruFake{})
	m.width, m.height = 200, 40
	if !strings.Contains(stripANSI(m.viewPicker()), "x forget · X clear all") {
		t.Error("Recent focus should advertise x/X")
	}
	m.pickerFocus = focusFilter
	if strings.Contains(stripANSI(m.viewPicker()), "x forget") {
		t.Error("x/X hint must only show in Recent focus")
	}
	m.pickerFocus = focusRecent
	m.confirmClearRecent = true
	if !strings.Contains(stripANSI(m.viewPicker()), "clear all recent repos? y confirm · any other key cancels") {
		t.Error("armed state should show the confirm prompt")
	}
}

func TestFocusRecent_ShiftX_QuestionMark_CancelsWithoutLegend(t *testing.T) {
	f := &mruFake{}
	m := recentFocused(f)
	out, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	out, cmd := out.(Model).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	got := out.(Model)
	if cmd != nil || got.confirmClearRecent || got.showLegend || f.cleared != 0 {
		t.Errorf("? cancel: cmd=%v armed=%v legend=%v cleared=%d", cmd != nil, got.confirmClearRecent, got.showLegend, f.cleared)
	}
}

func TestViewPicker_ArmedPrompt_NotHiddenByNotice(t *testing.T) {
	m := recentFocused(&mruFake{})
	m.width, m.height = 200, 40
	m.confirmClearRecent = true
	m.status, m.statusKind = "agents failed: boom", statusError
	if !strings.Contains(stripANSI(m.viewPicker()), "clear all recent repos? y confirm") {
		t.Error("a late notice must not hide the prompt that y still answers")
	}
}

func TestForgetLastRow_WhileArmed_Disarms(t *testing.T) {
	m := recentFocused(&mruFake{})
	m.mruPaths = []string{"/r/a"}
	m.confirmClearRecent = true
	out, _ := m.Update(recentForgottenMsg{path: "/r/a", label: "github/public/a"})
	if out.(Model).confirmClearRecent {
		t.Error("prompt must not stay armed once Recent is empty")
	}
}
