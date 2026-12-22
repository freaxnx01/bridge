# Quota meters — Implementation Plan

> **For agentic workers:** implement task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge status` and the cockpit header show weekly Claude usage against `budget.weekly_cap`, plus the 5-hour figure.

**Architecture:** `cmd/bridge` turns #320's quota reading into one `api.QuotaMeter` value. `bridge status` prints it, and a new open endpoint `GET /api/usage/quota` serves it to a Svelte header component. The throttle itself is #320's and is not touched.

**Tech Stack:** Go stdlib, Cobra, Svelte 5, Vitest. Hand-rolled fakes.

**Spec:** [`docs/specs/2026-12-17-dispatch-quota-throttle-design.md`](../../specs/2026-12-17-dispatch-quota-throttle-design.md)

## Precondition

Lands after #320. Before writing any code, check that `main` has it:

```bash
test -f internal/quota/quota.go && grep -rn "weekly_cap" internal/dispatch/types.go && grep -n "func readWeekly\|func memoWeekly\|func newPreviewTick" cmd/bridge/*.go
```

If anything is missing, **stop and report "blocked: #320 has not landed"**. Do not build the client, the gate or the config key here.

## Global Constraints

- The issue's original "Proposal" and "Tasks" also ask for a throttle. #320 delivers it. Add no gate, no `budget.weekly_threshold` and no new skip reason.
- Names from #320 are used as its plan defines them. If `main` differs, follow `main` and say so in the PR.
- `budget.weekly_cap` = `0`: no credential read, no network call, no line in `bridge status`, nothing in the header.
- The 5-hour figure is display only. It must never make the weekly reading fail.
- The API and `status --json` carry a cause code, never raw error text. The token and the response body appear nowhere.
- Tests never touch the real `~/.claude/.credentials.json`, the real `dispatch.json` or the real endpoint.
- `bridge dispatch --json` keeps its shape.
- No new Go module or npm package. Do not commit `internal/web/dist`.
- Before the PR: `gofmt -l .` empty; `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `GOOS=windows CGO_ENABLED=0 go build ./...` clean; in `web/`: `npm ci && npx vitest --run && npm run build`.

## Review Focus

- `five_hour` is null or has the wrong type: the weekly reading still succeeds. Task 1.
- The endpoint hangs: `bridge status` returns after about 3 seconds with exit code 0. Task 2.
- A browser disconnects during a fetch: no cancelled result lands in the memo the preview shares. Task 3.
- The token expires while the cockpit is open: the header names the cause. Task 4.
- Polls fail (server restarted): the last value stays and turns stale, not wrong. Task 4.

---

### Task 1: Read the 5-hour figure

**Files:** `internal/quota/quota.go`, `internal/quota/quota_test.go`

**Interfaces:**

- Produces, on the existing `quota.Weekly` struct:

```go
	// FiveHourPercent is the rolling session window, 0-100. It is shown, never
	// enforced, so anything unreadable is nil rather than an error.
	FiveHourPercent *float64
```

- [ ] **Step 1: Write the failing test** `TestClientWeekly_FiveHour_NeverFailsTheReading`, a table that reuses the file's server and credential helpers. Every body also has `"seven_day":{"utilization":20.5,"resets_at":null}`. Every case expects no error and `UsedPercent == 20.5`:

| `five_hour` | want `FiveHourPercent` |
|---|---|
| `{"utilization":3,"resets_at":null}` | 3 |
| `{"utilization":0}` | 0, not nil |
| absent | nil |
| `null` | nil |
| `{"utilization":null}` | nil |
| `{"utilization":-1}` | nil |
| `"soon"` | nil |

- [ ] **Step 2: Run** `go test ./internal/quota`. Expected: FAIL, unknown field `FiveHourPercent`.
- [ ] **Step 3: Implement.** Decode `five_hour` as `json.RawMessage` and unmarshal it on its own, so a wrong type cannot fail the outer decode. If an existing test uses an unkeyed `Weekly{…}` literal, key it without changing its values.
- [ ] **Step 4: Run** `go test -race ./internal/quota ./cmd/bridge`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(quota): read the 5-hour usage figure`.

---

### Task 2: The meter and `bridge status`

**Files:** `internal/api/quota.go`, `cmd/bridge/quotameter.go`, `cmd/bridge/quotameter_test.go`, `cmd/bridge/status.go`, `cmd/bridge/status_test.go`, `docs/cli-json-schema.md`

**Interfaces:**

- Consumes (#320): `readWeekly(ctx, cfg, fetch) (dispatch.WeeklyReading, error)`, `fetchWeekly`, `fetchWeeklyQuota`, `dispatch.NewWeeklyState`, `dispatch.ValidWeeklyCap`, `quota.ErrNoCredentials`, `quota.ErrTokenExpired`, `*quota.StatusError`, `quota.ErrBadResponse`, and the test helper `weeklyEnv(t, capJSON, usedPercent) *atomic.Int32`.
- Produces, in `internal/api/quota.go`:

```go
// Meter states.
const (
	QuotaOff     = "off"
	QuotaOK      = "ok"
	QuotaBlocked = "blocked"
	QuotaUnknown = "unknown"
)

// QuotaMeter is the account's usage against the weekly cap, ready to render.
type QuotaMeter struct {
	State         string    `json:"state"`
	WeeklyUsedPct *float64  `json:"weeklyUsedPct,omitempty"`
	WeeklyCapPct  float64   `json:"weeklyCapPct,omitempty"`
	ResetsAt      time.Time `json:"resetsAt,omitzero"`
	FiveHourPct   *float64  `json:"fiveHourPct,omitempty"`
	Cause         string    `json:"cause,omitempty"`
	CheckedAt     time.Time `json:"checkedAt"`
}
```

- Produces, in `cmd/bridge/quotameter.go`:

```go
// readQuotaMeter builds the meter. The error is the full local cause of an
// "unknown" state, for terminal output only; the meter is valid either way.
func readQuotaMeter(ctx context.Context, cfg dispatch.Config, fetch fetchWeekly, now time.Time) (api.QuotaMeter, error)

// quotaLine renders the value behind "quota:". "" means: print no line.
func quotaLine(m api.QuotaMeter, cause error) string
```

- [ ] **Step 1: Write the failing tests** in `quotameter_test.go`.

`TestReadQuotaMeter_States` is a table with a fake `fetch`. The good reading is `quota.Weekly{UsedPercent: 41, ResetsAt: reset, FiveHourPercent: &three}`:

| cap | fetch | state | cause |
|---|---|---|---|
| 0 | calls `t.Error` | `off` | |
| 0.80 | good reading | `ok`, used 41, cap 80 (within 1e-9), 5h 3, the reset | |
| 0.80 | used 80 | `blocked` | |
| 80 | calls `t.Error` | `unknown`, used nil | `invalid_cap` |
| 0.80 | `quota.ErrNoCredentials`, wrapped with a path | `unknown` | `no_credentials` |
| 0.80 | `quota.ErrTokenExpired` | `unknown` | `token_expired` |
| 0.80 | `&quota.StatusError{Code: 429}` | `unknown` | `http_error` |
| 0.80 | `quota.ErrBadResponse` | `unknown` | `unavailable` |
| 0.80 | `context.DeadlineExceeded` | `unknown` | `unavailable` |

For the wrapped `ErrNoCredentials` row, also marshal the meter and assert that the JSON does not contain the path.

`TestQuotaLine_States` compares exact strings, with the reset at `2026-12-24T08:00:00Z`:

| meter | line |
|---|---|
| off | `` (empty) |
| ok 41 of 80, 5h 3 | `weekly 41.0% of 80.0% cap, 5h 3.0%, resets 2026-12-24T08:00:00Z` |
| ok, no 5h, no reset | `weekly 41.0% of 80.0% cap` |
| blocked 83 of 80, 5h 3 | `weekly 83.0% of 80.0% cap, 5h 3.0%, resets 2026-12-24T08:00:00Z (dispatch blocked)` |
| unknown, `quota.ErrTokenExpired` | `unreadable (Claude OAuth token expired), dispatch blocked` |

In `status_test.go`, through `bridgeCmd` (it inherits the variables `weeklyEnv` sets with `t.Setenv`):

- `TestStatus_QuotaOff_PrintsNoLineAndMakesNoCall`: `weeklyEnv(t, "0", 41)`; no `quota:` in the text, no `quota` key in `--json`, counter 0.
- `TestStatus_QuotaOn_ShowsTheMeter`: `weeklyEnv(t, "0.80", 41)`; text and `--slim` contain `quota:     weekly 41.0% of 80.0% cap`.
- `TestStatusJSON_QuotaOn_CarriesFields`: `quota.state` is `ok`, `quota.weekly_used_percent` 41, `quota.weekly_cap_percent` 80, `quota.resets_at` set.
- `TestStatus_CredentialsMissing_StillSucceeds`: `BRIDGE_CLAUDE_CREDENTIALS` points at an absent file; exit code 0 and the output contains `unreadable (`.
- `TestStatus_EndpointHangs_ReturnsInTime`: a server whose handler blocks until the test ends or the request is cancelled; exit code 0 in under 8 seconds and the output contains `unreadable (`.

Also add `"XDG_CONFIG_HOME="+t.TempDir()` to the environment of the existing `TestStatusHuman`, `TestStatusJSON` and `TestStatusSlimOmitsTable`. Without it they would read the developer's real `dispatch.json` and call the real endpoint. Their assertions stay as they are.

- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'Quota|Status'`. Expected: FAIL, undefined names.
- [ ] **Step 3: Implement.**
  - `readQuotaMeter`: call `readWeekly` with a small wrapper around `fetch` that keeps `FiveHourPercent`, then derive the state from `dispatch.NewWeeklyState(cap, reading)`: not enabled is `off`, `Unknown` is `unknown`, `Exhausted()` is `blocked`, else `ok`. `invalid_cap` comes from `!dispatch.ValidWeeklyCap`, the rest from `errors.Is` / `errors.As`.
  - `quotaLine` formats the reset with `time.RFC3339` in the location it carries.
  - `runStatus`: load the config with `loadDispatchConfig`, read with a `context.WithTimeout` of 3 seconds on `cmd.Context()` (use `context.Background()` when it is nil), and convert the reset with `.Local()` for text only. Print `quota:     <line>` directly after `version:`. If the config does not load, print `quota:     unreadable (<error>)` and use state `unknown`, cause `unavailable` in JSON.
  - `statusOut` gains `Quota *statusQuota` with `json:"quota,omitempty"`, nil when off. `statusQuota` has the fields of `api.QuotaMeter` in the same order with the tags `state`, `weekly_used_percent`, `weekly_cap_percent`, `resets_at`, `five_hour_percent`, `cause`, `checked_at` and the same omit options, so a plain conversion works.
- [ ] **Step 4: `docs/cli-json-schema.md`.** Under `bridge status --json`, document the `quota` object, that it is absent while the gate is off, the four states (three can appear) and the cause codes.
- [ ] **Step 5: Run** `go test -race ./cmd/bridge ./internal/api`. Expected: PASS.
- [ ] **Step 6: Commit** `feat(status): show weekly Claude usage against the cap`.

---

### Task 3: `GET /api/usage/quota`

**Files:** `internal/api/quota.go`, `internal/api/quota_test.go`, `cmd/bridge/serve.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/pipeline_sources_test.go`, `cmd/bridge/quotameter.go`, `cmd/bridge/quotameter_test.go`, `docs/cockpit.md`

**Interfaces:**

- Consumes: `api.QuotaMeter`, `readQuotaMeter` (Task 2); `memoWeekly`, `fetchWeeklyQuota`, `newPreviewTick` (#320).
- Produces:

```go
// QuotaHandler serves GET /api/usage/quota. Read-only and open. An error from
// Read means the config is unreadable; unreadable usage is a meter state.
type QuotaHandler struct {
	Read func(ctx context.Context) (QuotaMeter, error)
}

func newQuotaHandler(fetch fetchWeekly) *api.QuotaHandler                    // cmd/bridge/quotameter.go
func cockpitSources(resolve clientResolver, bots []string, fetch fetchWeekly) cockpit.Sources
func registerUsageRoutes(mux *http.ServeMux, h *api.UsageHandler, quotaH *api.QuotaHandler)
```

- [ ] **Step 1: Write the failing tests.** In `internal/api/quota_test.go`:
  - `TestQuotaHandler_Get_ServesTheMeter`: 200, `application/json`, body has `"state":"ok"` and `"weeklyUsedPct":41`; with a zero `ResetsAt` the body has no `resetsAt`.
  - `TestQuotaHandler_Unknown_Is200WithCause`.
  - `TestQuotaHandler_ReadFails_Is502WithoutDetails`: `Read` returns `errors.New("/home/x/dispatch.json broken")`; 502, and the body does not contain `/home/x`.
  - `TestQuotaHandler_Post_Is405`.
  - `TestQuotaHandler_ClientGone_ReadIsNotCancelled`: the request carries an already cancelled context; inside `Read`, `ctx.Err()` is nil.

  In `cmd/bridge/quotameter_test.go`:
  - `TestNewQuotaHandler_ServesFromTheMemo`: `weeklyEnv(t, "0.80", 41)`, `memoWeekly(fetchWeeklyQuota, time.Minute, time.Now)`; two requests give state `ok` and the counter is 1.
  - `TestNewQuotaHandler_SharesTheMemoWithThePreview`: one memo passed to `newQuotaHandler` and to `cockpitSources(...).Preview`; after one call of each the counter is 1.
  - `TestRegisterUsageRoutes_Quota_IsOpen`: a GET without a token gives 200.
- [ ] **Step 2: Run** `go test ./internal/api ./cmd/bridge -run Quota`. Expected: FAIL, undefined names.
- [ ] **Step 3: Implement.** The handler uses `allowGet` and `writeError` like `UsageHandler`, logs a read error with `slog.Error`, and passes `context.WithoutCancel(r.Context())` to `Read`; the quota client's own 10-second timeout still bounds it. `runServe` creates the one memo and passes it to both consumers, and `cockpitSources` stops creating its own. In `pipeline_sources_test.go` only add the third argument (`nil`).
- [ ] **Step 4: `docs/cockpit.md`.** Add a `GET /api/usage/quota` section after `GET /api/usage/weekly` with the payload from the spec, the states, the cause codes and the shared 60-second memo. In "Auth", say that the endpoint is open and shows how much quota is used, with no path, token or error text.
- [ ] **Step 5: Run** `go test -race ./internal/api ./cmd/bridge`. Expected: PASS.
- [ ] **Step 6: Commit** `feat(serve): serve the quota meter`.

---

### Task 4: Header meter

**Files:** `web/src/lib/quota.js`, `web/src/lib/quota.test.js`, `web/src/lib/stores/quota.js`, `web/src/lib/stores/quota.test.js`, `web/src/lib/components/QuotaMeter.svelte`, `web/src/lib/components/QuotaMeter.test.js`, `web/src/lib/components/Header.svelte`, `web/src/App.svelte`, `web/src/App.test.js`, `docs/cockpit.md`, `docs/dispatch.md`, `CHANGELOG.md`

Wireframe: `docs/design/quota-meter/wireframe.md`.

**Interfaces:**

- Consumes: the `GET /api/usage/quota` payload (Tasks 2 and 3); `isStale`, `ageSeconds`, `formatAge` from `freshness.js`.
- Produces:

```js
// lib/quota.js
export const QUOTA_POLL_SECONDS = 60
export function quotaText(meter) // '' when there is nothing to show
// lib/stores/quota.js
export const quota = writable(null)
export async function loadQuota()      // on failure keeps the last value
export function startQuotaPolling()    // returns the stop function
// QuotaMeter.svelte props: { meter, now };  Header.svelte gains: quota = null, now = 0
```

- [ ] **Step 1: Write the failing tests.** `quota.test.js`, exact strings:

| meter | text |
|---|---|
| `null`, or state `off` | `` |
| ok, 41 / 80, 5h 3 | `quota weekly 41% / 80% · 5h 3%` |
| ok, 79.94 / 55.00000000000001, no 5h | `quota weekly 79.9% / 55%` |
| ok, 0 / 80, 5h 0 | `quota weekly 0% / 80% · 5h 0%` |
| blocked, 83 / 80, 5h 3 | `quota weekly 83% / 80% · 5h 3% · dispatch blocked` |
| unknown, `token_expired` | `quota unreadable: token expired · dispatch blocked` |
| unknown, `no_credentials` | `quota unreadable: not logged in · dispatch blocked` |
| unknown, `http_error` | `quota unreadable: endpoint error · dispatch blocked` |
| unknown, `invalid_cap` | `quota unreadable: weekly_cap must be 0 to 1 · dispatch blocked` |
| unknown, `unavailable` or a code the page does not know | `quota unreadable · dispatch blocked` |

  `stores/quota.test.js` with a mocked `../api.js` and fake timers: `loadQuota` sets the store from `/api/usage/quota`; a rejected read keeps the previous value and does not throw; `startQuotaPolling` reads again after 60 seconds and not after `stop()`.

  `QuotaMeter.test.js`: off renders no `data-testid="quota-meter"`; ok has no `warn` class; blocked and unknown have `warn` and a `⚠`; a `checkedAt` six minutes before `now` gives class `stale` and the text `6m`; with `resetsAt` the `title` starts with `Weekly quota resets`.

  `App.test.js`: mock `./lib/stores/quota.js` like the other stores. New test: with the store set to the ok meter, the header shows `quota weekly 41% / 80% · 5h 3%` on `#inbox` and on `#stats`.

- [ ] **Step 2: Run** `npx vitest --run` in `web/` (after `npm ci`). Expected: FAIL, modules missing.
- [ ] **Step 3: Implement.**
  - Percentages: `Math.round(x * 10) / 10`.
  - `QuotaMeter` is a `<span class="signal">` and the first child of the header's `.signals`. It uses the existing `--warn` and `--muted` variables. The title shows `new Date(resetsAt).toLocaleString()`.
  - `App.svelte` loads the quota and starts polling in `onMount`, stops it in the cleanup, and passes `quota={$quota}` and `now={$now}`.
- [ ] **Step 4: Run** `npx vitest --run && npm run build` in `web/`. Expected: PASS. Then `git status --short internal/web` must be empty.
- [ ] **Step 5: Docs.** `docs/cockpit.md`: one paragraph on the header meter and when it is hidden. `docs/dispatch.md`, section "Weekly quota gate": the reading also shows in `bridge status` and the cockpit header, and the 5-hour figure there comes from the endpoint, while the session rung keeps using its own USD estimate. `CHANGELOG.md`, `[Unreleased]` / `Added`: both meters and the endpoint, `(#371)`.
- [ ] **Step 6: Run the full gate** from Global Constraints. Expected: all clean.
- [ ] **Step 7: Commit** `feat(webui): show the quota meter in the header`.
