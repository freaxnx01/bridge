import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/svelte'
import { tick } from 'svelte'
import { writable } from 'svelte/store'
import { repoFilter, clearFilter } from './lib/stores/repoFilter.js'

// jsdom has no EventSource, which the real SSE store builds on import.
vi.mock('./lib/stores/sse.js', () => ({
  sseEvent: { subscribe: (fn) => { fn(null); return () => {} } },
}))

vi.mock('./lib/stores/pipeline.js', async () => {
  const { writable } = await import('svelte/store')
  return {
    pipeline: writable(null),
    pipelineError: writable(null),
    loadPipeline: vi.fn(),
    startPipelinePolling: vi.fn(() => () => {}),
    refreshPipeline: vi.fn(),
  }
})

// Without this mock, importing the real store builds an EventSource, which
// jsdom does not provide.
const inbox = writable(null)
vi.mock('./lib/stores/inbox.js', () => ({
  inbox,
  inboxError: writable(null),
  loadInbox: vi.fn(),
  startInboxPolling: vi.fn(() => () => {}),
  loadIssueDetail: vi.fn(async (repo, number) => ({ issue: { repo, number, title: 't', labels: [] }, runs: [] })),
}))

// The real initRepoFilter would re-seed the store from the URL on mount and
// overwrite the filter a test set up.
vi.mock('./lib/stores/repoFilter.js', async (importOriginal) => ({
  ...(await importOriginal()),
  initRepoFilter: vi.fn(() => () => {}),
}))

vi.mock('./lib/stores/repos.js', async () => {
  const { writable } = await import('svelte/store')
  return { repos: writable([]), loadRepos: vi.fn() }
})

const card = (number, repo = 'o/r') => ({
  forge: 'github', repo, number, title: 't', url: 'u', kind: 'human', reason: 'bug', since: '2026-11-11T10:00:00Z',
})

// go is a Back/Forward step or a followed link: jsdom fires no hashchange of
// its own, so the test does.
async function go(hash) {
  window.location.hash = hash
  window.dispatchEvent(new HashChangeEvent('hashchange'))
  await tick()
}

describe('App', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // A loaded, empty payload: the Inbox shows "Nothing needs you." only once
    // it has read one, and these routing tests use that line as the marker
    // that the Inbox view is on screen.
    inbox.set({ cards: [], waiting: [], parked: [] })
    clearFilter()
    window.location.hash = ''
  })

  afterEach(() => {
    window.history.replaceState(null, '', '/')
  })

  it('lands on the Inbox view', async () => {
    const { default: App } = await import('./App.svelte')
    render(App)
    expect(screen.getByText('Nothing needs you.')).toBeTruthy()
    expect(screen.queryByText(/RUNNING NOW/)).toBeNull()
  })

  it('reaches the Pipeline view via the nav', async () => {
    const { default: App } = await import('./App.svelte')
    render(App)
    await go('#pipeline')
    expect(screen.getByText(/RUNNING NOW/)).toBeTruthy()
  })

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

  // That the filter query and the hash coexist is initRepoFilter's doing, and
  // this suite stubs it out; repoFilter.test.js covers the rewrite itself.
  // What is App's own is that routing never touches the query.
  it('never rewrites the query string while the hash picks a view', async () => {
    window.history.replaceState(null, '', '/?repo=github:o/r#pipeline')
    const { default: App } = await import('./App.svelte')
    render(App)
    expect(screen.getByText(/RUNNING NOW/)).toBeTruthy()
    expect(window.location.search).toBe('?repo=github:o/r')

    await go('#inbox')
    expect(window.location.search).toBe('?repo=github:o/r')
  })

  it('shows the inbox card count in the header', async () => {
    inbox.set({ cards: [card(1), card(2)], waiting: [], parked: [] })
    const { default: App } = await import('./App.svelte')
    render(App)
    expect(document.querySelector('.badge').textContent).toBe('2')
  })

  it('counts only the cards matching the repo filter in the header badge', async () => {
    inbox.set({ cards: [card(1), card(2, 'p/b')], waiting: [], parked: [] })
    repoFilter.set({ forge: '', owner: '', repos: ['github:o/r'] })
    const { default: App } = await import('./App.svelte')
    render(App)
    expect(document.querySelector('.badge').textContent).toBe('1')
  })

  it('drops the repo filter bar on the Architecture tab, where it filters nothing', async () => {
    const { default: App } = await import('./App.svelte')
    render(App)
    expect(screen.getByRole('button', { name: 'All repos ▾' })).toBeTruthy()

    await go('#pipeline')
    expect(screen.getByRole('button', { name: 'All repos ▾' })).toBeTruthy()

    await go('#arch')
    expect(screen.queryByRole('button', { name: 'All repos ▾' })).toBeNull()
  })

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

  it('returns to #inbox when a detail opened from a card is closed', async () => {
    inbox.set({ cards: [card(1)], waiting: [], parked: [] })
    const { default: App } = await import('./App.svelte')
    render(App)
    await fireEvent.click(screen.getByRole('button', { name: /r#1/ }))
    await go(window.location.hash)
    await screen.findByRole('dialog', { name: 'r#1' })

    await fireEvent.keyDown(window, { key: 'Escape' })
    expect(window.location.hash).toBe('#inbox')
  })

  it('returns to #inbox, not the previous detail, after switching cards', async () => {
    inbox.set({ cards: [card(1), card(2)], waiting: [], parked: [] })
    const { default: App } = await import('./App.svelte')
    render(App)
    await fireEvent.click(screen.getByRole('button', { name: /r#1/ }))
    await go(window.location.hash)
    await fireEvent.click(screen.getByRole('button', { name: /r#2/ }))
    await go(window.location.hash)
    await screen.findByRole('dialog', { name: 'r#2' })

    await fireEvent.keyDown(window, { key: 'Escape' })
    expect(window.location.hash).toBe('#inbox')
  })

  it('returns to #inbox when a detail reached by deep link is closed', async () => {
    window.location.hash = '#inbox/o/r/1'
    const { default: App } = await import('./App.svelte')
    render(App)
    await screen.findByRole('dialog')

    await fireEvent.keyDown(window, { key: 'Escape' })
    expect(window.location.hash).toBe('#inbox')
  })

  it('makes no detail request for a malformed detail hash', async () => {
    const { loadIssueDetail } = await import('./lib/stores/inbox.js')
    window.location.hash = '#inbox/o/r/x'
    const { default: App } = await import('./App.svelte')
    render(App)
    expect(loadIssueDetail).not.toHaveBeenCalled()
  })

  it('keeps the Architecture section reachable via the nav with the inlined SVG', async () => {
    const { default: App } = await import('./App.svelte')
    render(App)
    await go('#arch')

    const heading = screen.getByRole('heading', { name: 'Architecture' })
    expect(heading.closest('section').querySelector('svg')).not.toBeNull()
  })
})

describe('App — Dispatcher area', () => {
  beforeEach(() => {
    globalThis.fetch = vi.fn(async () => ({ ok: true, json: async () => ({ summary: [], ticks: [] }) }))
    window.location.hash = ''
  })

  it('reaches the Dispatcher view via the nav', async () => {
    const { default: App } = await import('./App.svelte')
    render(App)
    await go('#dispatcher')
    expect(await screen.findByText('No dispatch ticks recorded yet.')).toBeTruthy()
  })
})

describe('App — Milestones area', () => {
  beforeEach(() => {
    window.location.hash = ''
  })

  it('shows the Milestones area with its nav link marked current and the repo filter bar', async () => {
    const { default: App } = await import('./App.svelte')
    render(App)
    await go('#milestones')
    expect(screen.getByText('Pick a repo to see its milestones.')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Milestones' }).getAttribute('aria-current')).toBe('page')
    expect(screen.getByRole('button', { name: 'All repos ▾' })).toBeTruthy()
  })
})
