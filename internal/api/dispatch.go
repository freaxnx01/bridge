package api

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/dispatchrun"
)

// Bounds on ?days=: one day is the shortest useful review, and the journal's
// own retention is the longest answerable one.
const (
	minHistoryDays     = 1
	maxHistoryDays     = dispatch.JournalRetentionDays
	defaultHistoryDays = 7
)

// DispatchHandler serves the dispatcher's own history, read-only:
// GET /api/dispatch/history?days=N and GET /api/dispatch/ticks/{at}.
type DispatchHandler struct {
	Ticks func(since time.Time) ([]dispatch.JournalRecord, error)
	Now   func() time.Time // nil means time.Now
	// InScope reports whether a repo belongs to this serve instance. Nil puts
	// every repo in scope. The journal records an owner and a repo but no
	// forge, and the dispatcher is GitHub-only, so that pair is the whole key.
	InScope func(owner, name string) bool
}

// historyResponse is the history plus how many entries the scope hid, which
// the Dispatcher area shows as a revealable note rather than dropping silently:
// the dispatcher's repo set comes from dispatch.json, not from this scope, so
// it can still act on repos the cockpit hides.
type historyResponse struct {
	dispatchrun.History
	ScopeHidden int `json:"scopeHidden"`
}

// tickResponse is one journal record plus the same count, for that record.
type tickResponse struct {
	dispatch.JournalRecord
	ScopeHidden int `json:"scopeHidden"`
}

func (h *DispatchHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/dispatch/history":
		if allowGet(w, r) {
			h.history(w, r)
		}
	case strings.HasPrefix(r.URL.Path, "/api/dispatch/ticks/"):
		if allowGet(w, r) {
			h.tick(w, r, strings.TrimPrefix(r.URL.Path, "/api/dispatch/ticks/"))
		}
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (h *DispatchHandler) history(w http.ResponseWriter, r *http.Request) {
	days, ok := historyDays(r.URL.Query().Get("days"))
	if !ok {
		writeError(w, http.StatusBadRequest,
			"days must be between "+strconv.Itoa(minHistoryDays)+" and "+strconv.Itoa(maxHistoryDays))
		return
	}
	recs, err := h.read(h.now().AddDate(0, 0, -days))
	if err != nil {
		writeError(w, http.StatusBadGateway, "cannot read the dispatch journal")
		return
	}
	scoped, hidden := h.scoped(recs, revealAll(r))
	writeJSON(w, historyResponse{History: dispatchrun.Summarize(scoped), ScopeHidden: hidden})
}

func (h *DispatchHandler) tick(w http.ResponseWriter, r *http.Request, rawAt string) {
	at, err := parseTickAt(rawAt)
	if err != nil {
		writeError(w, http.StatusBadRequest, "at must be an RFC3339 timestamp")
		return
	}
	// The journal is keyed by time, so the record is at or after `at` by
	// construction; reading from `at` skips every earlier day file.
	recs, err := h.read(at)
	if err != nil {
		writeError(w, http.StatusBadGateway, "cannot read the dispatch journal")
		return
	}
	for _, rec := range recs {
		if !rec.At.Equal(at) {
			continue
		}
		// Scoped on the one record shown, so the count describes exactly the
		// decisions this response carries.
		scoped, hidden := h.scoped([]dispatch.JournalRecord{rec}, revealAll(r))
		writeJSON(w, tickResponse{JournalRecord: scoped[0], ScopeHidden: hidden})
		return
	}
	writeError(w, http.StatusNotFound, "not found")
}

// scoped drops the decisions of repos outside this instance's scope and counts
// the distinct issues it hid. The count is reported whether or not they were
// revealed, so the note stays there to toggle back with. The records the
// journal reader returned are never written through.
func (h *DispatchHandler) scoped(recs []dispatch.JournalRecord, reveal bool) ([]dispatch.JournalRecord, int) {
	if h.InScope == nil {
		return recs, 0
	}
	hidden := map[string]bool{}
	out := make([]dispatch.JournalRecord, 0, len(recs))
	for _, rec := range recs {
		kept := make([]dispatch.JournalDecision, 0, len(rec.Decisions))
		for _, d := range rec.Decisions {
			if h.InScope(d.Owner, d.Repo) {
				kept = append(kept, d)
				continue
			}
			hidden[fmt.Sprintf("%s/%s#%d", d.Owner, d.Repo, d.Issue)] = true
			if reveal {
				kept = append(kept, d)
			}
		}
		rec.Decisions = kept
		out = append(out, rec)
	}
	return out, len(hidden)
}

// revealAll reports whether ?scope=all was asked for: the Dispatcher's toggle
// showing the entries this instance's scope hides.
func revealAll(r *http.Request) bool { return r.URL.Query().Get("scope") == "all" }

// read wraps the journal reader so one place logs the real error: it names a
// filesystem path, which never belongs in a response body.
func (h *DispatchHandler) read(since time.Time) ([]dispatch.JournalRecord, error) {
	recs, err := h.Ticks(since)
	if err != nil {
		slog.Error("dispatch history read failed", "since", since, "error", err)
	}
	return recs, err
}

// historyDays parses ?days=, defaulting to a week when absent.
func historyDays(raw string) (int, bool) {
	if raw == "" {
		return defaultHistoryDays, true
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < minHistoryDays || days > maxHistoryDays {
		return 0, false
	}
	return days, true
}

// parseTickAt decodes the {at} segment. It is path-escaped by the client
// because an RFC3339 timestamp carries colons and a "+" offset.
func parseTickAt(raw string) (time.Time, error) {
	unescaped, err := url.PathUnescape(raw)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, unescaped)
}

func (h *DispatchHandler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}
