# `bridge dispatch` honours the per-instance repo scope — design (#427)

Status: approved (headless quick-mode enrichment, 2026-12-17)

## Intent

#414 gives `bridge serve` a host-side repo scope (`~/.config/bridge-serve/repos.json`)
but leaves `bridge dispatch` reading every local clone
(`cmd/bridge/dispatch.go:319-320`, `fetchRepoInputs` → `discoverAllRoots()`). On the
business host the dispatcher would keep reading, ranking and labelling issues in
repos the cockpit hides. One instance should have one repo set: the scope bounds
both.

## Goals

- `bridge dispatch` drops out-of-scope repos right after discovery and before
  any forge call. This covers fresh candidates, the retry pass, the lane gate and
  `--dry-run`/`--json`: all of them consume the one `repos` slice that
  `fetchRepoInputs` returns (`dispatch.go:262-266`).
- `dispatch.json` can no longer widen the repo set. Lanes and `repo_priority`
  only select among in-scope repos.
- Nothing is silent. The journal records `scope_path` and `scope_hidden`. A lane
  that matches no in-scope repo is warned about in the journal and in
  `bridge dispatch status`, and `status` prints the active scope.
- No file, or a file without a `scope` key, keeps today's behaviour exactly.
- Unattended runs fail closed. A malformed file keeps the last good scope. On a
  cold start, with no last good scope, the tick refuses to run.

## Non-goals

- Changing #414's serve behaviour. Serve still fails open on a malformed file
  (`Reloader`, #414 spec).
- Scoping `repo_priority` warnings. A priority pattern that matches nothing is
  harmless and stays quiet.
- Named groups (#415).

## Prerequisite

#414 must be merged first. This design consumes `internal/scope` (`Scope`,
`Parse`, `Allows`, `Active`) and serve's `repoScopePath()` / `scopedRepos()`
from #414's plan (Tasks 1 and 4). It does not create them: both plans would
otherwise write `internal/scope/scope.go` and declare `repoScopePath` in package
`main`, and two concurrent runs would collide.

## Approaches

1. **Filter in `runTick` between discovery and fetch; persist the last good
   scope in the cache dir (chosen).** Discovery moves out of `fetchRepoInputs`
   into `runTick`, which partitions the repos with the shared helper before
   anything touches the forge.
2. **Reuse #414's `Reloader` as is.** Rejected. Each tick is a fresh process,
   so the `Reloader`'s in-memory last-good copy is always empty, and it fails
   open: a zero scope plus an error. That is exactly what the issue forbids for
   unattended runs.
3. **Filter inside `dispatch.Evaluate`.** Rejected. By then the forge calls
   have already been paid for, and the retry pass and lane gate have already
   read hidden repos.

## Design

### Shared resolution (one function)

`cmd/bridge/serve_scope.go` (from #414) gains
`partitionRepos(repos []core.Repo, allows func(forge, owner, name string) bool) (in []core.Repo, hidden []core.Repo)`.
#414's `scopedRepos` is rewritten to call it. Dispatch calls the same function
with the same `scope.Scope.Allows`, read from the same `repoScopePath()`. A
table test asserts that serve's `scopedRepos` and dispatch's resolution agree
for every row.

### Loading for dispatch — `cmd/bridge/dispatch_scope.go`

```go
type dispatchScope struct {
    Scope   scope.Scope
    Path    string // repos.json path that was read
    Source  string // "file" | "none" | "last-good"
    Warning string // set when Source == "last-good"
}
func resolveDispatchScope(path, lastGoodPath string) (dispatchScope, error)   // read-only
func rememberDispatchScope(lastGoodPath string, ds dispatchScope) error        // writes/clears cache
func dispatchScopeLastGoodPath() string // cacheRoot()/repo-scope-last-good.json
```

- The file is missing: `Source "none"`, zero scope.
- The file parses (scope key present or not): `Source "file"`.
- The file is malformed (#414 `scope.Parse` error), or unreadable for any reason
  other than not existing: read `lastGoodPath`.
  - The cache is present: `Source "last-good"`, plus the warning
    `repo scope <path> malformed (<err>) — using last good scope`.
  - The cache is absent or unreadable: return an error wrapping the parse error.
- `rememberDispatchScope` writes the cache for `file` and removes it for `none`,
  so a deliberately deleted scope can never be resurrected later. It does
  nothing for `last-good`. Only a live tick calls it. `--dry-run` and `status`
  stay read-only.

The cache lives next to `lane-gate.json`, which is already cross-tick state in
`cacheRoot()` (`cmd/bridge/lane_gate.go:16`).

### Tick flow (`runTick`, `dispatch.go:228`)

1. The config, state, pause and window gates stay unchanged, so an
   `outside_window` tick is still a free no-op and reads no scope.
2. `resolveDispatchScope`. On error, return it. `runDispatch` → `recordTick`
   already journals `outcome: error` with the text, and the command exits
   non-zero (`dispatch.go:219-224`). Nothing has been fetched or labelled at
   that point.
3. `rec.ScopePath = ds.Path`. A warning, if any, goes into `rec.Warnings` and
   to stderr.
4. `discoverAllRoots()`, then `partitionRepos`. Only GitHub repos are counted:
   dispatch is GitHub-only (`dispatch.go:327-329`). `rec.ScopeHidden = &n`.
5. Lane warnings come from
   `dispatch.UnmatchedLanes(cfg.Lanes, inScopeGitHubNames)`, and only when
   `ds.Scope.Active()`. Each produces `lane "<name>" matches no in-scope repo`,
   appended to `rec.Warnings` and printed to stderr once.
6. `fetchRepoInputs(ctx, inScope, bots)`. The new parameter replaces the
   internal discovery.
7. On a live tick, `rememberDispatchScope` runs. If it fails, the failure is
   logged with `slog.Warn` and the tick is not failed.

### `internal/dispatch`

- `func UnmatchedLanes(lanes []Lane, repos []string) []string` returns the
  names of configured lanes for which no pattern matches any bare repo name,
  using the same `matchesRepo` (`lane.go:84`). An empty `repos` list returns
  every lane.
- `JournalRecord` gains these fields. All are additive, per the contract at
  `journal.go:66-67`:
  - `ScopePath string json:"scope_path,omitempty"`
  - `ScopeHidden *int json:"scope_hidden,omitempty"` — present on every tick
    that reached discovery, `0` included
  - `Warnings []string json:"warnings,omitempty"`

### `bridge dispatch status`

`status` calls `resolveDispatchScope` and `discoverAllRoots`, both local reads,
so the "no network call" promise (`docs/dispatch.md:532`) still holds.

Text output:

- `scope: <path> (exclude: …; include: …), N repos hidden`
- or `no scope: all discovered repos`
- `warning: lane "auto" matches no in-scope repo` for each unmatched lane
- for a malformed file, the last-good warning, or
  `scope: <path> malformed (<err>) — ticks refuse to run`

A scope error never fails `status`.

JSON output gains:

- `scope` (`{path, source, exclude, include, hidden}`)
- `warnings` (`[]string`)

### Docs

- `docs/dispatch.md` "What it does": replace "every GitHub repo" with the scoped
  set.
- `docs/dispatch.md` Config: add a "Repo scope" subsection. It links
  `docs/cockpit.md` and covers the fail-closed rule and the cache file.
- `docs/dispatch.md` journal schema: `scope_path`, `scope_hidden`, `warnings`.
- `docs/dispatch.md` status: the scope line.
- `docs/cockpit.md` "Repo scope": drop "dispatch is unaffected" and state that
  the scope bounds both.
- `docs/specs/2026-07-27-bridge-dispatcher-design.md`: add an addendum, not an
  edit.
- `CHANGELOG.md`.

## Left to the builder

Helper names beyond the ones above, exact stderr wording beyond the quoted
strings, and test fixture layout.
