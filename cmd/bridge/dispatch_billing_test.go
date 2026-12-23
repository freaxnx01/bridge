package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/usage"
)

const (
	freshIssues  = "[" + eligibleIssueJSON + "]"
	freshLabels  = "/repos/freaxnx01/bridge/issues/41/labels"
	freshComment = "POST /repos/freaxnx01/bridge/issues/41/comments"
	retryLabels  = "/repos/freaxnx01/bridge/issues/43/labels"
)

func setHostConf(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "host.conf")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_WORKFLOW_HOST_CONF", path)
}

// assertNothingBooked checks the failed tick spent nothing but still persisted
// its state and journalled the error.
func assertNothingBooked(t *testing.T) {
	t.Helper()
	ledger, err := usage.LoadLedger(dispatchLedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Runs) != 0 {
		t.Errorf("no trigger, so nothing is booked: %+v", ledger.Runs)
	}
	state, err := dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if state.LastTick.IsZero() {
		t.Error("state must be persisted even when billing fails")
	}
	if rec := onlyRecord(t); rec.Error == "" {
		t.Error("the journal must carry the error")
	}
}

func TestRunDispatch_HostBilling_LabelsNewIssueBeforeTrigger(t *testing.T) {
	for value, other := range map[string]string{"team": "personal", "personal": "team"} {
		t.Run(value, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: freshIssues})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setHostConf(t, "billing="+value+"\n")

			if _, err := runRetryTick(t); err != nil {
				t.Fatalf("runDispatch: %v", err)
			}

			calls, bodies := log.snapshot()
			want := []string{
				"POST " + freshLabels,
				"DELETE " + freshLabels + "/billing:" + other,
				"POST " + freshLabels,
				freshComment,
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("writes =\n  %v\nwant\n  %v", calls, want)
			}
			if got := labelsOf(t, bodies[0]); !slices.Equal(got, []string{"billing:" + value}) {
				t.Errorf("billing labels = %v", got)
			}
			if got := labelsOf(t, bodies[2]); !slices.Equal(got, []string{"ai-implement"}) {
				t.Errorf("trigger labels = %v", got)
			}
		})
	}
}

func TestRunDispatch_HostBilling_LabelsRetryBeforeSwap(t *testing.T) {
	srv, log := newRetryGithub(t, retryFixture{})
	retryTickEnv(t, srv)
	setDispatchFlags(t, false, false)
	setHostConf(t, "billing=team\n")

	if _, err := runRetryTick(t); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	calls, bodies := log.snapshot()
	want := []string{
		"POST " + retryLabels,
		"DELETE " + retryLabels + "/billing:personal",
		"POST " + retryLabels,
		"DELETE " + retryLabels + "/ai-implement",
		"POST " + retryLabels,
		"DELETE " + retryLabels + "/ai:retrying",
		"POST /repos/freaxnx01/bridge/issues/43/comments",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("writes =\n  %v\nwant\n  %v", calls, want)
	}
	if got := labelsOf(t, bodies[0]); !slices.Equal(got, []string{"billing:team"}) {
		t.Errorf("first write = %v", got)
	}
	if got := labelsOf(t, bodies[2]); !slices.Equal(got, []string{"ai:retrying"}) {
		t.Errorf("swap step 1 = %v", got)
	}
}

func TestRunDispatch_HostBillingInvalid_WritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ issues, ref string }{
		"new issue": {freshIssues, "bridge#41"},
		"retry":     {"", "bridge#43"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: tc.issues})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setHostConf(t, "billing=Team\n")

			_, err := runRetryTick(t)
			if err == nil {
				t.Fatal("an invalid billing value must stop the dispatch")
			}
			for _, want := range []string{tc.ref, `got "Team"`, "host.conf"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q must contain %q", err, want)
				}
			}
			if calls, _ := log.snapshot(); len(calls) != 0 {
				t.Errorf("no writes expected: %v", calls)
			}
			assertNothingBooked(t)
		})
	}
}

func TestRunDispatch_NoHostBilling_WritesOnlyTheTrigger(t *testing.T) {
	for name, setup := range map[string]func(*testing.T){
		"no host.conf":   func(*testing.T) {}, // TestMain points at a missing file
		"no billing key": func(t *testing.T) { setHostConf(t, "other=x\n") },
	} {
		t.Run(name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: freshIssues})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setup(t)

			if _, err := runRetryTick(t); err != nil {
				t.Fatalf("runDispatch: %v", err)
			}
			calls, _ := log.snapshot()
			if want := []string{"POST " + freshLabels, freshComment}; !slices.Equal(calls, want) {
				t.Errorf("writes = %v want %v", calls, want)
			}
		})
	}
}

func TestRunDispatch_BillingCallFails_NoTrigger(t *testing.T) {
	post, del := "POST "+freshLabels, "DELETE "+freshLabels+"/billing:personal"
	for _, tc := range []struct {
		name, failWrite string
		want            []string
	}{
		{"add fails", post, []string{post}},
		{"remove fails", del, []string{post, del}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, log := newRetryGithub(t, retryFixture{issues: freshIssues, failWrite: tc.failWrite})
			retryTickEnv(t, srv)
			setDispatchFlags(t, false, false)
			setHostConf(t, "billing=team\n")

			if _, err := runRetryTick(t); err == nil || !strings.Contains(err.Error(), "bridge#41") {
				t.Fatalf("want an error naming the issue, got %v", err)
			}
			if calls, _ := log.snapshot(); !slices.Equal(calls, tc.want) {
				t.Errorf("writes = %v want %v", calls, tc.want)
			}
			assertNothingBooked(t)
		})
	}
}

func TestHostConfPath_DefaultIgnoresXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AGENT_WORKFLOW_HOST_CONF", "")

	got, err := hostConfPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".config", "agent-workflow", "host.conf"); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}
