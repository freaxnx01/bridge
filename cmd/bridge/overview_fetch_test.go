package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	imcp "github.com/freaxnx01/bridge/internal/mcp"
	"github.com/freaxnx01/bridge/internal/overview"
)

// fakeIssueReader is a hand-rolled imcp.ForgeReader whose ListOpenIssues is
// driven per repo name: an entry in errs fails, otherwise issues is returned.
type fakeIssueReader struct {
	issues map[string][]forge.Issue
	errs   map[string]error
}

func (f *fakeIssueReader) Name() string { return "github" }

func (f *fakeIssueReader) ListRepos(context.Context, string) ([]forge.RepoRef, error) {
	return nil, nil
}

func (f *fakeIssueReader) ListOpenIssues(_ context.Context, _, repo string) ([]forge.Issue, error) {
	if err, ok := f.errs[repo]; ok {
		return nil, err
	}
	return f.issues[repo], nil
}

// resolverFrom maps an owner to its reader; an unknown owner yields a nil
// interface, modelling a target with no token configured.
func resolverFrom(readers map[string]imcp.ForgeReader) func(forgeName, owner string) imcp.ForgeReader {
	return func(_, owner string) imcp.ForgeReader {
		if r, ok := readers[owner]; ok {
			return r
		}
		return nil
	}
}

// mkRepos creates the discovery layout for each "<forge>/<owner>/<name>" spec
// under root, so discoverAllRoots finds them.
func mkRepos(t *testing.T, root string, specs ...string) {
	t.Helper()
	for _, spec := range specs {
		forgeName, rest, _ := strings.Cut(spec, "/")
		owner, name, _ := strings.Cut(rest, "/")
		var dir string
		switch forgeName {
		case "github":
			dir = filepath.Join(root, "github", owner, "public", name, ".git")
		case "gitlab":
			dir = filepath.Join(root, "gitlab", owner, name, ".git")
		default:
			t.Fatalf("mkRepos: unsupported forge %q", forgeName)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkRepos %s: %v", spec, err)
		}
	}
}

func TestFetchAllOpenIssues(t *testing.T) {
	gh := func(owner, name string) core.Repo { return core.Repo{Forge: "github", Owner: owner, Name: name} }
	gl := func(owner, name string) core.Repo { return core.Repo{Forge: "gitlab", Owner: owner, Name: name} }
	ok := &fakeIssueReader{issues: map[string][]forge.Issue{"a": {{Title: "a1", URL: "u", Labels: []string{"bug"}}}}}
	bad := &fakeIssueReader{errs: map[string]error{"b": errors.New("boom"), "c": errors.New("boom")}}
	// mcpOnly is the forge set the MCP token resolver alone can serve; the
	// overview resolves over envForges(), which adds gitlab.
	mcpOnly := map[string]bool{"github": true, "forgejo": true}

	tests := []struct {
		name        string
		repos       []core.Repo
		forges      map[string]bool             // nil => envForges()
		readers     map[string]imcp.ForgeReader // by owner; missing => nil client
		wantTitles  []string
		wantPartial *overview.PartialIssuesError // nil => no partial error
	}{
		{name: "zero repos"},
		{name: "unsupported forge skipped", repos: []core.Repo{{Forge: "ado", Owner: "p", Name: "x"}}},
		{
			name:        "nil client",
			repos:       []core.Repo{gh("o", "a"), gh("none", "z")},
			readers:     map[string]imcp.ForgeReader{"o": ok},
			wantTitles:  []string{"a1"},
			wantPartial: &overview.PartialIssuesError{Attempted: 2, Failed: 1, First: "github/none/z: no client configured"},
		},
		{
			name:        "list error",
			repos:       []core.Repo{gh("o", "a"), gh("e", "b")},
			readers:     map[string]imcp.ForgeReader{"o": ok, "e": bad},
			wantTitles:  []string{"a1"},
			wantPartial: &overview.PartialIssuesError{Attempted: 2, Failed: 1, First: "github/e/b: boom"},
		},
		{
			name:        "mixed success",
			repos:       []core.Repo{gh("o", "a"), gh("e", "b"), gh("none", "z"), {Forge: "ado", Owner: "p", Name: "x"}},
			readers:     map[string]imcp.ForgeReader{"o": ok, "e": bad},
			wantTitles:  []string{"a1"},
			wantPartial: &overview.PartialIssuesError{Attempted: 3, Failed: 2, First: "github/e/b: boom"},
		},
		{
			name:       "gitlab repo listed like any other forge",
			repos:      []core.Repo{gl("o", "a")},
			readers:    map[string]imcp.ForgeReader{"o": ok},
			wantTitles: []string{"a1"},
		},
		{
			name:    "gitlab skipped silently when the forge set excludes it",
			repos:   []core.Repo{gl("o", "a")},
			forges:  mcpOnly,
			readers: map[string]imcp.ForgeReader{"o": ok},
		},
		{
			// No target resolves (no .envrc scopes, no GH_TOKEN): a configuration
			// state, so the overview degrades and keeps its forge-free tiers.
			name:        "no client anywhere degrades instead of aborting",
			repos:       []core.Repo{gh("o", "a"), gh("p", "b")},
			wantPartial: &overview.PartialIssuesError{Attempted: 2, Failed: 2, First: "github/o/a: no client configured"},
		},
		{
			// Every listing failing degrades like any other partial fetch: the
			// error says the tier is empty for a reason, and Build keeps the
			// forge-free tiers instead of discarding the whole snapshot.
			name:        "every listing fails degrades instead of aborting",
			repos:       []core.Repo{gh("e", "b"), gh("e", "c")},
			readers:     map[string]imcp.ForgeReader{"e": bad},
			wantPartial: &overview.PartialIssuesError{Attempted: 2, Failed: 2, First: "github/e/b: boom"},
		},
		{
			name:        "every listing fails beside an unconfigured repo",
			repos:       []core.Repo{gh("e", "b"), gh("e", "c"), gh("none", "z")},
			readers:     map[string]imcp.ForgeReader{"e": bad},
			wantPartial: &overview.PartialIssuesError{Attempted: 3, Failed: 3, First: "github/e/b: boom"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forges := tt.forges
			if forges == nil {
				forges = envForges()
			}
			issues, err := fetchAllOpenIssues(context.Background(), tt.repos, forges, resolverFrom(tt.readers))

			var partial *overview.PartialIssuesError
			switch {
			case tt.wantPartial != nil:
				if !errors.As(err, &partial) {
					t.Fatalf("err = %v, want a *PartialIssuesError", err)
				}
				if *partial != *tt.wantPartial {
					t.Errorf("partial = %+v, want %+v", *partial, *tt.wantPartial)
				}
			default:
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
			}

			if len(issues) != len(tt.wantTitles) {
				t.Fatalf("issues = %+v, want %d titles %v", issues, len(tt.wantTitles), tt.wantTitles)
			}
			for i, want := range tt.wantTitles {
				if issues[i].Title != want {
					t.Errorf("issues[%d].Title = %q, want %q", i, issues[i].Title, want)
				}
			}
			if len(issues) > 0 && issues[0].Repo != "o/a" {
				t.Errorf("issues[0].Repo = %q, want %q", issues[0].Repo, "o/a")
			}
		})
	}
}

func TestEnvResolver_NoClient_ReturnsNilInterface(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("BRIDGE_GITHUB_API", "")
	if r := envResolver("github", "anyone"); r != nil {
		t.Fatalf("envResolver = %#v, want nil interface", r)
	}
}

func TestOverviewClientResolver_PrefersPrimaryAndFallsBackToProcessEnv(t *testing.T) {
	for _, v := range []string{"GH_TOKEN", "BRIDGE_GITHUB_API", "GITLAB_TOKEN", "BRIDGE_GITLAB_API"} {
		t.Setenv(v, "")
	}
	direnv := &fakeIssueReader{}
	resolve := overviewClientResolver(func(forgeName, owner string) imcp.ForgeReader {
		if forgeName == "github" && owner == "scoped" {
			return direnv
		}
		return nil
	})

	if got := resolve("github", "scoped"); got != direnv {
		t.Errorf("resolve(github, scoped) = %#v, want the per-owner direnv client", got)
	}
	if got := resolve("github", "unscoped"); got != nil {
		t.Errorf("resolve(github, unscoped) = %#v, want nil when neither source configures a client", got)
	}

	t.Setenv("GITLAB_TOKEN", "glpat-test")
	if got := resolve("gitlab", "anyone"); got == nil {
		t.Error("resolve(gitlab, anyone) = nil with GITLAB_TOKEN set, want the process-env client")
	}
	t.Setenv("GH_TOKEN", "gh-test")
	if got := resolve("github", "unscoped"); got == nil {
		t.Error("resolve(github, unscoped) = nil with GH_TOKEN set, want the process-env client")
	}
}

func TestOverviewBuilder_RanksResolvedReposAndRecordsTheRest(t *testing.T) {
	root := t.TempDir()
	mkRepos(t, root, "github/o/a", "gitlab/g/b")
	t.Setenv("BRIDGE_BASE", root)
	t.Setenv("BRIDGE_IDEAS_LAB", "")
	t.Setenv("BRIDGE_PROJECT", "")

	ok := &fakeIssueReader{issues: map[string][]forge.Issue{
		"a": {{Title: "ranked", URL: "u", Labels: []string{"value/4", "effort/2"}}},
	}}
	build := overviewBuilder(envForges(), resolverFrom(map[string]imcp.ForgeReader{"o": ok}))

	snap, err := build(context.Background())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(snap.Ranked) != 1 || snap.Ranked[0].Title != "ranked" {
		t.Fatalf("ranked = %+v, want the one resolved repo's issue", snap.Ranked)
	}
	if snap.IssuesSkipped != 1 || !strings.Contains(snap.IssuesErr, "gitlab/g/b") {
		t.Errorf("IssuesSkipped = %d, IssuesErr = %q, want the unresolved repo recorded", snap.IssuesSkipped, snap.IssuesErr)
	}
}

// TestBuildMCPDeps_Overview_SeesGitLabViaProcessEnv guards the wiring both
// /api/overview (bridge serve) and cross_forge_status (bridge mcp serve) share:
// the overview resolves with the tools' per-owner resolver, and still falls
// back to the process environment, which is the only source for GitLab repos
// and for env-configured deployments.
func TestBuildMCPDeps_Overview_SeesGitLabViaProcessEnv(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v4/projects/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`[{"iid":1,"title":"gl issue","web_url":"u","labels":["value/4","effort/2"]}]`))
	}))
	defer srv.Close()

	root := t.TempDir()
	mkRepos(t, root, "gitlab/g/b", "github/o/a")
	t.Setenv("BRIDGE_BASE", root)
	t.Setenv("BRIDGE_IDEAS_LAB", "")
	t.Setenv("BRIDGE_PROJECT", "")
	t.Setenv("GITLAB_TOKEN", "glpat-test")
	t.Setenv("BRIDGE_GITLAB_API", srv.URL)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("BRIDGE_GITHUB_API", "")
	t.Setenv("BRIDGE_AUDIT_LOG_PATH", filepath.Join(t.TempDir(), "audit.jsonl"))

	deps, err := buildMCPDeps()
	if err != nil {
		t.Fatalf("buildMCPDeps: %v", err)
	}
	snap, err := deps.BuildOverview(context.Background())
	if err != nil {
		t.Fatalf("BuildOverview: %v", err)
	}
	if len(snap.Ranked) != 1 || snap.Ranked[0].Repo != "g/b" {
		t.Fatalf("ranked = %+v, want the gitlab repo's issue", snap.Ranked)
	}
	// The github repo has neither a direnv scope nor GH_TOKEN: a skip, not an abort.
	if snap.IssuesSkipped != 1 || !strings.Contains(snap.IssuesErr, "github/o/a") {
		t.Errorf("IssuesSkipped = %d, IssuesErr = %q, want the unconfigured github repo recorded", snap.IssuesSkipped, snap.IssuesErr)
	}
}

// TestOverview_EveryListingFails_KeepsInboxAndRoadmap drives the whole path
// /api/overview and cross_forge_status share: when every repo's listing fails,
// the snapshot still carries its forge-free tiers and names the failure, and
// the endpoint answers 200 rather than 500.
func TestOverview_EveryListingFails_KeepsInboxAndRoadmap(t *testing.T) {
	ideas := t.TempDir()
	if err := os.WriteFile(filepath.Join(ideas, "idea.md"), []byte("# An idea\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repos := []core.Repo{{Forge: "github", Owner: "e", Name: "b"}, {Forge: "github", Owner: "e", Name: "c"}}
	bad := &fakeIssueReader{errs: map[string]error{"b": errors.New("boom"), "c": errors.New("boom")}}
	build := func(ctx context.Context) (overview.Snapshot, error) {
		return overview.Build(ctx, overview.Config{
			IdeasLabDir: ideas,
			FetchIssues: func(c context.Context) ([]overview.Issue, error) {
				return fetchAllOpenIssues(c, repos, envForges(), resolverFrom(map[string]imcp.ForgeReader{"e": bad}))
			},
			FetchRoadmap: func(context.Context) ([]overview.RoadmapItem, error) {
				return []overview.RoadmapItem{{Repo: "o/r", Title: "board item", Status: "Todo"}}, nil
			},
		})
	}

	rec := httptest.NewRecorder()
	(&api.OverviewHandler{Build: build}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s; want 200", rec.Code, rec.Body)
	}
	var snap overview.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(snap.Inbox) != 1 || snap.Inbox[0].Title != "An idea" {
		t.Errorf("Inbox = %+v, want the ideas-lab capture", snap.Inbox)
	}
	if len(snap.Roadmap) != 1 || snap.Roadmap[0].Title != "board item" {
		t.Errorf("Roadmap = %+v, want the board item", snap.Roadmap)
	}
	if snap.IssuesSkipped != 2 || !strings.Contains(snap.IssuesErr, "2 of 2 repos") {
		t.Errorf("IssuesSkipped = %d, IssuesErr = %q, want every repo recorded as missing", snap.IssuesSkipped, snap.IssuesErr)
	}
}
