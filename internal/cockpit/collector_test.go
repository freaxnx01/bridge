package cockpit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/agentview"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/scope"
)

// fakeWorld backs Sources with maps and call counters. The single-issue maps
// (comments, issueErr, detailIssue, detailCalls) are keyed "owner/name#number".
type fakeWorld struct {
	mu          sync.Mutex
	repos       []core.Repo
	wired       map[string]bool
	issues      map[string][]forge.Issue
	issuesErr   map[string]error
	runs        map[string][]forge.WorkflowRun
	runsErr     map[string]error
	prs         map[string][]forge.PullRequest
	comments    map[string][]forge.Comment
	issueErr    map[string]error
	detailIssue map[string]forge.Issue
	prCalls     map[string]int
	msCalls     map[string]int
	runCalls    map[string]int
	issueCalls  map[string]int
	detailCalls map[string]int
	evidence    map[string]MergeEvidence
	mergeErr    map[string]error
	mergeCalls  map[string]int
	sessions    []agentview.Session
	sessErr     error
	paused      bool
	scope       *scope.Scope // nil = no scope at all
	scopeErr    error
}

func newWorld(repos ...core.Repo) *fakeWorld {
	return &fakeWorld{
		repos: repos, wired: map[string]bool{}, issues: map[string][]forge.Issue{},
		issuesErr: map[string]error{}, runs: map[string][]forge.WorkflowRun{},
		runsErr:  map[string]error{},
		prs:      map[string][]forge.PullRequest{},
		comments: map[string][]forge.Comment{}, issueErr: map[string]error{},
		detailIssue: map[string]forge.Issue{},
		prCalls:     map[string]int{}, msCalls: map[string]int{}, runCalls: map[string]int{},
		issueCalls: map[string]int{}, detailCalls: map[string]int{},
		evidence: map[string]MergeEvidence{}, mergeErr: map[string]error{},
		mergeCalls: map[string]int{},
	}
}

// issueKeyOf is the key of the single-issue maps.
func issueKeyOf(r core.Repo, number int) string { return fmt.Sprintf("%s#%d", key(r), number) }

// set stores a value under lock; the collector reads these from its fan-out
// goroutines, so the test must not write them bare.
func (w *fakeWorld) set(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
}

func (w *fakeWorld) calls(m map[string]int, k string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return m[k]
}

// clock is a manually advanced time source the collector may read concurrently.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock(t time.Time) *clock { return &clock{t: t} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// events records the SSE event names the collector published.
type events struct {
	mu   sync.Mutex
	seen []string
}

func (e *events) on(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, name)
}

func (e *events) count(name string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, s := range e.seen {
		if s == name {
			n++
		}
	}
	return n
}

func (e *events) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = nil
}

func key(r core.Repo) string { return r.Owner + "/" + r.Name }

func ghRepo(name string) core.Repo {
	return core.Repo{Forge: "github", Owner: "o", Name: name, Path: "/r/" + name}
}

func (w *fakeWorld) sources() Sources {
	return Sources{
		Repos: func() ([]core.Repo, error) { return w.repos, nil },
		Wired: func(r core.Repo) bool { return w.wired[key(r)] },
		Issues: func(_ context.Context, r core.Repo) ([]forge.Issue, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.issueCalls[key(r)]++
			if err := w.issuesErr[key(r)]; err != nil {
				return nil, err
			}
			return w.issues[key(r)], nil
		},
		PRs: func(_ context.Context, r core.Repo) ([]forge.PullRequest, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.prCalls[key(r)]++
			return w.prs[key(r)], nil
		},
		Milestones: func(_ context.Context, r core.Repo) ([]forge.Milestone, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.msCalls[key(r)]++
			return nil, nil
		},
		Runs: func(_ context.Context, r core.Repo) ([]forge.WorkflowRun, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.runCalls[key(r)]++
			if err := w.runsErr[key(r)]; err != nil {
				return nil, err
			}
			return w.runs[key(r)], nil
		},
		Issue: func(_ context.Context, r core.Repo, number int) (forge.Issue, []forge.Comment, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			k := issueKeyOf(r, number)
			w.detailCalls[k]++
			if err := w.issueErr[k]; err != nil {
				return forge.Issue{}, nil, err
			}
			return w.issueLocked(r, number), w.comments[k], nil
		},
		MergeEvidence: func(_ context.Context, r core.Repo, pr forge.PullRequest) (MergeEvidence, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			k := fmt.Sprintf("%s#%d", key(r), pr.Number)
			w.mergeCalls[k]++
			if err := w.mergeErr[k]; err != nil {
				return MergeEvidence{}, err
			}
			if ev, ok := w.evidence[k]; ok {
				return ev, nil
			}
			// What a real source always reports: which PR this is about.
			return MergeEvidence{PR: pr.Number, PRURL: pr.URL, HeadSHA: pr.HeadSHA}, nil
		},
		Bots:     mergeBots,
		Sessions: func(context.Context) ([]agentview.Session, error) { return w.sessions, w.sessErr },
		Paused:   func() bool { return w.paused },
		// Read per call, not captured: a test edits the scope while the
		// collector runs, exactly as the operator edits the file.
		Scope: func() (scope.Scope, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.scope == nil {
				return scope.Scope{}, w.scopeErr
			}
			return *w.scope, w.scopeErr
		},
	}
}

// issueLocked is what a live GetIssue reports: the detailIssue override when
// the test set one, otherwise the listed issue.
func (w *fakeWorld) issueLocked(r core.Repo, number int) forge.Issue {
	if i, ok := w.detailIssue[issueKeyOf(r, number)]; ok {
		return i
	}
	for _, i := range w.issues[key(r)] {
		if i.Number == number {
			return i
		}
	}
	return forge.Issue{}
}

func gh(n int, labels ...string) forge.Issue {
	return forge.Issue{Forge: "github", Number: n, Title: "t", URL: "u", Body: readyBody, Labels: labels, Created: t0}
}

func fixedNow() time.Time { return t0 }

func TestCollector_CollectIssues_PRsOnlyForWiredReposWithCandidates(t *testing.T) {
	w := newWorld(ghRepo("cand"), ghRepo("nocand"), ghRepo("unwired"))
	w.wired["o/cand"], w.wired["o/nocand"] = true, true
	w.issues["o/cand"] = []forge.Issue{gh(1)}
	w.issues["o/nocand"] = []forge.Issue{gh(1, dispatch.LabelNeedsEnrichment)}
	w.issues["o/unwired"] = []forge.Issue{gh(1)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if w.prCalls["o/cand"] != 1 || w.msCalls["o/cand"] != 1 {
		t.Errorf("cand PRs/milestones = %d/%d, want 1/1", w.prCalls["o/cand"], w.msCalls["o/cand"])
	}
	if w.prCalls["o/nocand"] != 0 || w.prCalls["o/unwired"] != 0 || w.msCalls["o/unwired"] != 0 {
		t.Errorf("unexpected PR/milestone calls: %v %v", w.prCalls, w.msCalls)
	}
	if got := len(c.Board().Ready); got != 1 {
		t.Errorf("Ready = %d, want 1", got)
	}
}

// A repo whose open issues are all dispatched already has no gate candidate,
// yet its failed issue still needs the open PRs: without them the inbox reads a
// PR-guarded retry as a retry card while the dispatcher skips it.
func TestCollector_CollectIssues_InboxCandidateWithoutGateCandidate_FetchesPRs(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIImplement, dispatch.LabelAIFailed)}
	w.comments["o/a#1"] = []forge.Comment{
		marker(`{"v":1,"class":"rate_limit","decision":"stop","attempt":2}`, t0.Add(-2*time.Hour)),
	}
	w.prs["o/a"] = []forge.PullRequest{{Number: 7, Body: "Closes #1"}}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if w.prCalls["o/a"] != 1 || w.msCalls["o/a"] != 0 {
		t.Errorf("PRs/milestones = %d/%d, want 1/0", w.prCalls["o/a"], w.msCalls["o/a"])
	}
	cards := c.Inbox().Cards
	if len(cards) != 1 {
		t.Fatalf("want one card, got %+v", cards)
	}
	if cards[0].Kind != CardHuman || cards[0].Reason != "open PR" {
		t.Errorf("kind/reason = %q/%q, want %q/%q", cards[0].Kind, cards[0].Reason, CardHuman, "open PR")
	}
}

// A Sources without MaxAttempts (and a config load error, which reports 0)
// must leave the inbox exactly as it was before the cap existed.
func TestCollector_Inbox_NilMaxAttempts_NoDerivedParking(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIImplement, dispatch.LabelAIFailed)}
	w.comments["o/a#1"] = []forge.Comment{
		attemptReport("github-actions[bot]", t0.Add(-5*time.Hour)),
		attemptReport("github-actions[bot]", t0.Add(-4*time.Hour)),
		nonStartMarker(t0.Add(-2 * time.Hour)),
	}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	ib := c.Inbox()
	if len(ib.Parked) != 0 {
		t.Errorf("Parked = %+v, want none", ib.Parked)
	}
	if len(ib.Cards) != 1 || ib.Cards[0].Kind != CardRetry {
		t.Fatalf("Cards = %+v, want one retry card", ib.Cards)
	}
}

func TestCollector_CollectRuns_OnlyReposWithAIImplementIssue(t *testing.T) {
	w := newWorld(ghRepo("a"), ghRepo("b"))
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIImplement)}
	w.issues["o/b"] = []forge.Issue{gh(1)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectIssues(ctx)
	c.CollectRuns(ctx)

	if w.runCalls["o/a"] != 1 || w.runCalls["o/b"] != 0 {
		t.Errorf("runCalls = %v, want a=1 b=0", w.runCalls)
	}
}

func TestCollector_RepoFetchFails_KeepsLastGoodData(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectIssues(ctx)
	w.issuesErr["o/a"] = errors.New("boom")
	c.CollectIssues(ctx)

	b := c.Board()
	if len(b.Ready) != 1 {
		t.Fatalf("Ready after failure = %d, want 1 (last good)", len(b.Ready))
	}
	if len(b.Errors) != 1 || b.Errors[0].Source != "issues o/a" {
		t.Fatalf("Errors = %+v, want one 'issues o/a'", b.Errors)
	}

	delete(w.issuesErr, "o/a")
	c.CollectIssues(ctx)
	if got := c.Board().Errors; len(got) != 0 {
		t.Errorf("Errors after recovery = %+v, want none", got)
	}
}

func TestCollector_CollectSessions_FailureKeepsLastGood(t *testing.T) {
	w := newWorld()
	w.sessions = []agentview.Session{{SessionID: "s1", Name: "n", Status: "busy", StartedAt: t0}}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectSessions(ctx)
	w.sessErr = errors.New("no claude")
	c.CollectSessions(ctx)

	b := c.Board()
	if len(b.Running) != 1 {
		t.Errorf("Running = %d, want 1 (last good)", len(b.Running))
	}
	if len(b.Errors) != 1 || b.Errors[0].Source != "sessions" {
		t.Errorf("Errors = %+v, want one 'sessions'", b.Errors)
	}
}

func TestCollector_OnChange_FiresOnlyOnContentChange(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1)}
	var calls int
	now := t0
	clock := func() time.Time { now = now.Add(time.Minute); return now }
	c := NewCollector(w.sources(), DefaultIntervals(), clock, func(ev string) {
		if ev == EventPipeline {
			calls++
		}
	})
	ctx := context.Background()

	c.CollectIssues(ctx)
	c.CollectIssues(ctx)

	if calls != 1 {
		t.Errorf("onChange calls = %d, want 1", calls)
	}
	w.issues["o/a"] = append(w.issues["o/a"], gh(2))
	c.CollectIssues(ctx)
	if calls != 2 {
		t.Errorf("onChange calls after change = %d, want 2", calls)
	}
}

func TestCollector_Board_CollectedAtAndIntervalsFilled(t *testing.T) {
	w := newWorld(ghRepo("a"))
	iv := Intervals{Issues: 10 * time.Minute, Runs: 60 * time.Second, Sessions: 5 * time.Second}
	c := NewCollector(w.sources(), iv, fixedNow, nil)

	c.CollectIssues(context.Background())
	c.CollectSessions(context.Background())
	b := c.Board()

	if !b.CollectedAt["issues"].Equal(t0) || !b.CollectedAt["sessions"].Equal(t0) {
		t.Errorf("CollectedAt = %v", b.CollectedAt)
	}
	if _, ok := b.CollectedAt["runs"]; ok {
		t.Errorf("runs collected-at set before CollectRuns")
	}
	want := map[string]int{"issues": 600, "runs": 60, "sessions": 5}
	for k, v := range want {
		if b.IntervalsSeconds[k] != v {
			t.Errorf("IntervalsSeconds[%s] = %d, want %d", k, b.IntervalsSeconds[k], v)
		}
	}
}

func TestCollector_FanOut_NeverExceedsFourConcurrent(t *testing.T) {
	var repos []core.Repo
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		repos = append(repos, ghRepo(n))
	}
	w := newWorld(repos...)
	var inflight, peak atomic.Int32
	src := w.sources()
	src.Issues = func(_ context.Context, _ core.Repo) ([]forge.Issue, error) {
		n := inflight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inflight.Add(-1)
		return nil, nil
	}
	c := NewCollector(src, DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if p := peak.Load(); p > 4 || p < 1 {
		t.Errorf("peak concurrency = %d, want 1..4", p)
	}
}

func TestCollector_CollectRepo_RefreshesOneRepo(t *testing.T) {
	w := newWorld(ghRepo("a"), ghRepo("b"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectRepo(context.Background(), "o", "a")

	if w.issueCalls["o/a"] != 1 || w.issueCalls["o/b"] != 0 || w.runCalls["o/a"] != 1 {
		t.Errorf("calls issues=%v runs=%v", w.issueCalls, w.runCalls)
	}
	if len(c.Board().Ready) != 1 {
		t.Errorf("Ready = %d, want 1", len(c.Board().Ready))
	}
}

func TestCollector_Run_StopsOnContextCancel(t *testing.T) {
	w := newWorld(ghRepo("a"))
	c := NewCollector(w.sources(), Intervals{Issues: time.Hour, Runs: time.Hour, Sessions: time.Hour}, fixedNow, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if w.issueCalls["o/a"] != 1 {
		t.Errorf("initial collect issue calls = %d, want 1", w.issueCalls["o/a"])
	}
}

func TestCollector_Run_SlowSessionsDoNotHoldUpIssues(t *testing.T) {
	w := newWorld(ghRepo("a"))
	release := make(chan struct{})
	src := w.sources()
	src.Sessions = func(context.Context) ([]agentview.Session, error) { <-release; return nil, nil }
	c := NewCollector(src, Intervals{Issues: time.Hour, Runs: time.Hour, Sessions: time.Hour}, fixedNow, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	defer func() { close(release); cancel(); <-done }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		b := c.Board()
		_, hasIssues := b.CollectedAt["issues"]
		_, hasRuns := b.CollectedAt["runs"]
		if hasIssues && hasRuns {
			if _, hasSessions := b.CollectedAt["sessions"]; hasSessions {
				t.Fatal("sessions must still be blocked")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("issues/runs held up by slow sessions: %v", b.CollectedAt)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCollector_ConcurrentCollectIssues_Coalesce(t *testing.T) {
	w := newWorld(ghRepo("a"))
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var calls atomic.Int32
	src := w.sources()
	src.Issues = func(_ context.Context, _ core.Repo) ([]forge.Issue, error) {
		calls.Add(1)
		entered <- struct{}{}
		<-release
		return nil, nil
	}
	c := NewCollector(src, DefaultIntervals(), fixedNow, nil)

	done := make(chan struct{})
	go func() {
		c.CollectIssues(context.Background())
		close(done)
	}()
	<-entered
	c.CollectIssues(context.Background()) // returns at once: one is running
	if n := calls.Load(); n != 1 {
		t.Fatalf("fetches while one is running = %d, want 1", n)
	}
	close(release)
	<-done

	c.CollectIssues(context.Background()) // the guard is released afterwards
	if n := calls.Load(); n != 2 {
		t.Errorf("fetches after release = %d, want 2", n)
	}
}

func TestCollector_ConcurrentCollectRuns_Coalesce(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIImplement)}
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var calls atomic.Int32
	src := w.sources()
	src.Runs = func(_ context.Context, _ core.Repo) ([]forge.WorkflowRun, error) {
		calls.Add(1)
		entered <- struct{}{}
		<-release
		return nil, nil
	}
	c := NewCollector(src, DefaultIntervals(), fixedNow, nil)
	c.CollectIssues(context.Background())

	done := make(chan struct{})
	go func() {
		c.CollectRuns(context.Background())
		close(done)
	}()
	<-entered
	c.CollectRuns(context.Background()) // returns at once: one is running
	if n := calls.Load(); n != 1 {
		t.Fatalf("fetches while one is running = %d, want 1", n)
	}
	close(release)
	<-done
}

// botMarker is a run report comment by the only trusted author.
func botMarker(body string, at time.Time) forge.Comment {
	return forge.Comment{ID: 1, Author: "github-actions[bot]", Created: at,
		Body: "## ai-implement run\n\n<!-- ai-run: " + body + " -->"}
}

func TestCollector_CollectIssues_CommentsOnlyForWiredGithubCandidates(t *testing.T) {
	fj := core.Repo{Forge: "forgejo", Owner: "o", Name: "f", Path: "/r/f"}
	w := newWorld(ghRepo("a"), ghRepo("unwired"), fj)
	w.wired["o/a"], w.wired["o/f"] = true, true
	w.issues["o/a"] = []forge.Issue{gh(1, "feat"), gh(2, dispatch.LabelAIFailed)}
	w.issues["o/unwired"] = []forge.Issue{gh(3, dispatch.LabelAIFailed)}
	w.issues["o/f"] = []forge.Issue{gh(4, dispatch.LabelAIFailed)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	w.mu.Lock()
	defer w.mu.Unlock()
	want := map[string]int{"o/a#1": 1, "o/a#2": 1}
	if len(w.detailCalls) != len(want) || w.detailCalls["o/a#1"] != 1 || w.detailCalls["o/a#2"] != 1 {
		t.Errorf("detailCalls = %v, want %v", w.detailCalls, want)
	}
}

func TestCollector_CollectIssues_UnchangedUpdated_SkipsCommentFetch(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(2, dispatch.LabelAIFailed)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectIssues(ctx)
	c.CollectIssues(ctx)
	if got := w.calls(w.detailCalls, "o/a#2"); got != 1 {
		t.Fatalf("detail calls = %d, want 1 (cached on unchanged Updated)", got)
	}

	w.set(func() { w.issues["o/a"] = []forge.Issue{bumped(gh(2, dispatch.LabelAIFailed), time.Hour)} })
	c.CollectIssues(ctx)
	if got := w.calls(w.detailCalls, "o/a#2"); got != 2 {
		t.Errorf("detail calls after Updated bump = %d, want 2", got)
	}
}

// bumped returns i with Updated moved forward, the way a new comment moves it.
func bumped(i forge.Issue, d time.Duration) forge.Issue {
	i.Updated = i.Updated.Add(d)
	return i
}

func TestCollector_CommentFetchFails_KeepsStaleAndRetries(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(2, dispatch.LabelAIFailed)}
	w.comments["o/a#2"] = []forge.Comment{
		botMarker(`{"v":1,"class":"task_failure","decision":"stop","attempt":2}`, t0),
	}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectIssues(ctx)
	if got := c.Inbox().Cards; len(got) != 1 || got[0].Reason != "task_failure" {
		t.Fatalf("cards after first fetch = %+v, want one task_failure card", got)
	}

	w.set(func() {
		w.issues["o/a"] = []forge.Issue{bumped(gh(2, dispatch.LabelAIFailed), time.Hour)}
		w.issueErr["o/a#2"] = errors.New("boom")
	})
	c.CollectIssues(ctx)
	ib := c.Inbox()
	if len(ib.Cards) != 1 {
		t.Fatalf("cards after failed fetch = %+v, want the stale card kept", ib.Cards)
	}
	if ib.Errors["comments o/a#2"] == "" {
		t.Errorf("Errors = %v, want a comments o/a#2 entry", ib.Errors)
	}

	w.set(func() { delete(w.issueErr, "o/a#2") })
	c.CollectIssues(ctx)
	if got := w.calls(w.detailCalls, "o/a#2"); got != 3 {
		t.Errorf("detail calls = %d, want 3 (retried despite unchanged Updated)", got)
	}
	if got := c.Inbox().Errors; len(got) != 0 {
		t.Errorf("Errors after recovery = %v, want none", got)
	}
}

func TestCollector_CommentFetchFails_NoCache_IssueNotShown(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(2, dispatch.LabelAIFailed)}
	w.issueErr["o/a#2"] = errors.New("boom")
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	ib := c.Inbox()
	if len(ib.Cards) != 0 || len(ib.Waiting) != 0 {
		t.Errorf("cards=%+v waiting=%+v, want both empty", ib.Cards, ib.Waiting)
	}
	if ib.Errors["comments o/a#2"] == "" {
		t.Errorf("Errors = %v, want a comments o/a#2 entry", ib.Errors)
	}
}

func TestCollector_Inbox_EventFiresOnlyOnInboxChange(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1)}
	var ev events
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, ev.on)
	ctx := context.Background()

	c.CollectIssues(ctx)
	ev.reset()

	w.set(func() { w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIFailed)} })
	c.CollectIssues(ctx)
	if got := ev.count(EventInbox); got != 1 {
		t.Fatalf("%s events = %d, want 1", EventInbox, got)
	}

	ev.reset()
	c.CollectIssues(ctx)
	if got := ev.count(EventInbox); got != 0 {
		t.Errorf("%s events on an unchanged inbox = %d, want 0", EventInbox, got)
	}
}

func TestCollector_Inbox_StaleRetryCrossesThreshold_FiresInboxEvent(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(2, dispatch.LabelAIFailed)}
	w.comments["o/a#2"] = []forge.Comment{
		botMarker(`{"v":1,"class":"transient","decision":"retry","attempt":1}`, t0),
	}
	clk := newClock(t0.Add(3 * time.Hour))
	var ev events
	c := NewCollector(w.sources(), DefaultIntervals(), clk.now, ev.on)
	ctx := context.Background()

	c.CollectIssues(ctx)
	if got := c.Inbox().Waiting; len(got) != 1 || got[0].Reason != "pipeline retrying" {
		t.Fatalf("waiting at the threshold = %+v, want one 'pipeline retrying'", got)
	}

	clk.advance(time.Second)
	ev.reset()
	c.CollectSessions(ctx)

	if got := ev.count(EventInbox); got != 1 {
		t.Errorf("%s events = %d, want 1", EventInbox, got)
	}
	cards := c.Inbox().Cards
	if len(cards) != 1 || cards[0].Reason != "retry never reported" {
		t.Errorf("cards = %+v, want one 'retry never reported'", cards)
	}
}

func TestCollector_CollectRuns_InFlightRunFinished_RefreshesRepo(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIImplement)}
	w.runs["o/a"] = []forge.WorkflowRun{{Event: "issues", Status: "in_progress", DisplayTitle: "t", URL: "u1"}}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectIssues(ctx)
	c.CollectRuns(ctx)
	if got := w.calls(w.issueCalls, "o/a"); got != 1 {
		t.Fatalf("issue calls while the run is going = %d, want 1", got)
	}

	w.set(func() {
		w.runs["o/a"] = []forge.WorkflowRun{{Event: "issues", Status: "completed", DisplayTitle: "t", URL: "u1"}}
	})
	c.CollectRuns(ctx)

	if got := w.calls(w.issueCalls, "o/a"); got != 2 {
		t.Errorf("issue calls after the run finished = %d, want 2 (repo refreshed)", got)
	}
}

func TestCollector_CollectRuns_UnrelatedRunFinished_NoRefresh(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelAIImplement)}
	w.runs["o/a"] = []forge.WorkflowRun{{Event: "issues", Status: "in_progress", DisplayTitle: "other", URL: "u1"}}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()

	c.CollectIssues(ctx)
	c.CollectRuns(ctx)
	w.set(func() {
		w.runs["o/a"] = []forge.WorkflowRun{{Event: "issues", Status: "completed", DisplayTitle: "other", URL: "u1"}}
	})
	c.CollectRuns(ctx)

	if got := w.calls(w.issueCalls, "o/a"); got != 1 {
		t.Errorf("issue calls = %d, want 1 (the run was never this issue's)", got)
	}
}

func TestCollector_IssueDetail_Table(t *testing.T) {
	fj := core.Repo{Forge: "forgejo", Owner: "o", Name: "f", Path: "/r/f"}
	newCollector := func(t *testing.T) (*Collector, *fakeWorld, *clock) {
		t.Helper()
		w := newWorld(ghRepo("a"), ghRepo("unwired"), fj)
		w.wired["o/a"], w.wired["o/f"] = true, true
		w.issues["o/a"] = []forge.Issue{gh(2, dispatch.LabelAIFailed), gh(3)}
		w.detailIssue["o/a#2"] = forge.Issue{Number: 2, Title: "live title", URL: "u", Labels: []string{"ai:failed"}}
		w.comments["o/a#2"] = []forge.Comment{
			botMarker(`{"v":1,"class":"rate_limit","decision":"retry"}`, t0),
			botMarker(`{"v":1,"class":"task_failure","decision":"stop"}`, t0.Add(time.Hour)),
		}
		clk := newClock(t0)
		c := NewCollector(w.sources(), DefaultIntervals(), clk.now, nil)
		c.CollectIssues(context.Background())
		return c, w, clk
	}

	t.Run("unknown repo", func(t *testing.T) {
		c, _, _ := newCollector(t)
		if _, err := c.IssueDetail(context.Background(), "o", "nope", 1); !errors.Is(err, ErrUnknownRepo) {
			t.Errorf("err = %v, want ErrUnknownRepo", err)
		}
	})
	t.Run("non-github forge", func(t *testing.T) {
		c, _, _ := newCollector(t)
		if _, err := c.IssueDetail(context.Background(), "o", "f", 1); !errors.Is(err, ErrUnknownRepo) {
			t.Errorf("err = %v, want ErrUnknownRepo", err)
		}
	})
	t.Run("unwired github repo", func(t *testing.T) {
		c, _, _ := newCollector(t)
		if _, err := c.IssueDetail(context.Background(), "o", "unwired", 1); !errors.Is(err, ErrUnknownRepo) {
			t.Errorf("err = %v, want ErrUnknownRepo", err)
		}
	})
	t.Run("issue that is not an inbox candidate", func(t *testing.T) {
		c, w, _ := newCollector(t)
		// Measured as a delta: #3 is dispatch-eligible, so the collection pass
		// already read its thread for the attempt cap. What must stay zero is
		// what IssueDetail itself reads.
		before := w.calls(w.detailCalls, "o/a#3")
		if _, err := c.IssueDetail(context.Background(), "o", "a", 3); !errors.Is(err, ErrNotCandidate) {
			t.Errorf("err = %v, want ErrNotCandidate", err)
		}
		if got := w.calls(w.detailCalls, "o/a#3") - before; got != 0 {
			t.Errorf("detail calls for a non-candidate = %d, want 0 (no forge read)", got)
		}
	})
	t.Run("issue the snapshot does not list", func(t *testing.T) {
		c, _, _ := newCollector(t)
		if _, err := c.IssueDetail(context.Background(), "o", "a", 99); !errors.Is(err, ErrNotCandidate) {
			t.Errorf("err = %v, want ErrNotCandidate", err)
		}
	})
	t.Run("cached thread within the TTL", func(t *testing.T) {
		c, w, clk := newCollector(t)
		before := w.calls(w.detailCalls, "o/a#2")
		clk.advance(detailTTL - time.Second)

		d, err := c.IssueDetail(context.Background(), "o", "a", 2)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.calls(w.detailCalls, "o/a#2"); got != before {
			t.Errorf("detail calls = %d, want %d (served from the cache)", got, before)
		}
		if len(d.Runs) != 2 || d.Runs[0].Class != "task_failure" {
			t.Errorf("Runs = %+v, want 2, newest first", d.Runs)
		}
	})
	t.Run("live read once the TTL passed", func(t *testing.T) {
		c, w, clk := newCollector(t)
		before := w.calls(w.detailCalls, "o/a#2")
		clk.advance(detailTTL)

		d, err := c.IssueDetail(context.Background(), "o", "a", 2)
		if err != nil {
			t.Fatal(err)
		}
		if got := w.calls(w.detailCalls, "o/a#2"); got != before+1 {
			t.Errorf("detail calls = %d, want %d (one live read)", got, before+1)
		}
		if d.Issue.Title != "live title" || d.Issue.Repo != "o/a" {
			t.Errorf("Issue = %+v, want the live title", d.Issue)
		}
		if len(d.Runs) != 2 || d.Runs[0].Class != "task_failure" {
			t.Errorf("Runs = %+v, want 2, newest first", d.Runs)
		}
	})
	t.Run("source error", func(t *testing.T) {
		c, w, clk := newCollector(t)
		boom := errors.New("boom")
		w.set(func() { w.issueErr["o/a#2"] = boom })
		clk.advance(detailTTL)

		_, err := c.IssueDetail(context.Background(), "o", "a", 2)
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want it to wrap the source error", err)
		}
		if errors.Is(err, ErrUnknownRepo) || errors.Is(err, ErrNotCandidate) {
			t.Errorf("err = %v, want it not to read as a not-found error", err)
		}
	})
}

func adoRepo(name string) core.Repo {
	return core.Repo{Forge: "ado", Owner: "contosoDMS", Name: name, Path: "/r/" + name}
}

func TestCollector_UnsupportedForge_SkippedNotError(t *testing.T) {
	w := newWorld(ghRepo("a"), adoRepo("x"), adoRepo("y"))
	w.issuesErr["contosoDMS/x"] = fmt.Errorf("%w: ado", ErrForgeUnsupported)
	w.issuesErr["contosoDMS/y"] = fmt.Errorf("%w: ado", ErrForgeUnsupported)
	w.issuesErr["o/a"] = errors.New("boom")
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	b := c.Board()
	if len(b.Errors) != 1 || b.Errors[0].Source != "issues o/a" {
		t.Fatalf("Errors = %+v, want only 'issues o/a'", b.Errors)
	}
	want := []SkippedForge{{Forge: "ado", Repos: 2}}
	if !slices.Equal(b.Skipped, want) {
		t.Fatalf("Skipped = %+v, want %+v", b.Skipped, want)
	}
}

func TestCollector_RepoTurnsUnsupported_ClearsOldError(t *testing.T) {
	w := newWorld(adoRepo("x"))
	w.issuesErr["contosoDMS/x"] = errors.New("boom")
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	ctx := context.Background()
	c.CollectIssues(ctx)

	w.set(func() { w.issuesErr["contosoDMS/x"] = fmt.Errorf("%w: ado", ErrForgeUnsupported) })
	c.CollectIssues(ctx)

	if got := c.Board().Errors; len(got) != 0 {
		t.Fatalf("Errors = %+v, want none", got)
	}
}

func TestBoard_NoUnsupported_SkippedIsEmptyArray(t *testing.T) {
	c := NewCollector(newWorld(ghRepo("a")).sources(), DefaultIntervals(), fixedNow, nil)
	c.CollectIssues(context.Background())
	raw, err := json.Marshal(c.Board())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"skipped":[]`)) {
		t.Fatalf("board JSON = %s, want \"skipped\":[]", raw)
	}
}

// previewSource is a fake dispatch preview: it records the repos it was given
// and answers with a decision per issue, or an error once armed.
type previewSource struct {
	mu    sync.Mutex
	calls int
	seen  [][]dispatch.RepoInput
	fail  bool
}

func (p *previewSource) arm(fail bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = fail
}

func (p *previewSource) lastRepos() []dispatch.RepoInput {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) == 0 {
		return nil
	}
	return p.seen[len(p.seen)-1]
}

func (p *previewSource) preview(_ context.Context, repos []dispatch.RepoInput) (dispatch.Tick, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.seen = append(p.seen, repos)
	if p.fail {
		return dispatch.Tick{}, errors.New("dispatch.json is not valid JSON")
	}
	var ds []dispatch.Decision
	for _, r := range repos {
		for _, i := range r.Issues {
			ds = append(ds, dispatch.Decision{
				Candidate: dispatch.Candidate{Owner: r.Owner, Repo: r.Name, Issue: i,
					Lane: dispatch.Lane{Name: "auto"}},
				Reason: "repo at WIP 1/1",
			})
		}
	}
	return dispatch.Tick{Decisions: ds, Gates: dispatch.Gates{WindowOpen: true, GlobalCap: 3}}, nil
}

// A preview that starts failing must not blank the board's verdicts: the last
// good answer is still the best one available, and the failure shows as a
// source error instead.
func TestCollector_PreviewError_ListedAndPreviousKept(t *testing.T) {
	r := ghRepo("a")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{gh(1)}
	p := &previewSource{}
	src := w.sources()
	src.Preview = p.preview
	c := NewCollector(src, Intervals{}, time.Now, nil)

	c.CollectIssues(context.Background())
	if v := c.Board().Ready[0].Verdict; v != "skip" {
		t.Fatalf("first pass verdict = %q", v)
	}

	p.arm(true)
	c.CollectIssues(context.Background())

	b := c.Board()
	if b.Ready[0].Verdict != "skip" || b.Gates == nil {
		t.Errorf("the last good preview must survive: %+v", b.Ready[0])
	}
	if !slices.ContainsFunc(b.Errors, func(e SourceError) bool { return e.Source == "dispatch" }) {
		t.Errorf("errors = %+v", b.Errors)
	}
}

func TestCollector_PreviewReceivesOnlyGitHubRepos(t *testing.T) {
	github, forgejo := ghRepo("a"), core.Repo{Forge: "forgejo", Owner: "o", Name: "b", Path: "/r/b"}
	w := newWorld(github, forgejo)
	w.wired[key(github)], w.wired[key(forgejo)] = true, true
	w.issues[key(github)] = []forge.Issue{gh(1)}
	w.issues[key(forgejo)] = []forge.Issue{gh(2)}
	p := &previewSource{}
	src := w.sources()
	src.Preview = p.preview
	c := NewCollector(src, Intervals{}, time.Now, nil)

	c.CollectIssues(context.Background())

	got := p.lastRepos()
	if len(got) != 1 || got[0].Name != "a" {
		t.Errorf("preview repos = %+v", got)
	}
}

// Without a Preview source the board is exactly what it was before dispatch
// verdicts existed.
func TestCollector_NoPreviewSource_BoardHasNoGates(t *testing.T) {
	r := ghRepo("a")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{gh(1)}
	c := NewCollector(w.sources(), Intervals{}, time.Now, nil)

	c.CollectIssues(context.Background())

	b := c.Board()
	if b.Gates != nil || b.Ready[0].Verdict != "" {
		t.Errorf("board = %+v", b.Ready[0])
	}
}

// mergeWorld is a wired repo whose issue 5 is ai:done, with the PRs given.
func mergeWorld(t *testing.T, prs ...forge.PullRequest) *fakeWorld {
	t.Helper()
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(5, dispatch.LabelAIDone)}
	w.prs["o/a"] = prs
	return w
}

// pipelinePR is an open PR by the Actions bot closing issue 5.
func pipelinePR(number int, head, author string) forge.PullRequest {
	return forge.PullRequest{
		Number: number, Body: "Closes #5", Author: author, State: "open",
		HeadSHA: head, HeadRef: "ai/5", BaseRef: "main", URL: "https://x/pull/9",
	}
}

func TestCollector_MergeEvidence_OnlyTrustedSingleClosingPR(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"),
		pipelinePR(10, mergeHead, "alice"))
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if got := w.calls(w.mergeCalls, "o/a#9"); got != 1 {
		t.Errorf("evidence calls for PR 9 = %d, want 1", got)
	}
	if got := w.calls(w.mergeCalls, "o/a#10"); got != 0 {
		t.Errorf("evidence calls for the human PR 10 = %d, want 0", got)
	}
	card, ok := c.MergeCard("o", "a", 5)
	if !ok {
		t.Fatalf("no merge card; inbox = %+v", c.Inbox().Cards)
	}
	if card.Merge == nil || card.Merge.PR != 9 {
		t.Errorf("card merge = %+v", card.Merge)
	}
}

func TestCollector_MergeEvidence_AIMergeLaneSkipped(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"))
	w.issues["o/a"] = []forge.Issue{gh(5, dispatch.LabelAIDone, dispatch.LabelAIReviewAIMerge)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if got := w.calls(w.mergeCalls, "o/a#9"); got != 0 {
		t.Errorf("evidence calls = %d, want 0 for the self-merging lane", got)
	}
	if _, ok := c.MergeCard("o", "a", 5); ok {
		t.Error("merge card for an ai-review-ai-merge issue")
	}
}

func TestCollector_MergeEvidence_SeveralClosingPRs_ReasonWithoutRead(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"),
		pipelinePR(11, mergeHead, "github-actions[bot]"))
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if got := w.calls(w.mergeCalls, "o/a#9"); got != 0 {
		t.Errorf("evidence calls = %d, want 0 when several PRs close the issue", got)
	}
	card, ok := c.MergeCard("o", "a", 5)
	if !ok {
		t.Fatal("no merge card")
	}
	if card.Reason != ReasonSeveralPRs || card.Merge.CanMerge {
		t.Errorf("card = %+v, merge = %+v", card, card.Merge)
	}
}

func TestCollector_MergeEvidence_ErrorKeepsStale(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"))
	w.evidence["o/a#9"] = MergeEvidence{PR: 9, HeadSHA: mergeHead,
		Checks: ChecksSummary{State: ChecksGreen, Passed: 1, Total: 1}, CanMerge: true}
	clk := newClock(t0)
	c := NewCollector(w.sources(), DefaultIntervals(), clk.now, nil)
	c.CollectIssues(context.Background())
	if card, ok := c.MergeCard("o", "a", 5); !ok || !card.Merge.CanMerge {
		t.Fatalf("first tick: card %+v ok %v", card, ok)
	}

	w.set(func() { w.mergeErr["o/a#9"] = errors.New("boom") })
	clk.advance(11 * time.Minute)
	c.CollectIssues(context.Background())

	card, ok := c.MergeCard("o", "a", 5)
	if !ok {
		t.Fatal("the card disappeared on a failed read")
	}
	if !card.Merge.Stale || card.Merge.CanMerge || card.Reason != ReasonStale {
		t.Errorf("card = %+v, merge = %+v", card, card.Merge)
	}
	// The previous reading is still shown, so the card is not blank.
	if card.Merge.PR != 9 || card.Merge.Checks.Total != 1 {
		t.Errorf("stale evidence lost its last reading: %+v", card.Merge)
	}
	if got := c.Inbox().Errors["merge o/a#5"]; got == "" {
		t.Errorf("errors = %v, want a merge o/a#5 entry", c.Inbox().Errors)
	}
}

func TestCollector_MergeEvidence_NeverRead_ReasonOnly(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"))
	w.mergeErr["o/a#9"] = errors.New("boom")
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	card, ok := c.MergeCard("o", "a", 5)
	if !ok {
		t.Fatal("no merge card")
	}
	if card.Merge.PR != 9 || card.Merge.HeadSHA != mergeHead || !card.Merge.Stale || card.Merge.CanMerge {
		t.Errorf("merge = %+v", card.Merge)
	}
}

func TestCollector_MergeEvidence_CachedByHeadSHA(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"))
	w.evidence["o/a#9"] = MergeEvidence{PR: 9, HeadSHA: mergeHead,
		Checks: ChecksSummary{State: ChecksGreen, Passed: 1, Total: 1}, CanMerge: true}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())
	c.CollectIssues(context.Background())
	if got := w.calls(w.mergeCalls, "o/a#9"); got != 1 {
		t.Errorf("evidence calls = %d, want 1 (green checks on an unchanged head)", got)
	}

	moved := "2222222222222222222222222222222222222222"
	w.set(func() {
		w.prs["o/a"] = []forge.PullRequest{pipelinePR(9, moved, "github-actions[bot]")}
		w.evidence["o/a#9"] = MergeEvidence{PR: 9, HeadSHA: moved,
			Checks: ChecksSummary{State: ChecksGreen, Passed: 1, Total: 1}, CanMerge: true}
	})
	c.CollectIssues(context.Background())
	if got := w.calls(w.mergeCalls, "o/a#9"); got != 2 {
		t.Errorf("evidence calls = %d, want 2 after the head moved", got)
	}
}

func TestCollector_MergeEvidence_RunningChecksRereadEveryTick(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"))
	w.evidence["o/a#9"] = MergeEvidence{PR: 9, HeadSHA: mergeHead,
		Checks: ChecksSummary{State: ChecksRunning, Passed: 0, Total: 1}, Reason: "checks running"}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())
	c.CollectIssues(context.Background())

	if got := w.calls(w.mergeCalls, "o/a#9"); got != 2 {
		t.Errorf("evidence calls = %d, want 2 while checks are running", got)
	}
}

func TestCollector_MergeCard_UnknownIssue_False(t *testing.T) {
	w := mergeWorld(t, pipelinePR(9, mergeHead, "github-actions[bot]"))
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)
	c.CollectIssues(context.Background())

	if _, ok := c.MergeCard("o", "a", 6); ok {
		t.Error("MergeCard found an issue that has no card")
	}
	if _, ok := c.MergeCard("o", "other", 5); ok {
		t.Error("MergeCard found an issue in an unknown repo")
	}
}

func TestDispatchInputs_CarriesCommentsAndErrors(t *testing.T) {
	rd := RepoData{Forge: "github", Owner: "o", Name: "a",
		Comments:    map[int][]forge.Comment{1: {{Body: "x"}}},
		CommentErrs: map[int]string{2: "boom"}}

	in := dispatchInputs([]RepoData{rd})

	if len(in) != 1 || len(in[0].Comments[1]) != 1 || in[0].CommentErrs[2] != "boom" {
		t.Errorf("dispatchInputs = %+v", in)
	}
}

func TestCollector_CollectIssues_ReadyIssueNotReady_NoCommentFetch(t *testing.T) {
	w := newWorld(ghRepo("a"))
	w.wired["o/a"] = true
	w.issues["o/a"] = []forge.Issue{gh(1, dispatch.LabelNeedsEnrichment)}
	c := NewCollector(w.sources(), DefaultIntervals(), fixedNow, nil)

	c.CollectIssues(context.Background())

	if got := w.calls(w.detailCalls, "o/a#1"); got != 0 {
		t.Errorf("detail calls for a needs-enrichment issue = %d, want 0", got)
	}
}

// The preview has to see which pipeline PRs are red, or the board would show
// a WIP skip the tick itself does not make.
func TestCollector_PreviewReceivesRedPRs(t *testing.T) {
	r := ghRepo("a")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{gh(1)}
	w.prs[key(r)] = []forge.PullRequest{{Number: 7, Body: "Closes #1", Author: "github-actions[bot]"}}
	src := w.sources()
	var gotPRs []forge.PullRequest
	src.RedPRs = func(_ context.Context, _ core.Repo, _ []forge.Issue, prs []forge.PullRequest) map[int]bool {
		gotPRs = prs
		return map[int]bool{7: true}
	}
	var got []dispatch.RepoInput
	src.Preview = func(_ context.Context, repos []dispatch.RepoInput) (dispatch.Tick, error) {
		got = repos
		return dispatch.Tick{}, nil
	}
	c := NewCollector(src, Intervals{}, time.Now, nil)

	c.CollectIssues(context.Background())

	if len(gotPRs) != 1 {
		t.Errorf("RedPRs source got PRs %+v", gotPRs)
	}
	if len(got) != 1 || !got[0].RedPRs[7] {
		t.Errorf("preview input = %+v", got)
	}
}

func TestCollectIssues_OutOfScope_NoForgeCall(t *testing.T) {
	in, out := ghRepo("bridge"), ghRepo("game")
	w := newWorld(in, out)
	w.wired[key(in)], w.wired[key(out)] = true, true
	w.issues[key(out)] = []forge.Issue{gh(1, dispatch.LabelAIImplement)}
	w.scope = &scope.Scope{Exclude: []string{"github:o/*"}, Include: []string{"github:o/bridge"}}
	c := NewCollector(w.sources(), Intervals{}, fixedNow, nil)

	c.CollectIssues(context.Background())
	c.CollectRuns(context.Background())

	for name, m := range map[string]map[string]int{
		"issues": w.issueCalls, "prs": w.prCalls, "milestones": w.msCalls, "runs": w.runCalls,
	} {
		if n := w.calls(m, key(out)); n != 0 {
			t.Errorf("%s calls for out-of-scope repo = %d, want 0", name, n)
		}
	}
	b := c.Board()
	if b.ScopeHidden != 1 || b.Scope == nil || !slices.Equal(b.Scope.Exclude, []string{"github:o/*"}) {
		t.Fatalf("scopeHidden = %d, scope = %+v", b.ScopeHidden, b.Scope)
	}
	if !slices.Equal(b.Scope.Include, []string{"github:o/bridge"}) {
		t.Errorf("scope include = %v", b.Scope.Include)
	}
}

func TestCollectIssues_ScopeError_ShowsUnderErrorsAndUsesReturnedScope(t *testing.T) {
	w := newWorld(ghRepo("bridge"), ghRepo("game"))
	w.scope = &scope.Scope{Exclude: []string{"github:o/game"}}
	w.scopeErr = errors.New("repo scope: bad json")
	c := NewCollector(w.sources(), Intervals{}, fixedNow, nil)

	c.CollectIssues(context.Background())

	b := c.Board()
	if !slices.ContainsFunc(b.Errors, func(e SourceError) bool { return e.Source == "scope" }) {
		t.Fatalf("want a scope error, got %+v", b.Errors)
	}
	if w.calls(w.issueCalls, "o/game") != 0 {
		t.Error("the last good scope must still apply")
	}
	if w.calls(w.issueCalls, "o/bridge") != 1 {
		t.Error("an in-scope repo must still be collected")
	}
}

func TestCollectIssues_ScopeRecovers_ClearsTheError(t *testing.T) {
	w := newWorld(ghRepo("bridge"))
	w.scopeErr = errors.New("repo scope: bad json")
	c := NewCollector(w.sources(), Intervals{}, fixedNow, nil)
	c.CollectIssues(context.Background())
	if !slices.ContainsFunc(c.Board().Errors, func(e SourceError) bool { return e.Source == "scope" }) {
		t.Fatal("precondition: the scope error is on the board")
	}

	w.set(func() { w.scopeErr = nil })
	c.CollectIssues(context.Background())

	if slices.ContainsFunc(c.Board().Errors, func(e SourceError) bool { return e.Source == "scope" }) {
		t.Error("a readable scope must clear the error")
	}
}

func TestCollectRuns_RepoNewlyHidden_DropsFromBoard(t *testing.T) {
	r := ghRepo("game")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{gh(1, dispatch.LabelNeedsEnrichment)}
	c := NewCollector(w.sources(), Intervals{}, fixedNow, nil)
	c.CollectIssues(context.Background())
	if len(c.Board().NeedsEnrichment) != 1 {
		t.Fatal("precondition: the issue is on the board")
	}

	w.set(func() { w.scope = &scope.Scope{Exclude: []string{"github:o/game"}} })
	c.CollectRuns(context.Background())

	if b := c.Board(); len(b.NeedsEnrichment) != 0 || b.ScopeHidden != 1 {
		t.Fatalf("hidden repo still on the board: needsEnrichment=%d scopeHidden=%d", len(b.NeedsEnrichment), b.ScopeHidden)
	}
}

// hasError reports whether the board names this source under errors.
func hasError(errs []SourceError, source string) bool {
	return slices.ContainsFunc(errs, func(e SourceError) bool { return e.Source == source })
}

func TestCollectIssues_RepoNewlyHidden_ClearsItsSourceErrors(t *testing.T) {
	r := ghRepo("game")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{gh(1, dispatch.LabelAIImplement)}
	w.runsErr[key(r)] = errors.New("runs: no token")
	c := NewCollector(w.sources(), Intervals{}, fixedNow, nil)
	c.CollectIssues(context.Background())
	c.CollectRuns(context.Background())
	w.set(func() { w.issuesErr[key(r)] = errors.New("issues: no token") })
	c.CollectIssues(context.Background())
	if errs := c.Board().Errors; !hasError(errs, "issues o/game") || !hasError(errs, "runs o/game") {
		t.Fatalf("precondition: want both the issues and the runs error, got %+v", errs)
	}

	w.set(func() { w.scope = &scope.Scope{Exclude: []string{"github:o/game"}} })
	c.CollectIssues(context.Background())

	if errs := c.Board().Errors; hasError(errs, "issues o/game") || hasError(errs, "runs o/game") {
		t.Errorf("a hidden repo is still named under errors: %+v", errs)
	}
}

func TestWriteChecks_OutOfScopeRepo_Refused(t *testing.T) {
	// A merge candidate on a hidden repo is neither a MergeCard nor an issue
	// detail, which is what makes the write endpoints answer their usual 409.
	r := ghRepo("game")
	w := newWorld(r)
	w.wired[key(r)] = true
	w.issues[key(r)] = []forge.Issue{gh(3, dispatch.LabelAIDone)}
	w.scope = &scope.Scope{Exclude: []string{"github:o/*"}}
	c := NewCollector(w.sources(), Intervals{}, fixedNow, nil)

	c.CollectIssues(context.Background())

	if _, ok := c.MergeCard("o", "game", 3); ok {
		t.Error("merge card for a hidden repo")
	}
	if _, err := c.IssueDetail(context.Background(), "o", "game", 3); !errors.Is(err, ErrUnknownRepo) {
		t.Errorf("IssueDetail err = %v, want ErrUnknownRepo", err)
	}
}

func TestCollector_NilScopeSource_AllInScope(t *testing.T) {
	w := newWorld(ghRepo("a"))
	src := w.sources()
	src.Scope = nil
	c := NewCollector(src, Intervals{}, fixedNow, nil)

	c.CollectIssues(context.Background())

	if b := c.Board(); b.ScopeHidden != 0 || b.Scope != nil {
		t.Fatalf("scopeHidden = %d, scope = %+v", b.ScopeHidden, b.Scope)
	}
	if w.calls(w.issueCalls, "o/a") != 1 {
		t.Error("a collector without a scope source must collect every repo")
	}
}
