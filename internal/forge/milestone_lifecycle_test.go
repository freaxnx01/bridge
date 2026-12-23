package forge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestMilestoneLifecycle_ForgeSignals_ReturnsState(t *testing.T) {
	tests := []struct {
		name string
		m    Milestone
		want MilestoneLifecycle
	}{
		{"open issues remain", Milestone{State: "open", OpenIssues: 1, ClosedIssues: 4}, "active"},
		{"nothing closed yet", Milestone{State: "open", OpenIssues: 3}, "active"},
		{"all issues closed", Milestone{State: "open", ClosedIssues: 5}, "awaiting_manual_test"},
		{"no issues at all", Milestone{State: "open"}, "active"},
		{"closed milestone", Milestone{State: "closed", ClosedIssues: 5}, "verified"},
		{"closed with open issues left", Milestone{State: "closed", OpenIssues: 2, ClosedIssues: 5}, "verified"},
		{"closed without issues", Milestone{State: "closed"}, "verified"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.m.Lifecycle(); got != tc.want {
				t.Errorf("Lifecycle() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMilestoneLifecycle_FixIssueAddedAfterCompletion_ReturnsToActive(t *testing.T) {
	m := Milestone{State: "open", ClosedIssues: 5}
	if got := m.Lifecycle(); got != MilestoneAwaitingManualTest {
		t.Fatalf("complete milestone = %q, want %q", got, MilestoneAwaitingManualTest)
	}
	m.OpenIssues = 1
	if got := m.Lifecycle(); got != MilestoneActive {
		t.Fatalf("after adding a fix issue = %q, want %q", got, MilestoneActive)
	}
	m.OpenIssues, m.ClosedIssues = 0, 6
	if got := m.Lifecycle(); got != MilestoneAwaitingManualTest {
		t.Fatalf("after closing the fix issue = %q, want %q", got, MilestoneAwaitingManualTest)
	}
}

func TestMilestoneLifecycle_SamePayloadFromBothForges_SameStates(t *testing.T) {
	const payload = `[
		{"id":1,"number":1,"title":"a","state":"open","open_issues":2,"closed_issues":3},
		{"id":2,"number":2,"title":"b","state":"open","open_issues":0,"closed_issues":5},
		{"id":3,"number":3,"title":"c","state":"closed","open_issues":0,"closed_issues":5}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(payload)); err != nil {
			t.Errorf("write payload: %v", err)
		}
	}))
	defer srv.Close()

	want := []MilestoneLifecycle{MilestoneActive, MilestoneAwaitingManualTest, MilestoneVerified}
	clients := map[string]interface {
		ListMilestones(ctx context.Context, owner, repo, state string) ([]Milestone, error)
	}{
		"github":  NewGithubClient("T", srv.URL),
		"forgejo": NewForgejoClient("T", srv.URL),
	}
	for name, c := range clients {
		t.Run(name, func(t *testing.T) {
			ms, err := c.ListMilestones(context.Background(), "o", "r", "all")
			if err != nil {
				t.Fatal(err)
			}
			if len(ms) != len(want) {
				t.Fatalf("len = %d, want %d", len(ms), len(want))
			}
			for i, m := range ms {
				if got := m.Lifecycle(); got != want[i] {
					t.Errorf("milestone %q = %q, want %q", m.Title, got, want[i])
				}
			}
		})
	}
}

// Every bridge state path hangs off one of these variables, so an empty
// directory afterwards means the derivation persisted nothing.
func TestMilestoneLifecycle_AllStates_PersistsNothing(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "BRIDGE_CACHE"} {
		t.Setenv(key, dir)
	}
	states := map[MilestoneLifecycle]Milestone{
		MilestoneActive:             {State: "open", OpenIssues: 1},
		MilestoneAwaitingManualTest: {State: "open", ClosedIssues: 1},
		MilestoneVerified:           {State: "closed", ClosedIssues: 1},
	}
	for want, m := range states {
		if got := m.Lifecycle(); got != want {
			t.Errorf("Lifecycle() = %q, want %q", got, want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("deriving the lifecycle wrote %v", entries)
	}
}
