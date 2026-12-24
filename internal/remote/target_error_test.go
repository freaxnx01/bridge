package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

func TestTargetError_Error_FormatsByCause(t *testing.T) {
	authCause := fmt.Errorf("list: %w", &forge.AuthError{
		Forge: "github", Host: "api.github.com", Status: 401, Message: "Bad credentials",
	})
	tests := []struct {
		name     string
		err      *TargetError
		want     string
		wantAuth bool
	}{
		{
			name: "auth failure names the host and the .envrc",
			err:  &TargetError{Forge: "github", Owner: "freaxnx01", Dir: "/r/github/freaxnx01", Err: authCause},
			want: "github/freaxnx01: token rejected by api.github.com (401 Bad credentials)" +
				" — check the token in " + filepath.Join("/r/github/freaxnx01", ".envrc"),
			wantAuth: true,
		},
		{
			name: "transport failure keeps the cause verbatim",
			err:  &TargetError{Forge: "github", Owner: "freaxnx01", Dir: "/r/github/freaxnx01", Err: errors.New("dial tcp: timeout")},
			want: "github/freaxnx01: dial tcp: timeout",
		},
		{
			name: "owner-less target is labelled by forge alone",
			err: &TargetError{Forge: "ado", Dir: "/r/ado", Err: &forge.AuthError{
				Forge: "ado", Host: "dev.azure.com", Status: 401, Message: "denied",
			}},
			want: "ado: token rejected by dev.azure.com (401 denied)" +
				" — check the token in " + filepath.Join("/r/ado", ".envrc"),
			wantAuth: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
			if got := errors.As(error(tc.err), new(*forge.AuthError)); got != tc.wantAuth {
				t.Errorf("errors.As(*forge.AuthError) = %v, want %v", got, tc.wantAuth)
			}
		})
	}
}

// unauthorizedServer answers every request with a 401 and GitHub's wording.
func unauthorizedServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// forgejoRepoServer answers one repo on page 1 and an empty page after, the
// shape ForgejoClient.ListRepos pages until.
func forgejoRepoServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`[{"name":"obsidian-me","default_branch":"main"}]`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// twoTargetRoot lays out a github/acme and a git-forgejo target with tokens in
// the process env, which fetchTargetRepos falls back to when direnv exports
// nothing (as TestRefresh_NoToken_WritesCacheNoNetwork relies on).
func twoTargetRoot(t *testing.T, githubAPI, forgejoAPI string) string {
	t.Helper()
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	mustMkdirEnvrc(t, filepath.Join(root, "git-forgejo"))
	t.Setenv("GH_TOKEN", "gh-tok")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("FORGEJO_TOKEN", "fj-tok")
	t.Setenv("BRIDGE_GITHUB_API", githubAPI)
	t.Setenv("BRIDGE_FORGEJO_API", forgejoAPI)
	return root
}

func TestRefresh_OneTargetUnauthorized_ReturnsOthersAndNamesEnvrc(t *testing.T) {
	gh := unauthorizedServer(t)
	fj := forgejoRepoServer(t)
	root := twoTargetRoot(t, gh.URL, fj.URL)

	repos, err := Refresh(context.Background(), []string{root}, nil,
		filepath.Join(t.TempDir(), "remote.list"), filepath.Join(t.TempDir(), "repo-meta.json"))

	if len(repos) != 1 || repos[0].Name != "obsidian-me" {
		t.Fatalf("repos = %+v, want the one Forgejo repo (a failing forge must not lose the others)", repos)
	}
	if err == nil {
		t.Fatal("err = nil, want the GitHub target's rejection")
	}
	for _, want := range []string{
		"github/acme", "token rejected", "401",
		filepath.Join(root, "github", "acme", ".envrc"),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err.Error(), want)
		}
	}
	if n := len(forge.AuthFailures(err)); n != 1 {
		t.Errorf("AuthFailures = %d, want 1", n)
	}
}

func TestRefresh_TransportAndAuthFailures_ReportsBoth(t *testing.T) {
	gh := unauthorizedServer(t)
	// A closed server: the Forgejo target fails to connect at all, the shape
	// that used to mask a later target's rejection via firstErr.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	dead.Close()
	root := twoTargetRoot(t, gh.URL, dead.URL)

	_, err := Refresh(context.Background(), []string{root}, nil,
		filepath.Join(t.TempDir(), "remote.list"), filepath.Join(t.TempDir(), "repo-meta.json"))

	if err == nil {
		t.Fatal("err = nil, want both targets' failures")
	}
	for _, want := range []string{"forgejo/freax", "github/acme: token rejected"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err.Error(), want)
		}
	}
}
