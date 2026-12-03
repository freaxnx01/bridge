package dispatch

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/freaxnx01/bridge/internal/forge"
)

// DefaultPipelineBot is the identity GitHub Actions posts as, and the one
// identity trusted when a fleet configures none. A repo whose pipeline runs
// under its own App posts as that App's bot instead, which is why the trusted
// logins are configurable (BRIDGE_PIPELINE_BOTS).
const DefaultPipelineBot = "github-actions[bot]"

// runReportHeading opens every report check-attempt-cap.sh counts. It is
// matched as the body's prefix, exactly like the script's
// `startswith("## ai-implement run")`: matching it on any line would count
// attempts the pipeline does not. A paused run is headed "## ai-implement
// paused" and is excluded by construction.
const runReportHeading = "## ai-implement run"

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
// agent-workflow check-attempt-cap.sh's prior_attempts. Only a trusted
// pipeline identity counts (ADR-021): bridge may undercount a forged report,
// which costs one wasted tick, but never overcounts, which would stall an
// issue. An empty bots means DefaultPipelineBot alone.
func AttemptCount(comments []forge.Comment, bots []string) int {
	trusted := bots
	if len(trusted) == 0 {
		trusted = []string{DefaultPipelineBot}
	}
	n := 0
	for _, c := range comments {
		if !trustedAuthor(trusted, c.Author) || !strings.HasPrefix(c.Body, runReportHeading) {
			continue
		}
		if !IsNonStartReport(c.Body) {
			n++
		}
	}
	return n
}

// trustedAuthor reports whether login is one of the trusted identities,
// matched by fold like the cockpit's merge card matches the same configured
// list. GitHub logins are case-insensitively unique, so folding cannot admit a
// second account and cannot overcount.
func trustedAuthor(trusted []string, login string) bool {
	return slices.ContainsFunc(trusted, func(b string) bool { return strings.EqualFold(b, login) })
}

// AttemptCapReason returns the skip reason when count has reached max. A max
// of zero or less disables bridge's check. This is bridge's own convention: the
// pipeline's check-attempt-cap.sh compares prior_attempts >= MAX_ATTEMPTS, so
// MAX_ATTEMPTS=0 there parks every issue on its first dispatch.
func AttemptCapReason(count, max int) (string, bool) {
	if max <= 0 || count < max {
		return "", false
	}
	return fmt.Sprintf("attempt cap %d/%d", count, max), true
}

// ApplyAttemptCap splits fresh candidates into those still dispatchable and
// skip decisions for the ones whose prior attempts reached max. An unreadable
// thread skips the issue for this tick rather than guessing it is under the cap.
func ApplyAttemptCap(cs []Candidate, repos []RepoInput, max int, bots []string) ([]Candidate, []Decision) {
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
		if reason, skip := attemptSkip(byRepo[c.Owner+"/"+c.Repo], c.Issue.Number, max, bots); skip {
			skips = append(skips, Decision{Candidate: c, Reason: reason})
			continue
		}
		keep = append(keep, c)
	}
	return keep, skips
}

func attemptSkip(r RepoInput, number, max int, bots []string) (string, bool) {
	if _, failed := r.CommentErrs[number]; failed {
		return "comments unreadable", true
	}
	return AttemptCapReason(AttemptCount(r.Comments[number], bots), max)
}
