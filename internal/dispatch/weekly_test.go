package dispatch

import "testing"

func TestNewWeeklyState_CapAndReading_Resolve(t *testing.T) {
	known := func(p float64) WeeklyReading { return WeeklyReading{UsedPercent: p, Known: true} }
	for _, tc := range []struct {
		name                        string
		cap                         float64
		in                          WeeklyReading
		enabled, unknown, exhausted bool
	}{
		{"unset cap is off", 0, WeeklyReading{}, false, false, false},
		{"below the cap", 0.80, known(79.9), true, false, false},
		{"at the cap", 0.80, known(80), true, false, true},
		{"at a cap that is not exact in binary", 0.55, known(55), true, false, true},
		{"over 100 percent", 1, known(104), true, false, true},
		{"unreadable", 0.80, WeeklyReading{}, true, true, false},
		{"cap typed as a percentage", 80, known(1), true, true, false},
		{"negative cap", -0.1, known(1), true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewWeeklyState(tc.cap, tc.in)
			if s.Enabled != tc.enabled || s.Unknown != tc.unknown || s.Exhausted() != tc.exhausted {
				t.Errorf("got %+v, exhausted %t", s, s.Exhausted())
			}
		})
	}
}

func TestApplyCaps_WeeklyGate_RefusesEveryLane(t *testing.T) {
	auto := Lane{Name: "auto", Autonomous: true}
	dry := Lane{Name: "dry", DryRun: true}
	retry := cand("c", 3)
	retry.Retry = true
	cs := []Candidate{laneCand("a", 1, auto), laneCand("b", 2, dry), retry}

	for _, tc := range []struct {
		name string
		in   WeeklyReading
		want string
	}{
		{"exhausted", WeeklyReading{UsedPercent: 83, Known: true}, "weekly-exhausted 83.0%/80.0%"},
		{"unknown", WeeklyReading{}, "weekly-unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The session rung is off, as at night, and unreadable: the weekly
			// reason must win on its own.
			b := BudgetState{Unknown: true, Weekly: NewWeeklyState(0.80, tc.in)}
			for _, d := range ApplyCaps(cs, DefaultConfig(), Counts{}, b) {
				if d.Dispatch || d.Reason != tc.want {
					t.Errorf("%s: %+v", d.Candidate.Repo, d)
				}
			}
		})
	}
}

func TestApplyCaps_WeeklyBelowCap_LeavesOtherBoundsAlone(t *testing.T) {
	b := BudgetState{Weekly: NewWeeklyState(0.80, WeeklyReading{UsedPercent: 20, Known: true})}
	ds := ApplyCaps([]Candidate{cand("quotes", 1), cand("quotes", 2)}, DefaultConfig(), Counts{}, b)

	if !ds[0].Dispatch {
		t.Errorf("first: %+v", ds[0])
	}
	if ds[1].Dispatch || ds[1].Reason != "repo at WIP 1/1" {
		t.Errorf("second: %+v", ds[1])
	}
}

// The weekly gate is checked before the session rung, so an operator reading a
// blocked tick sees the bound that costs days, not the one that costs hours.
func TestApplyCaps_WeeklyAndSessionExhausted_WeeklyReasonWins(t *testing.T) {
	b := BudgetState{
		Enabled: true, UsedUSD: 99, LimitUSD: 9.60, PerRunUSD: 2,
		Weekly: NewWeeklyState(0.80, WeeklyReading{UsedPercent: 83, Known: true}),
	}
	ds := ApplyCaps([]Candidate{cand("quotes", 1)}, DefaultConfig(), Counts{}, b)

	if ds[0].Dispatch || ds[0].Reason != "weekly-exhausted 83.0%/80.0%" {
		t.Errorf("%+v", ds[0])
	}
}
