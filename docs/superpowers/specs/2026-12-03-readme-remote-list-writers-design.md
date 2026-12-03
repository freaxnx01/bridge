# README: remote.list row names all three writers (#323)

## Goal

`README.md` line 80 (the `remote.list` row of the cache table) lists only
`list -r [--refresh]`. Make it match the `repo-meta.json` row on line 79, which
#301 corrected to `list -r [--refresh]`, `bridge --refresh`, `nav` (`r`/`^r`).

## Design

Replace the writers cell of the `remote.list` row with the same text as the
`repo-meta.json` row. Nothing else changes. Docs only; no code, no tests.

Evidence: `cmd/bridge/list.go:112` writes both files from one
`remote.Refresh(ctx, reposRoots(), cachePath, .../repo-meta.json)` call, so every
writer of one is a writer of the other.

## Acceptance criteria

- The `remote.list` row's writers cell is exactly
  `` `list -r [--refresh]`, `bridge --refresh`, `nav` (`r`/`^r`) ``.
- The row's other cells and every other README line are unchanged.
