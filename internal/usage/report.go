package usage

import (
	"sort"
	"time"
)

// otherKey collects everything below the top-N cut of a breakdown, so the
// shares still add up to the whole.
const otherKey = "other"

// Token classes, as the report names them. They are the four terms of a Rate.
const (
	classInput      = "input"
	classOutput     = "output"
	classCacheRead  = "cache_read"
	classCacheWrite = "cache_write"
)

// agentMain and agentSubagent split a session's turns by who ran them.
const (
	agentMain     = "main"
	agentSubagent = "subagent"
)

// dayFormat is the calendar-date key of a day row, in the reset's location.
const dayFormat = "2006-01-02"

// minElapsedForProjection is how much of a window must have passed before a
// pace is worth extrapolating. One busy first hour would otherwise project an
// absurd total.
const minElapsedForProjection = 6 * time.Hour

// Slice is one row of a breakdown: what it is, what it cost, and what fraction
// of its breakdown's total that is.
type Slice struct {
	Key   string  `json:"key"`
	USD   float64 `json:"usd"`
	Share float64 `json:"share"`
}

// Day is one calendar day of the window in the reset's location.
type Day struct {
	Date     string             `json:"date"`
	USD      float64            `json:"usd"`
	BySource map[string]float64 `json:"bySource"`
}

// ContextStats counts the turns that carried a large context, which is what
// made the one-off analysis worth turning into a view.
type ContextStats struct {
	Threshold  int     `json:"threshold"`
	Turns      int     `json:"turns"`
	HeavyTurns int     `json:"heavyTurns"`
	HeavyUSD   float64 `json:"heavyUsd"`
}

// SessionRow is one session's roll-up, subagent turns included.
type SessionRow struct {
	ID          string    `json:"id"`
	Project     string    `json:"project"`
	Worktree    string    `json:"worktree"`
	Source      string    `json:"source"`
	Start       time.Time `json:"start"`
	USD         float64   `json:"usd"`
	Turns       int       `json:"turns"`
	SubagentUSD float64   `json:"subagentUsd"`
	PeakContext int       `json:"peakContext"`
}

// Projection extrapolates the current window's pace to the reset. Every figure
// is API-equivalent cost, never the subscription's own quota.
type Projection struct {
	ElapsedHours    float64    `json:"elapsedHours"`
	RemainingHours  float64    `json:"remainingHours"`
	PaceUSDPerDay   float64    `json:"paceUsdPerDay"`
	ProjectedUSD    float64    `json:"projectedUsd"`
	PreviousUSD     float64    `json:"previousUsd"`
	BudgetUSD       float64    `json:"budgetUsd,omitempty"`
	ReachesBudgetAt *time.Time `json:"reachesBudgetAt"`
	Warning         bool       `json:"warning"`
}

// Report is one weekly window, broken down every way the Stats area shows.
//
// Pipeline runs carry only a dispatch-time estimate, with no model, agent or
// token detail, so they count towards the total, the source split, the project
// split and the days, and are absent from the rest.
type Report struct {
	From         time.Time    `json:"from"`
	To           time.Time    `json:"to"`
	TotalUSD     float64      `json:"totalUsd"`
	BySource     []Slice      `json:"bySource"`
	ByProject    []Slice      `json:"byProject"`
	ByModel      []Slice      `json:"byModel"`
	ByAgent      []Slice      `json:"byAgent"`
	ByTokenClass []Slice      `json:"byTokenClass"`
	Context      ContextStats `json:"context"`
	Days         []Day        `json:"days"`
	TopSessions  []SessionRow `json:"topSessions"`
	Projection   *Projection  `json:"projection"`
}

// Options are everything BuildReport needs besides the data itself.
type Options struct {
	From, To         time.Time
	Now              time.Time
	Loc              *time.Location
	Classifier       Classifier
	ContextThreshold int
	TopSessions      int
	TopProjects      int
}

// BuildReport prices one window. It is pure: no clock, no filesystem.
func BuildReport(entries []Entry, runs []Run, p Pricing, o Options) Report {
	acc := newAccumulator(o)
	for _, e := range entries {
		if inWindow(e.At, o.From, o.To) {
			acc.addEntry(e, p)
		}
	}
	for _, r := range runs {
		if inWindow(r.At, o.From, o.To) {
			acc.addRun(r)
		}
	}
	return acc.report()
}

// inWindow is the half-open [from, to) test every total in this package uses.
func inWindow(at, from, to time.Time) bool {
	return !at.Before(from) && at.Before(to)
}

// accumulator collects one window's figures in a single pass.
type accumulator struct {
	opts Options

	grandUSD      float64
	transcriptUSD float64

	bySource     map[string]float64
	byProject    map[string]float64
	byModel      map[string]float64
	byAgent      map[string]float64
	byTokenClass map[string]float64
	byDay        map[string]*Day
	bySession    map[string]*SessionRow

	context ContextStats
}

func newAccumulator(o Options) *accumulator {
	// Every day key is formatted in this location, so a zero-value Options must
	// fall back rather than panic on the nil dereference.
	if o.Loc == nil {
		o.Loc = time.UTC
	}
	return &accumulator{
		opts:         o,
		bySource:     map[string]float64{},
		byProject:    map[string]float64{},
		byModel:      map[string]float64{},
		byAgent:      map[string]float64{},
		byTokenClass: map[string]float64{},
		byDay:        map[string]*Day{},
		bySession:    map[string]*SessionRow{},
		context:      ContextStats{Threshold: o.ContextThreshold},
	}
}

// addEntry books one transcript turn into every breakdown.
func (a *accumulator) addEntry(e Entry, p Pricing) {
	cost := p.CostOf(e.Model, e.Tokens)
	source := a.opts.Classifier.Source(e)
	a.grandUSD += cost
	a.transcriptUSD += cost
	a.bySource[source] += cost
	a.byProject[a.opts.Classifier.Project(e)] += cost
	a.byModel[e.Model] += cost
	a.byAgent[agentOf(e)] += cost
	a.addTokenClasses(e, p)
	a.addDay(e.At, source, cost)
	a.addContext(e, cost)
	a.addSession(e, source, cost)
}

// addRun books one dispatched pipeline run. Its only local trace is the
// ledger's estimate, so it has no model, agent or token detail.
func (a *accumulator) addRun(r Run) {
	a.grandUSD += r.EstUSD
	a.bySource[SourcePipeline] += r.EstUSD
	a.byProject[SourcePipeline+"/"+r.Repo] += r.EstUSD
	a.addDay(r.At, SourcePipeline, r.EstUSD)
}

// addTokenClasses splits a turn's cost over the four token classes, which is
// what shows that cache reads, not output, dominate a context-heavy week.
func (a *accumulator) addTokenClasses(e Entry, p Pricing) {
	rate := p.RateFor(e.Model)
	const perMillion = 1e6
	a.byTokenClass[classInput] += float64(e.Tokens.Input) * rate.Input / perMillion
	a.byTokenClass[classOutput] += float64(e.Tokens.Output) * rate.Output / perMillion
	a.byTokenClass[classCacheRead] += float64(e.Tokens.CacheRead) * rate.CacheRead / perMillion
	a.byTokenClass[classCacheWrite] += float64(e.Tokens.CacheWrite) * rate.CacheWrite / perMillion
}

func (a *accumulator) addDay(at time.Time, source string, cost float64) {
	key := at.In(a.opts.Loc).Format(dayFormat)
	day, ok := a.byDay[key]
	if !ok {
		day = &Day{Date: key, BySource: map[string]float64{}}
		a.byDay[key] = day
	}
	day.USD += cost
	day.BySource[source] += cost
}

func (a *accumulator) addContext(e Entry, cost float64) {
	a.context.Turns++
	if e.Context() > a.opts.ContextThreshold {
		a.context.HeavyTurns++
		a.context.HeavyUSD += cost
	}
}

// addSession rolls a turn into its session. A subagent row carries its parent's
// sessionId, so subagent cost lands on the parent session by construction; the
// row's labels come from the session's earliest turn.
func (a *accumulator) addSession(e Entry, source string, cost float64) {
	row, ok := a.bySession[e.SessionID]
	if !ok {
		row = &SessionRow{ID: e.SessionID}
		a.bySession[e.SessionID] = row
		a.labelSession(row, e, source)
	} else if e.At.Before(row.Start) {
		a.labelSession(row, e, source)
	}
	row.USD += cost
	row.Turns++
	if e.Subagent {
		row.SubagentUSD += cost
	}
	if c := e.Context(); c > row.PeakContext {
		row.PeakContext = c
	}
}

// labelSession stamps the row with the session's earliest turn: a session is
// named after where it started, not after whichever subagent ran last.
func (a *accumulator) labelSession(row *SessionRow, e Entry, source string) {
	row.Start = e.At
	row.Source = source
	row.Project = a.opts.Classifier.Project(e)
	row.Worktree = Worktree(e.Cwd)
}

func (a *accumulator) report() Report {
	return Report{
		From:         a.opts.From,
		To:           a.opts.To,
		TotalUSD:     a.grandUSD,
		BySource:     toSlices(a.bySource, a.grandUSD),
		ByProject:    foldTail(toSlices(a.byProject, a.grandUSD), a.opts.TopProjects, a.grandUSD),
		ByModel:      toSlices(a.byModel, a.transcriptUSD),
		ByAgent:      toSlices(a.byAgent, a.transcriptUSD),
		ByTokenClass: toSlices(a.byTokenClass, a.transcriptUSD),
		Context:      a.context,
		Days:         a.days(),
		TopSessions:  a.topSessions(),
	}
}

// days lists every calendar day of the window up to now, zero days included, so
// the per-day bars show a quiet day rather than closing the gap.
func (a *accumulator) days() []Day {
	last := a.opts.To
	if a.opts.Now.Before(last) {
		last = a.opts.Now
	}
	// The window is half-open, so its last instant is one tick before `last`.
	last = last.Add(-time.Nanosecond)
	if last.Before(a.opts.From) {
		last = a.opts.From
	}

	out := []Day{}
	cursor := startOfDay(a.opts.From, a.opts.Loc)
	for end := startOfDay(last, a.opts.Loc); !cursor.After(end); cursor = cursor.AddDate(0, 0, 1) {
		key := cursor.Format(dayFormat)
		if day, ok := a.byDay[key]; ok {
			out = append(out, *day)
			continue
		}
		out = append(out, Day{Date: key, BySource: map[string]float64{}})
	}
	return out
}

func (a *accumulator) topSessions() []SessionRow {
	rows := make([]SessionRow, 0, len(a.bySession))
	for _, row := range a.bySession {
		rows = append(rows, *row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].USD != rows[j].USD {
			return rows[i].USD > rows[j].USD
		}
		return rows[i].ID < rows[j].ID
	})
	if a.opts.TopSessions > 0 && len(rows) > a.opts.TopSessions {
		rows = rows[:a.opts.TopSessions]
	}
	return rows
}

// toSlices turns a breakdown map into rows sorted by cost, descending. Keys
// that cost nothing are dropped: an empty token class is noise, not a row.
func toSlices(m map[string]float64, total float64) []Slice {
	out := make([]Slice, 0, len(m))
	for key, usd := range m {
		if usd == 0 {
			continue
		}
		out = append(out, Slice{Key: key, USD: usd, Share: share(usd, total)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].USD != out[j].USD {
			return out[i].USD > out[j].USD
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// foldTail keeps the top n rows and sums the rest into one "other" row, so a
// long tail of one-off directories does not bury the projects that matter.
func foldTail(rows []Slice, n int, total float64) []Slice {
	if n <= 0 || len(rows) <= n {
		return rows
	}
	tail := 0.0
	for _, s := range rows[n:] {
		tail += s.USD
	}
	kept := rows[:n]
	if tail == 0 {
		return kept
	}
	return append(kept, Slice{Key: otherKey, USD: tail, Share: share(tail, total)})
}

func share(usd, total float64) float64 {
	if total == 0 {
		return 0
	}
	return usd / total
}

func startOfDay(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
}

func agentOf(e Entry) string {
	if e.Subagent {
		return agentSubagent
	}
	return agentMain
}

// Project extrapolates a window's pace to its reset, and compares it with the
// previous window. budgetUSD is the operator's own calibrated figure: with no
// budget set there is no line to cross and no warning, because the real weekly
// limit is not published and must never be invented.
func Project(r Report, previousUSD, budgetUSD float64, now time.Time) *Projection {
	elapsed := now.Sub(r.From)
	if elapsed < minElapsedForProjection {
		return nil
	}
	remaining := r.To.Sub(now)
	if remaining < 0 {
		remaining = 0
	}
	pace := r.TotalUSD / days(elapsed)
	p := &Projection{
		ElapsedHours:   elapsed.Hours(),
		RemainingHours: remaining.Hours(),
		PaceUSDPerDay:  pace,
		ProjectedUSD:   r.TotalUSD + pace*days(remaining),
		PreviousUSD:    previousUSD,
		BudgetUSD:      budgetUSD,
	}
	if budgetUSD > 0 {
		p.ReachesBudgetAt, p.Warning = reaches(r, budgetUSD, pace, now)
	}
	return p
}

// reaches says when the pace crosses the budget, and whether that happens
// before the reset. A pace that never gets there carries no warning.
func reaches(r Report, budgetUSD, pace float64, now time.Time) (*time.Time, bool) {
	if r.TotalUSD >= budgetUSD {
		return &now, true
	}
	if pace <= 0 {
		return nil, false
	}
	// Compare in days, before the conversion to a Duration: a near-idle window
	// puts the crossing hundreds of thousands of days out, which overflows an
	// int64 of nanoseconds and would wrap the answer into the past.
	toBudget := (budgetUSD - r.TotalUSD) / pace
	if toBudget >= days(r.To.Sub(now)) {
		return nil, false
	}
	at := now.Add(time.Duration(toBudget * float64(24*time.Hour)))
	return &at, true
}

func days(d time.Duration) float64 { return d.Hours() / 24 }
