//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeHerdr writes an executable stand-in for the herdr CLI and returns its
// path plus the path of the log it appends every invocation's argv to. It
// answers the four subcommands a launch makes with the real CLI's JSON
// envelopes; agentListJSON decides whether the slot already has a live agent.
func fakeHerdr(t *testing.T, agentListJSON string) (binPath, logPath string) {
	t.Helper()
	dir := t.TempDir()
	binPath = filepath.Join(dir, "herdr")
	logPath = filepath.Join(dir, "herdr.log")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
case "$1 $2" in
  "agent list") printf '%%s\n' %q ;;
  "tab list") printf '%%s\n' '{"result":{"tabs":[]}}' ;;
  "tab create") printf '%%s\n' '{"result":{"root_pane":{"pane_id":"w1:p9","tab_id":"w1:t9"},"tab":{"tab_id":"w1:t9","label":"bridge"}}}' ;;
  *) printf '%%s\n' '{"result":{}}' ;;
esac
`, logPath, agentListJSON)
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binPath, logPath
}

// herdrOpenCmd is `bridge __preflight open bridge --agent claude` with the
// environment of a Herdr pane, driving the fake herdr at bin. extra entries win
// over the defaults, since later env entries take precedence.
func herdrOpenCmd(t *testing.T, bin string, extra ...string) *exec.Cmd {
	t.Helper()
	cmd := bridgeCmd("__preflight", "open", "bridge", "--agent", "claude")
	// TMUX is cleared so each test opts into it deliberately.
	cmd.Env = append(append(envWithout("TMUX"),
		"BRIDGE_REPOS_ROOT="+writeFakeRepos(t),
		"XDG_CACHE_HOME="+t.TempDir(),
		"BRIDGE_NO_TERM_FALLBACK=1",
		"HERDR_ENV=1",
		"HERDR_BIN_PATH="+bin,
	), extra...)
	return cmd
}

// herdrPickerCmd is a picker entry point — `bridge __preflight` with no args,
// or with `-r` for the local+remote picker — in a Herdr pane, with the picker
// answered by BRIDGE_PICKER_FIXTURE and claude as the configured default agent.
// extra entries win over the defaults.
func herdrPickerCmd(t *testing.T, bin string, args []string, extra ...string) *exec.Cmd {
	t.Helper()
	cmd := bridgeCmd(append([]string{"__preflight"}, args...)...)
	cmd.Env = append(append(envWithout("TMUX", "BRIDGE_DEFAULT_AGENT", "BRIDGE_DEFAULT_AGENT_ARGS"),
		"BRIDGE_REPOS_ROOT="+writeFakeRepos(t),
		"XDG_CACHE_HOME="+t.TempDir(),
		"BRIDGE_NO_TERM_FALLBACK=1",
		"BRIDGE_PICKER_FIXTURE=bridge",
		"BRIDGE_DEFAULT_AGENT=claude",
		"HERDR_ENV=1",
		"HERDR_BIN_PATH="+bin,
	), extra...)
	return cmd
}

// pickerEntryPoints are the two argv shapes that open a picker: the bare
// preflight and the local+remote one. Both must route the selection the same
// way, so every picker test below runs over both.
var pickerEntryPoints = []struct {
	name string
	args []string
}{
	{"local picker", nil},
	{"remote picker", []string{"-r"}},
}

func TestPreflightPickerUnderHerdr_Selection_LaunchesIntoAHerdrTab(t *testing.T) {
	for _, tt := range pickerEntryPoints {
		t.Run(tt.name, func(t *testing.T) {
			bin, logPath := fakeHerdr(t, `{"result":{"agents":[]}}`)
			out, err := herdrPickerCmd(t, bin, tt.args).Output()
			if err != nil {
				t.Fatalf("run: %v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != "cancel" {
				t.Errorf("directive = %q, want cancel", got)
			}
			lines := herdrLog(t, logPath)
			if !logHasPrefix(lines, "tab create") {
				t.Errorf("no tab create in %v", lines)
			}
			started := false
			for _, l := range lines {
				if strings.HasPrefix(l, "agent start") && strings.Contains(l, "--kind claude") {
					started = true
				}
			}
			if !started {
				t.Errorf("no `agent start … --kind claude` in %v", lines)
			}
		})
	}
}

func TestPreflightPickerUnderHerdr_LauncherTmuxOptOut_EmitsTmuxExec(t *testing.T) {
	for _, tt := range pickerEntryPoints {
		t.Run(tt.name, func(t *testing.T) {
			bin, logPath := fakeHerdr(t, `{"result":{"agents":[]}}`)
			out, err := herdrPickerCmd(t, bin, tt.args, "BRIDGE_LAUNCHER=tmux").Output()
			if err != nil {
				t.Fatalf("run: %v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); !strings.HasPrefix(got, "exec:tmux new-session -A -s ") {
				t.Errorf("directive = %q, want the tmux exec directive", got)
			}
			if _, err := os.Stat(logPath); err == nil {
				t.Errorf("herdr was invoked despite BRIDGE_LAUNCHER=tmux: %v", herdrLog(t, logPath))
			}
		})
	}
}

// herdrLog reads the fake CLI's argv log as lines.
func herdrLog(t *testing.T, path string) []string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read herdr log: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(body)), "\n")
}

// logHasPrefix reports whether any logged invocation starts with prefix.
func logHasPrefix(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func TestPreflightOpenUnderHerdr_NoLiveAgent_CreatesTabStartsAgentEmitsCancel(t *testing.T) {
	bin, logPath := fakeHerdr(t, `{"result":{"agents":[]}}`)
	out, err := herdrOpenCmd(t, bin).Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "cancel" {
		t.Errorf("directive = %q, want cancel", got)
	}
	lines := herdrLog(t, logPath)
	if !logHasPrefix(lines, "tab create") {
		t.Errorf("no tab create in %v", lines)
	}
	started := false
	for _, l := range lines {
		if strings.HasPrefix(l, "agent start") && strings.Contains(l, "--kind claude") {
			started = true
		}
	}
	if !started {
		t.Errorf("no `agent start … --kind claude` in %v", lines)
	}
	if !logHasPrefix(lines, "tab focus w1:t9") {
		t.Errorf("new tab was not focused: %v", lines)
	}
}

func TestPreflightOpenUnderHerdr_LiveAgentForSlot_FocusesWithoutNewTab(t *testing.T) {
	root := writeFakeRepos(t)
	cwd := filepath.Join(root, "github/freaxnx01/public/bridge")
	bin, logPath := fakeHerdr(t, fmt.Sprintf(
		`{"result":{"agents":[{"agent":"claude","agent_status":"idle","cwd":%q,"pane_id":"w1:p1","tab_id":"w1:t1"}]}}`, cwd))
	cmd := herdrOpenCmd(t, bin, "BRIDGE_REPOS_ROOT="+root)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "cancel" {
		t.Errorf("directive = %q, want cancel", got)
	}
	lines := herdrLog(t, logPath)
	if !logHasPrefix(lines, "agent focus w1:p1") {
		t.Errorf("live agent was not focused: %v", lines)
	}
	if logHasPrefix(lines, "tab create") {
		t.Errorf("a duplicate tab was created for a live slot: %v", lines)
	}
}

func TestPreflightOpenUnderHerdr_HerdrFails_ExitsNonZeroWithoutTmux(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "herdr")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := herdrOpenCmd(t, bin).Output()
	if err == nil {
		t.Fatalf("want a non-zero exit, got stdout %q", out)
	}
	assertNoLaunchDirective(t, string(out))
}

func TestPreflightOpenUnderHerdr_HerdrBinaryMissing_ExitsNonZeroWithoutTmux(t *testing.T) {
	out, err := herdrOpenCmd(t, filepath.Join(t.TempDir(), "nope")).Output()
	if err == nil {
		t.Fatalf("want a non-zero exit, got stdout %q", out)
	}
	assertNoLaunchDirective(t, string(out))
}

// assertNoLaunchDirective fails if a failed Herdr launch still told the shim to
// do something — the silent tmux fallback this path exists to prevent.
func assertNoLaunchDirective(t *testing.T, stdout string) {
	t.Helper()
	for _, bad := range []string{"exec:", "cancel"} {
		if strings.Contains(stdout, bad) {
			t.Errorf("stdout = %q, want no %q directive after a Herdr failure", stdout, bad)
		}
	}
}

func TestPreflightOpenUnderHerdr_InsideTmuxToo_HerdrWins(t *testing.T) {
	bin, _ := fakeHerdr(t, `{"result":{"agents":[]}}`)
	out, err := herdrOpenCmd(t, bin, "TMUX=/tmp/tmux-1000/default,1,0").Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	got := strings.TrimSpace(string(out))
	if got != "cancel" {
		t.Errorf("directive = %q, want cancel", got)
	}
	if strings.Contains(got, "switch-client") {
		t.Errorf("$TMUX sent the launch down the tmux nested branch: %q", got)
	}
}

func TestPreflightOpenUnderHerdr_LauncherTmuxOptOut_EmitsTmuxExec(t *testing.T) {
	bin, logPath := fakeHerdr(t, `{"result":{"agents":[]}}`)
	out, err := herdrOpenCmd(t, bin, "BRIDGE_LAUNCHER=tmux").Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); !strings.HasPrefix(got, "exec:tmux new-session -A -s ") {
		t.Errorf("directive = %q, want the tmux exec directive", got)
	}
	if _, err := os.Stat(logPath); err == nil {
		t.Errorf("herdr was invoked despite BRIDGE_LAUNCHER=tmux: %v", herdrLog(t, logPath))
	}
}

// The most natural relaunch: the agent exited, its tab is still open, and the
// user types `bridge <repo>` in that tab's own shell. That pane is running this
// very command, so the agent needs a tab of its own.
func TestPreflightOpenUnderHerdr_CalledFromTheSlotsOwnStaleTab_StartsTheAgentInANewTab(t *testing.T) {
	root := writeFakeRepos(t)
	dir := t.TempDir()
	bin, logPath := filepath.Join(dir, "herdr"), filepath.Join(dir, "herdr.log")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
case "$1 $2" in
  "agent list") printf '%%s\n' '{"result":{"agents":[]}}' ;;
  "tab list") printf '%%s\n' '{"result":{"tabs":[{"tab_id":"w1:t1","label":"bridge"}]}}' ;;
  "pane list") printf '%%s\n' '{"result":{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","cwd":"%s"}]}}' ;;
  "tab create") printf '%%s\n' '{"result":{"root_pane":{"pane_id":"w1:p9","tab_id":"w1:t9"},"tab":{"tab_id":"w1:t9","label":"bridge"}}}' ;;
  *) printf '%%s\n' '{"result":{}}' ;;
esac
`, logPath, filepath.Join(root, "github/freaxnx01/public/bridge"))
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := herdrOpenCmd(t, bin, "BRIDGE_REPOS_ROOT="+root, "HERDR_PANE_ID=w1:p1").Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "cancel" {
		t.Errorf("directive = %q, want cancel", got)
	}
	lines := herdrLog(t, logPath)
	started := false
	for _, l := range lines {
		if strings.HasPrefix(l, "agent start") {
			started = strings.Contains(l, "--pane w1:p9")
		}
	}
	if !started {
		t.Errorf("the agent was not started in the new tab's pane w1:p9: %v", lines)
	}
}

func TestHerdrLaunch_InterruptedDuringLookup_StopsWithoutLaunching(t *testing.T) {
	for _, tt := range herdrTails {
		t.Run(tt.name, func(t *testing.T) {
			stallEnv(t, 5*time.Second)
			b := &fakeBackend{stalled: true, onLookup: func() { _ = syscall.Kill(syscall.Getpid(), syscall.SIGINT) }}
			var out strings.Builder
			err := tt.run(t, &out, io.Discard, b)
			if !errors.Is(err, context.Canceled) || out.Len() != 0 || len(b.launched) != 0 {
				t.Errorf("err = %v, out = %q, launched = %v; want a cancelled run and nothing else", err, out.String(), b.launched)
			}
		})
	}
}
