# Repo filter groups Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The cockpit repo dropdown lists only repos with entries in the current tab (plus selected ones, with a "show all" toggle), and offers named repo groups from `~/.config/bridge-serve/repos.json`, selectable by URL `?group=<name>`.

**Architecture:** A small Go package `internal/repogroups` parses the `groups` key of the host file; `GET /api/repos/groups` serves it (the `GET /api/repos` array stays untouched for FlowHub). The browser resolves group members against the repo list it already loads (scoped by #414 once that lands), keeps the selected group in a `selectedGroup` store next to `repoFilter`, and writes `?group=` to the URL.

**Tech Stack:** Go stdlib (`encoding/json`, `net/http`, `testing`), Svelte 5 runes, Vitest + @testing-library/svelte.

**Spec:** [`docs/specs/2026-12-17-repo-filter-groups-design.md`](../specs/2026-12-17-repo-filter-groups-design.md)

## Global Constraints

- File: `$XDG_CONFIG_HOME/bridge-serve/repos.json`, else `~/.config/bridge-serve/repos.json`. Re-read on every request.
- Format: `{ "groups": { "<name>": ["forge:owner/name", …] } }`; unknown top-level keys ignored.
- `GET /api/repos` keeps returning a bare JSON array — do not change it.
- `GET /api/repos/groups` → `{"groups": {...}}`; on a load error `200 {"groups": {}, "error": "<message>"}`.
- Repo keys are `forge:owner/name` (`repoKey`, `web/src/lib/stores/repoFilter.js:20-22`); owner = everything before the **last** `/`.
- `repoFilter`'s state shape `{forge, owner, repos}` and its `bridge.repoFilter` storage format stay unchanged; the group lives in a separate store and storage key `bridge.repoGroup`.
- Forge/owner chip counts stay over all repos.
- Go: stdlib + hand-rolled fakes only; no new modules. Web: no new npm packages.
- After every task: `gofmt -l .` empty, `go vet ./...`, `go test -race ./...` (Go tasks), `cd web && npx vitest run` (web tasks).
- This plan does not touch `internal/scope` or `cmd/bridge/serve_scope.go` (#414's files).

## Review Focus

- **Case differences** between `repos.json` and discovered repos (`github:Freaxnx01/Bridge`) — still resolves (Task 3 test `resolveGroups matches members case-insensitively`).
- **`?group=` of an unknown name, or a group whose members are all out of scope** — group dropped, URL loses `group`, no error (Task 4 test `applyGroups drops a group it cannot resolve`).
- **Hand-editing after picking a group** (ticking one more repo) — URL turns into explicit `repo=` params, label leaves the group name (Task 4 test `a manual edit clears the selected group`; Task 6 label test).
- **Pending `?group=` on first load** — the URL keeps `group=` until groups arrive (Task 4 test `keeps a pending URL group through the first write`).
- **Malformed `repos.json`** — filter bar still works, no group section (Task 2 test `TestReposHandler_Groups_LoadError_Returns200WithError`).

---

### Task 1: `internal/repogroups` — parse and load the groups key

**Files:** `internal/repogroups/repogroups.go`, `internal/repogroups/repogroups_test.go`

**Interfaces:**
- Produces: `func Parse(data []byte) (map[string][]string, error)`, `func Load(path string) (map[string][]string, error)`. Both return a non-nil map whenever error is nil.

- [ ] **Step 1: Write the failing tests** (table-driven, `package repogroups`)

```go
func TestParse_ValidAndInvalidMembers(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want map[string][]string
	}{
		{"three members", `{"groups":{"swfactory":["github:freaxnx01/bridge","github:freaxnx01/ai-instructions","github:freaxnx01/agent-workflow"]}}`,
			map[string][]string{"swfactory": {"github:freaxnx01/bridge", "github:freaxnx01/ai-instructions", "github:freaxnx01/agent-workflow"}}},
		{"no groups key", `{"scope":{"exclude":["github:x/*"]}}`, map[string][]string{}},
		{"empty object", `{}`, map[string][]string{}},
		{"trims, skips malformed, dedups case-insensitively",
			`{"groups":{"g":[" github:o/a ","nocolon/x",":o/a","github:noslash","github:/a","github:o/","github:O/A","ado:My Project (x)/repo"]}}`,
			map[string][]string{"g": {"github:o/a", "ado:My Project (x)/repo"}}},
		{"drops empty name and memberless group", `{"groups":{"":["github:o/a"],"empty":[],"bad":["x"]}}`, map[string][]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse([]byte(tt.in))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParse_Malformed_ReturnsError(t *testing.T) {
	for _, in := range []string{`{`, `{"groups":["a"]}`, `{"groups":{"g":"github:o/a"}}`, `{"groups":{"g":[1]}}`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%s): want error", in)
		}
	}
}

func TestLoad_MissingFile_ReturnsEmpty(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "repos.json"))
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want empty map, nil", got, err)
	}
}

func TestLoad_BadFile_WrapsPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("err = %v, want it to name %s", err, p)
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/repogroups/` — Expected: FAIL (undefined: Parse, Load).

- [ ] **Step 3: Implement** `Parse` and `Load` in `internal/repogroups/repogroups.go` with a package doc comment. Unmarshal into `struct{ Groups map[string][]string \`json:"groups"\` }` (this rejects non-object / non-string-array shapes). Member rule: trim; `forge, rest, ok := strings.Cut(m, ":")`; valid when `ok && forge != ""` and `i := strings.LastIndex(rest, "/")` gives `i > 0 && i < len(rest)-1`. Dedup on `strings.ToLower`. `Load`: `errors.Is(err, os.ErrNotExist)` → empty map; otherwise `fmt.Errorf("read repo groups %s: %w", path, err)` / `fmt.Errorf("parse repo groups %s: %w", path, err)`.

- [ ] **Step 4: Run** `go test -race ./internal/repogroups/` — Expected: PASS. `gofmt -l .` empty, `go vet ./internal/repogroups/` clean.

- [ ] **Step 5: Commit** — `feat(serve): parse repo groups from repos.json (#415)`

### Task 2: `GET /api/repos/groups` and serve wiring

**Files:** `internal/api/repos.go`, `internal/api/repos_test.go`, `cmd/bridge/serve_groups.go`, `cmd/bridge/serve_groups_test.go`, `cmd/bridge/serve.go`

**Interfaces:**
- Consumes: `repogroups.Load(path string) (map[string][]string, error)` (Task 1).
- Produces: `ReposHandler.Groups func() (map[string][]string, error)`; HTTP `GET /api/repos/groups` → `{"groups": {name: [keys]}, "error"?: string}`; `func repoGroupsPath() string` in `package main`.

- [ ] **Step 1: Write the failing tests** in `internal/api/repos_test.go`

```go
func getGroups(t *testing.T, h *ReposHandler) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/repos/groups", nil))
	var body map[string]any
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return w.Code, body
}

func TestReposHandler_Groups_ServesGroups(t *testing.T) {
	h := &ReposHandler{Groups: func() (map[string][]string, error) {
		return map[string][]string{"swfactory": {"github:freaxnx01/bridge"}}, nil
	}}
	code, body := getGroups(t, h)
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	g := body["groups"].(map[string]any)["swfactory"].([]any)
	if len(g) != 1 || g[0] != "github:freaxnx01/bridge" {
		t.Errorf("groups = %v", body["groups"])
	}
	if _, has := body["error"]; has {
		t.Errorf("unexpected error field: %v", body)
	}
}

func TestReposHandler_Groups_NilFunc_ReturnsEmptyObject(t *testing.T) {
	code, body := getGroups(t, &ReposHandler{})
	if code != http.StatusOK || len(body["groups"].(map[string]any)) != 0 {
		t.Errorf("got %d %v, want 200 with empty groups object", code, body)
	}
}

func TestReposHandler_Groups_LoadError_Returns200WithError(t *testing.T) {
	h := &ReposHandler{Groups: func() (map[string][]string, error) { return nil, errors.New("parse repo groups x: bad") }}
	code, body := getGroups(t, h)
	if code != http.StatusOK || len(body["groups"].(map[string]any)) != 0 || body["error"] != "parse repo groups x: bad" {
		t.Errorf("got %d %v", code, body)
	}
}

func TestReposHandler_Groups_Post_Returns405(t *testing.T) {
	w := httptest.NewRecorder()
	(&ReposHandler{}).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/repos/groups", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", w.Code)
	}
}
```

Also in `cmd/bridge/serve_groups_test.go`:

```go
func TestRepoGroupsPath_XDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x")
	if got := repoGroupsPath(); got != "/x/bridge-serve/repos.json" {
		t.Errorf("got %s", got)
	}
}

func TestRepoGroupsPath_HomeFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/h")
	if got := repoGroupsPath(); got != "/h/.config/bridge-serve/repos.json" {
		t.Errorf("got %s", got)
	}
}
```

The existing `TestReposHandler_List_SerializesAlias` (decodes `[]core.Repo`) must stay green unchanged — it pins the array shape FlowHub reads.

- [ ] **Step 2: Run** `go test ./internal/api/ -run 'ReposHandler' && go test ./cmd/bridge/ -run RepoGroupsPath` — Expected: FAIL (unknown field Groups / undefined repoGroupsPath).

- [ ] **Step 3: Implement**
  - `internal/api/repos.go`: field `Groups func() (map[string][]string, error) // nil = no groups`; in `ServeHTTP`, before the `default` split, a `case path == "groups":` branch — non-GET → 405 `method not allowed`, else `h.groups(w)`. `groups` writes `struct{ Groups map[string][]string \`json:"groups"\`; Error string \`json:"error,omitempty"\` }`, with `Groups` always a non-nil map.
  - `cmd/bridge/serve_groups.go`: `repoGroupsPath()` — same XDG rule as `dispatchConfigPath` (`cmd/bridge/dispatch.go:188-194`) with dir `bridge-serve`, file `repos.json`; doc comment notes #414 reads the same file.
  - `cmd/bridge/serve.go`: in the `reposH` literal add `Groups: func() (map[string][]string, error) { return repogroups.Load(repoGroupsPath()) },`.

- [ ] **Step 4: Run** `go test -race ./internal/api/ ./internal/repogroups/` and `go test ./cmd/bridge/ -run RepoGroupsPath` — Expected: PASS. Then `gofmt -l .`, `go vet ./...`, `golangci-lint run`, full `go test -race ./...` — all clean/green.

- [ ] **Step 5: Commit** — `feat(serve): serve repo groups at GET /api/repos/groups (#415)`

### Task 3: Web store `repoGroups.js` — load and resolve groups

**Files:** `web/src/lib/stores/repoGroups.js`, `web/src/lib/stores/repoGroups.test.js`

**Interfaces:**
- Consumes: `repoKey` from `./repoFilter.js`; `get` from `../api.js`; `sseEvent` from `./sse.js`.
- Produces: `repoGroups` (writable, `null` until loaded, then `{name: string[]}`), `loadRepoGroups(): Promise<void>`, `resolveGroups(raw, repos) → Array<{name: string, keys: string[]}>`, `matchingGroup(groups, keys) → {name, keys} | undefined`, `REPO_GROUPS_MAX_AGE_MS = 5 * 60 * 1000`.

- [ ] **Step 1: Write the failing tests** (mock `./sse.js` with the hoisted helper exactly as `repos.test.js:7-21` does)

```js
const repos = [
  { forge: 'github', owner: 'freaxnx01', name: 'bridge' },
  { forge: 'github', owner: 'freaxnx01', name: 'agent-workflow' },
  { forge: 'github', owner: 'freaxnx01', name: 'ai-instructions' },
]
const swfactory = ['github:freaxnx01/bridge', 'github:freaxnx01/ai-instructions', 'github:freaxnx01/agent-workflow']

describe('resolveGroups', () => {
  it('maps members to known repo keys, in member order', () => {
    expect(resolveGroups({ swfactory }, repos)).toEqual([{ name: 'swfactory', keys: swfactory }])
  })
  it('matches members case-insensitively and returns the repo key', () => {
    expect(resolveGroups({ g: ['github:Freaxnx01/Bridge'] }, repos)).toEqual([{ name: 'g', keys: ['github:freaxnx01/bridge'] }])
  })
  it('skips unknown or out-of-scope members and drops groups left empty', () => {
    expect(resolveGroups({ g: ['github:freaxnx01/bridge', 'github:other/x'], gone: ['github:other/y'] }, repos))
      .toEqual([{ name: 'g', keys: ['github:freaxnx01/bridge'] }])
  })
  it('sorts by name case-insensitively and tolerates null', () => {
    const raw = { beta: ['github:freaxnx01/bridge'], Alpha: ['github:freaxnx01/bridge'] }
    expect(resolveGroups(raw, repos).map((g) => g.name)).toEqual(['Alpha', 'beta'])
    expect(resolveGroups(null, repos)).toEqual([])
  })
})

describe('matchingGroup', () => {
  const groups = [{ name: 'swfactory', keys: swfactory }]
  it('finds the group whose keys equal the selection as a set', () => {
    expect(matchingGroup(groups, [...swfactory].reverse())?.name).toBe('swfactory')
  })
  it('matches neither a subset nor an empty selection', () => {
    expect(matchingGroup(groups, swfactory.slice(0, 2))).toBeUndefined()
    expect(matchingGroup(groups, [])).toBeUndefined()
  })
})

describe('loadRepoGroups', () => {
  beforeEach(() => repoGroups.set(null))
  afterEach(() => vi.unstubAllGlobals())
  it('stores the groups object from /api/repos/groups', async () => {
    const f = vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ groups: { swfactory } }) }))
    vi.stubGlobal('fetch', f)
    await loadRepoGroups()
    expect(f).toHaveBeenCalledWith('/api/repos/groups')
    expect(get(repoGroups)).toEqual({ swfactory })
  })
  it('stores {} when the server reports an error or no groups', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ groups: {}, error: 'bad' }) })))
    await loadRepoGroups()
    expect(get(repoGroups)).toEqual({})
  })
  it('keeps the last value when the request fails', async () => {
    repoGroups.set({ swfactory })
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false, status: 500, statusText: 'boom' })))
    await loadRepoGroups()
    expect(get(repoGroups)).toEqual({ swfactory })
  })
})
```

- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/stores/repoGroups.test.js` — Expected: FAIL (module not found).

- [ ] **Step 3: Implement** `repoGroups.js` mirroring `repos.js` (own `lastLoaded`, same `pipeline-updated` + max-age refresh, silent failure keeps the last value). `matchingGroup` uses `sameRepos` — define it here **or** import it from `repoFilter.js` once Task 4 adds it; to keep Task 3 independent, define a local set-equality helper and let Task 4 export `sameRepos` from `repoFilter.js` and switch this import to it.

- [ ] **Step 4: Run** `cd web && npx vitest run` — Expected: all PASS.

- [ ] **Step 5: Commit** — `feat(webui): load and resolve repo groups (#415)`

### Task 4: `repoFilter.js` — selected group, URL and storage

**Files:** `web/src/lib/stores/repoFilter.js`, `web/src/lib/stores/repoFilter.test.js`, `web/src/lib/stores/repoGroups.js`

**Interfaces:**
- Consumes: `Array<{name, keys}>` from `resolveGroups` (Task 3).
- Produces: `selectedGroup` (writable string), `sameRepos(a: string[], b: string[]) → boolean`, `selectGroup(name: string, keys: string[])`, `parseGroup(search: string) → string`, `toQuery(filter, search, group = '') → string`, `applyGroups(resolved: Array<{name, keys}>)`. `initRepoFilter(win)` keeps its signature.

- [ ] **Step 1: Write the failing tests** — append to `repoFilter.test.js`; extend `beforeEach` of the new blocks with `selectedGroup.set('')`. The existing tests stay unchanged.

```js
describe('groups', () => {
  beforeEach(() => { clearFilter(); selectedGroup.set('') })
  const keys = ['github:o/a', 'github:o/b']

  it('selectGroup selects exactly the keys and resets the chips', () => {
    repoFilter.set({ forge: 'ado', owner: 'p', repos: ['ado:p/x'] })
    selectGroup('g', keys)
    expect(get(repoFilter)).toEqual({ forge: '', owner: '', repos: keys })
    expect(get(selectedGroup)).toBe('g')
  })

  it('a manual edit clears the selected group', () => {
    for (const edit of [() => toggleRepo('github:o/c'), () => setRepos([]), () => setForge('github'), () => setOwner(''), () => clearFilter()]) {
      selectGroup('g', keys)
      edit()
      expect(get(selectedGroup)).toBe('')
    }
  })

  it('toQuery writes only group= while a group is selected, and drops a stale one', () => {
    expect(toQuery({ forge: '', owner: '', repos: keys }, '?x=1', 'swfactory')).toBe('?x=1&group=swfactory')
    expect(toQuery({ forge: '', owner: '', repos: keys }, '?group=old')).toBe('?repo=github%3Ao%2Fa&repo=github%3Ao%2Fb')
    expect(parseGroup('?group=swfactory')).toBe('swfactory')
    expect(parseGroup('')).toBe('')
  })

  it('applyGroups fills the repos of a pending group without clearing it', () => {
    selectedGroup.set('g')
    applyGroups([{ name: 'g', keys }])
    expect(get(repoFilter)).toEqual({ forge: '', owner: '', repos: keys })
    expect(get(selectedGroup)).toBe('g')
  })

  it('applyGroups drops a group it cannot resolve and leaves the filter alone', () => {
    repoFilter.set({ forge: '', owner: '', repos: ['github:o/a'] })
    selectedGroup.set('nope')
    applyGroups([{ name: 'g', keys }])
    expect(get(selectedGroup)).toBe('')
    expect(get(repoFilter).repos).toEqual(['github:o/a'])
  })

  it('sameRepos compares as sets', () => {
    expect(sameRepos(['a', 'b'], ['b', 'a'])).toBe(true)
    expect(sameRepos(['a'], ['a', 'b'])).toBe(false)
  })
})

describe('initRepoFilter with groups', () => {
  beforeEach(() => { clearFilter(); selectedGroup.set('') })

  it('keeps a pending URL group through the first write', () => {
    const win = fakeWin({ search: '?group=swfactory', hash: '#pipeline', stored: '{"forge":"github","owner":"","repos":[]}' })
    const stop = initRepoFilter(win)
    expect(get(selectedGroup)).toBe('swfactory')
    expect(get(repoFilter)).toEqual(noFilter)
    expect(win.urls.at(-1)).toBe('/?group=swfactory#pipeline')
    stop()
  })

  it('round-trips a selected group through the URL', () => {
    const win = fakeWin()
    const stop = initRepoFilter(win)
    selectGroup('swfactory', ['github:o/a'])
    expect(win.urls.at(-1)).toBe('/?group=swfactory')
    stop()
    selectedGroup.set('')
    const again = fakeWin({ search: '?group=swfactory' })
    const stop2 = initRepoFilter(again)
    expect(get(selectedGroup)).toBe('swfactory')
    stop2()
  })

  it('stores the group under bridge.repoGroup and restores it without a URL', () => {
    const win = fakeWin()
    const stop = initRepoFilter(win)
    selectGroup('g', ['github:o/a'])
    expect(win.read('bridge.repoGroup')).toBe('g')
    stop()
  })
})
```

(`fakeWin`'s `read` helper and `urls` already exist in this file; if `fakeWin` only seeds `bridge.repoFilter`, add an optional `storedGroup` seed for a restore test.)

- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/stores/repoFilter.test.js` — Expected: new tests FAIL, existing ones PASS.

- [ ] **Step 3: Implement** in `repoFilter.js` per the Interfaces block and spec §"Web — data": every existing mutator also does `selectedGroup.set('')`; `toQuery` deletes `group` too and, given a group, sets only `group`; `initRepoFilter` picks URL group → URL filter → stored filter + stored group, then subscribes to `derived([repoFilter, selectedGroup])` and writes both storage keys (never-fail, as `writeStored`) and `toQuery(filter, search, group)`. `applyGroups` reads the stores with `get`. Switch `repoGroups.js`'s local set helper to the exported `sameRepos`.

- [ ] **Step 4: Run** `cd web && npx vitest run` — Expected: all PASS (existing `repoFilter.test.js` assertions untouched).

- [ ] **Step 5: Commit** — `feat(webui): carry the selected repo group in the URL (#415)`

### Task 5: Dropdown lists only repos with entries, plus a show-all toggle

**Files:** `web/src/lib/components/RepoFilterBar.svelte`, `web/src/lib/components/RepoFilterBar.test.js`

**Interfaces:**
- Consumes: existing props `repos`, `filter`, `counts`.
- Produces: no new exports; component state `showAll`.

- [ ] **Step 1: Update the existing tests whose intended behaviour changes, then add the new ones.** These existing tests render with `counts = {}` and expect rows that the new list rule hides — the requirement changed (#415), so each now passes counts for the rows it asserts on. Give the file a constant `const allCounts = { 'github:freaxnx01/bridge': 1, 'github:freaxnx01/agent-workflow': 1, 'github:contoso-ch/ArchiveServiceNextGen': 1, 'ado:personal/sandbox': 1 }` and use it in:
  - `groups the dropdown by forge and owner` → `renderBar(noFilter, allCounts)`
  - `shows only the picked forge, and only the picked owner` → both renders get `allCounts`
  - `selects a single repo from its row` → `allCounts`
  - `selects every repo of an owner from its all toggle, and clears with All repos` → `allCounts`
  - `shows a repo its item count on the current tab, and nothing at zero` — keep, but the zero-count row is now only listed with show-all: click `show all repos (3 more)` before asserting on `freaxnx01/agent-workflow`.
  - `narrows the rows by the search text` stays unchanged (a search lists any match).

New tests:

```js
it('lists only repos with entries, plus selected ones', async () => {
  renderBar({ ...noFilter, repos: ['ado:personal/sandbox'] }, { 'github:freaxnx01/bridge': 2 })
  await openDropdown()
  expect(screen.getByRole('checkbox', { name: 'freaxnx01/bridge' })).toBeTruthy()
  expect(screen.getByRole('checkbox', { name: 'personal/sandbox' })).toBeTruthy()
  expect(screen.queryByRole('checkbox', { name: 'freaxnx01/agent-workflow' })).toBeNull()
  expect(screen.queryByRole('checkbox', { name: 'contoso-ch/ArchiveServiceNextGen' })).toBeNull()
})

it('with an empty view shows only selected repos and the show-all toggle', async () => {
  renderBar({ ...noFilter, repos: ['github:freaxnx01/bridge'] }, {})
  await openDropdown()
  const rows = screen.getAllByRole('checkbox').map((c) => c.getAttribute('aria-label'))
  expect(rows).toEqual(['All repos', 'all freaxnx01', 'freaxnx01/bridge'])
  expect(screen.getByRole('button', { name: 'show all repos (3 more)' })).toBeTruthy()
})

it('reveals the rest with the toggle and hides them again', async () => {
  renderBar(noFilter, { 'github:freaxnx01/bridge': 1 })
  await openDropdown()
  await fireEvent.click(screen.getByRole('button', { name: 'show all repos (3 more)' }))
  expect(screen.getByRole('checkbox', { name: 'personal/sandbox' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'only repos with entries' }))
  expect(screen.queryByRole('checkbox', { name: 'personal/sandbox' })).toBeNull()
})

it('has no toggle when every repo is listed', async () => {
  renderBar(noFilter, allCounts)
  await openDropdown()
  expect(screen.queryByRole('button', { name: /show all repos/ })).toBeNull()
})

it('finds a repo without entries by search', async () => {
  renderBar(noFilter, {})
  await openDropdown()
  await fireEvent.input(screen.getByPlaceholderText('filter repos…'), { target: { value: 'sandbox' } })
  expect(screen.getByRole('checkbox', { name: 'personal/sandbox' })).toBeTruthy()
})

it('keeps chip counts over all repos', () => {
  renderBar(noFilter, { 'github:freaxnx01/bridge': 1 })
  expect(chipTexts('Forge')).toEqual(['All', 'GitHub 3', 'ADO 1'])
})
```

- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/components/RepoFilterBar.test.js` — Expected: the new tests FAIL.

- [ ] **Step 3: Implement** in `RepoFilterBar.svelte`: `let showAll = $state(false)`; split `listed` into `chipPassing` (forge/owner) and the list rule from spec §"Web — dropdown" (`search.trim()` non-empty → substring match only; else `showAll || (counts[key] ?? 0) > 0 || filter.repos.includes(key)`); `hiddenCount` = chip-passing repos the rule hides with an empty search; a `<button type="button" class="link">` after the options list: `show all repos (${hiddenCount} more)` when `!showAll && hiddenCount > 0`, `only repos with entries` when `showAll`.

- [ ] **Step 4: Run** `cd web && npx vitest run` — Expected: all PASS.

- [ ] **Step 5: Commit** — `feat(webui): list only repos with entries in the repo filter (#415)`

### Task 6: Groups section, label, and App wiring

**Files:** `web/src/lib/components/RepoFilterBar.svelte`, `web/src/lib/components/RepoFilterBar.test.js`, `web/src/App.svelte`

**Interfaces:**
- Consumes: `selectGroup`, `setRepos`, `sameRepos`, `applyGroups` (Task 4); `repoGroups`, `loadRepoGroups`, `resolveGroups`, `matchingGroup` (Task 3).
- Produces: `RepoFilterBar` prop `groups: Array<{name, keys}>` (default `[]`).

- [ ] **Step 1: Write the failing tests** — `renderBar` gains a third argument `groups = []` passed through as the prop; import `selectedGroup` from `../stores/repoFilter.js` and reset it in `beforeEach` next to `clearFilter()`.

```js
const swfactory = { name: 'swfactory', keys: ['github:freaxnx01/bridge', 'github:freaxnx01/agent-workflow'] }

it('lists groups above the repos and selects exactly the repos of a group', async () => {
  renderBar({ forge: 'ado', owner: '', repos: [] }, allCounts, [swfactory])
  await openDropdown()
  const boxes = screen.getAllByRole('checkbox').map((c) => c.getAttribute('aria-label'))
  expect(boxes[0]).toBe('group swfactory')
  await fireEvent.click(screen.getByRole('checkbox', { name: 'group swfactory' }))
  expect(get(repoFilter)).toEqual({ forge: '', owner: '', repos: swfactory.keys })
  expect(get(selectedGroup)).toBe('swfactory')
})

it('labels the button with the group name when the selection equals it', () => {
  renderBar({ ...noFilter, repos: [...swfactory.keys].reverse() }, {}, [swfactory])
  expect(screen.getByRole('button', { name: /▾$/ }).textContent).toContain('swfactory')
})

it('falls back to the repo count once the selection leaves the group', () => {
  renderBar({ ...noFilter, repos: [...swfactory.keys, 'ado:personal/sandbox'] }, {}, [swfactory])
  expect(screen.getByRole('button', { name: /▾$/ }).textContent).toContain('3 repos')
})

it('unticking the selected group clears the selection', async () => {
  repoFilter.set({ ...noFilter, repos: swfactory.keys })
  renderBar({ ...noFilter, repos: swfactory.keys }, {}, [swfactory])
  await openDropdown()
  await fireEvent.click(screen.getByRole('checkbox', { name: 'group swfactory' }))
  expect(get(repoFilter).repos).toEqual([])
})

it('finds a group by name in the search box', async () => {
  renderBar(noFilter, allCounts, [swfactory])
  await openDropdown()
  await fireEvent.input(screen.getByPlaceholderText('filter repos…'), { target: { value: 'swf' } })
  expect(screen.getByRole('checkbox', { name: 'group swfactory' })).toBeTruthy()
  await fireEvent.input(screen.getByPlaceholderText('filter repos…'), { target: { value: 'bridge' } })
  expect(screen.queryByRole('checkbox', { name: 'group swfactory' })).toBeNull()
  expect(screen.getByRole('checkbox', { name: 'freaxnx01/bridge' })).toBeTruthy()
})

it('shows no group section without groups', async () => {
  renderBar(noFilter, allCounts)
  await openDropdown()
  expect(screen.queryByText('Groups')).toBeNull()
})
```

- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/components/RepoFilterBar.test.js` — Expected: new tests FAIL.

- [ ] **Step 3: Implement**
  - `RepoFilterBar.svelte`: prop `groups = []`; `listedGroups` = groups whose name includes the trimmed search, case-insensitive; a `Groups` heading and one row per group (checkbox `aria-label={\`group ${g.name}\`}`, name, `g.keys.length`) placed after the search input and before the `All repos` row, only when `listedGroups.length > 0`; checked = `sameRepos(g.keys, filter.repos)`; change → checked ? `setRepos([])` : `selectGroup(g.name, g.keys)`. `labelFor` first returns `matchingGroup(groups, keys)?.name` when set.
  - `App.svelte`: import from `./lib/stores/repoGroups.js` and `applyGroups`; call `loadRepoGroups()` in `onMount` next to `loadRepos()`; `const resolvedGroups = $derived(resolveGroups($repoGroups ?? {}, $repos))`; `$effect(() => { if ($repoGroups !== null && $repos.length > 0) applyGroups(resolvedGroups) })`; pass `groups={resolvedGroups}` to `RepoFilterBar`.

- [ ] **Step 4: Run** `cd web && npx vitest run` and `cd web && npx vite build` — Expected: all PASS, build succeeds.

- [ ] **Step 5: Commit** — `feat(webui): pick named repo groups in the repo filter (#415)`

### Task 7: Docs, changelog, final verification

**Files:** `docs/cockpit.md`, `docs/design/repo-filter/wireframe.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: behaviour of Tasks 1–6.

- [ ] **Step 1: `docs/cockpit.md`** — add a `## Repo groups` section after `## URLs`: file path and XDG rule, the JSON example from the spec, member rule (`forge:owner/name`, trimmed, malformed or unknown/out-of-scope members skipped, empty groups dropped), re-read per request, error behaviour (no group section; `error` field on the endpoint), what the dropdown lists (entries in the current tab + selected + search matches; "show all repos" toggle), label rule. In `## URLs` add the bullet: `?group=<name>` selects that group; editing the selection by hand turns it into `repo=` params; an unknown name is dropped. Under `## API` add `### GET /api/repos/groups` with the response shape and note that `GET /api/repos` itself is unchanged.

- [ ] **Step 2: `docs/design/repo-filter/wireframe.md`** — replace "the dropdown lists **all discovered repos**" with the list rule; add the `Groups` section and the `[ show all repos (N more) ]` toggle to the "Dropdown open" sketch (use the sketch in the spec); add a dated amendment line `Amended 2026-12-17 (#415)`.

- [ ] **Step 3: `CHANGELOG.md`** — under `[Unreleased]` → `### Added`: one entry for named repo groups (`repos.json` `groups`, `GET /api/repos/groups`, `?group=`) and the shorter dropdown list.

- [ ] **Step 4: Full verification** — `gofmt -l .` (empty), `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `cd web && npx vitest run`, `cd web && npx vite build`. Expected: all clean/green.

- [ ] **Step 5: Commit** — `docs(webui): document repo groups and the shorter repo list (#415)`
