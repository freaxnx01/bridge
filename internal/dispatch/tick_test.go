package dispatch

import (
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/forge"
)

func TestCollectCandidates_NonGithubAndIneligible_AreSkipped(t *testing.T) {
	repos := []RepoInput{
		{Forge: "github", Owner: "o", Name: "quotes",
			Issues: []forge.Issue{
				{Number: 41, Body: "a real description\n## Implementation Plan\n- step", Labels: []string{"feat"}},
				{Number: 42, Body: "d", Labels: []string{"needs-enrichment"}},
				{Number: 31, Body: ""}, // capture-created, no body, no labels
			}},
		{Forge: "forgejo", Owner: "f", Name: "notes",
			Issues: []forge.Issue{{Number: 1, Body: "d\n## Implementation Plan\n- step", Labels: []string{"feat"}}}},
	}

	got := CollectCandidates(repos)
	if len(got) != 1 {
		t.Fatalf("got %d candidates: %+v", len(got), got)
	}
	if got[0].Issue.Number != 41 || got[0].Repo != "quotes" {
		t.Errorf("got %+v", got[0])
	}
}

func TestAssignLanes_GatedAndUngatedRepos_ResolveInPlace(t *testing.T) {
	lanes := []Lane{
		{Name: "auto", Repos: []string{"game-*"}, Autonomous: true},
		{Name: "hitl", Repos: []string{"*"}},
	}
	cs := []Candidate{
		{Owner: "alice", Repo: "game-tschau-sepp", Issue: forge.Issue{Number: 1}},
		{Owner: "alice", Repo: "game-huusli-jagd", Issue: forge.Issue{Number: 2}},
		{Owner: "alice", Repo: "bridge", Issue: forge.Issue{Number: 3}},
	}

	AssignLanes(cs, lanes, GateState{RepoKey("alice", "game-tschau-sepp"): true})

	if cs[0].Lane.Name != "auto" || cs[0].LaneReason != "" {
		t.Errorf("gated repo stays in auto: %+v", cs[0])
	}
	if cs[1].Lane.Name != "hitl" || cs[1].LaneReason == "" {
		t.Errorf("ungated repo falls back with a reason: %+v", cs[1])
	}
	if cs[2].Lane.Name != "hitl" {
		t.Errorf("catch-all: %+v", cs[2])
	}
}

func TestCountOpenAgentPRs_AutonomousRepo_IsOutOfTheGlobalTotal(t *testing.T) {
	repos := []RepoInput{
		{Forge: "github", Owner: "freaxnx01", Name: "game-tschau-sepp",
			Issues: []forge.Issue{{Number: 1}},
			PRs:    []forge.PullRequest{{Body: "Closes #1", Author: DefaultPipelineBot}}},
		{Forge: "github", Owner: "freaxnx01", Name: "bridge",
			Issues: []forge.Issue{{Number: 9}},
			PRs:    []forge.PullRequest{{Body: "Closes #9", Author: DefaultPipelineBot}}},
	}
	autonomous := func(_, repo string) bool { return repo == "game-tschau-sepp" }

	byRepo, global := CountOpenAgentPRs(repos, nil, autonomous)

	if global != 1 {
		t.Errorf("only human-reviewed PRs spend review capacity: global=%d want 1", global)
	}
	// The per-repo count still has to include it — per_repo bounds conflicting
	// PRs in one repo, which is true in either lane.
	if byRepo["game-tschau-sepp"] != 1 {
		t.Errorf("per-repo count: %+v", byRepo)
	}
}

func notAutonomous(_, _ string) bool { return false }

const appBot = "freaxnx01-pipeline[bot]"

func TestCountOpenAgentPRs_HandWrittenClosingPR_DoesNotCount(t *testing.T) {
	repos := []RepoInput{{Forge: "github", Owner: "freaxnx01", Name: "game-rhyflitzer",
		Issues: []forge.Issue{{Number: 1493}, {Number: 1494}},
		PRs: []forge.PullRequest{
			{Number: 1495, Body: "Closes #1493", Author: "freaxnx01"},
			{Number: 1496, Body: "Closes #1494", Author: "freaxnx01"},
		}}}

	byRepo, global := CountOpenAgentPRs(repos, nil, notAutonomous)

	if byRepo["game-rhyflitzer"] != 0 || global != 0 {
		t.Errorf("hand-written PRs hold a slot: byRepo=%v global=%d", byRepo, global)
	}
}

func TestCountOpenAgentPRs_AppBotUnconfigured_DoesNotCount(t *testing.T) {
	repos := []RepoInput{{Forge: "github", Owner: "o", Name: "r",
		Issues: []forge.Issue{{Number: 1}},
		PRs:    []forge.PullRequest{{Number: 5, Body: "Closes #1", Author: appBot}}}}

	byRepo, _ := CountOpenAgentPRs(repos, nil, notAutonomous)

	// Trust is never widened implicitly: an App counts only once configured.
	if byRepo["r"] != 0 {
		t.Errorf("unconfigured App counted: %v", byRepo)
	}
}

func TestCountOpenAgentPRs_ConfiguredAppBot_CountsCaseInsensitively(t *testing.T) {
	repos := []RepoInput{{Forge: "github", Owner: "o", Name: "r",
		Issues: []forge.Issue{{Number: 1}, {Number: 2}},
		PRs: []forge.PullRequest{
			{Number: 5, Body: "Closes #1", Author: appBot},
			{Number: 6, Body: "Fixes #2", Author: DefaultPipelineBot},
		}}}

	byRepo, global := CountOpenAgentPRs(repos,
		[]string{"GitHub-Actions[bot]", "Freaxnx01-Pipeline[bot]"}, notAutonomous)

	if byRepo["r"] != 2 || global != 2 {
		t.Errorf("byRepo=%v global=%d, want 2/2", byRepo, global)
	}
}

func TestCountOpenAgentPRs_RedPipelinePR_DoesNotHoldASlot(t *testing.T) {
	repos := []RepoInput{{Forge: "github", Owner: "o", Name: "r",
		Issues: []forge.Issue{{Number: 1}, {Number: 2}},
		PRs: []forge.PullRequest{
			{Number: 5, Body: "Closes #1", Author: DefaultPipelineBot},
			{Number: 6, Body: "Closes #2", Author: DefaultPipelineBot},
		},
		RedPRs: map[int]bool{5: true}}}

	byRepo, global := CountOpenAgentPRs(repos, nil, notAutonomous)

	if byRepo["r"] != 1 || global != 1 {
		t.Errorf("byRepo=%v global=%d, want 1/1", byRepo, global)
	}
}

func TestAgentPRs_ReturnsTrustedPRsClosingAnOpenIssue(t *testing.T) {
	r := RepoInput{
		Issues: []forge.Issue{{Number: 1}, {Number: 2}},
		PRs: []forge.PullRequest{
			{Number: 5, Body: "Closes #1", Author: DefaultPipelineBot},
			{Number: 6, Body: "Closes #2", Author: "freaxnx01"},
			{Number: 7, Body: "no closing keyword", Author: DefaultPipelineBot},
			{Number: 8, Body: "Closes #99", Author: DefaultPipelineBot}, // issue not open
		}}

	got := AgentPRs(r, nil)

	if len(got) != 1 || got[0].Number != 5 {
		t.Errorf("got %+v, want only #5", got)
	}
}

func TestRequiredChecksRed_Table(t *testing.T) {
	req := func(done bool, conclusion string) forge.RollupCheck {
		return forge.RollupCheck{Name: "tests", Required: true, Completed: done, Conclusion: conclusion}
	}
	opt := func(done bool, conclusion string) forge.RollupCheck {
		return forge.RollupCheck{Name: "browser", Completed: done, Conclusion: conclusion}
	}
	tests := []struct {
		name   string
		checks []forge.RollupCheck
		want   bool
	}{
		{"no checks", nil, false},
		{"required failed", []forge.RollupCheck{req(true, "failure")}, true},
		{"required timed out", []forge.RollupCheck{req(true, "timed_out")}, true},
		{"required cancelled", []forge.RollupCheck{req(true, "cancelled")}, true},
		{"required passed, optional failed", []forge.RollupCheck{req(true, "success"), opt(true, "failure")}, false},
		{"required still running", []forge.RollupCheck{req(false, "")}, false},
		{"required skipped", []forge.RollupCheck{req(true, "skipped")}, false},
		{"one required failed, another running", []forge.RollupCheck{req(true, "failure"), req(false, "")}, true},
	}
	for _, tc := range tests {
		if got := RequiredChecksRed(tc.checks); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestAnyLaneActs_SchedulesAndLanes_ReportWhetherAnythingActs(t *testing.T) {
	now := time.Date(2026, 9, 7, 13, 0, 0, 0, time.Local)
	gap := Schedule{Windows: []Window{{Span: Span{From: "03:00", To: "03:01"}}}}

	tests := []struct {
		name string
		cfg  Config
		want bool
	}{
		{"no lanes, schedule covers now", Config{Schedule: DefaultConfig().Schedule}, true},
		{"no lanes, schedule gap", Config{Schedule: gap}, false},
		{"a 24h lane acts even in a schedule gap", Config{
			Schedule: gap,
			Lanes:    []Lane{{Name: "auto", Windows: []Span{{From: "00:00", To: "00:00"}}}},
		}, true},
		{"lanes all asleep, and the default lane is in a gap", Config{
			Schedule: gap,
			Lanes:    []Lane{{Name: "auto", Windows: []Span{{From: "22:00", To: "23:00"}}}},
		}, false},
		{"lanes asleep but the default lane's schedule covers now", Config{
			Schedule: DefaultConfig().Schedule,
			Lanes:    []Lane{{Name: "auto", Windows: []Span{{From: "22:00", To: "23:00"}}}},
		}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := AnyLaneActs(tc.cfg, now); got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestMergeInOrder_SeparateGroups_LandBackInLadderOrder(t *testing.T) {
	ordered := []Candidate{
		{Repo: "a", Issue: forge.Issue{Number: 1}},
		{Repo: "a", Issue: forge.Issue{Number: 2}},
		{Repo: "b", Issue: forge.Issue{Number: 3}},
	}
	acting := []Decision{{Candidate: ordered[1], Dispatch: true}}
	outOfWindow := []Decision{
		{Candidate: ordered[2], Reason: "outside lane window (auto)"},
		{Candidate: ordered[0], Reason: "outside lane window (auto)"},
	}

	got := MergeInOrder(ordered, acting, outOfWindow)

	if len(got) != 3 {
		t.Fatalf("got %d decisions", len(got))
	}
	for i, want := range []int{1, 2, 3} {
		if got[i].Candidate.Issue.Number != want {
			t.Errorf("decision %d is #%d, want #%d", i, got[i].Candidate.Issue.Number, want)
		}
	}
}

func TestLaneCounts_PerLaneOccurrence_ReadsTheSpentCounter(t *testing.T) {
	cfg := DefaultConfig()
	lane := Lane{Name: "auto", Windows: []Span{{From: "00:00", To: "00:00"}}}
	cfg.Lanes = []Lane{lane}
	now := time.Date(2026, 9, 7, 13, 0, 0, 0, time.Local)

	state := State{}
	state.RecordLaneDispatch("auto", lane.WindowStart(cfg.Schedule, now), now, 3)

	if got := LaneCounts(state, cfg, now)["auto"]; got != 3 {
		t.Errorf("lane counter: got %d want 3", got)
	}
}

func TestCountOpenAgentPRs_InFlightIssueWithoutPR_HoldsASlot(t *testing.T) {
	bot := DefaultPipelineBot
	tests := []struct {
		name       string
		issues     []forge.Issue
		prs        []forge.PullRequest
		red        map[int]bool
		autonomous bool
		wantRepo   int
		wantGlobal int
	}{
		{"dispatched, no PR yet, counts",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}}, nil, nil, false, 1, 1},
		{"ai:done frees the slot",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement, LabelAIDone}}}, nil, nil, false, 0, 0},
		{"ai:failed frees the slot",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement, LabelAIFailed}}}, nil, nil, false, 0, 0},
		{"not dispatched does not count",
			[]forge.Issue{{Number: 147, Labels: []string{LabelNeedsEnrichment}}, {Number: 148}}, nil, nil, false, 0, 0},
		{"pipeline PR open counts once",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}},
			[]forge.PullRequest{{Number: 500, Body: "Closes #147", Author: bot}}, nil, false, 1, 1},
		{"red pipeline PR keeps the slot released",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}},
			[]forge.PullRequest{{Number: 500, Body: "Closes #147", Author: bot}}, map[int]bool{500: true}, false, 0, 0},
		{"hand-written closing PR: neither counts",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}},
			[]forge.PullRequest{{Number: 500, Body: "Closes #147", Author: "freaxnx01"}}, nil, false, 0, 0},
		{"autonomous repo counts per repo, not global",
			[]forge.Issue{{Number: 147, Labels: []string{LabelAIImplement}}}, nil, nil, true, 1, 0},
		{"three dispatched runs in one repo count three",
			[]forge.Issue{
				{Number: 147, Labels: []string{LabelAIImplement}},
				{Number: 347, Labels: []string{LabelAIImplement}},
				{Number: 449, Labels: []string{LabelAIImplement}},
			}, nil, nil, false, 3, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repos := []RepoInput{{Forge: "github", Owner: "o", Name: "game-rhyflitzer",
				Issues: tc.issues, PRs: tc.prs, RedPRs: tc.red}}
			autonomous := func(_, _ string) bool { return tc.autonomous }

			byRepo, global := CountOpenAgentPRs(repos, nil, autonomous)

			if byRepo["game-rhyflitzer"] != tc.wantRepo || global != tc.wantGlobal {
				t.Errorf("byRepo=%v global=%d, want %d/%d", byRepo, global, tc.wantRepo, tc.wantGlobal)
			}
		})
	}
}
