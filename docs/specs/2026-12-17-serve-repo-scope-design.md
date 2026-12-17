# Per-instance repo scope for `bridge serve` — design (#414)

Status: approved (headless quick-mode enrichment, 2026-12-17)

## Intent

`bridge serve` shows every local clone under the repos root. On the business
host that includes all public `freaxnx01/*` repos although only the factory
repos (bridge, ai-instructions, agent-workflow) belong on that instance. The
browser repo filter is per device and still pays forge calls for hidden repos.
A host-side scope hides repos from the whole cockpit **and** stops the forge
calls for them.

## Goals

- A host file `repos.json` with a `scope` block (exclude/include globs over
  `forge:owner/name`), re-read while serve runs.
- Out-of-scope repos are dropped before any forge call.
- They vanish from `/api/repos`, `/api/pipeline`, `/api/inbox`, board sessions,
  and the write endpoints refuse them with the existing answers.
- The dispatcher area hides their journal entries behind a visible, revealable
  note.
- The hiding is never silent: header indicator, `scopeHidden` on
  `/api/pipeline`, and malformed-file errors under `errors` (source `scope`).

## Non-goals

- `bridge dispatch` honouring the scope (`dispatch.json` owns its repo set).
- Named repo groups (#415; same file, later key).
- Scoping the non-cockpit surfaces: `/api/overview`, `/api/agents`,
  `/api/capture/`, `/api/tools/` (see Assumptions).

## Approaches

1. **Scope as a collector source (chosen).** A small `internal/scope` package
   parses and matches; a `Reloader` re-reads the file and keeps the last good
   scope. The collector filters in `listRepos` — the single funnel that
   `CollectIssues`, `CollectRuns` and `CollectRepo` all go through
   (`internal/cockpit/collector.go:331,419,539`) — so no forge call is ever made
   for a hidden repo and the board/inbox and every write endpoint that checks
   the snapshot see the scoped set for free.
2. **Wrap `reposWithMeta` once in `cmd/bridge`.** Fewer lines, but the
   collector could no longer report the load error under `errors`, count the
   hidden repos, or drop sessions in hidden clones (it would not know their
   paths).
3. **Filter in the browser.** Rejected by the issue: per device, and the forge
   calls remain.

## Design

### File

`$XDG_CONFIG_HOME/bridge-serve/repos.json`, falling back to
`~/.config/bridge-serve/repos.json` (same XDG rule as `dispatchConfigPath`,
`cmd/bridge/dispatch.go:188`; the directory already holds serve's `env`).

```json
{ "scope": { "exclude": ["github:freaxnx01/*"],
             "include": ["github:freaxnx01/bridge"] } }
```

- Key: `forge:owner/name`, lower-cased; patterns lower-cased too and matched
  with `path.Match` (`*` does not cross `/`).
- In scope unless some `exclude` matches **and** no `include` matches.
- Missing file, or no `scope` key → everything in scope. Unknown top-level keys
  are ignored (room for #415's groups).
- Malformed = invalid JSON, a pattern `path.Match` rejects
  (`path.ErrBadPattern`), or a pattern without a `forge:` prefix.

### `internal/scope`

- `type Scope struct{ Exclude, Include []string }` — zero value allows all.
- `Parse([]byte) (Scope, error)`, `(Scope) Allows(forge, owner, name string) bool`,
  `(Scope) Active() bool`.
- `Load(path) (Scope, error)` — `os.ErrNotExist` → zero scope, nil.
- `Reloader{Path, Log *slog.Logger}` with `Current() (Scope, error)`: re-reads
  the file every call; on failure returns the last good scope (zero before the
  first success) plus the error; logs a `slog.Warn` only when the error text
  changes (and an Info when it recovers), so a broken file read once a minute
  does not flood the journal. Mutex-guarded; one instance per serve process,
  shared by the collector, `/api/repos` and `/api/dispatch/`.

### Collector

- `Sources.Scope func() (scope.Scope, error)` — may be nil (no scope).
- `listRepos` applies it after `Repos()`: an error sets source `scope` in
  `c.errs` (and the returned last-good scope is still used); success clears it.
  It partitions into in-scope and hidden repos, stores `hidden` (base
  `RepoData`, path only) and the active `Scope`, and drops from `c.repos` any
  entry whose key is now hidden, so a newly hidden repo leaves the board on the
  next runs tick (≤60 s) instead of the next issues tick.
- `Board` gains `ScopeHidden int  json:"scopeHidden"` (always present) and
  `Scope *ScopeInfo json:"scope,omitempty"` (`{exclude, include}`, set when the
  scope is active) for the header tooltip.
- Sessions: `Input` gains `Hidden []RepoData`; `sessionCards` resolves the CWD
  over in-scope **and** hidden repos and drops a session whose best match is
  hidden. Worktrees live under `<repo>/.worktrees/`
  (`cmd/bridge/launch_target.go:76`), so they fall under the same prefix rule.
- The dispatch preview is fed from the scoped snapshot (`dispatchInputs`), so
  it lists in-scope repos only.

### Write endpoints

No new code: enrich/dispatch/clear-lock look the card up on the board first
(`internal/api/pipeline.go:128-247`), merge checks `MergeCard` on the inbox
(`cmd/bridge/merge.go:180`), diff checks the inbox (`internal/api/diff.go:60`).
A hidden repo has no cards, so the answers are the existing `409 not on the
board` / `not on the inbox`. Tests pin this.

### `/api/repos`

`Discover` becomes `scopedRepos(reposWithMeta, reloader)`: the list and the
`/api/repos/{owner}/{name}` detail (which costs a forge call) both see only
in-scope repos; a hidden repo's detail answers `404 repo not found` like an
unknown one. A scope load error uses the last good scope (the error is already
on the board).

### Dispatcher area

- `api.DispatchHandler` gains `InScope func(owner, name string) bool` (nil =
  all in scope). The journal carries `Owner` + `Repo` per decision
  (`internal/dispatch/journal.go:94-96`) but no forge; dispatch is GitHub-only
  (`dispatchInputs`, `internal/cockpit/collector.go:394-400`), so the handler
  checks `github:owner/name`.
- `GET /api/dispatch/history` and `GET /api/dispatch/ticks/{at}` drop
  out-of-scope decisions from each record **before** `dispatchrun.Summarize`,
  unless `?scope=all`. Both responses carry `scopeHidden`: the number of
  distinct out-of-scope issues (`owner/repo#n`) in the records read — counted
  with or without `scope=all`, so the note stays to toggle back.
- `Dispatcher.svelte`: when `scopeHidden > 0`, a note "N entries from repos
  outside this instance's scope" with a button "show" / "hide" that re-loads
  history (and an open tick) with `scope=all`. Component state, not persisted.

### Header

`Header.svelte` gets `scopeHidden` and `scope` props (wired from `$pipeline`
in `App.svelte`). When `scopeHidden > 0` it shows a signal
"N repos hidden by scope" whose `title` lists `exclude: …` and `include: …`.

### Docs

`docs/cockpit.md` gains a "Repo scope" section (file path, format, matching
rule, reload, error behaviour, the dispatcher note, what stays unscoped) and the
new fields under `GET /api/pipeline` and `GET /api/dispatch/history`.

## Left to the builder

Exact copy of the note/indicator strings beyond the quoted ones, CSS, and
helper names.
