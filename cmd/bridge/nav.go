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
			// nav resolves from the process env alone: it runs in the user's shell,
			// where the repo's direnv scope is already exported, so the per-owner
			// direnv lookups bridge serve / bridge mcp serve chain in front (see
			// overviewClientResolver) would only add a subprocess per owner.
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

// envResolver resolves a client from the process environment (GH_TOKEN,
// GITLAB_TOKEN, FORGEJO_TOKEN and their BRIDGE_*_API bases). It returns a nil
// interface (not a typed nil) when no client is configured, so callers' nil
// checks hold.
func envResolver(forgeName, _ string) imcp.ForgeReader {
	c := clientFor(forgeName)
	if c == nil {
		return nil
	}
	return c
}

// overviewClientResolver chains primary (the MCP tools' per-owner direnv
// resolver) in front of envResolver: direnv wins wherever it has a target —
// that is the #324 fix, since a bridge-mcp/bridge serve unit has no forge
// tokens in its own environment — and the process env still covers what direnv
// does not, namely GitLab repos and deployments configured purely through
// environment variables.
func overviewClientResolver(primary func(forgeName, owner string) imcp.ForgeReader) func(forgeName, owner string) imcp.ForgeReader {
	return func(forgeName, owner string) imcp.ForgeReader {
		if c := primary(forgeName, owner); c != nil {
			return c
		}
		return envResolver(forgeName, owner)
	}
}

// issueFetchTally records why repos are missing from an issue fetch. A repo
// the resolver has no client for is a *configuration* gap (skipped), a repo
// whose listing errored is a failure — only failures can abort the overview.
type issueFetchTally struct {
	listed       int    // repos a client listed successfully
	failed       int    // listings that returned an error
	unconfigured int    // repos on a served forge with no client configured
	firstMissing string // first repo missing from the result, either cause
	firstFailure string // first repo whose listing errored
}

// skip records a repo the resolver has no client for.
func (t *issueFetchTally) skip(r core.Repo) {
	t.unconfigured++
	t.noteMissing(repoReason(r, "no client configured"))
}

// fail records a repo whose listing returned err.
func (t *issueFetchTally) fail(r core.Repo, err error) {
	t.failed++
	reason := repoReason(r, err.Error())
	t.noteMissing(reason)
	if t.firstFailure == "" {
		t.firstFailure = reason
	}
}

func (t *issueFetchTally) noteMissing(reason string) {
	if t.firstMissing == "" {
		t.firstMissing = reason
	}
}

// abortErr returns the error that must abort the build — every repo that had a
// client failed to list, so the result is empty for a reason worth surfacing —
// or nil when what did load is worth keeping. Unconfigured repos never abort:
// an overview with no forge access at all still has its Inbox and Roadmap tiers.
func (t issueFetchTally) abortErr() error {
	attempted := t.listed + t.failed
	if t.failed == 0 || t.failed < attempted {
		return nil
	}
	return fmt.Errorf("all %d repos failed to list issues; first: %s", attempted, t.firstFailure)
}

// partialErr reports the repos missing from the result, or nil when none are.
func (t issueFetchTally) partialErr() *overview.PartialIssuesError {
	missing := t.failed + t.unconfigured
	if missing == 0 {
		return nil
	}
	return &overview.PartialIssuesError{Attempted: t.listed + missing, Failed: missing, First: t.firstMissing}
}

func repoReason(r core.Repo, reason string) string {
	return r.Forge + "/" + r.Owner + "/" + r.Name + ": " + reason
}

// fetchAllOpenIssues pulls open issues for every repo whose forge the resolver
// serves, adapting forge.Issue to overview.Issue. Repos on other forges are
// skipped silently. Repos the resolver has no client for, and repos whose
// listing fails, are reported with an *overview.PartialIssuesError alongside
// the issues that did load, so overview.Build degrades. Only a fetch where
// every repo that had a client failed returns a plain error, aborting the build
// rather than reporting an empty success.
func fetchAllOpenIssues(ctx context.Context, repos []core.Repo, forges map[string]bool, resolve func(forgeName, owner string) imcp.ForgeReader) ([]overview.Issue, error) {
	var (
		out   []overview.Issue
		tally issueFetchTally
	)
	for _, r := range repos {
		if !forges[r.Forge] {
			continue
		}
		c := resolve(r.Forge, r.Owner)
		if c == nil {
			tally.skip(r)
			continue
		}
		issues, err := c.ListOpenIssues(ctx, r.Owner, r.Name)
		if err != nil {
			tally.fail(r, err)
			continue
		}
		tally.listed++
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

	if err := tally.abortErr(); err != nil {
		return nil, err
	}
	if partial := tally.partialErr(); partial != nil {
		return out, partial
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
