// cmd/bridge/serve_scope.go
package main

import (
	"os"
	"path/filepath"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/scope"
)

// repoScopePath is where this instance's repo scope lives. Same XDG rule as
// dispatchConfigPath, under the bridge-serve directory that already holds
// serve's env file.
func repoScopePath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "bridge-serve", "repos.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "bridge-serve", "repos.json")
}

// scopedRepos wraps a repo discovery with the instance's scope, so a hidden
// repo is missing from /api/repos — the list and the detail alike, and the
// detail is what costs a forge call. The scope is resolved once per discovery,
// not once per repo: a host with sixty clones reads the file once per request,
// and every repo in one response is judged against the same scope.
func scopedRepos(discover func() ([]core.Repo, error), current func() (scope.Scope, error)) func() ([]core.Repo, error) {
	return func() ([]core.Repo, error) {
		repos, err := discover()
		if err != nil {
			return nil, err
		}
		// The read error is the reloader's to log; it answers with the last
		// good scope, and the collector is the one place that shows it.
		s, _ := current()
		out := make([]core.Repo, 0, len(repos))
		for _, r := range repos {
			if s.Allows(r.Forge, r.Owner, r.Name) {
				out = append(out, r)
			}
		}
		return out, nil
	}
}

// scopeSource is the collector's scope reader. A nil reloader yields a nil
// source, which is what puts every repo in scope.
func scopeSource(reloader *scope.Reloader) func() (scope.Scope, error) {
	if reloader == nil {
		return nil
	}
	return reloader.Current
}
