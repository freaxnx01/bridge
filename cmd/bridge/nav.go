package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/freaxnx01/bridge/internal/agents"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	imcp "github.com/freaxnx01/bridge/internal/mcp"
	"github.com/freaxnx01/bridge/internal/nav"
	"github.com/freaxnx01/bridge/internal/overview"
	"github.com/freaxnx01/bridge/internal/remote"
)

var navOnce bool

var navCmd = &cobra.Command{
	Use:   "nav",
	Short: "Interactive navigator: pick a repo, then manage its sessions & worktrees",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg := nav.Config{
			ReposRoots:   reposRoots(),
			RemoteCache:  filepath.Join(cacheRoot(), "remote.list"),
			SlotsPath:    filepath.Join(cacheRoot(), "slots.json"),
			RecentPath:   filepath.Join(cacheRoot(), "mru"),
			DefaultAgent: os.Getenv("BRIDGE_DEFAULT_AGENT"),
			AgentArgs:    strings.Fields(os.Getenv("BRIDGE_DEFAULT_AGENT_ARGS")),
			Backend:      selectBackend(os.Getenv, os.Stderr),
			Version:      version,
			DebugKeys:    navDebugPath(),
			Once:         navOnce,
			NameArgs: func(agent string, repo core.Repo, wt, label string) []string {
				// Reuse the open path's claude labelling: prepend -n "<label>" and
				// install the relabel hook so /clear keeps the name. label is empty
				// for normal launches (default "<repo> [<wt>]") and "#123 [<title>]"
				// for issue launches.
				if label == "" {
					label = displayName(repo, wt)
				}
				spec := withClaudeNameLabel(agents.AgentSpec{Name: agent}, label)
				ensureClaudeRelabelLabel(agents.AgentSpec{Name: agent}, label)
				return spec.Args
			},
			Clone: func(ref forge.RepoRef) (core.Repo, error) {
				dir, err := cloneRemoteRepo(ref)
				if err != nil {
					return core.Repo{}, err
				}
				return repoFromClonedRef(reposRoot(), ref, dir), nil
			},
			CreateRepo: func(name, forgeName string, private bool) (core.Repo, error) {
				repo, _, err := createAndClone(context.Background(), name, forgeName, private)
				return repo, err
			},
			FetchIssues: func(ctx context.Context, forgeName, owner, repo string) ([]forge.Issue, error) {
				c := clientFor(forgeName)
				if c == nil {
					return nil, nil
				}
				return c.ListOpenIssues(ctx, owner, repo)
			},
			FetchRemote: func(ctx context.Context) ([]forge.RepoRef, error) {
				return remote.Refresh(ctx, reposRoots(),
					filepath.Join(cacheRoot(), "remote.list"),
					filepath.Join(cacheRoot(), "repo-meta.json"))
			},
			IssueCacheDir: filepath.Join(cacheRoot(), "issues"),
			Environment:   os.Getenv("BRIDGE_ENV"),
			// nav stays on the process-env clientFor: remote.GitHubToken reads only
			// per-owner direnv scopes, so moving it to the MCP resolver would drop
			// the overview for users relying on GH_TOKEN.
			BuildOverview: overviewBuilder(envForges, envResolver),
		}
		return nav.Run(cfg)
	},
}

func init() {
	navCmd.Flags().BoolVar(&navOnce, "once", false, "render one frame to stdout and exit (smoke test, no TTY)")
	rootCmd.AddCommand(navCmd)
}

// navDebugPath resolves BRIDGE_NAV_DEBUG into a key-log file path. "1"/"true"/
// "yes" map to a default temp file; any other non-empty value is used verbatim.
func navDebugPath() string {
	switch v := os.Getenv("BRIDGE_NAV_DEBUG"); v {
	case "":
		return ""
	case "1", "true", "yes":
		return filepath.Join(os.TempDir(), "bridge-nav-keys.log")
	default:
		return v
	}
}

// overviewRepos returns the repos discovered across all configured roots, the
// set the cross-repo overview aggregates.
func overviewRepos() []core.Repo {
	repos, _ := discoverAllRoots()
	return repos
}

// ideasLabDir resolves the ideas-lab idea directory from BRIDGE_IDEAS_LAB
// (pointing at the ideas-lab repo's ideas/ folder). Empty disables that source.
func ideasLabDir() string {
	return os.Getenv("BRIDGE_IDEAS_LAB")
}

// envForges are the forges clientFor can serve; it mirrors the switch in
// issues.go. Read-only lookup table.
var envForges = map[string]bool{"github": true, "gitlab": true, "forgejo": true}

// envResolver resolves a client from the process environment, for the nav TUI
// overview. It returns a nil interface (not a typed nil) when no client is
// configured, so callers' nil checks hold.
func envResolver(forgeName, _ string) imcp.ForgeReader {
	c := clientFor(forgeName)
	if c == nil {
		return nil
	}
	return c
}

// fetchAllOpenIssues pulls open issues for every repo whose forge the resolver
// serves, adapting forge.Issue to overview.Issue. Repos on other forges are
// skipped without counting as failures. A repo with no client or a failing
// listing is a failure: if some attempted repos fail the issues that loaded
// are returned with an *overview.PartialIssuesError, and if all of them fail a
// plain error is returned so overview.Build aborts rather than reporting an
// empty success.
func fetchAllOpenIssues(ctx context.Context, repos []core.Repo, forges map[string]bool, resolve func(forgeName, owner string) imcp.ForgeReader) ([]overview.Issue, error) {
	var (
		out       []overview.Issue
		attempted int
		failed    int
		first     string
	)
	fail := func(r core.Repo, reason string) {
		failed++
		if first == "" {
			first = r.Forge + "/" + r.Owner + "/" + r.Name + ": " + reason
		}
	}

	for _, r := range repos {
		if !forges[r.Forge] {
			continue
		}
		attempted++
		c := resolve(r.Forge, r.Owner)
		if c == nil {
			fail(r, "no client configured")
			continue
		}
		issues, err := c.ListOpenIssues(ctx, r.Owner, r.Name)
		if err != nil {
			fail(r, err.Error())
			continue
		}
		for _, is := range issues {
			out = append(out, overview.Issue{
				Repo:    r.Owner + "/" + r.Name,
				Title:   is.Title,
				URL:     is.URL,
				Labels:  is.Labels,
				Updated: is.Updated,
			})
		}
	}

	switch {
	case attempted == 0:
		return nil, nil
	case failed == attempted:
		return nil, fmt.Errorf("all %d repos failed to list issues; first: %s", attempted, first)
	case failed > 0:
		return out, &overview.PartialIssuesError{Attempted: attempted, Failed: failed, First: first}
	}
	return out, nil
}

// overviewBuilder returns the BuildOverview callback: it discovers the repos
// and aggregates them into one Snapshot, resolving forge clients with resolve
// for the forges it serves.
func overviewBuilder(forges map[string]bool, resolve func(forgeName, owner string) imcp.ForgeReader) func(context.Context) (overview.Snapshot, error) {
	return func(ctx context.Context) (overview.Snapshot, error) {
		repos := overviewRepos()
		return overview.Build(ctx, overview.Config{
			Environment: os.Getenv("BRIDGE_ENV"),
			Repos:       repos,
			IdeasLabDir: ideasLabDir(),
			FetchIssues: func(c context.Context) ([]overview.Issue, error) {
				return fetchAllOpenIssues(c, repos, forges, resolve)
			},
			FetchRoadmap: roadmapFetcher(),
		})
	}
}

// roadmapFetcher returns a FetchRoadmap callback for the board named by
// BRIDGE_PROJECT ("owner/number"), or nil when unset/malformed (roadmap tier
// disabled). The token comes from BRIDGE_PROJECT_TOKEN, falling back to
// GH_TOKEN — it must carry the `project` scope.
func roadmapFetcher() func(ctx context.Context) ([]overview.RoadmapItem, error) {
	owner, number, ok := parseProjectRef(os.Getenv("BRIDGE_PROJECT"))
	if !ok {
		return nil
	}
	tok := os.Getenv("BRIDGE_PROJECT_TOKEN")
	if tok == "" {
		tok = os.Getenv("GH_TOKEN")
	}
	return func(ctx context.Context) ([]overview.RoadmapItem, error) {
		c := forge.NewGithubClient(tok, os.Getenv("BRIDGE_GITHUB_API"))
		items, err := c.ListProjectV2Items(ctx, owner, number)
		if err != nil {
			return nil, err
		}
		out := make([]overview.RoadmapItem, 0, len(items))
		for _, it := range items {
			out = append(out, overview.RoadmapItem{
				Repo:   it.Repo,
				Title:  it.Title,
				URL:    it.URL,
				Status: it.Status,
			})
		}
		return out, nil
	}
}

// parseProjectRef parses "owner/number" (e.g. "freaxnx01/5").
func parseProjectRef(s string) (owner string, number int, ok bool) {
	owner, num, found := strings.Cut(s, "/")
	if !found || owner == "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return owner, n, true
}
