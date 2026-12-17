# Reuse the caller's clone list in `remote.Refresh` (#322) — design

Size: small change. Written under `/enrich --quick --headless`; no human approval gate.

## Intent

`bridge list -r --refresh` walks the repos tree twice: once in `runList`
(`discoverAllRoots`, `cmd/bridge/list.go:47`) and again inside
`buildRepoMeta` (`internal/remote/remote.go:103`), because `loadOrFetchRemote`
receives the discovered `local` slice and drops it (`cmd/bridge/list.go:104-113`).
Threading `local` through removes the second walk and makes the parameter
load-bearing instead of vestigial. This replaces the "remove the dead `local`
parameter" follow-up parked by `docs/specs/2026-09-18-repo-meta-writer-design.md:42,171`.

## Goals / non-goals

- Goal: when the caller already has the clone list, `Refresh` builds
  `repo-meta.json` from it and does not call `core.DiscoverRepos`.
- Goal: callers without a list (nav, `cmd/bridge/nav.go:68`) keep working
  unchanged in behaviour — they pass `nil` and `Refresh` discovers.
- Non-goal: changing remote-target discovery (`discoverRemoteTargets`), which
  walks for `.envrc` files, not clones.
- Anti-goal: weakening the cache-truncation guards (`remote.go:65-78`): an
  unreadable root must still leave `repo-meta.json` untouched.

## Approaches

1. **`clones []core.Repo` parameter, `nil` = discover** (chosen). One extra
   argument on `Refresh` and `buildRepoMeta`; nav passes `nil`. Smallest change,
   and the issue names it first.
2. Pass a discovery function (`func() ([]core.Repo, error)`). More flexible, but
   nav would just pass a wrapper around `core.DiscoverRepos` — extra machinery
   for no second caller.
3. Split into `Refresh` + `RefreshWithClones`. Two exported entry points doing
   the same thing; duplicates the guard logic or adds an indirection.

## Design

- `remote.Refresh(ctx, roots, clones []core.Repo, cachePath, metaPath)`.
- `buildRepoMeta(roots, clones, refs, existing, now)`: if `clones == nil`, walk
  each root with `core.DiscoverRepos` exactly as today (returning the same
  wrapped error on failure); otherwise iterate the supplied slice. The
  key/dedupe/merge loop is shared.
- `loadOrFetchRemote` passes `local`; nav's `FetchRemote` passes `nil`.
  `preflightPickerWithRemote` already passes `local` into `loadOrFetchRemote`
  (`cmd/bridge/preflight.go:103`) and benefits with no edit.
- The empty-map guard at `remote.go:76` stays as is.

## Left to the builder

Exact helper extraction inside `buildRepoMeta` (e.g. a small
`discoverClones(roots)` helper) to keep functions short.
