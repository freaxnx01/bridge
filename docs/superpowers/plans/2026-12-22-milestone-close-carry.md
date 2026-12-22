# Milestone Close-and-Carry Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One cockpit and API action that moves a milestone's open issues to a target milestone (default `backlog`) and then closes it, on GitHub and Forgejo.

**Architecture:** A `CloseMilestone` call on both forge clients, the ordering and recovery rules in a new package `internal/milestone`, an `api.MilestonesHandler` wired in `cmd/bridge`, and a Svelte area `#milestones`.

**Tech Stack:** Go standard library; Svelte 5 and Vitest (already in `web/`).

**Spec:** `docs/superpowers/specs/2026-12-22-milestone-close-carry-design.md`. Wireframe and flow: `docs/design/milestone-close/`.

## Global Constraints

- No new Go module or npm package; no change to the `go` line in `go.mod`.
- Move issues first, close last. A failed move leaves the milestone open.
- Never create a milestone. Move issues only, never pull requests.
- Forge error detail goes to `slog`, never into a response body.
- No MCP tool, no CLI command, no change to the dispatcher or the collector.
- Tests: stdlib `testing` with hand-rolled fakes. Never edit a test to make it pass.
- Before every commit with Go changes: `gofmt -l .` prints nothing; `go vet ./...` and `golangci-lint run` are clean.
- Do not commit `internal/web/dist` build output.

## Review Focus

- Milestone with more issues than one forge page (Forgejo: 50): all move before the close. Task 2.
- Token without push access, where GitHub answers 200 but drops the change: reported as a failure, milestone stays open. Task 2.
- Same `owner/name` on GitHub and Forgejo: only the requested forge is touched. Task 3.
- Browser closed mid-run: the run still finishes. Task 3.
- Operator switches repo while the first list is loading: the late answer is ignored. Task 4.

---

### Task 1: Close a milestone on both forges

**Files:** `internal/forge/github.go`, `internal/forge/forgejo.go`, `internal/forge/github_test.go`, `internal/forge/forgejo_test.go`

- Modify: `internal/forge/github.go`
- Modify: `internal/forge/forgejo.go`
- Test: `internal/forge/github_test.go`
- Test: `internal/forge/forgejo_test.go`

**Interfaces:**

- Consumes: `milestoneWire.toMilestone(number int) Milestone`, each client's `patch(ctx, path, body, out)`.
- Produces: `func (c *GithubClient) CloseMilestone(ctx context.Context, owner, repo string, milestone int) (Milestone, error)` and the same on `*ForgejoClient`.

- [ ] **Step 1: Write the failing tests**

In `github_test.go`:

```go
func TestGithubCloseMilestone_PatchesStateOnly(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" || r.URL.Path != "/repos/o/r/milestones/5" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"id":900,"number":5,"title":"v2","state":"closed"}`))
	}))
	defer srv.Close()

	m, err := NewGithubClient("T", srv.URL).CloseMilestone(context.Background(), "o", "r", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBody) != 1 || gotBody["state"] != "closed" {
		t.Errorf("body: %+v, want only state=closed", gotBody)
	}
	if m.Number != 5 || m.Title != "v2" || m.State != "closed" {
		t.Errorf("milestone: %+v", m)
	}
}

func TestGithubCloseMilestone_ForgeRefuses_ReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	if _, err := NewGithubClient("T", srv.URL).CloseMilestone(context.Background(), "o", "r", 5); err == nil {
		t.Fatal("want an error on 403")
	}
}
```

In `forgejo_test.go` add `TestForgejoCloseMilestone_PatchesStateOnly` and `TestForgejoCloseMilestone_ForgeRefuses_ReturnsError` with the same assertions, except: path `/api/v1/repos/o/r/milestones/12`, response `{"id":12,"title":"v1","state":"closed"}`, call with `12`, and expect `m.Number == 12` (the id).

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/forge -run CloseMilestone`
Expected: build failure, `CloseMilestone undefined`.

- [ ] **Step 3: Implement both methods**

Place each next to that client's `SetMilestone`. Send `map[string]any{"state": "closed"}`, decode a `milestoneWire`, return `toMilestone(raw.Number)` on GitHub and `toMilestone(raw.ID)` on Forgejo. Each doc comment says which identifier `milestone` is.

- [ ] **Step 4: Run the tests**

Run: `go test -race ./internal/forge`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add internal/forge
git commit -m "feat(forge): close a milestone on GitHub and Forgejo"
```

### Task 2: Carry open issues, then close

**Files:** `internal/milestone/close.go`, `internal/milestone/close_test.go`

- Create: `internal/milestone/close.go`
- Test: `internal/milestone/close_test.go`

**Interfaces:**

- Consumes: `CloseMilestone` from Task 1; existing `ListMilestones(ctx, owner, repo, state string) ([]forge.Milestone, error)`, `ListOpenIssuesInMilestone(ctx, owner, repo string, milestone int) ([]forge.Issue, error)`, `SetMilestone(ctx, owner, repo string, number, milestone int) (forge.Issue, error)`.
- Produces:

```go
package milestone

// Client is what closing a milestone needs from a forge client.
type Client interface {
	ListMilestones(ctx context.Context, owner, repo, state string) ([]forge.Milestone, error)
	ListOpenIssuesInMilestone(ctx context.Context, owner, repo string, milestone int) ([]forge.Issue, error)
	SetMilestone(ctx context.Context, owner, repo string, number, milestone int) (forge.Issue, error)
	CloseMilestone(ctx context.Context, owner, repo string, milestone int) (forge.Milestone, error)
}

// Request names the milestone to close. Target 0 means the backlog milestone.
type Request struct {
	Owner, Repo    string
	Source, Target int
}

// Result is a finished run. Target is "" when nothing moved.
type Result struct {
	Moved  []int
	Target string
}

var (
	ErrNotFound      = errors.New("milestone not found")
	ErrInvalidTarget = errors.New("target must be another open milestone")
	ErrNoTarget      = errors.New("no open backlog milestone: pick a target")
	ErrNotDrained    = errors.New("milestone still lists open issues")
	ErrNotApplied    = errors.New("the forge did not apply the milestone change")
)

// PartialError is a run that stopped after the checks passed. Issue is the
// issue that could not be moved, 0 when another step failed.
type PartialError struct {
	Moved []int
	Issue int
	Err   error
}

func Close(ctx context.Context, c Client, req Request) (Result, error)
```

`*PartialError` implements `Error()` and `Unwrap()`.

- [ ] **Step 1: Write the fake and the failing tests**

The fake keeps real state, so the tests check outcomes and not call scripts:

```go
// fakeForge is a stateful Client: issues maps issue number to milestone number.
type fakeForge struct {
	milestones []forge.Milestone
	issues     map[int]int
	pageSize   int          // 0 = no limit
	failMove   map[int]bool // SetMilestone errors for these issues
	dropMoves  bool         // answers 200 but changes nothing
	stale      bool         // listing keeps returning moved issues
	extra      []forge.Issue // returned by the listing on top, foreign milestone
	failClose  bool
	closed     []int
	writes     int
}
```

Its `ListOpenIssuesInMilestone` returns issues in ascending number order, with `Milestone` set to the source's title. `SetMilestone` returns the issue with the title of the milestone it is in afterwards. Standard fixture: `1 "v1"` open, `6 "Backlog"` open, `7 "v2"` open, `9 "old"` closed.

| Test | Setup | Expect |
|---|---|---|
| `TestClose_NoTarget_UsesBacklogIgnoringCase` | issues 10, 11 in 1; `Source: 1` | `Moved == [10 11]`, `Target == "Backlog"`, both in 6, `closed == [1]` |
| `TestClose_ExplicitTarget_MovesThere` | issue 10 in 1; `Target: 7` | issue 10 in 7, `closed == [1]` |
| `TestClose_MoreThanOnePage_MovesAllBeforeClosing` | 120 issues, `pageSize: 50` | 120 moved, none left in 1, `closed == [1]` |
| `TestClose_NoIssues_ClosesWithoutTarget` | only milestone 1, no issues | no error, `Moved` empty, `Target == ""`, `closed == [1]` |
| `TestClose_ClosedSource_OnlyMoves` | issue 10 in 9; `Source: 9` | issue 10 in 6, `closed` empty, no error |
| `TestClose_StaleListing_DoesNotMoveTwice` | issues 10, 11, `stale: true` | `writes == 3` (two moves, one close), `closed == [1]` |
| `TestClose_ForeignIssueInListing_IsLeftAlone` | `extra` has issue 99 with `Milestone: "12"` | 99 not in `Moved`, `closed == [1]` |

Refusals, one table test `TestClose_Refused_WritesNothing`; each case has issue 10 in milestone 1 and asserts `errors.Is` and `writes == 0`:

| Case | Request | Error |
|---|---|---|
| unknown source | `Source: 99` | `ErrNotFound` |
| unknown target | `Source: 1, Target: 99` | `ErrInvalidTarget` |
| closed target | `Source: 1, Target: 9` | `ErrInvalidTarget` |
| target is the source | `Source: 1, Target: 1` | `ErrInvalidTarget` |
| no backlog milestone | fixture without 6, `Source: 1` | `ErrNoTarget` |
| closing backlog itself | issue 10 in 6, `Source: 6` | `ErrNoTarget` |

Partial runs:

```go
func TestClose_MoveFails_LeavesMilestoneOpenAndRetryFinishes(t *testing.T) {
	f := newFake(map[int]int{10: 1, 11: 1, 12: 1})
	f.failMove = map[int]bool{11: true}
	_, err := Close(context.Background(), f, Request{Owner: "o", Repo: "r", Source: 1})
	var partial *PartialError
	if !errors.As(err, &partial) || partial.Issue != 11 || !slices.Equal(partial.Moved, []int{10}) {
		t.Fatalf("err = %v, want a PartialError at #11 after moving #10", err)
	}
	if len(f.closed) != 0 {
		t.Fatalf("closed %v after a failed move", f.closed)
	}

	f.failMove = nil
	res, err := Close(context.Background(), f, Request{Owner: "o", Repo: "r", Source: 1})
	if err != nil || !slices.Equal(res.Moved, []int{11, 12}) || !slices.Equal(f.closed, []int{1}) {
		t.Fatalf("retry: %+v, %v, closed %v", res, err, f.closed)
	}
}
```

- `TestClose_ForgeDropsTheChange_IsAFailure`: `dropMoves: true`, issue 10. Expect a `*PartialError` with `Issue == 10`, `errors.Is(err, ErrNotApplied)`, `closed` empty.
- `TestClose_CloseFails_ReportsMoved`: `failClose: true`, issue 10. Expect a `*PartialError` with `Issue == 0`, `Moved == [10]`.
- `TestClose_NeverDrains_StopsAtTheRoundLimit`: a fake wrapper whose listing returns one new issue number on every call. Expect `errors.Is(err, ErrNotDrained)` and `closed` empty.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./internal/milestone`
Expected: build failure, `undefined: Close`.

- [ ] **Step 3: Implement `Close`**

Keep `Close` short, with helpers `findMilestone`, `resolveTarget` and `drain`. Constants: `const defaultTarget = "backlog"`, `const maxRounds = 100`.

`resolveTarget` returns nil without an error when `Target` is 0 and no open `backlog` other than the source exists. `drain` works like this:

```text
moved = {}
repeat at most maxRounds times:
    issues = open issues of source, whose Milestone title is the source's, not in moved
    if none: done
    if target is nil: return ErrNoTarget        (always the first round, so nothing was written)
    for each issue: SetMilestone; an error, or a returned title other than the target's, stops with PartialError
return PartialError{Err: ErrNotDrained}
```

A listing error is returned plainly while nothing has moved, and as a `PartialError` with `Issue: 0` after that. Wrap errors with `%w` and the repo, as in `internal/mcp/milestone.go`.

- [ ] **Step 4: Run the tests**

Run: `go test -race ./internal/milestone`
Expected: `ok`.

- [ ] **Step 5: Commit**

```bash
git add internal/milestone
git commit -m "feat(milestone): carry open issues over before closing a milestone"
```

### Task 3: API endpoints

**Files:** `internal/api/milestones.go`, `internal/api/milestones_test.go`, `cmd/bridge/milestones.go`, `cmd/bridge/milestones_test.go`, `cmd/bridge/serve.go`, `docs/cockpit.md`

- Create: `internal/api/milestones.go`
- Create: `cmd/bridge/milestones.go`
- Modify: `cmd/bridge/serve.go`
- Modify: `docs/cockpit.md`
- Test: `internal/api/milestones_test.go`
- Test: `cmd/bridge/milestones_test.go`

**Interfaces:**

- Consumes: `milestone.Close`, `milestone.Client`, its errors and `*milestone.PartialError` (Task 2); existing `api.ErrUnknownRepo`, `api.ErrNoToken`, `repoIsOwnerName`, `maxLaunchBody`, `repoClient`, `errNoForgeClient`, `requireTokenConfigured`, `requireBearer`, `requireSameOrigin`, `requireAllowedOriginIfPresent`, `Collector.CollectRepo`.
- Produces, in `internal/api/milestones.go`:

```go
var ErrMilestonesUnsupported = errors.New("milestones are not supported for this forge")

// MilestoneRepo names a repo including its forge: the same owner/name can
// exist on both.
type MilestoneRepo struct {
	Forge string `json:"forge"`
	Repo  string `json:"repo"` // "owner/name"
}

type MilestoneCloseRequest struct {
	MilestoneRepo
	Milestone int `json:"milestone"`
	Target    int `json:"target,omitempty"` // 0 = the backlog milestone
}

type MilestoneCloseResult struct {
	Moved  []int  `json:"moved"`
	Target string `json:"target"`
	Closed bool   `json:"closed"`
}

type MilestonesHandler struct {
	List  func(ctx context.Context, repo MilestoneRepo) ([]forge.Milestone, error)
	Close func(ctx context.Context, req MilestoneCloseRequest) (milestone.Result, error)

	inflight sync.Map // MilestoneRepo -> struct{}: closes currently running
}

func (h *MilestonesHandler) ListHandler() http.Handler
func (h *MilestonesHandler) CloseHandler() http.Handler
```

- Produces, in `cmd/bridge/milestones.go`:

```go
const milestoneCloseTimeout = 2 * time.Minute

func milestoneClient(repos func() ([]core.Repo, error), resolve clientResolver, ref api.MilestoneRepo) (milestone.Client, core.Repo, error)
func newMilestonesHandler(repos func() ([]core.Repo, error), resolve clientResolver, refresh func(owner, name string)) *api.MilestonesHandler
func registerMilestoneRoutes(mux *http.ServeMux, h *api.MilestonesHandler, token string, origins originAllowlist)
```

- [ ] **Step 1: Write the failing handler tests** in `internal/api/milestones_test.go`

- `TestMilestonesList_KeepsOpenAndStragglers`: `List` returns open `v1` (0 open issues), closed `old` with 2 open issues, closed `done` with 0. The body's `milestones` holds exactly `v1` and `old`, in that order.
- `TestMilestonesList_Empty_IsAnArray`: a nil list answers `{"milestones":[]}`.
- `TestMilestonesClose_Success_ReportsMoved`: result `{Moved: [287 321], Target: "backlog"}` answers 200 and `{"moved":[287,321],"target":"backlog","closed":true}`. Nil `Moved` serializes as `[]`.
- `TestMilestones_BadInput_400`: for the GET, missing `forge` and `repo=x`; for the POST, invalid JSON, empty `forge`, `repo` of `x`, `milestone` 0, `target` -1. The funcs must not be called.
- `TestMilestones_WrongMethod_405`: POST on the list (`Allow: GET`) and GET on the close (`Allow: POST`).
- `TestMilestonesClose_AlreadyRunning_409`: a `Close` that blocks on a channel; a second request for the same forge and repo gets 409 `a close is already running for this repo`; one for the same `owner/name` on the other forge is let through.
- `TestMilestonesClose_Errors`, a table over the error `Close` returns:

| Error | Status | Message |
|---|---|---|
| `ErrUnknownRepo` | 404 | `unknown repo` |
| `milestone.ErrNotFound` | 404 | `milestone not found` |
| `milestone.ErrInvalidTarget` | 409 | its text |
| `milestone.ErrNoTarget` | 409 | its text |
| `ErrNoToken` | 422 | its text |
| `ErrMilestonesUnsupported` | 422 | its text |
| `&milestone.PartialError{Moved: []int{1, 2}, Issue: 7, Err: errors.New("secret detail")}` | 502 | `moved 2 issues, then #7 failed; the milestone was not closed. Run it again to continue.` |
| `&milestone.PartialError{Moved: []int{1, 2}, Err: errors.New("secret detail")}` | 502 | `moved 2 issues, but the milestone could not be closed. Run it again to continue.` |
| `errors.New("secret detail")` | 502 | `forge call failed` |

Wrap each error with `fmt.Errorf("x: %w", err)`, and assert that no body contains `secret detail`. Write `1 issue` for one moved issue. List errors use the same mapping.

- [ ] **Step 2: Write the failing wiring tests** in `cmd/bridge/milestones_test.go`

- `TestMilestoneRoutes_Guards`: the case table of `TestOverviewRoute_GuardedLikeTheDataRoutes` for `GET /api/milestones?forge=github&repo=o/r`, and for `POST /api/milestones/close` the merge table in `serve_test.go` plus `{"no origin", "secret", "", "Bearer secret", 403}`. Assert that the func is reached only on 200.
- `TestMilestoneClient_SameNameOnBothForges_PicksTheRequestedOne`: repos `github o/r` and `forgejo o/r`; a resolver that records the forge name; asking for `forgejo` resolves `forgejo` only.
- `TestMilestoneClient_Refusals`: unknown repo gives `api.ErrUnknownRepo`; forge `ado` gives `api.ErrMilestonesUnsupported`, also when the resolver returns nil; `github` with a nil client gives `api.ErrNoToken`.
- `TestMilestonesHandler_RequestCancelled_StillFinishes`: an `httptest` GitHub API behind `forge.NewGithubClient`, with source 1, `backlog` 6 and one issue. Send the POST with an already-cancelled request context. Expect 200, both PATCH calls seen, and `refresh` called with `o`, `r`.
- `TestMilestonesHandler_PartialFailure_StillRefreshes`: the issue PATCH answers 500. Expect 502, no milestone PATCH, and `refresh` called.

- [ ] **Step 3: Run them and see them fail**

Run: `go test ./internal/api ./cmd/bridge -run Milestone`
Expected: build failures for the undefined names.

- [ ] **Step 4: Implement the handler and the wiring**

- The list handler filters to `State == "open" || OpenIssues > 0`.
- Do not reuse `repoRefusalStatus`: its wording is about the inbox and merging.
- Log every 502 with `slog.Error`, carrying forge, repo, milestone and the error. Log a success with `slog.Info` and the number moved.
- `milestoneClient` matches forge, owner and name, then checks `boardForge`, then resolves the client, then asserts `milestone.Client`.
- The `Close` func runs on `context.WithTimeout(context.WithoutCancel(ctx), milestoneCloseTimeout)` and calls `refresh` after `milestone.Close` returns, with or without an error. It does not call `refresh` when `milestoneClient` refused.
- In `runServe`, after `registerInboxRoutes`:

```go
	registerMilestoneRoutes(apiMux, newMilestonesHandler(reposWithMeta, clients, func(owner, name string) {
		// On the server ctx: the refresh must outlive the request.
		go collector.CollectRepo(ctx, owner, name)
	}), apiToken, origins)
```

- [ ] **Step 5: Document both endpoints in `docs/cockpit.md`**

Add `### GET /api/milestones?forge=<forge>&repo=owner/name` and `### POST /api/milestones/close` after the inbox diff section, with the bodies and the status table from the spec. State that open pull requests stay, that the count includes them, and that a retry continues. In **Auth**, add that `GET /api/milestones` is guarded like `GET /api/overview`. The API intro says only the inbox diff needs the token among the reads; correct that sentence so it points to **Auth** for the guarded reads.

- [ ] **Step 6: Run the tests**

Run: `go test -race ./internal/api ./internal/milestone ./cmd/bridge`
Expected: `ok` for all three.

- [ ] **Step 7: Commit**

```bash
git add internal/api cmd/bridge docs/cockpit.md
git commit -m "feat(serve): add API to close a milestone and carry its issues"
```

### Task 4: Milestones area in the cockpit

**Files:** `web/src/routes/Milestones.svelte`, `web/src/routes/Milestones.test.js`, `web/src/lib/components/MilestoneCloseDialog.svelte`, `web/src/lib/components/MilestoneCloseDialog.test.js`, `web/src/lib/route.js`, `web/src/lib/route.test.js`, `web/src/lib/components/Header.svelte`, `web/src/App.svelte`, `web/src/App.test.js`, `docs/cockpit.md`, `CHANGELOG.md`

- Create: `web/src/routes/Milestones.svelte`
- Create: `web/src/lib/components/MilestoneCloseDialog.svelte`
- Modify: `web/src/lib/route.js`
- Modify: `web/src/lib/components/Header.svelte`
- Modify: `web/src/App.svelte`
- Modify: `docs/cockpit.md`
- Modify: `CHANGELOG.md`
- Test: `web/src/routes/Milestones.test.js`
- Test: `web/src/lib/components/MilestoneCloseDialog.test.js`
- Test: `web/src/lib/route.test.js`
- Test: `web/src/App.test.js`

**Interfaces:**

- Consumes: the two endpoints of Task 3. A milestone is `{number, title, state, due_on?, open_issues, closed_issues}`; `due_on` is absent when unset. Existing `ensureToken`, `authedGet(path, token)`, `authedPost(path, body, token)`, the stores `repos` (`{forge, owner, name}`) and `repoFilter`, `matches(filter, item)`, `repoKey(item)`.
- Produces: `MilestoneCloseDialog` with props `{ milestone, milestones, onconfirm, oncancel }`; `onconfirm(target)` gets a milestone number, or `null` when nothing has to move.

- [ ] **Step 1: Install the web dependencies**

Run: `cd web && npm ci`
Expected: exits 0 and leaves `package-lock.json` unchanged.

- [ ] **Step 2: Write the failing dialog tests** (`MilestoneCloseDialog.test.js`)

Fixture: `v1` (1, open, due `2026-12-31T00:00:00Z`, 5 open), `Backlog` (6, open, 43 open), `old` (9, closed, 2 open).

- The title is `Close v1?`; the target dropdown offers `Backlog` only (never the source, never a closed one) and has it preselected; confirming calls `onconfirm(6)`.
- Without a backlog milestone but with an open `v2` (7), nothing is preselected and Confirm is disabled until `v2` is chosen; then `onconfirm(7)`.
- With `open_issues: 0`: no dropdown, `It has no open issues.` is shown, confirming calls `onconfirm(null)`.
- The text `The forge counts 5 open items, pull requests included. Issues move; pull requests stay.` is shown.
- The dispatcher warning (`/no longer filters this repo by milestone/`) is shown for `v1` above. It is not shown when another open milestone has a `due_on`, when the source has none, or when the source is closed.
- For `old` the title is `Move open issues out of old?` and the button reads `Move ▶`.
- Escape and Cancel call `oncancel` and never `onconfirm`.

- [ ] **Step 3: Write the failing page tests** (`Milestones.test.js`)

Mock `../lib/auth.js` and `../lib/stores/sse.js` the way `StuckActions.test.js` does; fill the `repos` store with `github o/a`, `forgejo o/a`, `github o/b` and `ado o/c`.

- Before a repo is picked, `Pick a repo to see its milestones.` is shown and `authedGet` was not called.
- The dropdown has the options `github · o/a`, `forgejo · o/a`, `github · o/b`, and no `ado`. With the repo filter set to forge `forgejo` only `forgejo · o/a` remains.
- Picking `forgejo · o/a` calls `authedGet('/api/milestones?forge=forgejo&repo=o%2Fa', 'tok')` and lists title, due date (`2026-12-31`, or `–`), open and closed counts.
- An empty list shows `No open milestones.`
- Closing posts `/api/milestones/close` with `{forge: 'forgejo', repo: 'o/a', milestone: 1, target: 6}`, then shows `Moved 5 issues to Backlog · v1 is closed` for an answer with five numbers in `moved`, and loads the list again. With `moved: []` the text is `v1 is closed`. With `onconfirm(null)` the body has no `target` key.
- A 502 shows the server's message with role `alert` and loads the list again. A 401 shows `Token rejected`, a 403 `Blocked: wrong origin`.
- Late answer: pick `o/a` (its promise stays pending), pick `github · o/b` (resolves with `b1`), then resolve `o/a` with `a1`. Only `b1` is shown.
- When the user declines the token prompt (`ensureToken` resolves `null`), no request is made and the page says `An API token is needed to read milestones.`

In `route.test.js` add `['#milestones', 'milestones']` to the first table. In `App.test.js` add a test that `#milestones` shows `Pick a repo to see its milestones.` and that the header has a link `Milestones` with `aria-current="page"`.

- [ ] **Step 4: Run them and see them fail**

Run: `cd web && npx vitest --run`
Expected: the new tests fail, all others pass.

- [ ] **Step 5: Build the shell, then the behaviour**

- `route.js`: add `'milestones'` to `views` and to the comment above it.
- `Header.svelte`: a link after Pipeline, in the same form as the others.
- `App.svelte`: import and render `<Milestones />`; the repo filter bar stays visible for this area.
- `Milestones.svelte`: layout as in the wireframe, with a `<label>` for the dropdown and the table inside a wrapper with `overflow-x: auto`. A request counter drops late answers. Buttons are disabled while a close runs. Picking another repo clears the result line; the reload after a close keeps it. Show the due date as the first ten characters of `due_on`, so the browser's time zone cannot shift the day.
- `MilestoneCloseDialog.svelte`: its own component with the existing `.backdrop`/`.dialog` classes. Do not extend `ConfirmDialog`: it is tied to an issue number and announces a paid Claude session by default. Focus the dialog on mount.
- Warning text: `This is the only open milestone with a due date. Once it is closed, the dispatcher no longer filters this repo by milestone, so any ready issue can be dispatched.`

- [ ] **Step 6: Run the tests and the build**

Run: `cd web && npx vitest --run && npm run build`
Expected: all tests pass and the build succeeds. Then `git status --short` must show no build output under `internal/web/dist`.

- [ ] **Step 7: Update the docs**

`docs/cockpit.md`: add `#milestones` to the URL table, and a short **Milestones area** section: what the action does, that pull requests stay, that closed milestones with leftovers are listed, and the dispatcher warning. `CHANGELOG.md`, under `[Unreleased]` / `Added`:

```markdown
- Cockpit **Milestones** area (`#milestones`) and `POST /api/milestones/close`:
  close a milestone and move its open issues to another one, `backlog` by
  default, on GitHub and Forgejo. Issues move first and the milestone is closed
  last, so a run that fails halfway can simply be repeated. Open pull requests
  keep their milestone. (#361)
```

- [ ] **Step 8: Run the full suite**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, everything else clean.

- [ ] **Step 9: Commit**

```bash
git add web/src docs/cockpit.md CHANGELOG.md
git commit -m "feat(webui): close a milestone and carry its open issues"
```
