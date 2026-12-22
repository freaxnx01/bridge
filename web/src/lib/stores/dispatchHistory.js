import { authedRead } from '../auth.js'

// loadHistory reads the dispatcher's own record of the last `days` days: the
// per-issue summary and the tick timeline. `all` reveals the entries from
// repos outside this instance's scope, which are otherwise only counted.
export async function loadHistory(days, all = false) {
  return authedRead(`/api/dispatch/history?days=${days}${all ? '&scope=all' : ''}`)
}

// loadTick reads one tick's whole record. The timestamp is encoded because an
// RFC3339 instant carries colons and may carry a "+" offset.
export async function loadTick(at, all = false) {
  return authedRead(`/api/dispatch/ticks/${encodeURIComponent(at)}${all ? '?scope=all' : ''}`)
}
