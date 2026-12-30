package dispatchrun

import (
	"context"
	"log/slog"
	"regexp"
	"strings"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

var (
	implementUsesRE = regexp.MustCompile(`(?m)^\s*uses:\s*\S*(?:agent|claude)-implement\.yml`)
	workflowPushRE  = regexp.MustCompile(`(?m)^\s*app-token-workflows-write:[^\S\n]*true(?:\s|$)`)
)

// ResolveWorkflowPush answers, for every repo with a candidate whose plan
// writes workflow files, whether its agent.yml lets the pipeline's App token
// push them. A repo with no such candidate is never fetched.
//
// The answer is deliberately not cached: an operator who sets the input expects
// the next tick to act on it, and a memo would hide the opt-in for its TTL.
func ResolveWorkflowPush(ctx context.Context, cands []dispatch.Candidate, fetch GateFetcher) dispatch.WorkflowPushState {
	state := dispatch.WorkflowPushState{}
	for _, c := range cands {
		key := dispatch.RepoKey(c.Owner, c.Repo)
		if _, answered := state[key]; answered || !dispatch.PlanWritesWorkflows(c.Issue.Body) {
			continue
		}
		content, found, err := fetch(ctx, c.Owner, c.Repo)
		if err != nil {
			slog.Warn("dispatch: cannot read agent.yml — the candidate is held for this tick",
				"owner", c.Owner, "repo", c.Repo, "error", err)
			state[key] = dispatch.WorkflowPushUnreadable
			continue
		}
		state[key] = dispatch.WorkflowPushDenied
		if found && agentYAMLAllowsWorkflowPush(content) {
			state[key] = dispatch.WorkflowPushAllowed
		}
	}
	return state
}

// agentYAMLAllowsWorkflowPush reports whether the implement job opts into
// pushing workflow files, like agent-workflow's agent_yml_sets_workflows_write.
// Another job's opt-in does not count. When no job names the implement workflow
// the opt-in cannot be attributed, and any one counts.
func agentYAMLAllowsWorkflowPush(b []byte) bool {
	anyImplement, anyOptIn := false, false
	for _, job := range workflowJobs(string(b)) {
		implement, optIn := implementUsesRE.MatchString(job), workflowPushRE.MatchString(job)
		if implement && optIn {
			return true
		}
		anyImplement = anyImplement || implement
		anyOptIn = anyOptIn || optIn
	}
	return anyOptIn && !anyImplement
}

// workflowJobs splits a workflow file into the text of each job, comments
// dropped. It goes by indentation because bridge carries no YAML dependency.
func workflowJobs(content string) []string {
	var jobs []string
	inJobs, jobIndent := false, -1
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case indent == 0:
			inJobs, jobIndent = strings.HasPrefix(line, "jobs:"), -1
		case !inJobs:
		case jobIndent < 0 || indent == jobIndent:
			jobIndent = indent
			jobs = append(jobs, "")
		default:
			jobs[len(jobs)-1] += line + "\n"
		}
	}
	return jobs
}
