# Repo filter: only repos with entries, plus named groups — design (#415)

Status: approved (headless quick-mode enrichment, 2026-12-17)

## Intent

The cockpit repo filter dropdown (`web/src/lib/components/RepoFilterBar.svelte`)
lists every discovered repo, even ones with nothing in the current tab, and a
recurring set of repos (the "software factory" trio) has to be ticked one by one
every time. Make the list short by default and give the operator named groups
from a host file, addressable by URL.

## Goals

- The dropdown lists only repos with at least one entry in the current tab
  (the `counts` prop `App.svelte` already computes), plus every selected repo,
  with a "show all repos" toggle at the bottom to reveal the rest.
- Named groups in `~/.config/bridge-serve/repos.json` (`groups` key), served by
  the API, shown above the repo list, searchable by name, selecting exactly
  their known members.
- The button label names the group when the selection equals it.
- `?group=<name>` in the URL selects that group; `?repo=` keeps working.

## Non-goals

- Changing the forge/owner chips: their counts stay over **all** discovered
  repos (the issue only changes the dropdown).
- Editing groups from the UI.
- The repo scope itself (#414). This design works whether #414 lands before or
  after it.

## Approaches

### Serving groups

1. **Sibling endpoint `GET /api/repos/groups` (chosen).** Returns
   `{"groups": {...}}`. The existing `GET /api/repos` array is untouched.
2. **A `groups` field in `GET /api/repos`** (the issue's literal wording).
   Rejected: `/api/repos` answers a bare JSON array today
   (`internal/api/repos.go:53-60`) and FlowHub's Skills:Bridge catalogue reads it
   (`cmd/bridge/serve.go:149-152`). Wrapping it in an object breaks that
   consumer, a public-interface change.
3. **Opt-in `GET /api/repos?groups=1` returning `{repos, groups}`.** Rejected:
   one URL with two response shapes depending on a flag.

### Where "in scope" is decided

1. **The browser resolves group members against the repo list it already has
   (chosen).** `/api/repos` is the scoped list once #414 lands, so one rule
   ("member not in the served repo list → skipped") covers both "out of scope"
   and "unknown", and no Go code depends on #414.
2. **The server filters members against `Discover`.** Rejected: needs the
   #414 scope wiring in the same handler, so the two issues would have to land
   in a fixed order.

### Where the selected group lives in the browser

1. **A separate `selectedGroup` store next to `repoFilter` (chosen).** The
   filter's `{forge, owner, repos}` shape, its tests and its storage format stay
   as they are. The group name is what the URL carries; the repos it resolves to
   are written into `repoFilter` once groups and repos have loaded.
2. **A `group` field on the filter object.** Rejected: changes the shape every
   existing `repoFilter` test asserts with `toEqual`, and `matches` has no use
   for it.

## Design

### Host file

`$XDG_CONFIG_HOME/bridge-serve/repos.json`, falling back to
`~/.config/bridge-serve/repos.json` (the XDG rule of `dispatchConfigPath`,
`cmd/bridge/dispatch.go:188`, with directory `bridge-serve`; the same file #414
reads its `scope` key from).

```json
{ "groups": { "swfactory": ["github:freaxnx01/bridge",
                            "github:freaxnx01/ai-instructions",
                            "github:freaxnx01/agent-workflow"] } }
```

- Unknown top-level keys (e.g. #414's `scope`) are ignored.
- A member is `forge:owner/name`: a non-empty forge before the first `:`, and a
  non-empty owner and name around the **last** `/` (ADO owners contain spaces,
  `web/src/lib/stores/repoFilter.js:12-17`). Members are trimmed; anything else
  is skipped silently. Duplicates (case-insensitive) collapse to the first.
- A group with an empty name or no valid member is dropped.
- Missing file, empty file content `{}`, or no `groups` key → no groups, no error.
- Invalid JSON, or `groups` not an object of string arrays → an error.
- Re-read on every request (small file, the endpoint is called every few
  minutes), so edits apply without restarting serve.

### Go

- New package `internal/repogroups`:
  - `Parse(data []byte) (map[string][]string, error)` — the rules above; never
    returns a nil map.
  - `Load(path string) (map[string][]string, error)` — `os.ErrNotExist` → empty
    map, nil; read errors and parse errors are wrapped with the path.
- `api.ReposHandler` gains `Groups func() (map[string][]string, error)`.
  `GET /api/repos/groups` is matched **before** the `{owner}/{name}` split
  (today a single segment answers 400, `internal/api/repos.go:39-44`):
  - `Groups == nil` → `{"groups": {}}`.
  - error → `200 {"groups": {}, "error": "<message>"}`, so a broken file
    hides the group section but never breaks the filter bar.
  - success → `{"groups": {...}}`.
  - non-GET → 405, as for the other paths.
- `cmd/bridge/serve_groups.go`: `repoGroupsPath() string`; `serve.go` wires
  `Groups: func() (map[string][]string, error) { return repogroups.Load(repoGroupsPath()) }`.
  #414 adds its own `repoScopePath()` in `serve_scope.go`; the two do not
  share a file.

### Web — data

- New `web/src/lib/stores/repoGroups.js`, modelled on `repos.js`:
  - `repoGroups` writable, `null` until the first successful load, then the raw
    `groups` object (`{}` when none).
  - `loadRepoGroups()` — `GET /api/repos/groups`; a failure keeps the last
    value. Refreshed on the same `pipeline-updated` + 5-minute rule as `repos.js`.
  - `resolveGroups(raw, repos)` (pure) → `[{name, keys}]` sorted by name
    case-insensitively; `keys` are the `repoKey`s of the known repos each member
    matches case-insensitively, in member order, deduplicated; groups with no
    key are left out.
  - `matchingGroup(groups, keys)` (pure) → the first group whose `keys` equal
    `keys` as a set, else `undefined`. An empty selection never matches.
- `repoFilter.js`:
  - `selectedGroup` writable(`''`).
  - `sameRepos(a, b)` — set equality of two key lists.
  - `selectGroup(name, keys)` sets `selectedGroup` to `name` and the filter to
    `{forge: '', owner: '', repos: keys}` — picking a group resets the chips,
    because a forge chip could otherwise hide its members.
  - `setForge`, `setOwner`, `toggleRepo`, `setRepos`, `clearFilter` also clear
    `selectedGroup`: any manual edit turns the URL back into explicit params.
  - `parseGroup(search)` → the `group` param or `''`.
  - `toQuery(filter, search, group = '')` also deletes `group`; with a group it
    writes only `group=<name>` (no `forge`/`owner`/`repo`), otherwise as today.
  - `initRepoFilter(win)`: a URL `group` wins (filter set empty, group set —
    *pending* until groups load); else a URL filter as today (group `''`); else
    the stored filter plus the stored group (`bridge.repoGroup` key, same
    never-fail storage rules). It then subscribes to both stores and writes
    storage and URL from both, so a pending `?group=` survives the first write.
  - `applyGroups(resolved)`: with a selected group, finds it in `resolved`; not
    found → clear `selectedGroup` (filter untouched); found and the filter's
    repos differ as a set → set the filter to `{forge: '', owner: '', repos: keys}`
    **without** clearing the group.
- `App.svelte`: calls `loadRepoGroups()` on mount, derives
  `resolvedGroups = resolveGroups($repoGroups ?? {}, $repos)`, and in an
  `$effect` calls `applyGroups(resolvedGroups)` once `$repoGroups !== null` and
  `$repos.length > 0`. Passes `groups={resolvedGroups}` to `RepoFilterBar`.

### Web — dropdown

```text
  ┌──────────────────────────────────┐
  │ 🔍 filter repos…                 │
  │ Groups                           │
  │   ☑ swfactory              3     │
  │ ☐ All repos                      │
  │ GitHub                           │
  │   freaxnx01              ☐ all   │
  │     ☑ bridge               4     │
  │     ☑ agent-workflow             │  ← selected, 0 entries: still listed
  │     ☑ ai-instructions            │
  │ [ show all repos (21 more) ]     │
  └──────────────────────────────────┘
  Button: [ swfactory ▾ ]   URL: /?group=swfactory#pipeline
```

- **List rule.** A repo row is listed when it passes the forge/owner chips and
  either the search box is non-empty and matches `owner/name`, or show-all is
  on, or `counts[key] > 0`, or it is selected. A non-empty search therefore
  finds any repo, with or without entries.
- **Toggle.** A button at the bottom of the popover: `show all repos (N more)`
  where N is how many chip-passing repos the rule hides; shown only when N > 0.
  When on, it reads `only repos with entries`. Component state, kept while the
  page is open (not reset on close, not stored).
- **Groups section.** Above the `All repos` row, heading `Groups`, one row per
  resolved group whose name contains the search text (case-insensitive): a
  checkbox labelled with the name (`aria-label` `group <name>`) and its member
  count. Checked when the selection equals the group's keys. Ticking it calls
  `selectGroup`; unticking a checked one calls `setRepos([])`. No section when
  there are no resolved groups or none matches the search.
- **Owner "all"** keeps acting on the rows of that owner the list shows.
- **Label.** `matchingGroup(groups, filter.repos)?.name`, else the existing rule
  (`All repos` / short name / `N repos`). A hand-ticked selection equal to a
  group also reads as the group name.

### Docs

- `docs/cockpit.md`: a "Repo groups" section (file, format, member rule, reload,
  error behaviour, what the dropdown lists), the `?group=` URL bullet, and
  `GET /api/repos/groups` under API.
- `docs/design/repo-filter/wireframe.md`: replace "lists all discovered repos"
  with the list rule, add the groups section and the toggle to the open-dropdown
  sketch.
- `CHANGELOG.md`: `[Unreleased]` → `Added`.

## Left to the builder

CSS, exact wording of the toggle and section heading beyond the quoted strings,
helper names not fixed above.
