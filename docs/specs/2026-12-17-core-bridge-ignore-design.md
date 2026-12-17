# `.bridge-ignore` — hide sync-mirror repos from discovery (#210)

Status: **blocked on one open decision** (see *Open decision*). Written by a
headless `/enrich --quick` run; no implementation plan yet.

## Intent

A project cloned from two forges shows up as two picker rows. Motivating case:
GitHub `private/ArchiveRestApiNextGen` is the live repo, and
ADO `DMS cross-customer projects/ArchiveRestApiNextGen` is a one-way sync
mirror. Only the live repo should show up in bridge. There's no reliable
automatic "same project" signal (different forge, owner and remote), so the
user marks the mirror explicitly.

## Design (as the issue decided it)

- If a repo checkout has a `.bridge-ignore` entry at its root, bridge treats it
  as invisible. Presence alone hides it. The contents are ignored and may hold a
  human note.
- Helper `isBridgeIgnored(dir string) bool` in `internal/core/repo.go`,
  stat-based, the same as `isGitRepo` (`internal/core/repo.go:202-208`).
- A single filter at the end of `core.DiscoverRepos`
  (`internal/core/repo.go:183-189`), instead of edits to all four per-forge
  walks.
- Generic across forges. The code has nothing ADO-specific.
- Out of scope: a hide/unhide keybinding, a central hidden-list file, a
  reveal-hidden toggle.

## What `DiscoverRepos` actually feeds

These are the non-test callers:

- `internal/nav/data.go:25`: nav local rows
- `cmd/bridge/bases.go:74`: `bridge list`, `bridge <name>` resolution
- `internal/tui/tui.go:60`: legacy TUI
- `internal/remote/remote.go:103`: `buildRepoMeta` → `repo-meta.json`

The issue says the filter also hides the repo from the MCP `list_repos` tool.
**That isn't true.** MCP lists repos through the forge APIs
(`internal/mcp/tools.go:24`, `internal/mcp/tools_read.go:142`) and covers
GitHub + Forgejo only. It never calls `DiscoverRepos`.

## Open decision — the hidden mirror comes back as a remote `↓` row

`remote.go:197-198` adds an ADO remote target whenever `ado/.envrc` exists.
The ADO client sets `RepoRef.Owner` to the ADO project name
(`internal/forge/ado.go:77`), and the local ADO walk uses the same value
(project dir name, `internal/core/repo.go:164`).

So today `dedupRemoteRows` (`internal/nav/format.go:58-71`, called at
`internal/nav/update.go:295`) **suppresses** the mirror's remote row, because
its local clone exists. Once the filter drops the local clone, nothing matches
the remote ref anymore. The mirror then reappears in nav as a
`↓ ArchiveRestApiNextGen` clone-on-select row, and the same happens in
`bridge list -r` (`cmd/bridge/list.go:105`) and the `-r` picker
(`cmd/bridge/picker_remote.go:258`). That defeats "only the live one should
appear."

Options:

1. **Do what the issue says: local filter only.** Accept that the mirror shows
   up as a `↓` row wherever remote rows are shown. Smallest change, but the
   motivating case is only half solved.
2. **Also suppress remote refs that match an ignored local checkout.** Add a
   core query (e.g. `DiscoverIgnoredRepos(root)`, sharing one walk with
   `DiscoverRepos`) and drop matching refs at one point. The best candidate is
   where `remote.list` is written (`internal/remote/remote.go`), so all three
   readers inherit it. This hides the mirror everywhere bridge lists repos, but
   adds a second hook point the issue explicitly avoided.
3. **Option 2, applied per reader** (nav dedup, `list -r`, `-r` picker). Same
   effect as 2, at three sites instead of one.

The headless run would pick option 2, but a human could reasonably want 1
(keep the issue's single-point scope). So this is recorded as `[low]` and left
for a human.

## Consequences (regardless of the option)

- `buildRepoMeta` stops writing a `repo-meta.json` entry for an ignored repo.
- `bridge <name>` can't resolve the ignored checkout any more. A bare name
  that matched both copies now resolves to the live one only.
- Discovery does one extra `stat` per discovered repo.

## Testing (TDD)

- A **new** table-driven test (`TestDiscoverRepos_BridgeIgnore_...`) with
  `t.TempDir()`. Don't add fixtures to `setupFakeRepos`, because its
  `len(repos) != 6` assertion would break. The cases:
  - a normal repo is present
  - a repo with `.bridge-ignore` is absent; this is the failing test
  - an empty `.bridge-ignore` hides the repo just like one with text in it
  - a non-git dir with the marker is absent (already true through
    `isGitRepo`, kept as a regression guard)
- No new dependencies.

## Docs

Document the marker in the README **Layout** section (`README.md:9-25`). The
README has no "repo-discovery" section.
