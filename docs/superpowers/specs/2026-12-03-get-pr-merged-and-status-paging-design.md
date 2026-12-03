# get_pr `merged:false` and commit-status paging (#334)

Follow-up from the review of #332 (#326). Two small, independent fixes in the MCP PR tools.

## Problem

1. `forge.PullRequest.Merged` is tagged `json:"merged,omitempty"` (`internal/forge/client.go:250`), so an unmerged PR serializes without a `merged` key. `get_pr` advertises `merged` in its description (`internal/mcp/server.go:55`).
2. `GithubClient.ListCommitStatuses` calls `/commits/{sha}/status` with no `per_page` (`internal/forge/github_pulls.go:156`), so GitHub pages `statuses` at 30 and later contexts vanish silently. `ListCheckRuns` and `ListPullRequestFiles` already use `per_page=100`.

## Design

- `Merged` becomes `json:"merged"` (drop `omitempty`). `get_pr` then emits `"merged": false` for an unmerged PR.
- `ListCommitStatuses` requests `/commits/{sha}/status?per_page=100`, same shape as `ListCheckRuns`. No pagination loop.
- No change to dispatch, the cockpit, Forgejo, or any other code path.

## Assumptions

- **A1** [high] Fix by dropping `omitempty` on the shared struct field. Rejected: a get_pr-only DTO or custom `MarshalJSON`. `forge.PullRequest` is serialized only by the MCP tools (`internal/mcp/tools_prs.go:121`); the cockpit and merge paths use it as a Go value (`internal/cockpit/collector.go:73`, `cmd/bridge/merge.go:31`), so no other wire format changes.
- **A2** [high] The existing `TestGithubListCommitStatuses_UsesCombinedStatus` asserts the bare URI (`internal/forge/github_pulls_test.go:111`); it is updated to the `?per_page=100` URI, as the AC requires. "Dispatch behaviour and tests unchanged" is read as dispatch only.
- **A3** [med] Only the first 100 contexts are fetched; no page loop and no truncation signal. Rejected: following `Link` headers or emitting a warning. `ListCheckRuns` makes the same first-page-100 trade-off (`internal/forge/github_pulls.go:123`), and the issue asks for `per_page=100` to match.
- **A4** [high] Forgejo is untouched: it does not implement `prReader` (`internal/mcp/tools_prs_test.go:445`).

## Consequences

- `list_prs` output also gains `"merged": false` for open and closed-unmerged PRs (same struct). This is the same fix applied consistently, not a decision.
- Responses grow by one short key per PR.
