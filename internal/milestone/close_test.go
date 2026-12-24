package milestone

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

// fakeForge is a stateful Client: issues maps issue number to milestone number.
type fakeForge struct {
	milestones []forge.Milestone
	issues     map[int]int
	pageSize   int           // 0 = no limit
	failMove   map[int]bool  // SetMilestone errors for these issues
	dropMoves  bool          // answers 200 but changes nothing
	stale      bool          // listing keeps returning moved issues
	extra      []forge.Issue // returned by the listing on top, foreign milestone
	failClose  bool
	closed     []int
	writes     int

	snapshot []int // the stale listing's frozen answer
}

// newFake builds the standard fixture: 1 "v1" open, 6 "Backlog" open,
// 7 "v2" open, 9 "old" closed.
func newFake(issues map[int]int) *fakeForge {
	return &fakeForge{
		milestones: []forge.Milestone{
			{Number: 1, Title: "v1", State: "open"},
			{Number: 6, Title: "Backlog", State: "open"},
			{Number: 7, Title: "v2", State: "open"},
			{Number: 9, Title: "old", State: "closed"},
		},
		issues: issues,
	}
}

func (f *fakeForge) withoutMilestone(number int) *fakeForge {
	f.milestones = slices.DeleteFunc(f.milestones, func(m forge.Milestone) bool { return m.Number == number })
	return f
}

func (f *fakeForge) title(milestone int) string {
	for _, m := range f.milestones {
		if m.Number == milestone {
			return m.Title
		}
	}
	return ""
}

func (f *fakeForge) ListMilestones(_ context.Context, _, _, _ string) ([]forge.Milestone, error) {
	return slices.Clone(f.milestones), nil
}

func (f *fakeForge) ListOpenIssuesInMilestone(_ context.Context, _, _ string, milestone int) ([]forge.Issue, error) {
	numbers := f.snapshot
	if numbers == nil {
		for number, in := range f.issues {
			if in == milestone {
				numbers = append(numbers, number)
			}
		}
		slices.Sort(numbers)
		if f.stale {
			f.snapshot = numbers
		}
	}
	out := make([]forge.Issue, 0, len(numbers)+len(f.extra))
	for _, number := range numbers {
		out = append(out, forge.Issue{Number: number, Milestone: f.title(milestone)})
	}
	out = append(out, f.extra...)
	if f.pageSize > 0 && len(out) > f.pageSize {
		out = out[:f.pageSize]
	}
	return out, nil
}

func (f *fakeForge) SetMilestone(_ context.Context, _, _ string, number, milestone int) (forge.Issue, error) {
	f.writes++
	if f.failMove[number] {
		return forge.Issue{}, errors.New("the forge refused the move")
	}
	if !f.dropMoves {
		f.issues[number] = milestone
	}
	return forge.Issue{Number: number, Milestone: f.title(f.issues[number])}, nil
}

func (f *fakeForge) CloseMilestone(_ context.Context, _, _ string, milestone int) (forge.Milestone, error) {
	f.writes++
	if f.failClose {
		return forge.Milestone{}, errors.New("the forge refused the close")
	}
	f.closed = append(f.closed, milestone)
	for i := range f.milestones {
		if f.milestones[i].Number == milestone {
			f.milestones[i].State = "closed"
			return f.milestones[i], nil
		}
	}
	return forge.Milestone{}, errors.New("no such milestone")
}

func request(source int) Request {
	return Request{Owner: "o", Repo: "r", Source: source}
}

func TestClose_NoTarget_UsesBacklogIgnoringCase(t *testing.T) {
	f := newFake(map[int]int{10: 1, 11: 1})

	res, err := Close(context.Background(), f, request(1))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Moved, []int{10, 11}) || res.Target != "Backlog" {
		t.Errorf("result: %+v", res)
	}
	if f.issues[10] != 6 || f.issues[11] != 6 {
		t.Errorf("issues: %v, want both in 6", f.issues)
	}
	if !slices.Equal(f.closed, []int{1}) {
		t.Errorf("closed: %v", f.closed)
	}
}

func TestClose_ExplicitTarget_MovesThere(t *testing.T) {
	f := newFake(map[int]int{10: 1})

	if _, err := Close(context.Background(), f, Request{Owner: "o", Repo: "r", Source: 1, Target: 7}); err != nil {
		t.Fatal(err)
	}
	if f.issues[10] != 7 {
		t.Errorf("issue 10 in %d, want 7", f.issues[10])
	}
	if !slices.Equal(f.closed, []int{1}) {
		t.Errorf("closed: %v", f.closed)
	}
}

func TestClose_MoreThanOnePage_MovesAllBeforeClosing(t *testing.T) {
	issues := map[int]int{}
	for number := 100; number < 220; number++ {
		issues[number] = 1
	}
	f := newFake(issues)
	f.pageSize = 50

	res, err := Close(context.Background(), f, request(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Moved) != 120 {
		t.Errorf("moved %d issues, want 120", len(res.Moved))
	}
	for number, in := range f.issues {
		if in == 1 {
			t.Fatalf("issue %d is still in the source", number)
		}
	}
	if !slices.Equal(f.closed, []int{1}) {
		t.Errorf("closed: %v", f.closed)
	}
}

func TestClose_NoIssues_ClosesWithoutTarget(t *testing.T) {
	f := newFake(map[int]int{})
	f.milestones = f.milestones[:1]

	res, err := Close(context.Background(), f, request(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Moved) != 0 || res.Target != "" {
		t.Errorf("result: %+v", res)
	}
	if !slices.Equal(f.closed, []int{1}) {
		t.Errorf("closed: %v", f.closed)
	}
}

func TestClose_ClosedSource_OnlyMoves(t *testing.T) {
	f := newFake(map[int]int{10: 9})

	res, err := Close(context.Background(), f, request(9))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Moved, []int{10}) || f.issues[10] != 6 {
		t.Errorf("result %+v, issues %v", res, f.issues)
	}
	if len(f.closed) != 0 {
		t.Errorf("closed %v, want nothing: the source was closed already", f.closed)
	}
}

func TestClose_StaleListing_DoesNotMoveTwice(t *testing.T) {
	f := newFake(map[int]int{10: 1, 11: 1})
	f.stale = true

	if _, err := Close(context.Background(), f, request(1)); err != nil {
		t.Fatal(err)
	}
	if f.writes != 3 {
		t.Errorf("%d writes, want 3 (two moves, one close)", f.writes)
	}
	if !slices.Equal(f.closed, []int{1}) {
		t.Errorf("closed: %v", f.closed)
	}
}

func TestClose_ForeignIssueInListing_IsLeftAlone(t *testing.T) {
	f := newFake(map[int]int{10: 1})
	f.extra = []forge.Issue{{Number: 99, Milestone: "12"}}

	res, err := Close(context.Background(), f, request(1))
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Moved, 99) {
		t.Errorf("moved %v, want issue 99 left alone", res.Moved)
	}
	if !slices.Equal(f.closed, []int{1}) {
		t.Errorf("closed: %v", f.closed)
	}
}

func TestClose_Refused_WritesNothing(t *testing.T) {
	tests := []struct {
		name     string
		drop     int // milestone removed from the fixture, 0 = keep all
		issueIn  int // the milestone the one open issue sits in
		request  Request
		wantsErr error
	}{
		{"unknown source", 0, 1, Request{Source: 99}, ErrNotFound},
		{"unknown target", 0, 1, Request{Source: 1, Target: 99}, ErrInvalidTarget},
		{"closed target", 0, 1, Request{Source: 1, Target: 9}, ErrInvalidTarget},
		{"target is the source", 0, 1, Request{Source: 1, Target: 1}, ErrInvalidTarget},
		{"no backlog milestone", 6, 1, Request{Source: 1}, ErrNoTarget},
		{"closing backlog itself", 0, 6, Request{Source: 6}, ErrNoTarget},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(map[int]int{10: tt.issueIn})
			if tt.drop != 0 {
				f.withoutMilestone(tt.drop)
			}
			req := tt.request
			req.Owner, req.Repo = "o", "r"

			_, err := Close(context.Background(), f, req)
			if !errors.Is(err, tt.wantsErr) {
				t.Errorf("err = %v, want %v", err, tt.wantsErr)
			}
			if f.writes != 0 {
				t.Errorf("%d writes, want none", f.writes)
			}
		})
	}
}

func TestClose_MoveFails_LeavesMilestoneOpenAndRetryFinishes(t *testing.T) {
	f := newFake(map[int]int{10: 1, 11: 1, 12: 1})
	f.failMove = map[int]bool{11: true}
	_, err := Close(context.Background(), f, request(1))
	var partial *PartialError
	if !errors.As(err, &partial) || partial.Issue != 11 || !slices.Equal(partial.Moved, []int{10}) {
		t.Fatalf("err = %v, want a PartialError at #11 after moving #10", err)
	}
	if len(f.closed) != 0 {
		t.Fatalf("closed %v after a failed move", f.closed)
	}

	f.failMove = nil
	res, err := Close(context.Background(), f, request(1))
	if err != nil || !slices.Equal(res.Moved, []int{11, 12}) || !slices.Equal(f.closed, []int{1}) {
		t.Fatalf("retry: %+v, %v, closed %v", res, err, f.closed)
	}
}

func TestClose_ForgeDropsTheChange_IsAFailure(t *testing.T) {
	f := newFake(map[int]int{10: 1})
	f.dropMoves = true

	_, err := Close(context.Background(), f, request(1))
	var partial *PartialError
	if !errors.As(err, &partial) || partial.Issue != 10 {
		t.Fatalf("err = %v, want a PartialError at #10", err)
	}
	if !errors.Is(err, ErrNotApplied) {
		t.Errorf("err = %v, want ErrNotApplied", err)
	}
	if len(f.closed) != 0 {
		t.Errorf("closed %v after a dropped move", f.closed)
	}
}

func TestClose_CloseFails_ReportsMoved(t *testing.T) {
	f := newFake(map[int]int{10: 1})
	f.failClose = true

	_, err := Close(context.Background(), f, request(1))
	var partial *PartialError
	if !errors.As(err, &partial) || partial.Issue != 0 || !slices.Equal(partial.Moved, []int{10}) {
		t.Fatalf("err = %v, want a PartialError after moving #10", err)
	}
}

// neverDrains lists a fresh issue on every call, as a forge whose listing
// never catches up with the writes would.
type neverDrains struct {
	*fakeForge
	served int
}

func (f *neverDrains) ListOpenIssuesInMilestone(_ context.Context, _, _ string, milestone int) ([]forge.Issue, error) {
	f.served++
	return []forge.Issue{{Number: 1000 + f.served, Milestone: f.title(milestone)}}, nil
}

func TestClose_NeverDrains_StopsAtTheRoundLimit(t *testing.T) {
	f := &neverDrains{fakeForge: newFake(map[int]int{})}

	_, err := Close(context.Background(), f, request(1))
	if !errors.Is(err, ErrNotDrained) {
		t.Fatalf("err = %v, want ErrNotDrained", err)
	}
	if len(f.closed) != 0 {
		t.Errorf("closed %v, want nothing", f.closed)
	}
}

func TestClose_OnlyAClosedBacklog_IsRefused(t *testing.T) {
	f := newFake(map[int]int{10: 1}).withoutMilestone(6)
	f.milestones = append(f.milestones, forge.Milestone{Number: 8, Title: "backlog", State: "closed"})

	_, err := Close(context.Background(), f, request(1))
	if !errors.Is(err, ErrNoTarget) {
		t.Errorf("err = %v, want ErrNoTarget: a closed backlog is no default target", err)
	}
	if f.writes != 0 {
		t.Errorf("%d writes, want none", f.writes)
	}
}

// listingFailsAfter answers the first `ok` listings and fails every later one,
// as a forge that goes away halfway through a run would.
type listingFailsAfter struct {
	*fakeForge
	ok     int
	served int
}

func (f *listingFailsAfter) ListOpenIssuesInMilestone(ctx context.Context, owner, repo string, milestone int) ([]forge.Issue, error) {
	f.served++
	if f.served > f.ok {
		return nil, errors.New("the forge is gone")
	}
	return f.fakeForge.ListOpenIssuesInMilestone(ctx, owner, repo, milestone)
}

func TestClose_ListingFailsAfterMoves_ReportsMoved(t *testing.T) {
	f := &listingFailsAfter{fakeForge: newFake(map[int]int{10: 1, 11: 1}), ok: 1}

	_, err := Close(context.Background(), f, request(1))
	var partial *PartialError
	if !errors.As(err, &partial) || partial.Issue != 0 || !slices.Equal(partial.Moved, []int{10, 11}) {
		t.Fatalf("err = %v, want a PartialError after moving #10 and #11", err)
	}
	if len(f.closed) != 0 {
		t.Errorf("closed %v after a failed listing", f.closed)
	}
}
