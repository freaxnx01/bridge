package dispatch

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/forge"
)

// evalRepo is two eligible issues in one repo, which with per_repo 1 is the
// smallest input that produces one dispatch and one cap skip.
func evalRepo() []RepoInput {
	body := "a real description\n## Implementation Plan\n- step"
	return []RepoInput{{
		Forge: "github", Owner: "freaxnx01", Name: "bridge",
		Issues: []forge.Issue{
			{Number: 1, Title: "first", Body: body, Labels: []string{"bug"}, Created: day("2026-10-01")},
			{Number: 2, Title: "second", Body: body, Labels: []string{"enhancement"}, Created: day("2026-10-02")},
		},
	}}
}

func nightOnlyConfig() Config {
	cfg := DefaultConfig()
	cfg.Schedule = Schedule{Windows: []Window{{Span: Span{From: "18:00", To: "07:00"}}}}
	return cfg
}

func tickAt(h, m int) time.Time { return time.Date(2026, 11, 12, h, m, 0, 0, time.Local) }

func TestEvaluate_GateNowOutsideWindows_SkipsOutsideWindow(t *testing.T) {
	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: nightOnlyConfig(), Now: tickAt(14, 0), Mode: GateNow,
	})

	if len(tick.Decisions) != 2 {
		t.Fatalf("got %d decisions", len(tick.Decisions))
	}
	for _, d := range tick.Decisions {
		if d.Dispatch {
			t.Errorf("#%d dispatched outside every window", d.Candidate.Issue.Number)
		}
		if !strings.Contains(d.Reason, "outside") {
			t.Errorf("#%d reason = %q", d.Candidate.Issue.Number, d.Reason)
		}
	}
}

func TestEvaluate_GateNextWindowAtAfternoon_EvaluatesAtEvening(t *testing.T) {
	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: nightOnlyConfig(), Now: tickAt(14, 0), Mode: GateNextWindow,
	})

	if !tick.Gates.At.Equal(tickAt(18, 0)) {
		t.Errorf("Gates.At = %v, want %v", tick.Gates.At, tickAt(18, 0))
	}
	if tick.Gates.WindowOpen {
		t.Error("WindowOpen must describe now, not the instant evaluated")
	}
	if !tick.Gates.NextOpening.Equal(tickAt(18, 0)) {
		t.Errorf("NextOpening = %v", tick.Gates.NextOpening)
	}
	if len(tick.Decisions) != 2 {
		t.Fatalf("got %d decisions", len(tick.Decisions))
	}
	if !tick.Decisions[0].Dispatch {
		t.Errorf("first decision: %+v", tick.Decisions[0])
	}
	if tick.Decisions[1].Dispatch || !strings.Contains(tick.Decisions[1].Reason, "WIP") {
		t.Errorf("second decision: %+v", tick.Decisions[1])
	}
}

func TestEvaluate_HandWrittenPRClosingAnotherIssue_DoesNotBlockTheRepo(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues = append(repos[0].Issues, forge.Issue{Number: 3, Body: "hand work"})
	repos[0].PRs = []forge.PullRequest{{Number: 10, Body: "Closes #3", Author: "freaxnx01"}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNow})

	if tick.Gates.OpenByRepo["bridge"] != 0 || tick.Gates.GlobalOpen != 0 {
		t.Errorf("gates count the hand PR: %+v", tick.Gates)
	}
	if !tick.Decisions[0].Dispatch {
		t.Errorf("first decision: %+v", tick.Decisions[0])
	}
}

func TestEvaluate_ConfiguredBotPR_HoldsTheRepoSlot(t *testing.T) {
	repos := evalRepo()
	repos[0].Issues = append(repos[0].Issues, forge.Issue{Number: 3, Body: "agent work"})
	repos[0].PRs = []forge.PullRequest{{Number: 10, Body: "Closes #3", Author: "freaxnx01-pipeline[bot]"}}
	cfg := nightOnlyConfig()
	cfg.PipelineBots = []string{DefaultPipelineBot, "freaxnx01-pipeline[bot]"}

	tick := Evaluate(TickInput{Repos: repos, Config: cfg, Now: tickAt(22, 0), Mode: GateNow})

	for _, d := range tick.Decisions {
		if d.Dispatch || !strings.Contains(d.Reason, "WIP") {
			t.Errorf("#%d: %+v", d.Candidate.Issue.Number, d)
		}
	}
}

func TestEvaluate_GateNextWindowInsideWindow_EvaluatesAtNow(t *testing.T) {
	now := tickAt(22, 0)

	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: nightOnlyConfig(), Now: now, Mode: GateNextWindow,
	})

	if !tick.Gates.At.Equal(now) {
		t.Errorf("Gates.At = %v, want now %v", tick.Gates.At, now)
	}
	if !tick.Gates.WindowOpen {
		t.Error("WindowOpen = false inside a window")
	}
	if !tick.Gates.NextOpening.IsZero() {
		t.Errorf("NextOpening = %v, want zero while open", tick.Gates.NextOpening)
	}
}

func TestEvaluate_RungExhausted_SkipsWithBudgetReason(t *testing.T) {
	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: DefaultConfig(),
		UsedUSD: 20, UsedKnown: true, Now: tickAt(14, 0), Mode: GateNow,
	})

	// 12.0 * 0.80 is not exactly 9.6 in binary floating point.
	if got := tick.Gates.AllowedUSD; math.Abs(got-9.6) > 1e-9 {
		t.Errorf("AllowedUSD = %v, want 9.6", got)
	}
	if !tick.Gates.RungOn {
		t.Error("RungOn = false inside the guarded window")
	}
	for _, d := range tick.Decisions {
		if !strings.Contains(d.Reason, "budget-exhausted 20.00/9.60 USD") {
			t.Errorf("#%d reason = %q", d.Candidate.Issue.Number, d.Reason)
		}
	}
}

func TestEvaluate_DecisionsCarryRank(t *testing.T) {
	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone,
	})

	if len(tick.Decisions) != 2 {
		t.Fatalf("got %d decisions", len(tick.Decisions))
	}
	if tick.Decisions[0].Rank.Position != 1 || tick.Decisions[1].Rank.Position != 2 {
		t.Errorf("positions: %d, %d",
			tick.Decisions[0].Rank.Position, tick.Decisions[1].Rank.Position)
	}
	if tick.Decisions[0].Rank.Reason != "type: bug vs feat" {
		t.Errorf("Rank.Reason = %q", tick.Decisions[0].Rank.Reason)
	}
	if tick.Decisions[0].Rank.Ladder.Type != "bug" {
		t.Errorf("Ladder = %+v", tick.Decisions[0].Rank.Ladder)
	}
}

func TestEvaluate_PausedState_IsReportedInTheGates(t *testing.T) {
	lastTick := tickAt(13, 30)

	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: nightOnlyConfig(),
		State: State{Paused: true, LastTick: lastTick},
		Now:   tickAt(22, 0), Mode: GateNone,
	})

	if !tick.Gates.Paused || !tick.Gates.LastTick.Equal(lastTick) {
		t.Errorf("gates = %+v", tick.Gates)
	}
}

func TestEvaluate_Lanes_AreReportedWithTheirSpentCounters(t *testing.T) {
	cfg := nightOnlyConfig()
	lane := Lane{Name: "auto", Repos: []string{"bridge"}, DryRun: true,
		Windows: []Span{{From: "00:00", To: "00:00"}}, Limits: LaneLimits{MaxDispatches: 12}}
	cfg.Lanes = []Lane{lane}
	now := tickAt(22, 0)
	state := State{}
	state.RecordLaneDispatch("auto", lane.WindowStart(cfg.Schedule, now), now, 3)

	tick := Evaluate(TickInput{Repos: evalRepo(), Config: cfg, State: state, Now: now, Mode: GateNone})

	want := []LaneGate{{Name: "auto", DryRun: true, Dispatched: 3, Max: 12}}
	if !reflect.DeepEqual(tick.Gates.Lanes, want) {
		t.Errorf("lanes = %+v, want %+v", tick.Gates.Lanes, want)
	}
}

func TestEvaluate_DoesNotMutateInputState(t *testing.T) {
	in := TickInput{
		Repos: evalRepo(), Config: DefaultConfig(),
		State: State{DispatchedTonight: 2, Lanes: map[string]LaneState{"auto": {Dispatched: 1}}},
		Now:   tickAt(22, 0), Mode: GateNone,
	}
	before := State{DispatchedTonight: 2, Lanes: map[string]LaneState{"auto": {Dispatched: 1}}}

	Evaluate(in)

	if !reflect.DeepEqual(in.State, before) {
		t.Errorf("Evaluate mutated the state: %+v, want %+v", in.State, before)
	}
}

func TestNextActingInstant_LaneActsNow_ReturnsNow(t *testing.T) {
	now := tickAt(22, 0)

	if got := NextActingInstant(nightOnlyConfig(), now); !got.Equal(now) {
		t.Errorf("got %v want %v", got, now)
	}
}

func TestNextActingInstant_NothingActsWithin24h_ReturnsNow(t *testing.T) {
	cfg := DefaultConfig()
	// A schedule nothing can ever satisfy: the preview still has to answer.
	cfg.Schedule = Schedule{Windows: []Window{{Span: Span{From: "bogus", To: "bogus"}}}}
	now := tickAt(14, 0)

	if got := NextActingInstant(cfg, now); !got.Equal(now) {
		t.Errorf("got %v want %v", got, now)
	}
}

// The window gate is --auto only. `bridge dispatch now` is the operator asking
// for a tick, and before lanes it ran regardless of the schedule; a schedule
// with a gap (documented in docs/dispatch.md) must keep behaving that way.
func TestEvaluate_GateNoneInAScheduleGap_StillDecidesEveryCandidate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Schedule = Schedule{Windows: []Window{{Span: Span{From: "03:00", To: "03:01"}}}}
	now := tickAt(13, 0) // outside that window

	none := Evaluate(TickInput{Repos: evalRepo(), Config: cfg, Now: now, Mode: GateNone})
	if !none.Decisions[0].Dispatch {
		t.Errorf("manual tick must consider every candidate: %+v", none.Decisions[0])
	}

	auto := Evaluate(TickInput{Repos: evalRepo(), Config: cfg, Now: now, Mode: GateNow})
	for _, d := range auto.Decisions {
		if d.Dispatch || !strings.Contains(d.Reason, "outside lane window") {
			t.Errorf("--auto must honour the window: %+v", d)
		}
	}
}

func attemptReport(turns string) forge.Comment {
	return attemptReportBy(DefaultPipelineBot, turns)
}

// attemptReportBy is a run report posted by author — the shape of a fleet whose
// pipeline runs under its own App rather than as the Actions bot.
func attemptReportBy(author, turns string) forge.Comment {
	return forge.Comment{Author: author,
		Body: "## ai-implement run\n\n**Turns:** " + turns + " · **Cost:** $1.20"}
}

func decisionFor(t *testing.T, tick Tick, number int) Decision {
	t.Helper()
	for _, d := range tick.Decisions {
		if d.Candidate.Issue.Number == number {
			return d
		}
	}
	t.Fatalf("no decision for #%d in %+v", number, tick.Decisions)
	return Decision{}
}

func TestEvaluate_FreshIssueAtAttemptCap_SkippedWithoutSpendingSlot(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Dispatch || d.Reason != "attempt cap 2/2" {
		t.Errorf("#1 = %+v, want skip with attempt cap 2/2", d)
	}
	// per_repo is 1: #2 dispatches only if the capped #1 took no slot.
	if d := decisionFor(t, tick, 2); !d.Dispatch {
		t.Errorf("#2 = %+v, want dispatch", d)
	}
}

// The tick counts the attempts of the identities the fleet configured, not of
// the Actions bot alone: a pipeline posting under its own App would otherwise
// never reach the cap, and every tick would spend a slot on a parked run.
func TestEvaluate_FreshIssueAtCapOfConfiguredBot_Skipped(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{
		1: {attemptReportBy("x[bot]", "30"), attemptReportBy("x[bot]", "12")},
	}
	cfg := nightOnlyConfig()
	cfg.PipelineBots = []string{"x[bot]"}

	tick := Evaluate(TickInput{Repos: repos, Config: cfg, Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Dispatch || d.Reason != "attempt cap 2/2" {
		t.Errorf("#1 = %+v, want skip with attempt cap 2/2", d)
	}
}

func TestEvaluate_FreshIssueBelowCap_Dispatches(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); !d.Dispatch {
		t.Errorf("#1 = %+v, want dispatch", d)
	}
}

func TestEvaluate_FreshIssueCommentsUnreadable_Skipped(t *testing.T) {
	repos := evalRepo()
	repos[0].CommentErrs = map[int]string{1: "boom"}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Dispatch || d.Reason != "comments unreadable" {
		t.Errorf("#1 = %+v, want skip with comments unreadable", d)
	}
}

func TestEvaluate_MaxAttemptsZero_IgnoresCap(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}
	cfg := nightOnlyConfig()
	cfg.Limits.MaxAttempts = 0

	tick := Evaluate(TickInput{Repos: repos, Config: cfg, Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); !d.Dispatch {
		t.Errorf("#1 = %+v, want dispatch with the cap off", d)
	}
}

func TestEvaluate_CappedSkip_HasLaneResolved(t *testing.T) {
	repos := evalRepo()
	repos[0].Comments = map[int][]forge.Comment{1: {attemptReport("30"), attemptReport("12")}}

	tick := Evaluate(TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNone})

	if d := decisionFor(t, tick, 1); d.Candidate.Lane.Name != "default" {
		t.Errorf("lane = %q, want default", d.Candidate.Lane.Name)
	}
}

func TestEvaluate_WeeklyExhausted_SkipsAndReportsGates(t *testing.T) {
	cfg := nightOnlyConfig()
	cfg.Budget.WeeklyCap = 0.80
	resets := tickAt(8, 0)

	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: cfg, Now: tickAt(23, 0), Mode: GateNow,
		Weekly: WeeklyReading{UsedPercent: 83, ResetsAt: resets, Known: true},
	})

	for _, d := range tick.Decisions {
		if d.Dispatch || d.Reason != "weekly-exhausted 83.0%/80.0%" {
			t.Errorf("#%d: %+v", d.Candidate.Issue.Number, d)
		}
	}
	g := tick.Gates
	if !g.WeeklyOn || !g.WeeklyKnown || g.WeeklyUsedPct != 83 {
		t.Errorf("gates = %+v", g)
	}
	if math.Abs(g.WeeklyCapPct-80) > 1e-9 {
		t.Errorf("WeeklyCapPct = %v, want 80", g.WeeklyCapPct)
	}
	if !g.WeeklyResetsAt.Equal(resets) {
		t.Errorf("WeeklyResetsAt = %v, want %v", g.WeeklyResetsAt, resets)
	}
}

func TestEvaluate_WeeklyCapUnset_GateIsOff(t *testing.T) {
	tick := Evaluate(TickInput{
		Repos: evalRepo(), Config: nightOnlyConfig(), Now: tickAt(23, 0), Mode: GateNow,
	})

	if !tick.Decisions[0].Dispatch {
		t.Errorf("first decision: %+v", tick.Decisions[0])
	}
	if tick.Gates.WeeklyOn {
		t.Error("WeeklyOn = true without a configured cap")
	}
}
