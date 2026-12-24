package dispatch

import (
	"strings"
	"time"

	"github.com/freaxnx01/bridge/internal/forge"
)

// RepoInput is one repo's fetched state, kept as a plain struct so
// CollectCandidates stays testable without a network.
type RepoInput struct {
	Forge      string
	Owner      string
	Name       string
	Issues     []forge.Issue
	Milestones []forge.Milestone
	PRs        []forge.PullRequest
	// Comments are the threads of the repo's dispatch-eligible issues, keyed
	// by issue number, and CommentErrs the reads that failed. The attempt cap
	// counts from them; a missing entry counts as no prior attempt.
	Comments    map[int][]forge.Comment
	CommentErrs map[int]string
	// RedPRs are the open pipeline PRs whose required checks concluded red,
	// keyed by PR number. The caller reads them (one forge call per pipeline
	// PR); a PR missing here, read or not, keeps its WIP slot.
	RedPRs map[int]bool
}

// CollectCandidates filters each repo's issues to the eligible ones.
// Non-GitHub repos are skipped silently: ai-implement runs on GitHub Actions,
// so there is no pipeline to dispatch to elsewhere.
func CollectCandidates(repos []RepoInput) []Candidate {
	var out []Candidate
	for _, r := range repos {
		if r.Forge != "github" {
			continue
		}
		active := ActiveMilestone(r.Milestones)
		due := MilestoneDue(r.Milestones, active)
		for _, i := range r.Issues {
			if ok, _ := Eligible(i, active, r.PRs); !ok {
				continue
			}
			out = append(out, Candidate{
				Issue: i, Owner: r.Owner, Repo: r.Name,
				Milestone: active, MilestoneDue: due,
			})
		}
	}
	return out
}

// MilestoneDue returns the due date of the milestone named title, zero when
// the repo has no such milestone or it carries no due date.
func MilestoneDue(ms []forge.Milestone, title string) time.Time {
	for _, m := range ms {
		if m.Title == title {
			return m.DueOn
		}
	}
	return time.Time{}
}

// AgentPRs returns the repo's open PRs that hold a WIP slot candidate: opened
// by a trusted pipeline identity and closing one of the repo's open issues. A
// hand-written PR is not pipeline output, so it never consumes a slot, even
// when it closes an issue. An empty bots means DefaultPipelineBot alone, as
// for the attempt cap; an App's bot counts only once it is configured.
func AgentPRs(r RepoInput, bots []string) []forge.PullRequest {
	trusted := bots
	if len(trusted) == 0 {
		trusted = []string{DefaultPipelineBot}
	}
	var out []forge.PullRequest
	for _, pr := range r.PRs {
		if trustedAuthor(trusted, pr.Author) && closesAnyIssue(pr, r.Issues) {
			out = append(out, pr)
		}
	}
	return out
}

func closesAnyIssue(pr forge.PullRequest, issues []forge.Issue) bool {
	for _, i := range issues {
		if ClosesIssue(pr.Body, i.Number) {
			return true
		}
	}
	return false
}

// inFlightIssues returns the repo's issues whose dispatched run is still
// working: labelled ai-implement, carrying neither ai:done nor ai:failed, and
// with no open PR closing them yet. A run holds its slot from the moment it is
// dispatched, not from the moment its PR opens (#431).
//
// The dedup is against *any* open closing PR, not just the counted agent PRs,
// so a red pipeline PR's deliberately released slot stays released rather than
// coming back as an in-flight one.
func inFlightIssues(r RepoInput) []forge.Issue {
	var out []forge.Issue
	for _, i := range r.Issues {
		if !hasLabel(i.Labels, LabelAIImplement) {
			continue
		}
		if hasLabel(i.Labels, LabelAIDone) || hasLabel(i.Labels, LabelAIFailed) {
			continue
		}
		if HasOpenPR(r.PRs, i.Number) {
			continue
		}
		out = append(out, i)
	}
	return out
}

// CountOpenAgentPRs counts the open pipeline PRs (AgentPRs) per repo and in
// total. A PR in r.RedPRs is left out: its required checks concluded red, so
// it waits for a person and must not hold the lane up until morning.
//
// A dispatched run that has not opened its PR yet (inFlightIssues) counts
// exactly like an open agent PR. Otherwise a tick fired while an earlier
// dispatch is still implementing sees the slot as free and dispatches on top
// of it.
//
// An autonomous lane's PRs are left out of the global total entirely: that cap
// is the operator's review capacity, and nobody reviews them. They still count
// per repo, where the bound is conflicting concurrent PRs rather than review.
func CountOpenAgentPRs(repos []RepoInput, bots []string, autonomous func(owner, repo string) bool) (map[string]int, int) {
	byRepo := make(map[string]int, len(repos))
	total := 0
	for _, r := range repos {
		// Resolved once per repo: the answer cannot change within one repo, and
		// ResolveLane walks every lane's globs.
		skipGlobal := autonomous(r.Owner, r.Name)
		for _, pr := range AgentPRs(r, bots) {
			if r.RedPRs[pr.Number] {
				continue
			}
			byRepo[r.Name]++
			if !skipGlobal {
				total++
			}
		}
		for range inFlightIssues(r) {
			byRepo[r.Name]++
			if !skipGlobal {
				total++
			}
		}
	}
	return byRepo, total
}

// RequiredChecksRed reports whether any required check on a PR's head has
// concluded without passing. A required check still running is not red, nor
// is a failing optional one: only a verdict that blocks the merge frees the
// PR's slot.
func RequiredChecksRed(checks []forge.RollupCheck) bool {
	for _, c := range checks {
		if c.Required && c.Completed && !passingConclusion(c.Conclusion) {
			return true
		}
	}
	return false
}

// passingConclusion mirrors the merge card's passing set: a skipped or
// neutral check never ran against the code, so it does not block a merge.
func passingConclusion(c string) bool {
	switch strings.ToLower(c) {
	case "success", "neutral", "skipped":
		return true
	}
	return false
}

// MergeInOrder puts the decision groups back into the order Order produced.
// ApplyCaps only ever sees the acting candidates, so appending the
// out-of-window skips afterwards would render --dry-run — the review surface —
// out of ladder order.
func MergeInOrder(ordered []Candidate, groups ...[]Decision) []Decision {
	type key struct {
		repo   string
		number int
	}
	byKey := make(map[key]Decision)
	for _, g := range groups {
		for _, d := range g {
			byKey[key{d.Candidate.Repo, d.Candidate.Issue.Number}] = d
		}
	}
	out := make([]Decision, 0, len(byKey))
	for _, c := range ordered {
		if d, ok := byKey[key{c.Repo, c.Issue.Number}]; ok {
			out = append(out, d)
		}
	}
	return out
}

// AssignLanes resolves each candidate's lane in place, before ordering, so the
// cap walk and the label write read the same decision.
func AssignLanes(cs []Candidate, lanes []Lane, gate GateState) {
	for i := range cs {
		cs[i].Lane, cs[i].LaneReason = ResolveLane(lanes, cs[i].Owner, cs[i].Repo, gate)
	}
}

// LaneCounts reads each configured lane's spent counter for the occurrence it
// is currently in. The implicit default lane is bounded by the nightly cap, not
// by a lane ceiling, so it needs no entry here.
func LaneCounts(state State, cfg Config, now time.Time) map[string]int {
	out := make(map[string]int, len(cfg.Lanes))
	for _, l := range cfg.Lanes {
		out[l.Name] = state.DispatchesInLane(l.Name, l.WindowStart(cfg.Schedule, now))
	}
	return out
}

// AnyLaneActs reports whether any lane acts at now. The implicit default lane
// is always considered: a repo no configured lane claims still dispatches in
// it, on the top-level schedule.
func AnyLaneActs(cfg Config, now time.Time) bool {
	if DefaultLane().InWindow(cfg.Schedule, now) {
		return true
	}
	for _, l := range cfg.Lanes {
		if l.InWindow(cfg.Schedule, now) {
			return true
		}
	}
	return false
}
