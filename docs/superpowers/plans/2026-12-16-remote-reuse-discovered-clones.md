# Reuse the caller's clone list in `remote.Refresh` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge list -r --refresh` builds `repo-meta.json` from the clone list `runList` already discovered instead of walking the repos tree a second time (#322).

**Architecture:** `remote.Refresh` and the unexported `buildRepoMeta` gain a `clones []core.Repo` parameter. `nil` means "walk the roots yourself" (today's behaviour, kept for nav); a non-nil slice is used as-is. `loadOrFetchRemote` passes its `local` argument through, making it load-bearing.

**Tech Stack:** Go, stdlib `testing` with hand-rolled fixtures (no testify).

**Spec:** [`docs/superpowers/specs/2026-12-16-remote-reuse-discovered-clones-design.md`](../specs/2026-12-16-remote-reuse-discovered-clones-design.md)

## Global Constraints

- No new modules; no `go.mod` change.
- `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all green.
- Do not change any existing test's assertions; existing `buildRepoMeta(...)` / `Refresh(...)` call sites in tests only gain the new `nil` argument.
- The cache-truncation guards in `Refresh` (`internal/remote/remote.go:61-78`) keep their behaviour.

## Review Focus

- Nav refresh (`cmd/bridge/nav.go:68`) passes `nil` → must still discover and write meta (covered by the existing `TestRefresh_*` tests, which pass `nil`).
- Unreadable root with `nil` clones → still an error, meta file untouched (existing `TestBuildRepoMeta_UnreadableRoot_ReturnsError`, `TestRefresh_UnreadableRoot_LeavesExistingMetaIntact`).
- Supplied clones that are not on disk → used as given, no walk (new `TestBuildRepoMeta_SuppliedClones_DoesNotWalkRoots`).
- Supplied empty slice `[]core.Repo{}` with a non-empty existing meta → empty-map guard still prevents truncation (new `TestRefresh_SuppliedEmptyClones_LeavesExistingMetaIntact`).
- Same relative path under two bases → one entry, keyed via `core.RepoMetaKey` as before (existing dedupe loop, unchanged).

---

### Task 1: Thread the clone list through `Refresh` and `buildRepoMeta`

**Files:** `internal/remote/remote.go`, `internal/remote/remote_test.go`, `cmd/bridge/list.go`, `cmd/bridge/nav.go`

**Interfaces:**
- Produces: `func Refresh(ctx context.Context, roots []string, clones []core.Repo, cachePath, metaPath string) ([]forge.RepoRef, error)`
- Produces (unexported): `func buildRepoMeta(roots []string, clones []core.Repo, refs []forge.RepoRef, existing map[string]core.RepoMeta, now time.Time) (map[string]core.RepoMeta, error)`

- [ ] **Step 1: Write the failing tests** in `internal/remote/remote_test.go`

```go
// A supplied clone list is used as-is: the clone below exists only in the
// slice, not on disk, so an entry for it proves no walk happened.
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
```

Also add the new `nil` argument (second position for `buildRepoMeta`, third for `Refresh`) to every existing call in this file — no other test edits.

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/remote/`
Expected: compile failure — too many arguments to `buildRepoMeta` / `Refresh`.

- [ ] **Step 3: Implement in `internal/remote/remote.go`**

- `buildRepoMeta`: when `clones == nil`, obtain them by walking each root with `core.DiscoverRepos` (extract a small `discoverClones(roots []string) ([]core.Repo, error)` helper; keep the existing error wrap `"discover repos under %s: %w"`). Then run the existing key/dedupe/merge loop over the single `clones` slice. Update the doc comment to state the `nil` contract.
- `Refresh`: add the `clones []core.Repo` parameter and pass it to `buildRepoMeta`; update its doc comment ("clones, when non-nil, is the caller's already-discovered clone list; nil makes Refresh discover them").

- [ ] **Step 4: Update callers**

- `cmd/bridge/list.go:112` (`loadOrFetchRemote`): pass `local` as the clones argument.
- `cmd/bridge/nav.go:68` (`FetchRemote`): pass `nil` — nav has no list in hand.
- `cmd/bridge/preflight.go:103` needs no edit; it already hands `local` to `loadOrFetchRemote`.

- [ ] **Step 5: Run tests**

Run: `go test -race ./internal/remote/ ./cmd/bridge/`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/remote/remote.go internal/remote/remote_test.go cmd/bridge/list.go cmd/bridge/nav.go
git commit -m "perf(remote): reuse the caller's clone list when building repo meta

Closes #322"
```

### Task 2: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** `test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run && go test -race ./...` — all green.
- [ ] **Step 2:** `grep -n "remote.Refresh(" -r cmd internal` — every call site passes the clones argument (list: `local`, nav: `nil`).
