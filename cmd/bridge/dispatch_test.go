package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/usage"
	"github.com/spf13/cobra"
)

func TestRenderDecisions(t *testing.T) {
	ds := []dispatch.Decision{
		{Candidate: dispatch.Candidate{Repo: "quotes",
			Issue: forge.Issue{Number: 41, Title: "feat: authors filter"}}, Dispatch: true},
		{Candidate: dispatch.Candidate{Repo: "bridge",
			Issue: forge.Issue{Number: 35, Title: "refactor: nav split"}},
			Dispatch: false, Reason: "repo at WIP 1/1"},
	}

	var buf bytes.Buffer
	renderDecisions(&buf, ds)
	out := buf.String()

	if !strings.Contains(out, "quotes") || !strings.Contains(out, "#41") {
		t.Errorf("missing dispatched row:\n%s", out)
	}
	if !strings.Contains(out, "SKIP (repo at WIP 1/1)") {
		t.Errorf("skip reason must be shown:\n%s", out)
	}
	if !strings.Contains(out, "1 dispatched, 1 skipped") {
		t.Errorf("missing summary:\n%s", out)
	}
}

func TestRenderDecisionsEmpty(t *testing.T) {
	var buf bytes.Buffer
	renderDecisions(&buf, nil)
	if !strings.Contains(buf.String(), "0 dispatched, 0 skipped") {
		t.Errorf("got %q", buf.String())
	}
}

func TestSetPausedTogglesState(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := setPaused(cmd, true); err != nil {
		t.Fatalf("setPaused(true): %v", err)
	}
	state, err := dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	if !state.Paused {
		t.Fatalf("want paused=true, got %+v", state)
	}
	if !strings.Contains(out.String(), "paused") {
		t.Errorf("expected confirmation message, got %q", out.String())
	}

	if err := setPaused(cmd, false); err != nil {
		t.Fatalf("setPaused(false): %v", err)
	}
	state, err = dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	if state.Paused {
		t.Fatalf("want paused=false, got %+v", state)
	}
}

func TestRunDispatchStatusJSON(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))

	if err := dispatch.WriteState(dispatchStatePath(), dispatch.State{Paused: true, DispatchedTonight: 2}); err != nil {
		t.Fatalf("WriteState: %v", err)
	}

	dispatchJSON = true
	t.Cleanup(func() { dispatchJSON = false })

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatalf("runDispatchStatus: %v", err)
	}

	var got struct {
		Paused bool `json:"paused"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
	if !got.Paused {
		t.Errorf("expected paused=true in JSON output, got %q", out.String())
	}
}

// setDispatchFlags sets the package-level dispatch flags for the duration of
// a test and restores their zero values afterward, since runDispatch reads
// them as globals rather than taking parameters.
func setDispatchFlags(t *testing.T, jsonOut, dryRun bool) {
	t.Helper()
	dispatchJSON, dispatchDryRun = jsonOut, dryRun
	t.Cleanup(func() { dispatchJSON, dispatchDryRun = false, false })
}

func TestRunDispatch_JSONLiveTick_CallsApplyDecisions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_BASE", t.TempDir())                                     // exists but has no repos: fetchRepoInputs finds nothing
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent")) // never touch the real ~/.claude in a test
	setDispatchFlags(t, true, false)                                         // --json, no --dry-run

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	var decisions []dispatch.Decision
	if err := json.Unmarshal(out.Bytes(), &decisions); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}

	state, err := dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	if state.LastTick.IsZero() {
		t.Errorf("want LastTick set (applyDecisions ran on a live --json tick), got zero value")
	}
}

// TestDispatchSubcommands_InheritPersistentFlags is a regression guard for the
// unreachable-flag bug: --dry-run/--json/--auto were registered as LOCAL flags
// on dispatchCmd, which cobra does not propagate to subcommands, so `dispatch
// status --json` failed with "unknown flag". Driving the real command tree
// through rootCmd.Execute() (not calling runDispatchStatus directly) is what
// would have caught it — cobra's ExecuteC always runs on the root command
// regardless of which node Execute is called on, so args/output must be set
// on rootCmd itself for this to exercise the real parse path.
func TestDispatchSubcommands_InheritPersistentFlags(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	t.Cleanup(func() { dispatchJSON, dispatchDryRun, dispatchAuto = false, false, false })

	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"dispatch", "status", "--json"})

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("bridge dispatch status --json: %v", err)
	}

	var got struct {
		Paused bool `json:"paused"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
}

// writeFakeGithubRepo creates a single bare `github/<owner>/public/<name>` git
// checkout under a fresh temp root, matching the layout discoverAllRoots
// expects. Kept minimal (one repo only) so the fake GitHub server in
// TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel only ever sees
// requests for that one repo.
func writeFakeGithubRepo(t *testing.T, owner, name string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "github", owner, "public", name, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel is an integration test
// over the real pipeline: fetchRepoInputs -> collectCandidates -> Order ->
// ApplyCaps -> applyDecisions, against a fake GitHub API. It covers two gaps
// the existing tests left: applyDecisions' actual write path (previously
// untested — only the zero-candidate path was exercised), and the Critical-1
// "already dispatched" guard (an issue already carrying ai-implement, with no
// open PR, must not be re-labeled/re-commented on a later tick).
//
// #42 carries ai:done as well, so its run is finished and holds no WIP slot
// (#431) — otherwise it alone fills the repo's default per_repo: 1 and #41 is
// capped before the write path this test exists to cover is reached.
func TestRunDispatch_FullPipeline_AppliesOnlyEligibleLabel(t *testing.T) {
	var gotLabelBody map[string]any
	var labelCalls, commentCalls int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[
				{"number":41,"title":"eligible issue","body":"a real description\n## Implementation Plan\n- step","html_url":"u41","labels":[{"name":"feat"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"},
				{"number":42,"title":"already dispatched","body":"a real description","html_url":"u42","labels":[{"name":"ai-implement"},{"name":"ai:done"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"}
			]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/milestones":
			w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/pulls":
			w.Write([]byte(`[]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/labels":
			labelCalls++
			_ = json.NewDecoder(r.Body).Decode(&gotLabelBody)
			w.Write([]byte(`[{"name":"ai-implement"}]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			commentCalls++
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"id":1,"body":"x","created_at":"2026-07-01T00:00:00Z"}`))
		case r.URL.Path == "/repos/freaxnx01/bridge/issues/42/labels" || r.URL.Path == "/repos/freaxnx01/bridge/issues/42/comments":
			t.Errorf("issue #42 already carries ai-implement — must not be re-dispatched, got %s %s", r.Method, r.URL.Path)
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[{"name":"feat"}]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	root := writeFakeGithubRepo(t, "freaxnx01", "bridge")
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	setDispatchFlags(t, false, false)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	if labelCalls != 1 {
		t.Errorf("want exactly 1 label call for #41, got %d", labelCalls)
	}
	if commentCalls != 1 {
		t.Errorf("want exactly 1 comment call for #41, got %d", commentCalls)
	}
	if gotLabelBody == nil {
		t.Fatal("no label body captured")
	}
	labels, _ := gotLabelBody["labels"].([]any)
	if len(labels) != 1 || labels[0] != "ai-implement" {
		t.Errorf("want labels == [\"ai-implement\"], got %v", gotLabelBody["labels"])
	}
}

func TestRunDispatch_DryRunJSON_SkipsApplyDecisions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_BASE", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	setDispatchFlags(t, true, true) // --json --dry-run: dry-run always wins

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	state, err := dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	if !state.LastTick.IsZero() {
		t.Errorf("want LastTick unset (--dry-run must skip applyDecisions), got %v", state.LastTick)
	}
}

func TestTranscriptRootHonoursTheEnvOverride(t *testing.T) {
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", "/tmp/somewhere")
	if got := transcriptRoot(); got != "/tmp/somewhere" {
		t.Errorf("got %q", got)
	}
}

func TestRunDispatchStatusReportsBudget(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "budget window:") {
		t.Errorf("status must report the budget window:\n%s", out)
	}
	if !strings.Contains(out, "9.60") {
		t.Errorf("status must show the limit (12.00 * 0.80):\n%s", out)
	}
}

func TestRunDispatchStatusJSONCarriesBudgetFields(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))

	dispatchJSON = true
	t.Cleanup(func() { dispatchJSON = false })

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatal(err)
	}

	var got struct {
		BudgetUsedUSD  float64 `json:"budget_used_usd"`
		BudgetLimitUSD float64 `json:"budget_limit_usd"`
		BudgetKnown    bool    `json:"budget_known"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if diff := got.BudgetLimitUSD - 9.6; diff > 0.0001 || diff < -0.0001 || !got.BudgetKnown {
		t.Errorf("%+v", got)
	}
}

func TestRunDispatchAutoOutsideWindowSkipsBeforeFetching(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	// A window that cannot contain "now": one minute wide, three hours ahead.
	// Deliberately not now-1h — on a fall-back DST day the repeated hour gives
	// now-1h the same wall-clock HH:MM as now, the window then covers now, and
	// the test falls through into a real fetch once a year.
	future := time.Now().Add(3 * time.Hour)
	body := `{"schedule":{"windows":[{"from":"` + future.Format("15:04") + `","to":"` +
		future.Add(time.Minute).Format("15:04") + `","budget_rung":false}]}}`
	if err := os.MkdirAll(filepath.Join(cfgDir, "bridge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "bridge", "dispatch.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	dispatchAuto = true
	t.Cleanup(func() { dispatchAuto = false })

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)

	// No forge client is configured here: reaching the fetch would fail, so a
	// clean return is itself the assertion that the gate ran first.
	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("out-of-window tick must return cleanly: %v", err)
	}
	if !strings.Contains(buf.String(), "outside dispatch window") {
		t.Errorf("got %q", buf.String())
	}
}

// recordRuns is what the budget rung trusts to know what the pipeline spent,
// so it needs a direct assertion rather than incidental execution.
func TestRecordRunsBooksEveryRunAndPrunesOldHistory(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	now := time.Now().UTC()
	path := dispatchLedgerPath()

	// Pre-existing history: one entry inside the retention window, one outside.
	seed := usage.Ledger{Runs: []usage.Run{
		{At: now.Add(-2 * time.Hour), Repo: "old-but-kept", Issue: 1, EstUSD: 9},
		{At: now.AddDate(0, 0, -30), Repo: "expired", Issue: 2, EstUSD: 9},
	}}
	if err := usage.WriteLedger(path, seed); err != nil {
		t.Fatal(err)
	}

	runs := []usage.Run{
		{At: now, Repo: "bridge", Issue: 254, EstUSD: 2},
		{At: now, Repo: "quotes", Issue: 41, EstUSD: 2},
	}
	if err := recordRuns(path, runs, now); err != nil {
		t.Fatal(err)
	}

	got, err := usage.LoadLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 3 {
		t.Fatalf("want 2 new + 1 retained = 3 runs, got %d: %+v", len(got.Runs), got.Runs)
	}
	byIssue := map[int]usage.Run{}
	for _, r := range got.Runs {
		byIssue[r.Issue] = r
	}
	for _, n := range []int{254, 41} {
		if r, ok := byIssue[n]; !ok || r.EstUSD != 2 {
			t.Errorf("issue %d not booked at the mean: %+v (ok=%v)", n, r, ok)
		}
	}
	if byIssue[254].Repo != "bridge" || byIssue[41].Repo != "quotes" {
		t.Errorf("repos mismatched: %+v", got.Runs)
	}
	if _, expired := byIssue[2]; expired {
		t.Error("a 30-day-old run must be pruned")
	}
	if _, kept := byIssue[1]; !kept {
		t.Error("a 2-hour-old run must be retained")
	}
	if sum := got.SumSince(now.Add(-5 * time.Hour)); sum != 13 {
		t.Errorf("trailing-window sum = %v, want 9 + 2 + 2 = 13", sum)
	}
}

// The weekly usage view reads the previous weekly window, up to 14 days back.
func TestRecordRuns_TenDayOldRun_Retained(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	now := time.Now().UTC()
	path := dispatchLedgerPath()
	if err := usage.WriteLedger(path, usage.Ledger{Runs: []usage.Run{
		{At: now.AddDate(0, 0, -10), Repo: "kept", Issue: 1, EstUSD: 2},
		{At: now.AddDate(0, 0, -16), Repo: "dropped", Issue: 2, EstUSD: 2},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := recordRuns(path, []usage.Run{{At: now, Repo: "bridge", Issue: 3, EstUSD: 2}}, now); err != nil {
		t.Fatal(err)
	}
	got, err := usage.LoadLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	byRepo := map[string]bool{}
	for _, r := range got.Runs {
		byRepo[r.Repo] = true
	}
	if !byRepo["kept"] || !byRepo["bridge"] || byRepo["dropped"] {
		t.Fatalf("want the 10-day run and the new one kept, the 16-day one dropped, got %+v", got.Runs)
	}
	if len(got.Runs) != 2 {
		t.Fatalf("want exactly 2 runs, got %+v", got.Runs)
	}
}

func TestRecordRunsNoRunsLeavesTheLedgerAlone(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := recordRuns(dispatchLedgerPath(), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dispatchLedgerPath()); !os.IsNotExist(err) {
		t.Errorf("an empty tick must not create the ledger file: %v", err)
	}
}

func TestShoulderRefusesWhenTheHandoverWindowIsAlreadySpent(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	timing := dispatch.ResolveTiming(cfg, time.Date(2026, 9, 18, 5, 0, 0, 0, time.Local))
	if !timing.RungOn {
		t.Fatal("05:00 must be guarded")
	}

	// $9.00 already spent inside the 02:00-07:00 span; the limit is 12.00*0.80.
	budget := dispatch.NewBudgetState(cfg.Budget, timing.RungOn, 9.0, true)
	ds := dispatch.ApplyCaps(
		[]dispatch.Candidate{{Repo: "bridge", Issue: forge.Issue{Number: 254}}},
		cfg,
		dispatch.Counts{NightCapApplies: timing.NightCapApplies},
		budget,
	)
	if ds[0].Dispatch {
		t.Errorf("a run projected at $2 on top of $9 would cross $9.60: %+v", ds[0])
	}
	if !strings.HasPrefix(ds[0].Reason, "budget-exhausted") {
		t.Errorf("reason = %q", ds[0].Reason)
	}
}

// And the converse: an unspent handover window still lets the night work.
func TestShoulderAllowsWhenTheHandoverWindowHasHeadroom(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	timing := dispatch.ResolveTiming(cfg, time.Date(2026, 9, 18, 5, 0, 0, 0, time.Local))
	budget := dispatch.NewBudgetState(cfg.Budget, timing.RungOn, 1.0, true)
	ds := dispatch.ApplyCaps(
		[]dispatch.Candidate{{Repo: "bridge", Issue: forge.Issue{Number: 254}}},
		cfg,
		dispatch.Counts{NightCapApplies: timing.NightCapApplies},
		budget,
	)
	if !ds[0].Dispatch {
		t.Errorf("$1 spent leaves room for a $2 run under $9.60: %+v", ds[0])
	}
}

// pinUnattendedSchedule writes a dispatch.json whose single window covers the
// whole day with the budget rung off (from == to is an always-on window).
//
// Without it, a command-layer dispatch test depends on the wall-clock hour:
// under the default windows a run between 07:00 and 18:00 local arms the rung,
// which measures usage — so a test that deliberately breaks the ledger also
// breaks the measurement, fail-closed refuses every candidate, and nothing is
// dispatched. That passed locally in the evening and failed in CI at 17:54 UTC.
func pinUnattendedSchedule(t *testing.T) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "bridge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"schedule":{"windows":[{"from":"00:00","to":"00:00","budget_rung":false}]}}`
	if err := os.WriteFile(filepath.Join(dir, "dispatch.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A dispatched run is real the moment its label lands, so a failing follow-up
// comment must not un-book it. Booking only on the all-succeeded path lost
// real spend whenever a forge call failed mid-loop — the fail-open direction
// the budget rung exists to prevent.
func TestRunDispatchBooksTheRunWhenTheCommentFails(t *testing.T) {
	var labelCalls, commentCalls int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[
				{"number":41,"title":"eligible issue","body":"a real description\n## Implementation Plan\n- step","html_url":"u41","labels":[{"name":"feat"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"}
			]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/milestones":
			w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/pulls":
			w.Write([]byte(`[]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/labels":
			labelCalls++
			w.Write([]byte(`[{"name":"ai-implement"}]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			// The label already landed; the comment is what fails.
			commentCalls++
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"boom"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[{"name":"feat"}]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	root := writeFakeGithubRepo(t, "freaxnx01", "bridge")
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	setDispatchFlags(t, false, false)
	pinUnattendedSchedule(t)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	err := runDispatch(cmd, nil)
	if err == nil {
		t.Fatal("the failing comment must surface as an error")
	}
	if !strings.Contains(err.Error(), "comment") {
		t.Errorf("error should name the failing call: %v", err)
	}
	if labelCalls != 1 || commentCalls != 1 {
		t.Fatalf("labelCalls=%d commentCalls=%d", labelCalls, commentCalls)
	}

	// The run is booked despite the error, because #41 carries the label and
	// the pipeline will act on it.
	ledger, lerr := usage.LoadLedger(dispatchLedgerPath())
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(ledger.Runs) != 1 {
		t.Fatalf("want the labelled run booked, got %d runs: %+v", len(ledger.Runs), ledger.Runs)
	}
	if ledger.Runs[0].Issue != 41 || ledger.Runs[0].Repo != "bridge" {
		t.Errorf("booked the wrong run: %+v", ledger.Runs[0])
	}

	// And the local state was still written, so LastTick advanced.
	state, serr := dispatch.ReadState(dispatchStatePath())
	if serr != nil {
		t.Fatal(serr)
	}
	if state.LastTick.IsZero() {
		t.Error("state must be persisted even when the tick errored")
	}
}

func TestDecisionStatus(t *testing.T) {
	auto := dispatch.Lane{Name: "auto", Autonomous: true}
	dry := dispatch.Lane{Name: "auto", Autonomous: true, DryRun: true}

	tests := []struct {
		name string
		d    dispatch.Decision
		want string
	}{
		{"live dispatch", dispatch.Decision{
			Candidate: dispatch.Candidate{Lane: auto}, Dispatch: true}, "dispatch"},
		{"dry-run dispatch", dispatch.Decision{
			Candidate: dispatch.Candidate{Lane: dry}, Dispatch: true}, "WOULD dispatch (dry-run)"},
		{"skip", dispatch.Decision{
			Candidate: dispatch.Candidate{Lane: auto}, Reason: "repo at WIP 1/1"},
			"SKIP (repo at WIP 1/1)"},
		{"skip after a lane downgrade shows both", dispatch.Decision{
			Candidate: dispatch.Candidate{Lane: dispatch.Lane{Name: "hitl"},
				LaneReason: "auto→hitl: agent.yml lacks ai-review-ai-merge: true"},
			Reason: "global cap 3/3"},
			"SKIP (auto→hitl: agent.yml lacks ai-review-ai-merge: true; global cap 3/3)"},
		{"a downgrade is still visible on a dispatch", dispatch.Decision{
			Candidate: dispatch.Candidate{Lane: dispatch.Lane{Name: "hitl"},
				LaneReason: "auto→hitl: agent.yml lacks ai-review-ai-merge: true"},
			Dispatch: true},
			"dispatch (auto→hitl: agent.yml lacks ai-review-ai-merge: true)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := decisionStatus(tc.d); got != tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestRenderDecisionsShowsTheLaneColumn(t *testing.T) {
	var buf bytes.Buffer
	renderDecisions(&buf, []dispatch.Decision{{
		Candidate: dispatch.Candidate{
			Repo: "game-tschau-sepp", Issue: forge.Issue{Number: 14, Title: "fix: card flip race"},
			Lane: dispatch.Lane{Name: "auto", Autonomous: true, DryRun: true},
		},
		Dispatch: true,
	}})

	out := buf.String()
	if !strings.Contains(out, "auto") || !strings.Contains(out, "WOULD dispatch (dry-run)") {
		t.Errorf("lane column and dry-run status must both show:\n%s", out)
	}
}

func TestDecisionsJSONCarriesTheLane(t *testing.T) {
	js := decisionsJSON([]dispatch.Decision{{
		Candidate: dispatch.Candidate{
			Repo: "game-tschau-sepp", Issue: forge.Issue{Number: 14, Title: "fix: card flip race"},
			Lane: dispatch.Lane{Name: "auto", Autonomous: true, DryRun: true},
		},
		Dispatch: true,
	}})

	if len(js) != 1 {
		t.Fatalf("%+v", js)
	}
	got := js[0]
	if got.Lane != "auto" || !got.DryRun || got.Repo != "game-tschau-sepp" || got.Issue != 14 {
		t.Errorf("%+v", got)
	}
	if !slices.Equal(got.Labels, []string{"ai-implement", "ai-review-ai-merge"}) {
		t.Errorf("labels: %v", got.Labels)
	}
}

func TestRunDispatchPersistsStateWhenTheLedgerWriteFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[
				{"number":41,"title":"eligible issue","body":"a real description\n## Implementation Plan\n- step","html_url":"u41","labels":[{"name":"feat"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"}
			]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/milestones":
			w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/pulls":
			w.Write([]byte(`[]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/labels":
			w.Write([]byte(`[{"name":"ai-implement"}]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"id":1,"body":"x","created_at":"2026-07-01T00:00:00Z"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[{"name":"feat"}]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	root := writeFakeGithubRepo(t, "freaxnx01", "bridge")
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	setDispatchFlags(t, false, false)
	pinUnattendedSchedule(t)

	// A directory where the ledger file belongs: reading it fails with EISDIR.
	if err := os.MkdirAll(dispatchLedgerPath(), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	err := runDispatch(cmd, nil)
	if err == nil {
		t.Fatal("a failing ledger write must surface as an error")
	}
	if !strings.Contains(err.Error(), "ledger") {
		t.Errorf("error should name the ledger: %v", err)
	}

	// The state write must still have happened.
	state, serr := dispatch.ReadState(dispatchStatePath())
	if serr != nil {
		t.Fatal(serr)
	}
	if state.LastTick.IsZero() {
		t.Error("LastTick must advance even though the ledger write failed")
	}
}

func TestApplyDecisionsPersistsTheDryRunLaneCounter(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := dispatch.DefaultConfig()
	lane := dispatch.Lane{Name: "auto", Autonomous: true, DryRun: true,
		Windows: []dispatch.Span{{From: "00:00", To: "00:00"}}}
	cfg.Lanes = []dispatch.Lane{lane}

	now := time.Now()
	timing := dispatch.Timing{Now: now}
	ds := []dispatch.Decision{
		{Candidate: dispatch.Candidate{Owner: "freaxnx01", Repo: "game-a",
			Issue: forge.Issue{Number: 1}, Lane: lane}, Dispatch: true},
		{Candidate: dispatch.Candidate{Owner: "freaxnx01", Repo: "game-b",
			Issue: forge.Issue{Number: 2}, Lane: lane}, Dispatch: true},
	}

	if err := applyDecisions(context.Background(), ds, dispatch.State{}, timing, cfg, envDispatchClients()); err != nil {
		t.Fatalf("applyDecisions: %v", err)
	}

	state, err := dispatch.ReadState(dispatchStatePath())
	if err != nil {
		t.Fatal(err)
	}
	if got := state.DispatchesInLane("auto", lane.WindowStart(cfg.Schedule, now)); got != 2 {
		t.Errorf("dry-run lane counter: got %d want 2", got)
	}

	// Nothing may have been booked as real spend.
	ledger, err := usage.LoadLedger(dispatchLedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.Runs) != 0 {
		t.Errorf("a dry-run lane must book no runs: %+v", ledger.Runs)
	}
}

// --json is what an operator reads a tick back from, so it has to answer "why
// this one first?" without re-deriving the ladder from the labels.
func TestDecisionsJSON_CarriesRankAndLadder(t *testing.T) {
	js := decisionsJSON([]dispatch.Decision{{
		Candidate: dispatch.Candidate{Repo: "bridge", Issue: forge.Issue{Number: 41}},
		Dispatch:  true,
		Rank: dispatch.Rank{
			Position: 2, Reason: "type: bug vs feat",
			Ladder: dispatch.Ladder{Type: "bug", Size: "s"},
		},
	}})

	if len(js) != 1 {
		t.Fatalf("got %d rows", len(js))
	}
	if js[0].Rank != 2 || js[0].RankReason != "type: bug vs feat" {
		t.Errorf("got %+v", js[0])
	}
	if js[0].Ladder.Type != "bug" || js[0].Ladder.Size != "s" {
		t.Errorf("ladder = %+v", js[0].Ladder)
	}
}

type fakeCommentReader struct {
	comments map[int][]forge.Comment
	errs     map[int]error
	calls    map[int]int
}

func (f *fakeCommentReader) GetIssue(_ context.Context, _, _ string, number int) (forge.Issue, []forge.Comment, error) {
	if f.calls == nil {
		f.calls = map[int]int{}
	}
	f.calls[number]++
	if err := f.errs[number]; err != nil {
		return forge.Issue{}, nil, err
	}
	return forge.Issue{Number: number}, f.comments[number], nil
}

func TestFillCandidateComments_ReadsOnlyEligibleIssues(t *testing.T) {
	body := "desc\n## Implementation Plan\n- step"
	in := dispatch.RepoInput{Forge: "github", Owner: "o", Name: "r", Issues: []forge.Issue{
		{Number: 1, Body: body},
		{Number: 2, Body: body, Labels: []string{"needs-enrichment"}},
		{Number: 3, Body: body, Labels: []string{"ai-implement"}},
	}}
	gh := &fakeCommentReader{comments: map[int][]forge.Comment{1: {{Body: "x"}}}}

	fillCandidateComments(context.Background(), gh, &in)

	if len(gh.calls) != 1 || gh.calls[1] != 1 {
		t.Errorf("calls = %v, want only #1", gh.calls)
	}
	if len(in.Comments[1]) != 1 {
		t.Errorf("Comments = %v", in.Comments)
	}
}

func TestFillCandidateComments_ReadError_Recorded(t *testing.T) {
	in := dispatch.RepoInput{Forge: "github", Owner: "o", Name: "r", Issues: []forge.Issue{
		{Number: 1, Body: "desc\n## Implementation Plan\n- step"},
	}}
	gh := &fakeCommentReader{errs: map[int]error{1: errors.New("boom")}}

	fillCandidateComments(context.Background(), gh, &in)

	if in.CommentErrs[1] == "" {
		t.Errorf("CommentErrs = %v, want an entry for #1", in.CommentErrs)
	}
}

// TestRunDispatch_FullPipeline_SkipsIssueAtAttemptCap is the end-to-end mirror
// of the agent-workflow#366 incident: an issue whose thread already carries two
// pipeline run reports must never be labelled.
func TestRunDispatch_FullPipeline_SkipsIssueAtAttemptCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[
				{"number":41,"title":"eligible issue","body":"a real description\n## Implementation Plan\n- step","html_url":"u41","labels":[{"name":"feat"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"}
			]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/milestones":
			w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/pulls":
			w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[
				{"id":1,"user":{"login":"github-actions[bot]"},"body":"## ai-implement run\n\n**Turns:** 30 · **Cost:** $2.00","created_at":"2026-06-02T00:00:00Z"},
				{"id":2,"user":{"login":"github-actions[bot]"},"body":"## ai-implement run\n\n**Turns:** 30 · **Cost:** $2.00","created_at":"2026-06-03T00:00:00Z"}
			]`))
		default:
			if r.Method == "POST" {
				t.Errorf("issue #41 is at the attempt cap — must not be written to, got %s %s", r.Method, r.URL.Path)
				return
			}
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	root := writeFakeGithubRepo(t, "freaxnx01", "bridge")
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	setDispatchFlags(t, false, false)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}
	if !strings.Contains(out.String(), "SKIP (attempt cap 2/2)") {
		t.Errorf("output = %q, want a SKIP (attempt cap 2/2) row", out.String())
	}
}

func TestRunDispatchStatus_HostTranscripts_DoNotCountAgainstBudget(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	projects := t.TempDir()
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", projects)
	now := time.Now().UTC()

	// An interactive turn worth 75 USD: 1M opus output tokens.
	line := `{"type":"assistant","timestamp":"` + now.Add(-time.Hour).Format(time.RFC3339) +
		`","message":{"model":"claude-opus-4-7","usage":{"input_tokens":0,"output_tokens":1000000,` +
		`"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	if err := os.MkdirAll(filepath.Join(projects, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "proj", "a.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dispatchLedgerPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	var l usage.Ledger
	l.Append(usage.Run{At: now, Repo: "bridge", Issue: 432, EstUSD: 2})
	if err := usage.WriteLedger(dispatchLedgerPath(), l); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatal(err)
	}

	if out := buf.String(); !strings.Contains(out, "used $2.00 of $9.60") {
		t.Errorf("only the dispatched run may count:\n%s", out)
	}
}

// pinGuardedSchedule writes a dispatch.json whose single window covers the
// whole day with the budget rung on, so the test does not depend on the hour.
func pinGuardedSchedule(t *testing.T) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "bridge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"schedule":{"windows":[{"from":"00:00","to":"00:00","budget_rung":true}]}}`
	if err := os.WriteFile(filepath.Join(dir, "dispatch.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The gating path (runTick -> measureWindowUSD -> dispatch.Evaluate) with the
// rung armed: interactive spend far above the limit must not refuse a dispatch.
func TestRunDispatch_BudgetRungArmed_HostTranscriptsDoNotExhaustBudget(t *testing.T) {
	var labelCalls int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[
				{"number":41,"title":"eligible issue","body":"a real description\n## Implementation Plan\n- step","html_url":"u41","labels":[{"name":"feat"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"}
			]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/milestones":
			w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/pulls":
			w.Write([]byte(`[]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/labels":
			labelCalls++
			w.Write([]byte(`[{"name":"ai-implement"}]`))
		case r.Method == "POST" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"id":1,"body":"x","created_at":"2026-07-01T00:00:00Z"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[{"name":"feat"}]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	projects := t.TempDir()
	root := writeFakeGithubRepo(t, "freaxnx01", "bridge")
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_GITHUB_API", srv.URL)
	t.Setenv("GH_TOKEN", "tok")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", projects)
	setDispatchFlags(t, false, false)
	pinGuardedSchedule(t)

	// An interactive turn worth 750 USD: 10M opus output tokens.
	line := `{"type":"assistant","timestamp":"` + time.Now().UTC().Add(-time.Minute).Format(time.RFC3339) +
		`","message":{"model":"claude-opus-4-7","usage":{"input_tokens":0,"output_tokens":10000000,` +
		`"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	if err := os.MkdirAll(filepath.Join(projects, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "proj", "a.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	if strings.Contains(out.String(), "budget-exhausted") {
		t.Errorf("host transcripts must not exhaust the budget:\n%s", out.String())
	}
	if labelCalls != 1 {
		t.Errorf("want #41 dispatched, got %d label calls:\n%s", labelCalls, out.String())
	}
}
