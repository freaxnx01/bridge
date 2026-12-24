package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func repoPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// do sends a request whose response body the caller does not need, and turns
// any status ≥ 400 into an *APIError carrying the forge's own message. body is
// marshalled as JSON when non-nil.
func (c *GithubClient) do(ctx context.Context, method, path string, body any) error {
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }() // best-effort close
	if resp.StatusCode < 400 {
		return nil
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("github %s %s: %s: read body: %w", method, path, resp.Status, err)
	}
	return &APIError{Status: resp.StatusCode, Message: apiMessage(raw)}
}

// MergePullRequest merges a pull request with the given method, pinned to sha:
// GitHub refuses the merge when the head has moved since, so the merge can only
// ever land the commit the caller decided on.
func (c *GithubClient) MergePullRequest(ctx context.Context, owner, repo string, number int, sha, method string) error {
	body := struct {
		MergeMethod string `json:"merge_method"`
		SHA         string `json:"sha"`
	}{MergeMethod: method, SHA: sha}
	return c.do(ctx, http.MethodPut, fmt.Sprintf("%s/pulls/%d/merge", repoPath(owner, repo), number), body)
}

// DeleteBranch deletes a branch ref. A branch that is already gone — GitHub's
// own delete_branch_on_merge got there first — counts as deleted, so the call
// is idempotent.
func (c *GithubClient) DeleteBranch(ctx context.Context, owner, repo, ref string) error {
	path := repoPath(owner, repo) + "/git/refs/heads/" + escapePathSegments(ref)
	err := c.do(ctx, http.MethodDelete, path, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && strings.Contains(apiErr.Message, "Reference does not exist") {
		return nil
	}
	return err
}

// ListPRComments returns a pull request's issue-comment thread. A PR is an
// issue for that endpoint, so this is the issue reader under its PR name.
func (c *GithubClient) ListPRComments(ctx context.Context, owner, repo string, number int) ([]Comment, error) {
	return c.listIssueComments(ctx, owner, repo, number)
}

// GetPullRequest returns one pull request, including the fields only the
// single-PR endpoint reports (mergeable_state, changed_files).
func (c *GithubClient) GetPullRequest(ctx context.Context, owner, repo string, number int) (PullRequest, error) {
	var raw ghPull
	if err := c.get(ctx, fmt.Sprintf("%s/pulls/%d", repoPath(owner, repo), number), &raw); err != nil {
		return PullRequest{}, err
	}
	return raw.toPullRequest(), nil
}

// ListPullRequestFiles returns the first page (100) of a pull request's
// changed files.
func (c *GithubClient) ListPullRequestFiles(ctx context.Context, owner, repo string, number int) ([]PRFile, error) {
	var raw []struct {
		Filename  string `json:"filename"`
		Status    string `json:"status"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
		Patch     string `json:"patch"`
	}
	if err := c.get(ctx, fmt.Sprintf("%s/pulls/%d/files?per_page=100", repoPath(owner, repo), number), &raw); err != nil {
		return nil, err
	}
	out := make([]PRFile, 0, len(raw))
	for _, f := range raw {
		out = append(out, PRFile{
			Path: f.Filename, Status: f.Status,
			Additions: f.Additions, Deletions: f.Deletions, Patch: f.Patch,
		})
	}
	return out, nil
}

// ListCheckRuns returns the first page (100) of check-runs on a commit.
func (c *GithubClient) ListCheckRuns(ctx context.Context, owner, repo, sha string) ([]CheckRun, error) {
	var raw struct {
		CheckRuns []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			App        struct {
				Slug string `json:"slug"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	path := repoPath(owner, repo) + "/commits/" + url.PathEscape(sha) + "/check-runs?per_page=100"
	if err := c.get(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make([]CheckRun, 0, len(raw.CheckRuns))
	for _, r := range raw.CheckRuns {
		out = append(out, CheckRun{Name: r.Name, Status: r.Status, Conclusion: r.Conclusion, App: r.App.Slug})
	}
	return out, nil
}

// ListCommitStatuses returns the first page (100) of the combined status's
// per-context entries — the latest status for each context on the commit.
func (c *GithubClient) ListCommitStatuses(ctx context.Context, owner, repo, sha string) ([]CommitStatus, error) {
	var raw struct {
		Statuses []struct {
			Context     string `json:"context"`
			State       string `json:"state"`
			Description string `json:"description"`
			TargetURL   string `json:"target_url"`
		} `json:"statuses"`
	}
	path := repoPath(owner, repo) + "/commits/" + url.PathEscape(sha) + "/status?per_page=100"
	if err := c.get(ctx, path, &raw); err != nil {
		return nil, err
	}
	out := make([]CommitStatus, 0, len(raw.Statuses))
	for _, s := range raw.Statuses {
		out = append(out, CommitStatus{Context: s.Context, State: s.State, Description: s.Description, URL: s.TargetURL})
	}
	return out, nil
}

type ghWorkflowRun struct {
	Name         string `json:"name"`
	DisplayTitle string `json:"display_title"`
	Event        string `json:"event"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	Actor        struct {
		Login string `json:"login"`
	} `json:"actor"`
	TriggeringActor struct {
		Login string `json:"login"`
	} `json:"triggering_actor"`
	HeadBranch string    `json:"head_branch"`
	HeadSHA    string    `json:"head_sha"`
	CreatedAt  time.Time `json:"created_at"`
	HTMLURL    string    `json:"html_url"`
}

// ListWorkflowRuns returns up to limit Actions runs, newest first, optionally
// narrowed to a branch and/or head commit. Empty filters are omitted.
func (c *GithubClient) ListWorkflowRuns(ctx context.Context, owner, repo, branch, headSHA string, limit int) ([]WorkflowRun, error) {
	q := url.Values{}
	if branch != "" {
		q.Set("branch", branch)
	}
	if headSHA != "" {
		q.Set("head_sha", headSHA)
	}
	q.Set("per_page", strconv.Itoa(limit))
	var raw struct {
		WorkflowRuns []ghWorkflowRun `json:"workflow_runs"`
	}
	if err := c.get(ctx, repoPath(owner, repo)+"/actions/runs?"+q.Encode(), &raw); err != nil {
		return nil, err
	}
	out := make([]WorkflowRun, 0, len(raw.WorkflowRuns))
	for _, r := range raw.WorkflowRuns {
		out = append(out, WorkflowRun{
			Name: r.Name, DisplayTitle: r.DisplayTitle, Event: r.Event, Status: r.Status, Conclusion: r.Conclusion,
			Actor: r.Actor.Login, TriggeringActor: r.TriggeringActor.Login,
			HeadBranch: r.HeadBranch, HeadSHA: r.HeadSHA, Created: r.CreatedAt, URL: r.HTMLURL,
		})
	}
	return out, nil
}

// prCheckRollupQuery reads the head commit's status-check rollup with each
// check's requiredness for this PR, so branch protection and rulesets are
// both honoured without reading either.
const prCheckRollupQuery = `query($owner:String!, $name:String!, $number:Int!){
  repository(owner:$owner, name:$name){
    pullRequest(number:$number){
      commits(last:1){ nodes{ commit{ statusCheckRollup{ contexts(first:100){ nodes{
        __typename
        ... on CheckRun{ name status conclusion isRequired(pullRequestNumber:$number) }
        ... on StatusContext{ context state isRequired(pullRequestNumber:$number) }
      }}}}}}
    }
  }
}`

type ghRollupContext struct {
	Typename   string `json:"__typename"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Context    string `json:"context"`
	State      string `json:"state"`
	IsRequired bool   `json:"isRequired"`
}

// toRollupCheck normalizes a check run or a commit status. A status is still
// going while PENDING or EXPECTED; any other state is its conclusion.
func (c ghRollupContext) toRollupCheck() RollupCheck {
	if c.Typename == "StatusContext" {
		done := c.State != "PENDING" && c.State != "EXPECTED"
		out := RollupCheck{Name: c.Context, Required: c.IsRequired, Completed: done}
		if done {
			out.Conclusion = strings.ToLower(c.State)
		}
		return out
	}
	return RollupCheck{Name: c.Name, Required: c.IsRequired,
		Completed: c.Status == "COMPLETED", Conclusion: strings.ToLower(c.Conclusion)}
}

// PRCheckRollup returns the checks on a PR's head commit (first 100), each
// marked with whether it is required for the PR. One GraphQL call.
func (c *GithubClient) PRCheckRollup(ctx context.Context, owner, repo string, number int) ([]RollupCheck, error) {
	var data struct {
		Repository struct {
			PullRequest struct {
				Commits struct {
					Nodes []struct {
						Commit struct {
							StatusCheckRollup *struct {
								Contexts struct {
									Nodes []ghRollupContext `json:"nodes"`
								} `json:"contexts"`
							} `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": owner, "name": repo, "number": number}
	if err := c.graphqlPost(ctx, prCheckRollupQuery, vars, &data); err != nil {
		return nil, err
	}
	var out []RollupCheck
	for _, n := range data.Repository.PullRequest.Commits.Nodes {
		if n.Commit.StatusCheckRollup == nil {
			continue
		}
		for _, ctxNode := range n.Commit.StatusCheckRollup.Contexts.Nodes {
			out = append(out, ctxNode.toRollupCheck())
		}
	}
	return out, nil
}
