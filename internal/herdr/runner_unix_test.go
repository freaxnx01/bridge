//go:build !windows

package herdr

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Killing a stalled herdr is not enough when a child of it still holds the
// output pipe: without a bound on that wait, the caller's deadline is ignored.
func TestNew_StalledCLIWithAChildHoldingStdout_ReturnsSoonAfterTheDeadline(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "herdr")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 8\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_BIN_PATH", bin)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := New().HostsAgent(ctx, "bridge"); err == nil {
		t.Error("want an error from a stalled CLI")
	}
	if d := time.Since(started); d > 4*time.Second {
		t.Errorf("returned after %v, want it soon after the 50ms deadline", d)
	}
}
