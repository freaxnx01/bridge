package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/dispatchrun"
)

var apiNow = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

// dispatchHandler records the `since` it was asked for, which is the only way
// to check that ?days= reaches the journal reader at all.
func dispatchHandler(recs []dispatch.JournalRecord, since *time.Time) *DispatchHandler {
	return &DispatchHandler{
		Ticks: func(s time.Time) ([]dispatch.JournalRecord, error) {
			if since != nil {
				*since = s
			}
			return recs, nil
		},
		Now: func() time.Time { return apiNow },
	}
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestDispatchHistory_DefaultDays_Seven(t *testing.T) {
	var since time.Time

	if code := get(t, dispatchHandler(nil, &since), "/api/dispatch/history").Code; code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}

	if want := apiNow.AddDate(0, 0, -7); !since.Equal(want) {
		t.Errorf("since = %v, want %v", since, want)
	}
}

func TestDispatchHistory_Days_IsHonoured(t *testing.T) {
	var since time.Time

	get(t, dispatchHandler(nil, &since), "/api/dispatch/history?days=30")

	if want := apiNow.AddDate(0, 0, -30); !since.Equal(want) {
		t.Errorf("since = %v, want %v", since, want)
	}
}

func TestDispatchHistory_NoTicks_EmptyArrays(t *testing.T) {
	rec := get(t, dispatchHandler(nil, nil), "/api/dispatch/history")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"summary":[],"ticks":[],"scopeHidden":0}` {
		t.Errorf("body = %s", got)
	}
}

func TestDispatchHistory_BadDays_400(t *testing.T) {
	for _, days := range []string{"0", "31", "x", "-1"} {
		t.Run(days, func(t *testing.T) {
			rec := get(t, dispatchHandler(nil, nil), "/api/dispatch/history?days="+days)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d", rec.Code)
			}
		})
	}
}

func TestDispatchHistory_ReaderFails_502(t *testing.T) {
	h := &DispatchHandler{
		Ticks: func(time.Time) ([]dispatch.JournalRecord, error) { return nil, errReadJournal },
		Now:   func() time.Time { return apiNow },
	}

	if code := get(t, h, "/api/dispatch/history").Code; code != http.StatusBadGateway {
		t.Errorf("status = %d", code)
	}
}

func TestDispatchHistory_Summary_IsServed(t *testing.T) {
	at := apiNow.Add(-time.Hour)
	recs := []dispatch.JournalRecord{{
		V: dispatch.JournalVersion, At: at, Trigger: dispatch.TriggerTimer, Mode: dispatch.ModeDryRun,
		Outcome: dispatch.OutcomeDecided,
		Decisions: []dispatch.JournalDecision{
			{Repo: "bridge", Issue: 41, Title: "t", Decision: dispatch.DecisionSkipped, Reason: "global cap 3/3"},
		},
	}}

	rec := get(t, dispatchHandler(recs, nil), "/api/dispatch/history?days=1")

	var got dispatchrun.History
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Summary) != 1 || got.Summary[0].Issue != 41 || got.Summary[0].TopReason != "global cap 3/3" {
		t.Errorf("summary = %+v", got.Summary)
	}
	if len(got.Ticks) != 1 || !got.Ticks[0].At.Equal(at) {
		t.Errorf("ticks = %+v", got.Ticks)
	}
}

func TestDispatchTick_Found_200(t *testing.T) {
	at := apiNow.Add(-2 * time.Hour)
	recs := []dispatch.JournalRecord{
		{V: 1, At: at.Add(-time.Hour), Trigger: dispatch.TriggerTimer},
		{V: 1, At: at, Trigger: dispatch.TriggerTimer, Outcome: dispatch.OutcomeDecided},
	}

	rec := get(t, dispatchHandler(recs, nil), "/api/dispatch/ticks/"+url.PathEscape(at.Format(time.RFC3339)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got dispatch.JournalRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.At.Equal(at) || got.Outcome != dispatch.OutcomeDecided {
		t.Errorf("got %+v", got)
	}
}

func TestDispatchTick_Unknown_404(t *testing.T) {
	at := apiNow.Add(-2 * time.Hour)

	rec := get(t, dispatchHandler(nil, nil), "/api/dispatch/ticks/"+url.PathEscape(at.Format(time.RFC3339)))

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestDispatchTick_BadTimestamp_400(t *testing.T) {
	rec := get(t, dispatchHandler(nil, nil), "/api/dispatch/ticks/yesterday")

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestDispatch_UnknownPath_404(t *testing.T) {
	if code := get(t, dispatchHandler(nil, nil), "/api/dispatch/nope").Code; code != http.StatusNotFound {
		t.Errorf("status = %d", code)
	}
}

func TestDispatch_Post_405(t *testing.T) {
	rec := httptest.NewRecorder()
	dispatchHandler(nil, nil).ServeHTTP(rec,
		httptest.NewRequest(http.MethodPost, "/api/dispatch/history", nil))

	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", rec.Code)
	}
	if rec.Header().Get("Allow") != http.MethodGet {
		t.Errorf("Allow = %q", rec.Header().Get("Allow"))
	}
}

var errReadJournal = errors.New("read journal dir: permission denied")

// getJSON does the request and decodes the body into out, failing the test on
// anything but 200.
func getJSON(t *testing.T, h http.Handler, path string, out any) {
	t.Helper()
	rec := get(t, h, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, body %s", path, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// scopeRecords is one timer tick that looked at an in-scope repo once and an
// out-of-scope one twice.
func scopeRecords(at time.Time) []dispatch.JournalRecord {
	return []dispatch.JournalRecord{{
		At: at, Trigger: dispatch.TriggerTimer, Outcome: "decided",
		Repos: []string{"freaxnx01/bridge", "freaxnx01/game"},
		Decisions: []dispatch.JournalDecision{
			{Owner: "freaxnx01", Repo: "bridge", Issue: 1, Decision: "would_dispatch"},
			{Owner: "freaxnx01", Repo: "game", Issue: 2, Decision: "skipped"},
			{Owner: "freaxnx01", Repo: "game", Issue: 3, Decision: "skipped"},
		},
	}}
}

func scopeHandler(at time.Time, resolve func() func(owner, name string) bool) *DispatchHandler {
	recs := scopeRecords(at)
	return &DispatchHandler{
		Ticks: func(time.Time) ([]dispatch.JournalRecord, error) { return recs, nil },
		Now:   func() time.Time { return at.Add(time.Hour) },
		Scope: resolve,
	}
}

// bridgeOnly resolves to the scope that hides every repo but bridge.
func bridgeOnly() func(owner, name string) bool {
	return func(_, name string) bool { return name == "bridge" }
}

func TestDispatchHistory_OutOfScope_FilteredAndCounted(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	h := scopeHandler(at, bridgeOnly)
	var got struct {
		Summary     []dispatchrun.IssueSummary `json:"summary"`
		Ticks       []dispatchrun.TickHeader   `json:"ticks"`
		ScopeHidden int                        `json:"scopeHidden"`
	}

	getJSON(t, h, "/api/dispatch/history", &got)

	if len(got.Summary) != 1 || got.ScopeHidden != 2 {
		t.Fatalf("summary = %+v, scopeHidden = %d; want 1 row and 2", got.Summary, got.ScopeHidden)
	}
	if len(got.Ticks) != 1 || len(got.Ticks[0].Candidates) != 1 {
		t.Errorf("tick candidates = %+v, want the in-scope one alone", got.Ticks)
	}

	getJSON(t, h, "/api/dispatch/history?scope=all", &got)

	if len(got.Summary) != 3 || got.ScopeHidden != 2 {
		t.Fatalf("scope=all: summary = %d rows, scopeHidden = %d; want 3 and 2", len(got.Summary), got.ScopeHidden)
	}
}

func TestDispatchTick_OutOfScope_DecisionsFiltered(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	h := scopeHandler(at, bridgeOnly)
	path := "/api/dispatch/ticks/" + url.PathEscape(at.Format(time.RFC3339))
	var got struct {
		Decisions   []dispatch.JournalDecision `json:"decisions"`
		ScopeHidden int                        `json:"scopeHidden"`
	}

	getJSON(t, h, path, &got)

	if len(got.Decisions) != 1 || got.Decisions[0].Repo != "bridge" || got.ScopeHidden != 2 {
		t.Fatalf("decisions = %+v, scopeHidden = %d", got.Decisions, got.ScopeHidden)
	}

	getJSON(t, h, path+"?scope=all", &got)

	if len(got.Decisions) != 3 || got.ScopeHidden != 2 {
		t.Fatalf("scope=all: decisions = %d, scopeHidden = %d; want 3 and 2", len(got.Decisions), got.ScopeHidden)
	}
}

// The record's own repo list names every repo the tick scanned, so it has to
// be scoped like the decisions are — otherwise the response suppresses a
// hidden repo's decisions while still printing its name.
func TestDispatchTick_OutOfScope_RepoListFiltered(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	h := scopeHandler(at, bridgeOnly)
	path := "/api/dispatch/ticks/" + url.PathEscape(at.Format(time.RFC3339))
	var got struct {
		Repos []string `json:"repos"`
	}

	getJSON(t, h, path, &got)

	if !slices.Equal(got.Repos, []string{"freaxnx01/bridge"}) {
		t.Fatalf("repos = %v, want the in-scope one alone", got.Repos)
	}

	getJSON(t, h, path+"?scope=all", &got)

	if len(got.Repos) != 2 {
		t.Errorf("scope=all: repos = %v, want both", got.Repos)
	}
}

// One scope resolution per request, not one per decision: a month of journal
// holds a few thousand of them, and resolving means reading the scope file.
func TestDispatchHistory_ResolvesTheScopeOncePerRequest(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	resolved := 0
	h := scopeHandler(at, func() func(owner, name string) bool {
		resolved++
		return bridgeOnly()
	})

	get(t, h, "/api/dispatch/history")

	if resolved != 1 {
		t.Fatalf("scope resolved %d times for one request, want 1", resolved)
	}
}

func TestDispatchHistory_NilScope_Unfiltered(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	var got struct {
		Summary     []dispatchrun.IssueSummary `json:"summary"`
		ScopeHidden int                        `json:"scopeHidden"`
	}

	getJSON(t, scopeHandler(at, nil), "/api/dispatch/history", &got)

	if len(got.Summary) != 3 || got.ScopeHidden != 0 {
		t.Fatalf("summary = %d rows, scopeHidden = %d; want 3 and 0", len(got.Summary), got.ScopeHidden)
	}
}

// The handler must never write through to the slice the journal reader
// returned: the next request reads the same records.
func TestDispatchHistory_Scoping_LeavesTheRecordsIntact(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	recs := scopeRecords(at)
	h := &DispatchHandler{
		Ticks: func(time.Time) ([]dispatch.JournalRecord, error) { return recs, nil },
		Now:   func() time.Time { return at.Add(time.Hour) },
		Scope: bridgeOnly,
	}

	get(t, h, "/api/dispatch/history")

	if len(recs[0].Decisions) != 3 {
		t.Fatalf("decisions = %d, want the 3 the reader returned", len(recs[0].Decisions))
	}
}
