const KEY = 'bridge.apiToken'

export function getToken() {
  try {
    return localStorage.getItem(KEY) || null
  } catch {
    return null
  }
}

// listeners are notified whenever a token is saved. Every cockpit read needs
// the bearer, so a page that was refused one has nothing on screen until the
// next poll — the listeners let it fill the moment the token arrives.
const listeners = new Set()

// onTokenSaved registers fn to run after a token is stored. Returns the
// unsubscribe.
export function onTokenSaved(fn) {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

export function setToken(token) {
  try {
    localStorage.setItem(KEY, token)
  } catch {
    // storage unavailable: the token lasts until the next prompt
  }
  // Outside the try, so a browser that refuses storage still gets the retry
  // rather than a page frozen on the error of the read that prompted.
  listeners.forEach((fn) => fn(token))
}

export function clearToken() {
  try {
    localStorage.removeItem(KEY)
  } catch {
    // nothing stored, nothing to clear
  }
}
