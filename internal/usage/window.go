package usage

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	// The Windows build runs on hosts with no system zoneinfo database, so an
	// IANA zone in weekly_reset would fail to load there. Embedding it is the
	// only way LoadLocation answers the same on every platform bridge ships to.
	_ "time/tzdata"
)

// weeklyResetFields is how many whitespace-separated fields a weekly_reset
// value carries: weekday, time of day, zone.
const weeklyResetFields = 3

// WeeklyReset is the instant each week at which the subscription's weekly
// window starts over, as the operator configured it.
type WeeklyReset struct {
	Weekday time.Weekday
	Hour    int
	Minute  int
	Loc     *time.Location
}

// weekdays maps the lower-case three-letter prefix of a weekday to its value.
var weekdays = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// ParseWeeklyReset reads a `<Mon..Sun> <HH:MM> <IANA zone>` value, e.g.
// "Sun 18:00 Europe/Zurich". The zone is required: a weekly window without one
// is ambiguous the moment the operator travels or the host's TZ changes.
func ParseWeeklyReset(s string) (WeeklyReset, error) {
	fields := strings.Fields(s)
	if len(fields) != weeklyResetFields {
		return WeeklyReset{}, fmt.Errorf("usage.weekly_reset %q: want \"<weekday> <HH:MM> <zone>\"", s)
	}
	day, ok := weekdays[strings.ToLower(fields[0])]
	if !ok {
		return WeeklyReset{}, fmt.Errorf("usage.weekly_reset %q: unknown weekday %q", s, fields[0])
	}
	hour, minute, err := parseHourMinute(fields[1])
	if err != nil {
		return WeeklyReset{}, fmt.Errorf("usage.weekly_reset %q: %w", s, err)
	}
	loc, err := time.LoadLocation(fields[2])
	if err != nil {
		return WeeklyReset{}, fmt.Errorf("usage.weekly_reset %q: unknown timezone %q", s, fields[2])
	}
	return WeeklyReset{Weekday: day, Hour: hour, Minute: minute, Loc: loc}, nil
}

// parseHourMinute reads an HH:MM time of day.
func parseHourMinute(s string) (int, int, error) {
	rawHour, rawMinute, ok := strings.Cut(s, ":")
	if !ok {
		return 0, 0, fmt.Errorf("time of day %q is not HH:MM", s)
	}
	hour, err := strconv.Atoi(rawHour)
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, fmt.Errorf("hour %q is not 00-23", rawHour)
	}
	minute, err := strconv.Atoi(rawMinute)
	if err != nil || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("minute %q is not 00-59", rawMinute)
	}
	return hour, minute, nil
}

// Window returns the weekly window containing now, from inclusive, to
// exclusive.
//
// Both ends are built with time.Date in the configured location, stepping whole
// calendar days. Adding 168h instead would move the reset by an hour across a
// DST change, which would silently misalign every figure in the window.
func (r WeeklyReset) Window(now time.Time) (time.Time, time.Time) {
	local := now.In(r.Loc)
	from := r.at(local.Year(), local.Month(), local.Day())
	for from.Weekday() != r.Weekday || from.After(local) {
		from = r.at(from.Year(), from.Month(), from.Day()-1)
	}
	return from, r.at(from.Year(), from.Month(), from.Day()+7)
}

// at builds the reset instant on the given calendar date. Out-of-range days are
// normalised by time.Date, which is what makes day-stepping arithmetic safe.
func (r WeeklyReset) at(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, r.Hour, r.Minute, 0, 0, r.Loc)
}

// RollingWindow is the fallback when no reset is configured: the trailing seven
// days ending now.
func RollingWindow(now time.Time) (time.Time, time.Time) {
	return now.AddDate(0, 0, -7), now
}
