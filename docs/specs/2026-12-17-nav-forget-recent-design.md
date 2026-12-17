# nav: forget Recent entries (one or all) — design

Issue: #199 — "nav: delete MRU (all or a single entry)"

## Intent

The picker's **Recent** section (`internal/nav/view.go:193-210`) lists the five
most-recently-opened local repos from the MRU file (`$cacheRoot/mru`). Today the
only way to get a repo out of it is to open five others or hand-edit the file.
The user wants to remove a single entry, or wipe the whole list, from inside
`bridge nav`.

## Goals

- With focus on a Recent row, one key removes **that repo** from the MRU file.
  The row disappears immediately.
- One key, followed by a confirmation, clears the **entire** MRU file.
- Both survive restarts, because they rewrite the file on disk. Hiding entries
  only in memory would not be enough.
- Safe against concurrent `MRUTouch` writers (other `bridge open` processes).

## Non-goals

- No CLI subcommand (`bridge mru rm/clear`). The issue is scoped to nav
  (`area:nav`, title `feat(nav)`).
- No editing of the Repos list, slots, or anything other than the MRU file.
- Repos on disk are never touched.

## Current state

- `store.MRUTouch` (`internal/store/mru_writer.go:15-38`) only ever appends a
  line. It serializes writers through a flock on `<file>.lock`.
- `core.LoadMRU` (`internal/core/mru.go:11-44`) dedupes when it reads: the
  latest occurrence wins and the result is most-recent-first.
- nav reads the file once, in `loadRecentCmd` (`internal/nav/data.go:42-50`),
  into `m.mruPaths` (`update.go:30-32`).
- `recentRepos()` (`update.go:397-419`) resolves those paths against local
  repos. It skips unresolved and archived entries and stops at 5.
- Keys in Recent focus are handled at `update.go:521-555`: ↑↓, g/G, `/`, ⏎.
  No `x`, `X`, `d` or `delete` binding exists anywhere in nav.
- `Config.RecentPath` is documented as read-only (`types.go:210-212`).
- nav is the only reader of the MRU file. A grep finds `LoadMRU` only in
  `internal/nav/data.go:47`, and the shims don't read it.

## Approaches

1. **Rewrite the file under the existing lock (chosen).** Add
   `store.MRURemove(path, target)` and `store.MRUClear(path)`. Both take
   `<file>.lock`.
   - `MRURemove` streams the file, drops every line equal to `target`, writes a
     temp file in the same directory, fsyncs it and renames it over the
     original.
   - `MRUClear` truncates the file to empty, via the same temp-and-rename path.
   - A missing file is a no-op that returns nil.
2. **Tombstone lines (`-/path`) appended and honoured by `LoadMRU`.** This keeps
   writes append-only. But it complicates the reader, the file grows without
   bound, and "clear all" still needs a marker. Rejected.
3. **Per-user hide-list in a second file.** This adds state that has to be
   reconciled with the MRU file. Rejected as over-engineering.

Approach 1 departs from the append-only rationale in `mru_writer.go:12-14`
("a torn write can only drop the current append"). The temp file plus atomic
rename keeps that guarantee: a crash leaves either the old file or the new one,
never a torn one. Deletes are rare and user-initiated, so the O(n) rewrite does
not matter.

## Design

### Store (`internal/store/mru_writer.go`)

- `MRURemove(path, target string) error`
  - Empty `target` → error.
  - Holds `path + ".lock"`.
  - Missing file → nil.
  - Otherwise rewrites the file without the lines whose trimmed value equals
    `target`. Blank lines are dropped too.
- `MRUClear(path string) error`
  - Holds `path + ".lock"`.
  - Missing file → nil.
  - Otherwise replaces the file with an empty one, atomically.
- A shared unexported helper writes the temp file and renames it
  (`os.CreateTemp(dir, ".mru-*")`, write, `Sync`, `Close`, `os.Rename`). On
  error it removes the temp file. `os.Rename` replaces the destination on both
  Unix and Windows.

### nav wiring (`internal/nav`)

- `Config` gains two injected funcs, following the `Clone` / `CreateRepo`
  pattern of "nil disables":
  - `ForgetRecent func(path string) error`
  - `ClearRecent func() error`
- `cmd/bridge/nav.go` wires them to `store.MRURemove` and `store.MRUClear` on
  `filepath.Join(cacheRoot(), "mru")`.
- The `RecentPath` doc comment stays, since nav itself still only reads. The
  new fields document that they write.
- New messages:
  - `recentForgottenMsg{path string; err error}`
  - `recentClearedMsg{err error}`
- The disk write runs in a `tea.Cmd`. Nothing does I/O in `Update` or `View`.

### Keys (Recent focus only)

| Key | Effect |
|---|---|
| `x` / `delete` | Forget the selected Recent repo. No confirmation, because the repo comes back the next time it is opened. |
| `X` | Arm "clear all": sets `m.confirmClearRecent = true`. |
| `y` while armed | Run `ClearRecent`. |
| any other key while armed | Cancel. The key is swallowed. |

- A nil `ForgetRecent` or `ClearRecent` makes the matching key a no-op.
- The confirmation has its own model field. It cannot live in `m.status`,
  because every `KeyMsg` resets the status to `"ready"` before the handlers run
  (`update.go:231-236`), which would wipe the prompt with the confirming key.
- While armed, the hint line reads:
  `clear all recent repos? y confirm · any other key cancels`
- The armed check runs before the other Recent-focus keys.

### On the result messages

- `recentForgottenMsg`, success:
  - Remove `path` from `m.mruPaths`.
  - Clamp `recentSel`.
  - If `recentVisible()` is now false, move focus to the filter (`pickerFocus =
    focusFilter`, `filter.Focus()`).
  - Status: `forgot <label>`, using the repo label captured when the key was
    pressed. Carry it in the msg alongside `path`.
- `recentClearedMsg`, success:
  - `m.mruPaths = nil`, focus moves to the filter.
  - Status: `recent list cleared`.
- Error on either: status `forget recent failed: <err>` or
  `clear recent failed: <err>`. `m.mruPaths` is left unchanged.

### Hint line (`view.go:318-335`)

While `pickerFocus == focusRecent` and the funcs are set, append
` · x forget · X clear all` before ` · q quit`. In any other focus the hint stays
as it is, which keeps the one-row budget and the existing goldens
(`picker_recent_section`) unchanged.

### Sketch

```text
filter: █
Recent
▸ github/public/bridge ●3        ← x → row removed, status "forgot github/public/bridge"
  github/public/agent-os
…
↑↓ move · … · x forget · X clear all · q quit
(after X)  clear all recent repos? y confirm · any other key cancels
```

### Docs

- README `bridge nav` paragraph (`README.md:65`): one sentence on `x` and `X`.
- CHANGELOG `[Unreleased]` → `Added`.

## Testing

- Store, table-driven, using `t.TempDir()`:
  - Remove drops all duplicates of the target and keeps the order of the rest.
  - Remove and Clear on a missing file return nil and create no file.
  - Clear leaves an empty file.
  - Remove with an empty target errors.
  - Both block while the lock is held, mirroring
    `TestMRUTouchHoldsLockDuringWrite`.
- nav `Update`, driven directly, with fakes that record calls:
  - `x` in Recent focus returns a cmd that calls `ForgetRecent` with the selected
    path.
  - `recentForgottenMsg` prunes `mruPaths` and clamps `recentSel`.
  - When the last row goes, focus moves to the filter.
  - `X` then `y` calls `ClearRecent`.
  - `X` then any other key cancels without calling it.
  - An error msg sets the status and keeps `mruPaths`.
  - With nil funcs, `x` and `X` are no-ops.
- View:
  - The hint contains `x forget` only in Recent focus.
  - The armed hint text renders.

## Calls made without the user (quick mode)

These are recorded in the issue's Assumptions block.

## What's left to the builder

- Exact helper names and messages.
- Whether the forget-one result carries the label or re-resolves it.
