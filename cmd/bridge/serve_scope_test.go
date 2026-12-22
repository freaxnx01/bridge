package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/scope"
)

func TestRepoScopePath_XDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x")

	if got, want := repoScopePath(), filepath.Join("/x", "bridge-serve", "repos.json"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestRepoScopePath_NoXDG_UsesHomeConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/h")

	if got, want := repoScopePath(), filepath.Join("/h", ".config", "bridge-serve", "repos.json"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// fixedScope is a scope reader answering the same scope every time, as the
// reloader does between edits to the file.
func fixedScope(s scope.Scope) func() (scope.Scope, error) {
	return func() (scope.Scope, error) { return s, nil }
}

func TestScopedRepos_FiltersOutOfScope(t *testing.T) {
	all := []core.Repo{
		{Forge: "github", Owner: "freaxnx01", Name: "bridge"},
		{Forge: "github", Owner: "freaxnx01", Name: "StringKing"},
		{Forge: "azdo", Owner: "org", Name: "p"},
	}
	s := scope.Scope{Exclude: []string{"github:freaxnx01/*"}, Include: []string{"github:freaxnx01/bridge"}}

	got, err := scopedRepos(func() ([]core.Repo, error) { return all, nil }, fixedScope(s))()

	if err != nil || len(got) != 2 || got[0].Name != "bridge" || got[1].Name != "p" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestScopedRepos_DiscoveryError_IsReturned(t *testing.T) {
	want := errors.New("boom")

	_, err := scopedRepos(func() ([]core.Repo, error) { return nil, want }, fixedScope(scope.Scope{}))()

	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

// One read per discovery, not per repo: /api/repos on a host with sixty
// clones must not read and parse the scope file sixty times.
func TestScopedRepos_ReadsTheScopeOncePerDiscovery(t *testing.T) {
	all := []core.Repo{
		{Forge: "github", Owner: "o", Name: "a"},
		{Forge: "github", Owner: "o", Name: "b"},
		{Forge: "github", Owner: "o", Name: "c"},
	}
	reads := 0
	discover := scopedRepos(func() ([]core.Repo, error) { return all, nil }, func() (scope.Scope, error) {
		reads++
		return scope.Scope{}, nil
	})

	if _, err := discover(); err != nil {
		t.Fatalf("discover: %v", err)
	}

	if reads != 1 {
		t.Fatalf("scope reads = %d for %d repos, want 1", reads, len(all))
	}
}

func TestReposDetail_HiddenRepo_404WithoutForgeCall(t *testing.T) {
	calls := 0
	all := []core.Repo{{Forge: "github", Owner: "freaxnx01", Name: "StringKing"}}
	s := scope.Scope{Exclude: []string{"github:freaxnx01/*"}}
	h := &api.ReposHandler{
		Discover: scopedRepos(func() ([]core.Repo, error) { return all, nil }, fixedScope(s)),
		Issues: func(context.Context, string, string, string) ([]forge.Issue, error) {
			calls++
			return nil, nil
		},
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/repos/freaxnx01/StringKing", nil))

	if rec.Code != http.StatusNotFound || calls != 0 {
		t.Fatalf("code = %d, forge calls = %d; want 404 and 0", rec.Code, calls)
	}
}

func TestScopeSource_NilReloader_NoSource(t *testing.T) {
	if scopeSource(nil) != nil {
		t.Fatal("a nil reloader must leave the collector without a scope source")
	}
}

func TestScopeSource_Reloader_ReadsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repos.json")
	read := scopeSource(&scope.Reloader{Path: path})

	s, err := read()

	if err != nil || s.Active() {
		t.Fatalf("got %+v, %v; want an inactive scope for a missing file", s, err)
	}
}
