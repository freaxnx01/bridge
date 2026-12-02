package forge

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// authServer answers 200 only when the Authorization header equals
// scheme+" "+valid, and 401 otherwise. It records every header it saw and the
// last request body.
type authServer struct {
	*httptest.Server
	mu       sync.Mutex
	headers  []string
	lastBody string
}

func newAuthServer(t *testing.T, scheme, valid string) *authServer {
	t.Helper()
	s := &authServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got := r.Header.Get("Authorization")
		s.mu.Lock()
		s.headers = append(s.headers, got)
		s.lastBody = string(b)
		s.mu.Unlock()
		if got != scheme+" "+valid {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *authServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.headers...)
}

func (s *authServer) body() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastBody
}

// countingRefresher returns a TokenRefresher that always yields (tok, ok) and
// counts its calls.
func countingRefresher(tok string, ok bool, calls *int32) TokenRefresher {
	return func() (string, bool) {
		atomic.AddInt32(calls, 1)
		return tok, ok
	}
}

// getStatus issues a GET through rt and returns the status code, closing the
// body itself — the tests below assert on the status and on what the server
// recorded, never on the body.
func getStatus(t *testing.T, rt http.RoundTripper, url string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

func TestRefreshTransport_RetriesOnceWithNewToken(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	status := getStatus(t, rt, srv.URL)

	if status != 200 {
		t.Fatalf("want 200 after refresh, got %d", status)
	}
	if calls != 1 {
		t.Fatalf("want refresher called once, got %d", calls)
	}
	want := []string{"Bearer old", "Bearer new"}
	if got := srv.seen(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("want headers %v, got %v", want, got)
	}
}

func TestRefreshTransport_LaterRequestsUseRefreshedToken(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	getStatus(t, rt, srv.URL)
	status := getStatus(t, rt, srv.URL)

	if status != 200 {
		t.Fatalf("want 200, got %d", status)
	}
	if calls != 1 {
		t.Fatalf("want a single refresh across both requests, got %d", calls)
	}
	if got := srv.seen(); len(got) != 3 || got[2] != "Bearer new" {
		t.Fatalf("second request must go straight out with the new token, got %v", got)
	}
}

func TestRefreshTransport_ReplaysRequestBody(t *testing.T) {
	srv := newAuthServer(t, "token", "new")
	var calls int32
	rt := newRefreshTransport(nil, "token", "old", countingRefresher("new", true, &calls))

	req, err := http.NewRequestWithContext(context.Background(), "POST", srv.URL, strings.NewReader(`{"title":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	if got := srv.body(); got != `{"title":"x"}` {
		t.Fatalf("retry must resend the full body, got %q", got)
	}
}

func TestRefreshTransport_RetriesAtMostOnce(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "never-valid")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	status := getStatus(t, rt, srv.URL)

	if status != 401 {
		t.Fatalf("want the second 401 returned, got %d", status)
	}
	if got := len(srv.seen()); got != 2 {
		t.Fatalf("want exactly 2 requests (original + one retry), got %d", got)
	}
	if calls != 1 {
		t.Fatalf("want refresher called once, got %d", calls)
	}
}

func TestRefreshTransport_SameTokenIsNotRetried(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "other")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("old", true, &calls))

	status := getStatus(t, rt, srv.URL)

	if status != 401 {
		t.Fatalf("want original 401, got %d", status)
	}
	if got := len(srv.seen()); got != 1 {
		t.Fatalf("an unchanged token must not be retried, got %d requests", got)
	}
}

func TestRefreshTransport_UnavailableRefresherReturnsOriginal401(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "other")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("", false, &calls))

	status := getStatus(t, rt, srv.URL)

	if status != 401 {
		t.Fatalf("want original 401, got %d", status)
	}
	if got := len(srv.seen()); got != 1 {
		t.Fatalf("want 1 request, got %d", got)
	}
}

func TestRefreshTransport_Non401IsNotRefreshed(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	status := getStatus(t, rt, srv.URL)

	if status != 403 {
		t.Fatalf("want 403 passed through, got %d", status)
	}
	if calls != 0 {
		t.Fatalf("403 (rate limit / scope) must not trigger a refresh, got %d", calls)
	}
}

func TestRefreshTransport_ConcurrentStaleRequestsRefreshOnce(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	rt := newRefreshTransport(nil, "Bearer", "old", countingRefresher("new", true, &calls))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
			if err != nil {
				t.Error(err)
				return
			}
			resp, err := (&http.Client{Transport: rt}).Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 {
				t.Errorf("want 200, got %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("want one re-resolve for a burst of stale requests, got %d", got)
	}
}

func TestGithubClient_WithTokenRefresh_HealsAfterRotation(t *testing.T) {
	srv := newAuthServer(t, "Bearer", "new")
	var calls int32
	c := NewGithubClient("old", srv.URL).WithTokenRefresh(countingRefresher("new", true, &calls))

	var out map[string]any
	if err := c.get(context.Background(), "/anything", &out); err != nil {
		t.Fatalf("get must succeed after the token is re-resolved: %v", err)
	}
	if calls != 1 {
		t.Fatalf("want one refresh, got %d", calls)
	}
	// A POST later goes out with the refreshed token straight away.
	if err := c.post(context.Background(), "/anything", map[string]string{"a": "b"}, &out); err != nil {
		t.Fatalf("post after refresh: %v", err)
	}
	if got := srv.seen(); len(got) != 3 || got[2] != "Bearer new" {
		t.Fatalf("want old, new, new in order, got %v", got)
	}
}

func TestForgejoClient_WithTokenRefresh_HealsAfterRotation(t *testing.T) {
	srv := newAuthServer(t, "token", "new")
	var calls int32
	c := NewForgejoClient("old", srv.URL).WithTokenRefresh(countingRefresher("new", true, &calls))

	var out map[string]any
	if err := c.get(context.Background(), "/anything", &out); err != nil {
		t.Fatalf("get must succeed after the token is re-resolved: %v", err)
	}
	if got := srv.seen(); len(got) != 2 || got[1] != "token new" {
		t.Fatalf("want a retry with `token new`, got %v", got)
	}
}

func TestWithTokenRefresh_NilRefresherOrEmptyTokenIsNoop(t *testing.T) {
	g := NewGithubClient("tok", "http://x").WithTokenRefresh(nil)
	if g.http.Transport != nil {
		t.Fatal("nil refresher must leave the transport alone")
	}
	f := NewForgejoClient("", "http://x").WithTokenRefresh(func() (string, bool) { return "t", true })
	if f.http.Transport != nil {
		t.Fatal("an empty initial token must leave the transport alone")
	}
}

// A redirect to another host (a release asset on a blob host, say) must not
// receive the token: net/http strips Authorization on a cross-host redirect,
// and the transport must not put it back.
func TestGithubClient_WithTokenRefresh_KeepsTokenOffCrossHostRedirect(t *testing.T) {
	var mu sync.Mutex
	leaked := "unset"
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaked = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/asset"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}))
	t.Cleanup(api.Close)
	c := NewGithubClient("tok", api.URL).WithTokenRefresh(func() (string, bool) { return "new", true })

	if status := getStatus(t, c.http.Transport, api.URL+"/download"); status != http.StatusOK {
		t.Fatalf("want the redirect followed to 200, got %d", status)
	}

	mu.Lock()
	defer mu.Unlock()
	if leaked != "" {
		t.Fatalf("redirect target received Authorization %q, want none", leaked)
	}
}
