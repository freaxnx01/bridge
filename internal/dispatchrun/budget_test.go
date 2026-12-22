package dispatchrun

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/usage"
)

func TestMeasureWindowUSD_LedgerRuns_SumsThoseSinceFrom(t *testing.T) {
	ledgerPath := filepath.Join(t.TempDir(), "usage.json")
	now := time.Now().UTC()
	var l usage.Ledger
	l.Append(usage.Run{At: now.Add(-6 * time.Hour), Repo: "bridge", Issue: 1, EstUSD: 100})
	l.Append(usage.Run{At: now.Add(-time.Hour), Repo: "bridge", Issue: 2, EstUSD: 2})
	l.Append(usage.Run{At: now.Add(-time.Minute), Repo: "bridge", Issue: 3, EstUSD: 3})
	if err := usage.WriteLedger(ledgerPath, l); err != nil {
		t.Fatal(err)
	}

	got, ok := MeasureWindowUSD(ledgerPath, now.Add(-5*time.Hour))

	if !ok || got != 5 {
		t.Errorf("want 5 from the two runs inside the window, got=%v ok=%v", got, ok)
	}
}

func TestMeasureWindowUSD_MissingLedger_IsZeroNotUnknown(t *testing.T) {
	got, ok := MeasureWindowUSD(filepath.Join(t.TempDir(), "absent.json"), time.Now().Add(-5*time.Hour))

	if !ok || got != 0 {
		t.Errorf("a fresh install has measured zero usage, not unknown: got=%v ok=%v", got, ok)
	}
}

func TestMeasureWindowUSD_UnreadableLedger_IsUnknown(t *testing.T) {
	// Corrupt ledger: readable file, invalid JSON.
	ledgerPath := filepath.Join(t.TempDir(), "usage.json")
	if err := os.WriteFile(ledgerPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, ok := MeasureWindowUSD(ledgerPath, time.Now().Add(-5*time.Hour))

	if ok {
		t.Error("a corrupt ledger must report unknown so the rung fails closed")
	}
}
