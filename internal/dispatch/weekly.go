package dispatch

import "time"

// WeeklyReading is the caller's measurement of account-wide weekly Claude
// usage. The zero value is "not known": a failed read must not look like an
// idle week, because the gate's whole point is to refuse on doubt.
type WeeklyReading struct {
	UsedPercent float64   // 0-100, as the usage endpoint reports it
	ResetsAt    time.Time // zero when the endpoint names no reset
	Known       bool
}

// WeeklyState is the gate's input for one tick, resolved from the configured
// cap and one reading. The zero value is off, which is what lets BudgetState
// carry it without changing ApplyCaps' signature.
type WeeklyState struct {
	Enabled     bool
	Unknown     bool
	UsedPercent float64
	Cap         float64 // fraction, 0-1
	ResetsAt    time.Time
}

// NewWeeklyState builds the gate's input. A cap of exactly zero is the
// documented "off", so it yields the zero state and nothing downstream reads
// the measurement. Any other cap arms the gate, and an unreadable measurement
// or an out-of-range cap arms it as Unknown: a cap written as `80` instead of
// `0.80` must block rather than wave a full week through.
func NewWeeklyState(weeklyCap float64, r WeeklyReading) WeeklyState {
	if weeklyCap == 0 {
		return WeeklyState{}
	}
	return WeeklyState{
		Enabled:     true,
		Unknown:     !r.Known || !ValidWeeklyCap(weeklyCap),
		UsedPercent: r.UsedPercent,
		Cap:         weeklyCap,
		ResetsAt:    r.ResetsAt,
	}
}

// Exhausted reports whether the week's allowance is spent to the cap. The
// comparison scales the reading down rather than the cap up: 0.55 has no exact
// binary representation, so `55 >= 0.55*100` is false where `55/100 >= 0.55`
// is true, and an operator who wrote 55% means 55%.
func (s WeeklyState) Exhausted() bool {
	return s.Enabled && !s.Unknown && s.UsedPercent/100 >= s.Cap
}

// ValidWeeklyCap reports whether a configured cap is a share of the weekly
// allowance. Anything outside 0-1 is a unit mistake, not a bound.
func ValidWeeklyCap(weeklyCap float64) bool {
	return weeklyCap >= 0 && weeklyCap <= 1
}
