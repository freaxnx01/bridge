package forge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fixtureToken is the credential the fake forges reject. It shares no
// substring with the error wording, so "the error text does not leak it" is a
// meaningful assertion.
const fixtureToken = "s3cr3t-pat"

// authGetClients names each client's get() path through ListRepos, the one
// call every forge answers, so one table covers all four.
var authGetClients = []struct {
	name      string
	listRepos func(ctx context.Context, baseURL string) error
}{
	{
		name: "github",
		listRepos: func(ctx context.Context, baseURL string) error {
			_, err := NewGithubClient(fixtureToken, baseURL).ListRepos(ctx, "acme")
			return err
		},
	},
	{
		name: "gitlab",
		listRepos: func(ctx context.Context, baseURL string) error {
			_, err := NewGitlabClient(fixtureToken, baseURL).ListRepos(ctx, "acme")
			return err
		},
	},
	{
		name: "forgejo",
		listRepos: func(ctx context.Context, baseURL string) error {
			_, err := NewForgejoClient(fixtureToken, baseURL).ListRepos(ctx, "acme")
			return err
		},
	},
	{
		name: "ado",
		listRepos: func(ctx context.Context, baseURL string) error {
			_, err := NewADOClient(fixtureToken, baseURL).ListRepos(ctx, "")
			return err
		},
	},
}

func TestGet_Unauthorized_ReturnsAuthError(t *testing.T) {
	for _, tc := range authGetClients {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			}))
			defer srv.Close()

			err := tc.listRepos(context.Background(), srv.URL)
			var ae *AuthError
			if !errors.As(err, &ae) {
				t.Fatalf("err = %v, want an *AuthError", err)
			}
			if ae.Forge != tc.name {
				t.Errorf("Forge = %q, want %q", ae.Forge, tc.name)
			}
			if want := strings.TrimPrefix(srv.URL, "http://"); ae.Host != want {
				t.Errorf("Host = %q, want %q", ae.Host, want)
			}
			if ae.Status != http.StatusUnauthorized {
				t.Errorf("Status = %d, want 401", ae.Status)
			}
			if strings.Contains(err.Error(), fixtureToken) {
				t.Errorf("error text leaks the token: %q", err.Error())
			}
		})
	}
}

func TestGet_ServerError_IsNotAuthError(t *testing.T) {
	for _, tc := range authGetClients {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`boom`))
			}))
			defer srv.Close()

			err := tc.listRepos(context.Background(), srv.URL)
			if err == nil {
				t.Fatal("err = nil, want a plain failure")
			}
			if errors.As(err, new(*AuthError)) {
				t.Errorf("err = %v, want no *AuthError for a 500", err)
			}
		})
	}
}
