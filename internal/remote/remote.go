// Package remote discovers per-owner forge token scopes and fetches the
// owned repositories across every configured forge, caching the result.
package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
)

// remoteTarget is a (forge, owner) tuple discovered via an .envrc file under a
// repos root. Each target is queried independently with credentials loaded by
// `direnv exec` from that target's Dir.
type remoteTarget struct {
	Dir   string
	Forge string
	Owner string
}

// TargetError is one discovered target's refresh failure, naming the forge,
// the owner and the directory whose .envrc holds the credentials it used.
type TargetError struct {
	Forge string
	Owner string
	Dir   string
	Err   error
}

// Error names the target and, when the forge rejected the credentials, points
// at the .envrc holding them — the one thing a user has to fix, and what
// distinguishes a dead token from an unreachable host.
func (e *TargetError) Error() string {
	label := e.Forge
	if e.Owner != "" {
		label += "/" + e.Owner
	}
	var authErr *forge.AuthError
	if errors.As(e.Err, &authErr) {
		return fmt.Sprintf("%s: %s — check the token in %s",
			label, authErr.Detail(), filepath.Join(e.Dir, ".envrc"))
	}
	return fmt.Sprintf("%s: %v", label, e.Err)
}

func (e *TargetError) Unwrap() error { return e.Err }

// Refresh discovers every forge target reachable from roots, fetches each
// owner's repos, writes the merged result to cachePath and the per-clone
// metadata to metaPath, and returns the refs. Every per-target error is
// returned, joined and each wrapped in a *TargetError, alongside whatever
// repos did succeed: a single failing forge does not lose the others, and an
// earlier transport failure does not mask a later rejected token.
//
// clones, when non-nil, is the caller's already-discovered clone list and is
// used verbatim for the metadata, sparing a second walk of the repos tree; nil
// makes Refresh discover the clones itself.
func Refresh(ctx context.Context, roots []string, clones []core.Repo, cachePath, metaPath string) ([]forge.RepoRef, error) {
	var targets []remoteTarget
	seen := map[string]bool{}
	for _, root := range roots {
		for _, t := range discoverRemoteTargets(root) {
			key := t.Forge + "|" + t.Owner + "|" + t.Dir
			if seen[key] {
				continue
			}
			seen[key] = true
			targets = append(targets, t)
		}
	}
	var all []forge.RepoRef
	var errs []error
	for _, t := range targets {
		repos, err := fetchTargetRepos(ctx, t)
		if err != nil {
			errs = append(errs, &TargetError{Forge: t.Forge, Owner: t.Owner, Dir: t.Dir, Err: err})
			continue
		}
		all = append(all, repos...)
	}
	// Best-effort cache writes: callers already have the fresh repos in `all`;
	// a write failure must not fail the refresh.
	_ = forge.WriteRepoCache(cachePath, forge.RepoCache{UpdatedAt: time.Now(), Repos: all})
	writeRepoMeta(metaPath, roots, clones, all, time.Now())
	return all, errors.Join(errs...)
}

// writeRepoMeta rebuilds the metadata cache from the refs this round fetched.
// Best-effort for the same reason as the repo cache above: the caller already
// holds the fresh repos, so a cache that cannot be locked, built or written
// must not fail the refresh.
func writeRepoMeta(metaPath string, roots []string, clones []core.Repo, refs []forge.RepoRef, now time.Time) {
	// Serializes against a concurrent clone-time UpsertRepoMeta — nav can have
	// a clone callback and a refresh in flight at once, and both rewrite the
	// whole file.
	lock, err := core.LockRepoMeta(metaPath)
	if err != nil {
		return
	}
	defer func() { _ = lock.Release() }() // best-effort unlock on exit

	// An unreadable meta cache is not an error here: existing only supplies
	// fallbacks for repos this round could not reach, so a nil map degrades to
	// "no fallbacks available" rather than losing the refresh.
	existing, _ := core.LoadRepoMeta(metaPath)
	// A root that could not be enumerated looks identical to "no clones under
	// it", which would prune every live entry keyed under that root. Leave the
	// previous file untouched instead and let the next refresh rewrite it.
	//
	// The error is not enough on its own: DiscoverRepos guards every walk with
	// dirExists, so a root whose forge subdirectories are absent — an unmounted
	// repos root, or -B/--base pointed outside the repos tree while metaPath
	// stays global — returns (nil, nil) and yields an empty map with no error.
	// Writing that would truncate the whole cache to {}. An empty map is only
	// safe to write when there was nothing to lose.
	meta, err := buildRepoMeta(roots, clones, refs, existing, now)
	if err == nil && (len(meta) > 0 || len(existing) == 0) {
		_ = core.SaveRepoMeta(metaPath, meta)
	}
}

// refIdentity is the case-insensitive forge+owner+name identity used to pair a
// fetched ref with a local clone. The separator cannot occur in any part.
func refIdentity(forgeName, owner, name string) string {
	return strings.ToLower(forgeName + "\x00" + owner + "\x00" + name)
}

// buildRepoMeta pairs the fetched refs with the clones under roots and returns
// the repo-meta.json map, keyed by each clone's root-relative path.
//
// clones, when non-nil, is taken as the authoritative clone list — including an
// empty slice, which means "no clones" and not "discover them"; nil walks the
// roots instead.
//
// A clone with no matching ref keeps its entry from existing, so a forge that
// failed this round loses nothing; an entry whose clone is gone from disk is
// dropped, so the file cannot grow without bound. A root that cannot be
// enumerated yields an error rather than a truncated map, because the caller
// cannot tell "root is empty" from "root is unreadable" once it has one.
func buildRepoMeta(roots []string, clones []core.Repo, refs []forge.RepoRef, existing map[string]core.RepoMeta, now time.Time) (map[string]core.RepoMeta, error) {
	if clones == nil {
		discovered, err := discoverClones(roots)
		if err != nil {
			return nil, err
		}
		clones = discovered
	}
	byIdentity := make(map[string]forge.RepoRef, len(refs))
	for _, r := range refs {
		byIdentity[refIdentity(r.Forge, r.Owner, r.Name)] = r
	}
	out := map[string]core.RepoMeta{}
	for _, repo := range clones {
		key := core.RepoMetaKey(roots, repo.Path)
		if _, done := out[key]; done {
			continue
		}
		prev, hadPrev := existing[key]
		ref, ok := byIdentity[refIdentity(repo.Forge, repo.Owner, repo.Name)]
		if !ok {
			if hadPrev {
				out[key] = prev
			}
			continue
		}
		entry := mergeRefIntoMeta(prev, ref, now)
		// Only a full refresh stamps refreshed_at — it is what `bridge
		// doctor` measures the whole cache's age with.
		entry.RefreshedAt = now.Unix()
		out[key] = entry
	}
	return out, nil
}

// discoverClones walks every root and returns the clones found under them, for
// the callers that have no list of their own (nav's refresh).
func discoverClones(roots []string) ([]core.Repo, error) {
	var out []core.Repo
	for _, root := range roots {
		repos, err := core.DiscoverRepos(root)
		if err != nil {
			return nil, fmt.Errorf("discover repos under %s: %w", root, err)
		}
		out = append(out, repos...)
	}
	return out, nil
}

// reportsDescription reports whether the forge's ListRepos fills Description,
// which makes an empty description authoritative rather than "not fetched".
// GitHub, GitLab and Forgejo do (internal/forge/github.go, gitlab.go,
// forgejo.go); ADO and any forge not listed here do not.
func reportsDescription(forgeName string) bool {
	switch strings.ToLower(forgeName) {
	case "github", "gitlab", "forgejo":
		return true
	default:
		return false
	}
}

// reportsTopics reports whether the forge's ListRepos fills Topics, which makes
// an empty topic list authoritative rather than "not fetched". Only GitHub does
// (internal/forge/github.go); GitLab and Forgejo leave Topics unset even though
// their APIs carry them.
func reportsTopics(forgeName string) bool {
	return strings.ToLower(forgeName) == "github"
}

// mergeRefIntoMeta overlays the ref's fields onto the previously cached entry.
// A field the ref's forge cannot report keeps its cached value, so a plain
// overwrite cannot blank a GitLab/Forgejo clone's topics or an ADO clone's
// description. A field the forge does report is taken verbatim, empty included,
// so a description or topic cleared on the forge is evicted from the cache
// instead of matching keyword lookups forever (#321).
func mergeRefIntoMeta(prev core.RepoMeta, ref forge.RepoRef, now time.Time) core.RepoMeta {
	merged := core.RepoMeta{
		Description:   ref.Description,
		Topics:        ref.Topics,
		DefaultBranch: ref.DefaultBranch,
		RemoteURL:     ref.SSHURL,
		FetchedAt:     now.Unix(),
		// refreshed_at describes the cache, not this entry: it is carried over
		// untouched so a clone-time upsert cannot claim a full refresh.
		RefreshedAt: prev.RefreshedAt,
	}
	if merged.Description == "" && !reportsDescription(ref.Forge) {
		merged.Description = prev.Description
	}
	if len(merged.Topics) == 0 && !reportsTopics(ref.Forge) {
		merged.Topics = prev.Topics
	}
	if merged.DefaultBranch == "" {
		merged.DefaultBranch = prev.DefaultBranch
	}
	if merged.RemoteURL == "" {
		merged.RemoteURL = prev.RemoteURL
	}
	return merged
}

// UpsertRepoMeta merges ref into the repo-meta.json entry for the clone at
// repoPath and writes the file back, leaving every other entry untouched.
// Used right after a clone, when the ref that discovered the repo is in hand,
// so a new clone is keyword-searchable before the next full refresh.
//
// An unreadable cache is returned as an error and not written: saving a
// one-entry map over it would drop every other repo's metadata. The whole
// read-modify-write runs under the cache lock, so a concurrent clone or
// refresh cannot overwrite the entry with its own view of the file.
func UpsertRepoMeta(metaPath string, roots []string, repoPath string, ref forge.RepoRef, now time.Time) error {
	lock, err := core.LockRepoMeta(metaPath)
	if err != nil {
		return fmt.Errorf("lock repo meta %s: %w", metaPath, err)
	}
	defer func() { _ = lock.Release() }() // best-effort unlock on exit
	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		return fmt.Errorf("load repo meta %s: %w", metaPath, err)
	}
	key := core.RepoMetaKey(roots, repoPath)
	meta[key] = mergeRefIntoMeta(meta[key], ref, now)
	if err := core.SaveRepoMeta(metaPath, meta); err != nil {
		return fmt.Errorf("save repo meta %s: %w", metaPath, err)
	}
	return nil
}

// discoverRemoteTargets walks the well-known repos-root layout patterns and
// emits one target per .envrc-marked directory:
//
//	github/<owner>/[<public|private>/].envrc → {github, owner}
//	gitlab/<owner>/.envrc                     → {gitlab, owner}
//	git-forgejo/.envrc                        → {forgejo, freax}
//	ado/.envrc                                → {ado, ""}
//
// GitHub is the only forge that nests an extra visibility level, so its token
// .envrc may live at github/<owner>/<visibility>/.envrc; we accept either
// placement and emit a single deduped target per owner.
//
// Owner-less ADO is intentional: ADO clones live under ado/<project>/<repo>
// where "project" is the API's project.name, not a forge-level owner.
func discoverRemoteTargets(root string) []remoteTarget {
	var out []remoteTarget
	if d := filepath.Join(root, "github"); dirExists(d) {
		owners, _ := os.ReadDir(d)
		for _, o := range owners {
			if !o.IsDir() {
				continue
			}
			ownerDir := filepath.Join(d, o.Name())
			markerDir := ownerEnvrcDir(ownerDir)
			if markerDir != "" {
				out = append(out, remoteTarget{Dir: markerDir, Forge: "github", Owner: o.Name()})
			}
		}
	}
	if d := filepath.Join(root, "gitlab"); dirExists(d) {
		owners, _ := os.ReadDir(d)
		for _, o := range owners {
			if !o.IsDir() {
				continue
			}
			ownerDir := filepath.Join(d, o.Name())
			if fileExists(filepath.Join(ownerDir, ".envrc")) {
				out = append(out, remoteTarget{Dir: ownerDir, Forge: "gitlab", Owner: o.Name()})
			}
		}
	}
	if d := filepath.Join(root, "git-forgejo"); dirExists(d) && fileExists(filepath.Join(d, ".envrc")) {
		out = append(out, remoteTarget{Dir: d, Forge: "forgejo", Owner: "freax"})
	}
	if d := filepath.Join(root, "ado"); dirExists(d) && fileExists(filepath.Join(d, ".envrc")) {
		out = append(out, remoteTarget{Dir: d, Forge: "ado"})
	}
	return out
}

// EnvFromDirenv resolves the named env vars under dir's direnv scope (falling
// back to the process env when direnv is absent), for callers outside this
// package that need a per-dir token — e.g. `bridge create`.
func EnvFromDirenv(dir string, vars []string) map[string]string {
	return envFromDirenv(dir, vars)
}

// envFromDirenv reads the named env vars under dir's direnv scope. Missing vars
// come back as empty strings. Falls back to the parent process env when direnv
// is absent or fails, so tests without direnv still resolve tokens.
func envFromDirenv(dir string, vars []string) map[string]string {
	return envFromDirenvIn(dir, vars, nil)
}

// envFromDirenvIn is envFromDirenv run under env instead of this process's
// environment; nil means this process's own. `direnv exec` passes its
// environment through, so env decides what a scope that exports nothing
// answers — and the fallbacks read env too, so both paths agree.
func envFromDirenvIn(dir string, vars, env []string) map[string]string {
	getenv := os.Getenv
	if env != nil {
		getenv = func(key string) string { return lookupEnv(env, key) }
	}
	result := make(map[string]string, len(vars))
	if _, err := exec.LookPath("direnv"); err != nil {
		for _, v := range vars {
			result[v] = getenv(v)
		}
		return result
	}
	// direnv records its approval under the canonical path, but `direnv exec`
	// against a symlinked path (e.g. a repos root of ~/repos -> ~/projects/repos)
	// reports "blocked". Resolve the symlink first so approval matches; fall back
	// to the original path if it can't be resolved (e.g. doesn't exist yet).
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	var script strings.Builder
	for _, v := range vars {
		script.WriteString(`printf '%s\n' "${`)
		script.WriteString(v)
		script.WriteString(`:-}"; `)
	}
	cmd := exec.Command("direnv", "exec", dir, "sh", "-c", script.String())
	cmd.Env = env
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	if err != nil {
		for _, v := range vars {
			result[v] = getenv(v)
		}
		return result
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, v := range vars {
		if i < len(lines) {
			result[v] = lines[i]
		} else {
			result[v] = ""
		}
	}
	return result
}

// GitHubToken resolves the GitHub token for owner from its .envrc scope across
// roots (the same per-owner discovery Refresh uses). Returns ok=false when no
// github target for that owner is found or the token is empty.
func GitHubToken(roots []string, owner string) (string, bool) {
	return githubTokenIn(roots, owner, nil)
}

// GitHubTokenIn is GitHubToken resolved under env instead of this process's
// environment. A scope whose .envrc exports no token answers with the token
// env carries, so a caller judging what another process would resolve — the
// cockpit preview mirroring the dispatch tick (#498) — passes that process's
// environment rather than its own.
func GitHubTokenIn(env []string) func(roots []string, owner string) (string, bool) {
	if env == nil {
		env = []string{}
	}
	return func(roots []string, owner string) (string, bool) {
		return githubTokenIn(roots, owner, env)
	}
}

func githubTokenIn(roots []string, owner string, procEnv []string) (string, bool) {
	for _, root := range roots {
		for _, t := range discoverRemoteTargets(root) {
			if t.Forge != "github" || t.Owner != owner {
				continue
			}
			env := envFromDirenvIn(t.Dir, []string{"GH_TOKEN", "GITHUB_TOKEN"}, procEnv)
			tok := env["GH_TOKEN"]
			if tok == "" {
				tok = env["GITHUB_TOKEN"]
			}
			if tok != "" {
				return tok, true
			}
		}
	}
	return "", false
}

// lookupEnv returns key's value in env, last assignment winning as it does
// for exec.Cmd.Env; "" when key is absent.
func lookupEnv(env []string, key string) string {
	val := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val = v
		}
	}
	return val
}

// ForgejoEnv resolves dir's Forgejo token and API base as one pair, from one
// direnv scope. `direnv exec` passes the process env through, so a base set
// only on the service (bridge-mcp's EnvironmentFile) still arrives here, with
// the .envrc winning when it exports one too. When the scope yields no token,
// both values come from the process env instead — mixing a scoped token with a
// base from anywhere else is how a self-hosted token reaches a foreign host
// (#204), so the two are never resolved separately.
func ForgejoEnv(dir string) (token, api string) {
	env := envFromDirenv(dir, []string{"FORGEJO_TOKEN", "BRIDGE_FORGEJO_API"})
	if env["FORGEJO_TOKEN"] == "" {
		return os.Getenv("FORGEJO_TOKEN"), os.Getenv("BRIDGE_FORGEJO_API")
	}
	return env["FORGEJO_TOKEN"], env["BRIDGE_FORGEJO_API"]
}

// ForgejoCredentials resolves the Forgejo token and its API base from the
// (owner-less) git-forgejo .envrc scope across roots, mirroring how
// fetchTargetRepos resolves them internally. The first target with a token
// decides, even when its scope has no base: borrowing another scope's base
// would pair the token with a host it was not issued for. Returns ok=false when
// no git-forgejo dir is found or the token is empty.
func ForgejoCredentials(roots []string) (token, api string, ok bool) {
	for _, root := range roots {
		for _, t := range discoverRemoteTargets(root) {
			if t.Forge != "forgejo" {
				continue
			}
			if tok, base := ForgejoEnv(t.Dir); tok != "" {
				return tok, base, true
			}
		}
	}
	return "", "", false
}

// apiBase resolves a BRIDGE_*_API base URL: the per-forge .envrc value (direnv
// scope) wins, falling back to the process env. The API base lives next to the
// token in each forge's .envrc, so reading os.Getenv alone misses it when
// bridge runs outside that direnv scope and the client then falls back to the
// forge's public host.
func apiBase(env map[string]string, name string) string {
	if v := env[name]; v != "" {
		return v
	}
	return os.Getenv(name)
}

func fetchTargetRepos(ctx context.Context, t remoteTarget) ([]forge.RepoRef, error) {
	switch t.Forge {
	case "github":
		env := envFromDirenv(t.Dir, []string{"GH_TOKEN", "GITHUB_TOKEN", "BRIDGE_GITHUB_API"})
		tok := env["GH_TOKEN"]
		if tok == "" {
			tok = env["GITHUB_TOKEN"]
		}
		if tok == "" {
			return nil, nil
		}
		c := forge.NewGithubClient(tok, apiBase(env, "BRIDGE_GITHUB_API"))
		return c.ListRepos(ctx, t.Owner)
	case "gitlab":
		env := envFromDirenv(t.Dir, []string{"GITLAB_TOKEN", "BRIDGE_GITLAB_API"})
		tok := env["GITLAB_TOKEN"]
		if tok == "" {
			return nil, nil
		}
		c := forge.NewGitlabClient(tok, apiBase(env, "BRIDGE_GITLAB_API"))
		return c.ListRepos(ctx, t.Owner)
	case "forgejo":
		tok, api := ForgejoEnv(t.Dir)
		if tok == "" {
			return nil, nil
		}
		c := forge.NewForgejoClient(tok, api)
		return c.ListRepos(ctx, t.Owner)
	case "ado":
		env := envFromDirenv(t.Dir, []string{"AZURE_DEVOPS_ORG_URL", "AZURE_DEVOPS_EXT_PAT", "ADO_PAT"})
		orgURL := env["AZURE_DEVOPS_ORG_URL"]
		if api := os.Getenv("BRIDGE_ADO_API"); api != "" {
			orgURL = api
		}
		if orgURL == "" {
			return nil, nil
		}
		tok := env["AZURE_DEVOPS_EXT_PAT"]
		if tok == "" {
			tok = env["ADO_PAT"]
		}
		if tok == "" {
			return nil, nil
		}
		c := forge.NewADOClient(tok, orgURL)
		return c.ListRepos(ctx, "")
	}
	return nil, nil
}

// ownerEnvrcDir returns the directory holding the token .envrc for a GitHub
// owner: ownerDir itself when github/<owner>/.envrc exists, else the first
// immediate subdirectory carrying an .envrc (the github/<owner>/<visibility>/
// layout). Returns "" when no marker is found.
func ownerEnvrcDir(ownerDir string) string {
	if fileExists(filepath.Join(ownerDir, ".envrc")) {
		return ownerDir
	}
	subs, _ := os.ReadDir(ownerDir)
	for _, s := range subs {
		if s.IsDir() && fileExists(filepath.Join(ownerDir, s.Name(), ".envrc")) {
			return filepath.Join(ownerDir, s.Name())
		}
	}
	return ""
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}
