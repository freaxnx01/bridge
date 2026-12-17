# repo-meta.json: clone-time upsert and a doctor staleness check

**Issue:** [#281](https://github.com/freaxnx01/bridge/issues/281)
**Date:** 2026-12-17
**Status:** approved (headless quick mode) — one requirement blocked for a human, see *Blocked*

## Where #281 stands

#281 was filed on 2026-09-09: "nothing writes repo-meta.json". Its headline bug has
since been fixed. #297 described the same gap and PR #301 closed it
(commit `56aeced`):

- `core.SaveRepoMeta` exists (`internal/core/repo_meta.go:88`). `RepoMeta` now
  carries `fetched_at` (`internal/core/repo_meta.go:20`).
- `remote.Refresh` writes `repo-meta.json` beside `remote.list`
  (`internal/remote/remote.go:75-78`).
- All three refresh entry points funnel into it:
  - `bridge list -r --refresh` and the picker's `--refresh` go through
    `loadOrFetchRemote` (`cmd/bridge/list.go:112`).
  - nav `r` / `ctrl+r` goes through `FetchRemote` (`cmd/bridge/nav.go:68-71`).

Repro step 2 of the issue ("`repo-meta.json` mtime is unchanged") no longer
reproduces on `main`. `go test ./internal/remote -run 'Refresh|BuildRepoMeta' -race`
passes, including `TestRefresh_WritesRepoMetaBesideRemoteList` and
`TestRefresh_WithRef_WritesRefDataIntoRepoMeta`.

Three parts of the issue's *Expected* and *Notes* are still open:

1. **Clone of a new remote does not update the cache.** The keyword-search
   design names this opportunistic refresh trigger
   (`docs/specs/2026-04-19-bridge-keyword-metadata-search-design.md:67`).
   `buildRepoMeta` only writes entries for clones already on disk
   (`internal/remote/remote.go:105-124`). A repo cloned from the picker, from nav,
   or via `bridge create` therefore stays invisible to `bridge open <keyword>` and
   `__complete-meta` until the next full refresh. That is exactly the issue's
   scenario: `game-huusli-jagd` with topic `monopoly`.
2. **`bridge doctor` checks existence, not age** (`cmd/bridge/doctor.go:173-189`).
   The #297 spec deferred this to "a separate issue"
   (`docs/specs/2026-09-18-repo-meta-writer-design.md`, *Notes*), and #281's
   *Notes* asks for it.
3. **The 7-day TTL auto-refetch** (`2026-04-19…-design.md:66`): "on any `bridge`
   invocation that reaches step 3, entries older than 7d are refetched". This
   one is **blocked for a human decision**; see *Blocked*.

## Goals

- Every path that clones a remote updates that repo's `repo-meta.json` entry from
  the ref already in hand, with no extra API call. A freshly cloned repo is found
  by keyword immediately.
- `bridge doctor` warns when the cache is older than 7 days, or when it has no
  `fetched_at` stamps (bash-era leftover), and names the command that fixes it.

## Non-goals

- The TTL auto-refetch during `bridge open` / `__complete-meta` (blocked, see below).
- #321: clearing a field the forge cleared. It touches `mergeRefIntoMeta`, which
  this change reuses unchanged.
- #322: `buildRepoMeta` re-walking the repos tree.
- Any change to how `MergeRepoMeta`, `bridge open` or `__complete-meta` consume the
  cache.

## Design

### 1. `remote.UpsertRepoMeta` — a single-entry writer

```go
// UpsertRepoMeta merges ref into the repo-meta.json entry for the clone at
// repoPath and writes the file back, leaving every other entry untouched.
func UpsertRepoMeta(metaPath string, roots []string, repoPath string, ref forge.RepoRef, now time.Time) error
```

- It lives in `internal/remote`, beside `buildRepoMeta`. It reuses
  `mergeRefIntoMeta` (`internal/remote/remote.go:130`), so a clone-time entry
  and a refresh-time entry are built by the same code, and `core` still does not
  import `forge`.
- The key is `core.RepoMetaKey(roots, repoPath)` (`internal/core/repo_meta.go:82`),
  the one key formula.
- An **unreadable or corrupt** cache returns an error **without writing**. A
  `LoadRepoMeta` error followed by a write of a one-entry map would wipe every
  other repo's metadata. A missing file is fine: `LoadRepoMeta` returns an empty
  map (`internal/core/repo_meta.go:28`), and the upsert creates the file.

### 2. Wiring: two call sites cover all five clone paths

| Clone path | Goes through |
|---|---|
| nav remote clone (`cmd/bridge/nav.go:50`) | `cloneRemoteRepo` |
| picker remote clone (`cmd/bridge/preflight.go:123`) | `cloneRemoteRepo` |
| `bridge create` (`cmd/bridge/create.go:164`) | `createAndClone` |
| nav `ctrl+N` (`cmd/bridge/nav.go:57`) | `createAndClone` |
| web UI create (`cmd/bridge/serve.go:163`) | `createAndClone` |

A helper in `cmd/bridge` owns the path policy (`cacheRoot()`, `reposRoots()`):

```go
// recordClonedRepoMeta upserts the cloned repo's metadata into repo-meta.json.
// Best-effort: the clone already succeeded and a cache miss only costs keyword
// search until the next refresh, so a write failure is not returned.
func recordClonedRepoMeta(repoPath string, ref forge.RepoRef)
```

It is called on the success path of `cloneRemoteRepo` (`cmd/bridge/picker_remote.go:296`)
and of `createAndClone` after `cloneFn` succeeds (`cmd/bridge/create.go:153`).

The write is best-effort. `remote.Refresh` already ignores the same kind of
failure for the same reason (`internal/remote/remote.go:58-59`). The project's
rule against discarding errors with `_ =` is honoured by handling the error
explicitly in the helper with a comment, rather than by returning it.

### 3. `bridge doctor` reports the cache's age

`core` gains the TTL and an age query (no `forge` import is needed):

```go
// RepoMetaTTL is how old repo-meta.json may get before it counts as stale.
const RepoMetaTTL = 7 * 24 * time.Hour

// NewestRepoMetaFetch returns the most recent fetched_at across meta, and
// false when no entry carries one.
func NewestRepoMetaFetch(meta map[string]RepoMeta) (time.Time, bool)
```

The check uses the **newest** stamp, not the oldest. `buildRepoMeta` keeps the
previous entry for a clone whose forge failed this round
(`internal/remote/remote.go:113-117`). One forge with an expired token would
otherwise hold an old stamp forever and the warning could never clear.

The doctor check becomes a pure function, `repoMetaCacheCheck(path string, now time.Time) checkResult`:

| Cache state | Status | Detail |
|---|---|---|
| file missing | WARN | unchanged: `not present — meta-keyword TAB fallback has no data` |
| unreadable / invalid JSON | WARN | `unreadable: <err>` |
| no entry has `fetched_at` | WARN | `no fetched_at stamps — keyword search reads an unrefreshed cache` |
| newest stamp older than `RepoMetaTTL` | WARN | `last refreshed <N>d ago (older than 7d)` |
| otherwise | PASS | `<path> (last refreshed <age> ago)` |

Every WARN row keeps the remediation `run `bridge list -r --refresh` …`. The check
stays warn-only, exactly as it is today: a stale cache degrades keyword search but
breaks nothing.

## Blocked — needs a human

⛔ **The 7-day TTL auto-refetch.** #281 asks for "the 7-day TTL the design
specifies". The design defines that as a forge refetch on any invocation that
reaches keyword matching. That includes `__complete-meta`, which runs on
**TAB completion**. Implemented literally, it means:

- Forge API calls, which spend rate limit, on a keystroke.
- Up to several seconds of `direnv exec` plus network per forge target inside a
  shell completion.

Spending on API calls is a one-way door under `/enrich`'s rules, so this run did
not choose. These are the options, with no recommendation forced:

- **A. Doctor-only** (what this spec builds). Staleness is surfaced, never
  auto-fixed.
- **B. Refetch in `bridge open <kw>` only**, when the keyword lookup reaches the
  meta fallback and the newest stamp is older than `RepoMetaTTL`. Completion
  never refetches. This costs at most one full refresh per 7 days, on an
  interactive command.
- **C. Hint on a miss.** When `bridge open <kw>` finds 0 hits on a stale cache,
  print `bridge: repo metadata is <N>d old — run bridge list -r --refresh`.
  It makes no network call.
- **D. Background refetch.** Spawn a detached refresh when a stale cache is
  read. This needs a lifecycle and cancellation story, which the Go overlay
  requires for every goroutine or process.

Whichever is picked, sections 1–3 above are unaffected and can ship first.

## Acceptance criteria

- [ ] `remote.UpsertRepoMeta` writes one entry keyed by `core.RepoMetaKey`,
      built with `mergeRefIntoMeta`, and leaves every other entry byte-for-byte
      equal in value.
- [ ] `UpsertRepoMeta` on a missing file creates it. On an invalid-JSON file it
      returns an error and leaves the file untouched.
- [ ] `createAndClone` upserts the created repo's entry: `description`,
      `topics`, `default_branch`, `remote_url`, `fetched_at`.
- [ ] `cloneRemoteRepo` upserts on its success path, through the same helper.
- [ ] A failing upsert does not fail `createAndClone`.
- [ ] `bridge doctor` WARNs on a cache whose newest `fetched_at` is older than 7
      days, and on a cache with no `fetched_at` stamps. It PASSes on a fresh one.
      The missing-file WARN is unchanged.
- [ ] `core` does not import `internal/forge`.
- [ ] `gofmt -l .` empty, `go vet ./...` clean, `golangci-lint run` clean,
      `go test -race ./...` green.
