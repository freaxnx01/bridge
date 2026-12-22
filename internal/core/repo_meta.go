package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/freaxnx01/bridge/internal/store"
)

// RepoMetaTTL is how old repo-meta.json may get before it counts as stale
// (docs/specs/2026-04-19-bridge-keyword-metadata-search-design.md).
const RepoMetaTTL = 7 * 24 * time.Hour

// RepoMeta is per-repo metadata cached from forge APIs by `bridge list -r`.
// Keyed in repo-meta.json by relative path under the repos root.
type RepoMeta struct {
	Description   string   `json:"description,omitempty"`
	Topics        []string `json:"topics,omitempty"`
	DefaultBranch string   `json:"default_branch,omitempty"`
	RemoteURL     string   `json:"remote_url,omitempty"`
	FetchedAt     int64    `json:"fetched_at,omitempty"` // Unix seconds this entry last got forge data
	// RefreshedAt is the Unix second of the full `bridge list -r --refresh`
	// that wrote this entry. A clone-time upsert stamps FetchedAt on its one
	// entry and leaves this alone, so the two cannot be confused: only this
	// one says anything about the cache as a whole.
	RefreshedAt int64 `json:"refreshed_at,omitempty"`
}

// LoadRepoMeta reads the on-disk metadata cache. Missing file → empty map, no error.
// Tolerates unknown extra fields per encoding/json defaults.
func LoadRepoMeta(path string) (map[string]RepoMeta, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]RepoMeta{}, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return map[string]RepoMeta{}, nil
	}
	out := map[string]RepoMeta{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// MergeRepoMeta fills empty Topics / Desc / DefaultBranch / RemoteURL fields on
// each repo from meta keyed by the repo's path-relative-to-its-base. With
// multiple roots configured (gap G3 / #86) each repo's path is matched
// against every root and the first one yielding a "non-escaping" relative
// path wins. Existing non-empty fields are preserved. Missing cache entries
// leave fields untouched. Pure function — testable without disk.
func MergeRepoMeta(repos []Repo, reposRoots []string, meta map[string]RepoMeta) []Repo {
	if len(meta) == 0 {
		return repos
	}
	out := make([]Repo, len(repos))
	for i, r := range repos {
		rel := bestRelUnder(reposRoots, r.Path)
		m, ok := meta[rel]
		if !ok {
			out[i] = r
			continue
		}
		if r.Desc == "" {
			r.Desc = m.Description
		}
		if len(r.Topics) == 0 && len(m.Topics) > 0 {
			r.Topics = m.Topics
		}
		if r.DefaultBranch == "" {
			r.DefaultBranch = m.DefaultBranch
		}
		if r.RemoteURL == "" {
			r.RemoteURL = m.RemoteURL
		}
		out[i] = r
	}
	return out
}

// RepoMetaKey returns the repo-meta.json key for a repo path: its shortest
// non-escaping path relative to any of roots, falling back to the path itself
// when no root matches. Writers use it so their keys match what MergeRepoMeta
// resolves on read.
func RepoMetaKey(roots []string, repoPath string) string {
	return bestRelUnder(roots, repoPath)
}

// NewestRepoMetaRefresh returns the most recent refreshed_at across meta, and
// false when no entry carries one. It deliberately ignores fetched_at: a single
// clone stamps that on its own entry, which would otherwise push the cache's
// reported age back to zero while every other entry stayed frozen.
//
// The newest stamp, not the oldest, measures the cache's age: a clone whose
// forge keeps failing keeps its old entry — and its old stamp — by design.
func NewestRepoMetaRefresh(meta map[string]RepoMeta) (time.Time, bool) {
	var newest int64
	for _, m := range meta {
		if m.RefreshedAt > newest {
			newest = m.RefreshedAt
		}
	}
	if newest == 0 {
		return time.Time{}, false
	}
	return time.Unix(newest, 0), true
}

// LockRepoMeta blocks until it holds the write lock for the cache at path.
// Every read-modify-write of the file must take it: a full refresh and a
// clone-time upsert both rewrite the whole map, so unsynchronized they lose
// each other's entries — AtomicWrite rules out a torn file, not a lost update.
// Release the returned lock exactly once.
func LockRepoMeta(path string) (store.Lock, error) {
	return store.AcquireLock(path + ".lock")
}

// SaveRepoMeta atomically writes the metadata cache. A nil map writes an empty
// object rather than "null", keeping the file loadable.
func SaveRepoMeta(path string, meta map[string]RepoMeta) error {
	if meta == nil {
		meta = map[string]RepoMeta{}
	}
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return store.AtomicWrite(path, b)
}

func relUnder(base, p string) string {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(strings.TrimPrefix(rel, "./"))
}

// bestRelUnder returns the shortest non-escaping rel-path of p under any of
// the bases. An "escaping" rel starts with "../" (the base is unrelated to
// p). Falls back to p when no base matches.
func bestRelUnder(bases []string, p string) string {
	best := p
	for _, b := range bases {
		r := relUnder(b, p)
		if strings.HasPrefix(r, "../") || r == ".." {
			continue
		}
		if best == p || len(r) < len(best) {
			best = r
		}
	}
	return best
}
