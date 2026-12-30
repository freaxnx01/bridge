package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

const (
	workflowPlanBody = "desc\n## Implementation Plan\n- Create: `.github/workflows/a.yml`"
	optedInYAML      = "jobs:\n  claude:\n    uses: x/.github/workflows/agent-implement.yml@v2\n" +
		"    with:\n      app-token-workflows-write: true\n"
)

// workflowIssueJSON is #43 with a plan that writes a workflow file.
func workflowIssueJSON(t *testing.T, labels ...string) string {
	t.Helper()
	ls := []map[string]string{}
	for _, l := range labels {
		ls = append(ls, map[string]string{"name": l})
	}
	raw, err := json.Marshal(map[string]any{
		"number": 43, "title": "T", "body": workflowPlanBody, "html_url": "u43", "labels": ls,
		"updated_at": "2026-07-01T00:00:00Z", "created_at": "2026-05-01T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// #43 is older than the clean #41, so it leads the order in a repo with one slot.
func TestRunDispatch_WorkflowPlan_ByAgentYAML(t *testing.T) {
	const label41 = "POST /repos/freaxnx01/bridge/issues/41/labels"
	const label43 = "POST /repos/freaxnx01/bridge/issues/43/labels"
	cases := []struct {
		name      string
		yaml      string
		status    int
		reason    string // #43's skip reason, "" when it dispatches
		wantCall  string
		neverCall string
	}{
		{"not opted in", "jobs:\n", http.StatusOK, "plan edits workflow files", label41, label43},
		{"no agent.yml", "", http.StatusNotFound, "plan edits workflow files", label41, label43},
		{"unreadable", "", http.StatusInternalServerError, "agent.yml unreadable", label41, label43},
		{"opted in", optedInYAML, http.StatusOK, "", label43, label41},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{
				issues:    "[" + workflowIssueJSON(t, "bug") + "," + eligibleIssueJSON + "]",
				agentYAML: c.yaml, agentYAMLStatus: c.status,
			})
			retryTickEnv(t, srv)

			out, err := runRetryTick(t)
			if err != nil {
				t.Fatalf("runDispatch: %v", err)
			}
			calls, _ := log.snapshot()
			if !slices.Contains(calls, c.wantCall) || slices.Contains(calls, c.neverCall) {
				t.Errorf("writes = %v, want %s and not %s", calls, c.wantCall, c.neverCall)
			}
			d := decisionFor(t, onlyRecord(t), 43)
			if d.Reason != c.reason {
				t.Errorf("journal reason = %q, want %q", d.Reason, c.reason)
			}
			if c.reason != "" && (d.Decision != dispatch.DecisionSkipped || !strings.Contains(out, "SKIP ("+c.reason+")")) {
				t.Errorf("decision = %q, output:\n%s", d.Decision, out)
			}
		})
	}
}

func TestRunDispatch_WorkflowPlanDryRun_ShowsSkip(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{
		issues: "[" + workflowIssueJSON(t, "bug") + "]", agentYAMLStatus: http.StatusNotFound,
	})
	retryTickEnv(t, srv)
	setDispatchFlags(t, false, true)

	out, err := runRetryTick(t)
	if err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if !strings.Contains(out, "SKIP (plan edits workflow files)") {
		t.Errorf("output:\n%s", out)
	}
	if calls, _ := log.snapshot(); len(calls) != 0 {
		t.Errorf("dry-run wrote: %v", calls)
	}
}

func TestRunDispatch_WorkflowPlanRetry_NoLabelSwap(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{
		issues:          "[" + workflowIssueJSON(t, "ai-implement", "ai:failed") + "]",
		agentYAMLStatus: http.StatusNotFound,
	})
	retryTickEnv(t, srv)

	out, err := runRetryTick(t)
	if err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if !strings.Contains(out, "SKIP retry (plan edits workflow files)") {
		t.Errorf("output:\n%s", out)
	}
	if calls, _ := log.snapshot(); len(calls) != 0 {
		t.Errorf("a held retry wrote: %v", calls)
	}
}

// Denied is the zero value, so only the opted-in cases below prove that the
// state reaches Evaluate at all.
func TestRunDispatch_WorkflowPlanRetry_OptedIn_Redispatches(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{
		issues:    "[" + workflowIssueJSON(t, "ai-implement", "ai:failed") + "]",
		agentYAML: optedInYAML, agentYAMLStatus: http.StatusOK,
	})
	retryTickEnv(t, srv)

	out, err := runRetryTick(t)
	if err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if strings.Contains(out, "SKIP retry") || !strings.Contains(out, "retry: rate_limit, retries exhausted") {
		t.Errorf("output:\n%s", out)
	}
	if calls, _ := log.snapshot(); len(calls) == 0 {
		t.Error("an opted-in retry must swap its labels")
	}
}

func TestNewPreviewTick_WorkflowPlan_AgreesWithTheTick(t *testing.T) {
	for _, optedIn := range []bool{false, true} {
		t.Run(fmt.Sprintf("optedIn=%v", optedIn), func(t *testing.T) {
			weeklyEnv(t, "0.80", 20)
			writeDispatchEnv(t, "GH_TOKEN=\"tok-alice\"\n")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !optedIn || r.URL.Path != "/repos/alice/a/contents/.github/workflows/agent.yml" {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(map[string]string{
					"content": base64.StdEncoding.EncodeToString([]byte(optedInYAML))})
			}))
			t.Cleanup(srv.Close)
			t.Setenv("BRIDGE_GITHUB_API", srv.URL)
			repo := eligibleRepo("alice", "a", 1)
			repo.Issues[0].Body = workflowPlanBody

			tick, err := newPreviewTick(fetchWeeklyQuota, passthroughLookup)(context.Background(), []dispatch.RepoInput{repo})
			if err != nil {
				t.Fatalf("newPreviewTick: %v", err)
			}
			want := dispatch.ReasonWorkflowPlan
			if optedIn {
				want = ""
			}
			if len(tick.Decisions) != 1 || tick.Decisions[0].Dispatch != optedIn || tick.Decisions[0].Reason != want {
				t.Errorf("decisions = %+v", tick.Decisions)
			}
		})
	}
}
