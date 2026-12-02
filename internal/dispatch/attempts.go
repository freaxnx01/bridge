package dispatch

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/freaxnx01/bridge/internal/forge"
)

// runReportHeading opens every report check-attempt-cap.sh counts. A paused
// run is headed "## ai-implement paused" and is excluded by construction.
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
// agent-workflow check-attempt-cap.sh's prior_attempts. Only the pipeline's
// own identity counts (ADR-021): bridge may undercount a forged report, which
// costs one wasted tick, but never overcounts, which would stall an issue.
func AttemptCount(comments []forge.Comment) int {
	n := 0
	for _, c := range comments {
		if c.Author != pipelineReportAuthor || !strings.HasPrefix(c.Body, runReportHeading) {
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
