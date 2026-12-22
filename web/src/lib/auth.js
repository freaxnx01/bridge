import { getAuthed, post } from './api.js'
import { clearToken, getToken } from './token.js'
import { requestToken } from './stores/tokenPrompt.js'

// ensureToken returns the stored token, asking for one when absent.
// Resolves null when the user declines.
export async function ensureToken() {
  return getToken() ?? (await requestToken())
}

// authedPost posts with the bearer token. A 401 clears the stored token and
// reopens the token dialog flagged as rejected before rethrowing.
export async function authedPost(path, body, token) {
  return reprompting(() => post(path, body, token))
}

// authedGet reads a token-guarded endpoint (today: the merge card's diff) with
// the same 401 handling as authedPost.
export async function authedGet(path, token) {
  return reprompting(() => getAuthed(path, token))
}

// TOKEN_NEEDED is what a refused read reads like when no token is stored at
// all — the page says what to do instead of claiming the token was wrong.
export const TOKEN_NEEDED = 'API token required: enter it with the 🔑 button'

// authedRead reads one of the cockpit's data endpoints with the stored bearer.
// Every one of them needs it (#518), so the request goes out either way and the
// server's own answer reaches the page: a 503 names the missing
// BRIDGE_API_TOKEN, a 401 without a stored token asks for one.
//
// It never opens the dialog by itself — these reads run from pollers and SSE
// ticks, and a dialog nobody asked for would reopen on every tick. Only a
// stored token the server rejected prompts, once.
export async function authedRead(path) {
  const token = getToken()
  try {
    return await getAuthed(path, token)
  } catch (err) {
    if (err.status !== 401) throw err
    if (!token) {
      err.message = TOKEN_NEEDED
    } else if (getToken() === token) {
      // Still the token that was refused: a newer one saved while this read
      // was in flight must survive its late answer.
      clearToken()
      requestToken({ rejected: true })
    }
    throw err
  }
}

// reprompting runs one authenticated call, turning a rejected token into a
// fresh prompt. The error is always rethrown: only the caller knows what to
// say about a request that did not happen.
async function reprompting(call) {
  try {
    return await call()
  } catch (err) {
    if (err.status === 401) {
      clearToken()
      requestToken({ rejected: true })
    }
    throw err
  }
}
