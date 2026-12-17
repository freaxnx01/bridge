# Serve Idea Capture Forge-Aware Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `POST /api/capture/idea` with an alias that resolves to a forgejo repo writes the idea with the Forgejo client and token, instead of failing with `no github token for owner …`.

**Architecture:** Generalise `issueCreatorFor` (`cmd/bridge/capture.go:80-97`) into `captureClientFor(forgeName, owner, purpose)`, which returns a client satisfying both `capture.FileWriter` and `capture.IssueCreator`; add `ideaWriterFor` on top of it. Pull the alias/target resolution out of the serve Idea closure into `resolveIdeaDestination`, which also returns the forge. The closure (`cmd/bridge/serve.go:170-191`) then chains discover → resolve → writer → `capture.CaptureIdea`.

**Tech Stack:** Go, stdlib `testing` (hand-rolled fakes only).

**Spec:** `docs/superpowers/specs/2026-12-17-serve-idea-capture-forge-aware-design.md`

## Global Constraints

- No new modules; no changes to `internal/api`, `internal/capture`, `internal/forge`, `internal/core`.
- `issueCreatorFor`'s signature and its error texts stay byte-identical.
- Unsupported-forge error text: `forge %q is not supported for <purpose>`, with purpose `issue capture` / `idea capture`.
- The `target` path and the CLI `bridge capture idea` stay GitHub-only — do not touch `resolveCaptureTarget` or `runCaptureIdea`.
- Alias errors (`core.ErrAliasNotFound`, `core.ErrAliasAmbiguous`) are returned unwrapped-compatible so `errors.Is` in `internal/api/capture.go:105-107` still maps them to 404/409.
- **#244 collision:** #244 rewrites the same closure (lifts it into `newCaptureHandler(discover, notify)` and checks the discovery error on its first line). If `newCaptureHandler` exists when you start, make Task 2's change inside it and keep #244's discovery check.
- `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...` all green.

## Review Focus

- Alias resolving to a github repo must still use the GitHub client with the owner-scoped token (covered: `TestResolveIdeaDestination` github-alias row + unchanged closure path).
- Unknown/ambiguous alias must still be 404/409, not 500 (covered: `errors.Is` row; existing `internal/api` tests unchanged).
- `ideas-lab` target must keep `IdeasLab: true` and the github forge (covered: ideas-lab row).
- Forgejo alias with no Forgejo token must say `no forgejo token`, never `github` (covered: `TestCaptureClientFor`).
- Issue capture behaviour must not change after the refactor (covered: existing tests + `TestCaptureClientFor` github/forgejo rows exercise the shared switch).

---

### Task 1: Forge-aware client selection and idea destination resolution

**Files:** `cmd/bridge/capture.go`, `cmd/bridge/capture_test.go`

**Interfaces:**
- Consumes: `core.ResolveAlias(alias string, repos []core.Repo) (core.Repo, error)`, `resolveCaptureTarget(target, ideasLabRepo string, repos []core.Repo) (capture.Target, error)`, `api.IdeaParams{Target, Alias, Text string}`, `remote.GitHubToken`, `remote.ForgejoToken`.
- Produces (all in `cmd/bridge/capture.go`):
  - `type captureClient interface { capture.FileWriter; capture.IssueCreator }`
  - `func captureClientFor(forgeName, owner, purpose string) (captureClient, error)`
  - `func issueCreatorFor(forgeName, owner string) (capture.IssueCreator, error)` — unchanged signature, delegates with purpose `"issue capture"`
  - `func ideaWriterFor(forgeName, owner string) (capture.FileWriter, error)` — delegates with purpose `"idea capture"`
  - `func resolveIdeaDestination(p api.IdeaParams, ideasLabRepo string, repos []core.Repo) (capture.Target, string, error)`

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/capture_test.go` (add imports `errors`, `strings`, `github.com/freaxnx01/bridge/internal/api`):

```go
func TestResolveIdeaDestination(t *testing.T) {
	repos := []core.Repo{
		{Owner: "freaxnx01", Name: "bridge", Forge: "github", Alias: "br"},
		{Owner: "freax", Name: "homelab", Forge: "forgejo", Alias: "hl"},
	}
	cases := []struct {
		name       string
		p          api.IdeaParams
		wantTarget capture.Target
		wantForge  string
	}{
		{"forgejo alias", api.IdeaParams{Alias: "hl"}, capture.Target{Owner: "freax", Repo: "homelab"}, "forgejo"},
		{"github alias", api.IdeaParams{Alias: "br"}, capture.Target{Owner: "freaxnx01", Repo: "bridge"}, "github"},
		{"target bare name", api.IdeaParams{Target: "bridge"}, capture.Target{Owner: "freaxnx01", Repo: "bridge"}, "github"},
		{"ideas-lab", api.IdeaParams{Target: "ideas-lab"}, capture.Target{IdeasLab: true, Owner: "freaxnx01", Repo: "ideas-lab"}, "github"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tgt, forgeName, err := resolveIdeaDestination(tc.p, "freaxnx01/ideas-lab", repos)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if tgt != tc.wantTarget || forgeName != tc.wantForge {
				t.Errorf("got (%+v, %q), want (%+v, %q)", tgt, forgeName, tc.wantTarget, tc.wantForge)
			}
		})
	}
	t.Run("unknown alias", func(t *testing.T) {
		if _, _, err := resolveIdeaDestination(api.IdeaParams{Alias: "nope"}, "", repos); !errors.Is(err, core.ErrAliasNotFound) {
			t.Errorf("err = %v, want ErrAliasNotFound", err)
		}
	})
}

func TestCaptureClientFor_NoTokens_NamesTheRightForge(t *testing.T) {
	prev := baseFlag
	baseFlag = nil
	t.Cleanup(func() { baseFlag = prev })
	t.Setenv("BRIDGE_BASE", t.TempDir()) // empty root: no .envrc, no tokens
	cases := []struct{ forgeName, purpose, want, notWant string }{
		{"forgejo", "idea capture", "no forgejo token", "github"},
		{"github", "idea capture", "no github token", "forgejo"},
		{"azdo", "idea capture", `forge "azdo" is not supported for idea capture`, ""},
		{"azdo", "issue capture", `forge "azdo" is not supported for issue capture`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.forgeName+"/"+tc.purpose, func(t *testing.T) {
			_, err := captureClientFor(tc.forgeName, "freax", tc.purpose)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Errorf("err = %v, must not mention %q", err, tc.notWant)
			}
		})
	}
}
```

Check the `core.Repo` alias field name in `internal/core/repo.go` before running; adjust the fixture field only if it differs (the test's intent is "alias `hl` resolves to the forgejo repo").

- [ ] **Step 2: Run to verify failure**

Run: `go test ./cmd/bridge -run 'TestResolveIdeaDestination|TestCaptureClientFor' -v`
Expected: build FAIL — `undefined: resolveIdeaDestination`, `undefined: captureClientFor`.

- [ ] **Step 3: Implement in `cmd/bridge/capture.go`**

- `captureClientFor`: move today's `issueCreatorFor` switch into it unchanged; only the default branch becomes `fmt.Errorf("forge %q is not supported for %s", forgeName, purpose)`. Both `forge.NewGithubClient(...)` and `forge.NewForgejoClient(...)` already satisfy `captureClient`.
- `issueCreatorFor` / `ideaWriterFor`: one-line delegations (return `nil, err` on error so no typed-nil interface leaks).
- `resolveIdeaDestination`: `p.Alias != ""` → `core.ResolveAlias`, return the error as-is, else `capture.Target{Owner: r.Owner, Repo: r.Name}, r.Forge`; otherwise `resolveCaptureTarget(p.Target, ideasLabRepo, repos)` with forge `"github"`.
- Doc comments start with the identifier name.

- [ ] **Step 4: Run tests**

Run: `go test ./cmd/bridge -run 'TestResolveIdeaDestination|TestCaptureClientFor|TestResolveCaptureTarget|TestResolveIssueTarget' -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add cmd/bridge/capture.go cmd/bridge/capture_test.go
git commit -m "feat(capture): forge-aware client selection for idea capture"
```

### Task 2: Route the serve Idea closure through the forge-aware helpers

**Files:** `cmd/bridge/serve.go`

**Interfaces:**
- Consumes: `resolveIdeaDestination`, `ideaWriterFor` from Task 1; `capture.CaptureIdea(ctx, w capture.FileWriter, t capture.Target, text string, now time.Time) (string, error)`.
- Produces: nothing new.

- [ ] **Step 1: Replace the Idea closure body** (`cmd/bridge/serve.go:170-191`, or inside `newCaptureHandler` if #244 has landed). Keep the discovery line(s) as they are, then:

```go
tgt, forgeName, err := resolveIdeaDestination(p, os.Getenv("BRIDGE_IDEAS_LAB_REPO"), repos)
if err != nil {
	return "", err // ErrAliasNotFound / ErrAliasAmbiguous → mapped by the handler
}
w, err := ideaWriterFor(forgeName, tgt.Owner)
if err != nil {
	return "", err
}
return capture.CaptureIdea(c, w, tgt, p.Text, time.Now())
```

Remove any import that becomes unused in `serve.go` (e.g. `remote`, if nothing else in the file uses it — check before removing).

- [ ] **Step 2: Full verification**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no `gofmt` output, vet/lint clean, all tests PASS.

- [ ] **Step 3: Commit**

```bash
git add cmd/bridge/serve.go
git commit -m "fix(serve): make idea capture forge-aware for aliases

Closes #246"
```
