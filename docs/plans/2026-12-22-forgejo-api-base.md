# Forgejo API base pairing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Forgejo token is never sent to a host the user did not configure (#204).

**Architecture:** `internal/forge` drops the codeberg.org default and refuses to
build a request without a base. `internal/remote` resolves token and base as one
pair from one direnv scope. The `cmd/bridge` callers use that pair.

**Tech Stack:** Go stdlib, `testing`, `httptest`, `direnv`.

**Spec:** `docs/specs/2026-12-22-forgejo-api-base-design.md`

## Global Constraints

- No default Forgejo base URL anywhere. A missing base is an error naming `BRIDGE_FORGEJO_API`.
- No test may send a request off the machine: base-absent tests replace `http.DefaultTransport` with a recorder.
- Error and log text never contains a token.
- No new modules, no testify.
- Do not change the GitHub or GitLab defaults, or `clientFor`.
- #324 lands first. Find code by symbol name, not by line number.
- Gates: `gofmt -l .` empty, `go vet ./...`, `golangci-lint run`, `go test -race ./...`.

## Review Focus

- **Base set only on the service** (`bridge-mcp` `EnvironmentFile`, token in `.envrc`): must keep working. Pinned in Task 2.
- **Token in one root, base in another:** the base is not borrowed. Pinned in Task 2.
- **`.envrc` changes host and token while the MCP client is cached:** the new token is not sent to the old host. Pinned in Task 3.
- **Missing base on the MCP path:** an error naming the variable, not "no client". Pinned in Task 3.
- **Write verbs** (`PUT`, `PATCH`, `POST`): guarded like `GET`. Pinned in Task 1.

---

### Task 1: forge — no default base, guarded request builder

**Files:** `internal/forge/forgejo.go`, `internal/forge/forgejo_noapi_test.go`

**Interfaces:**
- Produces: `var ErrNoForgejoAPI = errors.New("no Forgejo API URL: set BRIDGE_FORGEJO_API (e.g. in the git-forgejo .envrc)")`. `NewForgejoClient(token, baseURL string) *ForgejoClient` keeps its signature.

- [ ] **Step 1: Write the failing test** in `internal/forge/forgejo_noapi_test.go`

```go
package forge

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

type countingTransport struct{ n *int }

func (c countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	*c.n++
	return nil, errors.New("blocked by test")
}

func TestForgejoClient_EmptyBaseURL_SendsNothing(t *testing.T) {
	var sent int
	old := http.DefaultTransport
	http.DefaultTransport = countingTransport{&sent}
	t.Cleanup(func() { http.DefaultTransport = old })

	ctx := context.Background()
	c := NewForgejoClient("tok", "")
	desc := "d"
	calls := map[string]func() error{
		"GET":   func() error { _, err := c.ListRepos(ctx, "o"); return err },
		"POST":  func() error { _, err := c.CreateRepo(ctx, "r", true); return err },
		"PATCH": func() error { _, err := c.UpdateRepo(ctx, "o", "r", &desc, nil, nil); return err },
		"PUT topics": func() error { _, err := c.SetTopics(ctx, "o", "r", []string{"a"}); return err },
		"PUT file":   func() error { _, err := c.PutFile(ctx, "o", "r", "f", []byte("x"), "m", ""); return err },
		"GET file":   func() error { _, _, _, err := c.GetFile(ctx, "o", "r", "f"); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, ErrNoForgejoAPI) {
			t.Errorf("%s: err = %v, want ErrNoForgejoAPI", name, err)
		}
	}
	if sent != 0 {
		t.Errorf("sent %d requests, want 0", sent)
	}
}
```

- [ ] **Step 2: Run and confirm it fails**

Run: `go test ./internal/forge -run EmptyBaseURL`
Expected: compile failure (`undefined: ErrNoForgejoAPI`).

- [ ] **Step 3: Implement**
  - Delete the `if baseURL == ""` block in `NewForgejoClient`.
  - Add `ErrNoForgejoAPI` and `func (c *ForgejoClient) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error)`, which returns `ErrNoForgejoAPI` when `c.baseURL == ""` and otherwise calls `http.NewRequestWithContext(ctx, method, c.baseURL+path, body)`.
  - Use it in `doGet`, `post`, `patch`, `SetTopics` and `PutFile`. `post` currently discards the request error (`req, _ :=`); it must return it, or a nil request panics.

- [ ] **Step 4: Run** `go test -race ./internal/forge` — Expected: PASS.
  `grep -rn codeberg --include=*.go internal/forge` prints nothing.

- [ ] **Step 5: Commit**

```bash
git add internal/forge/forgejo.go internal/forge/forgejo_noapi_test.go
git commit -m "fix(forge): no default Forgejo base URL, refuse requests without one (#204)"
```

### Task 2: remote — resolve token and base as one pair

**Files:** `internal/remote/remote.go`, `internal/remote/remote_test.go`

**Interfaces:**
- Produces:
  - `func ForgejoEnv(dir string) (token, api string)`: one `envFromDirenv(dir, []string{"FORGEJO_TOKEN", "BRIDGE_FORGEJO_API"})`. When that yields no token, **both** values come from `os.Getenv`. Do not use `apiBase` here: it can pair a scope's token with a base inherited from another direnv scope.
  - `func ForgejoCredentials(roots []string) (token, api string, ok bool)`: the first `forgejo` target whose `ForgejoEnv` has a token decides, even if its base is empty.
  - `ForgejoToken` stays until Task 3.

- [ ] **Step 1: Write the failing tests** in `internal/remote/remote_test.go`

```go
func TestForgejoCredentials_PairsFromOneScope(t *testing.T) {
	if _, err := exec.LookPath("direnv"); err != nil {
		t.Skip("direnv not installed")
	}
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "cfg"))
	t.Setenv("FORGEJO_TOKEN", "")

	mkRoot := func(envrc string) string {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "git-forgejo")
		mustMkdirEnvrc(t, dir)
		if err := os.WriteFile(filepath.Join(dir, ".envrc"), []byte(envrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("direnv", "allow", dir).CombinedOutput(); err != nil {
			t.Fatalf("direnv allow: %v: %s", err, out)
		}
		return root
	}
	tokenOnly := mkRoot("export FORGEJO_TOKEN=a-tok\n")
	both := mkRoot("export FORGEJO_TOKEN=b-tok\nexport BRIDGE_FORGEJO_API=https://b.example\n")

	tests := []struct {
		name, envAPI     string
		roots            []string
		wantTok, wantAPI string
	}{
		{"both in envrc", "", []string{both}, "b-tok", "https://b.example"},
		{"base only on the service", "https://svc.example", []string{tokenOnly}, "a-tok", "https://svc.example"},
		{"no base anywhere", "", []string{tokenOnly}, "a-tok", ""},
		{"base not borrowed from another root", "", []string{tokenOnly, both}, "a-tok", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("BRIDGE_FORGEJO_API", tt.envAPI)
			tok, api, ok := ForgejoCredentials(tt.roots)
			if !ok || tok != tt.wantTok || api != tt.wantAPI {
				t.Errorf("got %q,%q,%v want %q,%q,true", tok, api, ok, tt.wantTok, tt.wantAPI)
			}
		})
	}
}
```

- [ ] **Step 2: Run** `go test ./internal/remote -run ForgejoCredentials` — Expected: `undefined: ForgejoCredentials`.

- [ ] **Step 3: Implement** both functions, and make the `forgejo` case of `fetchTargetRepos` use `ForgejoEnv(t.Dir)`. Update the `apiBase` doc comment, which still mentions the codeberg.org default.

- [ ] **Step 4: Run** `go test -race ./internal/remote` — Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/remote/remote.go internal/remote/remote_test.go
git commit -m "fix(remote): resolve Forgejo token and API base as one pair (#204)"
```

### Task 3: cmd/bridge — use the pair

**Files:** `cmd/bridge/mcp.go`, `cmd/bridge/capture.go`, `cmd/bridge/create.go`, `cmd/bridge/mcp_test.go`, `cmd/bridge/forgejo_pairing_test.go`, `internal/remote/remote.go`, `internal/remote/remote_test.go`

**Interfaces:**
- Consumes: `forge.ErrNoForgejoAPI` (Task 1), `remote.ForgejoEnv` and `remote.ForgejoCredentials` (Task 2).
- Produces: `forgeTokenLookup.forgejo func(roots []string) (token, api string, ok bool)`.

- [ ] **Step 1: Write the failing tests** in `cmd/bridge/forgejo_pairing_test.go`

```go
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

type pairRecorder struct{ urls *[]string }

func (r pairRecorder) RoundTrip(q *http.Request) (*http.Response, error) {
	*r.urls = append(*r.urls, q.URL.String())
	return nil, errors.New("blocked by test")
}

// Regression for #204: token present, BRIDGE_FORGEJO_API absent everywhere.
func TestForgejoCallers_NoAPIBase_SendNothing(t *testing.T) {
	if _, err := exec.LookPath("direnv"); err != nil {
		t.Skip("direnv not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "git-forgejo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".envrc"), []byte("export FORGEJO_TOKEN=envrc-tok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "cfg"))
	if out, err := exec.Command("direnv", "allow", dir).CombinedOutput(); err != nil {
		t.Fatalf("direnv allow: %v: %s", err, out)
	}
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_BASE", "")
	t.Setenv("BRIDGE_FORGEJO_API", "")
	t.Setenv("FORGEJO_TOKEN", "")

	var sent []string
	old := http.DefaultTransport
	http.DefaultTransport = pairRecorder{&sent}
	t.Cleanup(func() { http.DefaultTransport = old })
	ctx := context.Background()

	if _, err := issueCreatorFor("forgejo", "freax"); !errors.Is(err, forge.ErrNoForgejoAPI) {
		t.Errorf("issueCreatorFor err = %v, want ErrNoForgejoAPI", err)
	}
	c := clientForMCP([]string{root})("forgejo", "freax")
	if c == nil {
		t.Fatal("want a client that reports the missing base, got nil")
	}
	if _, err := c.ListOpenIssues(ctx, "freax", "r"); !errors.Is(err, forge.ErrNoForgejoAPI) {
		t.Errorf("mcp err = %v, want ErrNoForgejoAPI", err)
	}
	t.Setenv("FORGEJO_TOKEN", "env-tok")
	if _, err := clientFor("forgejo").ListOpenIssues(ctx, "freax", "r"); !errors.Is(err, forge.ErrNoForgejoAPI) {
		t.Errorf("clientFor err = %v, want ErrNoForgejoAPI", err)
	}
	if len(sent) != 0 {
		t.Errorf("sent requests: %v", sent)
	}
}
```

- [ ] **Step 2: In `mcp_test.go`, move to the new lookup signature and add the host-change test.** `TestClientForMCPWith_ForgejoReResolvesTokenOn401` returns `srv.URL` from the lookup (`tok, ok := lookup(); return tok, srv.URL, ok`) and drops its `BRIDGE_FORGEJO_API` setenv. `TestClientForMCPWith_UnconfiguredStaysNil` returns `"", "", false`. Add:

```go
func TestClientForMCPWith_ForgejoHostChangeKeepsNewTokenAway(t *testing.T) {
	var calls int32
	lookup := rotatingLookup(&calls)
	srv, seen := headerRecorder(t, "token new")
	resolve := clientForMCPWith(nil, forgeTokenLookup{
		forgejo: func([]string) (string, string, bool) {
			tok, ok := lookup()
			if tok == "new" {
				return tok, "https://moved.example", ok
			}
			return tok, srv.URL, ok
		},
	})
	_, _ = resolve("forgejo", "freax").ListRepos(context.Background(), "freax")

	if got := seen(); len(got) != 1 || got[0] != "token old" {
		t.Fatalf("old host saw %v, want only the old token", got)
	}
}
```

- [ ] **Step 3: Run** `go test ./cmd/bridge -run 'Forgejo'` — Expected: compile failure on the lookup signature.

- [ ] **Step 4: Implement**
  - `clientForMCP`: pass `remote.ForgejoCredentials`.
  - `clientForMCPWith`, `forgejo` case: return nil only when `!ok`. Build with the resolved `api` (no `os.Getenv`). The refresher returns `"", false` unless the re-resolved `ok` is true and its base equals `api`.
  - `issueCreatorFor`: use `ForgejoCredentials`; when `api == ""` return `nil, forge.ErrNoForgejoAPI`.
  - `forgejoTargetDir`: replace the body's two `os.Getenv` fallbacks with `tok, a := remote.ForgejoEnv(d)`. `createAndClone` keeps its own empty-base message.
  - Delete `remote.ForgejoToken` and its two tests; replace them with `TestForgejoCredentials_NoneFound` (empty root, expect `ok == false`). Keep the env-token case as `ForgejoCredentials` in `TestForgejoToken_ResolvesFromGitForgejoDir`, renamed.

- [ ] **Step 5: Run** `go test -race ./cmd/bridge ./internal/...` — Expected: PASS, including the existing `TestCreateForgejo*` tests.
  `grep -rn 'Getenv("BRIDGE_FORGEJO_API")' cmd/bridge/*.go` lists only `issues.go`.

- [ ] **Step 6: Commit**

```bash
git add cmd/bridge internal/remote
git commit -m "fix(forge): never pair a Forgejo token with a foreign API base (#204)"
```

### Task 4: Docs, changelog, gates

**Files:** `CHANGELOG.md`, `docs/mcp-cheatsheet.md`, `docs/setup.md`, `README.md`

- [ ] **Step 1: Docs**
  - `docs/mcp-cheatsheet.md`: split the `BRIDGE_GITHUB_API` / `BRIDGE_FORGEJO_API` row. `BRIDGE_FORGEJO_API` is required for any Forgejo access; there is no default.
  - `docs/setup.md` token table: Forgejo row becomes `FORGEJO_TOKEN` + `BRIDGE_FORGEJO_API` (required).
  - `README.md`: in the `.envrc` paragraph, add that the Forgejo scope must also export `BRIDGE_FORGEJO_API`.
- [ ] **Step 2: Changelog**, under `## [Unreleased]` → `### Security`:
  `Forgejo: removed the silent codeberg.org default, which received a self-hosted token when BRIDGE_FORGEJO_API was unset. Token and API base are now resolved as a pair, and commands fail when the base is missing. **Codeberg users must now set BRIDGE_FORGEJO_API=https://codeberg.org** (#204).`
- [ ] **Step 3: Gates**

Run: `test -z "$(gofmt -l .)" && go vet ./... && golangci-lint run && go test -race ./...`
Expected: every command exits 0.

- [ ] **Step 4: Commit**

```bash
git add CHANGELOG.md docs/mcp-cheatsheet.md docs/setup.md README.md
git commit -m "docs(forge): BRIDGE_FORGEJO_API is required (#204)"
```
