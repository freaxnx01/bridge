import { describe, it, expect } from 'vitest'
import { parseHash, detailHash } from './route.js'

describe('parseHash', () => {
  it.each([
    ['', 'inbox'], ['#', 'inbox'], ['#inbox', 'inbox'], ['#pipeline', 'pipeline'],
    ['#dispatcher', 'dispatcher'], ['#stats', 'stats'], ['#arch', 'arch'], ['#milestones', 'milestones'], ['#bogus', 'inbox'], ['#Pipeline', 'inbox'],
  ])('maps %j to the %s view without a detail', (hash, view) => {
    expect(parseHash(hash)).toEqual({ view, detail: null })
  })

  it('maps the detail route to the inbox with that issue', () => {
    expect(parseHash('#inbox/freaxnx01/bridge/412')).toEqual({
      view: 'inbox', detail: { repo: 'freaxnx01/bridge', number: 412 },
    })
  })

  it.each(['#inbox/o/r', '#inbox/o/r/0', '#inbox/o/r/-1', '#inbox/o/r/x', '#inbox/o/r/1/extra', '#inbox//r/1', '#pipeline/o/r/1'])(
    'treats the malformed detail hash %j as the plain inbox', (hash) => {
      expect(parseHash(hash)).toEqual({ view: 'inbox', detail: null })
    })

  // A hash is untrusted input: an escaped separator or a `..` must not survive
  // the split and reach the detail endpoint's path.
  it.each(['#inbox/o/..%2F..%2Fpipeline%3F/1', '#inbox/..%2F..%2Fpipeline/r/1', '#inbox/o/../1', '#inbox/../r/1'])(
    'rejects the path-smuggling detail hash %j', (hash) => {
      expect(parseHash(hash)).toEqual({ view: 'inbox', detail: null })
    })
})

describe('detailHash', () => {
  it('builds the detail hash', () => {
    expect(detailHash('freaxnx01/bridge', 412)).toBe('#inbox/freaxnx01/bridge/412')
  })

  it('round-trips segments with URL-special characters', () => {
    const repo = 'my org/a#b'
    expect(parseHash(detailHash(repo, 7))).toEqual({ view: 'inbox', detail: { repo, number: 7 } })
  })

  it('leaves a repo without a slash ownerless instead of cutting its name', () => {
    expect(detailHash('bridge', 5)).toBe('#inbox//bridge/5')
    expect(parseHash(detailHash('bridge', 5))).toEqual({ view: 'inbox', detail: null })
  })
})
