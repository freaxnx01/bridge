package forge

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAuthError_StatusAndBody_ClassifiesCredentialRejection(t *testing.T) {
	const base = "https://api.github.com"
	tests := []struct {
		name        string
		status      int
		header      http.Header
		body        string
		wantAuth    bool
		wantMessage string
	}{
		{
			name: "401 bad credentials", status: 401,
			body:     `{"message":"Bad credentials"}`,
			wantAuth: true, wantMessage: "Bad credentials",
		},
		{
			name: "403 missing scope", status: 403,
			body:     `{"message":"Resource not accessible by personal access token"}`,
			wantAuth: true, wantMessage: "Resource not accessible by personal access token",
		},
		{
			name: "403 rate limit message", status: 403,
			body:     `{"message":"API rate limit exceeded for user"}`,
			wantAuth: false,
		},
		{
			name: "403 rate limit header", status: 403,
			header:   http.Header{"X-Ratelimit-Remaining": []string{"0"}},
			body:     `{"message":"forbidden"}`,
			wantAuth: false,
		},
		{name: "429", status: 429, body: `{}`, wantAuth: false},
		{name: "404", status: 404, body: `{"message":"Not Found"}`, wantAuth: false},
		{name: "500", status: 500, body: `oops`, wantAuth: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := authError("github", base, tc.status, tc.header, []byte(tc.body))
			if !tc.wantAuth {
				if err != nil {
					t.Fatalf("authError = %v, want nil (not a credential rejection)", err)
				}
				return
			}
			var ae *AuthError
			if !errors.As(err, &ae) {
				t.Fatalf("authError = %v, want *AuthError", err)
			}
			if ae.Forge != "github" {
				t.Errorf("Forge = %q, want github", ae.Forge)
			}
			if ae.Host != "api.github.com" {
				t.Errorf("Host = %q, want api.github.com", ae.Host)
			}
			if ae.Status != tc.status {
				t.Errorf("Status = %d, want %d", ae.Status, tc.status)
			}
			if ae.Message != tc.wantMessage {
				t.Errorf("Message = %q, want %q", ae.Message, tc.wantMessage)
			}
		})
	}
}

func TestAuthError_Host_FromBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{name: "self-hosted forgejo", baseURL: "https://git.home.freaxnx01.ch", want: "git.home.freaxnx01.ch"},
		{name: "ado org url", baseURL: "https://dev.azure.com/contoso", want: "dev.azure.com"},
		{name: "unparseable falls back to the raw base", baseURL: "api.github.com", want: "api.github.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := authError("github", tc.baseURL, 401, nil, []byte(`{"message":"Bad credentials"}`))
			var ae *AuthError
			if !errors.As(err, &ae) {
				t.Fatalf("authError = %v, want *AuthError", err)
			}
			if ae.Host != tc.want {
				t.Errorf("Host = %q, want %q", ae.Host, tc.want)
			}
		})
	}
}

func TestAuthError_Error_NamesForgeHostStatusMessage(t *testing.T) {
	ae := &AuthError{
		Forge: "forgejo", Host: "git.home.freaxnx01.ch", Status: 401,
		Message: "user does not exist [uid: 0, name: ]",
	}
	want := "forgejo token rejected by git.home.freaxnx01.ch (401 user does not exist [uid: 0, name: ])"
	if got := ae.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestAuthError_LongBody_MessageTruncatedTo200Runes(t *testing.T) {
	body := strings.Repeat("x", 1000)
	err := authError("forgejo", "https://git.home.freaxnx01.ch", 401, nil, []byte(body))
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("authError = %v, want *AuthError", err)
	}
	if n := utf8.RuneCountInString(ae.Message); n > 200 {
		t.Errorf("Message length = %d runes, want <= 200", n)
	}
}

func TestAuthError_MultiLineBody_MessageIsOneLine(t *testing.T) {
	body := "<html>\r\n<head><title>403 Forbidden</title></head>\r\n<body>\n\t<h1>403  Forbidden</h1>\n</body>\n</html>\n"
	err := authError("forgejo", "https://git.example.com", 403, nil, []byte(body))
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("authError = %v, want *AuthError", err)
	}
	want := "<html> <head><title>403 Forbidden</title></head> <body> <h1>403 Forbidden</h1> </body> </html>"
	if ae.Message != want {
		t.Errorf("Message = %q, want %q", ae.Message, want)
	}
}

func TestAuthFailures_JoinedErrors_ReturnsOnlyAuthMembers(t *testing.T) {
	authWrapped := fmt.Errorf("t: %w", &AuthError{Forge: "github", Host: "api.github.com", Status: 401, Message: "Bad credentials"})
	tests := []struct {
		name       string
		err        error
		want       int
		wantPrefix string
	}{
		{name: "nil", err: nil, want: 0},
		{name: "plain error", err: errors.New("x"), want: 0},
		{name: "single wrapped auth error", err: authWrapped, want: 1, wantPrefix: "t: "},
		{
			name: "joined transport and auth",
			err:  errors.Join(errors.New("dial"), authWrapped),
			want: 1, wantPrefix: "t: ",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := AuthFailures(tc.err)
			if len(got) != tc.want {
				t.Fatalf("AuthFailures = %v (len %d), want len %d", got, len(got), tc.want)
			}
			if tc.wantPrefix != "" && !strings.HasPrefix(got[0].Error(), tc.wantPrefix) {
				t.Errorf("member = %q, want prefix %q", got[0].Error(), tc.wantPrefix)
			}
		})
	}
}
