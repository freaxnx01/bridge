package usage

import "time"

// SumEntries prices every entry in [from, to) — from inclusive, to exclusive.
// Entries are expected to come from Scanner.Scan, which has already
// deduplicated them, so each API call is priced once.
func SumEntries(entries []Entry, p Pricing, from, to time.Time) float64 {
	total := 0.0
	for _, e := range entries {
		if e.At.Before(from) || !e.At.Before(to) {
			continue
		}
		total += p.CostOf(e.Model, e.Tokens)
	}
	return total
}
