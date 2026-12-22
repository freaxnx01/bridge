import { get as apiGet } from '../api.js'

// loadUsage reads this host's current and previous weekly subscription window.
// The first call after `bridge serve` starts scans the whole transcript tree
// and can take seconds; the server memoizes the answer from there on.
export async function loadUsage() {
  return apiGet('/api/usage/weekly')
}
