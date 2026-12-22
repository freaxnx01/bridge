import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte'
import { setToken } from '../lib/token.js'
import Stats from './Stats.svelte'

vi.mock('../lib/stores/usage.js', () => ({ loadUsage: vi.fn() }))
import { loadUsage } from '../lib/stores/usage.js'

const report = (total, extra = {}) => ({
  from: '2026-12-13T18:00:00Z', to: '2026-12-20T18:00:00Z', totalUsd: total,
  bySource: [{ key: 'interactive', usd: total, share: 1 }], byProject: [], byModel: [],
  byAgent: [], byTokenClass: [], context: { threshold: 200000, turns: 0, heavyTurns: 0, heavyUsd: 0 },
  days: [], topSessions: [], projection: null, ...extra,
})

describe('Stats', () => {
  // Braces matter: mockReset returns the mock, and a function returned from
  // beforeEach is registered as a teardown callback — Vitest would then call
  // the mock itself after the test, rejecting with nobody listening.
  beforeEach(() => {
    loadUsage.mockReset()
  })

  it('labels figures as this host only and API-equivalent', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(612), previous: report(1050) })
    render(Stats)
    expect(await screen.findByText(/this host only/i)).toBeTruthy()
    expect(screen.getByText(/API-equivalent/i)).toBeTruthy()
  })

  it('shows the reset banner when no reset is configured', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: false, warnings: [], current: report(1), previous: report(2) })
    render(Stats)
    expect(await screen.findByText(/usage\.weekly_reset/)).toBeTruthy()
  })

  it('lists a warning the server sent', async () => {
    loadUsage.mockResolvedValue({
      thisHostOnly: true, resetConfigured: false, warnings: ['usage.weekly_reset "Someday": unknown weekday'],
      current: report(1), previous: report(2),
    })
    render(Stats)
    expect(await screen.findByText(/unknown weekday/)).toBeTruthy()
  })

  it('shows the warning when the projection reaches the budget before reset', async () => {
    const projection = { elapsedHours: 60, remainingHours: 108, paceUsdPerDay: 160, projectedUsd: 1120, previousUsd: 1050, budgetUsd: 900, reachesBudgetAt: '2026-12-19T13:00:00Z', warning: true }
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(612, { projection }), previous: report(1050) })
    render(Stats)
    expect(await screen.findByRole('alert')).toBeTruthy()
  })

  it('switches to the previous window', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(612), previous: report(1050) })
    render(Stats)
    await fireEvent.click(await screen.findByRole('button', { name: /previous window/i }))
    // The previous window's total replaces the current one everywhere, rather
    // than being shown next to it.
    expect(screen.getAllByText(/1,?050/).length).toBeGreaterThan(0)
    expect(screen.queryByText(/612/)).toBeNull()
  })

  it('shows an error with a retry button', async () => {
    loadUsage.mockRejectedValue(new Error('/api/usage/weekly: 502'))
    render(Stats)
    expect(await screen.findByRole('button', { name: /retry/i })).toBeTruthy()
  })
})

describe('Stats, token saved', () => {
  beforeEach(() => {
    localStorage.clear()
    loadUsage.mockReset()
  })
  afterEach(() => localStorage.clear())

  it('reloads when a token is saved', async () => {
    loadUsage.mockResolvedValue({ thisHostOnly: true, resetConfigured: true, warnings: [], current: report(1), previous: report(2) })
    render(Stats)
    await waitFor(() => expect(loadUsage).toHaveBeenCalledTimes(1))
    setToken('tok')
    await waitFor(() => expect(loadUsage).toHaveBeenCalledTimes(2))
  })
})
