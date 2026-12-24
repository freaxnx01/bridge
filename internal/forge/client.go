package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ErrRepoExists is returned by CreateRepo when the repo already exists.
var ErrRepoExists = errors.New("repo already exists")

// ErrSearchRateLimited is returned by SearchCode when the forge's
// (typically much tighter) code-search rate limit is exhausted, so callers
// can distinguish "search is throttled" from "search found nothing."
var ErrSearchRateLimited = errors.New("code search rate limit exceeded")

// APIError is a forge's own refusal of a write: the HTTP status it answered
// with and the message it gave. Callers that have to show the forge's wording
// (a merge GitHub refuses on branch protection) read Message; everyone else
// treats it as a plain error.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("forge refused with %d: %s", e.Status, e.Message)
}

// apiMessage is the "message" field of a forge's JSON error body, falling back
// to the trimmed raw body when it is not JSON (a proxy's HTML page, say).
func apiMessage(body []byte) string {
	var m struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &m); err == nil && m.Message != "" {
		return m.Message
	}
	return strings.TrimSpace(string(body))
}

// CodeMatch is one matching line from a code search.
type CodeMatch struct {
	Repo string `json:"repo"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// escapePathSegments percent-escapes each "/"-delimited segment of p so a
// segment cannot reinterpret the request URL (inject a query string,
// fragment, or extra path segment) while preserving p's directory structure.
func escapePathSegments(p string) string {
	segments := strings.Split(p, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}

// isEmptyRepoMessage reports whether a 404/409 error body from a contents or
// git-data endpoint describes a repo with no commits yet, as opposed to a
// missing path. Both GitHub and Forgejo phrase this as an "message" field
// containing "empty" ("This repository is empty." / "repository is empty"),
// so a substring check covers both without hardcoding either forge's exact
// wording.
func isEmptyRepoMessage(body []byte) bool {
	var m struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(m.Message), "empty")
}

// treeEntryType normalizes a git tree entry's (type, mode) pair — "blob"/
// "tree"/"commit" per the Git Trees API — into the file/dir/symlink/submodule
// vocabulary the contents API uses natively, so ListTree reports one
// consistent Type regardless of which API shape answered the call.
func treeEntryType(apiType, mode string) string {
	switch apiType {
	case "tree":
		return "dir"
	case "commit":
		return "submodule"
	case "blob":
		if mode == "120000" {
			return "symlink"
		}
		return "file"
	default:
		return apiType
	}
}

type RepoRef struct {
	Forge         string    `json:"forge"`
	Owner         string    `json:"owner"`
	Name          string    `json:"name"`
	DefaultBranch string    `json:"default_branch"`
	Description   string    `json:"description,omitempty"`
	Topics        []string  `json:"topics,omitempty"`
	Visibility    string    `json:"visibility,omitempty"`
	Archived      bool      `json:"archived,omitempty"`
	HTMLURL       string    `json:"html_url"`
	SSHURL        string    `json:"ssh_url,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
}

type Issue struct {
	Forge     string    `json:"forge"`
	Repo      string    `json:"repo"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	State     string    `json:"state,omitempty"`
	Body      string    `json:"body,omitempty"`
	Labels    []string  `json:"labels,omitempty"`
	Milestone string    `json:"milestone,omitempty"`
	Updated   time.Time `json:"updated,omitempty"`
	Created   time.Time `json:"created,omitempty"`
}

// TreeEntry is one path in a repo tree listing. Type is one of "file", "dir",
// "symlink", or "submodule" — normalized across GitHub's contents/trees API
// shapes and Forgejo's equivalent.
type TreeEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size,omitempty"`
	SHA  string `json:"sha"`
}

// maxCommentPages bounds GetIssue's comment pagination loop so a runaway
// thread can't page forever: each forge stops once it has paged this many
// times, even if the forge reports more comments remain. Comment-count
// truncation to the newest handful is the MCP handler's job (see
// maxIssueComments in internal/mcp/tools_read.go) — this is only a safety
// backstop against unbounded API calls.
const maxCommentPages = 20

// maxLabelPages bounds the repo-label pagination loop in each client's
// ensure-label helper, the same safety backstop maxCommentPages is. A repo
// with more labels than this pages can hold is pathological; the loop stops
// rather than calling the API forever.
const maxLabelPages = 10

// maxRepoPages bounds the owner repo-listing pagination loop, the same safety
// backstop as maxCommentPages: at Forgejo's default 50 items per page it
// covers 1000 repos, and at GitHub's 100 per page 2000, before the loop gives
// up.
const maxRepoPages = 20

// Comment is a single issue comment.
type Comment struct {
	ID      int       `json:"id"`
	Author  string    `json:"author,omitempty"`
	Body    string    `json:"body"`
	Created time.Time `json:"created,omitempty"`
}

// Milestone is a repo milestone. Number is the value the forge's issues API
// takes: GitHub's milestone number, Forgejo's milestone id. DueOn is zero when unset.
type Milestone struct {
	Number       int       `json:"number"`
	Title        string    `json:"title"`
	State        string    `json:"state,omitempty"`
	DueOn        time.Time `json:"due_on,omitzero"`
	OpenIssues   int       `json:"open_issues"`
	ClosedIssues int       `json:"closed_issues"`
}

// milestonePatchResponse is the slice of a PATCHed issue SetMilestone reads
// back, shared by both forges. Milestone is nil when none is set.
type milestonePatchResponse struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	HTMLURL   string    `json:"html_url"`
	UpdatedAt time.Time `json:"updated_at"`
	Milestone *struct {
		Title string `json:"title"`
	} `json:"milestone"`
}

// toIssue maps the response to an Issue on the given forge and repo.
func (r milestonePatchResponse) toIssue(forgeName, repo string) Issue {
	is := Issue{
		Forge: forgeName, Repo: repo,
		Number: r.Number, Title: r.Title, State: r.State,
		URL: r.HTMLURL, Updated: r.UpdatedAt,
	}
	if r.Milestone != nil {
		is.Milestone = r.Milestone.Title
	}
	return is
}

// maxMilestonePages bounds the milestone pagination loop in each client's
// ListMilestones, the same safety backstop as maxLabelPages.
const maxMilestonePages = 10

// milestoneWire is the milestone JSON shared by both forges; ID is Forgejo's
// key, Number GitHub's.
type milestoneWire struct {
	ID           int        `json:"id"`
	Number       int        `json:"number"`
	Title        string     `json:"title"`
	State        string     `json:"state"`
	DueOn        *time.Time `json:"due_on"`
	OpenIssues   int        `json:"open_issues"`
	ClosedIssues int        `json:"closed_issues"`
}

// toMilestone maps the wire form; number is the forge-specific issues-API value.
func (m milestoneWire) toMilestone(number int) Milestone {
	ms := Milestone{
		Number: number, Title: m.Title, State: m.State,
		OpenIssues: m.OpenIssues, ClosedIssues: m.ClosedIssues,
	}
	if m.DueOn != nil {
		ms.DueOn = *m.DueOn
	}
	return ms
}

// PullRequest is a pull request. Body is needed to resolve "Closes #N".
// MergeableState and ChangedFiles are only populated by the single-PR endpoint.
// HeadRepo and BaseRepo are "owner/name"; equal means the head branch lives in
// the base repo rather than a fork.
type PullRequest struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	Body           string    `json:"body,omitempty"`
	Draft          bool      `json:"draft"`
	State          string    `json:"state,omitempty"`
	Author         string    `json:"author,omitempty"`
	HeadRef        string    `json:"head_ref,omitempty"`
	HeadSHA        string    `json:"head_sha,omitempty"`
	HeadRepo       string    `json:"head_repo,omitempty"`
	BaseRef        string    `json:"base_ref,omitempty"`
	BaseRepo       string    `json:"base_repo,omitempty"`
	URL            string    `json:"url,omitempty"`
	Created        time.Time `json:"created,omitempty"`
	Updated        time.Time `json:"updated,omitempty"`
	Merged         bool      `json:"merged,omitempty"`
	MergeableState string    `json:"mergeable_state,omitempty"`
	ChangedFiles   int       `json:"changed_files,omitempty"`
}

// PRFile is one file changed by a pull request. Patch is the file's unified
// diff hunks, empty when the forge reported none (a binary or too-large file)
// — it is source code, so a caller that serves the file list openly clears it.
type PRFile struct {
	Path      string `json:"path"`
	Status    string `json:"status,omitempty"` // added | modified | removed | renamed | …
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch,omitempty"`
}

// CheckRun is a check-run on a commit. Conclusion is empty until the run
// completes. App is the reporting app's slug (e.g. "github-actions").
type CheckRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	App        string `json:"app,omitempty"`
}

// RollupCheck is one check on a PR's head commit as GitHub's status-check
// rollup reports it: a check run or a legacy commit status, normalized.
// Required says whether branch protection or a ruleset requires it for this
// PR; Conclusion is lower-case and empty while the check is not Completed.
type RollupCheck struct {
	Name       string `json:"name"`
	Required   bool   `json:"required"`
	Completed  bool   `json:"completed"`
	Conclusion string `json:"conclusion,omitempty"`
}

// CommitStatus is the latest legacy commit status for one context.
type CommitStatus struct {
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
}

// WorkflowRun is one GitHub Actions run. Actor is who the run is attributed
// to; TriggeringActor is who actually caused it (they differ on re-runs and
// bot-triggered events). DisplayTitle is what GitHub shows for the run — the
// issue title for an `issues` event, the workflow name for a manual dispatch.
type WorkflowRun struct {
	Name            string    `json:"name"`
	DisplayTitle    string    `json:"display_title,omitempty"`
	Event           string    `json:"event"`
	Status          string    `json:"status"`
	Conclusion      string    `json:"conclusion,omitempty"`
	Actor           string    `json:"actor"`
	TriggeringActor string    `json:"triggering_actor"`
	HeadBranch      string    `json:"head_branch,omitempty"`
	HeadSHA         string    `json:"head_sha"`
	Created         time.Time `json:"created"`
	URL             string    `json:"url"`
}

type Client interface {
	Name() string
	ListRepos(ctx context.Context, owner string) ([]RepoRef, error)
	ListOpenIssues(ctx context.Context, owner, repo string) ([]Issue, error)
}
