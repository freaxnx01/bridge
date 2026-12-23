package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/quota"
)

// fetchWeekly reads the live weekly usage. It is a function rather than the
// client itself so a test drives the gate without an endpoint at all.
type fetchWeekly func(ctx context.Context) (quota.Weekly, error)

// defaultAnthropicAPI is where the OAuth usage endpoint lives.
const defaultAnthropicAPI = "https://api.anthropic.com"

// claudeCredentialsPath is the file Claude Code writes its OAuth token to.
// bridge only ever reads it. The env override exists so a test never touches
// the operator's real credentials, as BRIDGE_CLAUDE_PROJECTS does for the
// transcripts.
func claudeCredentialsPath() string {
	if v := os.Getenv("BRIDGE_CLAUDE_CREDENTIALS"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", ".credentials.json")
}

// anthropicBaseURL is the usage endpoint's host, overridable for tests.
func anthropicBaseURL() string {
	if v := os.Getenv("BRIDGE_ANTHROPIC_API"); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	return defaultAnthropicAPI
}

// fetchWeeklyQuota reads the account's weekly usage from the real endpoint.
func fetchWeeklyQuota(ctx context.Context) (quota.Weekly, error) {
	return quota.Client{
		BaseURL:         anthropicBaseURL(),
		CredentialsPath: claudeCredentialsPath(),
	}.Weekly(ctx)
}

// readWeekly returns the weekly gate's reading for one tick. A cap of zero —
// the default — returns the zero reading and no error without calling fetch,
// so a host with no Claude login reads no credential and makes no call. A cap
// outside 0-1 is a unit mistake and returns an error, also without fetching:
// the gate then blocks rather than comparing percentages against a share.
//
// A failed read returns the zero reading with the error. The caller decides
// what to do with it; the gate reads the zero reading as "not known" and
// refuses everything.
func readWeekly(ctx context.Context, cfg dispatch.Config, fetch fetchWeekly) (dispatch.WeeklyReading, error) {
	weeklyCap := cfg.Budget.WeeklyCap
	if weeklyCap == 0 {
		return dispatch.WeeklyReading{}, nil
	}
	if !dispatch.ValidWeeklyCap(weeklyCap) {
		return dispatch.WeeklyReading{}, fmt.Errorf("budget.weekly_cap %v is outside 0-1", weeklyCap)
	}
	w, err := fetch(ctx)
	if err != nil {
		return dispatch.WeeklyReading{}, err
	}
	return dispatch.WeeklyReading{UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt, Known: true}, nil
}

// memoWeekly caches fetch's last result, errors included, for ttl. The board's
// refresh is operator-triggered, so without this one impatient reader turns
// into a request per click. Caching the error too keeps an expired token from
// being re-asked about sixty times a minute.
func memoWeekly(fetch fetchWeekly, ttl time.Duration, now func() time.Time) fetchWeekly {
	var (
		mu        sync.Mutex
		at        time.Time
		cached    quota.Weekly
		cachedErr error
	)
	return func(ctx context.Context) (quota.Weekly, error) {
		mu.Lock()
		defer mu.Unlock()
		if t := now(); at.IsZero() || !t.Before(at.Add(ttl)) {
			cached, cachedErr = fetch(ctx)
			at = t
		}
		return cached, cachedErr
	}
}

// weeklyErrText renders err for the JSON surface, empty for no error.
func weeklyErrText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// weeklyStatusLine renders the weekly gate for `dispatch status`. err is the
// read's failure, if any; s is the state resolved from the same read.
func weeklyStatusLine(s dispatch.WeeklyState, err error) string {
	if !s.Enabled {
		return "weekly quota: gate off (budget.weekly_cap not set)"
	}
	if s.Unknown {
		cause := "no reading"
		if err != nil {
			cause = err.Error()
		}
		return fmt.Sprintf("weekly quota: unreadable (%s), dispatch blocked", cause)
	}
	line := fmt.Sprintf("weekly quota: used %.1f%% of %.1f%% cap", s.UsedPercent, s.Cap*100)
	if !s.ResetsAt.IsZero() {
		line += ", resets " + s.ResetsAt.Format(time.RFC3339)
	}
	if s.Exhausted() {
		line += " (dispatch blocked)"
	}
	return line
}
