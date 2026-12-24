package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
)

// envOnlyLookup is a host with no per-owner .envrc: every owner falls back to
// the baseline token, so the preview keeps every repo, as before #498.
func envOnlyLookup(_ []string) ownerTokenLookup { return noOwnerToken }

// passthroughLookup stands in for remote.GitHubTokenIn: alice and bob export
// their own token, any other owner's scope exports none and so answers with
// the token of the env the lookup runs under — what `direnv exec` does.
func passthroughLookup(env []string) ownerTokenLookup {
	return func(_ []string, owner string) (string, bool) {
		switch owner {
		case "alice":
			return "tok-alice", true
		case "bob":
			return "tok-bob", true
		}
		tok := lookupEnvVar(env, "GH_TOKEN")
		return tok, tok != ""
	}
}

func writeDispatchEnv(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(dispatchEnvPath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func eligibleRepo(owner, name string, issue int) dispatch.RepoInput {
	return dispatch.RepoInput{
		Forge: "github", Owner: owner, Name: name,
		Issues: []forge.Issue{{
			Number: issue, Title: "eligible issue",
			Body:    "a real description\n## Implementation Plan\n- step",
			Labels:  []string{"feat"},
			Created: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		}},
	}
}

func previewedRepos(tick dispatch.Tick) map[string]bool {
	seen := map[string]bool{}
	for _, d := range tick.Decisions {
		seen[dispatch.RepoKey(d.Candidate.Owner, d.Candidate.Repo)] = true
	}
	return seen
}

// The preview judges "new owner" exactly as the timer tick does: against
// dispatch.env's GH_TOKEN, never the serve process's own — which on a real
// host is usually unset, and then every owner with an .envrc token read as
// new and its bare-listed repos vanished from the board while the tick
// dispatched them (#498).
func TestNewPreviewTick_JudgesNewOwnerAgainstDispatchEnv(t *testing.T) {
	for _, serveToken := range []string{"", "tok-serve"} {
		t.Run(fmt.Sprintf("serve GH_TOKEN=%q", serveToken), func(t *testing.T) {
			weeklyEnv(t, "0.80", 20)
			writeDispatchConfig(t, `{"budget":{"weekly_cap":0.80},
				"lanes":[{"name":"hitl","repos":["bob/c","*"]}]}`)
			writeDispatchEnv(t, "# the timer's env\nGH_TOKEN=\"tok-alice\"\n")
			t.Setenv("GH_TOKEN", serveToken)
			t.Setenv("GITHUB_TOKEN", "")

			repos := []dispatch.RepoInput{
				eligibleRepo("alice", "a", 1), // dispatch.env's own account, bare-listed
				eligibleRepo("bob", "b", 2),   // second account, only `*` claims it
				eligibleRepo("bob", "c", 3),   // second account, listed as owner/name
				eligibleRepo("carol", "d", 4), // no .envrc token: the tick's env answers
			}
			tick, err := newPreviewTick(fetchWeeklyQuota, passthroughLookup)(context.Background(), repos)
			if err != nil {
				t.Fatalf("newPreviewTick: %v", err)
			}

			got := previewedRepos(tick)
			for key, want := range map[string]bool{
				"alice/a": true, "bob/b": false, "bob/c": true, "carol/d": true,
			} {
				if got[key] != want {
					t.Errorf("%s previewed = %v, want %v (previewed: %v)", key, got[key], want, got)
				}
			}
		})
	}
}

// dispatch.env present but without GH_TOKEN is what the tick sees: no
// baseline, so an owner reached with its own token is new.
func TestNewPreviewTick_DispatchEnvWithoutToken_EveryEnvrcOwnerIsNew(t *testing.T) {
	weeklyEnv(t, "0.80", 20)
	writeDispatchConfig(t, `{"budget":{"weekly_cap":0.80},"lanes":[{"name":"hitl","repos":["*"]}]}`)
	writeDispatchEnv(t, "BRIDGE_PIPELINE_BOTS=bot\n")
	t.Setenv("GH_TOKEN", "tok-alice")

	tick, err := newPreviewTick(fetchWeeklyQuota, passthroughLookup)(context.Background(),
		[]dispatch.RepoInput{eligibleRepo("alice", "a", 1)})
	if err != nil {
		t.Fatalf("newPreviewTick: %v", err)
	}
	if got := previewedRepos(tick); got["alice/a"] {
		t.Errorf("alice/a previewed although the tick has no baseline token: %v", got)
	}
}

func TestReadEnvFile_SystemdSyntax(t *testing.T) {
	path := t.TempDir() + "/dispatch.env"
	body := "# comment\n; also a comment\n\n  GH_TOKEN = 'quoted'  \nPLAIN=v=with=eq\nGH_TOKEN=\"last wins\"\nnot an assignment\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got["GH_TOKEN"] != "last wins" || got["PLAIN"] != "v=with=eq" || len(got) != 2 {
		t.Errorf("readEnvFile = %v", got)
	}
}

// The agent.yml gate is read through the candidate owner's own client: bob's
// file with bob's token, never alice's.
func TestFetchAgentWorkflowWith_ReadsThroughTheOwnersClient(t *testing.T) {
	var mu sync.Mutex
	auth := map[string]string{}
	content := base64.StdEncoding.EncodeToString([]byte("ai-review-ai-merge: true\n"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) > 1 && parts[0] == "repos" {
			mu.Lock()
			auth[parts[1]] = r.Header.Get("Authorization")
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"type":"file","encoding":"base64","content":%q,"sha":"abc"}`, content)
	}))
	t.Cleanup(srv.Close)

	clients := newDispatchClients(nil, "tok-alice", srv.URL, twoOwnerLookup)
	fetch := fetchAgentWorkflowWith(clients)

	if _, found, err := fetch(context.Background(), "bob", "b"); err != nil || !found {
		t.Fatalf("fetch bob/b = found:%v err:%v", found, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := auth["bob"]; !strings.Contains(got, "tok-bob") {
		t.Errorf("bob's agent.yml read with Authorization %q, want bob's token", got)
	}
}
