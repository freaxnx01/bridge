package main

import (
	"context"
	"log/slog"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
)

// rollupReader is the forge surface the red-PR check reads a PR's checks
// through.
type rollupReader interface {
	PRCheckRollup(ctx context.Context, owner, repo string, number int) ([]forge.RollupCheck, error)
}

// redPipelinePRs reads the checks of each open pipeline PR (one call per PR)
// and returns the ones whose required checks concluded red. The tick and the
// cockpit preview both go through here, so they free the same slots. A failed
// read keeps the PR's slot: guessing red could put a second PR into a repo
// whose first one is still going.
func redPipelinePRs(ctx context.Context, rr rollupReader, in dispatch.RepoInput, bots []string) map[int]bool {
	var out map[int]bool
	for _, pr := range dispatch.AgentPRs(in, bots) {
		checks, err := rr.PRCheckRollup(ctx, in.Owner, in.Name, pr.Number)
		if err != nil {
			slog.Warn("dispatch: PR checks unreadable, PR keeps its WIP slot",
				"repo", in.Owner+"/"+in.Name, "pr", pr.Number, "error", err)
			continue
		}
		if dispatch.RequiredChecksRed(checks) {
			if out == nil {
				out = map[int]bool{}
			}
			out[pr.Number] = true
		}
	}
	return out
}
