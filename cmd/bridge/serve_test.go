package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/cockpit"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
	imcp "github.com/freaxnx01/bridge/internal/mcp"
	"github.com/freaxnx01/bridge/internal/milestone"
	"github.com/freaxnx01/bridge/internal/usage"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
}

func TestRequireBearer_NoTokenConfigured_PassesThrough(t *testing.T) {
	h := requireBearer("", okHandler())
	req := httptest.NewRequest(http.MethodPost, "/api/capture/issue", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (auth disabled)", w.Code)
	}
}

func TestRequireBearer_MissingHeader_401(t *testing.T) {
	h := requireBearer("secret", okHandler())
	req := httptest.NewRequest(http.MethodPost, "/api/capture/issue", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestRequireBearer_WrongToken_401(t *testing.T) {
	h := requireBearer("secret", okHandler())
	req := httptest.NewRequest(http.MethodPost, "/api/capture/issue", nil)
	req.Header.Set("Authorization", "Bearer nope")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestRequireBearer_CorrectToken_PassesThrough(t *testing.T) {
	h := requireBearer("secret", okHandler())
	req := httptest.NewRequest(http.MethodPost, "/api/capture/issue", nil)
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}

// toolsMux is the bearer half of the /api/tools/ guard on its own, so these
// two tests stay about the token and not about the rest of the chain. The
// route as runServe mounts it is driven by TestAPIRoutes_DataRoutesNeedTheToken.
func toolsMux(token string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/tools/", requireBearer(token, imcp.RESTHandler(imcp.Deps{})))
	return mux
}

func TestAPIMux_ToolsRequiresBearer(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/tools/read_file", nil)
	w := httptest.NewRecorder()
	toolsMux("secret").ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestAPIMux_ToolsAcceptsValidBearer(t *testing.T) {
	// Only assert not-401 — the empty Deps will error inside the handler,
	// but that means we got past the bearer wrapper, which is the point.
	req := httptest.NewRequest(http.MethodPost, "/api/tools/read_file", nil)
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	toolsMux("secret").ServeHTTP(w, req)
	if w.Code == http.StatusUnauthorized {
		t.Fatalf("status = 401, want the bearer to have passed through")
	}
}

func TestRestDeps_WritesDisabledByDefault(t *testing.T) {
	// `bridge serve` previously had no write surface at all. Adding /api/tools/
	// must not quietly turn the WebUI port into a file-writing endpoint —
	// especially since requireBearer disables auth entirely when
	// BRIDGE_API_TOKEN is unset.
	got := restDeps(imcp.Deps{ReadOnly: false}, false)
	if !got.ReadOnly {
		t.Fatal("bridge serve must not expose put_file over REST by default")
	}
}

func TestRestDeps_AllowWritesEnablesTheWritePath(t *testing.T) {
	got := restDeps(imcp.Deps{ReadOnly: false}, true)
	if got.ReadOnly {
		t.Fatal("--allow-writes should enable the REST write path")
	}
}

func TestRestDeps_ExistingReadOnlySettingWins(t *testing.T) {
	// BRIDGE_MCP_READONLY=1 must not be overridable by --allow-writes.
	got := restDeps(imcp.Deps{ReadOnly: true}, true)
	if !got.ReadOnly {
		t.Fatal("an explicit read-only setting must win over --allow-writes")
	}
}

func sameOriginReq(host, origin string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/pipeline/enrich", nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	return req
}

func testAllowlist() originAllowlist {
	return newOriginAllowlist(7777, "bridge.home.example, https://other.example:8443/")
}

func TestRequireSameOrigin_MissingOrigin_403(t *testing.T) {
	w := httptest.NewRecorder()
	requireSameOrigin(testAllowlist(), okHandler()).ServeHTTP(w, sameOriginReq("localhost:7777", ""))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

func TestRequireSameOrigin_ForeignOrigin_403(t *testing.T) {
	for _, origin := range []string{"http://evil.example", "http://localhost:9999", "null", "::bad"} {
		w := httptest.NewRecorder()
		requireSameOrigin(testAllowlist(), okHandler()).ServeHTTP(w, sameOriginReq("localhost:7777", origin))
		if w.Code != http.StatusForbidden {
			t.Errorf("origin %q: status = %d, want 403", origin, w.Code)
		}
	}
}

func TestRequireSameOrigin_DNSRebinding_OriginEqualsHost_403(t *testing.T) {
	w := httptest.NewRecorder()
	requireSameOrigin(testAllowlist(), okHandler()).ServeHTTP(w, sameOriginReq("evil.example:7777", "http://evil.example:7777"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (Origin == Host must not suffice)", w.Code)
	}
}

func TestRequireSameOrigin_Allowed_PassesThrough(t *testing.T) {
	for _, origin := range []string{
		"http://localhost:7777", "http://127.0.0.1:7777",
		"https://bridge.home.example", "https://other.example:8443",
	} {
		w := httptest.NewRecorder()
		requireSameOrigin(testAllowlist(), okHandler()).ServeHTTP(w, sameOriginReq("whatever:1", origin))
		if w.Code != http.StatusOK {
			t.Errorf("origin %q: status = %d, want 200", origin, w.Code)
		}
	}
}

func TestRequireTokenConfigured_Empty_503AndNoCall(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	w := httptest.NewRecorder()
	requireTokenConfigured("", next).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/pipeline/enrich", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "BRIDGE_API_TOKEN not set") || called {
		t.Fatalf("got %d %s called=%v", w.Code, w.Body, called)
	}
}

func TestRequireTokenConfigured_Set_PassesThrough(t *testing.T) {
	w := httptest.NewRecorder()
	requireTokenConfigured("x", okHandler()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestRequireSameOrigin_CaseInsensitive_Allowed(t *testing.T) {
	al := newOriginAllowlist(7777, "Bridge.Home.Example")
	for _, origin := range []string{"http://BRIDGE.home.example", "http://LocalHost:7777"} {
		w := httptest.NewRecorder()
		requireSameOrigin(al, okHandler()).ServeHTTP(w, sameOriginReq("localhost:7777", origin))
		if w.Code != http.StatusOK {
			t.Errorf("origin %q: status = %d, want 200", origin, w.Code)
		}
	}
}

// clearRoutes are the lock-clearing endpoints; they must be guarded exactly
// like /api/pipeline/enrich, which starts the same paid session.
var clearRoutes = []string{"/api/pipeline/clear-lock", "/api/pipeline/clear-reenrich"}

func guardedChain(token string, next http.Handler) http.Handler {
	return requireTokenConfigured(token, requireBearer(token, requireSameOrigin(testAllowlist(), next)))
}

func clearGuardReq(path, origin, auth string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "http://localhost:7777"+path, strings.NewReader(`{"repo":"o/r","number":612}`))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	return req
}

func TestClearRoutes_GuardedLikeEnrich(t *testing.T) {
	cases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "http://localhost:7777", "Bearer secret", http.StatusServiceUnavailable},
		{"no bearer", "secret", "http://localhost:7777", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "http://localhost:7777", "Bearer nope", http.StatusUnauthorized},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"allowed", "secret", "http://localhost:7777", "Bearer secret", http.StatusOK},
	}
	for _, path := range clearRoutes {
		for _, tc := range cases {
			t.Run(path+" "+tc.name, func(t *testing.T) {
				reached := false
				next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					reached = true
					w.WriteHeader(http.StatusOK)
				})
				w := httptest.NewRecorder()
				guardedChain(tc.token, next).ServeHTTP(w, clearGuardReq(path, tc.origin, tc.auth))
				if w.Code != tc.want {
					t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
				}
				if reached != (tc.want == http.StatusOK) {
					t.Fatalf("handler reached = %v for status %d", reached, w.Code)
				}
			})
		}
	}
}

// The inbox routes as runServe registers them: the merge write wears the
// stricter same-origin guard, the reads the data guard. This drives the real
// mux, not a hand-built chain — it proves both that the guard wraps the merge
// handler and that the exact /api/inbox/merge pattern wins over the subtree.
func TestInboxRoutes_MergeAndReadsGuarded(t *testing.T) {
	merged := false
	h := &api.InboxHandler{
		Inbox: func() cockpit.Inbox { return cockpit.Inbox{} },
		Merge: func(context.Context, api.MergeRequest) (api.MergeResult, error) {
			merged = true
			return api.MergeResult{Merged: true}, nil
		},
	}
	body := `{"repo":"o/a","number":5,"pr":9,"headSha":"96fae5fd5d9aa4022a3b5a57a69b50510a563891"}`
	cases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "http://localhost:7777", "Bearer secret", http.StatusServiceUnavailable},
		{"no bearer", "secret", "http://localhost:7777", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "http://localhost:7777", "Bearer nope", http.StatusUnauthorized},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"allowed", "secret", "http://localhost:7777", "Bearer secret", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run("merge "+tc.name, func(t *testing.T) {
			merged = false
			mux := http.NewServeMux()
			registerInboxRoutes(mux, h, diffNoop(), tc.token, testAllowlist())
			req := httptest.NewRequest(http.MethodPost, "http://localhost:7777/api/inbox/merge", strings.NewReader(body))
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
			if merged != (tc.want == http.StatusOK) {
				t.Fatalf("merge reached = %v for status %d", merged, w.Code)
			}
		})
	}
	t.Run("inbox read needs the bearer", func(t *testing.T) {
		mux := http.NewServeMux()
		registerInboxRoutes(mux, h, diffNoop(), "secret", testAllowlist())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost:7777/api/inbox", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("GET /api/inbox = %d, want 401 without the bearer", w.Code)
		}
	})
}

// diffNoop is a DiffHandler whose loader answers an empty diff.
func diffNoop() *api.DiffHandler {
	return &api.DiffHandler{
		Diff: func(context.Context, string, string, int) (cockpit.Diff, error) { return cockpit.Diff{}, nil },
	}
}

// The diff is the one read that serves source code, so it needs the bearer
// token — but no Origin: a browser sends none on a same-origin GET, and a
// bearer header is never attached cross-site.
func TestInboxRoutes_DiffNeedsTheTokenButNoOrigin(t *testing.T) {
	h := &api.InboxHandler{Inbox: func() cockpit.Inbox { return cockpit.Inbox{} }}
	loaded := false
	diffH := &api.DiffHandler{
		Diff: func(context.Context, string, string, int) (cockpit.Diff, error) {
			loaded = true
			return cockpit.Diff{PR: 9}, nil
		},
	}
	cases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "http://localhost:7777", "Bearer secret", http.StatusServiceUnavailable},
		{"no bearer", "secret", "http://localhost:7777", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "http://localhost:7777", "Bearer nope", http.StatusUnauthorized},
		{"no origin at all", "secret", "", "Bearer secret", http.StatusOK},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loaded = false
			mux := http.NewServeMux()
			registerInboxRoutes(mux, h, diffH, tc.token, testAllowlist())
			req := httptest.NewRequest(http.MethodGet,
				"http://localhost:7777/api/inbox/diff?repo=o/a&number=5", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
			if loaded != (tc.want == http.StatusOK) {
				t.Fatalf("diff loaded = %v for status %d", loaded, w.Code)
			}
		})
	}
}

// The weekly usage view is mounted and guarded like the dispatcher's history:
// with the bearer it answers the weekly payload, without it nothing.
func TestUsageRoutes_MountedAndGuarded(t *testing.T) {
	served := false
	h := &api.UsageHandler{
		Host: "testhost",
		Sources: api.UsageSources{
			Entries: func(context.Context, time.Time) ([]usage.Entry, error) {
				served = true
				return nil, nil
			},
			Runs:   func() ([]usage.Run, error) { return nil, nil },
			Config: func() (dispatch.Config, error) { return dispatch.Config{}, nil },
		},
	}
	mux := http.NewServeMux()
	registerUsageRoutes(mux, h, "secret", testAllowlist())
	req := httptest.NewRequest(http.MethodGet, "http://localhost:7777/api/usage/weekly", nil)
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/usage/weekly = %d, want 200 with the bearer (%s)", w.Code, w.Body)
	}
	if !served {
		t.Fatal("the request did not reach the usage handler")
	}
	if !strings.Contains(w.Body.String(), `"thisHostOnly":true`) {
		t.Errorf("body is not the weekly usage payload: %s", w.Body)
	}

	served = false
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost:7777/api/usage/weekly", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/usage/weekly = %d, want 401 without the bearer (%s)", w.Code, w.Body)
	}
	if served {
		t.Fatal("the unauthenticated request reached the usage handler")
	}
}

// A repo-discovery failure must reach the operator as a 500 naming the
// discovery, on both capture endpoints and both resolution paths — never as a
// 404 for an alias that may well exist.
func TestNewCaptureHandler_DiscoveryFails_500NotUnknownAlias(t *testing.T) {
	failing := func() ([]core.Repo, error) { return nil, errors.New("walk /repos: permission denied") }
	cases := []struct{ name, path, body string }{
		{"idea alias", "/api/capture/idea", `{"alias":"br","text":"x"}`},
		{"idea target", "/api/capture/idea", `{"target":"bridge","text":"x"}`},
		{"issue alias", "/api/capture/issue", `{"alias":"br","title":"x"}`},
		{"issue owner+repo", "/api/capture/issue", `{"owner":"freaxnx01","repo":"bridge","title":"x"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			notified := 0
			h := newCaptureHandler(failing, func(string, any) { notified++ })
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body %s", w.Code, w.Body)
			}
			if !strings.Contains(w.Body.String(), "discover repos") ||
				!strings.Contains(w.Body.String(), "permission denied") {
				t.Errorf("body = %s, want the wrapped discovery error", w.Body)
			}
			if strings.Contains(w.Body.String(), "unknown alias") {
				t.Errorf("body = %s, discovery failure reported as unknown alias", w.Body)
			}
			if notified != 0 {
				t.Errorf("notify called %d times on failure, want 0", notified)
			}
		})
	}
}

// The 404 for a genuinely unknown alias stays a 404 when discovery succeeds.
func TestNewCaptureHandler_DiscoveryOK_UnknownAliasStill404(t *testing.T) {
	ok := func() ([]core.Repo, error) {
		return []core.Repo{{Owner: "o", Name: "n", Forge: "github"}}, nil
	}
	h := newCaptureHandler(ok, func(string, any) {})
	req := httptest.NewRequest(http.MethodPost, "/api/capture/issue", strings.NewReader(`{"alias":"nope","title":"x"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body %s", w.Code, w.Body)
	}
}

// TestOverviewRoute_GuardedLikeTheDataRoutes pins the /api/overview guard: it
// resolves per-owner forge tokens, so it can return issue titles from private
// repos and must not be readable without the bearer. A browser sends no Origin
// on a same-origin GET, so a missing Origin passes; a foreign one does not.
func TestOverviewRoute_GuardedLikeTheDataRoutes(t *testing.T) {
	cases := []struct {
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
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			registerOverviewRoute(mux, okHandler(), tc.token, testAllowlist())
			req := httptest.NewRequest(http.MethodGet, "http://localhost:7777/api/overview", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
		})
	}
}

func TestRequireAllowedOriginIfPresent(t *testing.T) {
	cases := []struct {
		name, origin string
		want         int
	}{
		{"no origin", "", http.StatusOK},
		{"allowed", "http://localhost:7777", http.StatusOK},
		{"foreign", "http://evil.example", http.StatusForbidden},
		{"garbage", "::not a url", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			requireAllowedOriginIfPresent(testAllowlist(), okHandler()).ServeHTTP(w, sameOriginReq("localhost:7777", tc.origin))
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// fakeAPIRoutes is the set of raw handlers registerAPIRoutes mounts, each one
// answering 200 so a test can tell "the guard let it through" from "the guard
// stopped it".
func fakeAPIRoutes() apiRoutes {
	return apiRoutes{
		Overview: okHandler(),
		Repos:    okHandler(),
		Capture:  okHandler(),
		Tools:    okHandler(),
		Agents:   okHandler(),
		Dispatch: okHandler(),
		Pipeline: okHandler(),
		Inbox: &api.InboxHandler{
			Inbox: func() cockpit.Inbox { return cockpit.Inbox{} },
			Detail: func(context.Context, string, string, int) (cockpit.IssueDetail, error) {
				return cockpit.IssueDetail{}, nil
			},
			Merge: func(context.Context, api.MergeRequest) (api.MergeResult, error) { return api.MergeResult{}, nil },
		},
		Diff:  diffNoop(),
		Usage: usageNoop(),
		Milestones: &api.MilestonesHandler{
			List: func(context.Context, api.MilestoneRepo) ([]forge.Milestone, error) { return nil, nil },
			Close: func(context.Context, api.MilestoneCloseRequest) (milestone.Result, error) {
				return milestone.Result{}, nil
			},
		},
	}
}

// usageNoop is a UsageHandler whose sources answer empty.
func usageNoop() *api.UsageHandler {
	return &api.UsageHandler{
		Host: "testhost",
		Sources: api.UsageSources{
			Entries: func(context.Context, time.Time) ([]usage.Entry, error) { return nil, nil },
			Runs:    func() ([]usage.Run, error) { return nil, nil },
			Config:  func() (dispatch.Config, error) { return dispatch.Config{}, nil },
		},
	}
}

// Every data route as runServe registers it, driven through the real
// registration: without a configured token nothing is served (#518).
func TestAPIRoutes_DataRoutesNeedTheToken(t *testing.T) {
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/tools/cross_forge_status"},
		{http.MethodPost, "/api/tools/read_file"},
		{http.MethodGet, "/api/overview"},
		{http.MethodGet, "/api/repos"},
		{http.MethodPost, "/api/repos"},
		{http.MethodGet, "/api/repos/o/r"},
		{http.MethodPost, "/api/capture/issue"},
		{http.MethodPost, "/api/capture/idea"},
		{http.MethodGet, "/api/agents"},
		{http.MethodGet, "/api/pipeline"},
		{http.MethodGet, "/api/inbox"},
		{http.MethodGet, "/api/inbox/o/r/5"},
		{http.MethodGet, "/api/dispatch/history"},
		{http.MethodGet, "/api/dispatch/ticks/x"},
		{http.MethodGet, "/api/usage/weekly"},
		{http.MethodGet, "/api/milestones?forge=github&repo=o/r"},
	}
	cases := []struct {
		name, token, origin, auth string
		want                      int // 0 means: the guard let it through
	}{
		{"no token configured", "", "", "", http.StatusServiceUnavailable},
		{"no bearer", "secret", "", "", http.StatusUnauthorized},
		{"wrong bearer", "secret", "", "Bearer nope", http.StatusUnauthorized},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"bearer", "secret", "", "Bearer secret", 0},
		{"bearer, allowed origin", "secret", "http://localhost:7777", "Bearer secret", 0},
	}
	for _, rt := range routes {
		for _, tc := range cases {
			t.Run(rt.method+" "+rt.path+" "+tc.name, func(t *testing.T) {
				mux := http.NewServeMux()
				registerAPIRoutes(mux, fakeAPIRoutes(), tc.token, testAllowlist())
				req := httptest.NewRequest(rt.method, "http://localhost:7777"+rt.path, strings.NewReader("{}"))
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				if tc.want != 0 {
					if w.Code != tc.want {
						t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
					}
					return
				}
				switch w.Code {
				case http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable:
					t.Fatalf("status = %d, want the guard to let it through (%s)", w.Code, w.Body)
				}
			})
		}
	}
}

// #518: the tool route must refuse before any tool is looked up.
func TestAPIRoutes_CrossForgeStatusWithoutToken_503(t *testing.T) {
	r := fakeAPIRoutes()
	r.Tools = imcp.RESTHandler(imcp.Deps{})
	mux := http.NewServeMux()
	registerAPIRoutes(mux, r, "", testAllowlist())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/tools/cross_forge_status", strings.NewReader("{}")))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (%s)", w.Code, w.Body)
	}
}

// The pipeline POSTs start paid sessions, so they keep the stricter guard an
// Origin is required for — through the real registration.
func TestAPIRoutes_PipelineActionsNeedTokenAndOrigin(t *testing.T) {
	cases := []struct {
		name, token, origin, auth string
		want                      int
	}{
		{"no token configured", "", "http://localhost:7777", "Bearer secret", http.StatusServiceUnavailable},
		{"no bearer", "secret", "http://localhost:7777", "", http.StatusUnauthorized},
		{"no origin", "secret", "", "Bearer secret", http.StatusForbidden},
		{"foreign origin", "secret", "http://evil.example", "Bearer secret", http.StatusForbidden},
		{"allowed", "secret", "http://localhost:7777", "Bearer secret", http.StatusOK},
	}
	for _, action := range []string{"refresh", "enrich", "dispatch", "clear-lock", "clear-reenrich"} {
		for _, tc := range cases {
			t.Run(action+" "+tc.name, func(t *testing.T) {
				mux := http.NewServeMux()
				registerAPIRoutes(mux, fakeAPIRoutes(), tc.token, testAllowlist())
				req := httptest.NewRequest(http.MethodPost, "http://localhost:7777/api/pipeline/"+action, nil)
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if tc.auth != "" {
					req.Header.Set("Authorization", tc.auth)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				if w.Code != tc.want {
					t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
				}
			})
		}
	}
}
