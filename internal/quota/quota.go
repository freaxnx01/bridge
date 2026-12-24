// Package quota reads the Claude account's subscription usage from the OAuth
// usage endpoint. It is read-only in every sense: it reads the credentials
// Claude Code writes and never refreshes or rewrites them, and it reports a
// measurement without deciding anything from it.
//
// The endpoint is undocumented. A changed field name surfaces here as
// ErrBadResponse, which callers are expected to treat as "unknown" rather than
// as zero usage.
package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

var (
	// ErrNoCredentials means the credentials file is absent, unparseable, or
	// carries no access token.
	ErrNoCredentials = errors.New("no Claude OAuth credentials")
	// ErrTokenExpired means the stored token's expiry has passed. bridge does
	// not refresh it; Claude Code owns that file. The acronym leads so the
	// message stays a lower-case error string without mangling "Claude".
	ErrTokenExpired = errors.New("OAuth token for Claude expired")
	// ErrBadResponse means the endpoint answered something this client cannot
	// read. The response body is never quoted, so the cause stays short.
	ErrBadResponse = errors.New("unexpected usage response")
)

// StatusError is a non-200 answer from the usage endpoint. It carries the code
// alone: the body may contain account detail and never reaches an error string.
type StatusError struct{ Code int }

// Error reports the status code, e.g. "usage endpoint: HTTP 429".
func (e *StatusError) Error() string { return fmt.Sprintf("usage endpoint: HTTP %d", e.Code) }

// Weekly is the account's aggregate weekly usage.
type Weekly struct {
	UsedPercent float64   // 0-100
	ResetsAt    time.Time // zero when the endpoint names no reset
}

// Client reads usage for one account. The zero value is not usable: BaseURL
// and CredentialsPath are both required, which is what keeps a test from
// reaching the operator's real credentials or the real endpoint.
type Client struct {
	BaseURL         string           // no trailing slash
	CredentialsPath string           // the file Claude Code writes
	Now             func() time.Time // nil means time.Now
}

// requestTimeout bounds the whole call. A dispatch tick fails closed on a slow
// endpoint rather than hanging the timer.
const requestTimeout = 10 * time.Second

// maxResponseBytes caps what is read from the endpoint. The answer is a handful
// of numbers; anything larger is not the response this client understands.
const maxResponseBytes = 1 << 20

// usageBetaHeader opts the request into the OAuth usage surface, as Claude Code
// itself does.
const usageBetaHeader = "oauth-2025-04-20"

// window is one limit window as the endpoint reports it. Both fields are
// pointers so an absent key and an explicit null are distinguishable from a
// zero reading — right after a reset the difference decides between "0% used"
// and "cannot tell".
type window struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *string  `json:"resets_at"`
}

type usageResponse struct {
	SevenDay *window `json:"seven_day"`
}

// Weekly reads the account's aggregate weekly usage. Every failure is an
// error — never a zero reading — so a caller that fails closed does so on any
// doubt about the figure.
func (c Client) Weekly(ctx context.Context) (Weekly, error) {
	token, err := c.readToken()
	if err != nil {
		return Weekly{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/oauth/usage", nil)
	if err != nil {
		return Weekly{}, fmt.Errorf("build usage request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", usageBetaHeader)

	client := &http.Client{
		Timeout: requestTimeout,
		// A redirect would carry the bearer token to whatever host the
		// response names, so the hop is reported as a status instead.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		// url.Error quotes the request URL, which carries no token: the
		// credential travels in a header.
		return Weekly{}, fmt.Errorf("call usage endpoint: %w", err)
	}
	defer func() {
		// Draining is pointless here — the connection is not reused for a
		// second call — and a close error on a response body tells a caller
		// nothing it can act on.
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return Weekly{}, &StatusError{Code: resp.StatusCode}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return Weekly{}, fmt.Errorf("read usage response: %w", err)
	}
	return parseWeekly(body)
}

// parseWeekly decodes the seven-day window. Parser errors are never wrapped:
// encoding/json and time quote the input they choked on, and that input is the
// account's usage response.
func parseWeekly(body []byte) (Weekly, error) {
	var r usageResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return Weekly{}, fmt.Errorf("%w: not JSON", ErrBadResponse)
	}
	if r.SevenDay == nil || r.SevenDay.Utilization == nil {
		return Weekly{}, fmt.Errorf("%w: no seven_day utilization", ErrBadResponse)
	}
	if *r.SevenDay.Utilization < 0 {
		return Weekly{}, fmt.Errorf("%w: negative seven_day utilization", ErrBadResponse)
	}
	out := Weekly{UsedPercent: *r.SevenDay.Utilization}
	if s := r.SevenDay.ResetsAt; s != nil {
		at, err := time.Parse(time.RFC3339, *s)
		if err != nil {
			return Weekly{}, fmt.Errorf("%w: unreadable seven_day resets_at", ErrBadResponse)
		}
		out.ResetsAt = at
	}
	return out, nil
}

// credentials is the shape Claude Code writes. ExpiresAt is Unix milliseconds
// and may be absent, in which case the server is left to judge the token.
type credentials struct {
	ClaudeAIOauth struct {
		AccessToken string `json:"accessToken"`
		ExpiresAt   int64  `json:"expiresAt"`
	} `json:"claudeAiOauth"`
}

// readToken reads the access token, refusing an expired one before any network
// call: the endpoint would reject it anyway, and naming the real cause is what
// tells the operator to open Claude Code rather than to file a bug.
func (c Client) readToken() (string, error) {
	b, err := os.ReadFile(c.CredentialsPath)
	if err != nil {
		// The os error carries the path only.
		return "", fmt.Errorf("%w: %w", ErrNoCredentials, err)
	}
	var creds credentials
	if err := json.Unmarshal(b, &creds); err != nil {
		return "", fmt.Errorf("%w: %s is not JSON", ErrNoCredentials, c.CredentialsPath)
	}
	if creds.ClaudeAIOauth.AccessToken == "" {
		return "", fmt.Errorf("%w: no access token in %s", ErrNoCredentials, c.CredentialsPath)
	}
	if exp := creds.ClaudeAIOauth.ExpiresAt; exp > 0 && !c.now().Before(time.UnixMilli(exp)) {
		return "", ErrTokenExpired
	}
	return creds.ClaudeAIOauth.AccessToken, nil
}

func (c Client) now() time.Time {
	if c.Now == nil {
		return time.Now()
	}
	return c.Now()
}
