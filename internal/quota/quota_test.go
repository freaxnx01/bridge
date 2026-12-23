package quota

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// goodCreds is a credentials file whose token is live well past `now`.
const goodCreds = `{"claudeAiOauth":{"accessToken":"tok-secret","expiresAt":1798000000000}}`

// validBody is the endpoint's answer shape, with both windows present.
const validBody = `{"five_hour":{"utilization":3,"resets_at":null},
	"seven_day":{"utilization":20.5,"resets_at":"2026-12-24T07:59:59.989429+00:00"}}`

func now() time.Time { return time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC) }

func writeCreds(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".credentials.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write credentials: %v", err)
	}
	return path
}

func testClient(baseURL, credentialsPath string) Client {
	return Client{BaseURL: baseURL, CredentialsPath: credentialsPath, Now: now}
}

// serveBody answers every request with body, so a test can assert on the
// decoding alone.
func serveBody(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClientWeekly_ValidResponse_ReturnsUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/oauth/usage" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("anthropic-beta"); got != "oauth-2025-04-20" {
			t.Errorf("anthropic-beta = %q", got)
		}
		fmt.Fprint(w, validBody)
	}))
	defer srv.Close()

	got, err := testClient(srv.URL, writeCreds(t, goodCreds)).Weekly(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 24, 7, 59, 59, 989429000, time.UTC)
	if got.UsedPercent != 20.5 || !got.ResetsAt.Equal(want) {
		t.Errorf("got %+v", got)
	}
}

func TestClientWeekly_ResponseShapes(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want Weekly
		bad  bool
	}{
		{name: "null reset", body: `{"seven_day":{"utilization":0,"resets_at":null}}`},
		{name: "null window", body: `{"seven_day":null}`, bad: true},
		{name: "missing window", body: `{"five_hour":{"utilization":1}}`, bad: true},
		{name: "missing utilization", body: `{"seven_day":{"resets_at":null}}`, bad: true},
		{name: "negative utilization", body: `{"seven_day":{"utilization":-1}}`, bad: true},
		{name: "bad reset", body: `{"seven_day":{"utilization":1,"resets_at":"soon"}}`, bad: true},
		{name: "not JSON", body: `<html>`, bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := serveBody(t, tc.body)
			got, err := testClient(srv.URL, writeCreds(t, goodCreds)).Weekly(context.Background())
			if tc.bad {
				if !errors.Is(err, ErrBadResponse) {
					t.Fatalf("err = %v, want ErrBadResponse", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.UsedPercent != tc.want.UsedPercent || !got.ResetsAt.Equal(tc.want.ResetsAt) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestClientWeekly_CredentialFailures_NeverCallTheEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("endpoint called without usable credentials")
	}))
	defer srv.Close()

	expired := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"tok-secret","expiresAt":%d}}`,
		now().UnixMilli())
	for _, tc := range []struct {
		name string
		body string
		want error
	}{
		{"not json", "not json", ErrNoCredentials},
		{"empty object", "{}", ErrNoCredentials},
		{"empty token", `{"claudeAiOauth":{"accessToken":""}}`, ErrNoCredentials},
		{"expired now", expired, ErrTokenExpired},
		{"expired earlier", `{"claudeAiOauth":{"accessToken":"t","expiresAt":1}}`, ErrTokenExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := testClient(srv.URL, writeCreds(t, tc.body)).Weekly(context.Background())
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("absent file", func(t *testing.T) {
		absent := filepath.Join(t.TempDir(), "nope.json")
		_, err := testClient(srv.URL, absent).Weekly(context.Background())
		if !errors.Is(err, ErrNoCredentials) {
			t.Errorf("err = %v, want ErrNoCredentials", err)
		}
	})
}

func TestClientWeekly_NoExpiry_StillCalls(t *testing.T) {
	srv := serveBody(t, validBody)
	creds := writeCreds(t, `{"claudeAiOauth":{"accessToken":"tok-secret"}}`)

	got, err := testClient(srv.URL, creds).Weekly(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.UsedPercent != 20.5 {
		t.Errorf("UsedPercent = %v", got.UsedPercent)
	}
}

func TestClientWeekly_HTTPStatus_ReturnsStatusError(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
				fmt.Fprint(w, "leaky-body")
			}))
			defer srv.Close()

			_, err := testClient(srv.URL, writeCreds(t, goodCreds)).Weekly(context.Background())
			var se *StatusError
			if !errors.As(err, &se) {
				t.Fatalf("err = %v, want *StatusError", err)
			}
			if se.Code != code {
				t.Errorf("Code = %d, want %d", se.Code, code)
			}
			if msg := err.Error(); strings.Contains(msg, "tok-secret") || strings.Contains(msg, "leaky-body") {
				t.Errorf("error leaks token or body: %q", msg)
			}
		})
	}
}

func TestClientWeekly_Redirect_IsNotFollowed(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("redirect was followed")
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()

	_, err := testClient(srv.URL, writeCreds(t, goodCreds)).Weekly(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusFound {
		t.Fatalf("err = %v, want StatusError{302}", err)
	}
}

func TestClientWeekly_CancelledContext_ReturnsError(t *testing.T) {
	srv := serveBody(t, validBody)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := testClient(srv.URL, writeCreds(t, goodCreds)).Weekly(ctx); err == nil {
		t.Fatal("want an error for a cancelled context")
	}
}
