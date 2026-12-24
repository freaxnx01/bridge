import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, within, waitFor } from '@testing-library/svelte'
import { tick } from 'svelte'

vi.mock('../lib/stores/sse.js', () => ({
  sseEvent: { subscribe: (fn) => { fn(null); return () => {} } },
}))
const authedGet = vi.fn()
const authedPost = vi.fn()
const ensureToken = vi.fn()
vi.mock('../lib/auth.js', () => ({
  ensureToken: (...a) => ensureToken(...a),
  authedGet: (...a) => authedGet(...a),
  authedPost: (...a) => authedPost(...a),
}))

import { repos } from '../lib/stores/repos.js'
import { clearFilter, setForge } from '../lib/stores/repoFilter.js'
import Milestones from './Milestones.svelte'

const v1 = { number: 1, title: 'v1', state: 'open', due_on: '2026-12-31T00:00:00Z', open_issues: 5, closed_issues: 12 }
const backlog = { number: 6, title: 'Backlog', state: 'open', open_issues: 43, closed_issues: 8 }
const old = { number: 9, title: 'old', state: 'closed', open_issues: 2, closed_issues: 20 }
const listed = (...milestones) => ({ milestones })

// Each test records its own calls instead of resetting the shared mocks in a
// beforeEach: clearing mock state there makes vitest report a rejection the
// component does catch as an unhandled one.
let gets
let posts
beforeEach(() => {
  gets = []
  posts = []
  clearFilter()
  repos.set([
    { forge: 'github', owner: 'o', name: 'a' },
    { forge: 'forgejo', owner: 'o', name: 'a' },
    { forge: 'github', owner: 'o', name: 'b' },
    { forge: 'ado', owner: 'o', name: 'c' },
  ])
  ensureToken.mockImplementation(async () => 'tok')
  lists(() => listed(v1, backlog, old))
  closes(() => ({ moved: [10, 11, 12, 13, 14], target: 'Backlog', closed: true }))
})

function lists(answer) {
  authedGet.mockImplementation(async (...args) => {
    gets.push(args)
    return answer(...args)
  })
}

function closes(answer) {
  authedPost.mockImplementation(async (...args) => {
    posts.push(args)
    return answer(...args)
  })
}

const failure = (status, message) => Object.assign(new Error(message), { status })

const repoSelect = () => screen.getByLabelText('Repo')
const repoOptions = () =>
  Array.from(repoSelect().querySelectorAll('option'))
    .filter((option) => option.value !== '')
    .map((option) => option.textContent.trim())

async function pick(label) {
  const option = Array.from(repoSelect().querySelectorAll('option')).find((o) => o.textContent.trim() === label)
  await fireEvent.change(repoSelect(), { target: { value: option.value } })
}

async function pickAndList(label = 'forgejo · o/a') {
  await pick(label)
  await screen.findByText('v1')
}

const row = (title) => screen.getByText(title).closest('tr')

async function closeV1(button = 'Close ▶') {
  await fireEvent.click(within(row('v1')).getByRole('button', { name: 'Close…' }))
  await fireEvent.click(screen.getByRole('button', { name: button }))
}

describe('Milestones', () => {
  it('asks for a repo before reading anything', () => {
    render(Milestones)
    expect(screen.getByText('Pick a repo to see its milestones.')).toBeTruthy()
    expect(gets).toEqual([])
  })

  it('offers the GitHub and Forgejo repos only', () => {
    render(Milestones)
    expect(repoOptions()).toEqual(['github · o/a', 'forgejo · o/a', 'github · o/b'])
  })

  it('offers only the repos the filter lets through', async () => {
    render(Milestones)
    setForge('forgejo')
    await tick()
    expect(repoOptions()).toEqual(['forgejo · o/a'])
  })

  it('drops the picked repo when the filter hides it', async () => {
    render(Milestones)
    await pickAndList('github · o/a')
    setForge('forgejo')
    await tick()
    expect(screen.queryByText('v1')).toBeNull()
    expect(screen.getByText('Pick a repo to see its milestones.')).toBeTruthy()
  })

  it('lists the picked repo’s milestones with due date and counts', async () => {
    render(Milestones)
    await pickAndList()
    expect(gets).toEqual([['/api/milestones?forge=forgejo&repo=o%2Fa', 'tok']])
    expect(within(row('v1')).getByText('2026-12-31')).toBeTruthy()
    expect(within(row('v1')).getByText('5')).toBeTruthy()
    expect(within(row('v1')).getByText('12')).toBeTruthy()
    expect(within(row('Backlog')).getByText('–')).toBeTruthy()
    expect(within(row('old')).getByText('closed')).toBeTruthy()
    expect(within(row('old')).getByRole('button', { name: 'Move open issues…' })).toBeTruthy()
  })

  it('says so when the repo has no open milestones', async () => {
    lists(() => listed())
    render(Milestones)
    await pick('forgejo · o/a')
    expect(await screen.findByText('No open milestones.')).toBeTruthy()
  })

  it('closes after the confirmation, reports the move and reloads', async () => {
    render(Milestones)
    await pickAndList()
    await closeV1()
    expect(posts).toEqual([['/api/milestones/close', { forge: 'forgejo', repo: 'o/a', milestone: 1, target: 6 }, 'tok']])
    expect(await screen.findByText(/Moved 5 issues to Backlog · v1 is closed/)).toBeTruthy()
    await waitFor(() => expect(gets).toHaveLength(2))
    expect(gets[1]).toEqual(['/api/milestones?forge=forgejo&repo=o%2Fa', 'tok'])
    expect(screen.getByText(/Moved 5 issues to Backlog/)).toBeTruthy()
  })

  it('reports a close that moved nothing', async () => {
    closes(() => ({ moved: [], target: '', closed: true }))
    render(Milestones)
    await pickAndList()
    await closeV1()
    const result = await screen.findByText(/v1 is closed/)
    expect(result.textContent).not.toMatch(/Moved/)
  })

  it('reports a single moved issue in the singular', async () => {
    closes(() => ({ moved: [10], target: 'Backlog', closed: true }))
    render(Milestones)
    await pickAndList()
    await closeV1()
    expect(await screen.findByText(/Moved 1 issue to Backlog · v1 is closed/)).toBeTruthy()
  })

  it('sends no target when nothing has to move', async () => {
    lists(() => listed({ ...v1, open_issues: 0 }, backlog))
    closes(() => ({ moved: [], target: '', closed: true }))
    render(Milestones)
    await pickAndList()
    await closeV1()
    expect(posts).toEqual([['/api/milestones/close', { forge: 'forgejo', repo: 'o/a', milestone: 1 }, 'tok']])
  })

  it('cancelling the dialog posts nothing', async () => {
    render(Milestones)
    await pickAndList()
    await fireEvent.click(within(row('v1')).getByRole('button', { name: 'Close…' }))
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(posts).toEqual([])
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows a failed close as an alert and reloads', async () => {
    closes(() => { throw failure(502, 'moved 2 issues, then #12 failed') })
    render(Milestones)
    await pickAndList()
    await closeV1()
    expect((await screen.findByRole('alert')).textContent).toMatch(/moved 2 issues, then #12 failed/)
    await waitFor(() => expect(gets).toHaveLength(2))
    expect(screen.getByRole('alert').textContent).toMatch(/#12 failed/)
  })

  it.each([
    [401, 'Token rejected'],
    [403, 'Blocked: wrong origin'],
  ])('names a %s refusal and does not reload', async (status, shown) => {
    closes(() => { throw failure(status, 'nope') })
    render(Milestones)
    await pickAndList()
    await closeV1()
    expect((await screen.findByRole('alert')).textContent).toMatch(shown)
    expect(gets).toHaveLength(1)
  })

  it('disables the buttons and the repo pick while a close runs', async () => {
    let finish
    closes(() => new Promise((resolve) => { finish = resolve }))
    render(Milestones)
    await pickAndList()
    await closeV1()
    await waitFor(() => expect(posts).toHaveLength(1))
    expect(repoSelect().disabled).toBe(true)
    for (const button of within(screen.getByRole('table')).getAllByRole('button')) expect(button.disabled).toBe(true)
    finish({ moved: [], target: '', closed: true })
    await waitFor(() => expect(repoSelect().disabled).toBe(false))
  })

  it('shows only the repo picked last when an earlier answer arrives late', async () => {
    let answerA
    lists((path) => (path.includes('o%2Fa')
      ? new Promise((resolve) => { answerA = resolve })
      : listed({ ...v1, title: 'b1' })))
    render(Milestones)
    await pick('forgejo · o/a')
    await pick('github · o/b')
    expect(await screen.findByText('b1')).toBeTruthy()
    answerA(listed({ ...v1, title: 'a1' }))
    await tick()
    await tick()
    expect(screen.queryByText('a1')).toBeNull()
    expect(screen.getByText('b1')).toBeTruthy()
  })

  it('clears the result line when another repo is picked', async () => {
    render(Milestones)
    await pickAndList()
    await closeV1()
    await screen.findByText(/Moved 5 issues/)
    await pick('github · o/b')
    expect(screen.queryByText(/Moved 5 issues/)).toBeNull()
  })

  it('makes no request when the token prompt is declined', async () => {
    ensureToken.mockImplementation(async () => null)
    render(Milestones)
    await pick('forgejo · o/a')
    expect(await screen.findByText('An API token is needed to read milestones.')).toBeTruthy()
    expect(gets).toEqual([])
    expect(repoSelect().value).toBe('')
  })

  it('shows a failed load and lets the same repo be picked again', async () => {
    lists(() => { throw failure(502, 'forge call failed') })
    render(Milestones)
    await pick('forgejo · o/a')
    expect((await screen.findByRole('alert')).textContent).toMatch(/forge call failed/)
    expect(repoSelect().value).toBe('')
    lists(() => listed(v1))
    await pickAndList()
    expect(gets).toHaveLength(2)
  })
})
