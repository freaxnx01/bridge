package main

import (
	"context"
	"fmt"
	"io"

	"github.com/freaxnx01/bridge/internal/agents"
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
