package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/agents"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/herdr"
	"github.com/freaxnx01/bridge/internal/launcher"
)

// fakeBackend is a hand-rolled launcher.Backend: it hands back a prepared plan
// and records the slots it was asked to launch.
type fakeBackend struct {
	plan      launcher.Plan
	launchErr error
	live      []core.Session
	liveErr   error
	launched  []string // slots passed to Launch
	stalled   bool     // HostsAgent blocks until its context ends
	onLookup  func()   // called when HostsAgent starts
	liveCalls int      // number of live lookups, by Live or HostsAgent
}

func (f *fakeBackend) Launch(slot, dir string, spec agents.AgentSpec) (launcher.Plan, error) {
	f.launched = append(f.launched, slot)
	return f.plan, f.launchErr
}
func (f *fakeBackend) Attach(string) (launcher.Plan, error) { return f.plan, nil }
func (f *fakeBackend) Live() ([]core.Session, error) {
	f.liveCalls++
	return f.live, f.liveErr
}
func (f *fakeBackend) HostsAgent(ctx context.Context, slot string) (bool, error) {
	if f.onLookup != nil {
		f.onLookup()
	}
	if f.stalled {
		<-ctx.Done()
		return false, ctx.Err()
	}
	sessions, err := f.Live()
	for _, s := range sessions {
		if s.SlotID == slot {
			return true, err
		}
	}
	return false, err
}

var testSpec = agents.AgentSpec{Name: "claude", Bin: "claude"}

func TestLaunchViaBackend_RunPlanSucceeds_RunsThenEmitsCancel(t *testing.T) {
	ran := false
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { ran = true; return nil })}
	var out strings.Builder
	if err := launchViaBackend(context.Background(), &out, b, "bridge", "/r/bridge", testSpec); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Error("run plan was not executed")
	}
	if out.String() != "cancel\n" {
		t.Errorf("directive = %q, want %q", out.String(), "cancel\n")
	}
}

func TestLaunchViaBackend_RunPlanFails_ReturnsErrorAndEmitsNothing(t *testing.T) {
	boom := errors.New("herdr down")
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { return boom })}
	var out strings.Builder
	err := launchViaBackend(context.Background(), &out, b, "bridge", "/r/bridge", testSpec)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapping %v", err, boom)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q on failure; the shim must get no directive", out.String())
	}
}

func TestLaunchViaBackend_RunPlanCancelled_ReturnsErrorAndEmitsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := &fakeBackend{plan: launcher.RunPlan(func(ctx context.Context) error { return ctx.Err() })}
	var out strings.Builder
	err := launchViaBackend(ctx, &out, b, "bridge", "/r/bridge", testSpec)
	if !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Errorf("err = %v, out = %q; want context.Canceled and no directive", err, out.String())
	}
}

func TestLaunchViaBackend_ExecPlan_EmitsExec(t *testing.T) {
	t.Setenv("BRIDGE_NO_TERM_FALLBACK", "1")
	b := &fakeBackend{plan: launcher.ExecPlan([]string{"tmux", "attach", "-t", "bridge"})}
	var out strings.Builder
	if err := launchViaBackend(context.Background(), &out, b, "bridge", "/r/bridge", testSpec); err != nil {
		t.Fatal(err)
	}
	if out.String() != "exec:tmux attach -t bridge\n" {
		t.Errorf("directive = %q", out.String())
	}
}

func TestLaunchViaBackend_LaunchError_ReturnedAndNothingEmitted(t *testing.T) {
	bad := errors.New("herdr: empty dir")
	var out strings.Builder
	err := launchViaBackend(context.Background(), &out, &fakeBackend{launchErr: bad}, "bridge", "", testSpec)
	if !errors.Is(err, bad) || out.Len() != 0 {
		t.Errorf("err = %v, out = %q", err, out.String())
	}
}

func TestLaunchViaBackend_EmptyPlan_ReturnsError(t *testing.T) {
	var out strings.Builder
	if err := launchViaBackend(context.Background(), &out, &fakeBackend{}, "bridge", "/r", testSpec); err == nil || out.Len() != 0 {
		t.Errorf("err = %v, out = %q; want an error and no directive", err, out.String())
	}
}

func TestHerdrPickerLaunch_NoDefaultAgent_EmitsCDAndLaunchesNothing(t *testing.T) {
	t.Setenv("BRIDGE_DEFAULT_AGENT", "")
	b := &fakeBackend{}
	var out, notice strings.Builder
	if err := herdrPickerLaunch(&out, &notice, b, core.Repo{Name: "bridge", Path: "/r/bridge"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "cd:/r/bridge\n" || len(b.launched) != 0 {
		t.Errorf("out = %q, launched = %v", out.String(), b.launched)
	}
	if notice.Len() != 0 {
		t.Errorf("notice = %q; a plain cd blocks on nothing and must stay silent", notice.String())
	}
}

func TestHerdrPickerLaunch_DefaultAgent_LaunchesRepoSlotAndEmitsCancel(t *testing.T) {
	t.Setenv("BRIDGE_DEFAULT_AGENT", "claude")
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { return nil })}
	var out, notice strings.Builder
	if err := herdrPickerLaunch(&out, &notice, b, core.Repo{Name: "bridge", Path: "/r/bridge"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "cancel\n" || len(b.launched) != 1 || b.launched[0] != "bridge" {
		t.Errorf("out = %q, launched = %v", out.String(), b.launched)
	}
}

// The launch runs in this process and blocks the user's shell, so it must say
// so before it starts — and on the notice writer, not on stdout, which the
// shim eval()s as a directive.
func TestHerdrPickerLaunch_BlockingLaunch_AnnouncesItselfOnTheNoticeWriter(t *testing.T) {
	b := &fakeBackend{plan: launcher.RunPlan(func(context.Context) error { return nil })}
	var out, notice strings.Builder
	t.Setenv("BRIDGE_DEFAULT_AGENT", "claude")
	if err := herdrPickerLaunch(&out, &notice, b, core.Repo{Name: "bridge", Path: "/r/bridge"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice.String(), "bridge") || !strings.Contains(notice.String(), "claude") {
		t.Errorf("notice = %q, want it to name the slot and the agent", notice.String())
	}
	if out.String() != "cancel\n" {
		t.Errorf("directive = %q; the notice must not reach stdout", out.String())
	}
}

func TestSkipPreLaunchSync(t *testing.T) {
	tests := []struct {
		name      string
		noSync    bool
		env       string
		live      []core.Session
		want      bool
		wantCalls int
	}{
		{"flag set: no lookup", true, "", nil, true, 0},
		{"BRIDGE_NO_SYNC set: no lookup", false, "1", nil, true, 0},
		{"slot live", false, "", []core.Session{{SlotID: "bridge"}}, true, 1},
		{"slot not live", false, "", nil, false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("BRIDGE_NO_SYNC", tt.env)
			b := &fakeBackend{live: tt.live}
			if got := skipPreLaunchSync(context.Background(), io.Discard, b, "bridge", tt.noSync); got != tt.want {
				t.Errorf("skipPreLaunchSync = %v, want %v", got, tt.want)
			}
			if b.liveCalls != tt.wantCalls {
				t.Errorf("Live lookups = %d, want %d", b.liveCalls, tt.wantCalls)
			}
		})
	}
}

func TestBackendSlotLive(t *testing.T) {
	tests := []struct {
		name string
		b    *fakeBackend
		want bool
	}{
		{"slot live", &fakeBackend{live: []core.Session{{SlotID: "other"}, {SlotID: "bridge"}}}, true},
		{"slot not live", &fakeBackend{live: []core.Session{{SlotID: "other"}}}, false},
		{"nothing live", &fakeBackend{}, false},
		{"live lookup fails: assume live so the pull is skipped", &fakeBackend{liveErr: errors.New("down")}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := backendSlotLive(context.Background(), io.Discard, tt.b, "bridge"); got != tt.want {
				t.Errorf("backendSlotLive = %v, want %v", got, tt.want)
			}
		})
	}
}

// An agent in a worktree outside .worktrees/ runs under a directory that maps to
// another slot id, so only the tab label ties it to this slot. Launch focuses
// it; the pre-launch pull must see it too, or it changes the tree under it (#90).
func TestSkipPreLaunchSync_AgentKnownOnlyByTabLabel_SkipsThePull(t *testing.T) {
	t.Setenv("BRIDGE_NO_SYNC", "")
	client := &herdr.Client{Run: func(_ context.Context, args ...string) ([]byte, error) {
		const agent = `{"agent":"claude","agent_status":"idle","cwd":"/elsewhere/wt","pane_id":"w1:p1","tab_id":"w1:t1"}`
		switch args[0] {
		case "agent":
			return []byte(`{"result":{"agents":[` + agent + `]}}`), nil
		case "pane":
			return []byte(`{"result":{"panes":[` + agent + `]}}`), nil
		default:
			return []byte(`{"result":{"tabs":[{"tab_id":"w1:t1","label":"bridge-wt-foo"}]}}`), nil
		}
	}}
	if !skipPreLaunchSync(context.Background(), io.Discard, client, "bridge-wt-foo", false) {
		t.Error("the pull would run under the live agent that Launch is about to focus")
	}
}

// herdrTails are the two Herdr launch tails. Both ask the backend for a live
// agent before the pre-launch pull, so a stalled Herdr must not hang either.
var herdrTails = []struct {
	name string
	run  func(t *testing.T, out, notice io.Writer, b slotBackend) error
}{
	{"open", func(t *testing.T, out, notice io.Writer, b slotBackend) error {
		return herdrOpen(out, notice, b, launchTarget{Repo: core.Repo{Name: "bridge"}, Slot: "bridge", WorkDir: t.TempDir(), Spec: testSpec, AgentName: "claude"}, false)
	}},
	{"picker", func(t *testing.T, out, notice io.Writer, b slotBackend) error {
		return herdrPickerLaunch(out, notice, b, core.Repo{Name: "bridge", Path: t.TempDir()})
	}},
}

// stallEnv sets up a run in which the live lookup really happens, with limit as
// its bound.
func stallEnv(t *testing.T, limit time.Duration) {
	t.Helper()
	t.Setenv("BRIDGE_NO_SYNC", "")
	t.Setenv("BRIDGE_DEFAULT_AGENT", "claude")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	old := herdrLookupTimeout
	herdrLookupTimeout = limit
	t.Cleanup(func() { herdrLookupTimeout = old })
}

func TestHerdrLaunch_LookupStalls_SkipsThePullAndLaunches(t *testing.T) {
	for _, tt := range herdrTails {
		t.Run(tt.name, func(t *testing.T) {
			stallEnv(t, 20*time.Millisecond)
			var out, notice strings.Builder
			before := ""
			b := &fakeBackend{
				plan:     launcher.RunPlan(func(context.Context) error { return nil }),
				stalled:  true,
				onLookup: func() { before = notice.String() },
			}
			started := time.Now()
			if err := tt.run(t, &out, &notice, b); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(started); d > 5*time.Second {
				t.Errorf("took %v, want the lookup limit to end the wait", d)
			}
			if !strings.Contains(before, "bridge") || !strings.Contains(before, "claude") {
				t.Errorf("notice before the lookup = %q, want it to name slot and agent", before)
			}
			if !strings.Contains(notice.String(), "pre-launch pull skipped") {
				t.Errorf("notice = %q, want it to say the pull was skipped", notice.String())
			}
			if out.String() != "cancel\n" || len(b.launched) != 1 {
				t.Errorf("out = %q, launched = %v; want the launch to go ahead", out.String(), b.launched)
			}
		})
	}
}
