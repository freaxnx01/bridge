import { render, screen } from '@testing-library/svelte'
import { describe, it, expect } from 'vitest'

import Header from './Header.svelte'

describe('Header scope indicator', () => {
  it('shows the hidden count with the patterns as tooltip', () => {
    render(Header, {
      area: 'inbox',
      scopeHidden: 12,
      scope: { exclude: ['github:freaxnx01/*'], include: ['github:freaxnx01/bridge'] },
    })
    const signal = screen.getByText('12 repos hidden by scope')
    expect(signal.getAttribute('title')).toContain('exclude: github:freaxnx01/*')
    expect(signal.getAttribute('title')).toContain('include: github:freaxnx01/bridge')
  })

  it('uses the singular for one repo', () => {
    render(Header, { area: 'inbox', scopeHidden: 1, scope: { exclude: ['github:x/*'], include: [] } })
    expect(screen.getByText('1 repo hidden by scope')).toBeTruthy()
  })

  it('shows nothing without hidden repos', () => {
    render(Header, { area: 'inbox' })
    expect(screen.queryByText(/hidden by scope/)).toBeNull()
  })

  it('names only the patterns it has', () => {
    render(Header, { area: 'inbox', scopeHidden: 2, scope: { exclude: ['github:x/*'], include: [] } })
    const title = screen.getByText('2 repos hidden by scope').getAttribute('title')
    expect(title).toContain('exclude: github:x/*')
    expect(title).not.toContain('include:')
  })
})
