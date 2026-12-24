// Package milestone closes a milestone after carrying its open issues over to
// another one. Moves come first and the close comes last, so a run that fails
// halfway leaves the milestone open and can simply be repeated.
package milestone

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/freaxnx01/bridge/internal/forge"
)

// Client is what closing a milestone needs from a forge client.
type Client interface {
	ListMilestones(ctx context.Context, owner, repo, state string) ([]forge.Milestone, error)
	ListOpenIssuesInMilestone(ctx context.Context, owner, repo string, milestone int) ([]forge.Issue, error)
	SetMilestone(ctx context.Context, owner, repo string, number, milestone int) (forge.Issue, error)
	CloseMilestone(ctx context.Context, owner, repo string, milestone int) (forge.Milestone, error)
}

// Request names the milestone to close. Target 0 means the backlog milestone.
type Request struct {
	Owner, Repo    string
	Source, Target int
}

// Result is a finished run. Target is "" when nothing moved.
type Result struct {
	Moved  []int
	Target string
}

var (
	// ErrNotFound is returned when the source milestone does not exist.
	ErrNotFound = errors.New("milestone not found")
	// ErrInvalidTarget is returned when the named target cannot take the issues.
	ErrInvalidTarget = errors.New("target must be another open milestone")
	// ErrNoTarget is returned when issues have to move but no target was found.
	ErrNoTarget = errors.New("no open backlog milestone: pick a target")
	// ErrNotDrained is returned when the source keeps listing open issues.
	ErrNotDrained = errors.New("milestone still lists open issues")
	// ErrNotApplied is returned when the forge accepts a move but drops it.
	ErrNotApplied = errors.New("the forge did not apply the milestone change")
)

// PartialError is a run that stopped after the checks passed. Issue is the
// issue that could not be moved, 0 when another step failed.
type PartialError struct {
	Moved []int
	Issue int
	Err   error
}

func (e *PartialError) Error() string {
	if e.Issue != 0 {
		return fmt.Sprintf("moved %d issues, then #%d failed: %v", len(e.Moved), e.Issue, e.Err)
	}
	return fmt.Sprintf("moved %d issues, then the run failed: %v", len(e.Moved), e.Err)
}

func (e *PartialError) Unwrap() error { return e.Err }

// defaultTarget is the title the issues go to when the request names no target.
const defaultTarget = "backlog"

// maxRounds bounds the list-and-move loop, so a forge whose listing never
// drains stops instead of looping forever. The milestone then stays open.
const maxRounds = 100

// Close moves the source milestone's open issues to the target and then closes
// it. A source that is already closed is only emptied. Open pull requests keep
// their milestone. Nothing is written when the request is refused.
func Close(ctx context.Context, client Client, req Request) (Result, error) {
	milestones, err := client.ListMilestones(ctx, req.Owner, req.Repo, "all")
	if err != nil {
		return Result{}, fmt.Errorf("list milestones of %s/%s: %w", req.Owner, req.Repo, err)
	}
	source, ok := findMilestone(milestones, req.Source)
	if !ok {
		return Result{}, fmt.Errorf("%w: %d in %s/%s", ErrNotFound, req.Source, req.Owner, req.Repo)
	}
	target, err := resolveTarget(milestones, source, req.Target)
	if err != nil {
		return Result{}, err
	}

	moved, err := drain(ctx, client, req, source, target)
	if err != nil {
		return Result{}, err
	}
	result := Result{Moved: moved}
	if len(moved) > 0 {
		result.Target = target.Title
	}
	if source.State == "closed" {
		return result, nil
	}
	if _, err := client.CloseMilestone(ctx, req.Owner, req.Repo, source.Number); err != nil {
		return Result{}, &PartialError{Moved: moved, Err: fmt.Errorf("close milestone %d of %s/%s: %w", source.Number, req.Owner, req.Repo, err)}
	}
	return result, nil
}

func findMilestone(milestones []forge.Milestone, number int) (forge.Milestone, bool) {
	for _, m := range milestones {
		if m.Number == number {
			return m, true
		}
	}
	return forge.Milestone{}, false
}

// resolveTarget picks the milestone the issues move to. It returns nil without
// an error when no target was named and no open backlog milestone other than
// the source exists: that is only a refusal once an issue has to move.
func resolveTarget(milestones []forge.Milestone, source forge.Milestone, target int) (*forge.Milestone, error) {
	if target == 0 {
		for _, m := range milestones {
			if m.Number != source.Number && m.State == "open" && strings.EqualFold(m.Title, defaultTarget) {
				return &m, nil
			}
		}
		return nil, nil
	}
	found, ok := findMilestone(milestones, target)
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: %d does not exist", ErrInvalidTarget, target)
	case found.Number == source.Number:
		return nil, fmt.Errorf("%w: %q is the milestone being closed", ErrInvalidTarget, found.Title)
	case found.State != "open":
		return nil, fmt.Errorf("%w: %q is closed", ErrInvalidTarget, found.Title)
	}
	return &found, nil
}

// drain moves the source's open issues to the target, listing again after each
// round because one forge page holds 50 issues. Issues already moved are
// skipped, so a listing that lags behind the writes neither loops nor moves
// twice.
func drain(ctx context.Context, client Client, req Request, source forge.Milestone, target *forge.Milestone) ([]int, error) {
	moved := make([]int, 0)
	done := map[int]bool{}
	for round := 0; round < maxRounds; round++ {
		issues, err := client.ListOpenIssuesInMilestone(ctx, req.Owner, req.Repo, source.Number)
		if err != nil {
			err = fmt.Errorf("list open issues in milestone %d of %s/%s: %w", source.Number, req.Owner, req.Repo, err)
			if len(moved) == 0 {
				return nil, err
			}
			return nil, &PartialError{Moved: moved, Err: err}
		}
		pending := pendingIssues(issues, source.Title, done)
		if len(pending) == 0 {
			return moved, nil
		}
		if target == nil {
			// Always the first round: nothing has been written yet.
			return nil, fmt.Errorf("%w: %q holds %d open issues", ErrNoTarget, source.Title, len(pending))
		}
		for _, number := range pending {
			if err := move(ctx, client, req, number, *target); err != nil {
				return nil, &PartialError{Moved: moved, Issue: number, Err: err}
			}
			moved = append(moved, number)
			done[number] = true
		}
	}
	return nil, &PartialError{Moved: moved, Err: fmt.Errorf("%w: %q in %s/%s after %d rounds", ErrNotDrained, source.Title, req.Owner, req.Repo, maxRounds)}
}

// pendingIssues keeps the issues that still carry the source's title and have
// not been moved yet. The title check matters because Forgejo's milestone
// filter resolves names before ids.
func pendingIssues(issues []forge.Issue, sourceTitle string, done map[int]bool) []int {
	out := make([]int, 0, len(issues))
	for _, issue := range issues {
		if issue.Milestone == sourceTitle && !done[issue.Number] {
			out = append(out, issue.Number)
		}
	}
	return out
}

// move assigns the target to one issue and verifies the forge applied it:
// GitHub answers 200 and silently drops the change when the token has no push
// access.
func move(ctx context.Context, client Client, req Request, number int, target forge.Milestone) error {
	issue, err := client.SetMilestone(ctx, req.Owner, req.Repo, number, target.Number)
	if err != nil {
		return fmt.Errorf("move %s/%s#%d to milestone %d: %w", req.Owner, req.Repo, number, target.Number, err)
	}
	if issue.Milestone != target.Title {
		return fmt.Errorf("%w: %s/%s#%d reads %q, not %q", ErrNotApplied, req.Owner, req.Repo, number, issue.Milestone, target.Title)
	}
	return nil
}
