# forge: paginate `GithubClient.ListRepos` — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `GithubClient.ListRepos` returns every owned repo across all `/user/repos` pages, not just the first 100.

**Architecture:** Replace the single `c.get` call in `ListRepos` (`internal/forge/github.go:426-457`) with the `page=N` loop every other paginated GitHub REST call in the file already uses (`listOpenIssues`, `github.go:639-653`): request `per_page=100&page=N`, append, stop on a short page, bounded by the existing `maxRepoPages` (`internal/forge/client.go:156`, = 20). Any page error fails the whole call. The `RepoRef` mapping is unchanged.

**Tech Stack:** Go, stdlib `testing` + `net/http/httptest`. No new dependencies.

**Spec:** [`docs/specs/2026-12-17-forge-github-listrepos-pagination-design.md`](../specs/2026-12-17-forge-github-listrepos-pagination-design.md)

## Global Constraints

- **No new Go modules.** No `testify`/`mockery`/`gomock`; hand-rolled `httptest` servers, like the existing `TestGithubListRepos` (`internal/forge/github_test.go:17`).
- **Do not modify existing tests.** `TestGithubListRepos` and `TestGithubListRepos_ArchivedReturnedWithFlag` must stay green unchanged.
- Endpoint stays `/user/repos` with `visibility=all&affiliation=owner` on **every** page; `per_page` is `100`.
- Page bound is the existing `maxRepoPages` (20); do not add a new bound constant. Add `const githubReposPageSize = 100` next to `ListRepos`, mirroring `githubIssuesPageSize`.
- Do not change the shared `get` helper (`github.go:36-55`) and do not add `Link`-header parsing.
- Out of scope: `GitlabClient.ListRepos`, `ListOpenPullRequests`, `ListPullRequests`.
- After every task: `gofmt -l .` empty, `go vet ./...` clean, `golangci-lint run` clean, `go test -race ./...` green.
- Do not touch `.github/workflows/`.

## Review Focus

- **Exactly 100 repos.** A full page 1 followed by an empty page 2 must return 100 repos and stop (empty page is short). Covered in Task 1.
- **Filters dropped on later pages.** If `visibility=all` or `affiliation=owner` is missing on page 2+, private or non-owned repos leak in or vanish. Covered in Task 1.
- **Error on a later page.** Must return an error and no partial list — a partial list is the exact silent-loss bug being fixed. Covered in Task 1.
- **Owner fallback.** Repos without `owner.login` still get the passed owner on every page (mapping unchanged; existing test covers page 1).
- **Runaway server.** A server always returning full pages stops after `maxRepoPages` requests. Covered in Task 1.

---

### Task 1: Paginate `ListRepos`

**Files:** `internal/forge/github.go`, `internal/forge/github_test.go`, `internal/forge/client.go`, `CHANGELOG.md`

**Interfaces:**
- Consumes: `maxRepoPages` (`internal/forge/client.go:156`), `(*GithubClient).get(ctx, path string, out any) error`.
- Produces: unchanged signature `func (c *GithubClient) ListRepos(ctx context.Context, owner string) ([]RepoRef, error)`; new `const githubReposPageSize = 100` in `github.go`.

- [ ] **Step 1: Write the failing tests** in `internal/forge/github_test.go`, after `TestGithubListRepos_ArchivedReturnedWithFlag`. Use a helper in the test file to emit `n` repos named `r<i>` with `"owner":{"login":"freaxnx01"}`.

```go
func TestGithubListRepos_PaginatesPastTheFirstPage(t *testing.T) {
	// >100 owned repos: the surplus silently vanished from nav/picker (#193).
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		pages = append(pages, q.Get("page"))
		if q.Get("per_page") != "100" || q.Get("visibility") != "all" || q.Get("affiliation") != "owner" {
			t.Errorf("page %s query = %s", q.Get("page"), r.URL.RawQuery)
		}
		switch q.Get("page") {
		case "1":
			w.Write(repoPage(0, 100))
		case "2":
			w.Write(repoPage(100, 2)) // r100, r101
		default:
			t.Errorf("unexpected page %q", q.Get("page"))
		}
	}))
	defer srv.Close()

	repos, err := NewGithubClient("token", srv.URL).ListRepos(context.Background(), "freaxnx01")
	// assert: err == nil; len(repos) == 102; repos[101].Name == "r101";
	// strings.Join(pages, ",") == "1,2"
}

func TestGithubListRepos_ExactlyOneFullPage_StopsOnEmptySecondPage(t *testing.T) {
	// page 1 → 100 repos, page 2 → []; assert 100 repos, pages "1,2".
}

func TestGithubListRepos_ErrorOnLaterPage_FailsTheCall(t *testing.T) {
	// page 1 → 100 repos, page 2 → HTTP 500; assert err != nil and repos == nil.
}

func TestGithubListRepos_AlwaysFullPages_StopsAtMaxRepoPages(t *testing.T) {
	// every page → 100 repos; assert len(requests) == maxRepoPages and
	// len(repos) == maxRepoPages*100, err == nil.
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/forge -run 'TestGithubListRepos' -v`
Expected: the four new tests FAIL (only page 1 requested / `page` query empty); the two existing tests PASS.

- [ ] **Step 3: Implement the loop in `ListRepos`** (`internal/forge/github.go:426`)

Loop `for page := 1; page <= maxRepoPages; page++`, path
`fmt.Sprintf("/user/repos?per_page=%d&visibility=all&affiliation=owner&page=%d", githubReposPageSize, page)`,
decode into a per-page `[]ghRepo`, return `nil, err` on any error, append, `break` when
`len(batch) < githubReposPageSize`. Keep the existing mapping loop over the accumulated slice. Extend the doc comment with one sentence: it pages through all owned repos, up to `maxRepoPages`.
Update the `maxRepoPages` comment in `internal/forge/client.go:153-155` to say it bounds both the Forgejo (50/page → 1000 repos) and GitHub (100/page → 2000 repos) repo listings.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/forge -run 'TestGithubListRepos' -v`
Expected: all six `TestGithubListRepos*` PASS.

- [ ] **Step 5: Add a CHANGELOG entry** under `## [Unreleased]` → `### Fixed` (create the subsection if absent, after `### Added`/`### Changed`):

`- GitHub remote listings (\`bridge nav\` refresh, the picker's remote rows) now include every owned repo, not only the first 100 — \`ListRepos\` pages through \`/user/repos\` (#193).`

- [ ] **Step 6: Full verification**

Run: `gofmt -l . && go vet ./... && golangci-lint run && go test -race ./...`
Expected: no gofmt output, vet/lint clean, all packages `ok`.

- [ ] **Step 7: Commit**

```bash
git add internal/forge/github.go internal/forge/github_test.go internal/forge/client.go CHANGELOG.md
git commit -m "fix(forge): paginate GitHub ListRepos past the first 100 repos

Closes #193"
```
