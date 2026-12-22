# Dispatch per-owner GitHub token Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `bridge dispatch` resolves its GitHub client per repo owner, like the MCP surface does, and a newly reachable owner only dispatches the repos a lane lists by `owner/name` (#498).

**Architecture:** `internal/dispatch` learns owner-qualified lane patterns and keys the
autonomous-lane gate by `owner/name`. `internal/dispatchrun` keys its gate memo the same
way. `cmd/bridge` gets a per-tick, per-owner client resolver that falls back to the env
`GH_TOKEN` and marks owners reached with a different token as "new". Every dispatch-path
`clientFor("github")` moves onto that resolver.

**Tech Stack:** Go stdlib, `testing`, `httptest`, `log/slog`, `direnv` (through `internal/remote`).

**Spec:** `docs/specs/2026-12-22-dispatch-per-owner-token-design.md`

## Global Constraints

- The token lookup is `remote.GitHubToken(roots, owner)`, the one `clientForMCP` uses. Do not add another token source or another place a token is stored.
- No log line, error or test failure message contains a token. Log forge, owner and repo only.
- The env `GH_TOKEN` / `BRIDGE_GITHUB_API` path keeps working unchanged for owners with no `.envrc` token.
- A new owner is never matched by a bare pattern (including `*`) or by `DefaultLane()`.
- Test fixtures use placeholder owners `alice` and `bob`. No real second-account owner or repo name appears anywhere in this repo.
- No new modules, no testify. Hand-rolled fakes.
- Find code by symbol name, not by line number.
- Gates: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`.

## Review Focus

- **Two owners, same repo name, one opted into ai-merge:** the other must not inherit `gate=true`. Pinned in Tasks 1 and 2.
- **Host with no `.envrc` for any owner (only `dispatch.env`):** behaves exactly as before, every repo dispatchable through the default lane. Pinned in Task 3 (`envFallback`) and kept by the existing `applyDecisions` tests in Task 4.
- **New owner listed only by a bare `*` lane:** not dispatched, and not shown on the cockpit preview. Pinned in Tasks 1 and 4.
- **Owner with no token at all while another owner has one:** skipped with a log line, the other still dispatches. Pinned in Task 4.
- **Retry or label write on a second-owner repo:** uses that owner's token, not the env token. Pinned in Task 4.

---

### Task 1: dispatch — owner-qualified lane patterns and an owner-keyed gate

**Files:** `internal/dispatch/lane.go`, `internal/dispatch/tick.go`, `internal/dispatch/evaluate.go`, `internal/dispatch/lane_test.go`, `internal/dispatch/tick_test.go`, `internal/dispatchrun/gate.go`

**Interfaces:**
- Produces:
  - `func RepoKey(owner, name string) string` returns `owner + "/" + name`.
  - `GateState` stays `map[string]bool`, now keyed by `RepoKey(owner, name)`.
  - `func ResolveLane(lanes []Lane, owner, repo string, gate GateState) (Lane, string)`
  - `func AnyAutonomousLaneMatches(lanes []Lane, owner, repo string) bool`
  - `func ListedByOwner(lanes []Lane, owner, repo string) bool` reports whether some configured lane has a pattern containing `/` that matches `RepoKey(owner, repo)`.
  - `CountOpenAgentPRs(repos []RepoInput, bots []string, autonomous func(owner, repo string) bool) (map[string]int, int)`. The returned map stays keyed by bare name.
  - unexported `matchesRepo(patterns []string, owner, repo string) bool`: a pattern containing `/` is `path.Match`ed against `owner/repo`, any other pattern against `repo`.
- `AssignLanes`, `Evaluate`'s autonomous callback and `lanedSkips` pass `Candidate.Owner` through.

- [ ] **Step 1: Write the failing tests** in `internal/dispatch/lane_test.go`

```go
func TestMatchesRepo_OwnerQualifiedPattern_MatchesOnlyThatOwner(t *testing.T) {
	cases := []struct {
		pattern, owner, repo string
		want                 bool
	}{
		{"alice/foo", "alice", "foo", true},
		{"alice/foo", "bob", "foo", false},
		{"alice/*", "alice", "anything", true},
		{"foo", "bob", "foo", true}, // bare name keeps matching any owner
		{"*", "bob", "foo", true},
	}
	for _, c := range cases {
		t.Run(c.pattern+"_"+c.owner, func(t *testing.T) {
			if got := matchesRepo([]string{c.pattern}, c.owner, c.repo); got != c.want {
				t.Errorf("matchesRepo(%q, %s/%s) = %v, want %v", c.pattern, c.owner, c.repo, got, c.want)
			}
		})
	}
}

func TestResolveLane_SameNameOtherOwner_DoesNotInheritGate(t *testing.T) {
	lanes := []Lane{{Name: "auto", Repos: []string{"foo"}, Autonomous: true}}
	gate := GateState{RepoKey("alice", "foo"): true}
	if l, _ := ResolveLane(lanes, "alice", "foo", gate); l.Name != "auto" {
		t.Errorf("alice/foo lane = %q, want auto", l.Name)
	}
	if l, _ := ResolveLane(lanes, "bob", "foo", gate); l.Name != "default" {
		t.Errorf("bob/foo lane = %q, want default (gate is per owner)", l.Name)
	}
}

func TestListedByOwner_BarePatternsDoNotCount(t *testing.T) {
	lanes := []Lane{{Name: "hitl", Repos: []string{"*", "foo"}}, {Name: "reviewed", Repos: []string{"bob/bar"}}}
	if ListedByOwner(lanes, "bob", "foo") {
		t.Error("bob/foo listed by bare patterns only, want false")
	}
	if !ListedByOwner(lanes, "bob", "bar") {
		t.Error("bob/bar listed as owner/name, want true")
	}
}
```

Update the existing call sites in `lane_test.go` and `tick_test.go` to the new signatures: add an owner argument (use the owner those tests' candidates already carry, or `"alice"`) and key every `GateState` literal with `RepoKey`. Do not change any expected result.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./internal/dispatch/ -run 'TestMatchesRepo_|TestResolveLane_SameName|TestListedByOwner_'`
Expected: compile failure (new signatures, `RepoKey`/`ListedByOwner` undefined).

- [ ] **Step 3: Implement the Interfaces above** in `lane.go`, then thread the owner through `AssignLanes` (`tick.go`), `CountOpenAgentPRs` (`tick.go`, calls `autonomous(r.Owner, r.Name)`), and the `ResolveLane` calls in `evaluate.go`. Update the `matchesRepo` doc comment to describe both pattern forms.

- [ ] **Step 4: Run the package**

Run: `go test -race ./internal/dispatch/`
Expected: PASS. Then `go build ./...` shows the callers Task 2 fixes (`internal/dispatchrun/gate.go`). Fix only the call there to `AnyAutonomousLaneMatches(lanes, r.Owner, r.Name)` so the tree compiles; Task 2 does the rest.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch internal/dispatchrun/gate.go
git commit -m "fix(dispatch): match lanes by owner/name and key the gate per owner (#498)"
```

### Task 2: dispatchrun — gate memo keyed by owner/name

**Files:** `internal/dispatchrun/gate.go`, `internal/dispatchrun/gate_test.go`

**Interfaces:**
- Consumes: `dispatch.RepoKey`, `dispatch.AnyAutonomousLaneMatches(lanes, owner, repo)` from Task 1.
- Produces: `ResolveGate` keeps its signature. The returned `GateState` and the `lane-gate.json` `repos` map are keyed by `dispatch.RepoKey(r.Owner, r.Name)`. Log lines add `"owner", r.Owner`.

- [ ] **Step 1: Write the failing test** in `gate_test.go` (reuse the file's existing fake fetcher and temp cache path helpers)

```go
func TestResolveGate_TwoOwnersSameName_ReadEachOwnersPolicy(t *testing.T) {
	repos := []dispatch.RepoInput{{Owner: "alice", Name: "foo"}, {Owner: "bob", Name: "foo"}}
	lanes := []dispatch.Lane{{Name: "auto", Repos: []string{"foo"}, Autonomous: true}}
	fetch := func(_ context.Context, owner, _ string) ([]byte, bool, error) {
		if owner == "alice" {
			return []byte("ai-review-ai-merge: true\n"), true, nil
		}
		return []byte("ai-review-ai-merge: false\n"), true, nil
	}
	gate := ResolveGate(context.Background(), repos, lanes, time.Now(), fetch, filepath.Join(t.TempDir(), "g.json"))
	if !gate[dispatch.RepoKey("alice", "foo")] || gate[dispatch.RepoKey("bob", "foo")] {
		t.Errorf("gate = %v, want alice/foo true and bob/foo false", gate)
	}
}
```

Also add `TestResolveGate_BareNameCacheEntry_IsRefetched`: write a cache file with `{"repos":{"foo":{"autonomous":true,"checked_at":<now>}}}`, fetch returns `false`, assert the result for `RepoKey("alice","foo")` is `false` and the fetcher was called once.

Update existing assertions in `gate_test.go` that index the result by bare name to index by `dispatch.RepoKey(owner, name)` for the same repo. Expected values stay the same.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/dispatchrun/ -run TestResolveGate_`
Expected: FAIL (`bob/foo` reads alice's cached/gated answer, or key missing).

- [ ] **Step 3: Key `gate`, `cache.fresh`, and `cache.Repos` by `dispatch.RepoKey(r.Owner, r.Name)`** in `ResolveGate`.

- [ ] **Step 4: Run the package**

Run: `go test -race ./internal/dispatchrun/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatchrun
git commit -m "fix(dispatch): key the lane gate memo by owner/name (#498)"
```

### Task 3: cmd/bridge — per-owner dispatch client resolver

**Files:** `cmd/bridge/dispatch_clients.go`, `cmd/bridge/dispatch_clients_test.go`

**Interfaces:**
- Consumes: `remote.GitHubToken`, `forge.NewGithubClient(token, base).WithTokenRefresh(...)`.
- Produces:

```go
// dispatchClients resolves one GitHub client per owner for one tick.
type dispatchClients struct { /* roots, envToken, apiBase, lookup, mu, cache map[string]ownerClient */ }

type ownerClient struct {
	gh       *forge.GithubClient // nil when no token resolves
	newOwner bool                // token came from the lookup and differs from envToken
}

func newDispatchClients(roots []string, envToken, apiBase string,
	lookup func(roots []string, owner string) (string, bool)) *dispatchClients

// forOwner returns the cached ownerClient for owner, resolving it on first use.
func (d *dispatchClients) forOwner(owner string) ownerClient

// dispatchClientsFromEnv wires production: reposRoots(), os.Getenv("GH_TOKEN"),
// os.Getenv("BRIDGE_GITHUB_API"), remote.GitHubToken.
func dispatchClientsFromEnv() *dispatchClients
```

Resolution in `forOwner`: lookup hit → client from that token, `newOwner = tok != envToken`, with a `WithTokenRefresh` that re-runs the lookup and logs `slog.Info("forge returned 401; re-resolving token", "forge", "github", "owner", owner)`. Lookup miss → client from `envToken` when `envToken != "" || apiBase != ""`, `newOwner = false`. Otherwise `ownerClient{}`. Cache under a mutex, misses included.

- [ ] **Step 1: Write the failing tests** (table-driven, fake lookup counting calls)

```go
func TestDispatchClients_ForOwner(t *testing.T) {
	lookup := func(_ []string, owner string) (string, bool) {
		switch owner {
		case "alice":
			return "tok-env", true // same token dispatch.env carries
		case "bob":
			return "tok-bob", true
		}
		return "", false
	}
	cases := []struct {
		name, envToken, owner string
		wantClient, wantNew   bool
	}{
		{"sameTokenAsEnv", "tok-env", "alice", true, false},
		{"differentToken", "tok-env", "bob", true, true},
		{"envFallback", "tok-env", "carol", true, false},
		{"noTokenAnywhere", "", "carol", false, false},
		{"lookupOnlyNoEnv", "", "bob", true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := newDispatchClients(nil, c.envToken, "", lookup).forOwner(c.owner)
			if (got.gh != nil) != c.wantClient || got.newOwner != c.wantNew {
				t.Errorf("forOwner(%s) = client:%v new:%v, want client:%v new:%v",
					c.owner, got.gh != nil, got.newOwner, c.wantClient, c.wantNew)
			}
		})
	}
}

func TestDispatchClients_ForOwner_LooksUpOncePerOwner(t *testing.T) {
	calls := 0
	d := newDispatchClients(nil, "", "", func(_ []string, _ string) (string, bool) { calls++; return "", false })
	d.forOwner("bob")
	d.forOwner("bob")
	if calls != 1 {
		t.Errorf("lookup calls = %d, want 1", calls)
	}
}
```

Add `TestDispatchClients_ForOwner_SendsOwnersToken`: two `httptest` servers are unnecessary; one server records the `Authorization` header, `apiBase` points at it, `forOwner("bob").gh.ListOpenIssues(ctx, "bob", "x")` must send `tok-bob` and `forOwner("alice")` must send `tok-env`.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./cmd/bridge/ -run TestDispatchClients_`
Expected: compile failure (`newDispatchClients` undefined).

- [ ] **Step 3: Implement the Interfaces above** in `dispatch_clients.go`.

- [ ] **Step 4: Run the tests**

Run: `go test -race ./cmd/bridge/ -run TestDispatchClients_`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/dispatch_clients.go cmd/bridge/dispatch_clients_test.go
git commit -m "feat(dispatch): per-owner GitHub client resolver (#498)"
```

### Task 4: cmd/bridge — dispatch path uses the resolver, new owners are opt-in

**Files:** `cmd/bridge/dispatch.go`, `cmd/bridge/dispatch_retry.go`, `cmd/bridge/lane_gate.go`, `cmd/bridge/pipeline.go`, `cmd/bridge/dispatch_owner_test.go`

**Interfaces:**
- Consumes: `*dispatchClients`, `ownerClient` (Task 3); `dispatch.ListedByOwner` (Task 1).
- Produces:
  - `func fetchRepoInputs(ctx context.Context, clients *dispatchClients, lanes []dispatch.Lane, bots []string) ([]dispatch.RepoInput, error)`
  - `func applyDecisionsBooked(ctx, ds, state, timing, cfg, clients *dispatchClients) ([]usage.Run, error)` and `applyDecisions(..., clients *dispatchClients) error`
  - `func collectRetriesForTick(ctx, clients *dispatchClients, repos, now, maxAttempts, bots)`. `collectRetries` takes `func(owner string) retryReader` instead of one `retryReader`, and skips a repo whose owner has no client.
  - `func resolveGate(ctx, clients *dispatchClients, repos, lanes, now) dispatch.GateState`, with `fetchAgentWorkflow` built as a closure over `clients` (`fetchAgentWorkflowWith(clients) dispatchrun.GateFetcher`).
  - `func optedIn(c ownerClient, lanes []dispatch.Lane, owner, repo string) bool` returns `!c.newOwner || dispatch.ListedByOwner(lanes, owner, repo)`.
- `runDispatch` builds one `dispatchClientsFromEnv()` per tick and passes it everywhere. `previewTick` builds one too and drops repos where `!optedIn(...)` before `resolveGate`/`Evaluate`.

Behaviour in `fetchRepoInputs`, per GitHub repo:
1. `c := clients.forOwner(r.Owner)`. `c.gh == nil` → `slog.Warn("dispatch: no GitHub token for owner — skipping repo", "forge", "github", "owner", r.Owner, "repo", r.Name)`, continue.
2. `!optedIn(c, lanes, r.Owner, r.Name)` → `slog.Info("dispatch: owner not opted in — list it as owner/name in a lane", "forge", "github", "owner", r.Owner, "repo", r.Name)`, continue (no API call made).
3. Otherwise fetch as today with `c.gh`.
The tick-level warning becomes `"dispatch: no GitHub client available — check GH_TOKEN in dispatch.env or the owner's .envrc"`.

- [ ] **Step 1: Write the failing tests** in `dispatch_owner_test.go`. One `httptest` server answers the GitHub list endpoints for `/repos/alice/a/...` and `/repos/bob/b/...` and records `owner → Authorization`. `BRIDGE_BASE` points at a temp root with discoverable repos `alice/a`, `bob/b`, `carol/c` (follow how `cmd/bridge/dispatch_test.go` builds discoverable repos with remotes). Build clients with `newDispatchClients(roots, "tok-alice", srv.URL, fakeLookup)` where the fake returns `tok-alice` for alice, `tok-bob` for bob, nothing for carol.

```go
func TestFetchRepoInputs_TwoOwnersTwoTokens_EachReadWithItsOwn(t *testing.T)
// lanes: [{Name:"reviewed", Repos:["bob/b"]}]
// want: inputs for alice/a and bob/b; server saw "token tok-alice" for alice, "token tok-bob" for bob.

func TestFetchRepoInputs_OwnerWithoutToken_SkippedOthersKept(t *testing.T)
// envToken "", lookup has no carol: want alice/a and bob/b present, carol/c absent, error nil.

func TestFetchRepoInputs_NewOwnerListedOnlyByBareStar_NotFetched(t *testing.T)
// lanes: [{Name:"hitl", Repos:["*"]}]: want bob/b absent and zero requests under /repos/bob/.

func TestApplyDecisions_SecondOwner_LabelsWithThatOwnersToken(t *testing.T)
// one Decision{Dispatch:true, Candidate{Owner:"bob", Repo:"b", ...}} → the labels POST carries "token tok-bob".

func TestCollectRetries_SecondOwner_ReadsWithThatOwnersToken(t *testing.T)
// a bob/b issue carrying the retry label → the retry read carries "token tok-bob".
```

Update the existing callers in `dispatch_test.go` and `dispatch_retry_test.go` to pass `newDispatchClients(reposRoots(), os.Getenv("GH_TOKEN"), os.Getenv("BRIDGE_GITHUB_API"), noLookup)` where `noLookup` always misses. Their expected results stay as they are: env fallback is today's path.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./cmd/bridge/ -run 'TestFetchRepoInputs_|TestApplyDecisions_SecondOwner|TestCollectRetries_SecondOwner'`
Expected: compile failure (new signatures).

- [ ] **Step 3: Implement the Interfaces and the `fetchRepoInputs` behaviour above.** Replace every `clientFor("github")` in `dispatch.go`, `dispatch_retry.go` and `lane_gate.go` with `clients.forOwner(owner).gh`. In `applyDecisionsBooked`, a decision whose owner has no client logs the same skip line and continues (it is not booked). Leave `clientFor` itself and its non-dispatch callers alone.

- [ ] **Step 4: Run the whole package**

Run: `go test -race ./cmd/bridge/`
Expected: PASS. Confirm `grep -n 'clientFor("github")' cmd/bridge/dispatch*.go cmd/bridge/lane_gate.go` prints nothing.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge
git commit -m "fix(dispatch): resolve the GitHub token per owner, opt-in for new owners (#498)"
```

### Task 5: Docs, changelog, gates

**Files:** `docs/dispatch.md`, `CHANGELOG.md`

- [ ] **Step 1: `docs/dispatch.md`**
  - In "Autonomy lanes", replace "Each lane is matched by bare repo name" with the two pattern forms: a bare pattern matches the repo name for any owner; `owner/name` (glob in the name part, e.g. `owner/*`) matches that owner only.
  - Add a short "Second GitHub account" subsection: dispatch resolves each owner's token from its `.envrc` (the same lookup as the MCP surface) and falls back to `GH_TOKEN` from `dispatch.env`. An owner whose token differs from `dispatch.env`'s is opt-in: only repos a lane lists as `owner/name` dispatch, never through `*` or the default lane. An owner with no token is skipped with a log line. Use `alice`/`bob` in the example.
  - In the setup section next to `GH_TOKEN=ghp_your_token_here`, add one sentence pointing at that subsection.
- [ ] **Step 2: `CHANGELOG.md`** under `[Unreleased]` → `### Fixed`: one entry saying dispatch now resolves the GitHub token per owner, a second account is opt-in via `owner/name` lane entries, and the autonomous-lane gate is keyed per owner so same-named repos of two owners no longer share an ai-merge verdict.
- [ ] **Step 3: Gates**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, vet and lint clean, all tests PASS.

- [ ] **Step 4: Commit**

```bash
git add docs/dispatch.md CHANGELOG.md
git commit -m "docs(dispatch): per-owner tokens and owner/name lane entries (#498)"
```
