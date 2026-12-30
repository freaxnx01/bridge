package main

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/dispatchrun"
)

const agentWorkflowPath = ".github/workflows/agent.yml"

func laneGatePath() string { return filepath.Join(cacheRoot(), "lane-gate.json") }

// resolveGate answers, for every repo some autonomous lane claims, whether its
// agent.yml opts into ai-merge, reading through the on-disk memo.
func resolveGate(ctx context.Context, clients *dispatchClients, repos []dispatch.RepoInput,
	lanes []dispatch.Lane, now time.Time) dispatch.GateState {
	return dispatchrun.ResolveGate(ctx, repos, lanes, now, fetchAgentWorkflowWith(clients), laneGatePath())
}

// resolveWorkflowPush answers, for every repo with a candidate whose plan
// writes workflow files, whether its agent.yml lets the pipeline push them.
func resolveWorkflowPush(ctx context.Context, clients *dispatchClients, repos []dispatch.RepoInput,
	retries []dispatch.Candidate) dispatch.WorkflowPushState {
	cands := append(dispatch.CollectCandidates(repos), retries...)
	return dispatchrun.ResolveWorkflowPush(ctx, cands, fetchAgentWorkflowWith(clients))
}

// fetchAgentWorkflowWith is the real fetcher, reading each repo through its own
// owner's client. An unresolvable client is an error rather than "not found":
// both fall back to human review, but only one of them should ever be cached.
func fetchAgentWorkflowWith(clients *dispatchClients) dispatchrun.GateFetcher {
	return func(ctx context.Context, owner, repo string) ([]byte, bool, error) {
		gh := clients.forOwner(owner).gh
		if gh == nil {
			return nil, false, errors.New("no GitHub client available")
		}
		content, _, found, err := gh.GetFile(ctx, owner, repo, agentWorkflowPath)
		return content, found, err
	}
}
