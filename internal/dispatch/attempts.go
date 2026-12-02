package dispatch

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/freaxnx01/bridge/internal/forge"
)

// reportHeadingRE matches the heading that opens every report
// check-attempt-cap.sh counts. It is anchored to the start of a *line*, not of
// the body: a report that ever gains a preamble or a leading blank line must
// still count, because a heading we fail to recognise silently reads as zero
// attempts and the cap never fires. A quoted or indented heading does not match,
// and a paused run is headed "## ai-implement paused", so neither inflates the
// count.
var reportHeadingRE = regexp.MustCompile(`(?m)^## ai-implement run`)

// These mirror the cap's jq `capture` calls; like capture, the first match wins.
var (
	reportTurnsRE = regexp.MustCompile(`Turns:\*\* ([0-9]+)`)
	reportCostRE  = regexp.MustCompile(`Cost:\*\* \$([0-9.]+)`)
)

// IsNonStartReport reports whether a run report states 0 turns AND $0.00: the
// run never reached the agent, so the cap does not count it as an attempt. A
// report missing either field fails closed and counts, exactly as the cap does.
func IsNonStartReport(body string) bool {
	turns := reportTurnsRE.FindStringSubmatch(body)
	cost := reportCostRE.FindStringSubmatch(body)
	if turns == nil || cost == nil {
		return false
	}
	t, terr := strconv.Atoi(turns[1])
	c, cerr := strconv.ParseFloat(cost[1], 64)
	return terr == nil && cerr == nil && t == 0 && c == 0
}

// AttemptCount counts the pipeline's run reports that were real attempts —
// agent-workflow check-attempt-cap.sh's prior_attempts. Only the pipeline's
// own identity counts (ADR-021): bridge may undercount a forged report, which
// costs one wasted tick, but never overcounts, which would stall an issue.
func AttemptCount(comments []forge.Comment) int {
	n := 0
	for _, c := range comments {
		if c.Author != pipelineReportAuthor || !reportHeadingRE.MatchString(c.Body) {
			continue
		}
		if !IsNonStartReport(c.Body) {
			n++
		}
	}
	return n
}

// AttemptCapReason returns the skip reason when count has reached max. A max
// of zero or less disables the cap, like the pipeline's max-attempts: 0.
func AttemptCapReason(count, max int) (string, bool) {
	if max <= 0 || count < max {
		return "", false
	}
	return fmt.Sprintf("attempt cap %d/%d", count, max), true
}

// ApplyAttemptCap splits fresh candidates into those still dispatchable and
// skip decisions for the ones whose prior attempts reached max. An unreadable
// thread skips the issue for this tick rather than guessing it is under the cap.
func ApplyAttemptCap(cs []Candidate, repos []RepoInput, max int) ([]Candidate, []Decision) {
	if max <= 0 {
		return cs, nil
	}
	byRepo := make(map[string]RepoInput, len(repos))
	for _, r := range repos {
		byRepo[r.Owner+"/"+r.Name] = r
	}
	var keep []Candidate
	var skips []Decision
	for _, c := range cs {
		if reason, skip := attemptSkip(byRepo[c.Owner+"/"+c.Repo], c.Issue.Number, max); skip {
			skips = append(skips, Decision{Candidate: c, Reason: reason})
			continue
		}
		keep = append(keep, c)
	}
	return keep, skips
}

func attemptSkip(r RepoInput, number, max int) (string, bool) {
	if _, failed := r.CommentErrs[number]; failed {
		return "comments unreadable", true
	}
	return AttemptCapReason(AttemptCount(r.Comments[number]), max)
}
