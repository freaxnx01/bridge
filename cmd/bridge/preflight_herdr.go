package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/freaxnx01/bridge/internal/agents"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/launcher"
	"github.com/freaxnx01/bridge/internal/shellbridge"
)

// launchViaBackend performs a launch on the shell path and emits the shim
// directive that matches the resulting plan.
//
// It is written against launcher.Backend rather than *herdr.Client, so it
// covers that interface's whole plan contract and not just the run plan Herdr
// happens to return today: an exec plan replaces the calling shell, exactly as
// the tmux path does, and a backend that returns neither shape is a bug worth
// an error rather than a silent success with no directive. A run plan (what
// Herdr returns) is executed here, in this process, and the shim is then told
// to do nothing more: the launch already happened and focus has moved to the
// agent's tab, so the calling shell should simply survive.
//
// That "do nothing more" directive is `cancel`, not `noop`: the shim's noop
// case runs `command bridge "$@"` (shims/bridge-shim.sh:40), which would re-run
// the whole command after a successful launch. `cancel` is a silent return 0.
//
// A failed launch writes no directive at all — the error travels up to cobra,
// which reports it on stderr and exits non-zero. There is deliberately no
// fallback to tmux: spawning tmux inside Herdr is the thing this path exists to
// avoid.
func launchViaBackend(ctx context.Context, out io.Writer, b launcher.Backend, slot, dir string, spec agents.AgentSpec) error {
	plan, err := b.Launch(slot, dir, spec)
	if err != nil {
		return err
	}
	if argv := plan.Argv(); len(argv) > 0 {
		return emitLaunch(out, argv)
	}
	run := plan.Run()
	if run == nil {
		return fmt.Errorf("launch %s: backend returned an empty plan", slot)
	}
	if err := run(ctx); err != nil {
		return fmt.Errorf("launch %s: %w", slot, err)
	}
	return shellbridge.EmitCancel(out)
}

// slotBackend is a launcher.Backend that can also tell whether a launch of slot
// would find an agent already running.
type slotBackend interface {
	launcher.Backend
	HostsAgent(ctx context.Context, slot string) (bool, error)
}

// backendSlotLive reports whether the backend hosts an agent for slot, by the
// same rule its Launch uses to reuse one.
//
// A failed lookup counts as live. The only caller gates the pre-launch
// `git pull` on this (#90), and pulling under an agent that may well be running
// is worse than skipping a pull that was not needed. The lookup is capped by
// herdrLookupTimeout, and a failure is reported on notice.
//
// A Herdr tab that outlived its agent is deliberately not live: nothing runs in
// it, so the pull is safe before the launch that follows starts the agent again.
func backendSlotLive(ctx context.Context, notice io.Writer, b slotBackend, slot string) bool {
	lookup, cancel := context.WithTimeout(ctx, herdrLookupTimeout)
	defer cancel()
	hosted, err := b.HostsAgent(lookup, slot)
	if err == nil {
		return hosted
	}
	if lookup.Err() != nil {
		// The CLI's own error is only that it was killed.
		err = fmt.Errorf("no answer from Herdr within %s", herdrLookupTimeout)
	}
	if ctx.Err() == nil {
		fmt.Fprintf(notice, "bridge: pre-launch pull skipped, a live agent cannot be ruled out: %v\n", err)
	}
	return true
}

// skipPreLaunchSync reports whether the pre-launch `git pull` must not run for
// slot. It asks the backend only when the pull is not already disabled.
func skipPreLaunchSync(ctx context.Context, notice io.Writer, b slotBackend, slot string, noSync bool) bool {
	return noSync || os.Getenv("BRIDGE_NO_SYNC") != "" || backendSlotLive(ctx, notice, b, slot)
}

// herdrLookupTimeout bounds the live lookup ahead of the pre-launch pull. It is
// a handful of herdr CLI queries that normally answer in milliseconds, so this
// is ample on a loaded host. A variable so tests need not wait it out.
var herdrLookupTimeout = 5 * time.Second

// herdrLaunchTimeout bounds a shell-path Herdr launch. Herdr's own busy-pane
// retry budget is ~15.75s (internal/herdr/backend.go), so this leaves room for
// the slowest legitimate launch while keeping a hung Herdr server from blocking
// the user's shell indefinitely.
const herdrLaunchTimeout = 60 * time.Second

// announceHerdrLaunch says that a launch is under way, before anything asks
// Herdr. Unlike the tmux path, which execs and returns at once, the Herdr path
// blocks the calling shell until the launch is done.
//
// That wait is otherwise invisible: this process's stdout is captured by the
// shim's command substitution and the herdr child's output is swallowed by the
// backend, so the one-line notice is all that distinguishes a slow launch from
// a hung shell. It goes to notice (stderr for the real caller), which the shim
// does not capture.
func announceHerdrLaunch(notice io.Writer, slot string, spec agents.AgentSpec) {
	fmt.Fprintf(notice, "bridge: opening or focusing %s in Herdr with %s (starting an agent can take a few seconds)…\n", slot, spec.Name)
}

// runHerdrLaunch is launchViaBackend capped by herdrLaunchTimeout. ctx carries
// the caller's Ctrl-C.
//
// An interrupt or a timeout after the tab was created leaves that tab behind
// with no agent, the same way a failed `agent start` does
// (internal/herdr/backend.go): a shell in the right directory beats tearing
// down the user's work area, and the next launch of the slot reuses that tab.
func runHerdrLaunch(ctx context.Context, out io.Writer, b launcher.Backend, slot, dir string, spec agents.AgentSpec) error {
	ctx, cancel := context.WithTimeout(ctx, herdrLaunchTimeout)
	defer cancel()
	return launchViaBackend(ctx, out, b, slot, dir, spec)
}

// herdrOpen is the `bridge <repo>` / `bridge open <repo>` tail under Herdr.
//
// The pre-launch sync is suppressed whenever the backend reports the slot live:
// finalizeLaunch's own live check asks tmux, which under Herdr always says no,
// so without this a reattach would `git pull` under the running agent — the
// thing #90 guards against.
func herdrOpen(out, notice io.Writer, b slotBackend, t launchTarget, noSync bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	announceHerdrLaunch(notice, t.Slot, t.Spec)
	skipSync := skipPreLaunchSync(ctx, notice, b, t.Slot, noSync)
	if err := ctx.Err(); err != nil {
		return err
	}
	finalizeLaunch(&t, skipSync)
	return runHerdrLaunch(ctx, out, b, t.Slot, t.WorkDir, t.Spec)
}

// herdrPickerLaunch is the picker tail under Herdr, mirroring the tmux pickers:
// sync, then launch the default agent, or just cd when none is configured.
//
// A launch failure is returned rather than falling back to `cd`, as the tmux
// pickers do for a failed LaunchArgv — under Herdr a failure means the Herdr
// server is unreachable, which the user needs to hear about.
func herdrPickerLaunch(out, notice io.Writer, b slotBackend, repo core.Repo) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	slot := slotIDFor(repo, "")
	spec, ok := resolveDefaultAgent()
	if ok {
		announceHerdrLaunch(notice, slot, spec)
	}
	skipSync := skipPreLaunchSync(ctx, notice, b, slot, false)
	if err := ctx.Err(); err != nil {
		return err
	}
	maybePreLaunchSync(repo.Path, slot, skipSync)
	if !ok {
		return shellbridge.EmitCD(out, repo.Path)
	}
	spec = withClaudeName(spec, repo, "")
	ensureClaudeRelabel(spec, repo, "")
	return runHerdrLaunch(ctx, out, b, slot, repo.Path, spec)
}
