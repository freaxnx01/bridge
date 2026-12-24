package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/usage"
)

// writeFakeGithubRepos creates one discoverable `github/<owner>/public/<name>`
// checkout per owner/name pair under a single temp root.
func writeFakeGithubRepos(t *testing.T, repos map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for owner, name := range repos {
		if err := os.MkdirAll(filepath.Join(root, "github", owner, "public", name, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// ownerAPI is the fake GitHub API the per-owner tests read through. It answers
// the three list endpoints for any repo and records the Authorization header
// each owner's reads carried.
type ownerAPI struct {
	srv *httptest.Server

	mu    sync.Mutex
	auth  map[string]string // owner -> Authorization header
	paths []string
}

func newOwnerAPI(t *testing.T) *ownerAPI {
	t.Helper()
	a := &ownerAPI{auth: map[string]string{}}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		a.mu.Lock()
		a.paths = append(a.paths, r.Method+" "+r.URL.Path)
		if len(parts) > 1 && parts[0] == "repos" {
			a.auth[parts[1]] = r.Header.Get("Authorization")
		}
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments") {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1,"body":"x","created_at":"2026-07-01T00:00:00Z"}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *ownerAPI) authFor(owner string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.auth[owner]
}

func (a *ownerAPI) sawPathPrefix(prefix string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.paths {
		if strings.Contains(p, prefix) {
			return true
		}
	}
	return false
}

// twoOwnerLookup gives alice the env token and bob its own; carol has none.
func twoOwnerLookup(_ []string, owner string) (string, bool) {
	switch owner {
	case "alice":
		return "tok-alice", true
	case "bob":
		return "tok-bob", true
	}
	return "", false
}

// noOwnerToken is the lookup on a host with no per-owner .envrc: every owner
// falls back to dispatch.env's GH_TOKEN, which is the pre-#498 behaviour the
// existing dispatch tests assert.
func noOwnerToken(_ []string, _ string) (string, bool) { return "", false }

// envDispatchClients builds the resolver the existing dispatch tests expect:
// the env token for every owner, nothing per owner.
func envDispatchClients() *dispatchClients {
	return newDispatchClients(nil, os.Getenv("GH_TOKEN"), os.Getenv("BRIDGE_GITHUB_API"), noOwnerToken)
}

// readerAlways is the single-reader form collectRetries' own tests use.
func readerAlways(gh retryReader) func(string) retryReader {
	return func(string) retryReader { return gh }
}

func inputFor(ins []dispatch.RepoInput, owner, name string) bool {
	for _, in := range ins {
		if in.Owner == owner && in.Name == name {
			return true
		}
	}
	return false
}

func TestFetchRepoInputs_TwoOwnersTwoTokens_EachReadWithItsOwn(t *testing.T) {
	api := newOwnerAPI(t)
	t.Setenv("BRIDGE_REPOS_ROOT", writeFakeGithubRepos(t, map[string]string{"alice": "a", "bob": "b"}))
	setDispatchFlags(t, false, false)

	clients := newDispatchClients(nil, "tok-alice", api.srv.URL, twoOwnerLookup)
	lanes := []dispatch.Lane{{Name: "reviewed", Repos: []string{"bob/b"}}}

	ins, err := fetchRepoInputs(context.Background(), clients, lanes, nil)
	if err != nil {
		t.Fatalf("fetchRepoInputs: %v", err)
	}

	if !inputFor(ins, "alice", "a") || !inputFor(ins, "bob", "b") {
		t.Fatalf("want both owners' repos, got %+v", ins)
	}
	if got := api.authFor("alice"); got != "Bearer tok-alice" {
		t.Errorf("alice read with %q", got)
	}
	if got := api.authFor("bob"); got != "Bearer tok-bob" {
		t.Errorf("bob read with %q, want its own token", got)
	}
}

func TestFetchRepoInputs_OwnerWithoutToken_SkippedOthersKept(t *testing.T) {
	api := newOwnerAPI(t)
	t.Setenv("BRIDGE_REPOS_ROOT", writeFakeGithubRepos(t,
		map[string]string{"alice": "a", "bob": "b", "carol": "c"}))
	setDispatchFlags(t, false, false)

	// No env token at all: carol resolves no client, and alice and bob are both
	// reached with their own, so both are listed by owner/name.
	clients := newDispatchClients(nil, "", api.srv.URL, twoOwnerLookup)
	lanes := []dispatch.Lane{{Name: "reviewed", Repos: []string{"alice/a", "bob/b"}}}

	ins, err := fetchRepoInputs(context.Background(), clients, lanes, nil)
	if err != nil {
		t.Fatalf("fetchRepoInputs: %v", err)
	}

	if !inputFor(ins, "alice", "a") || !inputFor(ins, "bob", "b") {
		t.Errorf("a tokenless owner must not stop the others: %+v", ins)
	}
	if inputFor(ins, "carol", "c") {
		t.Errorf("carol has no token and must be skipped: %+v", ins)
	}
	if api.sawPathPrefix("/repos/carol/") {
		t.Error("a tokenless owner must cost no request")
	}
}

func TestFetchRepoInputs_NewOwnerListedOnlyByBareStar_NotFetched(t *testing.T) {
	api := newOwnerAPI(t)
	t.Setenv("BRIDGE_REPOS_ROOT", writeFakeGithubRepos(t, map[string]string{"alice": "a", "bob": "b"}))
	setDispatchFlags(t, false, false)

	clients := newDispatchClients(nil, "tok-alice", api.srv.URL, twoOwnerLookup)
	lanes := []dispatch.Lane{{Name: "hitl", Repos: []string{"*"}}}

	ins, err := fetchRepoInputs(context.Background(), clients, lanes, nil)
	if err != nil {
		t.Fatalf("fetchRepoInputs: %v", err)
	}

	if !inputFor(ins, "alice", "a") {
		t.Errorf("the env owner still dispatches: %+v", ins)
	}
	if inputFor(ins, "bob", "b") {
		t.Errorf("a bare pattern must not opt a new owner in: %+v", ins)
	}
	if api.sawPathPrefix("/repos/bob/") {
		t.Error("an owner that is not opted in must cost no request")
	}
}

func TestApplyDecisions_SecondOwner_LabelsWithThatOwnersToken(t *testing.T) {
	api := newOwnerAPI(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AGENT_WORKFLOW_HOST_CONF", filepath.Join(t.TempDir(), "absent.conf"))

	cfg := dispatch.DefaultConfig()
	lane := dispatch.Lane{Name: "reviewed", Repos: []string{"bob/b"},
		Windows: []dispatch.Span{{From: "00:00", To: "00:00"}}}
	cfg.Lanes = []dispatch.Lane{lane}

	ds := []dispatch.Decision{{Candidate: dispatch.Candidate{
		Owner: "bob", Repo: "b", Issue: forge.Issue{Number: 7}, Lane: lane}, Dispatch: true}}
	clients := newDispatchClients(nil, "tok-alice", api.srv.URL, twoOwnerLookup)

	if err := applyDecisions(context.Background(), ds, dispatch.State{},
		dispatch.Timing{Now: time.Now()}, cfg, clients); err != nil {
		t.Fatalf("applyDecisions: %v", err)
	}

	if got := api.authFor("bob"); got != "Bearer tok-bob" {
		t.Errorf("the label write used %q, want bob's own token", got)
	}
	ledger, err := usage.LoadLedger(dispatchLedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Runs) != 1 {
		t.Errorf("the dispatch must be booked: %+v", ledger.Runs)
	}
}

func TestApplyDecisions_OwnerWithoutClient_SkippedNotBooked(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AGENT_WORKFLOW_HOST_CONF", filepath.Join(t.TempDir(), "absent.conf"))

	cfg := dispatch.DefaultConfig()
	lane := dispatch.Lane{Name: "hitl", Repos: []string{"*"},
		Windows: []dispatch.Span{{From: "00:00", To: "00:00"}}}
	cfg.Lanes = []dispatch.Lane{lane}

	ds := []dispatch.Decision{{Candidate: dispatch.Candidate{
		Owner: "carol", Repo: "c", Issue: forge.Issue{Number: 7}, Lane: lane}, Dispatch: true}}
	clients := newDispatchClients(nil, "", "", twoOwnerLookup)

	if err := applyDecisions(context.Background(), ds, dispatch.State{},
		dispatch.Timing{Now: time.Now()}, cfg, clients); err != nil {
		t.Fatalf("applyDecisions: %v", err)
	}

	ledger, err := usage.LoadLedger(dispatchLedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Runs) != 0 {
		t.Errorf("an owner with no client dispatches nothing to book: %+v", ledger.Runs)
	}
}

func TestCollectRetries_SecondOwner_ReadsWithThatOwnersToken(t *testing.T) {
	api := newOwnerAPI(t)
	clients := newDispatchClients(nil, "tok-alice", api.srv.URL, twoOwnerLookup)

	repos := []dispatch.RepoInput{{Forge: "github", Owner: "bob", Name: "b",
		Issues: []forge.Issue{{Number: 7, Labels: []string{dispatch.LabelAIImplement, dispatch.LabelAIFailed}}}}}

	collectRetriesForTick(context.Background(), clients, repos, time.Now(), 2, nil)

	if got := api.authFor("bob"); got != "Bearer tok-bob" {
		t.Errorf("the retry read used %q, want bob's own token", got)
	}
}
