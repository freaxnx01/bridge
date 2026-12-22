# Weekly quota gate — Implementation Plan

> **For agentic workers:** implement task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` refuses every dispatch once account-wide weekly Claude usage reaches `budget.weekly_cap`.

**Architecture:** A new `internal/quota` client reads the weekly percentage from Anthropic's OAuth usage endpoint. `internal/dispatch` decides from that reading as a pure function. `cmd/bridge` wires the two into the tick, the cockpit preview and `dispatch status`.

**Tech Stack:** Go stdlib (`net/http`, `encoding/json`, `httptest`), Cobra. Hand-rolled fakes.

**Spec:** [`docs/superpowers/specs/2026-12-17-dispatch-weekly-budget-design.md`](../specs/2026-12-17-dispatch-weekly-budget-design.md)

## Global Constraints

- The issue's original text asks for a USD sum from a weekly reset. The operator replaced that on 2026-12-22. Do **not** sum transcripts or the ledger, and do **not** read `usage.weekly_reset` or `usage.weekly_budget_usd` here.
- The gate is off by default (`budget.weekly_cap` = `0`). When off: no credential read, no network call.
- Fail closed: gate on and usage unreadable, or cap outside 0–1, refuses everything with `weekly-unknown`.
- The credentials file is read-only. Never refresh the token, never write the file.
- The token and the response body never appear in an error, a log line, output or the journal.
- Tests never touch the real `~/.claude/.credentials.json` or the real endpoint. Use `t.TempDir()` and `httptest`.
- Session rung, its shoulder, `MeasureWindowUSD` and `max_dispatches_per_night` are unchanged. `ApplyCaps` keeps its signature.
- No new Go modules. No Svelte change.
- PR #509 (#432) changes `measureWindowUSD` and `previewBudget`. Keep whatever signatures `main` has, and find edit points by function name.
- Before the PR: `gofmt -l .` empty, and `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `GOOS=windows CGO_ENABLED=0 go build ./...` clean.

## Review Focus

- `seven_day` is null or missing (possible right after a reset): an error, never 0% used. Task 1.
- `resets_at` is null while `utilization` is present: a valid reading with no reset time. Tasks 1 and 4.
- The credentials file has no `expiresAt`: try the call and let the server answer. Task 1.
- The endpoint redirects: the token must not follow. Task 1.
- `weekly_cap: 80` typed as a percentage: `weekly-unknown` with a cause, not an open gate. Tasks 2 and 3.

---

### Task 1: Quota client

**Files:** `internal/quota/quota.go`, `internal/quota/quota_test.go`

**Interfaces:**

- Produces:

```go
package quota

var (
	ErrNoCredentials = errors.New("no Claude OAuth credentials")
	ErrTokenExpired  = errors.New("Claude OAuth token expired")
	ErrBadResponse   = errors.New("unexpected usage response")
)

// StatusError is a non-200 answer. Error() is "usage endpoint: HTTP 429".
type StatusError struct{ Code int }

// Weekly is the account's aggregate weekly usage.
type Weekly struct {
	UsedPercent float64   // 0-100
	ResetsAt    time.Time // zero when the endpoint names no reset
}

type Client struct {
	BaseURL         string           // no trailing slash
	CredentialsPath string
	Now             func() time.Time // nil means time.Now
}

func (c Client) Weekly(ctx context.Context) (Weekly, error)
```

- [ ] **Step 1: Write the failing tests** in `internal/quota/quota_test.go` (`package quota`). Shared helpers: `writeCreds(t, body string) string` writes a temp file and returns its path; `now` is fixed at `2026-12-22T10:00:00Z`; the good credentials body is `{"claudeAiOauth":{"accessToken":"tok-secret","expiresAt":1798000000000}}`.

```go
func TestClientWeekly_ValidResponse_ReturnsUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/oauth/usage" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("anthropic-beta"); got != "oauth-2025-04-20" {
			t.Errorf("anthropic-beta = %q", got)
		}
		fmt.Fprint(w, `{"five_hour":{"utilization":3,"resets_at":null},
			"seven_day":{"utilization":20.5,"resets_at":"2026-12-24T07:59:59.989429+00:00"}}`)
	}))
	defer srv.Close()

	got, err := testClient(srv.URL, writeCreds(t, goodCreds)).Weekly(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 24, 7, 59, 59, 989429000, time.UTC)
	if got.UsedPercent != 20.5 || !got.ResetsAt.Equal(want) {
		t.Errorf("got %+v", got)
	}
}
```

Then a table test `TestClientWeekly_ResponseShapes`, where every error case must satisfy `errors.Is(err, ErrBadResponse)`:

| name | body | want |
|---|---|---|
| null reset | `{"seven_day":{"utilization":0,"resets_at":null}}` | `Weekly{0, time.Time{}}`, no error |
| null window | `{"seven_day":null}` | `ErrBadResponse` |
| missing window | `{"five_hour":{"utilization":1}}` | `ErrBadResponse` |
| missing utilization | `{"seven_day":{"resets_at":null}}` | `ErrBadResponse` |
| negative utilization | `{"seven_day":{"utilization":-1}}` | `ErrBadResponse` |
| bad reset | `{"seven_day":{"utilization":1,"resets_at":"soon"}}` | `ErrBadResponse` |
| not JSON | `<html>` | `ErrBadResponse` |

And these tests:

- `TestClientWeekly_CredentialFailures_NeverCallTheEndpoint`: the server handler calls `t.Error`. Absent file, `not json`, `{}` and an empty `accessToken` give `ErrNoCredentials`. `expiresAt` equal to `now` or earlier gives `ErrTokenExpired`.
- `TestClientWeekly_NoExpiry_StillCalls`: `{"claudeAiOauth":{"accessToken":"tok-secret"}}` against the valid body succeeds.
- `TestClientWeekly_HTTPStatus_ReturnsStatusError`: for 401, 429 and 500, `errors.As` finds `*StatusError` with that code, and the error text contains neither `tok-secret` nor the body `leaky-body`.
- `TestClientWeekly_Redirect_IsNotFollowed`: a 302 to a second server whose handler calls `t.Error` gives `StatusError{302}`.
- `TestClientWeekly_CancelledContext_ReturnsError`.

- [ ] **Step 2: Run** `go test ./internal/quota`. Expected: FAIL, the package does not compile.

- [ ] **Step 3: Implement `internal/quota/quota.go`.** Decode `seven_day` into a pointer struct with `Utilization *float64` and `ResetsAt *string`, so null and missing are visible. Use an `http.Client` with `Timeout: 10 * time.Second` and `CheckRedirect` returning `http.ErrUseLastResponse`. Read through `io.LimitReader(resp.Body, 1<<20)`. Return `*StatusError` for any status other than 200. For JSON and time parse failures return `ErrBadResponse` without wrapping the parser's error, because it can quote the body. For credential JSON failures return `ErrNoCredentials` the same way. An unreadable credentials file returns `fmt.Errorf("%w: %w", ErrNoCredentials, err)`; the `os` error carries only the path.

- [ ] **Step 4: Run** `go test -race ./internal/quota`. Expected: PASS.

- [ ] **Step 5: Commit** `feat(quota): read weekly Claude usage from the OAuth endpoint`.

---

### Task 2: Gate decision

**Files:** `internal/dispatch/weekly.go`, `internal/dispatch/weekly_test.go`, `internal/dispatch/types.go`, `internal/dispatch/budget.go`, `internal/dispatch/caps.go`, `internal/dispatch/evaluate.go`, `internal/dispatch/evaluate_test.go`, `internal/dispatch/config_test.go`

**Interfaces:**

- Produces, in `internal/dispatch/weekly.go`:

```go
// WeeklyReading is the caller's measurement. The zero value is "not known".
type WeeklyReading struct {
	UsedPercent float64
	ResetsAt    time.Time
	Known       bool
}

// WeeklyState is the gate's input for one tick. The zero value is off.
type WeeklyState struct {
	Enabled     bool
	Unknown     bool
	UsedPercent float64
	Cap         float64 // fraction, 0-1
	ResetsAt    time.Time
}

func NewWeeklyState(weeklyCap float64, r WeeklyReading) WeeklyState
func (s WeeklyState) Exhausted() bool   // Enabled, known, and UsedPercent/100 >= Cap
func ValidWeeklyCap(weeklyCap float64) bool // 0 <= weeklyCap <= 1
```

- Produces: `Budget.WeeklyCap float64` with tag `json:"weekly_cap,omitempty"`, `BudgetState.Weekly WeeklyState`, `TickInput.Weekly WeeklyReading`.
- Produces, on `Gates`: `WeeklyOn bool` (`weeklyOn`), `WeeklyKnown bool` (`weeklyKnown`), `WeeklyUsedPct float64` (`weeklyUsedPct`), `WeeklyCapPct float64` (`weeklyCapPct`), `WeeklyResetsAt time.Time` (`weeklyResetsAt,omitzero`).

- [ ] **Step 1: Write the failing tests.** In `weekly_test.go`:

```go
func TestNewWeeklyState_CapAndReading_Resolve(t *testing.T) {
	known := func(p float64) WeeklyReading { return WeeklyReading{UsedPercent: p, Known: true} }
	for _, tc := range []struct {
		name                        string
		cap                         float64
		in                          WeeklyReading
		enabled, unknown, exhausted bool
	}{
		{"unset cap is off", 0, WeeklyReading{}, false, false, false},
		{"below the cap", 0.80, known(79.9), true, false, false},
		{"at the cap", 0.80, known(80), true, false, true},
		{"at a cap that is not exact in binary", 0.55, known(55), true, false, true},
		{"over 100 percent", 1, known(104), true, false, true},
		{"unreadable", 0.80, WeeklyReading{}, true, true, false},
		{"cap typed as a percentage", 80, known(1), true, true, false},
		{"negative cap", -0.1, known(1), true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewWeeklyState(tc.cap, tc.in)
			if s.Enabled != tc.enabled || s.Unknown != tc.unknown || s.Exhausted() != tc.exhausted {
				t.Errorf("got %+v, exhausted %t", s, s.Exhausted())
			}
		})
	}
}

func TestApplyCaps_WeeklyGate_RefusesEveryLane(t *testing.T) {
	auto := Lane{Name: "auto", Autonomous: true}
	dry := Lane{Name: "dry", DryRun: true}
	retry := cand("c", 3)
	retry.Retry = true
	cs := []Candidate{laneCand("a", 1, auto), laneCand("b", 2, dry), retry}

	for _, tc := range []struct {
		name string
		in   WeeklyReading
		want string
	}{
		{"exhausted", WeeklyReading{UsedPercent: 83, Known: true}, "weekly-exhausted 83.0%/80.0%"},
		{"unknown", WeeklyReading{}, "weekly-unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The session rung is off, as at night, and unreadable: the weekly
			// reason must win on its own.
			b := BudgetState{Unknown: true, Weekly: NewWeeklyState(0.80, tc.in)}
			for _, d := range ApplyCaps(cs, DefaultConfig(), Counts{}, b) {
				if d.Dispatch || d.Reason != tc.want {
					t.Errorf("%s: %+v", d.Candidate.Repo, d)
				}
			}
		})
	}
}
```

Add `TestApplyCaps_WeeklyBelowCap_LeavesOtherBoundsAlone` (used 20, cap 0.80, two candidates in one repo: the first dispatches, the second reads `repo at WIP 1/1`) and `TestApplyCaps_WeeklyAndSessionExhausted_WeeklyReasonWins`.

In `evaluate_test.go` add `TestEvaluate_WeeklyExhausted_SkipsAndReportsGates`: `nightOnlyConfig()` with `Budget.WeeklyCap = 0.80`, `Now: tickAt(23, 0)`, `Mode: GateNow`, `Weekly: WeeklyReading{UsedPercent: 83, ResetsAt: tickAt(8, 0), Known: true}`. Every decision has reason `weekly-exhausted 83.0%/80.0%`, and `Gates` carries on = true, known = true, used 83, cap 80 (compare within 1e-9) and the reset time. Add `TestEvaluate_WeeklyCapUnset_GateIsOff`: without a cap and without a reading, issue 1 dispatches and `Gates.WeeklyOn` is false.

In `config_test.go` add `TestLoadConfig_WeeklyCap_ReadOverDefaults`: the default is `0`; `{"budget":{"weekly_cap":0.8}}` gives `0.8` and keeps `WindowHours` 5.

- [ ] **Step 2: Run** `go test ./internal/dispatch`. Expected: FAIL, undefined names.

- [ ] **Step 3: Implement.**
  - `NewWeeklyState`: a cap of exactly 0 returns the zero state. Otherwise `Enabled` is true, and `Unknown` is `!r.Known || !ValidWeeklyCap(weeklyCap)`. Compare as `UsedPercent/100 >= Cap`, not by scaling the cap, which rounds wrongly at 0.55.
  - `ApplyCaps`: two cases at the top of the switch, `budget.Weekly.Enabled && budget.Weekly.Unknown` giving `weekly-unknown`, then `budget.Weekly.Exhausted()` giving `fmt.Sprintf("weekly-exhausted %.1f%%/%.1f%%", used, cap*100)`. Add the gate to the function's doc comment as the first bound.
  - `Evaluate`: set `budget.Weekly = NewWeeklyState(in.Config.Budget.WeeklyCap, in.Weekly)` right after `NewBudgetState`, and fill the `Gates` fields. `WeeklyKnown` is `Enabled && !Unknown`.
  - `Budget` doc comment in `types.go`: `WeeklyCap` is the one value that is not a calibrated proxy.

- [ ] **Step 4: Run** `go test -race ./internal/dispatch ./internal/cockpit ./internal/api`. Expected: PASS, with no existing assertion changed.

- [ ] **Step 5: Commit** `feat(dispatch): refuse dispatch at the weekly usage cap`.

---

### Task 3: Tick and preview wiring

**Files:** `cmd/bridge/weekly.go`, `cmd/bridge/weekly_test.go`, `cmd/bridge/dispatch.go`, `cmd/bridge/pipeline.go`

**Interfaces:**

- Consumes: `quota.Client`, `quota.Weekly` (Task 1); `dispatch.WeeklyReading`, `dispatch.ValidWeeklyCap`, `TickInput.Weekly` (Task 2).
- Produces, in `cmd/bridge/weekly.go`:

```go
// fetchWeekly reads the live weekly usage.
type fetchWeekly func(ctx context.Context) (quota.Weekly, error)

func claudeCredentialsPath() string // BRIDGE_CLAUDE_CREDENTIALS, else ~/.claude/.credentials.json
func anthropicBaseURL() string      // BRIDGE_ANTHROPIC_API without trailing slash, else https://api.anthropic.com
func fetchWeeklyQuota(ctx context.Context) (quota.Weekly, error)

// readWeekly returns the gate's reading. Cap 0 returns the zero reading and no
// error without calling fetch. An invalid cap returns an error, also without
// calling fetch.
func readWeekly(ctx context.Context, cfg dispatch.Config, fetch fetchWeekly) (dispatch.WeeklyReading, error)

// memoWeekly caches fetch's last result, errors included, for ttl.
func memoWeekly(fetch fetchWeekly, ttl time.Duration, now func() time.Time) fetchWeekly

// newPreviewTick replaces previewTick as cockpit.Sources.Preview.
func newPreviewTick(fetch fetchWeekly) func(ctx context.Context, repos []dispatch.RepoInput) (dispatch.Tick, error)
```

  `newPreviewTick` stays in `pipeline.go`, where `previewTick` is now.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/weekly_test.go`.

  Helper `weeklyEnv(t, capJSON string, usedPercent float64) *atomic.Int32`: writes `dispatch.json` with `{"budget":{"weekly_cap":<capJSON>}}` under a temp `XDG_CONFIG_HOME`, sets a temp `XDG_CACHE_HOME`, sets `BRIDGE_CLAUDE_PROJECTS` to an absent path, writes a credentials file with token `tok-secret` and an expiry one hour from now, starts an `httptest` server answering `{"seven_day":{"utilization":<usedPercent>,"resets_at":"2026-12-24T08:00:00Z"}}`, points `BRIDGE_CLAUDE_CREDENTIALS` and `BRIDGE_ANTHROPIC_API` at them, and returns the server's call counter.

  - `TestReadWeekly_CapUnset_DoesNotFetch`: `fetch` calls `t.Error`; the result is the zero reading and a nil error.
  - `TestReadWeekly_CapOutOfRange_ErrorsWithoutFetching`: cap `80`; the error text is `budget.weekly_cap 80 is outside 0-1` and `Known` is false.
  - `TestReadWeekly_FetchFails_IsNotKnown`: `quota.ErrTokenExpired` comes back through `errors.Is`, `Known` is false.
  - `TestMemoWeekly_WithinTTL_FetchesOnce`: two calls inside 60 s fetch once, a call at 60 s fetches again, and a failed result is cached too.
  - `TestRunDispatch_WeeklyExhausted_AppliesNoLabel`: use the forge server from `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel` with `weeklyEnv(t, "0.80", 83)`. Any POST calls `t.Error`. Output contains `SKIP (weekly-exhausted 83.0%/80.0%)`. The journal record's `Gates.WeeklyUsedPct` is 83 (read it back as the tests in `dispatch_journal_test.go` do).
  - `TestRunDispatch_AutoPaused_DoesNotReadTheQuota`: paused state, `dispatchAuto` true, cap set; the call counter stays 0.
  - `TestNewPreviewTick_WeeklyBelowCap_Dispatches`: cap 0.80, used 20, one eligible repo input; the decision dispatches and `Gates.WeeklyKnown` is true. This is what stops the board from showing everything as `weekly-unknown`.

- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'Weekly|DoesNotReadTheQuota'`. Expected: FAIL, undefined names.

- [ ] **Step 3: Implement.**
  - `runTick`: call `readWeekly(ctx, cfg, fetchWeeklyQuota)` just before `dispatch.Evaluate`, pass the reading as `Weekly`. On error, `slog.Warn("dispatch: cannot read weekly Claude usage — all dispatch will be blocked", "error", err)` and continue; the tick still renders and journals.
  - `newPreviewTick`: today's `previewTick` body plus the same reading and the same warning. `memoWeekly` guards its cache with a mutex, since refreshes can overlap.
  - `cockpitSources`: `Preview: newPreviewTick(memoWeekly(fetchWeeklyQuota, time.Minute, time.Now))`. Delete `previewTick` and move its doc comment.

- [ ] **Step 4: Run** `go test -race ./cmd/bridge`. Expected: PASS. If `TestPreflightRefreshRoutesToPicker` fails with a 403 from the real GitHub API, check that it fails the same way without your change and say so in the PR.

- [ ] **Step 5: Commit** `feat(dispatch): read weekly usage in the tick and the preview`.

---

### Task 4: Status output

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/weekly.go`, `cmd/bridge/weekly_test.go`

**Interfaces:**

- Consumes: `readWeekly`, `fetchWeeklyQuota`, `weeklyEnv` (Task 3); `dispatch.NewWeeklyState` (Task 2).
- Produces: `func weeklyStatusLine(s dispatch.WeeklyState, err error) string` in `cmd/bridge/weekly.go`.

- [ ] **Step 1: Write the failing tests.** `TestWeeklyStatusLine_States` is a table over exact strings, with the reset at `2026-12-24T08:00:00Z`:

| state | line |
|---|---|
| zero state | `weekly quota: gate off (budget.weekly_cap not set)` |
| 20 of 0.80 | `weekly quota: used 20.0% of 80.0% cap, resets 2026-12-24T08:00:00Z` |
| 83 of 0.80 | `weekly quota: used 83.0% of 80.0% cap, resets 2026-12-24T08:00:00Z (dispatch blocked)` |
| 0 of 0.80, zero reset | `weekly quota: used 0.0% of 80.0% cap` |
| unknown, `quota.ErrTokenExpired` | `weekly quota: unreadable (Claude OAuth token expired), dispatch blocked` |

  Then through `runDispatchStatus`:

  - `TestRunDispatchStatus_WeeklyOff_MakesNoCall`: `weeklyEnv(t, "0", 20)`; output has the gate-off line and the counter is 0.
  - `TestRunDispatchStatusJSON_Weekly_CarriesFields`: `weeklyEnv(t, "0.80", 83)`; JSON has `weekly_gate_active` true, `weekly_known` true, `weekly_used_percent` 83, `weekly_cap_percent` 80 (within 1e-9), `weekly_resets_at` `2026-12-24T08:00:00Z`, and no `weekly_error` key.
  - `TestRunDispatchStatusJSON_WeeklyUnreadable_NamesTheCause`: credentials path absent; `weekly_known` false, `weekly_error` contains `no Claude OAuth credentials`, and the command returns no error.

- [ ] **Step 2: Run** `go test ./cmd/bridge -run Weekly`. Expected: FAIL.

- [ ] **Step 3: Implement.** Print the line directly after the `budget rung:` line. The reset is formatted with `time.RFC3339` in the location the state carries; `runDispatchStatus` converts it with `.Local()` first for the text output only. Add the six fields to the JSON struct, `weekly_resets_at` with `omitzero` and `weekly_error` with `omitempty`. Correct the doc comment on `runDispatchStatus`: its only network call is the weekly reading, and only while the gate is on.

- [ ] **Step 4: Run** `go test -race ./cmd/bridge`. Expected: PASS.

- [ ] **Step 5: Commit** `feat(dispatch): show weekly usage in dispatch status`.

---

### Task 5: Documentation

**Files:** `docs/dispatch.md`, `CHANGELOG.md`

- [ ] **Step 1: `docs/dispatch.md`.** Add a "Weekly quota gate" section after "Usage-budget rung" that covers:
  - What it reads, that the figure is account-wide, and that `weekly_scoped` is not bounded.
  - That it applies in every window, to every lane and to retries.
  - Both skip reasons, and that it fails closed.
  - That bridge reads the token and never refreshes it, so an expired token blocks dispatch until Claude Code runs on the host again. The endpoint is undocumented and can change. Setting `weekly_cap` to `0` is the way out in both cases.
  - That several dispatches in one tick share one reading, and that the cockpit preview uses the current reading even for a window after the reset.
  - The arming steps, in this order: `bridge dispatch pause`; set `budget.weekly_cap`; run `bridge dispatch status` and compare the percentage with "weekly" in `/usage`; continue only if they agree; `bridge dispatch resume`. Say why: a reading in the wrong unit would leave the gate open.

  Then update the existing text: "Caps" becomes five bounds with the weekly gate first (also "All four must pass"), the config example and table gain `budget.weekly_cap`, and "Calibration" no longer says that no API reports remaining headroom. It now says the session rung does not use the endpoint.

- [ ] **Step 2: `CHANGELOG.md`.** Under `[Unreleased]` / `Added`: the gate, its key, that it is off by default, both skip reasons and `(#320)`.

- [ ] **Step 3: Run the full gate** from Global Constraints. Expected: all clean.

- [ ] **Step 4: Commit** `docs(dispatch): document the weekly quota gate`.
