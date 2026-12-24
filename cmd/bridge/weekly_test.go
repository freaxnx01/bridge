package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/quota"
)

// weeklyEnv points a tick at a temp config carrying capJSON as
// budget.weekly_cap, a temp credentials file and a fake usage endpoint
// answering usedPercent. It returns the endpoint's call counter so a test can
// assert the gate did or did not reach the network.
func weeklyEnv(t *testing.T, capJSON string, usedPercent float64) *atomic.Int32 {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_CLAUDE_PROJECTS", filepath.Join(t.TempDir(), "absent"))
	t.Cleanup(func() { dispatchAuto, dispatchRetryOnly = false, false })
	writeDispatchConfig(t, fmt.Sprintf(`{"budget":{"weekly_cap":%s}}`, capJSON))

	creds := filepath.Join(t.TempDir(), ".credentials.json")
	body := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"tok-secret","expiresAt":%d}}`,
		time.Now().Add(time.Hour).UnixMilli())
	if err := os.WriteFile(creds, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIDGE_CLAUDE_CREDENTIALS", creds)

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprintf(w, `{"seven_day":{"utilization":%v,"resets_at":"2026-12-24T08:00:00Z"}}`, usedPercent)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("BRIDGE_ANTHROPIC_API", srv.URL)
	return &calls
}

// weeklyCfg is the loaded config a readWeekly test decides from.
func weeklyCfg(t *testing.T, weeklyCap float64) dispatch.Config {
	t.Helper()
	cfg := dispatch.DefaultConfig()
	cfg.Budget.WeeklyCap = weeklyCap
	return cfg
}

func TestReadWeekly_CapUnset_DoesNotFetch(t *testing.T) {
	fetch := func(context.Context) (quota.Weekly, error) {
		t.Error("the gate is off — no credential read and no call")
		return quota.Weekly{}, nil
	}

	got, err := readWeekly(context.Background(), weeklyCfg(t, 0), fetch)
	if err != nil {
		t.Fatalf("an unset cap is not an error: %v", err)
	}
	if (got != dispatch.WeeklyReading{}) {
		t.Errorf("reading = %+v, want the zero reading", got)
	}
}

func TestReadWeekly_CapOutOfRange_ErrorsWithoutFetching(t *testing.T) {
	fetch := func(context.Context) (quota.Weekly, error) {
		t.Error("a cap in the wrong unit must not reach the endpoint")
		return quota.Weekly{}, nil
	}

	got, err := readWeekly(context.Background(), weeklyCfg(t, 80), fetch)
	if err == nil || err.Error() != "budget.weekly_cap 80 is outside 0-1" {
		t.Fatalf("err = %v", err)
	}
	if got.Known {
		t.Error("Known = true for an unusable cap")
	}
}

func TestReadWeekly_FetchFails_IsNotKnown(t *testing.T) {
	fetch := func(context.Context) (quota.Weekly, error) {
		return quota.Weekly{}, quota.ErrTokenExpired
	}

	got, err := readWeekly(context.Background(), weeklyCfg(t, 0.80), fetch)
	if !errors.Is(err, quota.ErrTokenExpired) {
		t.Fatalf("err = %v, want ErrTokenExpired", err)
	}
	if got.Known {
		t.Error("Known = true on a failed read")
	}
}

func TestReadWeekly_CapSet_CarriesTheReading(t *testing.T) {
	resets := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	fetch := func(context.Context) (quota.Weekly, error) {
		return quota.Weekly{UsedPercent: 20.5, ResetsAt: resets}, nil
	}

	got, err := readWeekly(context.Background(), weeklyCfg(t, 0.80), fetch)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Known || got.UsedPercent != 20.5 || !got.ResetsAt.Equal(resets) {
		t.Errorf("reading = %+v", got)
	}
}

func TestMemoWeekly_WithinTTL_FetchesOnce(t *testing.T) {
	var calls int
	answer := func(context.Context) (quota.Weekly, error) {
		calls++
		return quota.Weekly{UsedPercent: float64(calls)}, nil
	}
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	memo := memoWeekly(answer, time.Minute, func() time.Time { return at })

	first, _ := memo(context.Background())
	at = at.Add(59 * time.Second)
	second, _ := memo(context.Background())
	if calls != 1 || first.UsedPercent != 1 || second.UsedPercent != 1 {
		t.Errorf("calls = %d, readings %v/%v", calls, first.UsedPercent, second.UsedPercent)
	}

	at = at.Add(time.Second) // exactly ttl since the first fetch
	third, _ := memo(context.Background())
	if calls != 2 || third.UsedPercent != 2 {
		t.Errorf("calls = %d, third = %v", calls, third.UsedPercent)
	}
}

// A failure is cached too: an expired token stays expired for the next minute,
// and hammering the endpoint from a board refresh would not change that.
func TestMemoWeekly_FailedResult_IsCachedToo(t *testing.T) {
	var calls int
	answer := func(context.Context) (quota.Weekly, error) {
		calls++
		return quota.Weekly{}, quota.ErrTokenExpired
	}
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	memo := memoWeekly(answer, time.Minute, func() time.Time { return at })

	for range 3 {
		if _, err := memo(context.Background()); !errors.Is(err, quota.ErrTokenExpired) {
			t.Fatalf("err = %v", err)
		}
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1", calls)
	}
}

func TestRunDispatch_WeeklyExhausted_AppliesNoLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			t.Errorf("the week is spent — nothing may be written: %s %s", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case "/repos/freaxnx01/bridge/issues":
			w.Write([]byte(`[{"number":41,"title":"eligible issue","body":"a real description\n## Implementation Plan\n- step","html_url":"u41","labels":[{"name":"feat"}],"updated_at":"2026-07-01T00:00:00Z","created_at":"2026-06-01T00:00:00Z"}]`))
		case "/repos/freaxnx01/bridge/issues/41":
			w.Write([]byte(`{"number":41,"title":"eligible issue","body":"b","labels":[{"name":"feat"}]}`))
		case "/repos/freaxnx01/bridge/milestones", "/repos/freaxnx01/bridge/pulls",
			"/repos/freaxnx01/bridge/issues/41/comments":
			w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	calls := weeklyEnv(t, "0.80", 83)
	pointAtFakeGithub(t, srv)
	setDispatchFlags(t, false, false)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("runDispatch: %v", err)
	}

	if calls.Load() == 0 {
		t.Error("an armed gate must read the usage endpoint")
	}
	if !strings.Contains(out.String(), "SKIP (weekly-exhausted 83.0%/80.0%)") {
		t.Errorf("output = %q", out.String())
	}
	rec := onlyRecord(t)
	if rec.Gates == nil || rec.Gates.WeeklyUsedPct != 83 {
		t.Errorf("gates = %+v", rec.Gates)
	}
}

func TestRunDispatch_AutoPaused_DoesNotReadTheQuota(t *testing.T) {
	calls := weeklyEnv(t, "0.80", 20)
	if err := dispatch.WriteState(dispatchStatePath(), dispatch.State{Paused: true}); err != nil {
		t.Fatal(err)
	}
	dispatchAuto = true
	setDispatchFlags(t, false, false)

	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	if err := runDispatch(cmd, nil); err != nil {
		t.Fatalf("a paused tick returns cleanly: %v", err)
	}

	if got := calls.Load(); got != 0 {
		t.Errorf("a paused tick called the endpoint %d times", got)
	}
}

// Without the preview's own reading the board shows every candidate as
// weekly-unknown, which is indistinguishable from a real block.
func TestNewPreviewTick_WeeklyBelowCap_Dispatches(t *testing.T) {
	weeklyEnv(t, "0.80", 20)
	repos := []dispatch.RepoInput{{
		Forge: "github", Owner: "freaxnx01", Name: "bridge",
		Issues: []forge.Issue{{
			Number: 41, Title: "eligible issue",
			Body:    "a real description\n## Implementation Plan\n- step",
			Labels:  []string{"feat"},
			Created: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		}},
	}}

	tick, err := newPreviewTick(fetchWeeklyQuota, envOnlyLookup)(context.Background(), repos)
	if err != nil {
		t.Fatalf("newPreviewTick: %v", err)
	}

	if !tick.Gates.WeeklyKnown {
		t.Errorf("gates = %+v", tick.Gates)
	}
	if len(tick.Decisions) != 1 || !tick.Decisions[0].Dispatch {
		t.Errorf("decisions = %+v", tick.Decisions)
	}
}

func TestWeeklyStatusLine_States(t *testing.T) {
	resets := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	read := func(p float64, at time.Time) dispatch.WeeklyReading {
		return dispatch.WeeklyReading{UsedPercent: p, ResetsAt: at, Known: true}
	}
	for _, tc := range []struct {
		name  string
		state dispatch.WeeklyState
		err   error
		want  string
	}{
		{
			name: "gate off",
			want: "weekly quota: gate off (budget.weekly_cap not set)",
		},
		{
			name:  "below the cap",
			state: dispatch.NewWeeklyState(0.80, read(20, resets)),
			want:  "weekly quota: used 20.0% of 80.0% cap, resets 2026-12-24T08:00:00Z",
		},
		{
			name:  "at the cap",
			state: dispatch.NewWeeklyState(0.80, read(83, resets)),
			want:  "weekly quota: used 83.0% of 80.0% cap, resets 2026-12-24T08:00:00Z (dispatch blocked)",
		},
		{
			name:  "no reset named",
			state: dispatch.NewWeeklyState(0.80, read(0, time.Time{})),
			want:  "weekly quota: used 0.0% of 80.0% cap",
		},
		{
			name:  "unreadable",
			state: dispatch.NewWeeklyState(0.80, dispatch.WeeklyReading{}),
			err:   quota.ErrTokenExpired,
			want:  "weekly quota: unreadable (OAuth token for Claude expired), dispatch blocked",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := weeklyStatusLine(tc.state, tc.err); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestRunDispatchStatus_WeeklyOff_MakesNoCall(t *testing.T) {
	calls := weeklyEnv(t, "0", 20)
	setDispatchFlags(t, false, false)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatalf("runDispatchStatus: %v", err)
	}

	if !strings.Contains(out.String(), "weekly quota: gate off (budget.weekly_cap not set)") {
		t.Errorf("output = %q", out.String())
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("the gate is off, yet the endpoint was called %d times", got)
	}
}

func TestRunDispatchStatusJSON_Weekly_CarriesFields(t *testing.T) {
	weeklyEnv(t, "0.80", 83)
	setDispatchFlags(t, true, false)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatalf("runDispatchStatus: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", out.String(), err)
	}
	if got["weekly_gate_active"] != true || got["weekly_known"] != true {
		t.Errorf("gate fields = %v/%v", got["weekly_gate_active"], got["weekly_known"])
	}
	if got["weekly_used_percent"] != 83.0 {
		t.Errorf("weekly_used_percent = %v", got["weekly_used_percent"])
	}
	capPct, _ := got["weekly_cap_percent"].(float64)
	if math.Abs(capPct-80) > 1e-9 {
		t.Errorf("weekly_cap_percent = %v", got["weekly_cap_percent"])
	}
	if got["weekly_resets_at"] != "2026-12-24T08:00:00Z" {
		t.Errorf("weekly_resets_at = %v", got["weekly_resets_at"])
	}
	if _, ok := got["weekly_error"]; ok {
		t.Errorf("weekly_error present on a good reading: %v", got["weekly_error"])
	}
}

func TestRunDispatchStatusJSON_WeeklyUnreadable_NamesTheCause(t *testing.T) {
	weeklyEnv(t, "0.80", 20)
	t.Setenv("BRIDGE_CLAUDE_CREDENTIALS", filepath.Join(t.TempDir(), "absent.json"))
	setDispatchFlags(t, true, false)

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runDispatchStatus(cmd, nil); err != nil {
		t.Fatalf("an unreadable quota is reported, not returned: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", out.String(), err)
	}
	if got["weekly_known"] != false {
		t.Errorf("weekly_known = %v", got["weekly_known"])
	}
	cause, _ := got["weekly_error"].(string)
	if !strings.Contains(cause, "no Claude OAuth credentials") {
		t.Errorf("weekly_error = %q", cause)
	}
}
