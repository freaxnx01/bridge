package main

import (
	"context"
	"errors"
	"testing"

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

func TestFetchAllOpenIssues(t *testing.T) {
	gh := func(owner, name string) core.Repo { return core.Repo{Forge: "github", Owner: owner, Name: name} }
	ok := &fakeIssueReader{issues: map[string][]forge.Issue{"a": {{Title: "a1", URL: "u", Labels: []string{"bug"}}}}}
	bad := &fakeIssueReader{errs: map[string]error{"b": errors.New("boom")}}

	tests := []struct {
		name        string
		repos       []core.Repo
		readers     map[string]imcp.ForgeReader // by owner; missing => nil client
		wantTitles  []string
		wantPartial *overview.PartialIssuesError // nil => no partial error
		wantAllFail bool
	}{
		{name: "zero repos", repos: nil},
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
			name:        "all fail",
			repos:       []core.Repo{gh("e", "b"), gh("none", "z")},
			readers:     map[string]imcp.ForgeReader{"e": bad},
			wantAllFail: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issues, err := fetchAllOpenIssues(context.Background(), tt.repos, mcpForges, resolverFrom(tt.readers))

			var partial *overview.PartialIssuesError
			switch {
			case tt.wantAllFail:
				if err == nil {
					t.Fatalf("err = nil, want an all-failed error")
				}
				if errors.As(err, &partial) {
					t.Errorf("err is a PartialIssuesError (%v), want a plain error so Build aborts", err)
				}
				if issues != nil {
					t.Errorf("issues = %+v, want nil", issues)
				}
				const wantPrefix = "all 2 repos failed to list issues"
				if got := err.Error(); len(got) < len(wantPrefix) || got[:len(wantPrefix)] != wantPrefix {
					t.Errorf("err = %q, want prefix %q", got, wantPrefix)
				}
				return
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
