import { writable } from 'svelte/store'
import { authedRead } from '../auth.js'
import { onTokenSaved } from '../token.js'
import { sseEvent } from './sse.js'

export const inbox = writable(null)
export const inboxError = writable(null)

export async function loadInbox() {
  try {
    inbox.set(await authedRead('/api/inbox'))
    inboxError.set(null)
  } catch (err) {
    inboxError.set(err.message)
  }
}

// loadIssueDetail reads one issue's run history live. repo is "owner/name".
export function loadIssueDetail(repo, number) {
  return authedRead(`/api/inbox/${detailPath(repo)}/${number}`)
}

// detailPath escapes the repo into the endpoint's `{owner}/{name}` pair, so a
// part carrying a `/`, `?` or `#` names a repo instead of rewriting the
// request path — the repo can reach here from the URL hash. Escaping leaves a
// `..` part intact, which is why parseHash rejects one at the boundary.
function detailPath(repo) {
  const cut = repo.lastIndexOf('/')
  const owner = cut < 0 ? '' : repo.slice(0, cut)
  return `${encodeURIComponent(owner)}/${encodeURIComponent(repo.slice(cut + 1))}`
}

sseEvent.subscribe((ev) => {
  if (ev?.type === 'inbox-updated') loadInbox()
})

// A saved token fills the page at once: the reads before it were refused, and
// the poll below is a minute away.
onTokenSaved(loadInbox)

// INBOX_POLL_SECONDS is the fallback for a missed SSE event. It is fixed
// rather than derived from the board's intervals: the inbox has no per-source
// freshness to keep honest, so a minute is enough.
const INBOX_POLL_SECONDS = 60

// startInboxPolling re-fetches the inbox every minute. Returns the stop function.
export function startInboxPolling() {
  let timer = null
  let stopped = false
  const tick = async () => {
    await loadInbox()
    if (!stopped) timer = setTimeout(tick, INBOX_POLL_SECONDS * 1000)
  }
  timer = setTimeout(tick, INBOX_POLL_SECONDS * 1000)
  return () => {
    stopped = true
    clearTimeout(timer)
  }
}
