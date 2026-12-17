# Inbox write actions (Retry, Retry with, Park) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add Retry, Retry with (agent/model) and Park actions to the `bridge serve` inbox cards, sharing the timer's re-dispatch path.

**Architecture:** `internal/dispatch` gains `Retry` (extracted from `applyRetry`), a fixed agent/model `Selector` roster and `SwapSelectors`. `internal/api` gains guarded `POST /api/inbox/retry` / `POST /api/inbox/park` and an open `GET /api/inbox/selectors`. `cmd/bridge` wires them to the collector snapshot, a fresh forge re-check, the usage ledger and a repo refresh. The Svelte inbox card gets an action row feeding `ConfirmDialog`.

**Tech Stack:** Go (stdlib `net/http`, `testing`, hand-rolled fakes), Svelte 5 + vitest + @testing-library/svelte.

**Spec:** `docs/superpowers/specs/2026-12-17-serve-inbox-write-actions-design.md`

## Global Constraints

- GitHub only; any other forge → 422.
- Write routes are exact patterns behind `requireTokenConfigured → requireBearer → requireSameOrigin`, like `/api/inbox/merge`.
- Allowed actions: card kind `retry` → Retry only; kind `human` → Retry, Retry with, Park; anything else → 409 `not on the inbox`.
- Retry re-adds `ai-implement` only (not lane labels).
- Redispatch comment reason: `cockpit` for Retry, `cockpit, <agent> <model>` for Retry with (`cockpit, agent:opencode model:glm`; `cockpit, agent:claude` when the model is default). The comment must start with `dispatch.RedispatchCommentPrefix`.
- A fired retry is booked: one `usage.Run{At: now, Repo: <name>, Issue: n, EstUSD: cfg.Budget.MeanRunCostUSD}` via `recordRuns(dispatchLedgerPath(), …)`. Nightly/lane counters untouched. Attempt cap and budget rung not applied.
- Park adds `parked` only — no comment, no label removal.
- Forge error details go to `slog`, never to the client (`502 forge call failed`).
- No new Go modules or npm packages. `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`, `cd web && npx vitest run` all green.

## Review Focus

- Double click / two tabs on one card: the second request while the first runs → 409 `action already in progress` (Task 4 test).
- Snapshot stale, a run started meanwhile: fresh `NextAction` is Wait → 409, no label written (Task 5 test).
- Issue lost `ai-implement` (human removed it) → 409 `not dispatched`, no `ai:retrying` written (Task 5 test).
- Retry with an agent/model pair not in the roster, or a model under the wrong agent → 400 before any forge call (Task 4 test).
- Ledger write fails after the swap fired → 200 with `warning`, not 5xx (Task 5 test).

---

### Task 1: Extract `dispatch.Retry` — one re-dispatch for tick and button

**Files:** `internal/dispatch/retry.go`, `internal/dispatch/retry_test.go`, `cmd/bridge/dispatch_retry.go`

**Interfaces:**
- Produces:
  ```go
  // retrier is the forge surface Retry needs.
  type retrier interface {
      labelSwapper
      CommentIssue(ctx context.Context, owner, repo string, number int, body string) (forge.Comment, error)
  }
  // Retry re-dispatches and posts RedispatchComment(reason). fired is true once
  // the pipeline was triggered: swap completed, or failed at step 4.
  func Retry(ctx context.Context, gh retrier, owner, repo string, number int,
      labels []string, reason string) (fired bool, err error)
  ```

- [ ] **Step 1: Write the failing test** `TestRetry_Table` in `internal/dispatch/retry_test.go`, using a fake that embeds the existing `fakeSwapper` (`redispatch_test.go:13`) plus a recorded `CommentIssue` with an optional error. Cases:
  - all succeed → `fired == true`, `err == nil`, one comment `"Re-dispatched by `+"`bridge dispatch`"+` (retry: cockpit)."` for reason `cockpit`.
  - fail at step 2 (remove `ai-implement`) → `fired == false`, err is `*RedispatchError` with `Step == 2`, no comment.
  - fail at step 4 → `fired == true`, err non-nil, no comment.
  - comment fails → `fired == true`, err wraps the comment error.
- [ ] **Step 2: Run** `go test ./internal/dispatch -run TestRetry_Table` — expected FAIL (`undefined: Retry`).
- [ ] **Step 3: Implement `Retry`** in `internal/dispatch/retry.go` from the body of `applyRetry` (`cmd/bridge/dispatch_retry.go:131-143`); then make `applyRetry` call `dispatch.Retry(ctx, gh, owner, repo, num, d.Candidate.Lane.EffectiveLabels(), d.Candidate.RetryReason)` and keep its `fmt.Errorf("retry %s#%d: %w", …)` wrapping.
- [ ] **Step 4: Run** `go test -race ./internal/dispatch ./cmd/bridge` — expected PASS (existing `dispatch_retry_test.go` unchanged and green).
- [ ] **Step 5: Commit** `refactor(dispatch): extract Retry shared by tick and inbox (#374)`.

### Task 2: Selector roster and `SwapSelectors`

**Files:** `internal/dispatch/selectors.go`, `internal/dispatch/selectors_test.go`

**Interfaces:**
- Produces:
  ```go
  type Selector struct {
      Agent string `json:"agent"`           // "agent:claude" | "agent:opencode"
      Model string `json:"model,omitempty"` // "" = the workflow's default-model
  }
  func Selectors() []Selector                 // fresh copy, roster order below
  func LookupSelector(agent, model string) (Selector, bool)
  func (s Selector) Labels() []string         // [Agent] or [Agent, Model]
  func (s Selector) String() string           // "agent:opencode model:glm" / "agent:claude"
  func SwapSelectors(ctx context.Context, gh labelSwapper, owner, repo string,
      number int, current []string, sel Selector) error
  ```
- Roster, in this order: `agent:claude` with `""`, `model:opus`, `model:sonnet`, `model:haiku`, `model:fable`; `agent:opencode` with `""`, `model:glm`, `model:glm-flash`, `model:minimax-m2`, `model:deepseek-v32`, `model:deepseek-v3`, `model:deepseek-r1`, `model:qwen3-coder`, `model:qwen3-27b`, `model:gemini-flash`, `model:mistral-large`, `model:codestral`, `model:llama-4-maverick`, `model:qwen-coder`. Comment above the list: mirrors agent-workflow `scripts/classify-task.sh`; `model:gpt-oss-120b` is retired and deliberately absent.

- [ ] **Step 1: Write failing tests:**
  - `TestLookupSelector_Table`: `("agent:claude","model:sonnet")` ok; `("agent:opencode","")` ok; `("agent:claude","model:glm")` not ok; `("agent:opencode","model:gpt-oss-120b")` not ok; `("agent:x","")` not ok.
  - `TestSelectors_ReturnsCopy`: mutating the returned slice does not change the next `Selectors()` call.
  - `TestSwapSelectors_Table` with `fakeSwapper`: current `["ai-implement","agent:claude","model:opus","bug"]`, sel `{agent:opencode, model:glm}` → calls `remove agent:claude`, `remove model:opus`, then one `add [agent:opencode model:glm]`; `ai-implement` and `bug` never touched. Current already holding `agent:opencode` → it is not removed, add still sent. A remove error stops before the add and is returned.
- [ ] **Step 2: Run** `go test ./internal/dispatch -run 'Selector'` — expected FAIL (undefined).
- [ ] **Step 3: Implement** in `internal/dispatch/selectors.go`. Selector labels are those with prefix `agent:` or `model:`.
- [ ] **Step 4: Run** `go test -race ./internal/dispatch` — PASS.
- [ ] **Step 5: Commit** `feat(dispatch): agent/model selector roster for inbox Retry with (#374)`.

### Task 3: `Collector.InboxCard` — general snapshot lookup

**Files:** `internal/cockpit/collector.go`, `internal/cockpit/collector_test.go`

**Interfaces:**
- Produces: `func (c *Collector) InboxCard(owner, name string, number int) (InboxCard, bool)` — searches `c.inbox.Cards` (any kind) under `c.mu`; returns a copy (deep-copy `Run` and `Merge` pointers like `MergeCard`, `collector.go:772`).

- [ ] **Step 1: Write failing test** `TestCollector_InboxCard_FindsAnyKind` next to the existing `MergeCard` test: an inbox with a `human` card for `o/a#5` and a `retry` card for `o/a#6` → both found with their kinds; `o/a#7` and a card only in `Waiting` → not found; mutating the returned card's `Run` does not change the snapshot.
- [ ] **Step 2: Run** `go test ./internal/cockpit -run InboxCard` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/cockpit` — PASS.
- [ ] **Step 5: Commit** `feat(cockpit): look up any inbox card in the snapshot (#374)`.

### Task 4: API handlers — retry, park, selectors

**Files:** `internal/api/inbox_actions.go`, `internal/api/inbox_actions_test.go`, `internal/api/inbox.go`

**Interfaces:**
- Consumes: `dispatch.Selector`, `dispatch.LookupSelector`, `dispatch.Selectors` (Task 2).
- Produces (in `internal/api`):
  ```go
  type RetryRequest struct {
      Repo   string `json:"repo"`
      Number int    `json:"number"`
      Agent  string `json:"agent,omitempty"`
      Model  string `json:"model,omitempty"`
      // Selector is filled by the handler from Agent/Model, nil for a plain Retry.
      Selector *dispatch.Selector `json:"-"`
  }
  type RetryResult struct {
      Retried bool     `json:"retried"`
      Labels  []string `json:"labels"`
      Warning string   `json:"warning,omitempty"`
  }
  type ParkResult struct{ Parked bool `json:"parked"` }
  // ErrNotActionable: bridge refused; Reason is shown verbatim with a 409.
  type ErrNotActionable struct{ Reason string }
  // new InboxHandler fields
  Retry func(ctx context.Context, req RetryRequest) (RetryResult, error)
  Park  func(ctx context.Context, req LaunchRequest) (ParkResult, error)
  // new methods
  func (h *InboxHandler) RetryHandler() http.Handler    // POST only
  func (h *InboxHandler) ParkHandler() http.Handler     // POST only
  func (h *InboxHandler) SelectorsHandler() http.Handler // GET only, writes dispatch.Selectors()
  ```
- Error mapping (both write handlers): `ErrNotActionable` → 409 with its reason; `repoRefusalStatus` cases (unknown repo 409, no token 422, unsupported forge 422 — add `ErrActionUnsupported = errors.New("inbox actions are GitHub-only")` mapped to 422); anything else → log + 502 `forge call failed`. A second request for the same `{repo, number}` while one is running → 409 `action already in progress` (a `sync.Map` field on `InboxHandler`, keyed on `LaunchRequest`, shared by retry and park).

- [ ] **Step 1: Write failing tests** in `internal/api/inbox_actions_test.go` (table-driven, `httptest`, fake funcs):
  - `TestRetryHandler_BadInput_400_Table`: invalid JSON; `number: 0`; `repo: "a"`; `agent: "agent:claude", model: "model:glm"` (`unknown agent/model`); `model` without `agent`. Retry func must not be called.
  - `TestRetryHandler_PlainRetry_PassesNilSelector` and `TestRetryHandler_RetryWith_FillsSelector` (`{agent:opencode, model:glm}` reaches the func as `&Selector{"agent:opencode","model:glm"}`).
  - `TestRetryHandler_StatusMapping_Table`: `ErrNotActionable{"not dispatched"}` → 409 body `not dispatched`; `ErrUnknownRepo` → 409; `ErrNoToken` → 422; `ErrActionUnsupported` → 422; `errors.New("boom")` → 502 `forge call failed` (body must not contain `boom`); success with `Warning` → 200 and the warning in JSON.
  - `TestParkHandler_StatusMapping_Table`: same mapping, success → `{"parked":true}`.
  - `TestInboxActions_Concurrent_409`: Retry func blocks on a channel; a second POST for the same issue → 409 `action already in progress`; a park for the same issue meanwhile → 409 too; a request for another issue proceeds.
  - `TestInboxActions_GET_405` for retry/park; `TestSelectorsHandler_ServesRoster` (GET → 200, first entry `{"agent":"agent:claude"}`; POST → 405).
- [ ] **Step 2: Run** `go test ./internal/api -run 'RetryHandler|ParkHandler|InboxActions|SelectorsHandler'` — FAIL.
- [ ] **Step 3: Implement** in `internal/api/inbox_actions.go`; reuse `decodeLaunchRequest`-style validation and `repoIsOwnerName`; update the `InboxHandler` doc comment in `inbox.go` (merge is no longer the only write).
- [ ] **Step 4: Run** `go test -race ./internal/api` — PASS.
- [ ] **Step 5: Commit** `feat(api): inbox retry, park and selector endpoints (#374)`.

### Task 5: Wire the actions in `serve` (fresh re-check, swap, ledger, refresh)

**Files:** `cmd/bridge/inbox_actions.go`, `cmd/bridge/inbox_actions_test.go`, `cmd/bridge/serve.go`, `cmd/bridge/serve_test.go`, `cmd/bridge/dispatch.go`, `docs/cockpit.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `dispatch.Retry` (Task 1), `dispatch.SwapSelectors`/`Selector` (Task 2), `Collector.InboxCard` (Task 3), `api.RetryRequest`/`RetryResult`/`ParkResult`/`ErrNotActionable`/`ErrActionUnsupported` (Task 4), existing `mergeRepo`, `repoClient`, `recordRuns`, `dispatchLedgerPath`, `loadDispatchConfig`, `dispatch.StateFor`, `dispatch.NextAction`, `runsPerRepo`.
- Produces:
  ```go
  type inboxCards interface {
      InboxCard(owner, name string, number int) (cockpit.InboxCard, bool)
  }
  // inboxWriter is the forge surface the actions use (*forge.GithubClient has it all).
  type inboxWriter interface {
      GetIssue(ctx context.Context, owner, repo string, number int) (forge.Issue, []forge.Comment, error)
      ListWorkflowRuns(ctx context.Context, owner, repo, branch, headSHA string, limit int) ([]forge.WorkflowRun, error)
      ListOpenPullRequests(ctx context.Context, owner, repo string) ([]forge.PullRequest, error)
      AddLabels(ctx context.Context, owner, repo string, number int, labels []string) ([]string, error)
      RemoveLabel(ctx context.Context, owner, repo string, number int, label string) error
      CommentIssue(ctx context.Context, owner, repo string, number int, body string) (forge.Comment, error)
  }
  type inboxActionDeps struct {
      Cards  inboxCards
      Writer func(owner, name string) (inboxWriter, error) // resolves repo + client; maps errors to api.ErrUnknownRepo / ErrNoToken / ErrActionUnsupported
      Book   func(run usage.Run) error                      // recordRuns(dispatchLedgerPath(), …)
      MeanRunCostUSD float64
      Now    func() time.Time
  }
  func retryInboxCard(ctx context.Context, d inboxActionDeps, req api.RetryRequest) (api.RetryResult, error)
  func parkInboxCard(ctx context.Context, d inboxActionDeps, req api.LaunchRequest) (api.ParkResult, error)
  ```
- `retryInboxCard` order: (1) card in snapshot with allowed kind — `retry` + nil Selector, or `human` — else `ErrNotActionable{"not on the inbox"}`; (2) `Writer`; (3) `GetIssue`, `ListWorkflowRuns(…, runsPerRepo)`, `ListOpenPullRequests`; refuse `not dispatched` without `ai-implement`, `retry interrupted` with `ai:retrying`, `state changed: <fresh reason>` when the fresh `NextAction` kind no longer maps to the card's kind; (4) Selector set → `SwapSelectors(…, issue.Labels, *sel)`; (5) `dispatch.Retry(…, []string{dispatch.LabelAIImplement}, reason)`; (6) when fired → `Book`; a Book error becomes `Warning: "run not booked: <err>"`; (7) `Labels` = the labels written.
- `parkInboxCard`: card kind must be `human`; fresh `GetIssue`; `IsParked` already → success without a write; else `AddLabels([parked])`.
- In `serve.go`: set `inboxH.Retry`/`Park` (each followed by `go collector.CollectRepo(ctx, owner, name)` on the server ctx, like Merge); in `registerInboxRoutes` add `/api/inbox/retry` and `/api/inbox/park` behind the merge guard chain and `/api/inbox/selectors` open.
- In `cmd/bridge/dispatch.go:405-408`, extend the `applyDecisions` comment: the dispatcher never writes `agent:*`/`model:*`; the one writer is the inbox's operator-confirmed Retry with (#374).

- [ ] **Step 1: Write failing tests** in `cmd/bridge/inbox_actions_test.go` with a hand-rolled `fakeInboxWriter` (records calls, scripted issue/comments/runs/errors) and a fake `inboxCards`:
  - `TestRetryInboxCard_RetryCard_SwapsCommentsBooks`: retry card, fresh state still ActionRetry → calls `add ai:retrying`, `remove ai-implement`, `add [ai-implement]`, `remove ai:retrying`, comment ending `(retry: cockpit).`; one booked run with `EstUSD == 2.0` (deps value) and `Issue == n`.
  - `TestRetryInboxCard_RetryWith_SwapsSelectorsFirst`: human card, issue has `agent:claude`, selector `{agent:opencode, model:glm}` → `remove agent:claude` and `add [agent:opencode model:glm]` precede `add ai:retrying`; comment `(retry: cockpit, agent:opencode model:glm).`
  - `TestRetryInboxCard_Refusals_Table` (no forge write in any case): card absent; card kind `retry` with a selector; card kind `wait`; issue without `ai-implement` → `not dispatched`; issue with `ai:retrying` → `retry interrupted`; a queued workflow run in flight → reason starts `state changed:`.
  - `TestRetryInboxCard_BookFails_Warns`: Book returns an error → err nil, `Warning` starts `run not booked:`.
  - `TestRetryInboxCard_SwapFailsEarly_NotBooked`: `RemoveLabel ai-implement` errors → error returned, Book not called.
  - `TestParkInboxCard_Table`: human card → `add [parked]`; already `parked` → success, no write; retry card → `ErrNotActionable`.
  - In `serve_test.go`, extend `TestInboxRoutes_MergeGuarded_ReadsOpen` (or add a sibling table) so `/api/inbox/retry` and `/api/inbox/park` get the same five guard cases (503/401/401/403/200) and `GET /api/inbox/selectors` is 200 without a token.
- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'InboxCard|InboxRoutes'` — FAIL.
- [ ] **Step 3: Implement** `cmd/bridge/inbox_actions.go` and the `serve.go` wiring; the `Writer` resolver reuses `mergeRepo` + `repoClient` and type-asserts `inboxWriter` (non-GitHub → `api.ErrActionUnsupported`); `Book` loads the config once at serve start (`loadDispatchConfig`) for `MeanRunCostUSD`.
- [ ] **Step 4: Docs.** `docs/cockpit.md:40`: replace "It is read-only — Retry, Retry with and Park are a follow-up." with a short section on the three actions, the allowed-per-kind table, the fresh re-check, the ledger booking and the roster's agent-workflow origin. `CHANGELOG.md` `[Unreleased]` → `Added`: "Inbox cards: Retry, Retry with (agent/model) and Park (#374)."
- [ ] **Step 5: Run** `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...` — empty / clean / PASS.
- [ ] **Step 6: Commit** `feat(serve): wire inbox Retry, Retry with and Park (#374)`.

### Task 6: Web — card action row, picker, confirm copy

**Files:** `web/src/lib/components/CardActions.svelte`, `web/src/lib/components/CardActions.test.js`, `web/src/lib/components/InboxCard.svelte`, `web/src/lib/components/InboxCard.test.js`, `web/src/lib/components/ConfirmDialog.svelte`, `web/src/lib/components/ConfirmDialog.test.js`

**Interfaces:**
- Consumes: `POST /api/inbox/retry` `{repo, number, agent?, model?}` → `{retried, labels, warning?}`; `POST /api/inbox/park` → `{parked}`; `GET /api/inbox/selectors` → `[{agent, model?}]`; `ensureToken`/`authedPost` (`web/src/lib/auth.js`), `get` (`web/src/lib/api.js`), `loadInbox` (`web/src/lib/stores/inbox.js`).
- Produces: `<CardActions {card} />` rendered by `InboxCard.svelte` below `.links` for kinds `retry` and `human` only. `ConfirmDialog` accepts `action` `retry` | `retry-with` | `park` and, for `retry-with`, `detail = {agent, model}`.

- [ ] **Step 1: Write failing tests:**
  - `CardActions.test.js`: retry card → only a `Retry` button (class `primary`); human card → `Retry`, `Retry with ▾`, and `⋯` which reveals `Park`; Retry → token → ConfirmDialog → `authedPost('/api/inbox/retry', {repo, number})` then `loadInbox`; Retry with → select `opencode · glm` (options built from the mocked selectors GET; label = agent/model without the `agent:`/`model:` prefix, `default` when no model) → posts `{repo, number, agent:'agent:opencode', model:'model:glm'}`; Park posts to `/api/inbox/park`; a 409 shows `Not actionable (<message>)` in a `role="alert"`; success with `warning` shows it next to the ✓.
  - `ConfirmDialog.test.js`: `retry` title `Retry freaxnx01/bridge #412?` and body containing `re-adds` and `ai-implement`, and **not** `paid Claude session`; `retry-with` body names `agent:opencode` and `model:glm`; `park` body contains `Adds` and `parked`.
  - `InboxCard.test.js`: a `wait` card renders no action buttons.
- [ ] **Step 2: Run** `cd web && npx vitest run src/lib/components` — FAIL.
- [ ] **Step 3: Implement.** Copy for the three verbs, verbatim from the spec:
  - retry: "Removes and re-adds `ai-implement`, which starts a new pipeline run (same agent and model). Posts a re-dispatch comment."
  - retry-with: "Replaces the agent/model labels with `<agent>` `<model>`, then re-adds `ai-implement`, which starts a new pipeline run. Posts a re-dispatch comment."
  - park: "Adds `parked`. The dispatcher and the inbox leave the issue alone until the label is removed."
  State machine and error text follow `StuckActions.svelte` (idle | confirm | working | done | failed; 401 `Token rejected`, 403 `Blocked: wrong origin`, 409 `Not actionable (…)`, 422 message). Buttons keep the 44px min height of `.links a`.
- [ ] **Step 4: Run** `cd web && npx vitest run` — PASS; `npm run build` succeeds.
- [ ] **Step 5: Commit** `feat(web): Retry, Retry with and Park on inbox cards (#374)`.

### Task 7: Full verification

**Files:** none (verification only)

- [ ] **Step 1:** `gofmt -l .` → no output; `go vet ./...` clean; `golangci-lint run` clean; `go test -race ./...` PASS; `cd web && npx vitest run` PASS.
- [ ] **Step 2:** Confirm `git diff main --stat` touches only files named in Tasks 1–6.
