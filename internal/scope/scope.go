// Package scope decides which repos a bridge serve instance shows. The host
// file repos.json names exclude/include globs over "forge:owner/name" keys;
// everything not excluded stays in scope, so a host with no file sees the
// repos it always saw.
package scope

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"strings"
	"sync"
)

// ErrNoForgePrefix marks a pattern that names no forge, e.g. "freaxnx01/*".
// The key a pattern is matched against always carries one, so such a pattern
// could never match and is far likelier to be a typo than an intent.
var ErrNoForgePrefix = errors.New(`pattern must start with a forge prefix, as in "github:owner/name"`)

// ErrIncludeWithoutExclude marks a scope that lists include patterns but no
// exclude pattern. Include only re-admits what an exclude hid, so such a file
// would hide nothing — far likelier an allowlist written by mistake than an
// intent, so it is reported like any other malformed file.
var ErrIncludeWithoutExclude = errors.New("include without exclude hides nothing: a repo leaves scope only when an exclude pattern matches it")

// Scope is the instance's repo scope. The zero value allows every repo.
type Scope struct {
	Exclude []string `json:"exclude"`
	Include []string `json:"include"`
}

// file is repos.json as parsed. Unknown top-level keys are ignored, which
// leaves room for later blocks (named groups) in the same file.
type file struct {
	Scope *Scope `json:"scope"`
}

// Parse reads repos.json, lower-casing and validating every pattern. A
// document without a "scope" key yields the zero Scope.
func Parse(data []byte) (Scope, error) {
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return Scope{}, fmt.Errorf("invalid JSON: %w", err)
	}
	if f.Scope == nil {
		return Scope{}, nil
	}
	exclude, err := normalized(f.Scope.Exclude)
	if err != nil {
		return Scope{}, fmt.Errorf("exclude: %w", err)
	}
	include, err := normalized(f.Scope.Include)
	if err != nil {
		return Scope{}, fmt.Errorf("include: %w", err)
	}
	if len(include) > 0 && len(exclude) == 0 {
		return Scope{}, ErrIncludeWithoutExclude
	}
	return Scope{Exclude: exclude, Include: include}, nil
}

// normalized lower-cases each pattern and rejects the malformed ones.
func normalized(patterns []string) ([]string, error) {
	out := make([]string, 0, len(patterns))
	for _, p := range patterns {
		p = strings.ToLower(strings.TrimSpace(p))
		forgeName, rest, ok := strings.Cut(p, ":")
		if !ok || forgeName == "" || rest == "" {
			return nil, fmt.Errorf("%q: %w", p, ErrNoForgePrefix)
		}
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("%q: %w", p, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// Allows reports whether the repo is in scope: it is, unless an Exclude
// pattern matches it and no Include pattern does. Matching is case-insensitive
// — Parse lower-cases the patterns and the key is lower-cased here — so a
// clone of FreaxNX01/Bridge cannot slip past github:freaxnx01/*.
func (s Scope) Allows(forgeName, owner, name string) bool {
	if len(s.Exclude) == 0 {
		return true
	}
	key := strings.ToLower(forgeName + ":" + owner + "/" + name)
	if !matchesAny(s.Exclude, key) {
		return true
	}
	return matchesAny(s.Include, key)
}

// matchesAny reports whether key matches one of the patterns. A pattern
// path.Match rejects cannot occur after Parse validated it, and counts as no
// match for a Scope built in code.
func matchesAny(patterns []string, key string) bool {
	for _, p := range patterns {
		if ok, err := path.Match(p, key); err == nil && ok {
			return true
		}
	}
	return false
}

// Active reports whether the scope hides anything at all. Include alone hides
// nothing: a repo is out of scope only by being excluded.
func (s Scope) Active() bool { return len(s.Exclude) > 0 }

// Load reads the scope from path. A missing file is no scope, not an error:
// a host that never wrote one sees every repo.
func Load(filePath string) (Scope, error) {
	data, err := os.ReadFile(filePath)
	if errors.Is(err, os.ErrNotExist) {
		return Scope{}, nil
	}
	if err != nil {
		return Scope{}, fmt.Errorf("repo scope %s: %w", filePath, err)
	}
	s, err := Parse(data)
	if err != nil {
		return Scope{}, fmt.Errorf("repo scope %s: %w", filePath, err)
	}
	return s, nil
}

// Reloader re-reads the scope file on every call so an edit applies while
// serve runs. A failed read keeps the last good scope — the zero scope before
// the first success, so a typo on a fresh host hides nothing.
//
// Call Current once per collect or per request and judge every repo against
// the Scope it returns: a call per repo is a file read per repo, and it lets
// one response answer half against the old scope and half against the new.
type Reloader struct {
	Path string
	Log  *slog.Logger // nil means slog.Default()

	mu      sync.Mutex
	last    Scope
	lastErr string
	load    func(string) (Scope, error) // nil means Load; tests stub it
}

// Current returns the scope in force plus the read error, if any. It warns
// only when the error text changes, so a broken file read once a minute does
// not flood the journal. The lock covers the read too: callers overlapping
// (collector tick and an API request) are serialized, so a slower read of the
// file before an edit cannot commit over a newer one as the last good scope.
// The file is tiny, so the wait is too.
func (r *Reloader) Current() (Scope, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.loader()(r.Path)
	if err != nil {
		if msg := err.Error(); msg != r.lastErr {
			r.lastErr = msg
			r.log().Warn("repo scope unreadable, keeping last good", "path", r.Path, "error", err)
		}
		return r.last, err
	}
	if r.lastErr != "" {
		r.lastErr = ""
		r.log().Info("repo scope readable again", "path", r.Path)
	}
	r.last = s
	return s, nil
}

func (r *Reloader) loader() func(string) (Scope, error) {
	if r.load != nil {
		return r.load
	}
	return Load
}

func (r *Reloader) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}
