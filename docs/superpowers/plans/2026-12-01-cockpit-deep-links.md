# Cockpit Deep Links Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give every cockpit view, and one issue's detail, its own URL hash (`#inbox`, `#pipeline`, `#dispatcher`, `#arch`, `#inbox/<owner>/<repo>/<n>`), so links, bookmarks and Back/Forward work.

**Architecture:** A pure `web/src/lib/route.js` maps a hash to a route. `App.svelte` holds the route as state, re-parses it on `hashchange` and passes the detail to `Inbox`. Header entries become `<a href="#…">`. Inbox cards and the detail's close action write `location.hash` instead of local state. `api.get` attaches the HTTP status to its error, so `IssueDetail` can show "Not in the inbox." on a 404.

**Tech Stack:** Svelte 5 (runes), Vite 7, Vitest 4 + @testing-library/svelte + jsdom. No new dependency.

**Spec:** [`docs/superpowers/specs/2026-12-01-cockpit-deep-links-design.md`](../specs/2026-12-01-cockpit-deep-links-design.md)

## Global Constraints

- Use Test-Driven Development for every task: write a failing test first, watch it fail, implement minimally to pass, verify green.
- No new npm dependency, and no router library.
- The SPA stays a single page; no Go or server-route change.
- Never drop or rewrite `location.search`: the repo filter lives there (`?forge=&owner=&repo=`). No `replaceState` normalisation of unknown hashes.
- An unknown hash, `''` or `#` shows the Inbox.
- Closing the detail sets `location.hash = '#inbox'`, which pushes a history entry; do not use `history.back()`.
- The 404 note text is exactly `Not in the inbox.`; any other detail failure keeps `Could not load issue.`
- The client never checks inbox candidacy itself; the endpoint's 404 is the only gate.
- Existing tests that click header *buttons*, or that open or close the detail through local state, change on purpose, because the spec changed them. Rewrite them as stated in the tasks; do not weaken other tests.
- Run tests from `web/`: `npx vitest --run` (CI runs exactly this, then `npm run build`).

## Review Focus

1. **Filter plus hash:** `/?repo=github:o/r#pipeline` must keep the filter and show Pipeline. Pinned in Task 3.
2. **Owner or repo with URL-special characters:** `detailHash` encodes each segment and `parseHash` decodes it, so a round-trip is lossless. Pinned in Task 1.
3. **A malformed detail hash** (`#inbox/o/r`, `#inbox/o/r/0`, `#inbox/o/r/x`, `#inbox/o/r/1/extra`) shows the Inbox with no detail and no fetch. Pinned in Tasks 1 and 3.
4. **The detail hash changes while the panel is open** (opening a second card): the panel must switch issues, not stack. The existing `IssueDetail` effect already covers this; pinned via Task 4's rewritten "switches the open detail" test.
5. **jsdom keeps `location.hash` between tests:** every touched test file resets it in `beforeEach`. Without that, tests pass or fail depending on order.

---

### Task 1: Hash parser `route.js`

**Files:**
- Create: `web/src/lib/route.js`
- Test: `web/src/lib/route.test.js`

**Interfaces:**
- Produces: `parseHash(hash: string) → { view: 'inbox'|'pipeline'|'dispatcher'|'arch', detail: { repo: string, number: number } | null }` and `detailHash(repo: string, number: number) → string`. `repo` is `"owner/name"`.

- [ ] **Step 1: Write the failing tests**

```js
import { describe, it, expect } from 'vitest'
import { parseHash, detailHash } from './route.js'

describe('parseHash', () => {
  it.each([
    ['', 'inbox'], ['#', 'inbox'], ['#inbox', 'inbox'], ['#pipeline', 'pipeline'],
    ['#dispatcher', 'dispatcher'], ['#arch', 'arch'], ['#bogus', 'inbox'], ['#Pipeline', 'inbox'],
  ])('maps %j to the %s view without a detail', (hash, view) => {
    expect(parseHash(hash)).toEqual({ view, detail: null })
  })

  it('maps the detail route to the inbox with that issue', () => {
    expect(parseHash('#inbox/freaxnx01/bridge/412')).toEqual({
      view: 'inbox', detail: { repo: 'freaxnx01/bridge', number: 412 },
    })
  })

  it.each(['#inbox/o/r', '#inbox/o/r/0', '#inbox/o/r/-1', '#inbox/o/r/x', '#inbox/o/r/1/extra', '#inbox//r/1', '#pipeline/o/r/1'])(
    'treats the malformed detail hash %j as the plain inbox', (hash) => {
      expect(parseHash(hash)).toEqual({ view: 'inbox', detail: null })
    })
})

describe('detailHash', () => {
  it('builds the detail hash', () => {
    expect(detailHash('freaxnx01/bridge', 412)).toBe('#inbox/freaxnx01/bridge/412')
  })

  it('round-trips segments with URL-special characters', () => {
    const repo = 'my org/a#b'
    expect(parseHash(detailHash(repo, 7))).toEqual({ view: 'inbox', detail: { repo, number: 7 } })
  })
})
```

- [ ] **Step 2: Run and see them fail**

Run: `cd web && npx vitest --run src/lib/route.test.js`
Expected: FAIL, because `./route.js` cannot be resolved.

- [ ] **Step 3: Implement `parseHash` and `detailHash` in `web/src/lib/route.js`**

Views are a fixed set: `inbox`, `pipeline`, `dispatcher`, `arch`. Detail: strip `#`, split on `/`; exactly 4 segments, first `inbox`, owner and repo non-empty after `decodeURIComponent`, number matching `/^[1-9]\d*$/`. Anything else → `{ view: 'inbox', detail: null }`. `detailHash` splits `repo` at the **last** `/` (the same rule as `ownerOf` in `stores/repoFilter.js`) and `encodeURIComponent`s owner and name.

- [ ] **Step 4: Run and see them pass**

Run: `cd web && npx vitest --run src/lib/route.test.js`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add web/src/lib/route.js web/src/lib/route.test.js
git commit -m "feat(webui): hash route parser for cockpit deep links (#411)"
```

### Task 2: HTTP status on `api.get` failures, and the 404 note in `IssueDetail`

**Files:**
- Modify: `web/src/lib/api.js` (`get`)
- Modify: `web/src/lib/components/IssueDetail.svelte`
- Test: `web/src/lib/components/IssueDetail.test.js`

**Interfaces:**
- Produces: the error thrown by `get(path)` carries `.status` (number); its `.message` stays `` `${path}: ${res.status} ${res.statusText}` ``. `IssueDetail` props are unchanged (`repo`, `number`, `onclose`).

- [ ] **Step 1: Write the failing tests** (append to `IssueDetail.test.js`)

```js
function stubStatus(status, statusText) {
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false, status, statusText, json: async () => ({}) })))
}

it('says the issue is not in the inbox when the endpoint answers 404', async () => {
  stubStatus(404, 'Not Found')
  render(IssueDetail, { repo: 'freaxnx01/bridge', number: 412, onclose: () => {} })
  expect(await screen.findByText('Not in the inbox.')).toBeTruthy()
  expect(screen.queryByText('Could not load issue.')).toBeNull()
})

it('keeps the generic error for any other failure', async () => {
  stubStatus(502, 'Bad Gateway')
  render(IssueDetail, { repo: 'freaxnx01/bridge', number: 412, onclose: () => {} })
  expect(await screen.findByText('Could not load issue.')).toBeTruthy()
  expect(screen.queryByText('Not in the inbox.')).toBeNull()
})
```

- [ ] **Step 2: Run and see them fail**

Run: `cd web && npx vitest --run src/lib/components/IssueDetail.test.js`
Expected: the 404 test FAILS (it shows `Could not load issue.`); the 502 test passes already.

- [ ] **Step 3: Implement**

- `api.js` `get`: build the same `Error`, set `err.status = res.status`, then throw it.
- `IssueDetail.svelte`: replace `failed` (boolean) with `failure` (`null | 'missing' | 'error'`), set to `'missing'` when the rejection's `status === 404`, else `'error'`. Reset it on prop change exactly as `failed` is reset today. Render `<p class="muted" role="status">Not in the inbox.</p>` for `'missing'`, and keep the existing alert for `'error'`.

- [ ] **Step 4: Run the file, then the whole suite**

Run: `cd web && npx vitest --run`
Expected: PASS (the existing `shows an error when the fetch fails` test still passes).

- [ ] **Step 5: Commit**

```bash
git add web/src/lib/api.js web/src/lib/components/IssueDetail.svelte web/src/lib/components/IssueDetail.test.js
git commit -m "feat(webui): show 'Not in the inbox.' when the issue detail is a 404 (#411)"
```

### Task 3: App follows the hash; header entries become links

**Files:**
- Modify: `web/src/App.svelte`
- Modify: `web/src/lib/components/Header.svelte`
- Modify: `web/src/app.css` (`.nav` rules near line 65)
- Test: `web/src/App.test.js`

**Interfaces:**
- Consumes: `parseHash` (Task 1).
- Produces: `App` passes `detail={route.detail}` to `<Inbox />` (Task 4 adds the prop; until then Svelte ignores it). `Header` props become `{ area, staleCount, dispatchPaused, inboxCount, onToken }`; `onnavigate` is removed.

- [ ] **Step 1: Write the failing tests; rewrite the nav tests**

In `App.test.js`, add `window.location.hash = ''` to every `beforeEach` (both `describe` blocks). Add a helper:

```js
async function go(hash) {
  window.location.hash = hash
  window.dispatchEvent(new HashChangeEvent('hashchange'))
  await tick() // import { tick } from 'svelte'
}
```

Rewrite the existing tests that do `fireEvent.click(screen.getByRole('button', { name: 'Pipeline' | 'Arch' | 'Dispatcher' }))` to call `await go('#pipeline' | '#arch' | '#dispatcher')`, keeping their assertions. Then add:

```js
it.each([['#pipeline', /RUNNING NOW/], ['#arch', 'Architecture']])('opens %s directly on load', async (hash, text) => {
  window.location.hash = hash
  const { default: App } = await import('./App.svelte')
  render(App)
  expect(screen.getByText(text)).toBeTruthy()
})

it.each(['', '#', '#bogus', '#inbox/o/r/x'])('lands on the Inbox for %j', async (hash) => {
  window.location.hash = hash
  const { default: App } = await import('./App.svelte')
  render(App)
  expect(screen.getByText('Nothing needs you.')).toBeTruthy()
})

it('renders the header areas as links that mark the current one', async () => {
  window.location.hash = '#pipeline'
  const { default: App } = await import('./App.svelte')
  render(App)
  for (const [name, href] of [['Pipeline', '#pipeline'], ['Dispatcher', '#dispatcher'], ['Arch', '#arch']]) {
    expect(screen.getByRole('link', { name }).getAttribute('href')).toBe(href)
  }
  expect(screen.getByRole('link', { name: /^Inbox/ }).getAttribute('href')).toBe('#inbox')
  expect(screen.getByRole('link', { name: 'Pipeline' }).getAttribute('aria-current')).toBe('page')
  expect(screen.getByRole('link', { name: /^Inbox/ }).getAttribute('aria-current')).toBeNull()
})

it('switches the view on hashchange and back', async () => {
  const { default: App } = await import('./App.svelte')
  render(App)
  await go('#pipeline')
  expect(screen.getByText(/RUNNING NOW/)).toBeTruthy()
  await go('#inbox')
  expect(screen.getByText('Nothing needs you.')).toBeTruthy()
})

it('keeps the repo filter query when the hash picks a view', async () => {
  window.history.replaceState(null, '', '/?repo=github:o/r#pipeline')
  const { default: App } = await import('./App.svelte')
  render(App)
  expect(screen.getByText(/RUNNING NOW/)).toBeTruthy()
  expect(window.location.search).toBe('?repo=github:o/r')
})
```

The last test also resets the URL to `/` in an `afterEach` with `window.history.replaceState(null, '', '/')`. Its `Dispatcher` describe block keeps its `fetch` stub. The Dispatcher test uses `go('#dispatcher')`.

- [ ] **Step 2: Run and see them fail**

Run: `cd web && npx vitest --run src/App.test.js`
Expected: FAIL. The views don't follow the hash, and the header has no links.

- [ ] **Step 3: Implement**

- `App.svelte`: `let route = $state(parseHash(window.location.hash))`; `const area = $derived(route.view)`; `<svelte:window onhashchange={() => (route = parseHash(window.location.hash))} />`; `<Inbox detail={route.detail} />`; drop `onnavigate` from `<Header>`.
- `Header.svelte`: the four areas become `<a class="nav" href="#inbox|#pipeline|#dispatcher|#arch" aria-current=… class:active=…>`, with the Inbox badge kept inside its link. Placeholders stay `<button type="button" class="nav" disabled>`. Remove the `onnavigate` prop.
- `app.css`: give `a.nav` the button box so the header looks unchanged: `padding: 0.25rem 0.6rem; border: 1px solid transparent; border-radius: 6px; color: inherit; text-decoration: none;`. The existing `.nav.active` rule already sets the accent border.

- [ ] **Step 4: Run the whole suite and the build**

Run: `cd web && npx vitest --run && npm run build`
Expected: PASS, and the build succeeds.

- [ ] **Step 5: Commit**

```bash
git add web/src/App.svelte web/src/App.test.js web/src/lib/components/Header.svelte web/src/app.css
git commit -m "feat(webui): cockpit views follow the URL hash; header entries are links (#411)"
```

### Task 4: Inbox opens and closes the detail through the hash

**Files:**
- Modify: `web/src/routes/Inbox.svelte`
- Test: `web/src/routes/Inbox.test.js`, `web/src/App.test.js`

**Interfaces:**
- Consumes: `detailHash` (Task 1); `App` passes `detail` (Task 3).
- Produces: `Inbox` prop `detail: { repo, number } | null` (default `null`). Local `selected` state is removed.

- [ ] **Step 1: Write the failing tests; rewrite the three detail tests**

In `Inbox.test.js`, set `window.location.hash = ''` in every `beforeEach`, and give `renderInbox(data, error = null, detail = null)` a third parameter passed as `render(Inbox, { detail })`. Replace `opens the issue detail from a card and closes it on Escape`, `switches the open detail to the card opened next` and `opens the issue detail from a waiting line too` with:

```js
it('puts the issue into the hash when a card is opened', async () => {
  await renderInbox({ cards: [card()], waiting: [], parked: [] })
  await fireEvent.click(screen.getByRole('button', { name: /bridge#412/ }))
  expect(window.location.hash).toBe('#inbox/freaxnx01/bridge/412')
})

it('puts the issue into the hash when a waiting line is opened', async () => {
  await renderInbox({ cards: [], waiting: [card({ number: 412, kind: 'wait', reason: 'running' })], parked: [] })
  await fireEvent.click(screen.getByRole('button', { name: /bridge#412/ }))
  expect(window.location.hash).toBe('#inbox/freaxnx01/bridge/412')
})

it('shows the detail the route names and goes back to #inbox on Escape and ←', async () => {
  await renderInbox({ cards: [card()], waiting: [], parked: [] }, null, { repo: 'freaxnx01/bridge', number: 412 })
  expect(await screen.findByRole('dialog', { name: 'bridge#412' })).toBeTruthy()
  await fireEvent.keyDown(window, { key: 'Escape' })
  expect(window.location.hash).toBe('#inbox')
  window.location.hash = '#inbox/freaxnx01/bridge/412'
  await fireEvent.click(screen.getByRole('button', { name: 'Back' }))
  expect(window.location.hash).toBe('#inbox')
})
```

(The `card()` fixture's repo is `freaxnx01/bridge`.) In `App.test.js` add the end-to-end checks:

```js
it('opens the issue detail from a deep link', async () => {
  window.location.hash = '#inbox/o/r/1'
  const { default: App } = await import('./App.svelte')
  render(App)
  expect(await screen.findByRole('dialog', { name: 'r#1' })).toBeTruthy()
})

it('closes the detail when the hash returns to #inbox', async () => {
  window.location.hash = '#inbox/o/r/1'
  const { default: App } = await import('./App.svelte')
  render(App)
  await screen.findByRole('dialog')
  await go('#inbox')
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('makes no detail request for a malformed detail hash', async () => {
  const { loadIssueDetail } = await import('./lib/stores/inbox.js')
  window.location.hash = '#inbox/o/r/x'
  const { default: App } = await import('./App.svelte')
  render(App)
  expect(loadIssueDetail).not.toHaveBeenCalled()
})
```

App's `loadIssueDetail` mock must resolve for the first two tests: `vi.fn(async (repo, number) => ({ issue: { repo, number, title: 't', labels: [] }, runs: [] }))`. The dialog is named by `shortRef`, so `o/r` #1 is `r#1`.

- [ ] **Step 2: Run and see them fail**

Run: `cd web && npx vitest --run src/routes/Inbox.test.js src/App.test.js`
Expected: FAIL. Cards still set local state, and `detail` is ignored.

- [ ] **Step 3: Implement in `Inbox.svelte`**

Add `let { detail = null } = $props()`. Replace every `onopen={(c) => (selected = c)}` (InboxCard, MergeCard, parked InboxCard, WaitLine) with `onopen={open}`, where `function open(card) { window.location.hash = detailHash(card.repo, card.number) }`. Render `{#if detail}<IssueDetail repo={detail.repo} number={detail.number} onclose={close} />{/if}`, where `close` sets `window.location.hash = '#inbox'`. Remove `selected`.

- [ ] **Step 4: Run the whole suite and the build**

Run: `cd web && npx vitest --run && npm run build`
Expected: PASS, and the build succeeds.

- [ ] **Step 5: Commit**

```bash
git add web/src/routes/Inbox.svelte web/src/routes/Inbox.test.js web/src/App.test.js
git commit -m "feat(webui): issue detail opens and closes through the URL hash (#411)"
```

### Task 5: Document the URLs

**Files:**
- Modify: `docs/cockpit.md`. Add a `## URLs` section after the intro paragraph, before `## Inbox`. Also change the sentence "Esc or ← closes it." (in the Inbox section) to say it returns to `#inbox`.

- [ ] **Step 1: Write the section**

This is the table from the spec's "Routes" section, followed by these notes:
- An unknown hash shows the Inbox.
- The detail route shows "Not in the inbox." when the issue is not an inbox candidate (endpoint 404), and makes no extra forge call.
- The repo filter's query string combines with any hash, e.g. `/?repo=github:o/r#pipeline`.

- [ ] **Step 2: Verify**

Run: `grep -n '#inbox/<owner>/<repo>/<n>' docs/cockpit.md`
Expected: one match.

- [ ] **Step 3: Commit**

```bash
git add docs/cockpit.md
git commit -m "docs(cockpit): list the cockpit deep-link URLs (#411)"
```

### Final verification

Run: `cd web && npx vitest --run && npm run build`
Expected: all tests pass and the build succeeds. The PR body says `Closes #411`.
