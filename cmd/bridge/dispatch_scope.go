package main

import "github.com/freaxnx01/bridge/internal/dispatch"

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
// The preview runs on serve's per-owner clients, which reach repos the timer's
// single token cannot; filtering to the tick's set keeps their PRs out of the
// gates and their issues out of the verdicts.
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
