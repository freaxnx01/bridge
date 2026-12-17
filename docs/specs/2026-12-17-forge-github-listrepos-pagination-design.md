# Paginate `GithubClient.ListRepos` — design

Issue: #193 · Size: small change · Mode: `/enrich --quick --headless` (no human review before dispatch)

## Intent

`GithubClient.ListRepos` (`internal/forge/github.go:426-457`) requests
`/user/repos?per_page=100&visibility=all&affiliation=owner` once. Past 100 owned
repos the surplus silently vanishes from remote listings (`bridge nav` refresh,
the picker's remote rows). No error surfaces. Fix: read every page.

## Goals / non-goals

- **Goal:** `ListRepos` returns every repo across all pages, same mapping as today.
- **Goal:** an error on any page fails the whole call (no silent partial list).
- **Non-goal:** paginating `GitlabClient.ListRepos` (`internal/forge/gitlab.go:59-61`),
  which has the same single-page shape. Separate issue if wanted.
- **Non-goal:** touching `ListOpenPullRequests` / `ListPullRequests`, also single-page.
- **Anti-goal:** changing the endpoint, query filters (`visibility=all`,
  `affiliation=owner`) or the `RepoRef` mapping — the #292/obsidian-it behaviour
  is locked by `TestGithubListRepos` and `TestGithubListRepos_ArchivedReturnedWithFlag`.

## Approaches

1. **`page=N` loop, stop on a short page, bounded by `maxRepoPages`** — chosen.
   Every other paginated GitHub REST call in this file already does exactly this:
   `listOpenIssues` (`github.go:639-653`), `ListMilestones` (`github.go:1059-1075`),
   `ensureLabels` (`github.go:240-244`), `listIssueComments` (`github.go:728-737`).
   Needs no change to the shared `get` helper.
2. **Follow `Link: rel="next"`** — what the issue names first. Rejected: `get`
   (`github.go:36-55`) discards response headers, so this needs a new
   header-returning helper used by one caller, a second pagination style in
   the file, and `Link` parsing. The issue explicitly allows the page loop.
3. **GraphQL `viewer.repositories` with `pageInfo`** — rejected: different
   field shapes (visibility, topics) would need a new mapping and new tests
   for the same output.

## Design

- Loop `page := 1; page <= maxRepoPages; page++`, request
  `/user/repos?per_page=100&visibility=all&affiliation=owner&page=N`, append,
  `break` when `len(batch) < 100`.
- Reuse `maxRepoPages` (`internal/forge/client.go:153-156`, = 20, already the
  Forgejo repo-listing backstop) → 2000 GitHub repos before the loop stops.
  Update its comment to say it is shared by both clients.
- Introduce `const githubReposPageSize = 100` next to the function, mirroring
  `githubIssuesPageSize` / `githubLabelsPageSize`.
- Mapping loop unchanged; extract nothing else.

## Tests (TDD)

- `TestGithubListRepos_PaginatesPastTheFirstPage`: fake server returns 100 repos
  on page 1, 2 on page 2; assert 102 repos, last one from page 2, pages requested
  `1,2`, `per_page=100`, and `visibility=all` + `affiliation=owner` on every page.
- `TestGithubListRepos_ErrorOnLaterPageFailsTheCall`: page 2 returns 500; assert
  error and nil result.
- Existing `TestGithubListRepos*` tests keep passing unchanged (their single
  short page now also exercises the stop condition).

## Left to the builder

Variable names; whether to collect raw `ghRepo`s first or map per page.
