import { writable } from 'svelte/store'
import { authedGet } from '../auth.js'
import { getToken } from '../token.js'
import { sseEvent } from './sse.js'

export const overview = writable(null)
export const overviewError = writable(null)

// loadOverview reads the token-guarded overview with the stored bearer token.
// It runs on every SSE tick, so it never asks for a token itself: without one
// it skips the read, and a rejected one is cleared (authedGet reopens the
// dialog once), so the next tick skips too instead of prompting again.
export async function loadOverview() {
  const token = getToken()
  if (!token) return
  try {
    overview.set(await authedGet('/api/overview', token))
    overviewError.set(null)
  } catch (err) {
    overviewError.set(err.message)
  }
}

sseEvent.subscribe(ev => {
  if (ev?.type === 'overview-updated') loadOverview()
})
