package main

import (
	"fmt"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

// tickScopeLookback bounds how far back the preview looks for a fetching tick.
// Past it the timer is not running, and there is no tick to agree with.
const tickScopeLookback = 7 * 24 * time.Hour

// previewScope narrows the preview's inputs to the newest fetching tick's
// repos. With no such tick in the lookback the inputs are returned unscoped.
func previewScope(repos []dispatch.RepoInput, journalDir string, now time.Time) ([]dispatch.RepoInput, error) {
	records, err := dispatch.ReadJournal(journalDir, now.Add(-tickScopeLookback))
	if err != nil {
		return nil, fmt.Errorf("dispatch journal: %w", err)
	}
	scope, ok := lastTickRepos(records)
	if !ok {
		return repos, nil
	}
	return scopeToTick(repos, scope), nil
}

// lastTickRepos returns the repo set the newest fetching tick decided on: the
// repos list of the newest record that has one. A tick outside every window,
// or paused, returns before fetching and journals no list, so those records
// are skipped. ok is false when no record carries a list.
func lastTickRepos(records []dispatch.JournalRecord) ([]string, bool) {
	for i := len(records) - 1; i >= 0; i-- {
		if len(records[i].Repos) > 0 {
			return records[i].Repos, true
		}
	}
	return nil, false
}

// scopeToTick keeps the inputs whose "owner/name" is in scope, in input order.
// The preview runs over serve's repo set, which can hold repos the tick
// skipped (no token for the owner, a failed fetch); filtering to the tick's
// set keeps their PRs out of the gates and their issues out of the verdicts.
func scopeToTick(inputs []dispatch.RepoInput, scope []string) []dispatch.RepoInput {
	in := make(map[string]bool, len(scope))
	for _, r := range scope {
		in[r] = true
	}
	out := make([]dispatch.RepoInput, 0, len(inputs))
	for _, r := range inputs {
		if in[r.Owner+"/"+r.Name] {
			out = append(out, r)
		}
	}
	return out
}
