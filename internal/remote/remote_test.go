package remote

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
)

func TestDiscoverRemoteTargets_LayoutVariants(t *testing.T) {
	root := t.TempDir()
	// github owner with .envrc at owner level
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	// github owner with .envrc only under visibility subdirs (several of them)
	// must collapse to exactly one target (ownerEnvrcDir picks the first marker)
	mustMkdirEnvrc(t, filepath.Join(root, "github", "globex", "public"))
	mustMkdirEnvrc(t, filepath.Join(root, "github", "globex", "private"))
	// gitlab owner with .envrc at owner level
	mustMkdirEnvrc(t, filepath.Join(root, "gitlab", "initech"))
	// forgejo + ado markers at fixed locations
	mustMkdirEnvrc(t, filepath.Join(root, "git-forgejo"))
	mustMkdirEnvrc(t, filepath.Join(root, "ado"))
	// github owner WITHOUT any .envrc -> no target
	if err := os.MkdirAll(filepath.Join(root, "github", "noenv"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := discoverRemoteTargets(root)

	want := map[string]string{ // forge|owner -> present
		"github|acme":    "",
		"github|globex":  "",
		"gitlab|initech": "",
		"forgejo|freax":  "",
		"ado|":           "",
	}
	if len(got) != len(want) {
		t.Fatalf("discoverRemoteTargets returned %d targets, want %d: %+v", len(got), len(want), got)
	}
	for _, tgt := range got {
		key := tgt.Forge + "|" + tgt.Owner
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected target %q (%+v)", key, tgt)
		}
	}
}

func TestRefresh_NoToken_WritesCacheNoNetwork(t *testing.T) {
	root := t.TempDir()
	// A github owner marker but no GH_TOKEN in scope -> fetchTargetRepos returns
	// (nil, nil), so Refresh writes an empty cache without any network call.
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")

	repos, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if len(repos) != 0 {
		t.Errorf("repos = %d, want 0 (no token)", len(repos))
	}
	if _, err := forge.ReadRepoCache(cachePath); err != nil {
		t.Errorf("cache not written: %v", err)
	}
}

func TestRefresh_WritesRepoMetaBesideRemoteList(t *testing.T) {
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	mustMkRepo(t, root, "github/acme/public/bridge")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")

	if _, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	// No token, so no refs — but the file must still be written, with an entry
	// absent rather than the file missing.
	if _, err := os.Stat(metaPath); err != nil {
		t.Fatalf("repo-meta.json not written: %v", err)
	}
	if _, err := core.LoadRepoMeta(metaPath); err != nil {
		t.Errorf("written repo-meta.json is not loadable: %v", err)
	}
}

func TestRefresh_MetaWriteFailure_DoesNotFailTheRefresh(t *testing.T) {
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	// A directory where the file should go: every write to it fails.
	metaDir := t.TempDir()
	metaPath := filepath.Join(metaDir, "repo-meta.json")
	if err := os.MkdirAll(metaPath, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath); err != nil {
		t.Errorf("a failed meta write must not fail Refresh, got %v", err)
	}
}

func TestGitHubToken_ResolvesOwnerScope(t *testing.T) {
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "freaxnx01"))
	t.Setenv("GH_TOKEN", "tok-abc")

	tok, ok := GitHubToken([]string{root}, "freaxnx01")
	if !ok || tok != "tok-abc" {
		t.Errorf("GitHubToken = %q,%v, want tok-abc,true", tok, ok)
	}

	if _, ok := GitHubToken([]string{root}, "nobody"); ok {
		t.Errorf("unknown owner should not resolve")
	}
}

func TestForgejoCredentials_ResolvesFromGitForgejoDir(t *testing.T) {
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "git-forgejo"))
	t.Setenv("FORGEJO_TOKEN", "fj-tok")

	tok, _, ok := ForgejoCredentials([]string{root})
	if !ok || tok != "fj-tok" {
		t.Errorf("ForgejoCredentials = %q,%v, want fj-tok,true", tok, ok)
	}
}

func TestForgejoCredentials_NoneFound(t *testing.T) {
	root := t.TempDir() // no git-forgejo dir
	t.Setenv("FORGEJO_TOKEN", "")
	if _, _, ok := ForgejoCredentials([]string{root}); ok {
		t.Errorf("missing git-forgejo dir should not resolve")
	}
}

// TestForgejoCredentials_PairsFromOneScope pins #204: the base must come from
// the same scope that yielded the token (the process env counts, since direnv
// passes it through), never borrowed from a different root's .envrc.
func TestForgejoCredentials_PairsFromOneScope(t *testing.T) {
	if _, err := exec.LookPath("direnv"); err != nil {
		t.Skip("direnv not installed")
	}
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "cfg"))
	t.Setenv("FORGEJO_TOKEN", "")

	mkRoot := func(envrc string) string {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "git-forgejo")
		mustMkdirEnvrc(t, dir)
		if err := os.WriteFile(filepath.Join(dir, ".envrc"), []byte(envrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("direnv", "allow", dir).CombinedOutput(); err != nil {
			t.Fatalf("direnv allow: %v: %s", err, out)
		}
		return root
	}
	tokenOnly := mkRoot("export FORGEJO_TOKEN=a-tok\n")
	both := mkRoot("export FORGEJO_TOKEN=b-tok\nexport BRIDGE_FORGEJO_API=https://b.example\n")

	tests := []struct {
		name, envAPI     string
		roots            []string
		wantTok, wantAPI string
	}{
		{"both in envrc", "", []string{both}, "b-tok", "https://b.example"},
		{"base only on the service", "https://svc.example", []string{tokenOnly}, "a-tok", "https://svc.example"},
		{"no base anywhere", "", []string{tokenOnly}, "a-tok", ""},
		{"base not borrowed from another root", "", []string{tokenOnly, both}, "a-tok", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("BRIDGE_FORGEJO_API", tt.envAPI)
			tok, api, ok := ForgejoCredentials(tt.roots)
			if !ok || tok != tt.wantTok || api != tt.wantAPI {
				t.Errorf("got %q,%q,%v want %q,%q,true", tok, api, ok, tt.wantTok, tt.wantAPI)
			}
		})
	}
}

// TestEnvFromDirenv_SymlinkedDir_ResolvesVars guards the real-world bug where a
// repos root is a symlink (e.g. ~/repos -> ~/projects/repos): direnv records its
// approval under the canonical path, but `direnv exec` against the symlink path
// reports "blocked", so without resolving the symlink first bridge falls back to
// the (empty) process env and loses BRIDGE_FORGEJO_API.
func TestEnvFromDirenv_SymlinkedDir_ResolvesVars(t *testing.T) {
	if _, err := exec.LookPath("direnv"); err != nil {
		t.Skip("direnv not installed")
	}
	// realDir is the canonical, direnv-allowed dir.
	realDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realDir = filepath.Join(realDir, "git-forgejo")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, ".envrc"), []byte("export FOO=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Isolate direnv's allow database so the test never touches the host config.
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "cfg"))
	if out, err := exec.Command("direnv", "allow", realDir).CombinedOutput(); err != nil {
		t.Fatalf("direnv allow: %v: %s", err, out)
	}
	// linkDir is a symlink pointing at realDir's parent — callers reach the
	// .envrc via the symlink path, exactly as a symlinked repos root would.
	linkParent := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(realDir), linkParent); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(linkParent, "git-forgejo")

	// FOO must NOT be in the process env, so the only source is the .envrc.
	t.Setenv("FOO", "")

	got := EnvFromDirenv(symlinkDir, []string{"FOO"})
	if got["FOO"] != "bar" {
		t.Fatalf("EnvFromDirenv via symlink = %q, want \"bar\" (symlink not resolved before direnv exec)", got["FOO"])
	}
}

func TestFetchTargetRepos_Forgejo_ResolvesAPIBaseFromEnvrc(t *testing.T) {
	if _, err := exec.LookPath("direnv"); err != nil {
		t.Skip("direnv not installed")
	}
	// A stand-in for the self-hosted Forgejo. The API base lives only in the
	// .envrc (direnv scope), never in the process env — exactly the homelab
	// layout. Without the fix the client falls back to codeberg.org and never
	// hits this server.
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/api/v1/users/freax/repos" {
			t.Errorf("request path = %q, want /api/v1/users/freax/repos", r.URL.Path)
		}
		// The client pages until an empty page, so only page 1 has the repo.
		if r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`[{"name":"obsidian-me","default_branch":"main"}]`))
	}))
	defer srv.Close()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "git-forgejo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	envrc := "export FORGEJO_TOKEN=fj-tok\nexport BRIDGE_FORGEJO_API=" + srv.URL + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".envrc"), []byte(envrc), 0o644); err != nil {
		t.Fatal(err)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "cfg"))
	if out, err := exec.Command("direnv", "allow", dir).CombinedOutput(); err != nil {
		t.Fatalf("direnv allow: %v: %s", err, out)
	}
	// The API base must come only from the .envrc, not the process env.
	t.Setenv("BRIDGE_FORGEJO_API", "")

	repos, err := fetchTargetRepos(context.Background(), remoteTarget{Forge: "forgejo", Owner: "freax", Dir: dir})
	if err != nil {
		t.Fatalf("fetchTargetRepos: %v", err)
	}
	if hits == 0 {
		t.Fatal("server never hit: API base not resolved from .envrc (client used codeberg.org default)")
	}
	if len(repos) != 1 || repos[0].Name != "obsidian-me" {
		t.Fatalf("repos = %+v, want one obsidian-me", repos)
	}
}

// mustMkRepo creates a git-looking repo dir under root so DiscoverRepos finds it.
func mustMkRepo(t *testing.T, root, rel string) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Join(p, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildRepoMeta_MatchesRefsToClonesCaseInsensitively(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "github/acme/public/bridge")
	now := time.Unix(1789000000, 0)

	got, err := buildRepoMeta([]string{root}, nil, []forge.RepoRef{{
		Forge: "github", Owner: "ACME", Name: "Bridge",
		Description: "repo navigator", Topics: []string{"go"},
		DefaultBranch: "main", SSHURL: "git@github.com:acme/bridge.git",
	}}, nil, now)
	if err != nil {
		t.Fatalf("buildRepoMeta: %v", err)
	}

	entry, ok := got["github/acme/public/bridge"]
	if !ok {
		t.Fatalf("no entry for the clone, got keys %+v", got)
	}
	if entry.Description != "repo navigator" || entry.DefaultBranch != "main" {
		t.Errorf("entry not populated from the ref: %+v", entry)
	}
	if entry.RemoteURL != "git@github.com:acme/bridge.git" {
		t.Errorf("remote_url should come from the ref SSH URL: %+v", entry)
	}
	if entry.FetchedAt != now.Unix() {
		t.Errorf("FetchedAt = %d, want %d", entry.FetchedAt, now.Unix())
	}
	if entry.RefreshedAt != now.Unix() {
		t.Errorf("RefreshedAt = %d, want %d — a full refresh stamps it", entry.RefreshedAt, now.Unix())
	}
}

func TestBuildRepoMeta_UnmatchedCloneKeepsExistingEntry(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "github/acme/public/bridge")
	existing := map[string]core.RepoMeta{
		"github/acme/public/bridge": {Description: "from a healthier day", FetchedAt: 1},
	}
	// No refs at all — e.g. the token 401'd this round.
	got, err := buildRepoMeta([]string{root}, nil, nil, existing, time.Unix(1789000000, 0))
	if err != nil {
		t.Fatalf("buildRepoMeta: %v", err)
	}

	entry, ok := got["github/acme/public/bridge"]
	if !ok {
		t.Fatalf("a failed forge must not drop the entry, got %+v", got)
	}
	if entry.Description != "from a healthier day" || entry.FetchedAt != 1 {
		t.Errorf("stale entry must be preserved verbatim: %+v", entry)
	}
}

func TestBuildRepoMeta_DropsEntriesForReposNoLongerOnDisk(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "github/acme/public/bridge")
	existing := map[string]core.RepoMeta{
		"github/acme/public/bridge":  {Description: "still here"},
		"github/acme/public/deleted": {Description: "clone is gone"},
	}
	got, err := buildRepoMeta([]string{root}, nil, nil, existing, time.Unix(1789000000, 0))
	if err != nil {
		t.Fatalf("buildRepoMeta: %v", err)
	}

	if _, ok := got["github/acme/public/deleted"]; ok {
		t.Errorf("entry for a vanished clone must be dropped: %+v", got)
	}
	if _, ok := got["github/acme/public/bridge"]; !ok {
		t.Errorf("entry for a present clone must survive: %+v", got)
	}
}

// TestBuildRepoMeta_RefWithoutTopicsKeepsCachedOnes guards the forges that do
// not report every field: ADO carries neither description nor topics, GitLab
// and Forgejo carry no topics. Overwriting the entry wholesale would blank the
// cached data those clones depend on for keyword lookups.
func TestBuildRepoMeta_RefWithoutTopicsKeepsCachedOnes(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "ado/platform/deploy-tools")
	existing := map[string]core.RepoMeta{
		"ado/platform/deploy-tools": {
			Description: "deployment helpers",
			Topics:      []string{"infra", "nextgen"},
			RemoteURL:   "git@ssh.dev.azure.com:v3/acme/platform/deploy-tools",
		},
	}
	// An ADO-shaped ref: name/branch only, no description, no topics.
	refs := []forge.RepoRef{{
		Forge: "ado", Owner: "platform", Name: "deploy-tools", DefaultBranch: "main",
	}}

	got, err := buildRepoMeta([]string{root}, nil, refs, existing, time.Unix(1789000000, 0))
	if err != nil {
		t.Fatalf("buildRepoMeta: %v", err)
	}

	entry, ok := got["ado/platform/deploy-tools"]
	if !ok {
		t.Fatalf("no entry for the clone, got keys %+v", got)
	}
	if entry.Description != "deployment helpers" {
		t.Errorf("Description = %q, want the cached one kept (ref carries none)", entry.Description)
	}
	if len(entry.Topics) != 2 || entry.Topics[0] != "infra" {
		t.Errorf("Topics = %+v, want the cached ones kept (ref carries none)", entry.Topics)
	}
	if entry.RemoteURL != "git@ssh.dev.azure.com:v3/acme/platform/deploy-tools" {
		t.Errorf("RemoteURL = %q, want the cached one kept (ref carries none)", entry.RemoteURL)
	}
	if entry.DefaultBranch != "main" {
		t.Errorf("DefaultBranch = %q, want the ref's value", entry.DefaultBranch)
	}
	if entry.FetchedAt != 1789000000 {
		t.Errorf("FetchedAt = %d, want the refresh timestamp", entry.FetchedAt)
	}
}

// TestMergeRefIntoMeta_EmptyField_ClearsOnlyWhenForgeReportsIt guards #321: an
// empty field is authoritative only for a forge whose list API reports it, so a
// description or topic cleared on GitHub is evicted instead of sticking forever.
func TestMergeRefIntoMeta_EmptyField_ClearsOnlyWhenForgeReportsIt(t *testing.T) {
	prev := core.RepoMeta{
		Description: "old description",
		Topics:      []string{"stale-topic"},
	}
	tests := []struct {
		forge           string
		wantDescription string
		wantTopics      []string
	}{
		{forge: "github", wantDescription: "", wantTopics: nil},
		{forge: "GitHub", wantDescription: "", wantTopics: nil},
		{forge: "gitlab", wantDescription: "", wantTopics: []string{"stale-topic"}},
		{forge: "forgejo", wantDescription: "", wantTopics: []string{"stale-topic"}},
		{forge: "ado", wantDescription: "old description", wantTopics: []string{"stale-topic"}},
		{forge: "bitbucket", wantDescription: "old description", wantTopics: []string{"stale-topic"}},
	}
	for _, tt := range tests {
		t.Run(tt.forge, func(t *testing.T) {
			ref := forge.RepoRef{Forge: tt.forge, Owner: "acme", Name: "bridge", DefaultBranch: "main"}

			got := mergeRefIntoMeta(prev, ref, time.Unix(1789000000, 0))

			if got.Description != tt.wantDescription {
				t.Errorf("Description = %q, want %q", got.Description, tt.wantDescription)
			}
			if len(got.Topics) != len(tt.wantTopics) || (len(tt.wantTopics) > 0 && got.Topics[0] != tt.wantTopics[0]) {
				t.Errorf("Topics = %+v, want %+v", got.Topics, tt.wantTopics)
			}
		})
	}
}

// TestBuildRepoMeta_GithubRefClearedFields_ClearsCachedOnes is the end-to-end
// counterpart: GitHub reports both fields, so a ref carrying neither means the
// repo genuinely has neither and the cached values must go.
func TestBuildRepoMeta_GithubRefClearedFields_ClearsCachedOnes(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "github/acme/public/bridge")
	existing := map[string]core.RepoMeta{
		"github/acme/public/bridge": {Description: "gone on github", Topics: []string{"removed"}},
	}
	refs := []forge.RepoRef{{Forge: "github", Owner: "acme", Name: "bridge", DefaultBranch: "main"}}

	got, err := buildRepoMeta([]string{root}, nil, refs, existing, time.Unix(1789000000, 0))
	if err != nil {
		t.Fatalf("buildRepoMeta: %v", err)
	}

	entry := got["github/acme/public/bridge"]
	if entry.Description != "" {
		t.Errorf("Description = %q, want cleared (GitHub reports descriptions)", entry.Description)
	}
	if len(entry.Topics) != 0 {
		t.Errorf("Topics = %+v, want cleared (GitHub reports topics)", entry.Topics)
	}
}

func TestBuildRepoMeta_UnreadableRoot_ReturnsError(t *testing.T) {
	root := mustUnreadableForgeRoot(t)

	if _, err := buildRepoMeta([]string{root}, nil, nil, nil, time.Unix(1789000000, 0)); err == nil {
		t.Fatal("an unreadable root must surface as an error, not as an empty map")
	}
}

// TestBuildRepoMeta_SuppliedClones_DoesNotWalkRoots guards #322: a caller that
// already discovered the clones hands them over, and the roots are not walked a
// second time. The supplied clone exists only in the slice, not on disk, so an
// entry for it can only come from the slice.
func TestBuildRepoMeta_SuppliedClones_DoesNotWalkRoots(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "github/acme/public/ondisk") // on disk, NOT supplied
	clones := []core.Repo{{
		Name: "bridge", Forge: "github", Owner: "acme",
		Path: filepath.Join(root, "github", "acme", "public", "bridge"),
	}}
	refs := []forge.RepoRef{{Forge: "github", Owner: "acme", Name: "bridge", Description: "repo navigator"}}

	got, err := buildRepoMeta([]string{root}, clones, refs, nil, time.Unix(1789000000, 0))
	if err != nil {
		t.Fatalf("buildRepoMeta: %v", err)
	}

	if got["github/acme/public/bridge"].Description != "repo navigator" {
		t.Errorf("supplied clone not used: %+v", got)
	}
	if _, walked := got["github/acme/public/ondisk"]; walked {
		t.Errorf("roots were walked although clones were supplied: %+v", got)
	}
}

// TestRefresh_SuppliedEmptyClones_LeavesExistingMetaIntact pins the empty-map
// guard for the supplied-clones path: an authoritative "no clones" must not
// truncate a populated cache any more than an unreadable root does.
func TestRefresh_SuppliedEmptyClones_LeavesExistingMetaIntact(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	healthy := map[string]core.RepoMeta{"github/acme/public/bridge": {Description: "keep me"}}
	if err := core.SaveRepoMeta(metaPath, healthy); err != nil {
		t.Fatal(err)
	}

	if _, err := Refresh(context.Background(), []string{root}, []core.Repo{}, cachePath, metaPath); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	after, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatalf("LoadRepoMeta: %v", err)
	}
	if after["github/acme/public/bridge"].Description != "keep me" {
		t.Errorf("empty supplied clone list truncated the cache: %+v", after)
	}
}

// TestRefresh_UnreadableRoot_LeavesExistingMetaIntact is the consequence of the
// error above: a transient read failure must not truncate the cache to {} and
// strip `bridge open <keyword>` of its meta data until the next good refresh.
func TestRefresh_UnreadableRoot_LeavesExistingMetaIntact(t *testing.T) {
	root := mustUnreadableForgeRoot(t)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	before := map[string]core.RepoMeta{
		"github/acme/public/bridge": {Description: "written by a healthy refresh", Topics: []string{"go"}},
	}
	if err := core.SaveRepoMeta(metaPath, before); err != nil {
		t.Fatal(err)
	}

	if _, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	after, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatalf("LoadRepoMeta: %v", err)
	}
	entry, ok := after["github/acme/public/bridge"]
	if !ok {
		t.Fatalf("a root that failed to enumerate must not wipe the cache, got %+v", after)
	}
	if entry.Description != "written by a healthy refresh" || len(entry.Topics) != 1 {
		t.Errorf("entry must survive verbatim, got %+v", entry)
	}
}

// TestRefresh_WithRef_WritesRefDataIntoRepoMeta drives the whole
// Refresh → buildRepoMeta → SaveRepoMeta seam against a stand-in GitHub API,
// proving a fetched ref actually lands in repo-meta.json on disk.
func TestRefresh_WithRef_WritesRefDataIntoRepoMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/repos" {
			t.Errorf("request path = %q, want /user/repos", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{
			"name":"bridge","default_branch":"main","description":"repo navigator",
			"topics":["go","nextgen"],"ssh_url":"git@github.com:acme/bridge.git",
			"owner":{"login":"acme"}
		}]`))
	}))
	defer srv.Close()

	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	mustMkRepo(t, root, "github/acme/public/bridge")
	t.Setenv("GH_TOKEN", "tok-abc")
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")

	if _, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatalf("LoadRepoMeta: %v", err)
	}
	entry, ok := meta["github/acme/public/bridge"]
	if !ok {
		t.Fatalf("the fetched ref did not reach repo-meta.json, got %+v", meta)
	}
	if entry.Description != "repo navigator" || entry.DefaultBranch != "main" {
		t.Errorf("entry not populated from the ref: %+v", entry)
	}
	if len(entry.Topics) != 2 || entry.Topics[1] != "nextgen" {
		t.Errorf("Topics = %+v, want [go nextgen]", entry.Topics)
	}
	if entry.RemoteURL != "git@github.com:acme/bridge.git" {
		t.Errorf("RemoteURL = %q, want the ref's SSH URL", entry.RemoteURL)
	}
	if entry.FetchedAt == 0 {
		t.Error("FetchedAt must be stamped on a fresh entry")
	}
}

// mustUnreadableForgeRoot returns a repos root whose github/ dir cannot be
// read, the shape DiscoverRepos reports as an error (a permission problem, an
// unmounted or NFS-stalled root).
func mustUnreadableForgeRoot(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	root := t.TempDir()
	forgeDir := filepath.Join(root, "github")
	if err := os.MkdirAll(forgeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(forgeDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(forgeDir, 0o755) }) // let TempDir cleanup remove it
	return root
}

func mustMkdirEnvrc(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".envrc"), []byte("# test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRefresh_NoClonesDiscovered_LeavesExistingMetaIntact(t *testing.T) {
	// A repos root that exists but holds no forge subdirectories: DiscoverRepos
	// guards every walk with dirExists, so it returns (nil, nil) — no error —
	// which is indistinguishable from "root is empty" by the error alone. An
	// unmounted root and a -B/--base pointed outside the repos tree both land
	// here, and the cache path stays global, so writing would truncate it.
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")

	healthy := map[string]core.RepoMeta{
		"github/acme/public/bridge": {Description: "written by a healthy refresh", FetchedAt: 1},
	}
	if err := core.SaveRepoMeta(metaPath, healthy); err != nil {
		t.Fatal(err)
	}

	if _, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	got, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatalf("LoadRepoMeta: %v", err)
	}
	if len(got) != 1 || got["github/acme/public/bridge"].Description != "written by a healthy refresh" {
		t.Errorf("existing cache must survive a discovery that found no clones, got %+v", got)
	}
}

func TestRefresh_NoClonesAndNoExistingMeta_WritesEmptyFile(t *testing.T) {
	// The guard must not block the first-ever write: with nothing cached there
	// is nothing to lose, and a loadable {} beats a missing file.
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "acme"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	cachePath := filepath.Join(t.TempDir(), "remote.list")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")

	if _, err := Refresh(context.Background(), []string{root}, nil, cachePath, metaPath); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if _, err := os.Stat(metaPath); err != nil {
		t.Errorf("first write must still happen with no prior cache: %v", err)
	}
}

func TestUpsertRepoMeta_AddsEntryAndKeepsOthers(t *testing.T) {
	root := t.TempDir()
	clone := mustMkRepo(t, root, "github/acme/public/newrepo")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	other := core.RepoMeta{Description: "keep me", Topics: []string{"x"}, FetchedAt: 42}
	if err := core.SaveRepoMeta(metaPath, map[string]core.RepoMeta{"github/acme/public/other": other}); err != nil {
		t.Fatal(err)
	}
	ref := forge.RepoRef{Forge: "github", Owner: "acme", Name: "newrepo",
		Description: "a monopoly game", Topics: []string{"monopoly"},
		DefaultBranch: "main", SSHURL: "git@github.com:acme/newrepo.git"}
	now := time.Unix(1_800_000_000, 0)

	if err := UpsertRepoMeta(metaPath, []string{root}, clone, ref, now); err != nil {
		t.Fatalf("UpsertRepoMeta: %v", err)
	}

	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	got := meta["github/acme/public/newrepo"]
	if got.Description != "a monopoly game" || len(got.Topics) != 1 || got.Topics[0] != "monopoly" {
		t.Errorf("new entry = %+v", got)
	}
	if got.DefaultBranch != "main" || got.RemoteURL != "git@github.com:acme/newrepo.git" || got.FetchedAt != now.Unix() {
		t.Errorf("new entry = %+v", got)
	}
	kept := meta["github/acme/public/other"]
	if kept.Description != "keep me" || kept.FetchedAt != 42 || len(kept.Topics) != 1 {
		t.Errorf("untouched entry changed: %+v", kept)
	}
}

func TestUpsertRepoMeta_MissingFile_CreatesIt(t *testing.T) {
	root := t.TempDir()
	clone := mustMkRepo(t, root, "github/acme/public/newrepo")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	ref := forge.RepoRef{Forge: "github", Owner: "acme", Name: "newrepo", DefaultBranch: "main"}

	if err := UpsertRepoMeta(metaPath, []string{root}, clone, ref, time.Unix(1, 0)); err != nil {
		t.Fatalf("UpsertRepoMeta: %v", err)
	}
	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta["github/acme/public/newrepo"].DefaultBranch != "main" {
		t.Errorf("meta = %+v", meta)
	}
}

func TestUpsertRepoMeta_CorruptFile_ReturnsErrorAndLeavesFile(t *testing.T) {
	root := t.TempDir()
	clone := mustMkRepo(t, root, "github/acme/public/newrepo")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	corrupt := []byte("{not json")
	if err := os.WriteFile(metaPath, corrupt, 0o644); err != nil {
		t.Fatal(err)
	}

	err := UpsertRepoMeta(metaPath, []string{root}, clone, forge.RepoRef{Name: "newrepo"}, time.Unix(1, 0))
	if err == nil {
		t.Fatal("want an error for an unreadable cache")
	}
	b, rerr := os.ReadFile(metaPath)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(b) != string(corrupt) {
		t.Errorf("corrupt cache was overwritten: %q", b)
	}
}

func TestUpsertRepoMeta_RefWithoutTopics_KeepsCachedTopics(t *testing.T) {
	root := t.TempDir()
	clone := mustMkRepo(t, root, "git-forgejo/newrepo")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	if err := core.SaveRepoMeta(metaPath, map[string]core.RepoMeta{
		"git-forgejo/newrepo": {Topics: []string{"cached"}},
	}); err != nil {
		t.Fatal(err)
	}

	if err := UpsertRepoMeta(metaPath, []string{root}, clone, forge.RepoRef{Name: "newrepo", DefaultBranch: "main"}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := meta["git-forgejo/newrepo"].Topics; len(got) != 1 || got[0] != "cached" {
		t.Errorf("Topics = %v, want [cached] (mergeRefIntoMeta keeps cached fields)", got)
	}
}

func TestUpsertRepoMeta_DoesNotStampRefreshedAt(t *testing.T) {
	root := t.TempDir()
	fresh := mustMkRepo(t, root, "github/acme/public/newrepo")
	known := mustMkRepo(t, root, "github/acme/public/known")
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	if err := core.SaveRepoMeta(metaPath, map[string]core.RepoMeta{
		"github/acme/public/known": {Description: "refreshed long ago", FetchedAt: 10, RefreshedAt: 10},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)

	for _, clone := range []string{fresh, known} {
		ref := forge.RepoRef{Forge: "github", Owner: "acme", Name: filepath.Base(clone), DefaultBranch: "main"}
		if err := UpsertRepoMeta(metaPath, []string{root}, clone, ref, now); err != nil {
			t.Fatalf("UpsertRepoMeta %s: %v", clone, err)
		}
	}

	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := meta["github/acme/public/newrepo"]; got.RefreshedAt != 0 || got.FetchedAt != now.Unix() {
		t.Errorf("new entry = %+v, want fetched_at stamped and refreshed_at left at 0", got)
	}
	// Carried over, not re-stamped: one clone must not make `bridge doctor`
	// call a cache that has not been refreshed in weeks fresh (#281).
	if got := meta["github/acme/public/known"]; got.RefreshedAt != 10 {
		t.Errorf("RefreshedAt = %d, want the cached 10", got.RefreshedAt)
	}
	if _, ok := core.NewestRepoMetaRefresh(meta); !ok {
		t.Fatal("the cached refresh stamp disappeared")
	}
	if newest, _ := core.NewestRepoMetaRefresh(meta); newest.Unix() != 10 {
		t.Errorf("cache age = %d, want the last full refresh at 10", newest.Unix())
	}
}

func TestUpsertRepoMeta_ConcurrentUpserts_KeepEveryEntry(t *testing.T) {
	root := t.TempDir()
	metaPath := filepath.Join(t.TempDir(), "repo-meta.json")
	const clones = 8
	var wg sync.WaitGroup
	for i := 0; i < clones; i++ {
		name := fmt.Sprintf("repo%d", i)
		clone := mustMkRepo(t, root, "github/acme/public/"+name)
		wg.Add(1)
		go func() {
			defer wg.Done()
			ref := forge.RepoRef{Forge: "github", Owner: "acme", Name: name, DefaultBranch: "main"}
			if err := UpsertRepoMeta(metaPath, []string{root}, clone, ref, time.Unix(1, 0)); err != nil {
				t.Errorf("UpsertRepoMeta %s: %v", name, err)
			}
		}()
	}
	wg.Wait()

	meta, err := core.LoadRepoMeta(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < clones; i++ {
		key := fmt.Sprintf("github/acme/public/repo%d", i)
		if meta[key].DefaultBranch != "main" {
			t.Errorf("entry %s lost to a concurrent upsert: %+v", key, meta)
		}
	}
}

// The lookup must answer as the process whose env it is handed would, not as
// this one: a scope that exports no token passes the env's own through.
func TestGitHubTokenIn_UsesTheGivenEnvNotTheProcessEnv(t *testing.T) {
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "freaxnx01"))
	t.Setenv("GH_TOKEN", "tok-process")
	t.Setenv("GITHUB_TOKEN", "")

	tok, ok := GitHubTokenIn([]string{"GH_TOKEN=tok-tick"})([]string{root}, "freaxnx01")
	if !ok || tok != "tok-tick" {
		t.Errorf("GitHubTokenIn = %q,%v, want tok-tick,true", tok, ok)
	}
	if _, ok := GitHubTokenIn(nil)([]string{root}, "freaxnx01"); ok {
		t.Errorf("an empty env must not fall back to the process token")
	}
}

// Same, through a `direnv exec` that succeeds: the child gets the given env.
// The shim stands in for a scope whose .envrc exports no token.
func TestGitHubTokenIn_DirenvExec_PassesTheGivenEnv(t *testing.T) {
	bin := t.TempDir()
	shim := "#!/bin/sh\n[ \"$1\" = exec ] || exit 1\nshift 2\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "direnv"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := t.TempDir()
	mustMkdirEnvrc(t, filepath.Join(root, "github", "freaxnx01"))
	t.Setenv("GH_TOKEN", "tok-process")
	t.Setenv("GITHUB_TOKEN", "")

	env := []string{"PATH=" + os.Getenv("PATH"), "GH_TOKEN=tok-tick"}
	tok, ok := GitHubTokenIn(env)([]string{root}, "freaxnx01")
	if !ok || tok != "tok-tick" {
		t.Errorf("GitHubTokenIn = %q,%v, want tok-tick,true", tok, ok)
	}
}
