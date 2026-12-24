package main

import (
	"slices"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

func TestLastTickRepos_Records_NewestWithReposWins(t *testing.T) {
	t0 := time.Date(2026, 11, 17, 13, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		records []dispatch.JournalRecord
		want    []string
		wantOK  bool
	}{
		{name: "no records", records: nil, want: nil, wantOK: false},
		{
			name: "no record has repos",
			records: []dispatch.JournalRecord{
				{At: t0, Outcome: dispatch.OutcomeOutsideWindow},
			},
			want: nil, wantOK: false,
		},
		{
			name: "newest with repos wins, later record without repos skipped",
			records: []dispatch.JournalRecord{
				{At: t0, Repos: []string{"freaxnx01/old"}},
				{At: t0.Add(30 * time.Minute), Repos: []string{"freaxnx01/agent-workflow", "freaxnx01/bridge"}},
				{At: t0.Add(60 * time.Minute), Outcome: dispatch.OutcomeOutsideWindow},
			},
			want: []string{"freaxnx01/agent-workflow", "freaxnx01/bridge"}, wantOK: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := lastTickRepos(tc.records)
			if ok != tc.wantOK || !slices.Equal(got, tc.want) {
				t.Errorf("lastTickRepos = %v, %v; want %v, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestPreviewScope_Journal_ScopesOrPassesThrough(t *testing.T) {
	now := time.Date(2026, 11, 17, 13, 14, 0, 0, time.UTC)
	inputs := []dispatch.RepoInput{
		{Owner: "anim-bossinfo-ch", Name: "ArchiveRestApiNextGen"},
		{Owner: "freaxnx01", Name: "agent-workflow"},
	}

	t.Run("no journal passes through", func(t *testing.T) {
		got, err := previewScope(inputs, t.TempDir(), now)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(repoNames(got), repoNames(inputs)) {
			t.Errorf("got %v, want all inputs", repoNames(got))
		}
	})

	t.Run("journaled tick scopes", func(t *testing.T) {
		dir := t.TempDir()
		rec := dispatch.JournalRecord{At: now.Add(-14 * time.Minute), Outcome: dispatch.OutcomeDecided,
			Repos: []string{"freaxnx01/agent-workflow"}}
		if err := dispatch.AppendJournal(dir, rec); err != nil {
			t.Fatal(err)
		}
		got, err := previewScope(inputs, dir, now)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"freaxnx01/agent-workflow"}; !slices.Equal(repoNames(got), want) {
			t.Errorf("got %v, want %v", repoNames(got), want)
		}
	})
}

func TestScopeToTick_Inputs_KeepsOnlyInScopeInOrder(t *testing.T) {
	inputs := []dispatch.RepoInput{
		{Owner: "anim-bossinfo-ch", Name: "ArchiveRestApiNextGen"},
		{Owner: "freaxnx01", Name: "agent-workflow"},
		{Owner: "anim-bossinfo-ch", Name: "BI-ArchiveUploader"},
		{Owner: "freaxnx01", Name: "ai-instructions"},
	}
	tests := []struct {
		name  string
		scope []string
		want  []string
	}{
		{
			name:  "drops repos the tick never saw",
			scope: []string{"freaxnx01/ai-instructions", "freaxnx01/agent-workflow"},
			want:  []string{"freaxnx01/agent-workflow", "freaxnx01/ai-instructions"},
		},
		{name: "empty scope keeps nothing", scope: []string{}, want: []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := repoNames(scopeToTick(inputs, tc.scope))
			if !slices.Equal(got, tc.want) {
				t.Errorf("scopeToTick = %v, want %v", got, tc.want)
			}
		})
	}
}
