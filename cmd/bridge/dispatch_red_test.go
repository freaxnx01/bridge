package main

import (
	"context"
	"errors"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
)

type fakeRollup struct {
	checks map[int][]forge.RollupCheck
	errs   map[int]error
	calls  []int
}

func (f *fakeRollup) PRCheckRollup(_ context.Context, _, _ string, number int) ([]forge.RollupCheck, error) {
	f.calls = append(f.calls, number)
	return f.checks[number], f.errs[number]
}

func TestRedPipelinePRs_ReadsOnlyPipelinePRsAndFailsClosed(t *testing.T) {
	red := []forge.RollupCheck{{Name: "tests", Required: true, Completed: true, Conclusion: "failure"}}
	f := &fakeRollup{
		checks: map[int][]forge.RollupCheck{5: red, 6: red, 8: red},
		errs:   map[int]error{8: errors.New("boom")},
	}
	in := dispatch.RepoInput{Owner: "o", Name: "r",
		Issues: []forge.Issue{{Number: 1}, {Number: 2}, {Number: 3}, {Number: 4}},
		PRs: []forge.PullRequest{
			{Number: 5, Body: "Closes #1", Author: "github-actions[bot]"},
			{Number: 6, Body: "Closes #2", Author: "freaxnx01"}, // hand-written: never read
			{Number: 7, Body: "Closes #3", Author: "github-actions[bot]"},
			{Number: 8, Body: "Closes #4", Author: "github-actions[bot]"}, // unreadable
		}}

	got := redPipelinePRs(context.Background(), f, in, nil)

	if !got[5] || got[6] || got[7] || got[8] {
		t.Errorf("red = %v, want only #5", got)
	}
	if len(f.calls) != 3 {
		t.Errorf("reads = %v, want the three pipeline PRs only", f.calls)
	}
}
