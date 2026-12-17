# repo-meta.json authoritative fields Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A refresh lets a forge clear a repo's description/topics in `repo-meta.json` when that forge's list API reports the field, while still keeping cached values for forges that cannot report it.

**Architecture:** Add a per-forge capability lookup (two unexported predicates, one `switch` on the lower-cased forge name) in `internal/remote/remote.go`, and make `mergeRefIntoMeta` fall back to the cached `Description`/`Topics` only when the ref's forge does not report that field. No change to `forge.RepoRef`, the forge clients, or `DefaultBranch`/`RemoteURL` handling.

**Tech Stack:** Go, stdlib `testing` (table-driven, hand-rolled fixtures; no testify).

**Spec:** `docs/superpowers/specs/2026-12-16-repo-meta-authoritative-fields-design.md`

## Global Constraints

- Capability table (verbatim from spec): `github` reports description + topics; `gitlab` reports description only; `forgejo` reports description only; `ado` reports neither; any unknown forge name reports neither.
- Forge-name matching is case-insensitive (same as `refIdentity`, `internal/remote/remote.go:84-86`).
- `DefaultBranch` and `RemoteURL` keep their existing "empty → keep cached" fallback for every forge.
- No new modules, no package-level mutable state, no change to `forge.RepoRef`.
- After every change: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all clean.

## Review Focus

- GitHub ref with empty description over a cached non-empty one → entry's description becomes empty (the bug itself).
- GitHub ref with nil/empty topics over cached topics → entry's topics become empty.
- GitLab/Forgejo ref with empty topics → cached topics kept; but empty description → cleared.
- ADO ref → both cached description and topics kept (existing `TestBuildRepoMeta_RefWithoutTopicsKeepsCachedOnes` must stay green unchanged).
- Forge name in different case (`"GitHub"`) → treated as github; unknown forge (`"bitbucket"`) → cache kept.

All five are pinned by the table test in Task 1.

---

### Task 1: Per-forge capability rule in `mergeRefIntoMeta`

**Files:** `internal/remote/remote.go`, `internal/remote/remote_test.go`

**Interfaces:**
- Consumes: existing `mergeRefIntoMeta(prev core.RepoMeta, ref forge.RepoRef, now time.Time) core.RepoMeta` (`internal/remote/remote.go:130`) — signature unchanged.
- Produces: `func reportsDescription(forgeName string) bool` and `func reportsTopics(forgeName string) bool` (unexported, in `internal/remote/remote.go`).

- [ ] **Step 1: Write the failing test**

Add to `internal/remote/remote_test.go`:

```go
// TestMergeRefIntoMeta_EmptyField_ClearsOnlyWhenForgeReportsIt guards #321:
// an empty field is authoritative only for a forge whose list API reports it.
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
```

Also add a `buildRepoMeta`-level regression in the same file, mirroring `TestBuildRepoMeta_RefWithoutTopicsKeepsCachedOnes` (`remote_test.go:336`):

```go
func TestBuildRepoMeta_GithubRefClearedFields_ClearsCachedOnes(t *testing.T) {
	root := t.TempDir()
	mustMkRepo(t, root, "github/acme/public/bridge")
	existing := map[string]core.RepoMeta{
		"github/acme/public/bridge": {Description: "gone on github", Topics: []string{"removed"}},
	}
	refs := []forge.RepoRef{{Forge: "github", Owner: "acme", Name: "bridge", DefaultBranch: "main"}}

	got, err := buildRepoMeta([]string{root}, refs, existing, time.Unix(1789000000, 0))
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
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/remote -run 'TestMergeRefIntoMeta_EmptyField|TestBuildRepoMeta_GithubRefClearedFields' -v`
Expected: FAIL — `github`, `GitHub`, `gitlab`, `forgejo` subtests report the old description/topics kept; the `buildRepoMeta` test reports `"gone on github"`.

- [ ] **Step 3: Implement the capability predicates and use them**

In `internal/remote/remote.go`: add `reportsDescription(forgeName string) bool` (true for `github`, `gitlab`, `forgejo`) and `reportsTopics(forgeName string) bool` (true for `github` only), both matching on `strings.ToLower(forgeName)`, each with a doc comment citing which `ListRepos` fills the field. In `mergeRefIntoMeta`, guard the `Description` fallback with `!reportsDescription(ref.Forge)` and the `Topics` fallback with `!reportsTopics(ref.Forge)`; leave the `DefaultBranch`/`RemoteURL` fallbacks as they are. Rewrite the function's doc comment: a field the ref's forge cannot report keeps its cached value; a field it does report is taken verbatim, empty included, so a cleared description/topic is evicted (#321).

- [ ] **Step 4: Run the package tests to verify they pass**

Run: `go test -race ./internal/remote -v`
Expected: PASS, including the unchanged `TestBuildRepoMeta_RefWithoutTopicsKeepsCachedOnes`.

- [ ] **Step 5: Commit**

```bash
git add internal/remote/remote.go internal/remote/remote_test.go
git commit -m "fix(remote): let a forge clear description/topics it reports (#321)"
```

### Task 2: Full verification

**Files:** none (verification only)

- [ ] **Step 1: Run every gate**

Run: `test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no output from `gofmt`, vet/lint clean, all packages `ok`.
