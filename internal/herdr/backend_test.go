package herdr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/agents"
	"github.com/freaxnx01/bridge/internal/launcher"
)

func TestLive_TwoAgents_ReturnsSessionsKeyedBySlotID(t *testing.T) {
	run, _ := fixtureRunner(t, "agent_list.json")
	got, err := (&Client{Run: run, Workspace: "w3"}).Live()
	if err != nil {
		t.Fatalf("Live: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].SlotID != "bridge" {
		t.Errorf("SlotID = %q, want bridge", got[0].SlotID)
	}
	if got[1].SlotID != "bridge-wt-foo" {
		t.Errorf("SlotID = %q, want bridge-wt-foo", got[1].SlotID)
	}
	if got[0].State != "working" || got[1].State != "blocked" {
		t.Errorf("states = %q/%q, want working/blocked", got[0].State, got[1].State)
	}
	if !got[0].LastActivity.IsZero() {
		t.Error("Herdr reports no timestamps, so LastActivity must stay zero")
	}
}

func TestLive_PaneWithoutAnAgent_IsSkipped(t *testing.T) {
	run, _ := fixtureRunner(t, "agent_list_with_bare_pane.json")
	got, err := (&Client{Run: run}).Live()
	if err != nil {
		t.Fatalf("Live: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1 — an entry with no agent field is not a session", len(got))
	}
	if got[0].SlotID != "bridge" {
		t.Errorf("SlotID = %q", got[0].SlotID)
	}
}

func TestLive_NoAgents_ReturnsEmpty(t *testing.T) {
	run, _ := fixtureRunner(t, "agent_list_empty.json")
	got, err := (&Client{Run: run}).Live()
	if err != nil {
		t.Fatalf("Live: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestLive_UnmappablePath_IsSkipped(t *testing.T) {
	run := func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"id":"x","result":{"agents":[{"agent":"claude","agent_status":"idle","cwd":"/","pane_id":"w3:p1","tab_id":"w3:t1"}],"type":"agent_list"}}`), nil
	}
	got, err := (&Client{Run: run}).Live()
	if err != nil {
		t.Fatalf("Live: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0 — a cwd with no slot id is not a session", len(got))
	}
}

// An agent occupies a PANE. Resolving a slot only as far as its tab means
// `tab focus` is a no-op whenever that tab is already the focused one — the
// case when nav runs in a second pane of the agent's own tab — so Enter on the
// row moves nothing and reports nothing. `agent focus <pane>` lands the user on
// the agent itself.
func TestAttach_LiveSlot_ReturnsARunPlanThatFocusesTheAgentsPane(t *testing.T) {
	body, _ := fixtureRunner(t, "agent_list.json")
	var calls [][]string
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		if len(args) >= 2 && args[0] == "agent" && args[1] == "list" {
			return body(ctx, args...)
		}
		return []byte(`{"id":"cli:agent:focus","result":{"type":"ok"}}`), nil
	}
	plan, err := (&Client{Run: run, Workspace: "w3"}).Attach("bridge-wt-foo")
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if plan.Argv() != nil {
		t.Error("a Herdr attach must be a run plan, never an exec plan — nav must not be replaced")
	}
	fn := plan.Run()
	if fn == nil {
		t.Fatal("Attach returned a plan with no Run func")
	}
	if err := fn(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	// agent_list.json puts bridge-wt-foo's agent in pane w3:p4 of tab w3:t2.
	if got := strings.Join(calls[len(calls)-1], " "); got != "agent focus w3:p4" {
		t.Errorf("argv = %q, want %q", got, "agent focus w3:p4")
	}
}

// scriptedRunner replays a response per subcommand and records argv. Keys are
// "<group> <sub>", e.g. "tab create". A key listed in failures fails that many
// times (returning failBody with exit 1) before its normal response, which is
// how the pane-readiness retry is exercised without any real timing.
type scriptedRunner struct {
	mu        sync.Mutex
	responses map[string][]byte
	failures  map[string]int
	failBody  map[string][]byte
	attempts  map[string]int
	calls     [][]string
	// live models the server's own state: agents that `agent start` created.
	// A later `agent list` must see them, or a second launch of the same slot
	// looks unlaunched and the test passes only when goroutines happen to race.
	live    []string    // cwd of each started agent
	tabs    [][2]string // {tab_id, label} of each created tab
	lastCwd string      // --cwd of the most recent `tab create`
}

// newScriptedRunner builds a runner from testdata files, keyed by subcommand.
func newScriptedRunner(t *testing.T, fixtures map[string]string) *scriptedRunner {
	t.Helper()
	responses := map[string][]byte{}
	for key, file := range fixtures {
		b, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatalf("read fixture %s: %v", file, err)
		}
		responses[key] = b
	}
	return &scriptedRunner{
		responses: responses,
		failures:  map[string]int{},
		failBody:  map[string][]byte{},
		attempts:  map[string]int{},
	}
}

// newLaunchRunner is the common case: a creatable tab and no live agents.
func newLaunchRunner(t *testing.T) *scriptedRunner {
	t.Helper()
	return newScriptedRunner(t, map[string]string{
		"tab create": "tab_create.json",
		"agent list": "agent_list_empty.json",
	})
}

func (s *scriptedRunner) run(_ context.Context, args ...string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, args)
	key := args[0] + " " + args[1]
	s.attempts[key]++
	if n := s.failures[key]; n > 0 {
		s.failures[key] = n - 1
		return s.failBody[key], &ExitError{Code: 1}
	}
	switch key {
	case "tab create":
		label := ""
		for i := 0; i < len(args)-1; i++ {
			switch args[i] {
			case "--cwd":
				s.lastCwd = args[i+1]
			case "--label":
				label = args[i+1]
			}
		}
		// The fixture always reports tab w3:t4; record it under the label that
		// was actually requested, which is what a real server does.
		s.tabs = append(s.tabs, [2]string{"w3:t4", label})
	case "tab list":
		return tabListJSON(s.tabs), nil
	case "agent start":
		if s.lastCwd != "" {
			s.live = append(s.live, s.lastCwd)
		}
	case "agent list":
		if len(s.live) > 0 {
			return agentListJSON(s.live), nil
		}
	}
	if body, ok := s.responses[key]; ok {
		return body, nil
	}
	return []byte(`{"id":"x","result":{"type":"ok"}}`), nil
}

// tabListJSON renders a `tab list` envelope for the given {tab_id, label} pairs.
func tabListJSON(tabs [][2]string) []byte {
	var b strings.Builder
	b.WriteString(`{"id":"cli:tab:list","result":{"tabs":[`)
	for i, tb := range tabs {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"tab_id":%q,"label":%q,"workspace_id":"w3"}`, tb[0], tb[1])
	}
	b.WriteString(`],"type":"tab_list"}}`)
	return []byte(b.String())
}

// agentListJSON renders an `agent list` envelope for the given agent cwds, in
// the shape captured from the live CLI.
func agentListJSON(cwds []string) []byte {
	var b strings.Builder
	b.WriteString(`{"id":"cli:agent:list","result":{"agents":[`)
	for i, cwd := range cwds {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"agent":"claude","agent_status":"idle","cwd":%q,"pane_id":"w3:p6","tab_id":"w3:t4","workspace_id":"w3"}`, cwd)
	}
	b.WriteString(`],"type":"agent_list"}}`)
	return []byte(b.String())
}

func (s *scriptedRunner) argvFor(group, sub string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return argvFor(s.calls, group, sub)
}

// argvFor returns the first recorded invocation of "<group> <sub>", or nil.
func argvFor(calls [][]string, group, sub string) []string {
	for _, a := range calls {
		if len(a) >= 2 && a[0] == group && a[1] == sub {
			return a
		}
	}
	return nil
}

func TestLaunch_NoLiveSession_CreatesTabStartsAgentThenFocuses(t *testing.T) {
	sr := newLaunchRunner(t)
	plan, err := (&Client{Run: sr.run, Workspace: "w3"}).Launch(
		"bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if plan.Argv() != nil {
		t.Error("a Herdr launch must be a run plan — nav must not be replaced")
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	if got := sr.argvFor("tab", "create"); got == nil {
		t.Fatal("no `tab create` call")
	}
	start := sr.argvFor("agent", "start")
	if start == nil {
		t.Fatal("no `agent start` call")
	}
	if !containsPair(start, "--pane", "w3:p6") {
		t.Errorf("agent start argv %v must target the created root pane w3:p6", start)
	}
	if !containsPair(start, "--kind", "claude") {
		t.Errorf("agent start argv %v must pass --kind claude", start)
	}
	focus := sr.argvFor("tab", "focus")
	if focus == nil || focus[2] != "w3:t4" {
		t.Errorf("tab focus argv = %v, want [tab focus w3:t4]", focus)
	}
}

func TestLaunch_AgentArgs_ArePassedAfterADoubleDash(t *testing.T) {
	sr := newLaunchRunner(t)
	plan, err := (&Client{Run: sr.run, Workspace: "w3"}).Launch(
		"bridge", "/repos/bridge",
		agents.AgentSpec{Name: "claude", Bin: "claude", Args: []string{"-n", "bridge [foo]"}})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	start := sr.argvFor("agent", "start")
	dash := -1
	for i, a := range start {
		if a == "--" {
			dash = i
			break
		}
	}
	if dash < 0 {
		t.Fatalf("argv %v must separate native agent args with --", start)
	}
	rest := start[dash+1:]
	if len(rest) != 2 || rest[0] != "-n" || rest[1] != "bridge [foo]" {
		t.Errorf("args after -- = %v, want [-n \"bridge [foo]\"]", rest)
	}
}

func TestLaunch_SlotAlreadyLive_FocusesInsteadOfCreatingASecondTab(t *testing.T) {
	sr := newScriptedRunner(t, map[string]string{"agent list": "agent_list.json"})
	plan, err := (&Client{Run: sr.run, Workspace: "w3"}).Launch(
		"bridge-wt-foo", "/repos/bridge/.worktrees/foo", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if sr.argvFor("tab", "create") != nil {
		t.Error("a live slot must not create a second tab")
	}
	focus := sr.argvFor("agent", "focus")
	if focus == nil || focus[2] != "w3:p4" {
		t.Errorf("agent focus argv = %v, want [agent focus w3:p4] — the agent's pane, not just its tab", focus)
	}
}

func TestLaunch_PaneNotReady_RetriesAgentStartThenSucceeds(t *testing.T) {
	sr := newLaunchRunner(t)
	// Fail twice with the real `agent_pane_busy` envelope, then succeed — the
	// shape Herdr returns while a pane is still running shell init. This code
	// was captured from a live server (a tab created --no-focus, occupied with
	// `sleep 120`, then `agent start`); `herdr api schema --json` does not
	// enumerate error codes, so it cannot be looked up.
	sr.failures["agent start"] = 2
	sr.failBody["agent start"] = []byte(`{"id":"cli:agent:start","error":{"code":"agent_pane_busy","message":"agent target pane w3:p6 is not an available shell"}}`)

	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := sr.attempts["agent start"]; got != 3 {
		t.Errorf("agent start attempts = %d, want 3 (two failures then success)", got)
	}
	if sr.argvFor("tab", "focus") == nil {
		t.Error("a successful retry must still focus the tab")
	}
}

func TestLaunch_PaneNeverReady_GivesUpAndReportsTheError(t *testing.T) {
	sr := newLaunchRunner(t)
	sr.failures["agent start"] = 99 // never settles
	sr.failBody["agent start"] = []byte(`{"id":"cli:agent:start","error":{"code":"agent_pane_busy","message":"agent target pane w3:p6 is not an available shell"}}`)

	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	started := time.Now()
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err == nil {
		t.Fatal("expected an error once the attempts are exhausted")
	}
	if got := sr.attempts["agent start"]; got != startAttempts {
		t.Errorf("agent start attempts = %d, want %d", got, startAttempts)
	}
	// The backoff after the final attempt is skipped, so the whole give-up path
	// must fit inside the sum of the first startAttempts-1 delays.
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("give-up took %v — the sleep after the last attempt was not skipped", elapsed)
	}
	if sr.argvFor("tab", "focus") != nil {
		t.Error("a failed start must not focus a tab with no agent in it")
	}
	if sr.argvFor("tab", "create") == nil {
		t.Error("the created tab is deliberately left in place as a shell in the right directory")
	}
}

func TestLaunch_NonRetryableStartError_FailsImmediatelyWithoutRetrying(t *testing.T) {
	sr := newLaunchRunner(t)
	// A deterministic failure: a bad --kind, a stale pane id, a missing
	// workspace. Retrying cannot help, so the budget must not be spent on it.
	sr.failures["agent start"] = 99
	sr.failBody["agent start"] = []byte(`{"id":"cli:agent:start","error":{"code":"agent_kind_unknown","message":"unknown agent kind"}}`)

	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err == nil {
		t.Fatal("expected the error to surface")
	}
	if got := sr.attempts["agent start"]; got != 1 {
		t.Errorf("agent start attempts = %d, want 1 — only a busy pane is retryable", got)
	}
	if sr.argvFor("tab", "focus") != nil {
		t.Error("a failed start must not focus a tab with no agent in it")
	}
}

func TestLaunch_AttachLookupFailsWithRealError_PropagatesWithoutCreatingATab(t *testing.T) {
	// The run-time attach check fails for a reason that is NOT "no session".
	// That must propagate, not fall through into creating a duplicate tab.
	sr := newLaunchRunner(t)
	sr.failures["agent list"] = 99
	sr.failBody["agent list"] = []byte(`{"id":"cli:agent:list","error":{"code":"server_unavailable","message":"herdr server is shutting down"}}`)

	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch must not fail while building the plan: %v", err)
	}
	runErr := plan.Run()(context.Background())
	if runErr == nil {
		t.Fatal("expected the backend error to propagate from the attach lookup")
	}
	if errors.Is(runErr, ErrNoSession) {
		t.Error("a real backend error must not be flattened into ErrNoSession")
	}
	if sr.argvFor("tab", "create") != nil {
		t.Error("a failed lookup must not create a tab — that is how duplicates appear")
	}
}

func TestLaunch_ConcurrentSameSlot_CreatesExactlyOneTab(t *testing.T) {
	// Two Enters on the same row before the first agent registers. Both plans
	// are built while no agent is live, so a build-time precheck would let both
	// through -- the guard has to hold at execution time.
	sr := newLaunchRunner(t)
	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}

	p1, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch 1: %v", err)
	}
	p2, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch 2: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	for _, pl := range []launcher.Plan{p1, p2} {
		go func(pl launcher.Plan) {
			defer wg.Done()
			if err := pl.Run()(context.Background()); err != nil {
				t.Errorf("run: %v", err)
			}
		}(pl)
	}
	wg.Wait()

	creates := 0
	sr.mu.Lock()
	for _, a := range sr.calls {
		if len(a) >= 2 && a[0] == "tab" && a[1] == "create" {
			creates++
		}
	}
	sr.mu.Unlock()
	if creates != 1 {
		t.Errorf("tab create calls = %d, want exactly 1 — a double Enter must not open two tabs", creates)
	}
}

func TestLaunch_SecondLaunchAfterTheFirstCompletes_FocusesInsteadOfCreating(t *testing.T) {
	// The sequential half of the same guarantee. singleflight only collapses
	// genuinely concurrent calls, so once the first launch has finished it is
	// the run-time attach check that must prevent the duplicate.
	sr := newLaunchRunner(t)
	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	spec := agents.AgentSpec{Name: "claude", Bin: "claude"}

	first, err := c.Launch("bridge", "/repos/bridge", spec)
	if err != nil {
		t.Fatalf("Launch 1: %v", err)
	}
	if err := first.Run()(context.Background()); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	second, err := c.Launch("bridge", "/repos/bridge", spec)
	if err != nil {
		t.Fatalf("Launch 2: %v", err)
	}
	if err := second.Run()(context.Background()); err != nil {
		t.Fatalf("run 2: %v", err)
	}

	creates := 0
	sr.mu.Lock()
	for _, a := range sr.calls {
		if len(a) >= 2 && a[0] == "tab" && a[1] == "create" {
			creates++
		}
	}
	sr.mu.Unlock()
	if creates != 1 {
		t.Errorf("tab create calls = %d, want 1 — the second launch must focus the live tab", creates)
	}
}

func TestLaunch_SlotGoesLiveBeforeThePlanRuns_FocusesInsteadOfCreating(t *testing.T) {
	// The plan is built while nothing is live, but by the time it executes an
	// agent exists for the slot. Attach-first must be re-checked at run time.
	sr := newScriptedRunner(t, map[string]string{"tab create": "tab_create.json"})
	empty, err := os.ReadFile(filepath.Join("testdata", "agent_list_empty.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	live, err := os.ReadFile(filepath.Join("testdata", "agent_list.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	sr.responses["agent list"] = empty

	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge-wt-foo", "/repos/bridge/.worktrees/foo",
		agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	// Between building the plan and running it, the session appears.
	sr.responses["agent list"] = live

	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if sr.argvFor("tab", "create") != nil {
		t.Error("the slot went live before the plan ran — it must focus, not create")
	}
	focus := sr.argvFor("agent", "focus")
	if focus == nil || focus[2] != "w3:p4" {
		t.Errorf("agent focus argv = %v, want [agent focus w3:p4] — the agent's pane, not just its tab", focus)
	}
}

func TestLaunch_AgentNotReady_FocusesTheTabAndReportsSuccess(t *testing.T) {
	sr := newLaunchRunner(t)
	// Fails once, but with agent_not_ready: the agent DID start and is blocked.
	sr.failures["agent start"] = 1
	sr.failBody["agent start"] = []byte(`{"id":"cli:agent:start","error":{"code":"agent_not_ready","message":"agent did not reach a ready state"}}`)

	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("agent_not_ready means the agent exists and needs input — not a failure: %v", err)
	}
	if sr.argvFor("tab", "focus") == nil {
		t.Error("agent_not_ready must still focus the tab so the user can answer the prompt")
	}
	if sr.attempts["agent start"] != 1 {
		t.Errorf("agent start attempts = %d — agent_not_ready must not be retried", sr.attempts["agent start"])
	}
}

func TestStartAgent_GiveUpMessage_NamesTheBusyPane(t *testing.T) {
	sr := newLaunchRunner(t)
	sr.failures["agent start"] = 99
	sr.failBody["agent start"] = []byte(`{"id":"cli:agent:start","error":{"code":"agent_pane_busy","message":"agent target pane w3:p6 is not an available shell"}}`)
	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, _ := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	err := plan.Run()(context.Background())
	if err == nil || !errors.Is(err, ErrPaneBusy) {
		t.Fatalf("err = %v, want it to wrap ErrPaneBusy so the cause survives", err)
	}
}

func TestLaunch_CodeAgent_UsesPaneRunAndDoesNotStartAnAgent(t *testing.T) {
	sr := newLaunchRunner(t)
	plan, err := (&Client{Run: sr.run, Workspace: "w3"}).Launch(
		"bridge", "/repos/bridge", agents.AgentSpec{Name: "code", Bin: "code", Args: []string{"."}})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if sr.argvFor("agent", "start") != nil {
		t.Error("code is not a Herdr agent kind — it must not go through agent start")
	}
	pr := sr.argvFor("pane", "run")
	if pr == nil {
		t.Fatal("expected a `pane run` call for the code agent")
	}
	if pr[2] != "w3:p6" {
		t.Errorf("pane run target = %q, want w3:p6", pr[2])
	}
	if pr[3] != "code ." {
		t.Errorf("pane run command = %q, want %q", pr[3], "code .")
	}
	if sr.argvFor("tab", "focus") != nil {
		t.Error("the code GUI takes focus itself — nav must not focus the tab")
	}
}

func TestLaunch_EmptySlotOrDir_IsAnError(t *testing.T) {
	sr := newLaunchRunner(t)
	c := &Client{Run: sr.run, Workspace: "w3"}
	if _, err := c.Launch("", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"}); err == nil {
		t.Error("expected an error for an empty slot")
	}
	if _, err := c.Launch("bridge", "", agents.AgentSpec{Name: "claude", Bin: "claude"}); err == nil {
		t.Error("expected an error for an empty dir")
	}
}

// Compile-time proof that *Client satisfies the seam nav injects.
var _ launcher.Backend = (*Client)(nil)

// countingRunner records every subcommand and can be told to fail the test if
// it is called at all — the way to prove a method performs no I/O.
type countingRunner struct {
	mu    sync.Mutex
	calls [][]string
	body  []byte
}

func (r *countingRunner) run(_ context.Context, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, args)
	if r.body != nil {
		return r.body, nil
	}
	return []byte(`{"id":"x","result":{"type":"ok"}}`), nil
}

func (r *countingRunner) n() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func TestAttach_BuildingThePlan_PerformsNoIO(t *testing.T) {
	// nav calls Attach from inside Update(), the Bubble Tea event loop. Any
	// subprocess call here freezes the UI and hangs nav outright if the herdr
	// server stalls, so the lookup must happen when the plan runs.
	r := &countingRunner{}
	if _, err := (&Client{Run: r.run, Workspace: "w3"}).Attach("bridge"); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if n := r.n(); n != 0 {
		t.Errorf("Attach issued %d CLI calls while building the plan; want 0", n)
	}
}

func TestAttach_UnknownSlot_ReportsErrNoSessionWhenThePlanRuns(t *testing.T) {
	run, _ := fixtureRunner(t, "agent_list.json")
	plan, err := (&Client{Run: run}).Attach("not-a-live-slot")
	if err != nil {
		t.Fatalf("Attach must not fail while building the plan: %v", err)
	}
	if !errors.Is(plan.Run()(context.Background()), ErrNoSession) {
		t.Error("running the plan for an unknown slot must report ErrNoSession")
	}
}

func TestLaunch_BuildingThePlan_PerformsNoIO(t *testing.T) {
	r := &countingRunner{}
	if _, err := (&Client{Run: r.run, Workspace: "w3"}).Launch(
		"bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if n := r.n(); n != 0 {
		t.Errorf("Launch issued %d CLI calls while building the plan; want 0", n)
	}
}

func TestLaunch_InvalidArguments_StillFailFastWhileBuilding(t *testing.T) {
	// Validation is pure, so it stays synchronous: nav can show it immediately.
	r := &countingRunner{}
	c := &Client{Run: r.run, Workspace: "w3"}
	for _, tt := range []struct{ name, slot, dir string }{
		{"empty slot", "", "/repos/bridge"},
		{"empty dir", "bridge", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := c.Launch(tt.slot, tt.dir, agents.AgentSpec{Name: "claude", Bin: "claude"}); err == nil {
				t.Error("expected a synchronous validation error")
			}
		})
	}
	if n := r.n(); n != 0 {
		t.Errorf("validation issued %d CLI calls; want 0", n)
	}
}

func TestLive_AgentInAnotherWorkspace_IsIgnored(t *testing.T) {
	// `herdr agent list` has no --workspace flag, so it reports every
	// workspace's agents. nav is pinned to one, and `tab create` pins the same
	// one — discovery must agree, or nav shows a session it cannot attach to
	// without yanking the user into someone else's workspace.
	run := func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"id":"x","result":{"agents":[
			{"agent":"claude","agent_status":"idle","cwd":"/repos/bridge","pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1"},
			{"agent":"claude","agent_status":"working","cwd":"/repos/other","pane_id":"w3:p2","tab_id":"w3:t2","workspace_id":"w3"}
		],"type":"agent_list"}}`), nil
	}
	got, err := (&Client{Run: run, Workspace: "w3"}).Live()
	if err != nil {
		t.Fatalf("Live: %v", err)
	}
	if len(got) != 1 || got[0].SlotID != "other" {
		t.Fatalf("got %+v, want only the w3 agent", got)
	}
}

func TestAttach_AgentInAnotherWorkspace_DoesNotYankTheUserAcross(t *testing.T) {
	var calls [][]string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		if args[0] == "agent" {
			return []byte(`{"id":"x","result":{"agents":[
				{"agent":"claude","agent_status":"idle","cwd":"/repos/bridge","pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1"}
			],"type":"agent_list"}}`), nil
		}
		return []byte(`{"id":"x","result":{"tabs":[],"type":"tab_list"}}`), nil
	}
	plan, err := (&Client{Run: run, Workspace: "w3"}).Attach("bridge")
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if !errors.Is(plan.Run()(context.Background()), ErrNoSession) {
		t.Error("an agent in workspace w1 must not satisfy an attach for a w3-pinned client")
	}
	for _, a := range calls {
		if len(a) >= 3 && a[1] == "focus" && strings.HasPrefix(a[2], "w1:") {
			t.Errorf("focused %v — that is another workspace", a)
		}
	}
}

func TestLaunch_NonAgentSpecRelaunched_FocusesTheLabelledTabInsteadOfCreating(t *testing.T) {
	// `code` runs via `pane run`, so Herdr registers no agent for it and the
	// cwd lookup can never find it. Without a fallback every Enter on the row
	// opens another tab — the tmux backend has no such hole, because
	// `new-session -A` is idempotent regardless of what runs inside.
	sr := newLaunchRunner(t)
	c := &Client{Run: sr.run, Workspace: "w3", retryDelay: time.Millisecond}
	spec := agents.AgentSpec{Name: "code", Bin: "code", Args: []string{"."}}

	first, err := c.Launch("bridge", "/repos/bridge", spec)
	if err != nil {
		t.Fatalf("Launch 1: %v", err)
	}
	if err := first.Run()(context.Background()); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	second, err := c.Launch("bridge", "/repos/bridge", spec)
	if err != nil {
		t.Fatalf("Launch 2: %v", err)
	}
	if err := second.Run()(context.Background()); err != nil {
		t.Fatalf("run 2: %v", err)
	}

	creates := 0
	sr.mu.Lock()
	for _, a := range sr.calls {
		if len(a) >= 2 && a[0] == "tab" && a[1] == "create" {
			creates++
		}
	}
	sr.mu.Unlock()
	if creates != 1 {
		t.Errorf("tab create calls = %d, want 1 — an agent-less tab must still be found by its slot label", creates)
	}
}

// barePane is the `pane list` entry of an agent-less pane in the stale tab
// w3:t7, in the shape herdr 0.9.5 reports.
func barePane(id, cwd string) string {
	return fmt.Sprintf(`{"agent_status":"unknown","cwd":%q,"pane_id":%q,"tab_id":"w3:t7","workspace_id":"w3"}`, cwd, id)
}

// staleTabRunner answers the lookups for a slot whose agent has exited while
// its tab stayed open: `tab list` still carries the slot label, and the tab's
// pane shows up in `pane list` only — `agent list` leaves bare panes out.
// panes overrides the tab's default single free pane, w3:p7.
func staleTabRunner(calls *[][]string, panes ...string) Runner {
	if len(panes) == 0 {
		panes = []string{barePane("w3:p7", "/repos/bridge")}
	}
	return func(_ context.Context, args ...string) ([]byte, error) {
		*calls = append(*calls, args)
		switch args[0] + " " + args[1] {
		case "agent list":
			return []byte(`{"id":"x","result":{"agents":[],"type":"agent_list"}}`), nil
		case "pane list":
			return []byte(`{"id":"x","result":{"panes":[` + strings.Join(panes, ",") + `],"type":"pane_list"}}`), nil
		case "tab list":
			return []byte(`{"id":"x","result":{"tabs":[{"tab_id":"w3:t7","label":"bridge","workspace_id":"w3"}],"type":"tab_list"}}`), nil
		case "tab create":
			return []byte(`{"id":"x","result":{"root_pane":{"pane_id":"w3:p9","tab_id":"w3:t9"},"tab":{"tab_id":"w3:t9","label":"bridge"}}}`), nil
		}
		return []byte(`{"id":"x","result":{"type":"ok"}}`), nil
	}
}

// A slot whose agent exited but whose tab is still open is not a live session —
// `agent list` reports a bare pane, which Live() skips — yet the tab-label
// fallback still resolves it. Focusing that tab and reporting success would
// land the user in an empty shell having asked for an agent (`bridge <repo>
// --agent claude` says so outright), so the launch starts the agent in the
// tab's own pane rather than treating the tab as the session.
func TestLaunch_TabOutlivedItsAgent_StartsTheAgentInThatTabsPane(t *testing.T) {
	var calls [][]string
	c := &Client{Run: staleTabRunner(&calls), Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	start := argvFor(calls, "agent", "start")
	if start == nil {
		t.Fatal("the agent was never started — the stale tab was only focused")
	}
	if got := strings.Join(start, " "); !strings.Contains(got, "--pane w3:p7") {
		t.Errorf("agent start = %q, want it targeting the stale tab's pane w3:p7", got)
	}
	if argvFor(calls, "tab", "create") != nil {
		t.Error("a second tab was created for a slot that already has one")
	}
	if got := strings.Join(calls[len(calls)-1], " "); got != "tab focus w3:t7" {
		t.Errorf("last call = %q, want the revived tab to be focused", got)
	}
}

// Which pane of a stale tab, if any, can take the agent. bridge's own pane never
// can: bridge is its foreground command, so Herdr reports it busy for as long as
// the launch waits. Nor can a shell that has moved elsewhere, because `agent
// start` takes no cwd and would run the agent in the wrong directory.
func TestLaunch_TabOutlivedItsAgent_PicksAPaneThatCanHostTheAgent(t *testing.T) {
	const own = "w3:p7"
	tests := []struct {
		name       string
		panes      []string
		wantPane   string
		wantCreate bool
	}{
		{"only pane is bridge's own", []string{barePane(own, "/repos/bridge")}, "w3:p9", true},
		{"free sibling of bridge's own pane", []string{barePane(own, "/repos/bridge"), barePane("w3:p8", "/repos/bridge")}, "w3:p8", false},
		{"only pane is in another directory", []string{barePane("w3:p8", "/repos/other")}, "w3:p9", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls [][]string
			c := &Client{Run: staleTabRunner(&calls, tt.panes...), Workspace: "w3", ownPane: own, retryDelay: time.Millisecond}
			plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if err := plan.Run()(context.Background()); err != nil {
				t.Fatalf("run: %v", err)
			}
			if start := argvFor(calls, "agent", "start"); !containsPair(start, "--pane", tt.wantPane) {
				t.Errorf("agent start argv = %v, want --pane %s", start, tt.wantPane)
			}
			if created := argvFor(calls, "tab", "create") != nil; created != tt.wantCreate {
				t.Errorf("tab created = %v, want %v", created, tt.wantCreate)
			}
		})
	}
}

// A busy pane in an existing tab is not a new shell about to settle: it may run
// an editor for hours, so the start-up backoff must not be spent on it. Nor may
// a second tab be opened, because another bridge process could be starting the
// slot's agent in that very pane.
func TestLaunch_StaleTabsPaneIsBusy_FocusesItAndReportsAtOnce(t *testing.T) {
	var calls [][]string
	stale := staleTabRunner(&calls)
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		body, err := stale(ctx, args...)
		if args[0] == "agent" && args[1] == "start" {
			return []byte(`{"id":"cli:agent:start","error":{"code":"agent_pane_busy","message":"agent target pane w3:p7 is not an available shell"}}`), &ExitError{Code: 1}
		}
		return body, err
	}
	c := &Client{Run: run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	runErr := plan.Run()(context.Background())
	if !errors.Is(runErr, ErrPaneBusy) || !strings.Contains(runErr.Error(), "claude was not started") {
		t.Errorf("err = %v, want ErrPaneBusy saying claude was not started", runErr)
	}
	starts := 0
	for _, a := range calls {
		if a[0] == "agent" && a[1] == "start" {
			starts++
		}
	}
	if starts != 1 {
		t.Errorf("agent start attempts = %d, want 1", starts)
	}
	if argvFor(calls, "tab", "create") != nil {
		t.Error("a busy pane must not lead to a duplicate tab")
	}
	if got := strings.Join(calls[len(calls)-1], " "); got != "tab focus w3:t7" {
		t.Errorf("last call = %q, want the busy tab to be focused", got)
	}
}

// The slot's own agent can run under a cwd that maps to another slot id (a
// worktree outside .worktrees/), so only the tab label finds it. It is alive:
// focus it, and start nothing beside it.
func TestLaunch_LabelledTabHostsAnAgent_FocusesThatAgent(t *testing.T) {
	var calls [][]string
	run := staleTabRunner(&calls, barePane("w3:p7", "/repos/bridge"),
		`{"agent":"claude","agent_status":"idle","cwd":"/elsewhere/wt","pane_id":"w3:p8","tab_id":"w3:t7","workspace_id":"w3"}`)
	c := &Client{Run: run, Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if argvFor(calls, "agent", "start") != nil || argvFor(calls, "tab", "create") != nil {
		t.Errorf("a second agent was launched beside a live one: %v", calls)
	}
	if got := strings.Join(calls[len(calls)-1], " "); got != "agent focus w3:p8" {
		t.Errorf("last call = %q, want %q", got, "agent focus w3:p8")
	}
}

func TestNew_InsideAHerdrPane_KnowsItsOwnPane(t *testing.T) {
	t.Setenv("HERDR_PANE_ID", "w3:p7")
	if got := New().ownPane; got != "w3:p7" {
		t.Errorf("ownPane = %q, want w3:p7", got)
	}
}

// The revival above is for Herdr agent kinds only. `code` runs via `pane run`,
// so Herdr never registers an agent for it and its tab always looks stale —
// starting an agent there would turn every repeat launch of the editor into a
// claude session.
func TestLaunch_TabOutlivedItsAgent_NonAgentSpecIsOnlyFocused(t *testing.T) {
	var calls [][]string
	c := &Client{Run: staleTabRunner(&calls), Workspace: "w3", retryDelay: time.Millisecond}
	plan, err := c.Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "code", Bin: "code", Args: []string{"."}})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if argvFor(calls, "agent", "start") != nil {
		t.Error("code is not a Herdr agent kind — it must not go through agent start")
	}
	if got := strings.Join(calls[len(calls)-1], " "); got != "tab focus w3:t7" {
		t.Errorf("last call = %q, want %q", got, "tab focus w3:t7")
	}
}

// The tab-label fallback exists for a spec that is not a Herdr agent kind (the
// `code` editor runs via `pane run`, so Herdr registers no agent for it). There
// is no pane to focus through the agent surface, so that case must keep using
// `tab focus`.
func TestAttach_AgentLessLabelledTab_StillFocusesTheTab(t *testing.T) {
	var calls [][]string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		if len(args) >= 2 && args[0] == "agent" && args[1] == "list" {
			return []byte(`{"id":"x","result":{"agents":[],"type":"agent_list"}}`), nil
		}
		if len(args) >= 2 && args[0] == "tab" && args[1] == "list" {
			return []byte(`{"id":"x","result":{"tabs":[{"tab_id":"w3:t7","label":"bridge","workspace_id":"w3"}],"type":"tab_list"}}`), nil
		}
		return []byte(`{"id":"x","result":{"type":"ok"}}`), nil
	}
	plan, err := (&Client{Run: run, Workspace: "w3"}).Attach("bridge")
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := strings.Join(calls[len(calls)-1], " "); got != "tab focus w3:t7" {
		t.Errorf("argv = %q, want %q", got, "tab focus w3:t7")
	}
}

// Herdr's `done` is not an exited agent: it is the same underlying idle state
// as `idle`, reached when unseen background work finished, and a focus command
// is what marks it seen. So a done agent is a real session and attaching to it
// must focus its pane like any other — not error, and not fall through to the
// tab-label branch.
func TestAttach_DoneAgent_IsAliveAndItsPaneIsFocused(t *testing.T) {
	var calls [][]string
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		if len(args) >= 2 && args[0] == "agent" && args[1] == "list" {
			return []byte(`{"id":"x","result":{"agents":[
				{"agent":"claude","agent_status":"done","cwd":"/repos/bridge","pane_id":"w3:p8","tab_id":"w3:t8","workspace_id":"w3"}
			],"type":"agent_list"}}`), nil
		}
		return []byte(`{"id":"x","result":{"type":"ok"}}`), nil
	}
	plan, err := (&Client{Run: run, Workspace: "w3"}).Attach("bridge")
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if err := plan.Run()(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := strings.Join(calls[len(calls)-1], " "); got != "agent focus w3:p8" {
		t.Errorf("argv = %q, want %q", got, "agent focus w3:p8")
	}
}

// A new pane on a host whose direnv chain calls a secrets manager can take ~4s
// to reach its prompt; under load, more. The default budget must cover that
// with margin, while no single wait grows past the cap.
func TestStartBackoff_DefaultBudgetCoversSlowShellInit(t *testing.T) {
	var total time.Duration
	for attempt := 0; attempt < startAttempts-1; attempt++ {
		d := startBackoff(defaultRetryDelay, attempt)
		if d > maxRetryDelay {
			t.Errorf("delay before attempt %d = %v, above the %v cap", attempt+2, d, maxRetryDelay)
		}
		total += d
	}
	if total < 10*time.Second {
		t.Errorf("total wait before giving up = %v, want at least 10s", total)
	}
	if total > 20*time.Second {
		t.Errorf("total wait before giving up = %v, want at most 20s", total)
	}
}

// A labelled tab for which `pane list` reports no pane tells bridge nothing
// about what runs there. Focusing it is all that is safe, but it is not success:
// an agent was asked for and none is known to run.
func TestLaunch_LabelledTabWithoutReportedPanes_FocusesItAndReportsNoAgent(t *testing.T) {
	for name, body := range map[string]string{
		"panes renamed":  `{"id":"x","result":{"items":[]}}`,
		"null result":    `{"id":"x","result":null}`,
		"tab_id missing": `{"id":"x","result":{"panes":[{"pane_id":"w3:p7","cwd":"/repos/bridge"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var calls [][]string
			stale := staleTabRunner(&calls)
			run := func(ctx context.Context, args ...string) ([]byte, error) {
				out, err := stale(ctx, args...)
				if args[0] == "pane" && args[1] == "list" {
					return []byte(body), nil
				}
				return out, err
			}
			plan, err := (&Client{Run: run, Workspace: "w3"}).Launch("bridge", "/repos/bridge", agents.AgentSpec{Name: "claude", Bin: "claude"})
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if err := plan.Run()(context.Background()); err == nil || !strings.Contains(err.Error(), "claude was not started") {
				t.Errorf("err = %v, want it to say claude was not started", err)
			}
			if got := strings.Join(calls[len(calls)-1], " "); got != "tab focus w3:t7" {
				t.Errorf("last call = %q, want the tab to be focused", got)
			}
			if argvFor(calls, "tab", "create") != nil {
				t.Error("an unreadable pane list must not lead to a duplicate tab")
			}
		})
	}
}

// HostsAgent must agree with Launch about which slots already have an agent,
// including one that only the tab label finds.
func TestHostsAgent(t *testing.T) {
	const foreign = `{"agent":"claude","agent_status":"idle","cwd":"/elsewhere/wt","pane_id":"w3:p8","tab_id":"w3:t7","workspace_id":"w3"}`
	const noTab = `{"pane_id":"w3:p7","cwd":"/repos/bridge"}`
	tests := []struct {
		name, slot, pane string
		want             bool
	}{
		{"agent found by tab label only", "bridge", foreign, true},
		{"bare shell in the labelled tab", "bridge", barePane("w3:p7", "/repos/bridge"), false},
		{"labelled tab without reported panes: assume an agent", "bridge", noTab, true},
		{"no tab for the slot", "other", foreign, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls [][]string
			got, err := (&Client{Run: staleTabRunner(&calls, tt.pane), Workspace: "w3"}).HostsAgent(context.Background(), tt.slot)
			if err != nil || got != tt.want {
				t.Errorf("HostsAgent = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	t.Run("agent found by directory", func(t *testing.T) {
		run, _ := fixtureRunner(t, "agent_list.json")
		if got, err := (&Client{Run: run, Workspace: "w3"}).HostsAgent(context.Background(), "bridge"); err != nil || !got {
			t.Errorf("HostsAgent = %v, %v; want true", got, err)
		}
	})
	t.Run("lookup fails", func(t *testing.T) {
		run := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("down") }
		if _, err := (&Client{Run: run}).HostsAgent(context.Background(), "bridge"); err == nil {
			t.Error("want the lookup error")
		}
	})
}
