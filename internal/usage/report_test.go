package usage

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func reportFixture() ([]Entry, []Run, Options) {
	loc := time.UTC
	from := time.Date(2026, 12, 13, 18, 0, 0, 0, loc)
	o := Options{From: from, To: from.AddDate(0, 0, 7), Now: from.Add(60 * time.Hour), Loc: loc,
		Classifier:       Classifier{Home: "/h", AutopilotRoot: "/h/.cache/agent-workflow/autopilot"},
		ContextThreshold: 200000, TopSessions: 10, TopProjects: 1}
	e := []Entry{
		// opus: output 1M tok = $75
		{At: from.Add(time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{Output: 1_000_000}, SessionID: "s1", Cwd: "/h/repos/a"},
		// opus cache read 300k → heavy context, $0.45
		{At: from.Add(26 * time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{CacheRead: 300_000}, SessionID: "s1", Cwd: "/h/repos/a/.worktrees/w1", Subagent: true},
		// sonnet output 1M = $15, autopilot
		{At: from.Add(27 * time.Hour), Model: "claude-sonnet-4-6", Tokens: Tokens{Output: 1_000_000}, SessionID: "s2", Cwd: "/h/.cache/agent-workflow/autopilot/o__b/x"},
		// outside the window
		{At: from.Add(-time.Hour), Model: "claude-opus-5-5", Tokens: Tokens{Output: 1_000_000}, SessionID: "s0", Cwd: "/h/repos/a"},
	}
	runs := []Run{{At: from.Add(2 * time.Hour), Repo: "bridge", Issue: 1, EstUSD: 10}, {At: from.Add(-time.Hour), EstUSD: 99}}
	return e, runs, o
}

func TestBuildReport_Fixture_BreaksDownCost(t *testing.T) {
	e, runs, o := reportFixture()
	r := BuildReport(e, runs, DefaultPricing(), o)
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if !near(r.TotalUSD, 75+0.45+15+10) {
		t.Fatalf("total %v", r.TotalUSD)
	}
	want := map[string]float64{"interactive": 75.45, "autopilot": 15, "pipeline": 10}
	for _, s := range r.BySource {
		if !near(s.USD, want[s.Key]) {
			t.Errorf("source %s = %v", s.Key, s.USD)
		}
	}
	if r.BySource[0].Key != "interactive" {
		t.Errorf("bySource not sorted desc: %+v", r.BySource)
	}
	sum := 0.0
	for _, s := range r.BySource {
		sum += s.Share
	}
	if !near(sum, 1) {
		t.Errorf("shares sum %v", sum)
	}
	// model/agent/token class exclude pipeline
	modelTotal := 0.0
	for _, s := range r.ByModel {
		modelTotal += s.USD
	}
	if !near(modelTotal, 90.45) {
		t.Errorf("byModel total %v, want transcript-only 90.45", modelTotal)
	}
	// TopProjects=1 → top project + "other"
	if len(r.ByProject) != 2 || r.ByProject[1].Key != "other" {
		t.Errorf("byProject %+v", r.ByProject)
	}
	if r.Context.Turns != 3 || r.Context.HeavyTurns != 1 || !near(r.Context.HeavyUSD, 0.45) {
		t.Errorf("context %+v", r.Context)
	}
	// Days from From to Now in Loc: 13, 14, 15, 16 Dec (Now = 16 Dec 06:00)
	if len(r.Days) != 4 || r.Days[0].Date != "2026-12-13" || r.Days[3].Date != "2026-12-16" {
		t.Errorf("days %+v", r.Days)
	}
	if !near(r.Days[0].BySource["pipeline"], 10) {
		t.Errorf("pipeline missing from day 1: %+v", r.Days[0])
	}
	s1 := r.TopSessions[0]
	if s1.ID != "s1" || s1.Turns != 2 || !near(s1.SubagentUSD, 0.45) || s1.PeakContext != 300_000 || !s1.Start.Equal(o.From.Add(time.Hour)) {
		t.Errorf("top session %+v", s1)
	}
	if s1.Project != "repos/a" || s1.Worktree != "" || s1.Source != SourceInteractive {
		t.Errorf("top session labels %+v", s1)
	}
}

func TestBuildReport_ByAgentAndTokenClass_SplitTranscriptCost(t *testing.T) {
	e, runs, o := reportFixture()
	r := BuildReport(e, runs, DefaultPricing(), o)
	byKey := func(s []Slice) map[string]float64 {
		m := map[string]float64{}
		for _, x := range s {
			m[x.Key] = x.USD
		}
		return m
	}
	agent := byKey(r.ByAgent)
	if math.Abs(agent["main"]-90) > 1e-9 || math.Abs(agent["subagent"]-0.45) > 1e-9 {
		t.Errorf("byAgent %+v", r.ByAgent)
	}
	class := byKey(r.ByTokenClass)
	if math.Abs(class["output"]-90) > 1e-9 || math.Abs(class["cache_read"]-0.45) > 1e-9 {
		t.Errorf("byTokenClass %+v", r.ByTokenClass)
	}
	if _, ok := class["input"]; ok {
		t.Errorf("a zero token class must not be listed: %+v", r.ByTokenClass)
	}
}

func TestBuildReport_NoData_EmptySlicesNotNil(t *testing.T) {
	_, _, o := reportFixture()
	r := BuildReport(nil, nil, DefaultPricing(), o)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"bySource":[]`, `"topSessions":[]`, `"byModel":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("missing %s in %s", k, b)
		}
	}
}

// BuildReport is the package's exported entry point, so a zero-value Options
// must fall back to UTC rather than panic on the nil location.
func TestBuildReport_NoLocation_FallsBackToUTC(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	o := Options{From: at.Add(-time.Hour), To: at.Add(time.Hour), Now: at}
	r := BuildReport([]Entry{{At: at, Model: "claude-opus-5-5", Tokens: Tokens{Output: 1_000_000}, SessionID: "s1"}}, nil, DefaultPricing(), o)
	if len(r.Days) != 1 || r.Days[0].Date != "2026-12-14" {
		t.Fatalf("days = %+v, want one UTC day", r.Days)
	}
}

func TestProject_PaceAndBudget_ProjectsAndWarns(t *testing.T) {
	from := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	r := Report{From: from, To: from.AddDate(0, 0, 7), TotalUSD: 300}
	now := from.Add(72 * time.Hour) // 3 days → $100/day, 4 days left
	p := Project(r, 650, 0, now)
	if p == nil || p.PaceUSDPerDay != 100 || p.ProjectedUSD != 700 || p.PreviousUSD != 650 || p.ReachesBudgetAt != nil || p.Warning {
		t.Fatalf("no budget: %+v", p)
	}
	p = Project(r, 650, 500, now)
	want := now.Add(48 * time.Hour)
	if p.ReachesBudgetAt == nil || !p.ReachesBudgetAt.Equal(want) || !p.Warning {
		t.Fatalf("budget 500: %+v", p)
	}
	p = Project(r, 650, 2000, now)
	if p.ReachesBudgetAt != nil || p.Warning {
		t.Fatalf("budget beyond reset: %+v", p)
	}
	if Project(r, 650, 0, from.Add(5*time.Hour)) != nil {
		t.Fatal("projection under 6h must be nil")
	}
}

// A near-idle host week — normal for a multi-machine operator, since the page
// counts this host only — puts the budget crossing ~117,000 days out. That
// overflows an int64 Duration, so the unclamped arithmetic warned about a date
// in the past instead of staying silent.
func TestProject_NearIdleWindow_NoOverflowWarning(t *testing.T) {
	from := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	r := Report{From: from, To: from.AddDate(0, 0, 7), TotalUSD: 0.05}
	now := from.Add(156 * time.Hour) // 6.5 days in → $0.0077/day
	p := Project(r, 650, 900, now)
	if p.ReachesBudgetAt != nil || p.Warning {
		t.Fatalf("a near-idle window must not reach a $900 budget: %+v, at=%v", p, p.ReachesBudgetAt)
	}
}

func TestProject_BudgetAlreadySpent_WarnsNow(t *testing.T) {
	from := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	r := Report{From: from, To: from.AddDate(0, 0, 7), TotalUSD: 900}
	now := from.Add(72 * time.Hour)
	p := Project(r, 650, 500, now)
	if p.ReachesBudgetAt == nil || !p.ReachesBudgetAt.Equal(now) || !p.Warning {
		t.Fatalf("already over budget: %+v", p)
	}
}
