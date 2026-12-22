package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/usage"
)

func usageHandler(t *testing.T, cfg dispatch.Config, entries []usage.Entry, scans *int) *UsageHandler {
	t.Helper()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	return &UsageHandler{
		Host: "h", Home: "/h", Now: func() time.Time { return now },
		Sources: UsageSources{
			Entries: func(context.Context, time.Time) ([]usage.Entry, error) { *scans++; return entries, nil },
			Runs:    func() ([]usage.Run, error) { return nil, nil },
			Config:  func() (dispatch.Config, error) { return cfg, nil },
		},
	}
}

func getWeekly(h *UsageHandler) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage/weekly", nil))
	return rec
}

func TestUsageHandler_FreshInstall_ZeroTotalsEmptyArrays(t *testing.T) {
	scans := 0
	rec := getWeekly(usageHandler(t, dispatch.DefaultConfig(), nil, &scans))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{`"thisHostOnly":true`, `"basis":"api-equivalent"`, `"resetConfigured":false`, `"warnings":[]`, `"bySource":[]`, `"totalUsd":0`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}

func TestUsageHandler_ConfiguredReset_WindowsAndProjection(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	cfg.Usage.WeeklyReset = "Sun 18:00 UTC"
	scans := 0
	rec := getWeekly(usageHandler(t, cfg, nil, &scans))
	var got struct {
		ResetConfigured bool
		Current         struct {
			From, To   time.Time
			Projection *usage.Projection
		}
		Previous struct {
			From       time.Time
			Projection *usage.Projection
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.ResetConfigured || !got.Current.From.Equal(time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)) ||
		!got.Previous.From.Equal(time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("windows %+v", got)
	}
	if got.Current.Projection == nil || got.Previous.Projection != nil {
		t.Fatalf("projection current=%v previous=%v", got.Current.Projection, got.Previous.Projection)
	}
}

func TestUsageHandler_InvalidReset_RollingWithWarning(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	cfg.Usage.WeeklyReset = "Someday"
	scans := 0
	rec := getWeekly(usageHandler(t, cfg, nil, &scans))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"resetConfigured":false`) ||
		!strings.Contains(rec.Body.String(), "weekly_reset") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestUsageHandler_SecondCallWithinTTL_NoRescan(t *testing.T) {
	scans := 0
	h := usageHandler(t, dispatch.DefaultConfig(), nil, &scans)
	for range 2 {
		getWeekly(h)
	}
	if scans != 1 {
		t.Fatalf("scans = %d, want 1", scans)
	}
}

func TestUsageHandler_Post_405(t *testing.T) {
	scans := 0
	rec := httptest.NewRecorder()
	usageHandler(t, dispatch.DefaultConfig(), nil, &scans).
		ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/usage/weekly", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestUsageHandler_ScanError_502(t *testing.T) {
	scans := 0
	h := usageHandler(t, dispatch.DefaultConfig(), nil, &scans)
	h.Sources.Entries = func(context.Context, time.Time) ([]usage.Entry, error) { return nil, errors.New("boom") }
	rec := getWeekly(h)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// The scan must reach back to the start of the previous window: it is reported
// alongside the current one.
func TestUsageHandler_Scan_StartsAtThePreviousWindow(t *testing.T) {
	cfg := dispatch.DefaultConfig()
	cfg.Usage.WeeklyReset = "Sun 18:00 UTC"
	var since time.Time
	h := usageHandler(t, cfg, nil, new(int))
	h.Sources.Entries = func(_ context.Context, s time.Time) ([]usage.Entry, error) { since = s; return nil, nil }
	getWeekly(h)
	if !since.Equal(time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("since = %v", since)
	}
}

func TestUsageHandler_ConfigError_502(t *testing.T) {
	scans := 0
	h := usageHandler(t, dispatch.DefaultConfig(), nil, &scans)
	h.Sources.Config = func() (dispatch.Config, error) { return dispatch.Config{}, errors.New("broken json") }
	rec := getWeekly(h)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
