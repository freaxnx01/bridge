// The cockpit is one page, so a view is addressed by the URL hash:
// `#inbox`, `#pipeline`, `#milestones`, `#dispatcher`, `#stats`, `#arch`, and
// `#inbox/<owner>/<repo>/<n>` for one issue's detail. Anything else is the
// Inbox — a link from a report or a notification must never land on an error
// page.

const views = ['inbox', 'pipeline', 'milestones', 'dispatcher', 'stats', 'arch']

const inbox = () => ({ view: 'inbox', detail: null })

// parseHash maps a `location.hash` to `{ view, detail }`.
export function parseHash(hash) {
  const path = (hash ?? '').replace(/^#/, '')
  if (views.includes(path)) return { view: path, detail: null }

  const segments = path.split('/')
  if (segments.length !== 4 || segments[0] !== 'inbox') return inbox()
  const [, owner, name, number] = segments.map(decode)
  if (!isRepoPart(owner) || !isRepoPart(name) || !/^[1-9]\d*$/.test(number)) return inbox()
  return { view: 'inbox', detail: { repo: `${owner}/${name}`, number: Number(number) } }
}

// detailHash is the hash that opens `repo`'s issue `number`. The repo splits
// at its last slash — the same rule as repoFilter's ownerOf, guard included: a
// repo with no slash has no owner, and the hash then opens nothing rather than
// naming a wrong repo.
export function detailHash(repo, number) {
  const cut = repo.lastIndexOf('/')
  const owner = cut < 0 ? '' : repo.slice(0, cut)
  const name = repo.slice(cut + 1)
  return `#inbox/${encodeURIComponent(owner)}/${encodeURIComponent(name)}/${number}`
}

// isRepoPart validates one decoded part of the repo. A hash is untrusted —
// anyone can hand the operator a link — and both parts become path segments of
// the detail endpoint, so a part that smuggles a separator (`%2F`) or a `..`
// past the split is rejected: `#inbox/o/..%2F..%2Fpipeline/1` would otherwise
// address a different endpoint. No owner or name carries either.
function isRepoPart(part) {
  return Boolean(part) && !part.includes('/') && !part.includes('..')
}

// decode never throws: a hand-edited hash with a stray `%` is just an unknown
// hash, which the caller turns into the plain Inbox.
function decode(segment) {
  try {
    return decodeURIComponent(segment)
  } catch {
    return ''
  }
}
