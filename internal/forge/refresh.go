package forge

import (
	"io"
	"net/http"
	"sync"
)

// TokenRefresher re-resolves a forge token from its source of truth (for the
// bridge, the direnv scope). ok=false means the token could not be resolved
// right now; the caller then keeps the original 401.
type TokenRefresher func() (token string, ok bool)

// refreshTransport owns the Authorization header of its client. A client built
// once at process start would otherwise keep sending a rotated-away token for
// the life of the process. On a 401 it asks refresh for a new token and replays
// the request exactly once; any other outcome returns the original response.
//
// Only 401 counts. 403 is GitHub's rate-limit / missing-scope answer, which a
// new token would not fix.
type refreshTransport struct {
	base    http.RoundTripper
	scheme  string
	refresh TokenRefresher

	renewMu sync.Mutex // serialises refresh calls (each may spawn direnv)
	mu      sync.RWMutex
	token   string
}

func newRefreshTransport(base http.RoundTripper, scheme, token string, refresh TokenRefresher) *refreshTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &refreshTransport{base: base, scheme: scheme, token: token, refresh: refresh}
}

func (t *refreshTransport) current() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.token
}

// send issues a copy of req carrying token. RoundTrip must not modify the
// caller's request, so the header is set on a clone.
func (t *refreshTransport) send(req *http.Request, token string) (*http.Response, error) {
	out := req.Clone(req.Context())
	if token != "" {
		out.Header.Set("Authorization", t.scheme+" "+token)
	}
	return t.base.RoundTrip(out)
}

// renew returns the token to retry with. If another request already replaced
// the one that just failed, that newer token is used without a second
// re-resolve. Otherwise refresh runs, and a result that is empty or equal to
// the stale token is rejected: retrying with it could not succeed.
func (t *refreshTransport) renew(stale string) (string, bool) {
	t.renewMu.Lock()
	defer t.renewMu.Unlock()
	if cur := t.current(); cur != stale {
		return cur, true
	}
	tok, ok := t.refresh()
	if !ok || tok == "" || tok == stale {
		return "", false
	}
	t.mu.Lock()
	t.token = tok
	t.mu.Unlock()
	return tok, true
}

// RoundTrip implements http.RoundTripper.
func (t *refreshTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	used := t.current()
	resp, err := t.send(req, used)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || used == "" {
		return resp, err
	}
	next, ok := t.renew(used)
	if !ok {
		return resp, nil
	}
	retry := req.Clone(req.Context())
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return resp, nil // body cannot be replayed; surface the 401
		}
		body, gerr := req.GetBody()
		if gerr != nil {
			return resp, nil
		}
		retry.Body = body
	}
	// Drain a bounded prefix so the connection can be reused, then discard the
	// 401 we are replacing.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return t.send(retry, next)
}

// WithTokenRefresh makes the client re-resolve its token on a 401 and retry
// the call once (see refreshTransport). A nil refresher, or a client built
// without a token, is left unchanged. Call it while constructing the client,
// not concurrently with requests.
func (c *GithubClient) WithTokenRefresh(refresh TokenRefresher) *GithubClient {
	if refresh == nil || c.token == "" {
		return c
	}
	c.http.Transport = newRefreshTransport(c.http.Transport, "Bearer", c.token, refresh)
	return c
}

// WithTokenRefresh is the Forgejo counterpart of GithubClient.WithTokenRefresh;
// Forgejo authenticates with the `token` scheme.
func (c *ForgejoClient) WithTokenRefresh(refresh TokenRefresher) *ForgejoClient {
	if refresh == nil || c.token == "" {
		return c
	}
	c.http.Transport = newRefreshTransport(c.http.Transport, "token", c.token, refresh)
	return c
}
