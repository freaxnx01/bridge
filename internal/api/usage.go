package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/usage"
)

// How much detail the breakdowns keep before folding the tail away.
const (
	topSessions = 10
	topProjects = 10
)

// defaultUsageTTL is how long a built report is served again unchanged. The
// first scan after a restart walks hundreds of megabytes, so a page reload must
// not pay for it twice.
const defaultUsageTTL = 60 * time.Second

// basisAPIEquivalent names what every figure in the response is: what the same
// turns would have cost through the API. The subscription's own weekly
// weighting is not published, so nothing here is the operator's quota.
const basisAPIEquivalent = "api-equivalent"

// autopilotCacheDir is where agent-workflow clones a repo for a headless
// enrich session, relative to the home directory.
var autopilotCacheDir = []string{".cache", "agent-workflow", "autopilot"}

// UsageSources are the three reads behind the weekly view, injected so the
// handler stays testable without a filesystem.
type UsageSources struct {
	Entries func(ctx context.Context, since time.Time) ([]usage.Entry, error)
	Runs    func() ([]usage.Run, error)
	Config  func() (dispatch.Config, error)
}

// UsageHandler serves GET /api/usage/weekly: this host's subscription usage for
// the current and previous weekly window. Read-only, and guarded like
// /api/dispatch/history — the payload names this host's projects and
// worktrees. See registerUsageRoutes.
type UsageHandler struct {
	Sources UsageSources
	Host    string
	Home    string
	Now     func() time.Time // nil means time.Now
	TTL     time.Duration    // 0 means defaultUsageTTL

	mu       sync.Mutex
	cached   []byte
	cachedAt time.Time
}

// weeklyUsageResponse is the whole payload. The flags are not decoration: the
// page must never present these figures as the subscription's quota, and it
// cannot see the other machines that share the subscription.
type weeklyUsageResponse struct {
	Host            string       `json:"host"`
	ThisHostOnly    bool         `json:"thisHostOnly"`
	Basis           string       `json:"basis"`
	ResetConfigured bool         `json:"resetConfigured"`
	Warnings        []string     `json:"warnings"`
	GeneratedAt     time.Time    `json:"generatedAt"`
	Current         usage.Report `json:"current"`
	Previous        usage.Report `json:"previous"`
}

func (h *UsageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !allowGet(w, r) {
		return
	}
	body, status, msg := h.payload(r.Context())
	if status != http.StatusOK {
		writeError(w, status, msg)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body) // best-effort; a client disconnect is benign
}

// payload serves the memoized response, rebuilding it when it has aged out.
func (h *UsageHandler) payload(ctx context.Context) ([]byte, int, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if h.cached != nil && now.Sub(h.cachedAt) < h.ttl() {
		return h.cached, http.StatusOK, ""
	}
	resp, status, msg := h.build(ctx, now)
	if status != http.StatusOK {
		return nil, status, msg
	}
	body, err := json.Marshal(resp)
	if err != nil {
		slog.Error("weekly usage marshal failed", "error", err)
		return nil, http.StatusInternalServerError, "cannot encode the usage report"
	}
	h.cached, h.cachedAt = body, now
	return body, http.StatusOK, ""
}

// build reads the sources and prices both windows.
func (h *UsageHandler) build(ctx context.Context, now time.Time) (weeklyUsageResponse, int, string) {
	cfg, err := h.Sources.Config()
	if err != nil {
		slog.Error("weekly usage config read failed", "error", err)
		return weeklyUsageResponse{}, http.StatusBadGateway, "cannot read the dispatch config"
	}
	windows := resolveWindows(cfg.Usage.WeeklyReset, now)

	entries, err := h.Sources.Entries(ctx, windows.previousFrom)
	if err != nil {
		slog.Error("weekly usage transcript scan failed", "error", err)
		return weeklyUsageResponse{}, http.StatusBadGateway, "cannot read the transcripts"
	}
	runs, err := h.Sources.Runs()
	if err != nil {
		slog.Error("weekly usage ledger read failed", "error", err)
		return weeklyUsageResponse{}, http.StatusBadGateway, "cannot read the usage ledger"
	}

	pricing := usage.DefaultPricing().Merge(cfg.Budget.Pricing)
	opts := h.options(cfg, windows.loc, now)
	previous := buildWindow(entries, runs, pricing, opts, windows.previousFrom, windows.previousTo)
	current := buildWindow(entries, runs, pricing, opts, windows.currentFrom, windows.currentTo)
	// Only the current window has a pace worth extrapolating; the previous one
	// is closed.
	if windows.configured {
		current.Projection = usage.Project(current, previous.TotalUSD, cfg.Usage.WeeklyBudgetUSD, now)
	}

	return weeklyUsageResponse{
		Host:            h.Host,
		ThisHostOnly:    true,
		Basis:           basisAPIEquivalent,
		ResetConfigured: windows.configured,
		Warnings:        windows.warnings,
		GeneratedAt:     now,
		Current:         current,
		Previous:        previous,
	}, http.StatusOK, ""
}

func (h *UsageHandler) options(cfg dispatch.Config, loc *time.Location, now time.Time) usage.Options {
	return usage.Options{
		Now: now,
		Loc: loc,
		Classifier: usage.Classifier{
			Home:          h.Home,
			AutopilotRoot: filepath.Join(append([]string{h.Home}, autopilotCacheDir...)...),
		},
		ContextThreshold: cfg.Usage.ContextThresholdTokens,
		TopSessions:      topSessions,
		TopProjects:      topProjects,
	}
}

func buildWindow(entries []usage.Entry, runs []usage.Run, p usage.Pricing, o usage.Options, from, to time.Time) usage.Report {
	o.From, o.To = from, to
	return usage.BuildReport(entries, runs, p, o)
}

// windows is the pair of windows the response reports on, plus how they were
// derived.
type windows struct {
	currentFrom, currentTo   time.Time
	previousFrom, previousTo time.Time
	loc                      *time.Location
	configured               bool
	warnings                 []string
}

// resolveWindows anchors both windows on the configured reset. An unset or
// unparseable reset falls back to rolling seven days rather than guessing a
// weekday, because a wrong guess would silently misalign every figure.
func resolveWindows(weeklyReset string, now time.Time) windows {
	w := windows{warnings: []string{}}
	if weeklyReset == "" {
		return rollingWindows(w, now)
	}
	reset, err := usage.ParseWeeklyReset(weeklyReset)
	if err != nil {
		w.warnings = append(w.warnings, err.Error())
		return rollingWindows(w, now)
	}
	w.configured = true
	w.loc = reset.Loc
	w.currentFrom, w.currentTo = reset.Window(now)
	w.previousFrom, w.previousTo = reset.Window(w.currentFrom.Add(-time.Nanosecond))
	return w
}

func rollingWindows(w windows, now time.Time) windows {
	w.loc = time.Local
	w.currentFrom, w.currentTo = usage.RollingWindow(now)
	w.previousFrom, w.previousTo = usage.RollingWindow(w.currentFrom)
	return w
}

func (h *UsageHandler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *UsageHandler) ttl() time.Duration {
	if h.TTL > 0 {
		return h.TTL
	}
	return defaultUsageTTL
}
