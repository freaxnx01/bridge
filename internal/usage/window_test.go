package usage

import (
	"testing"
	"time"
)

func TestParseWeeklyReset_Inputs_ParsesOrRejects(t *testing.T) {
	ok := []string{"Sun 18:00 Europe/Zurich", "mon 00:00 UTC", "Fri 23:59 America/New_York"}
	for _, s := range ok {
		if _, err := ParseWeeklyReset(s); err != nil {
			t.Errorf("%q: unexpected error %v", s, err)
		}
	}
	bad := []string{"", "Sun", "Sun 18:00", "Xyz 18:00 UTC", "Sun 25:00 UTC", "Sun 18:60 UTC", "Sun 18:00 Mars/Base"}
	for _, s := range bad {
		if _, err := ParseWeeklyReset(s); err == nil {
			t.Errorf("%q: want error", s)
		}
	}
}

func TestWeeklyResetWindow_Now_AnchorsOnLatestReset(t *testing.T) {
	r, err := ParseWeeklyReset("Sun 18:00 Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	zh := r.Loc
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, zh) }
	cases := []struct {
		name     string
		now      time.Time
		from, to time.Time
	}{
		{"mid-week", at(2026, 12, 17, 11, 0), at(2026, 12, 13, 18, 0), at(2026, 12, 20, 18, 0)},
		{"exactly at reset", at(2026, 12, 13, 18, 0), at(2026, 12, 13, 18, 0), at(2026, 12, 20, 18, 0)},
		{"one minute before reset", at(2026, 12, 13, 17, 59), at(2026, 12, 6, 18, 0), at(2026, 12, 13, 18, 0)},
		// DST ends 2026-10-25 03:00 → 02:00 in Zurich; window is 169h long but still 18:00 local at both ends.
		{"spans DST end", at(2026, 10, 27, 9, 0), at(2026, 10, 25, 18, 0), at(2026, 11, 1, 18, 0)},
		{"DST in window", at(2026, 10, 24, 9, 0), at(2026, 10, 18, 18, 0), at(2026, 10, 25, 18, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to := r.Window(c.now)
			if !from.Equal(c.from) || !to.Equal(c.to) {
				t.Fatalf("got [%v, %v), want [%v, %v)", from, to, c.from, c.to)
			}
		})
	}
}

func TestWeeklyResetWindow_PreviousWindow_IsAdjacent(t *testing.T) {
	r, err := ParseWeeklyReset("Sun 18:00 Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	from, _ := r.Window(time.Date(2026, 12, 17, 11, 0, 0, 0, r.Loc))
	pFrom, pTo := r.Window(from.Add(-time.Nanosecond))
	if !pTo.Equal(from) || !pFrom.Equal(time.Date(2026, 12, 6, 18, 0, 0, 0, r.Loc)) {
		t.Fatalf("previous = [%v, %v)", pFrom, pTo)
	}
}

func TestRollingWindow_Now_IsTrailingSevenDays(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	from, to := RollingWindow(now)
	if !to.Equal(now) || !from.Equal(now.AddDate(0, 0, -7)) {
		t.Fatalf("got [%v, %v)", from, to)
	}
}
