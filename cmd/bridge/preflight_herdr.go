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
// An exec plan replaces the calling shell, exactly as the tmux path does. A run
// plan (what Herdr returns) is executed here, in this process, and the shim is
// then told to do nothing more: the launch already happened and focus has moved
// to the agent's tab, so the calling shell should simply survive.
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

// backendSlotLive reports whether the backend hosts a session for slot.
//
// A failed lookup counts as live. The only caller gates the pre-launch
// `git pull` on this (#90), and pulling under an agent that may well be running
// is worse than skipping a pull that was not needed.
func backendSlotLive(b launcher.Backend, slot string) bool {
	sessions, err := b.Live()
	if err != nil {
		return true
	}
	for _, s := range sessions {
		if s.SlotID == slot {
			return true
		}
	}
	return false
}

// herdrLaunchTimeout bounds a shell-path Herdr launch. Herdr's own busy-pane
// retry budget is ~15.75s (internal/herdr/backend.go), so this leaves room for
// the slowest legitimate launch while keeping a hung Herdr server from blocking
// the user's shell indefinitely.
const herdrLaunchTimeout = 60 * time.Second

// runHerdrLaunch is launchViaBackend with the shell path's context: Ctrl-C
// cancels it and herdrLaunchTimeout caps it. Unlike the tmux path, which execs
// and returns at once, this blocks the calling shell until the launch is done.
func runHerdrLaunch(out io.Writer, b launcher.Backend, slot, dir string, spec agents.AgentSpec) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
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
func herdrOpen(out io.Writer, b launcher.Backend, t launchTarget, noSync bool) error {
	finalizeLaunch(&t, noSync || backendSlotLive(b, t.Slot))
	return runHerdrLaunch(out, b, t.Slot, t.WorkDir, t.Spec)
}

// herdrPickerLaunch is the picker tail under Herdr, mirroring the tmux pickers:
// sync, then launch the default agent, or just cd when none is configured.
//
// A launch failure is returned rather than falling back to `cd`, as the tmux
// pickers do for a failed LaunchArgv — under Herdr a failure means the Herdr
// server is unreachable, which the user needs to hear about.
func herdrPickerLaunch(out io.Writer, b launcher.Backend, repo core.Repo) error {
	slot := slotIDFor(repo, "")
	maybePreLaunchSync(repo.Path, slot, backendSlotLive(b, slot))
	spec, ok := resolveDefaultAgent()
	if !ok {
		return shellbridge.EmitCD(out, repo.Path)
	}
	spec = withClaudeName(spec, repo, "")
	ensureClaudeRelabel(spec, repo, "")
	return runHerdrLaunch(out, b, slot, repo.Path, spec)
}
