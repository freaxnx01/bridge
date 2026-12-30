package herdr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/freaxnx01/bridge/internal/agents"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/launcher"
)

// Live reports the agents Herdr currently hosts, as core.Session values keyed
// by the bridge slot id derived from each agent's working directory.
//
// State carries Herdr's lifecycle status verbatim (working, idle, blocked,
// done, unknown) rather than tmux's attached/detached. LastActivity stays the
// zero value: Herdr reports no timestamps.
func (c *Client) Live() ([]core.Session, error) {
	agents, err := c.agentList(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]core.Session, 0, len(agents))
	for _, a := range agents {
		// An entry with no agent field is a pane hosting no agent; it also
		// reports AgentStatus "unknown", so the field's presence is what
		// distinguishes the two.
		if a.Agent == "" {
			continue
		}
		if !c.inWorkspace(a.WorkspaceID) {
			continue
		}
		slot := SlotIDForPath(a.Cwd)
		if slot == "" {
			continue
		}
		out = append(out, core.Session{
			SlotID:   slot,
			TmuxName: slot,
			State:    a.AgentStatus,
		})
	}
	return out, nil
}

// focusTarget is where a slot's session lives. An agent occupies a pane, so
// pane is the precise handle and is set whenever a live agent matched; tab is
// the fallback for a tab hosting no agent, which has no pane worth focusing.
// Exactly one of the two is set.
//
// freePane accompanies tab when staleTabTarget found a pane of that tab in which
// a launch can start its agent.
type focusTarget struct {
	pane     string
	tab      string
	freePane string
}

// focusArgs is the herdr CLI invocation that lands the user on the target.
//
// `tab focus` is deliberately NOT used for an agent: it moves focus no further
// than the tab, so it is a silent no-op whenever that tab is already focused —
// the case when nav runs in another pane of the agent's own tab — and in any
// multi-pane tab it leaves focus on whichever pane it was already on. The agent
// surface accepts the hosting pane id and focuses the pane itself.
func (t focusTarget) focusArgs() []string {
	if t.pane != "" {
		return []string{"agent", "focus", t.pane}
	}
	return []string{"tab", "focus", t.tab}
}

// Attach focuses the Herdr pane hosting slot's agent. It returns a run plan, so
// nav stays on screen while focus moves to the agent.
//
// Building the plan performs no I/O, as launcher.Backend requires: nav calls
// Attach from inside Update, the Bubble Tea event loop, where a subprocess call
// would block every re-render and keypress and hang nav outright if the Herdr
// server stalled. Both the lookup and the focus happen when the plan runs, so a
// slot with no live agent reports a wrapped ErrNoSession from there — nav
// surfaces it through execDoneMsg.
func (c *Client) Attach(slot string) (launcher.Plan, error) {
	return launcher.RunPlan(func(ctx context.Context) error {
		target, err := c.targetFor(ctx, slot)
		if err != nil {
			return err
		}
		return c.call(ctx, nil, target.focusArgs()...)
	}), nil
}

// targetFor resolves slot to the pane hosting its agent, or to an agent-less
// tab carrying its label, or a wrapped ErrNoSession.
func (c *Client) targetFor(ctx context.Context, slot string) (focusTarget, error) {
	agentsLive, err := c.agentList(ctx)
	if err != nil {
		return focusTarget{}, err
	}
	for _, a := range agentsLive {
		if a.Agent == "" || !c.inWorkspace(a.WorkspaceID) {
			continue
		}
		if SlotIDForPath(a.Cwd) == slot {
			return focusTarget{pane: a.PaneID}, nil
		}
	}
	// Fall back to the tab label. A spec that is not a Herdr agent kind (the
	// `code` editor) runs via `pane run`, so Herdr registers no agent for it and
	// the cwd lookup above can never match — without this every Enter on that
	// row would open another tab. tabCreate labels every tab with its slot id,
	// so the label is the one handle on an agent-less tab.
	tabs, err := c.tabList(ctx)
	if err != nil {
		return focusTarget{}, err
	}
	for _, tb := range tabs {
		if tb.Label == slot && c.inWorkspace(tb.WorkspaceID) {
			return focusTarget{tab: tb.TabID}, nil
		}
	}
	return focusTarget{}, fmt.Errorf("%w: %s", ErrNoSession, slot)
}

// inWorkspace reports whether id belongs to the workspace this client is pinned
// to. An unpinned client (no HERDR_WORKSPACE_ID) accepts everything.
func (c *Client) inWorkspace(id string) bool {
	return c.Workspace == "" || id == "" || id == c.Workspace
}

// startAttempts, defaultRetryDelay and maxRetryDelay bound the wait for a
// freshly created pane to reach its interactive prompt. `herdr agent start`
// requires a settled shell, but a new pane is still running profile init --
// and a direnv chain that fetches secrets (two `passbolt get` calls in
// public/.envrc) measured 3.5-4s on a loaded host. The old 3.75s budget lost
// that race, so the delay doubles from 250ms up to a 2s cap:
// 250+500+1000+2000 + 6*2000 = 15.75s in total. The delay after the final
// attempt is skipped, so this is the real worst-case wait before giving up.
const (
	startAttempts     = 11
	defaultRetryDelay = 250 * time.Millisecond
	maxRetryDelay     = 2 * time.Second
)

// startBackoff is the wait after the given zero-based failed attempt: base
// doubled per attempt, capped at maxRetryDelay scaled by base (8x base), so
// tests with a tiny base keep the same shape without waiting seconds.
func startBackoff(base time.Duration, attempt int) time.Duration {
	limit := maxRetryDelay * base / defaultRetryDelay
	d := base
	for i := 0; i < attempt && d < limit; i++ {
		d *= 2
	}
	if d > limit {
		d = limit
	}
	return d
}

// Launch opens a Herdr tab in dir running spec's agent, then focuses it.
//
// It is idempotent, as launcher.Backend requires: a slot whose agent is already
// live resolves as Attach would, because `herdr tab create` always creates and
// would otherwise leave a duplicate tab behind on every launch. Two things
// enforce that, and both are needed. The live check runs inside the plan, at
// execution time — nav builds the plan in Update but runs it later in a
// tea.Cmd, so a check made here would already be stale. And singleflight
// collapses launches of the same slot that overlap, which the check alone
// cannot catch because both would pass it before either created a tab.
//
// Idempotent is not the same as inert: when the slot's tab outlived its agent,
// the agent is started again, in that tab if one of its panes can host it.
//
// Only argument validation is synchronous, so nav can report it at once; every
// subprocess call happens when the plan runs.
func (c *Client) Launch(slot, dir string, spec agents.AgentSpec) (launcher.Plan, error) {
	if slot == "" {
		return launcher.Plan{}, errors.New("herdr: empty slot")
	}
	if dir == "" {
		return launcher.Plan{}, errors.New("herdr: empty dir")
	}
	if spec.Bin == "" {
		return launcher.Plan{}, errors.New("herdr: agent has no Bin")
	}
	return launcher.RunPlan(func(ctx context.Context) error {
		// singleflight collapses concurrent launches of the SAME slot into one
		// execution; the loser waits and shares the winner's result.
		_, err, _ := c.launches.Do(slot, func() (any, error) {
			return nil, c.launchOnce(ctx, slot, dir, spec)
		})
		return err
	}), nil
}

// launchOnce is the body of a launch, serialized per slot by Launch.
func (c *Client) launchOnce(ctx context.Context, slot, dir string, spec agents.AgentSpec) error {
	{
		// The idempotency check belongs HERE, at execution time -- not where the
		// Plan is built. nav builds the plan inside Update() but runs it later
		// in a tea.Cmd goroutine (runPlanCmd), so a check done at build time is
		// already stale by the time the tab is created: a second Enter on the
		// same row during that window would pass its own stale check and open a
		// duplicate tab, which is precisely what attach-first exists to prevent.
		var target focusTarget
		var err error
		_, isAgent := agentKinds[spec.Name]
		if isAgent {
			target, err = c.agentTargetFor(ctx, slot, dir)
		} else {
			target, err = c.targetFor(ctx, slot)
		}
		if err == nil && target.freePane != "" {
			return c.restartAgent(ctx, target, slot, spec)
		}
		if err == nil {
			if err := c.call(ctx, nil, target.focusArgs()...); err != nil {
				return err
			}
			if isAgent && target.pane == "" {
				return fmt.Errorf("focused the existing tab %q, but %s was not started because herdr reported no panes for that tab", slot, spec.Name)
			}
			return nil
		}
		if !errors.Is(err, ErrNoSession) {
			return err
		}
	}
	{
		tab, err := c.tabCreate(ctx, dir, slot)
		if err != nil {
			return err
		}
		// A GUI editor is not a Herdr agent kind: run it in the pane and let it
		// take focus itself.
		if _, ok := agentKinds[spec.Name]; !ok {
			// `pane run` hands this string to the pane's shell, so quote every
			// part. Unreachable today (the only non-agent spec is `code` with
			// Args ["."]), but the next agent added to the registry must not
			// have to rediscover it. Mirrors launcher's shellQuote.
			cmd := shellQuoteJoin(append([]string{spec.Bin}, spec.Args...))
			return c.call(ctx, nil, "pane", "run", tab.PaneID, cmd)
		}
		if err := c.startAgent(ctx, tab.PaneID, slot, spec); err != nil &&
			!errors.Is(err, ErrAgentNotReady) {
			// The tab is left in place: a shell in the right directory beats
			// nothing, and nav reports the error.
			return err
		}
		// Reached on success and on ErrAgentNotReady alike — in the latter case
		// the agent is up and waiting on a prompt, so the user must see it.
		return c.call(ctx, nil, "tab", "focus", tab.TabID)
	}
}

// agentTargetFor is targetFor for a slot that is to run an agent. A tab matched
// by its label alone is looked into, because focusing it would report success
// without the agent that was asked for.
func (c *Client) agentTargetFor(ctx context.Context, slot, dir string) (focusTarget, error) {
	target, err := c.targetFor(ctx, slot)
	if err != nil || target.pane != "" {
		return target, err
	}
	return c.staleTabTarget(ctx, slot, dir)
}

// HostsAgent reports whether a launch of slot would find an agent already there,
// by the rule Launch itself uses. A labelled tab without reported panes counts
// as hosting one, since nothing rules it out.
//
// It is wider than Live, which knows an agent by its directory only: Live is the
// list nav shows, and must not gain rows from a tab label.
func (c *Client) HostsAgent(ctx context.Context, slot string) (bool, error) {
	// The directory only selects a free pane, which is no agent either way.
	target, err := c.agentTargetFor(ctx, slot, "")
	if errors.Is(err, ErrNoSession) {
		return false, nil
	}
	return err == nil && target.freePane == "", err
}

// staleTabTarget decides what a launch does about the tabs labelled slot when no
// live agent matched the slot by directory:
//
//   - a pane hosts an agent after all (its cwd maps to another slot id): focus it
//   - a pane is a shell in dir: start the agent there (freePane)
//   - only bridge's own pane, or shells that moved elsewhere: ErrNoSession, so
//     the caller opens a new tab. `agent start` can use neither: it needs an idle
//     shell and takes no cwd
//   - no pane reported: the tab alone, so the caller can focus it but knows of no
//     agent
func (c *Client) staleTabTarget(ctx context.Context, slot, dir string) (focusTarget, error) {
	tabs, err := c.tabList(ctx)
	if err != nil {
		return focusTarget{}, err
	}
	panes, err := c.paneList(ctx)
	if err != nil {
		return focusTarget{}, err
	}
	labelled := map[string]bool{}
	var first, free focusTarget
	for _, tb := range tabs {
		if tb.Label == slot && c.inWorkspace(tb.WorkspaceID) {
			labelled[tb.TabID] = true
			if first.tab == "" {
				first.tab = tb.TabID
			}
		}
	}
	seen := false
	for _, p := range panes {
		if !labelled[p.TabID] {
			continue
		}
		seen = true
		if p.Agent != "" {
			return focusTarget{pane: p.PaneID}, nil
		}
		if free.freePane == "" && p.PaneID != c.ownPane && sameDir(p.Cwd, dir) {
			free = focusTarget{tab: p.TabID, freePane: p.PaneID}
		}
	}
	if free.freePane != "" {
		return free, nil
	}
	if !seen && first.tab != "" {
		return first, nil
	}
	return focusTarget{}, fmt.Errorf("%w: %s", ErrNoSession, slot)
}

// sameDir reports whether a and b name the same directory, directly or through
// a symlink.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// restartAgent starts spec's agent in the free pane of an existing tab and
// focuses that tab.
//
// It tries once. The backoff in startAgent waits for a new shell to settle; a
// busy pane here may be running an editor for hours. It opens no second tab
// either, nor tries another free pane, because another bridge process may be
// starting the slot's agent in this very pane. The user gets the tab and is told why it holds no agent.
func (c *Client) restartAgent(ctx context.Context, t focusTarget, slot string, spec agents.AgentSpec) error {
	args, err := c.startArgs(ctx, t.freePane, slot, spec)
	if err != nil {
		return err
	}
	startErr := c.call(ctx, nil, args...)
	busy := errors.Is(startErr, ErrPaneBusy)
	if startErr != nil && !busy && !errors.Is(startErr, ErrAgentNotReady) {
		return startErr
	}
	if err := c.call(ctx, nil, t.focusArgs()...); err != nil {
		return err
	}
	if busy {
		return fmt.Errorf("focused the existing tab %q, but %s was not started because its pane is busy: %w", slot, spec.Name, startErr)
	}
	return nil
}

// startAgent runs `herdr agent start`, retrying only while the pane reports
// ErrPaneBusy — i.e. it is genuinely still reaching its interactive prompt.
// Every other outcome returns immediately, including ErrAgentNotReady (the
// agent did start and is blocked, which retrying cannot improve) and any
// deterministic failure that a retry would only delay.
func (c *Client) startAgent(ctx context.Context, pane, slot string, spec agents.AgentSpec) error {
	args, err := c.startArgs(ctx, pane, slot, spec)
	if err != nil {
		return err
	}
	base := c.retryDelay
	if base <= 0 {
		base = defaultRetryDelay
	}
	var lastErr error
	for attempt := 0; attempt < startAttempts; attempt++ {
		lastErr = c.call(ctx, nil, args...)
		// Retry ONLY a busy pane. Everything else — a bad --kind, a stale pane
		// id, a missing workspace, a CLI usage error — is deterministic, so
		// repeating it just delays the real error by the whole backoff budget.
		if !errors.Is(lastErr, ErrPaneBusy) {
			return lastErr
		}
		if attempt == startAttempts-1 {
			break // no point sleeping out the backoff after the last try
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(startBackoff(base, attempt)):
		}
	}
	return fmt.Errorf("herdr: pane never became available after %d attempts: %w", startAttempts, lastErr)
}

// startArgs builds the `agent start` command line for spec's agent in pane.
func (c *Client) startArgs(ctx context.Context, pane, slot string, spec agents.AgentSpec) ([]string, error) {
	live, err := c.agentList(ctx)
	if err != nil {
		return nil, err
	}
	taken := make([]string, 0, len(live))
	for _, a := range live {
		if a.Agent != "" {
			taken = append(taken, a.Agent)
		}
	}
	args := []string{"agent", "start", agentName(slot, taken), "--kind", agentKinds[spec.Name], "--pane", pane}
	if len(spec.Args) > 0 {
		args = append(args, "--")
		args = append(args, spec.Args...)
	}
	return args, nil
}

// shellQuoteJoin joins parts into a single shell-safe command string, quoting
// any part that is not already a bare word.
func shellQuoteJoin(parts []string) string {
	q := make([]string, len(parts))
	for i, p := range parts {
		q[i] = shellQuote(p)
	}
	return strings.Join(q, " ")
}

// shellQuote single-quotes s unless every rune is shell-safe.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '_' || r == '-' || r == '.' || r == '/' || r == ':' || r == '@' || r == '+' || r == '=' || r == ',') {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}
