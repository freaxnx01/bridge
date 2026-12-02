package dispatch

import (
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

func report(turns, cost string) string {
	return "## ai-implement run\n\n**Status:** :x: failed\n\n**Duration:** 1m · **Turns:** " + turns + " · **Cost:** $" + cost
}

func TestIsNonStartReport_Table(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"zero turns zero cost", report("0", "0.00"), true},
		{"zero turns, cost", report("0", "0.12"), false},
		{"turns, zero cost", report("5", "0.00"), false},
		{"turns with cap text", report("12 / cap 40", "1.80"), false},
		{"zero turns with cap text", report("0 / cap 40", "0.00"), true},
		{"no turns field", "## ai-implement run\n\n**Cost:** $0.00", false},
		{"no cost field", "## ai-implement run\n\n**Turns:** 0", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsNonStartReport(c.body); got != c.want {
				t.Errorf("IsNonStartReport = %v, want %v", got, c.want)
			}
		})
	}
}

func bot(body string) forge.Comment { return forge.Comment{Author: "github-actions[bot]", Body: body} }

func TestAttemptCount_CountsRealPipelineReportsOnly(t *testing.T) {
	comments := []forge.Comment{
		bot(report("31", "2.40")), // attempt
		bot(report("0", "0.00")),  // non-start
		bot("## ai-implement paused\n\n**Turns:** 3 · **Cost:** $0.10"), // pause: not a run report
		{Author: "someone", Body: report("9", "1.00")},                  // untrusted author
		bot("Re-dispatched by `bridge dispatch` (retry: x)."),
		bot(report("44", "3.10") + "\n\n<!-- ai-run: {\"v\":1,\"counts\":true} -->"), // with marker
	}
	if got := AttemptCount(comments); got != 2 {
		t.Errorf("AttemptCount = %d, want 2", got)
	}
}

// agent-workflow#366's two reports (2026-09-18) predate the run marker: the
// count must not depend on it.
func TestAttemptCount_ReportsWithoutMarker_Counted(t *testing.T) {
	comments := []forge.Comment{bot(report("40 / cap 40", "4.02")), bot(report("17", "1.33"))}
	if got := AttemptCount(comments); got != 2 {
		t.Errorf("AttemptCount = %d, want 2", got)
	}
}

// The heading is recognised on its own line, not as the body's prefix: a report
// that gains a preamble or a leading blank line must still count, because an
// unrecognised heading reads as zero attempts and the cap never fires.
func TestAttemptCount_HeadingNotAtBodyStart_Counted(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"leading blank line", "\n" + report("31", "2.40"), 1},
		{"preamble before the heading", "_run 3 of 3_\n\n" + report("31", "2.40"), 1},
		{"leading blank line, non-start", "\n" + report("0", "0.00"), 0},
		{"heading quoted in a blockquote", "> ## ai-implement run\n\n**Turns:** 31 · **Cost:** $2.40", 0},
		{"paused report after a blank line", "\n## ai-implement paused\n\n**Turns:** 3 · **Cost:** $0.10", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AttemptCount([]forge.Comment{bot(c.body)}); got != c.want {
				t.Errorf("AttemptCount = %d, want %d", got, c.want)
			}
		})
	}
}

func TestAttemptCount_NoComments_Zero(t *testing.T) {
	if got := AttemptCount(nil); got != 0 {
		t.Errorf("AttemptCount(nil) = %d", got)
	}
}

func TestAttemptCapReason_Table(t *testing.T) {
	cases := []struct {
		count, max int
		want       string
		capped     bool
	}{
		{1, 2, "", false},
		{2, 2, "attempt cap 2/2", true},
		{3, 2, "attempt cap 3/2", true},
		{5, 0, "", false},
		{5, -1, "", false},
	}
	for _, c := range cases {
		got, capped := AttemptCapReason(c.count, c.max)
		if got != c.want || capped != c.capped {
			t.Errorf("AttemptCapReason(%d,%d) = (%q,%v), want (%q,%v)", c.count, c.max, got, capped, c.want, c.capped)
		}
	}
}
