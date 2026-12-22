import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { get } from 'svelte/store'

vi.mock('./sse.js', () => ({
  sseEvent: { subscribe: (fn) => { fn(null); return () => {} } },
}))

import { overview, overviewError, loadOverview } from './overview.js'
import { setToken } from '../token.js'
import { tokenPrompt } from './tokenPrompt.js'

describe('loadOverview', () => {
  beforeEach(() => {
    localStorage.clear()
    tokenPrompt.set(null)
    overview.set(null)
    overviewError.set(null)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  function answers(status, body) {
    const fetchMock = vi.fn(async () => ({
      ok: status < 400,
      status,
      statusText: 'status ' + status,
      json: async () => body,
    }))
    vi.stubGlobal('fetch', fetchMock)
    return fetchMock
  }

  it('sends the stored bearer token', async () => {
    setToken('tok')
    const fetchMock = answers(200, { Ranked: [] })
    await loadOverview()
    const [path, init] = fetchMock.mock.calls[0]
    expect(path).toBe('/api/overview')
    expect(init.headers.Authorization).toBe('Bearer tok')
    expect(get(overview)).toEqual({ Ranked: [] })
  })

  it('skips the fetch without a stored token and opens no dialog', async () => {
    const fetchMock = answers(200, {})
    await loadOverview()
    expect(fetchMock).not.toHaveBeenCalled()
    expect(get(tokenPrompt)).toBeNull()
  })

  it('a rejected token is cleared, so the next refetch does not ask again', async () => {
    setToken('stale')
    const fetchMock = answers(401, { error: 'unauthorized' })
    await loadOverview()
    expect(get(overviewError)).toBe('unauthorized')
    await loadOverview()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})
