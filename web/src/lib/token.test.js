import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { getToken, setToken, clearToken, onTokenSaved } from './token.js'

describe('token store', () => {
  beforeEach(() => {
    localStorage.clear()
  })
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('round-trips the token and clears it', () => {
    expect(getToken()).toBeNull()
    setToken('tok')
    expect(getToken()).toBe('tok')
    clearToken()
    expect(getToken()).toBeNull()
  })

  it('calls every listener with the saved token', () => {
    const first = vi.fn()
    const second = vi.fn()
    const offFirst = onTokenSaved(first)
    const offSecond = onTokenSaved(second)

    setToken('tok')

    expect(first).toHaveBeenCalledWith('tok')
    expect(second).toHaveBeenCalledWith('tok')
    offFirst()
    offSecond()
  })

  it('stops calling a listener once it has unsubscribed', () => {
    const listener = vi.fn()
    const off = onTokenSaved(listener)

    off()
    setToken('tok')

    expect(listener).not.toHaveBeenCalled()
  })

  // The reason the notification sits outside the try in setToken: a browser
  // that refuses storage must still let the refused reads retry.
  it('notifies listeners even when storage refuses the write', () => {
    const listener = vi.fn()
    const off = onTokenSaved(listener)
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied')
    })

    setToken('tok')

    expect(listener).toHaveBeenCalledWith('tok')
    off()
  })

  it('reads back no token when storage refuses the read', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })

    expect(getToken()).toBeNull()
  })
})
