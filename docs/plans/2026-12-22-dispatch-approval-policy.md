# Dispatch Approval Policy Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A lane with `"approval": "approve"` holds its enriched issues until a person approves the current plan, from an inbox card or by label (#370).

**Architecture:** `internal/dispatch` gains a pure approval gate that runs on fresh candidates after lane assignment. `internal/forge` reads when a label was added and when the body was last edited. `cmd/bridge` feeds the gate and records waiting issues as labels. The cockpit turns that label into an `approval` card, and one guarded endpoint handles Approve and Park. Tasks 1-3 work without Tasks 4-6 (approve by adding the label on GitHub).

**Tech Stack:** Go stdlib, `testing`, `httptest`; Svelte 5, vitest, @testing-library/svelte.

**Spec:** `docs/specs/2026-12-17-dispatch-approval-policy-design.md`

## Global Constraints

- `approval` values: `auto` (also when absent) and `approve`. Anything else is a config load error naming the lane. Default is `auto`.
- Labels, exactly: `dispatch:awaiting-approval`, `dispatch:approved`, `parked`.
- Skip reasons, exactly: `awaiting approval`, `awaiting approval: plan changed`, `approval unreadable`.
- An approval counts only if the label was added strictly after the last body edit.
- Approval never dispatches and never bypasses window, budget or caps. Retries are exempt from the gate.
- No writes from `--dry-run`, the cockpit preview or a `dry_run` lane.
- `dispatch.Eligible` is not changed.
- `GET /api/inbox` is open: it never carries the issue body, only its hash.
- Forge error details go to `slog`, never into a response body.
- No new Go or npm modules. Hand-rolled fakes only.
- Find code by symbol name; line numbers drift. If #498 has landed, get the client per owner through its resolver instead of `clientFor("github")`, and pass `owner` to `ResolveLane`. If #439 has landed, keep its gate ahead of this one.
- Gates: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`, and in `web/`: `npx vitest run`.

## Review Focus

- **Autonomous `approve` lane whose repo fails the agent.yml gate:** still needs approval in the lane it falls to. Pinned in Task 1.
- **Plan edited between opening the dialog and confirming:** 409 `plan changed`, no label written. Pinned in Tasks 5 and 6.
- **Approving again after an edit:** the label is removed and re-added, so a new event exists. Pinned in Task 5.
- **Label write fails for one waiting issue:** the other issues are still recorded, and dispatches are still booked. Pinned in Task 3.
- **Second tick on an issue already waiting:** no label call, no comment. Pinned in Task 3.

---

### Task 1: dispatch — lane field, config check and the pure gate

**Files:** `internal/dispatch/types.go`, `internal/dispatch/config.go`, `internal/dispatch/config_test.go`, `internal/dispatch/lane.go`, `internal/dispatch/lane_test.go`, `internal/dispatch/tick.go`, `internal/dispatch/caps.go`, `internal/dispatch/approval.go`, `internal/dispatch/approval_test.go`, `internal/dispatch/evaluate.go`, `internal/dispatch/evaluate_test.go`

**Interfaces:**
- Produces:
  - `Lane.Approval string` with tag `json:"approval,omitempty"`; constants `ApprovalAuto = "auto"`, `ApprovalApprove = "approve"`; `func (l Lane) NeedsApproval() bool`.
  - `LabelAwaitingApproval = "dispatch:awaiting-approval"`, `LabelApproved = "dispatch:approved"`.
  - `type PlanApproval string` with `PlanApproved = "approved"`, `PlanOutdated = "outdated"`.
  - `func ApprovalState(labeled, edited time.Time) PlanApproval`
  - `RepoInput.Approvals map[int]PlanApproval`, keyed by issue number. A labelled issue missing from it is unreadable.
  - `Decision.AwaitingApproval bool`
  - `func ApprovalTargets(r RepoInput) []int`: numbers of the repo's `Eligible` issues carrying `LabelApproved`.
  - `func ApplyApprovalGate(cs []Candidate, repos []RepoInput) ([]Candidate, []Decision)`

- [ ] **Step 1: Write the failing tests**

`approval_test.go`:

```go
func TestApprovalState_LabelVersusEdit_Table(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name            string
		labeled, edited time.Time
		want            PlanApproval
	}{
		{"never edited", at, time.Time{}, PlanApproved},
		{"labelled after the edit", at.Add(time.Second), at, PlanApproved},
		{"same second", at, at, PlanOutdated},
		{"edited after the label", at, at.Add(time.Second), PlanOutdated},
		{"no label event found", time.Time{}, time.Time{}, PlanOutdated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ApprovalState(tc.labeled, tc.edited); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApplyApprovalGate_LaneAndLabel_Table(t *testing.T) {
	cases := []struct {
		name, approval string
		labels         []string
		approvals      map[int]PlanApproval
		wantReason     string // "" = kept
		wantAwaiting   bool
	}{
		{"absent is auto", "", nil, nil, "", false},
		{"auto", ApprovalAuto, nil, nil, "", false},
		{"approve, no label", ApprovalApprove, nil, nil, "awaiting approval", true},
		{"approve, approved", ApprovalApprove, []string{LabelApproved},
			map[int]PlanApproval{1: PlanApproved}, "", false},
		{"approve, outdated", ApprovalApprove, []string{LabelApproved},
			map[int]PlanApproval{1: PlanOutdated}, "awaiting approval: plan changed", true},
		{"approve, unreadable", ApprovalApprove, []string{LabelApproved}, nil, "approval unreadable", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Candidate{Owner: "o", Repo: "r", Issue: forge.Issue{Number: 1, Labels: tc.labels},
				Lane: Lane{Name: "l", Approval: tc.approval}}
			keep, skips := ApplyApprovalGate([]Candidate{c},
				[]RepoInput{{Owner: "o", Name: "r", Approvals: tc.approvals}})
			if tc.wantReason == "" {
				if len(keep) != 1 || len(skips) != 0 {
					t.Fatalf("keep=%v skips=%v, want kept", keep, skips)
				}
				return
			}
			if len(keep) != 0 || len(skips) != 1 {
				t.Fatalf("keep=%v skips=%v, want one skip", keep, skips)
			}
			if skips[0].Reason != tc.wantReason || skips[0].AwaitingApproval != tc.wantAwaiting {
				t.Errorf("got %q awaiting=%v", skips[0].Reason, skips[0].AwaitingApproval)
			}
		})
	}
}
```

Further tests, same style:

- `TestApprovalTargets_OnlyEligibleLabelledIssues`: of three issues with a plan (labelled; unlabelled; labelled plus `needs-enrichment`) only the first number is returned.
- `lane_test.go`, `TestResolveLane_DowngradeFromApproveLane_StaysApprove`: lanes `{auto, ["game-*"], Autonomous, Approval: approve}` and `{hitl, ["*"]}`, empty gate → name `hitl`, `NeedsApproval()` true. With only the first lane → name `default`, `NeedsApproval()` true. With the gate met → name `auto`. Configured lanes are unchanged afterwards.
- `config_test.go`, `TestLoadConfig_LaneApproval_Table`: `approve`, `auto` and absent load; `"aprove"` returns an error containing both the lane name and `aprove`.
- `evaluate_test.go`, using `evalRepo()` with `nightOnlyConfig()` at `tickAt(22, 0)` and a lane `{Name: "reviewed", Repos: ["*"], Approval: ApprovalApprove}`:
  - `TestEvaluate_ApproveLane_WaitingIssueSpendsNoSlot`: issue 2 carries `LabelApproved` and `Approvals: {2: PlanApproved}` → #1 skipped with `awaiting approval`, #2 dispatched although `per_repo` is 1, and #1's `Candidate.Lane.Name` is `reviewed`.
  - `TestEvaluate_ApproveLane_ManualTickIsGatedToo`: `Mode: GateNone` → nothing dispatched.
  - `TestEvaluate_ApproveLane_RetryIsExempt`: one entry in `Retries` for the repo → it dispatches.

- [ ] **Step 2: Run** `go test ./internal/dispatch` — Expected: FAIL to compile, undefined identifiers.

- [ ] **Step 3: Implement the Interfaces.**
  - `LoadConfig` checks every lane after unmarshalling. On an invalid value it returns `DefaultConfig()` and the error, as it does for malformed JSON: `lane %q: approval %q: want "auto" or "approve"`.
  - `ResolveLane` remembers whether a lane it skipped for the gate needs approval, and sets `Approval` on the returned copy (configured lane and `DefaultLane()` alike).
  - `orderedCandidates` applies the gate to `fresh` after `AssignLanes`, and returns the gate's skips appended to `capped`.

- [ ] **Step 4: Run** `go test -race ./internal/dispatch` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(dispatch): add a per-lane approval gate (#370)`

---

### Task 2: forge — when was the label added, when was the body edited

**Files:** `internal/forge/github_approval.go`, `internal/forge/github_approval_test.go`

**Interfaces:**
- Produces: `func (c *GithubClient) LabelAndEditTimes(ctx context.Context, owner, repo string, number int, label string) (labeled, edited time.Time, err error)`. `labeled` is the newest matching `LabeledEvent`, zero when there is none. `edited` is zero when the body was never edited.

- [ ] **Step 1: Write the failing tests** with `serveJSON`:

```go
func TestGithubLabelAndEditTimes_NewestMatchingEvent(t *testing.T) {
	var uri string
	srv := serveJSON(t, `{"data":{"repository":{"issue":{"lastEditedAt":"2026-12-22T10:00:00Z",
	  "timelineItems":{"nodes":[
	    {"createdAt":"2026-12-20T08:00:00Z","label":{"name":"dispatch:approved"}},
	    {"createdAt":"2026-12-22T11:00:00Z","label":{"name":"dispatch:approved"}},
	    {"createdAt":"2026-12-22T12:00:00Z","label":{"name":"bug"}}]}}}}}`, &uri)

	labeled, edited, err := NewGithubClient("tok", srv.URL).
		LabelAndEditTimes(context.Background(), "o", "r", 5, "dispatch:approved")
	if err != nil {
		t.Fatal(err)
	}
	if uri != "/graphql" {
		t.Errorf("uri = %s", uri)
	}
	if want := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC); !labeled.Equal(want) {
		t.Errorf("labeled = %v, want %v", labeled, want)
	}
	if want := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC); !edited.Equal(want) {
		t.Errorf("edited = %v, want %v", edited, want)
	}
}
```

- `TestGithubLabelAndEditTimes_NeverEditedNoEvent_ZeroTimes`: `"lastEditedAt":null` and empty `nodes` → both zero, no error.
- `TestGithubLabelAndEditTimes_NullIssue_Error`: `{"data":{"repository":{"issue":null}}}` → error. A missing issue must not read as "never edited".

- [ ] **Step 2: Run** `go test ./internal/forge -run LabelAndEditTimes` — Expected: FAIL, method undefined.

- [ ] **Step 3: Implement** through `graphqlPost`, with this query:

```graphql
query($owner:String!, $name:String!, $number:Int!){
  repository(owner:$owner, name:$name){
    issue(number:$number){
      lastEditedAt
      timelineItems(last:100, itemTypes:[LABELED_EVENT]){
        nodes{ ... on LabeledEvent{ createdAt label{ name } } }
      }
    }
  }
}
```

- [ ] **Step 4: Run** `go test -race ./internal/forge` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(forge): read label and body edit times of an issue (#370)`

---

### Task 3: cmd/bridge — feed the gate and record waiting issues

**Files:** `cmd/bridge/dispatch_approval.go`, `cmd/bridge/dispatch_approval_test.go`, `cmd/bridge/dispatch.go`

**Interfaces:**
- Consumes: Task 1's `ApprovalTargets`, `ApprovalState`, `Decision.AwaitingApproval`, labels; Task 2's `LabelAndEditTimes`.
- Produces:
  - `type approvalReader interface` with `LabelAndEditTimes` as in Task 2.
  - `func planApprovals(ctx context.Context, ar approvalReader, in dispatch.RepoInput) map[int]dispatch.PlanApproval`. A failed read is logged and left out of the map.
  - `type approvalWriter interface` with `AddLabels`, `RemoveLabel`, `CommentIssue` as on `GithubClient`.
  - `func recordAwaiting(ctx context.Context, gh approvalWriter, ds []dispatch.Decision)`
  - `func clearAwaiting(ctx context.Context, gh approvalWriter, c dispatch.Candidate)`

- [ ] **Step 1: Write the failing tests** in `dispatch_approval_test.go`. Use a fake writer that records calls as strings (`add o/r#1 dispatch:awaiting-approval`, `remove …`, `comment o/r#1 <body>`) and can fail for one issue number.
  - `TestPlanApprovals_ReadsOnlyTargetsAndDropsFailures`: three eligible issues, two labelled, one of those fails → one map entry, two reads.
  - `TestRecordAwaiting_Table`, asserting the exact call list:

| Decision | Calls |
|---|---|
| awaiting, no labels | add awaiting, comment |
| awaiting, already has the awaiting label | none |
| awaiting, has `dispatch:approved` (outdated) | add awaiting, remove approved, comment |
| awaiting, has both labels | remove approved, comment |
| awaiting, lane `DryRun` | none |
| skip with `AwaitingApproval` false | none |

  - `TestRecordAwaiting_OneIssueFails_OthersStillRecorded`: issue 1's `AddLabels` fails → no comment on 1, issue 2 fully recorded.
  - `TestClearAwaiting_OnlyWhenLabelled`: with the label → one remove; without → no call.
  - `TestRunDispatch_ApproveLane_LabelsAwaitingAndDoesNotDispatch`: copy the server setup of `TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel`, with `dispatch.json` holding a whole-day non-rung window and the lane `{"name":"reviewed","repos":["*"],"approval":"approve"}`. The only label POST for #41 is `["dispatch:awaiting-approval"]`, and the usage ledger is empty.
  - `TestRunDispatch_ApproveLane_DryRunWritesNothing`: same setup, `setDispatchFlags(t, false, true)` → no POST at all, output contains `SKIP (awaiting approval)`.
  - `TestRunDispatch_ApproveLane_ApprovedIssueDispatches`: #41 also carries `dispatch:approved` and `dispatch:awaiting-approval`; `/graphql` answers with a label newer than the edit → labels POST is `["ai-implement"]`, then a DELETE of the awaiting label.

- [ ] **Step 2: Run** `go test ./cmd/bridge -run 'Approv|Awaiting'` — Expected: FAIL, undefined functions.

- [ ] **Step 3: Implement.**
  - `fetchRepoInputs` sets `in.Approvals = planApprovals(ctx, gh, in)` where it fills candidate comments, so `--retry-only` skips it too.
  - `applyDecisionsBooked` calls `clearAwaiting` on a fresh dispatch right after the run is booked.
  - `runTick` calls `recordAwaiting` after `applyDecisionsBooked`, also when that returned an error, and never on `--dry-run`. With no GitHub client it is skipped.
  - Failures in `recordAwaiting` and `clearAwaiting` are `slog.Warn`, never returned. If adding the awaiting label fails, go on to the next issue.
  - Comment texts, with the lane name filled in:

```text
⏸ Waiting for approval before dispatch (lane `reviewed`). Approve it in the cockpit inbox, or add the label `dispatch:approved`.
⏸ The issue changed after its plan was approved, so it needs approval again (lane `reviewed`). Approve it in the cockpit inbox, or add the label `dispatch:approved`.
```

- [ ] **Step 4: Run** `go test -race ./cmd/bridge -run 'Dispatch|Approv|Awaiting|Record'` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(dispatch): hold and label issues that await approval (#370)`

---

### Task 4: cockpit — approval card and matching preview

**Files:** `internal/cockpit/inbox.go`, `internal/cockpit/inbox_test.go`, `internal/cockpit/board.go`, `internal/cockpit/collector.go`, `internal/cockpit/collector_test.go`, `cmd/bridge/pipeline.go`

**Interfaces:**
- Consumes: Task 1's labels and `RepoInput.Approvals`; Task 3's `planApprovals`.
- Produces:
  - `CardApproval = "approval"`; `InboxCard.BodySHA string` with tag `json:"bodySha,omitempty"`, set on approval cards only.
  - `func BodySHA(body string) string`: lower-case hex SHA-256.
  - `RepoData.Approvals map[int]dispatch.PlanApproval`
  - `Sources.Approvals func(ctx context.Context, r core.Repo, in dispatch.RepoInput) map[int]dispatch.PlanApproval`; may be nil.
  - `func (c *Collector) ApprovalCard(owner, name string, number int) (InboxCard, bool)`

- [ ] **Step 1: Write the failing tests**
  - `inbox_test.go`, `TestBuildInbox_ApprovalCard_Table`. Issues have body `readyBody` and the awaiting label unless stated:

| Case | Result |
|---|---|
| awaiting label | card, kind `approval`, reason `awaiting approval`, `BodySHA(readyBody)`, `Since` = issue `Updated` |
| awaiting label, comments never read | same card |
| plus `dispatch:approved` | no card |
| plus `needs-enrichment` | no card |
| plus `parked` | parked entry, no approval card |
| plus `ai-implement` | not an approval card |
| open PR closes it | no card |
| repo not wired | no card |

  - `TestBuildInbox_ApprovalCard_SortsWithStoppedRuns`: after a `review blocked` card, before a retry card.
  - `TestInboxCard_JSON_NoBody`: a marshalled approval card contains `bodySha` and not the body text `## Implementation Plan`.
  - `collector_test.go`:
    - `TestCollector_Approvals_ReachThePreview`: a `Sources.Approvals` returning `{1: PlanApproved}` and a `Preview` that captures its input → the captured `RepoInput.Approvals[1]` is `PlanApproved`. With `Approvals` nil, collecting does not panic.
    - `TestCollector_ApprovalCard_OnlyApprovalKind`: found for an awaiting issue; false for a parked issue and for an unknown number.
    - `TestCollector_IssueDetail_AwaitingIssue_Served`: the detail of an awaiting issue returns no error.

- [ ] **Step 2: Run** `go test ./internal/cockpit` — Expected: FAIL to compile.

- [ ] **Step 3: Implement.**
  - Add `dispatch.LabelAwaitingApproval` to `inboxLabels`.
  - `classify` tries the approval card right after the candidate check, before it looks at comments. The card needs the awaiting label, no `LabelApproved`, and `dispatch.Eligible(i, dispatch.ActiveMilestone(rd.Milestones), rd.PRs)`.
  - `urgency` returns 2 for `CardApproval`, checked before its `Kind != CardHuman` rule.
  - `fetchIssues` fills `rd.Approvals` after `RedPRs`, and `dispatchInputs` passes it on.
  - `cockpitSources` wires `Approvals` to `planApprovals` with the repo owner's client, like `RedPRs`.

- [ ] **Step 4: Run** `go test -race ./internal/cockpit ./cmd/bridge -run 'Inbox|Collector|Pipeline|Board'` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(cockpit): show plans awaiting approval in the inbox (#370)`

---

### Task 5: api and serve — Approve and Park

**Files:** `internal/api/inbox.go`, `internal/api/approval.go`, `internal/api/approval_test.go`, `cmd/bridge/approval.go`, `cmd/bridge/approval_test.go`, `cmd/bridge/serve.go`, `cmd/bridge/serve_test.go`

**Interfaces:**
- Consumes: Task 4's `ApprovalCard`, `CardApproval`, `BodySHA`; existing `mergeRepo`, `repoClient`, `repoRefusalStatus`, `maxLaunchBody`, `repoIsOwnerName`.
- Produces in `internal/api`:
  - `type ApprovalRequest struct { Repo string; Number int; BodySHA string; Decision string }`, JSON `repo`, `number`, `bodySha`, `decision`.
  - `DecisionApprove = "approve"`, `DecisionPark = "park"`
  - `type ApprovalResult struct { Decision string }`, JSON `decision`.
  - `type ErrApprovalRefused struct{ Reason string }`; `var ErrApprovalUnsupported = errors.New("approval is not supported for this forge")`
  - `InboxHandler.Decide func(ctx context.Context, req ApprovalRequest) (ApprovalResult, error)`; `func (h *InboxHandler) ApprovalHandler() http.Handler`
- Produces in `cmd/bridge`:
  - `type approvalCards interface { ApprovalCard(owner, name string, number int) (cockpit.InboxCard, bool) }`
  - `func decideApproval(ctx context.Context, cards approvalCards, repos func() ([]core.Repo, error), resolve clientResolver, req api.ApprovalRequest) (api.ApprovalResult, error)`

- [ ] **Step 1: Write the failing tests**
  - `approval_test.go` in `internal/api`, modelled on `TestMergeHandler_StatusMapping_Table`:

| Input | Status, error |
|---|---|
| success | 200 `{"decision":"approve"}` |
| `ErrApprovalRefused{"plan changed"}` | 409 `plan changed` |
| `ErrUnknownRepo` | 409 `not on the inbox` |
| `ErrNoToken` | 422, its text |
| `ErrApprovalUnsupported` | 422, its text |
| any other error | 502 `forge call failed` |
| GET | 405, `Allow: POST` |
| malformed JSON | 400 `invalid JSON body` |
| `repo` without owner | 400 `repo must be owner/name` |
| `number` 0 | 400 `number must be positive` |
| `bodySha` not 64 lower-case hex | 400 `bodySha must be a SHA-256 hex digest` |
| `decision` `"yes"` | 400 `decision must be approve or park` |

  - `approval_test.go` in `cmd/bridge`, `TestDecideApproval_Table`. The fake client serves one live issue and records its writes. Card and live issue share `BodySHA` unless stated:

| Case | Writes, result |
|---|---|
| approve | remove approved, add approved, remove awaiting, comment; `approve` |
| approve, live body differs | none; `ErrApprovalRefused{"plan changed"}` |
| approve, live issue has `needs-enrichment` | none; `ErrApprovalRefused{"needs-enrichment"}` |
| approve, live issue `State: "closed"` | none; `ErrApprovalRefused{"issue is not open"}` |
| approve, adding the label fails | error; awaiting not removed, no comment |
| approve, removing awaiting or commenting fails | still success |
| park | add parked, remove awaiting; `park` |
| park, live body differs | same as park |
| park, already parked | none; `park` |
| no approval card | no forge call; `ErrApprovalRefused{"not on the inbox"}` |
| client without the label methods | `ErrApprovalUnsupported` |

  - `serve_test.go`, `TestInboxRoutes_ApprovalGuarded`: the five guard cases of `TestInboxRoutes_MergeGuarded_ReadsOpen` against `/api/inbox/approval` (503, 401, 401, 403, 200).

- [ ] **Step 2: Run** `go test ./internal/api ./cmd/bridge -run Approval` — Expected: FAIL to compile.

- [ ] **Step 3: Implement.**
  - `decideApproval` checks in this order: card, repo, client, live `GetIssue`, open state. Approve then compares the body hash, then calls `dispatch.Eligible(live, "", nil)` and uses its reason. Milestone and PRs were checked when the card was built, and the tick checks them again.
  - Approve comment: ``✅ Plan approved from the cockpit. The next dispatch tick decides when it runs.``
  - `runServe` sets `Decide` and starts `collector.CollectRepo` on the server context after a success, as `Merge` does. `registerInboxRoutes` adds the exact route behind the merge guard chain; update its "one write" comments.

- [ ] **Step 4: Run** `go test -race ./internal/api ./cmd/bridge` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(serve): approve or park a waiting plan (#370)`

---

### Task 6: web — approval card

**Files:** `web/src/lib/components/ApprovalCard.svelte`, `web/src/lib/components/ApprovalCard.test.js`, `web/src/lib/components/ConfirmDialog.svelte`, `web/src/lib/components/ConfirmDialog.test.js`, `web/src/routes/Inbox.svelte`, `web/src/routes/Inbox.test.js`

**Interfaces:**
- Consumes: Task 4's card JSON (`kind: "approval"`, `bodySha`); Task 5's `POST /api/inbox/approval`; `ensureToken`, `authedPost`, `loadInbox`, `shortRef`.
- Produces: `<ApprovalCard {card} {now} {onopen} />`; `ConfirmDialog` actions `approve-plan` and `park-plan`. These keys leave `park` free for #374.

Layout and texts: `docs/design/dispatch-approval/wireframe.md`.

- [ ] **Step 1: Write the failing tests**
  - `ApprovalCard.test.js`, with the mocks of `MergeCard.test.js`:
    - shows `bridge#351`, the title, `awaiting approval`; `Edit ↗` links to `card.url` with `rel="noopener noreferrer"`.
    - Approve → dialog → confirm posts exactly `['/api/inbox/approval', { repo: 'freaxnx01/bridge', number: 351, bodySha: SHA, decision: 'approve' }, 'tok']`, then `loadInbox` ran, `Approved` is shown and both buttons are gone.
    - Park posts `decision: 'park'` and shows `Parked`.
    - rerender with another `bodySha` while the dialog is open → the post carries the first one.
    - Cancel posts nothing.
    - 409 `plan changed` → alert `Not saved: plan changed`, and `loadInbox` ran.
    - 401 → alert `Token rejected`, and `loadInbox` did not run.
    - tapping the title calls `onopen` once.
  - `ConfirmDialog.test.js`: `approve-plan` has the title `Approve the plan of a/b #5?` and contains `dispatch:approved` and `caps still apply`; `park-plan` has the title `Park a/b #5?` and contains `parked`. Neither contains `paid Claude session`. The confirm buttons read `Approve ▶` and `Park ▶`.
  - `Inbox.test.js`: a card of kind `approval` renders an `Approve` button.

- [ ] **Step 2: Run** `cd web && npm ci && npx vitest run` — Expected: FAIL, component missing.

- [ ] **Step 3: Implement** the component with `MergeCard`'s state machine (`idle`, `confirm`, `working`, `done`, `failed`), its pinned snapshot and its error texts. Buttons are at least 44px high. Add the two dialog actions, and the `approval` branch in `Inbox.svelte`.

- [ ] **Step 4: Run** `cd web && npx vitest run && npx vite build` — Expected: PASS and a clean build. Do not commit `internal/web/dist`.

- [ ] **Step 5: Commit** `feat(web): approval card with Approve, Edit and Park (#370)`

---

### Task 7: docs, changelog and full verification

**Files:** `docs/dispatch.md`, `docs/cockpit.md`, `CHANGELOG.md`

- [ ] **Step 1: `docs/dispatch.md`**
  - Lane field table: a row for `approval` (string, default `auto`).
  - New subsection "Approval policy" under "Autonomy lanes": the config example, the state table of spec section 2, that a downgrade keeps `approve`, that retries are exempt, that `dispatch now` is gated, that the board's Dispatch button and `/gh:implement` are not, and that a body edit (a ticked checkbox too) cancels an approval.
  - Label table: rows for `dispatch:awaiting-approval` and `dispatch:approved`. The `parked` row adds "or a person clicking Park in the cockpit".
  - "When a run fails": the passage saying bridge never writes `parked` now says the **dispatcher** never does; the cockpit does when a person clicks Park.
  - Full config example: `"approval": "auto"` on the `hitl` lane.
- [ ] **Step 2: `docs/cockpit.md`**
  - Candidates list, the "Where an issue lands" table and urgency group 2 mention the approval card.
  - `GET /api/inbox`: kind `approval` and the `bodySha` field.
  - New section `POST /api/inbox/approval` with body, effects and status table from Task 5.
  - Correct "It is read-only" and "The Inbox's only write is Merge".
- [ ] **Step 3: `CHANGELOG.md`**, `[Unreleased]` → `Added`: one entry naming the lane field, the default `auto`, the two labels, the card and the endpoint (#370).
- [ ] **Step 4: Run every gate** from Global Constraints. Expected: all clean. Report any gate that could not run.
- [ ] **Step 5: Commit** `docs(dispatch): document the approval policy (#370)`
