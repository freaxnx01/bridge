package dispatchrun

import (
	"log/slog"
	"time"

	"github.com/freaxnx01/bridge/internal/usage"
)

// MeasureWindowUSD sums the pipeline spend booked in the run ledger at or after
// from. Host transcripts do not count: interactive sessions are not what a
// dispatch costs (#432). The bool reports whether the number can be trusted:
// false means fail closed, and is never the same as a measured zero.
func MeasureWindowUSD(ledgerPath string, from time.Time) (float64, bool) {
	ledger, err := usage.LoadLedger(ledgerPath)
	if err != nil {
		slog.Warn("dispatch: cannot read the usage ledger — guarded dispatch will be blocked", "error", err)
		return 0, false
	}
	return ledger.SumSince(from), true
}
