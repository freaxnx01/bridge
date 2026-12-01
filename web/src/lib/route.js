// The cockpit is one page, so a view is addressed by the URL hash:
// `#inbox`, `#pipeline`, `#dispatcher`, `#arch`, and `#inbox/<owner>/<repo>/<n>`
// for one issue's detail. Anything else is the Inbox — a link from a report or
// a notification must never land on an error page.

const views = ['inbox', 'pipeline', 'dispatcher', 'arch']

const inbox = () => ({ view: 'inbox', detail: null })

// parseHash maps a `location.hash` to `{ view, detail }`.
export function parseHash(hash) {
  const path = (hash ?? '').replace(/^#/, '')
  if (views.includes(path)) return { view: path, detail: null }

  const segments = path.split('/')
  if (segments.length !== 4 || segments[0] !== 'inbox') return inbox()
  const [, owner, name, number] = segments.map(decode)
  if (!owner || !name || !/^[1-9]\d*$/.test(number)) return inbox()
  return { view: 'inbox', detail: { repo: `${owner}/${name}`, number: Number(number) } }
}

// detailHash is the hash that opens `repo`'s issue `number`. An owner may
// contain slashes (ADO projects), so the repo splits at its last one — the
// same rule as repoFilter's ownerOf.
export function detailHash(repo, number) {
  const cut = repo.lastIndexOf('/')
  const owner = repo.slice(0, cut)
  const name = repo.slice(cut + 1)
  return `#inbox/${encodeURIComponent(owner)}/${encodeURIComponent(name)}/${number}`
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
