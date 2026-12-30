package dispatch

import (
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

const workflowPlanBody = "desc\n## Implementation Plan\n- Create: `.github/workflows/a.yml`"

// workflowTick is evalRepo with #1's plan writing a workflow file.
func workflowTick(push WorkflowPushState) TickInput {
	repos := evalRepo()
	repos[0].Issues[0].Body = workflowPlanBody
	return TickInput{Repos: repos, Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNow, WorkflowPush: push}
}

func decisionsByIssue(t *testing.T, ds []Decision) map[int]Decision {
	t.Helper()
	out := map[int]Decision{}
	for _, d := range ds {
		if _, dup := out[d.Candidate.Issue.Number]; dup {
			t.Errorf("#%d has two decisions", d.Candidate.Issue.Number)
		}
		out[d.Candidate.Issue.Number] = d
	}
	return out
}

func TestEvaluate_WorkflowPlan_ByPushState(t *testing.T) {
	key := RepoKey("freaxnx01", "bridge")
	cases := []struct {
		name   string
		push   WorkflowPushState
		reason string // "" = #1 dispatches and takes the only slot
	}{
		{"no reading means denied", nil, "plan edits workflow files"},
		{"denied", WorkflowPushState{key: WorkflowPushDenied}, "plan edits workflow files"},
		{"unreadable", WorkflowPushState{key: WorkflowPushUnreadable}, "agent.yml unreadable"},
		{"allowed", WorkflowPushState{key: WorkflowPushAllowed}, ""},
		{"another owner's opt-in", WorkflowPushState{"bob/bridge": WorkflowPushAllowed}, "plan edits workflow files"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := decisionsByIssue(t, Evaluate(workflowTick(c.push)).Decisions)
			held := c.reason != ""
			if ds[1].Dispatch == held || ds[1].Reason != c.reason {
				t.Errorf("#1 = dispatch %v, reason %q; want reason %q", ds[1].Dispatch, ds[1].Reason, c.reason)
			}
			// A held #1 leaves the repo's one slot to #2.
			if ds[2].Dispatch != held {
				t.Errorf("#2 dispatch = %v, want %v (%s)", ds[2].Dispatch, held, ds[2].Reason)
			}
			if held && ds[1].Candidate.Lane.Name != DefaultLane().Name {
				t.Errorf("held decision has no lane: %+v", ds[1].Candidate.Lane)
			}
		})
	}
}

func TestEvaluate_WorkflowPlan_AttemptCapOff_StillHeld(t *testing.T) {
	in := workflowTick(nil)
	in.Config.Limits.MaxAttempts = 0
	if d := decisionsByIssue(t, Evaluate(in).Decisions)[1]; d.Dispatch || d.Reason != ReasonWorkflowPlan {
		t.Errorf("#1 = %+v", d)
	}
}

func TestEvaluate_WorkflowPlanRetry_Held(t *testing.T) {
	for _, retryOnly := range []bool{false, true} {
		in := TickInput{Config: nightOnlyConfig(), Now: tickAt(22, 0), Mode: GateNow, RetryOnly: retryOnly,
			Retries: []Candidate{{Owner: "freaxnx01", Repo: "bridge", Retry: true, RetryReason: "x",
				Issue: forge.Issue{Number: 7, Body: workflowPlanBody}}}}
		d := decisionsByIssue(t, Evaluate(in).Decisions)[7]
		if d.Dispatch || d.Reason != ReasonWorkflowPlan || !d.Candidate.Retry {
			t.Errorf("retryOnly=%v: %+v", retryOnly, d)
		}
	}
}
