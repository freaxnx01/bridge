package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
)

// retryReader is the forge surface the retry pass reads through: one run
// listing per repo, and one comment fetch per candidate.
type retryReader interface {
	GetIssue(ctx context.Context, owner, repo string, number int) (forge.Issue, []forge.Comment, error)
	ListWorkflowRuns(ctx context.Context, owner, repo, branch, headSHA string, limit int) ([]forge.WorkflowRun, error)
}

// collectRetries picks the issues whose last pipeline run stopped for a reason
// a re-dispatch can fix, and the skip rows for the ones it looked at and left
// alone. Each repo is read through its own owner's reader; an owner with none
// is skipped, exactly as its repos were never fetched. Non-GitHub repos are
// skipped silently: only GitHub Actions posts the run marker the decision reads.
func collectRetries(ctx context.Context, readerFor func(owner string) retryReader,
	repos []dispatch.RepoInput, now time.Time,
	maxAttempts int, bots []string) ([]dispatch.Candidate, []dispatch.Decision) {
	var cands []dispatch.Candidate
	var skips []dispatch.Decision
	for _, r := range repos {
		if r.Forge != "github" {
			continue
		}
		gh := readerFor(r.Owner)
		if gh == nil {
			continue
		}
		c, s := retriesForRepo(ctx, gh, r, now, maxAttempts, bots)
		cands = append(cands, c...)
		skips = append(skips, s...)
	}
	return cands, skips
}

// retriesForRepo evaluates one repo's retry candidates. A repo with none costs
// no API call at all — the label predicate decides that before any fetch.
func retriesForRepo(ctx context.Context, gh retryReader, r dispatch.RepoInput, now time.Time,
	maxAttempts int, bots []string) ([]dispatch.Candidate, []dispatch.Decision) {
	var pending []forge.Issue
	var skips []dispatch.Decision
	for _, i := range r.Issues {
		ok, reason := dispatch.RetryCandidate(i.Labels)
		switch {
		case ok:
			pending = append(pending, i)
		case reason != "":
			skips = append(skips, skipRetry(retryCandidate(r, i, ""), reason))
		}
	}
	if len(pending) == 0 {
		return nil, skips
	}

	runs, err := gh.ListWorkflowRuns(ctx, r.Owner, r.Name, "", "", runsPerRepo)
	if err != nil {
		// Not knowing whether a run is in flight must never read as "not in
		// flight": a retry on top of a running pipeline stacks two runs on one
		// issue, so the whole repo's candidates wait for the next tick.
		slog.Warn("dispatch: cannot read workflow runs — skipping this repo's retries",
			"repo", r.Name, "error", err)
		for _, i := range pending {
			skips = append(skips, skipRetry(retryCandidate(r, i, ""), "runs unreadable"))
		}
		return nil, skips
	}

	var cands []dispatch.Candidate
	for _, i := range pending {
		_, comments, err := gh.GetIssue(ctx, r.Owner, r.Name, i.Number)
		if err != nil {
			slog.Warn("dispatch: cannot read issue comments — skipping this retry",
				"repo", r.Name, "issue", i.Number, "error", err)
			skips = append(skips, skipRetry(retryCandidate(r, i, ""), "issue unreadable"))
			continue
		}
		a := dispatch.NextAction(dispatch.StateFor(i, comments, runs, r.PRs, now))
		if a.Kind != dispatch.ActionRetry {
			reason := a.Reason
			if reason == "" {
				reason = "no action"
			}
			skips = append(skips, skipRetry(retryCandidate(r, i, ""), reason))
			continue
		}
		if reason, capped := dispatch.AttemptCapReason(dispatch.AttemptCount(comments, bots), maxAttempts); capped {
			skips = append(skips, skipRetry(retryCandidate(r, i, ""), reason))
			continue
		}
		cands = append(cands, retryCandidate(r, i, a.Reason))
	}
	return cands, skips
}

// retryCandidate builds the candidate for one retry issue, with the same repo
// context collectCandidates gives a new dispatch so both go through one ladder.
func retryCandidate(r dispatch.RepoInput, i forge.Issue, reason string) dispatch.Candidate {
	active := dispatch.ActiveMilestone(r.Milestones)
	return dispatch.Candidate{
		Issue: i, Owner: r.Owner, Repo: r.Name,
		Milestone:    active,
		MilestoneDue: dispatch.MilestoneDue(r.Milestones, active),
		Retry:        true, RetryReason: reason,
	}
}

func skipRetry(c dispatch.Candidate, reason string) dispatch.Decision {
	return dispatch.Decision{Candidate: c, Dispatch: false, Reason: reason}
}

// collectRetriesForTick resolves the GitHub client the retry pass reads each
// owner's repos through. Without one there is nothing to read, and passing a
// typed-nil client as the interface would turn that into a nil dereference.
func collectRetriesForTick(ctx context.Context, clients *dispatchClients, repos []dispatch.RepoInput,
	now time.Time, maxAttempts int, bots []string) ([]dispatch.Candidate, []dispatch.Decision) {
	readerFor := func(owner string) retryReader {
		gh := clients.forOwner(owner).gh
		if gh == nil {
			return nil
		}
		return gh
	}
	return collectRetries(ctx, readerFor, repos, now, maxAttempts, bots)
}

// applyRetry re-dispatches one issue and reports whether the run has to be
// booked. From step 3 of the swap the pipeline has fired, so everything after
// it is accounting the ledger must not lose — exactly like the label/comment
// split on the new-dispatch path.
func applyRetry(ctx context.Context, gh *forge.GithubClient, d dispatch.Decision) (bool, error) {
	owner, repo, num := d.Candidate.Owner, d.Candidate.Repo, d.Candidate.Issue.Number
	if err := dispatch.Redispatch(ctx, gh, owner, repo, num, d.Candidate.Lane.EffectiveLabels()); err != nil {
		var re *dispatch.RedispatchError
		booked := errors.As(err, &re) && re.Step == 4
		return booked, fmt.Errorf("retry %s#%d: %w", repo, num, err)
	}
	if _, err := gh.CommentIssue(ctx, owner, repo, num,
		dispatch.RedispatchComment(d.Candidate.RetryReason)); err != nil {
		return true, fmt.Errorf("comment %s#%d: %w", repo, num, err)
	}
	return true, nil
}
