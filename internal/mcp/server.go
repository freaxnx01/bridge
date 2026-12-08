package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// NewServer builds the Bridge MCP server with the cross-forge tools
// registered. In read-only mode the write tools are not registered at all,
// so there is nothing to bypass.
func NewServer(deps Deps) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "bridge", Version: "v1"}, nil)

	// One line per request, for both auth modes — cmd/bridge/mcp.go builds the
	// static and the OAuth handler from this same server.
	srv.AddReceivingMiddleware(requestLogMiddleware)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_repos",
		Description: "List repositories across the configured GitHub and Forgejo owners (live).",
	}, deps.handleListRepos)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "read_file",
		Description: "Read a file's contents and blob sha from a repo's default branch.",
	}, deps.handleReadFile)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_tree",
		Description: "List a directory's entries (or the full tree, recursively) from a repo's default branch.",
	}, deps.handleListTree)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_code",
		Description: "Search code across configured (or requested) owners. GitHub-only for now — Forgejo has no code-search REST API, so a Forgejo target lands in warnings rather than returning silent zero results.",
	}, deps.handleSearchCode)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_issues",
		Description: "List open issues for a single repository (live), optionally only those in one milestone (title, or number given as a string).",
	}, deps.handleListIssues)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_issue",
		Description: "Read a single issue's body and comment thread (author, body, created, in order). Comments are capped at the newest 20; comments_truncated + total_comments signal when more exist.",
	}, deps.handleGetIssue)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_milestones",
		Description: "List a repo's milestones: number (GitHub milestone number; Forgejo milestone id — the value the issues API takes), title, state, due date, open/closed issue counts. state: open (default), closed or all.",
	}, deps.handleListMilestones)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_prs",
		Description: "List a repo's pull requests (number, title, state, draft, author, head/base branch, head SHA, url, created/updated), most recently updated first, one page of 100. state: open (default), closed or all. closes=N keeps only PRs whose body closes issue N. GitHub-only; a Forgejo target returns a warning.",
	}, deps.handleListPRs)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_pr",
		Description: "Read one pull request: body, merged, mergeable_state, head SHA, changed files (path, additions, deletions; capped at 100, files_truncated signals more), and checks on the head SHA — check-runs (name, status, conclusion, app) and commit statuses. A failed files/checks fetch lands in warnings without failing the call. GitHub-only; a Forgejo target returns a warning.",
	}, deps.handleGetPR)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_runs",
		Description: "List a repo's GitHub Actions runs, newest first: workflow name, event, status, conclusion, actor, triggering_actor, head branch/SHA, created, url. Optional branch / head_sha filters; limit defaults to 20, max 100. GitHub-only; a Forgejo target returns a warning.",
	}, deps.handleListRuns)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_git_forges",
		Description: "List the configured forge targets, whether each is configured, and which tools it supports. Makes no network requests.",
	}, deps.handleListGitForges)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "cross_forge_status",
		Description: "Return the cross-forge overview snapshot (ranked items, inbox, roadmap).",
	}, deps.handleCrossForgeStatus)

	if !deps.ReadOnly {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "create_issue",
			Description: "Create an issue, optionally in a milestone (title, or number given as a string). Without confirm=true this returns a draft and creates nothing; the draft shows the resolved milestone.",
		}, deps.handleCreateIssue)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "create_repo",
			Description: "Create a repository. The owner input selects which account's token to use — the repo is created under that token's account, which may differ. Without confirm=true this returns a draft and creates nothing.",
		}, deps.handleCreateRepo)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "update_repo",
			Description: "Update a repo's description, topics, visibility, and/or archived state. Without confirm=true this returns a draft and changes nothing. Setting archived=true additionally requires the server to run with --allow-destructive.",
		}, deps.handleUpdateRepo)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "close_issue",
			Description: "Close an issue. Without confirm=true this returns a draft and closes nothing.",
		}, deps.handleCloseIssue)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "update_issue",
			Description: "Update an issue's title and/or body. Without confirm=true this returns a draft and updates nothing.",
		}, deps.handleUpdateIssue)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "set_milestone",
			Description: "Assign, change or clear (clear=true) an issue's milestone, by milestone title, or number given as a string. Without confirm=true this returns a draft showing the resolved milestone and changes nothing.",
		}, deps.handleSetMilestone)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "add_labels",
			Description: "Add labels to an issue. Without confirm=true this returns a draft and adds nothing.",
		}, deps.handleAddLabels)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "comment_issue",
			Description: "Post a comment on an issue. Without confirm=true this returns a draft and posts nothing.",
		}, deps.handleCommentIssue)

		mcp.AddTool(srv, &mcp.Tool{
			Name:        "put_file",
			Description: "Create or update a file directly on the repo's default branch, within a server-side path allowlist. No branch/PR — git history is the rollback. Without confirm=true this returns a draft and writes nothing. Updating an existing file requires sha (read it via read_file or list_tree first).",
		}, deps.handlePutFile)
	}

	return srv
}
