# Cockpit deep links (hash routing) — design

Issue: [#411](https://github.com/freaxnx01/bridge/issues/411). Status: approved 2026-12-01.

## Intent

The cockpit is meant to be the single entry point, on PC and on the phone. On the
phone, the link in a push message, the morning report or a Telegram message *is* the
entry point. Today no such link can exist: `web/src/App.svelte` keeps the active area
in component state (`let area = $state('inbox')`) and the header switches it with
`<button onclick>`. Every visit lands on the Inbox, and Back/Forward and bookmarks do
nothing useful.

## Goals

- Each area has a URL: `#inbox`, `#pipeline`, `#dispatcher`, `#arch`.
- One issue's detail has a URL: `#inbox/<owner>/<repo>/<n>`.
- Header entries are real links (middle-click, long-press, copy link).
- Back/Forward move between views without a reload.

## Non-goals

- Server-side routes. The SPA stays a single page served at `/`.
- A router dependency. No new npm package.
- Changing how the repo filter is stored. **Note:** the issue says the filter lives
  only in `localStorage`. That is out of date: `initRepoFilter`
  (`web/src/lib/stores/repoFilter.js`) already syncs it to the query string
  (`?forge=&owner=&repo=`), and the URL wins over storage. The hash router must
  coexist with that query string, not replace it.

## Anti-goals

- A deep link to a detail must not cause a forge call the detail endpoint would not
  already make. The endpoint's rules stay the only gate.
- Changing the hash must never drop the filter's query string.

## Approaches considered

1. **Hash routing in a small pure module (chosen).** `route.js` parses `location.hash`
   into a route; `App.svelte` follows `hashchange`. No dependency, works with the
   static file server, testable without rendering.
2. **A router library** (e.g. `svelte-spa-router`). Rejected: a new dependency for
   four views and one parameterised route, and the issue rules it out.
3. **View in the query string** (`?view=pipeline`). Rejected: the query string
   already belongs to the repo filter, and changing it needs `pushState` plumbing
   that `hashchange` gives for free.

## Design

### Routes

| Hash | Route |
|---|---|
| `#inbox`, `''`, `#`, anything unknown | `{ view: 'inbox' }` |
| `#pipeline` | `{ view: 'pipeline' }` |
| `#dispatcher` | `{ view: 'dispatcher' }` |
| `#arch` | `{ view: 'arch' }` |
| `#inbox/<owner>/<repo>/<n>` (n a positive integer) | `{ view: 'inbox', detail: { repo: '<owner>/<repo>', number: n } }` |

A detail hash with the wrong shape (missing segment, extra segment, `n` not a
positive integer) is an unknown hash, so it shows the Inbox without a detail. Owner
and repo segments are `decodeURIComponent`-decoded. The detail route is GitHub-only
in practice, because only wired GitHub repos are inbox candidates. Building a detail
hash encodes each segment.

### `web/src/lib/route.js` (new, pure)

- `parseHash(hash) → route`, per the table above.
- `detailHash(repo, number) → '#inbox/<owner>/<repo>/<n>'`.

### `App.svelte`

- `route` is state seeded from `parseHash(location.hash)`; `area` derives from
  `route.view`.
- A `hashchange` listener (via `<svelte:window onhashchange>`) re-parses.
- No `replaceState` normalisation of unknown hashes. The page just shows the Inbox,
  so the query string is never touched.
- Passes `route.detail` to `<Inbox detail={…} />`.

### `Header.svelte`

- Inbox, Pipeline, Dispatcher and Arch become `<a class="nav" href="#…">`, keeping
  `aria-current="page"` and `class:active`. The `onnavigate` prop goes away.
- The disabled placeholders (Repos, Issues&PRs, …) stay `<button disabled>`.
- `app.css`: `.nav` links get the button box (padding, border, radius, no underline,
  inherited colour), so the header looks unchanged.

### `Inbox.svelte` and the detail

- The local `selected` state goes away. Inbox gets a `detail` prop
  (`{repo, number} | null`) from the route.
- Opening a card, a merge card or a waiting line sets
  `location.hash = detailHash(card.repo, card.number)`.
- Closing (Esc or the ← button) sets `location.hash = '#inbox'`. That pushes a
  history entry, so Back after closing reopens the detail. This was decided on
  2026-12-01, matching the issue's "returns to `#inbox`".
- `IssueDetail` keeps its props (`repo`, `number`, `onclose`) and its load effect.
  When the load fails with **status 404**, it shows the one-line note
  `Not in the inbox.` instead of `Could not load issue.` Any other failure keeps the
  existing message.

### API status on failures

`api.get` throws `Error("<path>: <status> <text>")` without a status field. It gains
`err.status = res.status`, so `IssueDetail` can tell 404 from 502. The message
format stays, since `inboxError` shows it.

### "No extra forge call"

The client does not check candidacy itself. The endpoint's `candidateIssue`
(`internal/cockpit/collector.go`) already answers 404 for a non-candidate or unknown
repo before any forge read. A client-side check against `$inbox` would also be
wrong: candidates whose next action is `ActionNone` are not in the payload, but the
endpoint serves them.

## UI sketch

```text
◆ bridge cockpit  [Inbox 3] Pipeline  Dispatcher  (Repos) (Issues&PRs) … Arch   🔑
                   ^^^^^^ <a href="#inbox" aria-current="page">

#inbox/o/r/12, issue not a candidate:
┌ ← o/r#12 ─────────────────────────────┐
│ Not in the inbox.                      │
└────────────────────────────────────────┘
```

```mermaid
flowchart LR
  H[location.hash] -->|parseHash| R{route}
  R -->|view=inbox| I[Inbox]
  R -->|view=inbox + detail| D[Inbox + IssueDetail]
  R -->|pipeline / dispatcher / arch| V[that view]
  D -->|GET /api/inbox/o/r/n 404| N["Not in the inbox."]
  D -->|Esc / ←| H2["hash = #inbox"]
  C[card click] --> H3["hash = #inbox/o/r/n"]
```

## Testing

- `route.test.js`: every row of the table, unknown hashes, malformed detail hashes,
  encoding round-trip.
- `App.test.js`: direct load of `#pipeline`, `#dispatcher`, `#arch`, `''`, `#` and
  `#bogus`; header entries are links with `href` and `aria-current`; a `hashchange`
  switches the view; `?repo=…#pipeline` keeps the filter. Existing tests that click
  header *buttons* change to links on purpose (spec change). Reset
  `window.location.hash` in `beforeEach`, because jsdom keeps it across tests.
- `Inbox.test.js` / `IssueDetail.test.js`: a card click sets the hash; the `detail`
  prop opens the panel; Esc and ← set `#inbox`; a 404 shows `Not in the inbox.`; a
  502 shows `Could not load issue.`
- CI: `npm test -- --run` and `vite build` (the `web.yml` workflow).

## Docs

`docs/cockpit.md` gets a "URLs" section with the table above, and notes that the
repo filter's query string combines with any hash.

## Left to the builder

- Whether the `hashchange` listener lives in `App.svelte` or in a tiny store. Prefer
  the simplest option that tests cleanly.
- Exact CSS for `a.nav`.
