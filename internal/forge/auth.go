package forge

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// maxAuthMessageRunes bounds the forge message carried in an AuthError. A
// rejection body is normally one short sentence, but a proxy in front of the
// forge can answer with a whole HTML page, and the message ends up in a
// single-line nav panel title.
const maxAuthMessageRunes = 200

// AuthError is a forge rejecting the request's credentials: 401, or a 403 that
// is not a rate limit. Host is the API host the token was sent to. The token
// itself never appears — it is not an input.
type AuthError struct {
	Forge   string // "github" | "gitlab" | "forgejo" | "ado"
	Host    string // e.g. "api.github.com", "git.home.freaxnx01.ch"
	Status  int
	Message string // the forge's own message, trimmed
}

func (e *AuthError) Error() string {
	return e.Forge + " " + e.Detail()
}

// Detail is the rejection without the leading forge name, for callers that
// already name the forge themselves — remote.TargetError labels its line
// "<forge>/<owner>:" and would otherwise say "github" twice.
func (e *AuthError) Detail() string {
	return fmt.Sprintf("token rejected by %s (%d %s)", e.Host, e.Status, e.Message)
}

// authError returns an *AuthError when status, header and body describe a
// credential rejection, and nil otherwise. A 401 always is one; a 403 is unless
// it is a rate limit, which GitHub reports with the same status — telling the
// user to rotate a working token over an exhausted quota is the one misreading
// worth guarding against here.
//
// The untyped nil return is deliberate: callers test the result with
// `if aerr := authError(…); aerr != nil`, which a typed nil would defeat.
func authError(forgeName, baseURL string, status int, header http.Header, body []byte) error {
	if !rejectsCredentials(status, header, body) {
		return nil
	}
	return &AuthError{
		Forge:   forgeName,
		Host:    authHost(baseURL),
		Status:  status,
		Message: truncateRunes(oneLine(apiMessage(body)), maxAuthMessageRunes),
	}
}

// rejectsCredentials reports whether the response describes a credential
// rejection rather than any other refusal.
func rejectsCredentials(status int, header http.Header, body []byte) bool {
	switch status {
	case http.StatusUnauthorized:
		return true
	case http.StatusForbidden:
		return header.Get("X-RateLimit-Remaining") != "0" && !isRateLimitMessage(body)
	default:
		return false
	}
}

// authHost is baseURL's host, falling back to baseURL itself when it carries
// none (a bare host name, or anything url.Parse cannot make sense of).
func authHost(baseURL string) string {
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		return u.Host
	}
	return baseURL
}

// oneLine collapses every run of whitespace, line breaks included, to a single
// space, so a proxy's HTML page cannot spread over several title lines.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// truncateRunes shortens s to at most n runes in total, the ellipsis that
// marks the cut included.
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-1]) + "…"
}

// AuthFailures returns the members of err that wrap an *AuthError, flattening
// one errors.Join level so a joined per-target error from remote.Refresh
// reports each rejected token separately. An err that is itself (or wraps) an
// *AuthError comes back as a single member; nil and no match yield nil.
func AuthFailures(err error) []error {
	if err == nil {
		return nil
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var out []error
		for _, member := range joined.Unwrap() {
			out = append(out, AuthFailures(member)...)
		}
		return out
	}
	if errors.As(err, new(*AuthError)) {
		return []error{err}
	}
	return nil
}
