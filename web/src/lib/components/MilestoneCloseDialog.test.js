import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/svelte'
import MilestoneCloseDialog from './MilestoneCloseDialog.svelte'

const v1 = { number: 1, title: 'v1', state: 'open', due_on: '2026-12-31T00:00:00Z', open_issues: 5, closed_issues: 3 }
const backlog = { number: 6, title: 'Backlog', state: 'open', open_issues: 43, closed_issues: 8 }
const old = { number: 9, title: 'old', state: 'closed', open_issues: 2, closed_issues: 20 }
const v2 = { number: 7, title: 'v2', state: 'open', open_issues: 0, closed_issues: 0 }

const WARNING = /no longer filters this repo by milestone/

function open(milestone, milestones = [v1, backlog, old]) {
  const onconfirm = vi.fn()
  const oncancel = vi.fn()
  render(MilestoneCloseDialog, { milestone, milestones, onconfirm, oncancel })
  return { onconfirm, oncancel }
}

const targetOptions = () =>
  Array.from(screen.getByLabelText('Move open issues to').querySelectorAll('option'))
    .filter((option) => option.value !== '')
    .map((option) => option.textContent.trim())

describe('MilestoneCloseDialog', () => {
  it('offers only other open milestones, preselects the backlog and confirms with its number', async () => {
    const { onconfirm } = open(v1)
    expect(screen.getByRole('heading', { name: 'Close v1?' })).toBeTruthy()
    expect(targetOptions()).toEqual(['Backlog'])
    expect(screen.getByLabelText('Move open issues to').value).toBe('6')
    await fireEvent.click(screen.getByRole('button', { name: 'Close ▶' }))
    expect(onconfirm).toHaveBeenCalledWith(6)
  })

  it('preselects nothing without a backlog and enables Confirm once a target is picked', async () => {
    const { onconfirm } = open(v1, [v1, v2, old])
    const confirm = screen.getByRole('button', { name: 'Close ▶' })
    expect(confirm.disabled).toBe(true)
    await fireEvent.change(screen.getByLabelText('Move open issues to'), { target: { value: '7' } })
    expect(confirm.disabled).toBe(false)
    await fireEvent.click(confirm)
    expect(onconfirm).toHaveBeenCalledWith(7)
  })

  it('needs no target when nothing is open', async () => {
    const { onconfirm } = open({ ...v1, open_issues: 0 })
    expect(screen.queryByLabelText('Move open issues to')).toBeNull()
    expect(screen.getByText('It has no open issues.')).toBeTruthy()
    await fireEvent.click(screen.getByRole('button', { name: 'Close ▶' }))
    expect(onconfirm).toHaveBeenCalledWith(null)
  })

  it('says that the forge count includes pull requests, which stay', () => {
    open(v1)
    expect(
      screen.getByText('The forge counts 5 open items, pull requests included. Issues move; pull requests stay.'),
    ).toBeTruthy()
  })

  it('warns when the source is the only open milestone with a due date', () => {
    open(v1)
    expect(screen.getByText(WARNING)).toBeTruthy()
  })

  it('warns as well when the source holds no open issues', () => {
    open({ ...v1, open_issues: 0 })
    expect(screen.getByText(WARNING)).toBeTruthy()
  })

  it.each([
    ['another open milestone has a due date', v1, [v1, { ...backlog, due_on: '2027-01-31T00:00:00Z' }]],
    ['the source has no due date', { ...v1, due_on: undefined }, [{ ...v1, due_on: undefined }, backlog]],
    ['the source is closed', { ...old, due_on: '2026-09-30T00:00:00Z' }, [{ ...old, due_on: '2026-09-30T00:00:00Z' }, backlog]],
  ])('does not warn when %s', (_, milestone, milestones) => {
    open(milestone, milestones)
    expect(screen.queryByText(WARNING)).toBeNull()
  })

  it('still warns when only a closed milestone besides the source has a due date', () => {
    open(v1, [v1, backlog, { ...old, due_on: '2026-09-30T00:00:00Z' }])
    expect(screen.getByText(WARNING)).toBeTruthy()
  })

  it('words a closed source as a move', async () => {
    const { onconfirm } = open(old)
    expect(screen.getByRole('heading', { name: 'Move open issues out of old?' })).toBeTruthy()
    await fireEvent.click(screen.getByRole('button', { name: 'Move ▶' }))
    expect(onconfirm).toHaveBeenCalledWith(6)
  })

  it('cancels on Escape and on Cancel without confirming', async () => {
    const { onconfirm, oncancel } = open(v1)
    await fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(oncancel).toHaveBeenCalledTimes(2)
    expect(onconfirm).not.toHaveBeenCalled()
  })

  it('takes the focus when it opens', () => {
    open(v1)
    expect(document.activeElement).toBe(screen.getByRole('dialog'))
  })
})
