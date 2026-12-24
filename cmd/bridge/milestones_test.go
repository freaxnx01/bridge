package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/milestone"
)

func milestoneRepos(repos ...core.Repo) func() ([]core.Repo, error) {
	return func() ([]core.Repo, error) { return repos, nil }
}

// TestMilestoneRoutes_Guards pins both routes' guards: the list is guarded like
// the other data reads, the close like the pipeline writes.
func TestMilestoneRoutes_Guards(t *testing.T) {
	listCases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "", "", http.StatusServiceUnavailable},
		{"no bearer", "secret", "", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "", "Bearer nope", http.StatusUnauthorized},
		{"cross-origin without bearer", "secret", "http://evil.example", "", http.StatusUnauthorized},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"bearer, same-origin GET without Origin", "secret", "", "Bearer secret", http.StatusOK},
		{"bearer, allowed origin", "secret", "http://localhost:7777", "Bearer secret", http.StatusOK},
	}
	closeCases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "http://localhost:7777", "Bearer secret", http.StatusServiceUnavailable},
		{"no bearer", "secret", "http://localhost:7777", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "http://localhost:7777", "Bearer nope", http.StatusUnauthorized},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"no origin", "secret", "", "Bearer secret", http.StatusForbidden},
		{"allowed", "secret", "http://localhost:7777", "Bearer secret", http.StatusOK},
	}

	for _, tc := range listCases {
		t.Run("list "+tc.name, func(t *testing.T) {
			reached := false
			h := &api.MilestonesHandler{
				List: func(context.Context, api.MilestoneRepo) ([]forge.Milestone, error) {
					reached = true
					return nil, nil
				},
			}
			mux := http.NewServeMux()
			registerMilestoneRoutes(mux, h, tc.token, testAllowlist())
			req := httptest.NewRequest(http.MethodGet, "http://localhost:7777/api/milestones?forge=github&repo=o/r", nil)
			w := serveGuarded(mux, req, tc.origin, tc.auth)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
			if reached != (tc.want == http.StatusOK) {
				t.Fatalf("List reached = %v for status %d", reached, w.Code)
			}
		})
	}
	for _, tc := range closeCases {
		t.Run("close "+tc.name, func(t *testing.T) {
			reached := false
			h := &api.MilestonesHandler{
				Close: func(context.Context, api.MilestoneCloseRequest) (milestone.Result, error) {
					reached = true
					return milestone.Result{}, nil
				},
			}
			mux := http.NewServeMux()
			registerMilestoneRoutes(mux, h, tc.token, testAllowlist())
			body := strings.NewReader(`{"forge":"github","repo":"o/r","milestone":1}`)
			req := httptest.NewRequest(http.MethodPost, "http://localhost:7777/api/milestones/close", body)
			w := serveGuarded(mux, req, tc.origin, tc.auth)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
			if reached != (tc.want == http.StatusOK) {
				t.Fatalf("Close reached = %v for status %d", reached, w.Code)
			}
		})
	}
}

func serveGuarded(mux *http.ServeMux, req *http.Request, origin, auth string) *httptest.ResponseRecorder {
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestMilestoneClient_SameNameOnBothForges_PicksTheRequestedOne(t *testing.T) {
	repos := milestoneRepos(
		core.Repo{Forge: "github", Owner: "o", Name: "r"},
		core.Repo{Forge: "forgejo", Owner: "o", Name: "r"},
	)
	var asked []string
	resolve := func(forgeName, owner string) forge.Client {
		asked = append(asked, forgeName+":"+owner)
		return forge.NewForgejoClient("t", "https://forge.example")
	}

	_, r, err := milestoneClient(repos, resolve, api.MilestoneRepo{Forge: "forgejo", Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Forge != "forgejo" {
		t.Errorf("resolved repo on %s, want forgejo", r.Forge)
	}
	if len(asked) != 1 || asked[0] != "forgejo:o" {
		t.Errorf("resolver asked %v, want only forgejo:o", asked)
	}
}

func TestMilestoneClient_Refusals(t *testing.T) {
	github := core.Repo{Forge: "github", Owner: "o", Name: "r"}
	ado := core.Repo{Forge: "ado", Owner: "o", Name: "a"}
	cases := []struct {
		name    string
		repos   []core.Repo
		resolve clientResolver
		ref     api.MilestoneRepo
		want    error
	}{
		{
			"unknown repo", []core.Repo{github},
			func(string, string) forge.Client { return nil },
			api.MilestoneRepo{Forge: "github", Repo: "o/nope"}, api.ErrUnknownRepo,
		},
		{
			"unsupported forge", []core.Repo{ado},
			func(string, string) forge.Client { return forge.NewGithubClient("t", "https://api.example") },
			api.MilestoneRepo{Forge: "ado", Repo: "o/a"}, api.ErrMilestonesUnsupported,
		},
		{
			"unsupported forge without a client", []core.Repo{ado},
			func(string, string) forge.Client { return nil },
			api.MilestoneRepo{Forge: "ado", Repo: "o/a"}, api.ErrMilestonesUnsupported,
		},
		{
			"no token", []core.Repo{github},
			func(string, string) forge.Client { return nil },
			api.MilestoneRepo{Forge: "github", Repo: "o/r"}, api.ErrNoToken,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := milestoneClient(milestoneRepos(tc.repos...), tc.resolve, tc.ref)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// fakeGithubAPI serves the handful of endpoints one close needs: a milestone
// listing, the source's open issues, the issue PATCH and the milestone PATCH.
type fakeGithubAPI struct {
	mu           sync.Mutex
	issuePatches int
	milestonePat int
	issuePATCH   int // status the issue PATCH answers with, 0 = 200
	moved        bool
}

func (f *fakeGithubAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/milestones") && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`[{"number":1,"title":"v1","state":"open"},{"number":6,"title":"backlog","state":"open"}]`))
	case strings.Contains(r.URL.Path, "/issues/") && r.Method == http.MethodPatch:
		f.issuePatches++
		if f.issuePATCH != 0 {
			w.WriteHeader(f.issuePATCH)
			return
		}
		f.moved = true
		_, _ = w.Write([]byte(`{"number":42,"title":"t","state":"open","milestone":{"number":6,"title":"backlog"}}`))
	case strings.HasSuffix(r.URL.Path, "/issues") && r.Method == http.MethodGet:
		if f.moved {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`[{"number":42,"title":"t","milestone":{"number":1,"title":"v1"}}]`))
	case strings.Contains(r.URL.Path, "/milestones/") && r.Method == http.MethodPatch:
		f.milestonePat++
		_, _ = w.Write([]byte(`{"number":1,"title":"v1","state":"closed"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeGithubAPI) counts() (issues, milestones int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issuePatches, f.milestonePat
}

func milestoneTestHandler(t *testing.T, forgeAPI *fakeGithubAPI) (*api.MilestonesHandler, func() []string) {
	t.Helper()
	srv := httptest.NewServer(forgeAPI)
	t.Cleanup(srv.Close)
	repos := milestoneRepos(core.Repo{Forge: "github", Owner: "o", Name: "r"})
	resolve := func(string, string) forge.Client { return forge.NewGithubClient("t", srv.URL) }

	var mu sync.Mutex
	var refreshed []string
	done := make(chan struct{}, 1)
	h := newMilestonesHandler(repos, resolve, func(owner, name string) {
		mu.Lock()
		refreshed = append(refreshed, owner+"/"+name)
		mu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})
	wait := func() []string {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the repo was never refreshed")
		}
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), refreshed...)
	}
	return h, wait
}

func TestMilestonesHandler_RequestCancelled_StillFinishes(t *testing.T) {
	forgeAPI := &fakeGithubAPI{}
	h, waitRefresh := milestoneTestHandler(t, forgeAPI)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	body := strings.NewReader(`{"forge":"github","repo":"o/r","milestone":1}`)
	req := httptest.NewRequest(http.MethodPost, "/api/milestones/close", body).WithContext(ctx)
	w := httptest.NewRecorder()
	h.CloseHandler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body)
	}
	var got api.MilestoneCloseResult
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Moved) != 1 || got.Moved[0] != 42 || got.Target != "backlog" || !got.Closed {
		t.Errorf("result: %+v", got)
	}
	issues, milestones := forgeAPI.counts()
	if issues != 1 || milestones != 1 {
		t.Errorf("%d issue PATCHes and %d milestone PATCHes, want 1 and 1", issues, milestones)
	}
	if refreshed := waitRefresh(); len(refreshed) != 1 || refreshed[0] != "o/r" {
		t.Errorf("refreshed %v, want [o/r]", refreshed)
	}
}

func TestMilestonesHandler_PartialFailure_StillRefreshes(t *testing.T) {
	forgeAPI := &fakeGithubAPI{issuePATCH: http.StatusInternalServerError}
	h, waitRefresh := milestoneTestHandler(t, forgeAPI)

	body := strings.NewReader(`{"forge":"github","repo":"o/r","milestone":1}`)
	w := httptest.NewRecorder()
	h.CloseHandler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/milestones/close", body))

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d (%s)", w.Code, w.Body)
	}
	if _, milestones := forgeAPI.counts(); milestones != 0 {
		t.Errorf("%d milestone PATCHes after a failed move, want none", milestones)
	}
	if refreshed := waitRefresh(); len(refreshed) != 1 || refreshed[0] != "o/r" {
		t.Errorf("refreshed %v, want [o/r]", refreshed)
	}
}
