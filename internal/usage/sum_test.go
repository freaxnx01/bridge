package usage

import (
	"testing"
	"time"
)

func TestSumEntries_HalfOpenWindow_PricesFromInclusiveToExclusive(t *testing.T) {
	p := Pricing{"opus": {Output: 1e6}} // 1 USD per output token
	from := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	entries := []Entry{
		{At: from.Add(-time.Second), Model: "opus", Tokens: Tokens{Output: 1}}, // before
		{At: from, Model: "opus", Tokens: Tokens{Output: 1}},                   // inclusive
		{At: to.Add(-time.Second), Model: "opus", Tokens: Tokens{Output: 1}},   // inside
		{At: to, Model: "opus", Tokens: Tokens{Output: 1}},                     // exclusive
	}
	if got := SumEntries(entries, p, from, to); got != 2 {
		t.Errorf("want 2.0 (from inclusive, to exclusive), got %v", got)
	}
}

func TestSumEntries_AllFourTokenClasses_ArePriced(t *testing.T) {
	p := Pricing{"opus": {Input: 1e6, Output: 2e6, CacheRead: 3e6, CacheWrite: 4e6}}
	at := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	e := []Entry{{At: at, Model: "opus", Tokens: Tokens{Input: 1, Output: 1, CacheRead: 1, CacheWrite: 1}}}
	if got := SumEntries(e, p, at, at.Add(time.Second)); got != 10 {
		t.Errorf("want 1+2+3+4 = 10, got %v", got)
	}
}
