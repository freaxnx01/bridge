# repo-meta.json clone-time upsert + doctor staleness — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:**

- A repo cloned from the picker, from nav or via `bridge create` is in `repo-meta.json` at once, so `bridge open <keyword>` and `__complete-meta` find it.
- `bridge doctor` warns when the cache is more than 7 days old.

**Architecture:**

- `core` gains the TTL constant and a "newest `fetched_at`" query.
- `internal/remote` gains `UpsertRepoMeta`, a single-entry writer that reuses `mergeRefIntoMeta`.
- `cmd/bridge` calls it from the two functions every clone path goes through: `cloneRemoteRepo` and `createAndClone`.
- The doctor check becomes a pure function of `(path, now)`.

**Tech Stack:** Go stdlib, `internal/store.AtomicWrite` (through `core.SaveRepoMeta`), stdlib `testing` with hand-rolled fakes. No new dependencies.

**Spec:** [`docs/specs/2026-12-17-core-repo-meta-clone-and-staleness-design.md`](../specs/2026-12-17-core-repo-meta-clone-and-staleness-design.md)

## Global Constraints

- **No new Go modules.**
- **`internal/core` must not import `internal/forge`.**
- **One key formula:** `core.RepoMetaKey`. **One merge formula:** `remote.mergeRefIntoMeta`. Never re-implement either.
- **Clone-time cache writes are best-effort.** A failing upsert must never fail a clone that succeeded.
- **Never write over an unreadable cache.** A `LoadRepoMeta` error means: return the error and write nothing.
- **Out of scope:**
  - The TTL auto-refetch in `bridge open` / `__complete-meta` (blocked on a human decision; see the spec).
  - #321 (clearing fields).
  - #322 (re-walk performance).
- Hand-rolled fakes only. Name tests `TestFunc_StateUnderTest_ExpectedBehavior`.
- After every task, all of these must hold:
  - `gofmt -l .` is empty.
  - `go vet ./...` is clean.
  - `golangci-lint run` is clean.
  - `go test -race ./...` is green.

---

### Task 1: `core` — `RepoMetaTTL` and `NewestRepoMetaFetch`

**Files:** `internal/core/repo_meta.go`, `internal/core/repo_meta_test.go`

- [ ] **Step 1: Write the failing test** (append to `internal/core/repo_meta_test.go`; add `"time"` to its imports)

```go
func TestNewestRepoMetaFetch(t *testing.T) {
	tests := []struct {
		name   string
		meta   map[string]RepoMeta
		want   int64
		wantOK bool
	}{
		{name: "empty map has no stamp", meta: map[string]RepoMeta{}, wantOK: false},
		{name: "entries without fetched_at have no stamp",
			meta: map[string]RepoMeta{"a": {Description: "x"}, "b": {}}, wantOK: false},
		{name: "newest stamp wins over an older one",
			meta: map[string]RepoMeta{"a": {FetchedAt: 100}, "b": {FetchedAt: 300}, "c": {}},
			want: 300, wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := NewestRepoMetaFetch(tt.meta)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && got.Unix() != tt.want {
				t.Errorf("newest = %d, want %d", got.Unix(), tt.want)
			}
		})
	}
}

func TestRepoMetaTTL_IsSevenDays(t *testing.T) {
	if RepoMetaTTL != 7*24*time.Hour {
		t.Errorf("RepoMetaTTL = %v, want 168h (keyword-search design, 2026-04-19)", RepoMetaTTL)
	}
}
```

- [ ] **Step 2: Run it and watch it fail.** `go test ./internal/core -run 'NewestRepoMetaFetch|RepoMetaTTL'` → FAIL (undefined).

- [ ] **Step 3: Implement** (in `internal/core/repo_meta.go`; add `"time"` to its imports)

```go
// RepoMetaTTL is how old repo-meta.json may get before it counts as stale
// (docs/specs/2026-04-19-bridge-keyword-metadata-search-design.md).
const RepoMetaTTL = 7 * 24 * time.Hour

// NewestRepoMetaFetch returns the most recent fetched_at across meta, and false
// when no entry carries one. The newest stamp, not the oldest, measures the
// cache's age: a clone whose forge keeps failing keeps its old entry by design.
func NewestRepoMetaFetch(meta map[string]RepoMeta) (time.Time, bool) {
	var newest int64
	for _, m := range meta {
		if m.FetchedAt > newest {
			newest = m.FetchedAt
		}
	}
	if newest == 0 {
		return time.Time{}, false
	}
	return time.Unix(newest, 0), true
}
```

- [ ] **Step 4: Run it and watch it pass**, then run the full checks from Global Constraints.

- [ ] **Step 5: Commit** — `feat(core): add RepoMetaTTL and NewestRepoMetaFetch (#281)`

---

### Task 2: `remote.UpsertRepoMeta`

**Files:** `internal/remote/remote.go`, `internal/remote/remote_test.go`

- [ ] **Step 1: Write the failing tests** (append to `internal/remote/remote_test.go`; it already imports `os`, `filepath`, `time`, `core`, `forge`)

```go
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
```

- [ ] **Step 2: Run them and watch them fail.** `go test ./internal/remote -run UpsertRepoMeta` → FAIL (undefined).

- [ ] **Step 3: Implement** (in `internal/remote/remote.go`, below `mergeRefIntoMeta`)

```go
// UpsertRepoMeta merges ref into the repo-meta.json entry for the clone at
// repoPath and writes the file back, leaving every other entry untouched.
// Used right after a clone, when the ref that discovered the repo is in hand,
// so a new clone is keyword-searchable before the next full refresh.
//
// An unreadable cache is returned as an error and not written: saving a
// one-entry map over it would drop every other repo's metadata.
func UpsertRepoMeta(metaPath string, roots []string, repoPath string, ref forge.RepoRef, now time.Time) error {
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
```

- [ ] **Step 4: Run it and watch it pass**, then run the full checks.

- [ ] **Step 5: Commit** — `feat(remote): add UpsertRepoMeta for clone-time cache updates (#281)`

---

### Task 3: Upsert on every clone path

**Files:** `cmd/bridge/create.go`, `cmd/bridge/picker_remote.go`, `cmd/bridge/create_test.go`

`createAndClone` covers `bridge create`, nav `ctrl+N` and the web UI create (`cmd/bridge/serve.go:163`). `cloneRemoteRepo` covers nav's remote clone (`cmd/bridge/nav.go:50`) and the picker's (`cmd/bridge/preflight.go:123`).

- [ ] **Step 1: Write the failing test** (append to `cmd/bridge/create_test.go`; add `"github.com/freaxnx01/bridge/internal/core"` to its imports if absent)

```go
func TestCreateAndClone_GitHub_UpsertsRepoMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"proj","visibility":"public","default_branch":"main",
			"html_url":"https://gh/freaxnx01/proj","ssh_url":"git@github.com:freaxnx01/proj.git",
			"owner":{"login":"freaxnx01"}}`))
	}))
	defer srv.Close()
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "github", githubOwner, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	orig := cloneFn
	cloneFn = func(string, string) error { return nil }
	defer func() { cloneFn = orig }()

	if _, _, err := createAndClone(context.Background(), "proj", "github", false); err != nil {
		t.Fatal(err)
	}

	meta, err := core.LoadRepoMeta(filepath.Join(cache, "bridge", "repo-meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := meta["github/"+githubOwner+"/public/proj"]
	if !ok {
		t.Fatalf("created repo missing from repo-meta.json: %+v", meta)
	}
	if entry.DefaultBranch != "main" || entry.RemoteURL != "git@github.com:freaxnx01/proj.git" || entry.FetchedAt == 0 {
		t.Errorf("entry = %+v", entry)
	}
}

func TestCreateAndClone_MetaWriteFails_StillSucceeds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"proj","default_branch":"main",
			"ssh_url":"git@github.com:freaxnx01/proj.git","owner":{"login":"freaxnx01"}}`))
	}))
	defer srv.Close()
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "github", githubOwner, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	// An invalid cache makes UpsertRepoMeta return an error.
	if err := os.MkdirAll(filepath.Join(cache, "bridge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "bridge", "repo-meta.json"), []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := cloneFn
	cloneFn = func(string, string) error { return nil }
	defer func() { cloneFn = orig }()

	if _, _, err := createAndClone(context.Background(), "proj", "github", false); err != nil {
		t.Fatalf("a failing meta upsert must not fail the clone: %v", err)
	}
}
```

- [ ] **Step 2: Run them and watch them fail.** `go test ./cmd/bridge -run 'CreateAndClone_GitHub_UpsertsRepoMeta|MetaWriteFails'`: the first FAILs (entry missing). The second may already pass; it guards the best-effort contract.

- [ ] **Step 3: Implement the helper** (in `cmd/bridge/create.go`; add `"time"` to the imports)

```go
// recordClonedRepoMeta upserts a freshly cloned repo's metadata into
// repo-meta.json so keyword search finds it before the next full refresh.
// Best-effort: the clone already succeeded, and a missed write only delays
// keyword search until `bridge list -r --refresh`, so the error is reported
// on stderr rather than returned.
func recordClonedRepoMeta(repoPath string, ref forge.RepoRef) {
	metaPath := filepath.Join(cacheRoot(), "repo-meta.json")
	if err := remote.UpsertRepoMeta(metaPath, reposRoots(), repoPath, ref, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "bridge: warning: repo-meta.json not updated: %v\n", err)
	}
}
```

Writing to stderr from `cmd/bridge` is allowed; the rule restricts it only *below* the command layer. `cloneRemoteRepo` already writes clone progress there (`cmd/bridge/picker_remote.go:343`).

- [ ] **Step 4: Wire both clone functions**
  - In `createAndClone` (`cmd/bridge/create.go`), immediately after the `if err := cloneFn(ref.SSHURL, targetDir); err != nil { … }` block and before the `return core.Repo{…}`, add `recordClonedRepoMeta(targetDir, ref)`.
  - In `cloneRemoteRepo` (`cmd/bridge/picker_remote.go`), replace the final `return targetDir, nil` with:

    ```go
    recordClonedRepoMeta(targetDir, ref)
    return targetDir, nil
    ```

- [ ] **Step 5: Run the tests and watch them pass**, then run the full checks. `TestCreateAndClone_GitHub` and the other existing create tests must stay green. If one of them now writes into the user's real cache because it lacks `XDG_CACHE_HOME`, add `t.Setenv("XDG_CACHE_HOME", t.TempDir())` to that test's setup. That is test isolation, not a behaviour change.

- [ ] **Step 6: Commit** — `fix(core): record repo metadata when a repo is cloned (#281)`

---

### Task 4: `bridge doctor` reports the cache's age

**Files:** `cmd/bridge/doctor.go`, `cmd/bridge/doctor_test.go`

- [ ] **Step 1: Write the failing test** (append to `cmd/bridge/doctor_test.go`; add `"time"` and `"github.com/freaxnx01/bridge/internal/core"` to its imports)

```go
func TestRepoMetaCacheCheck(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	day := int64(24 * 60 * 60)
	tests := []struct {
		name       string
		content    string // "" = file absent
		wantStatus checkStatus
		wantDetail string
	}{
		{name: "missing file warns", content: "", wantStatus: statusWarn, wantDetail: "not present"},
		{name: "invalid json warns", content: "{bad", wantStatus: statusWarn, wantDetail: "unreadable"},
		{name: "no fetched_at stamps warns",
			content: `{"github/a/public/r":{"description":"x"}}`, wantStatus: statusWarn, wantDetail: "no fetched_at"},
		{name: "newest stamp older than 7d warns",
			content:    fmt.Sprintf(`{"a":{"fetched_at":%d},"b":{"fetched_at":%d}}`, now.Unix()-30*day, now.Unix()-8*day),
			wantStatus: statusWarn, wantDetail: "8d ago"},
		{name: "one fresh entry passes despite an old one",
			content:    fmt.Sprintf(`{"a":{"fetched_at":%d},"b":{"fetched_at":%d}}`, now.Unix()-30*day, now.Unix()-3600),
			wantStatus: statusPass, wantDetail: "last refreshed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "repo-meta.json")
			if tt.content != "" {
				if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := repoMetaCacheCheck(path, now)
			if got.status != tt.wantStatus {
				t.Errorf("status = %v, want %v (detail %q)", got.status, tt.wantStatus, got.detail)
			}
			if !strings.Contains(got.detail, tt.wantDetail) {
				t.Errorf("detail = %q, want it to contain %q", got.detail, tt.wantDetail)
			}
			if got.status == statusWarn && !strings.Contains(got.remediate, "bridge list -r --refresh") {
				t.Errorf("remediate = %q, want the refresh command", got.remediate)
			}
		})
	}
}

func TestRepoMetaCacheCheck_UsesSevenDayTTL(t *testing.T) {
	if core.RepoMetaTTL != 7*24*time.Hour {
		t.Fatalf("doctor's threshold is core.RepoMetaTTL; it changed to %v", core.RepoMetaTTL)
	}
}
```

(`fmt` must be in the test's imports. Add it if it is absent.)

- [ ] **Step 2: Run it and watch it fail.** `go test ./cmd/bridge -run RepoMetaCacheCheck` → FAIL (undefined).

- [ ] **Step 3: Implement** (in `cmd/bridge/doctor.go`; add `"time"` and `"github.com/freaxnx01/bridge/internal/core"` to the imports)

```go
const repoMetaRemediation = "run `bridge list -r --refresh` to populate; basename completion still works"

// repoMetaCacheCheck reports whether repo-meta.json exists, parses, and was
// refreshed within core.RepoMetaTTL. Warn-only: a stale cache degrades
// keyword search but breaks nothing.
func repoMetaCacheCheck(path string, now time.Time) checkResult {
	const name = "repo-meta.json cache"
	if _, err := os.Stat(path); err != nil {
		return checkResult{name: name, status: statusWarn,
			detail: "not present — meta-keyword TAB fallback has no data", remediate: repoMetaRemediation}
	}
	meta, err := core.LoadRepoMeta(path)
	if err != nil {
		return checkResult{name: name, status: statusWarn,
			detail: fmt.Sprintf("unreadable: %v", err), remediate: repoMetaRemediation}
	}
	newest, ok := core.NewestRepoMetaFetch(meta)
	if !ok {
		return checkResult{name: name, status: statusWarn,
			detail: "no fetched_at stamps — keyword search reads an unrefreshed cache", remediate: repoMetaRemediation}
	}
	age := now.Sub(newest)
	if age > core.RepoMetaTTL {
		return checkResult{name: name, status: statusWarn,
			detail:    fmt.Sprintf("last refreshed %dd ago (older than %dd)", int(age.Hours()/24), int(core.RepoMetaTTL.Hours()/24)),
			remediate: repoMetaRemediation}
	}
	return checkResult{name: name, status: statusPass,
		detail: fmt.Sprintf("%s (last refreshed %s ago)", path, age.Truncate(time.Minute))}
}
```

Then replace the whole `// 10. repo-meta.json cache` block in `runDoctorChecks` (`cmd/bridge/doctor.go:173-189`) with:

```go
	// 10. repo-meta.json cache (optional — warn only)
	out = append(out, repoMetaCacheCheck(filepath.Join(cacheRoot(), "repo-meta.json"), time.Now()))
```

- [ ] **Step 4: Run the tests and watch them pass**, then run the full checks. The existing `TestDoctor*` tests must stay green. They never FAIL on this check because it is warn-only.

- [ ] **Step 5: Commit** — `feat(doctor): warn when repo-meta.json is older than 7 days (#281)`

---

### Task 5: Changelog and README

**Files:** `CHANGELOG.md`, `README.md`

- [ ] **Step 1:** Under `## [Unreleased]`, add these entries. Create the `### Fixed` subsection if it is absent.
  - `### Fixed`: "A repo cloned from the picker, from nav or via `bridge create` is now written to `repo-meta.json` at once, so `bridge open <keyword>` and tab completion find it by topic or description without waiting for `bridge list -r --refresh` (#281)."
  - `### Added`: "`bridge doctor` warns when `repo-meta.json` was last refreshed more than 7 days ago, or carries no refresh stamps (#281)."
- [ ] **Step 2:** In `README.md`, find the cache table row for `repo-meta.json`: `grep -n "repo-meta.json" README.md`. Its "written by" column becomes `list -r [--refresh]`, nav/picker refresh, and clone/create. Change only that row.
- [ ] **Step 3:** Run the full checks once more. Commit: `docs: note clone-time repo-meta writes and doctor staleness (#281)`

---

### Task 6: Final verification

**Files:** none (verification only)

- [ ] `gofmt -l .` empty; `go vet ./...`; `golangci-lint run`; `go test -race ./...`. The full suite must be green.
- [ ] `grep -rn '"github.com/freaxnx01/bridge/internal/forge"' internal/core` prints nothing.
