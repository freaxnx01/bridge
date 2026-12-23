package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// Billing labels tell the pipeline which Claude subscription a run bills to.
const (
	LabelBillingTeam     = "billing:team"
	LabelBillingPersonal = "billing:personal"
)

// HostBilling is the billing label this host dispatches under, together with
// the one that has to come off the issue. Its zero value means the host has no
// billing setting, and then no label is written.
type HostBilling struct {
	Label    string
	Opposite string
}

// ReadHostBilling reads the `billing` key from an agent-workflow host.conf.
// A missing file, or a file without the key, yields the zero value. Any value
// other than team or personal is an error rather than a fallback: dispatching
// against the wrong subscription is the failure this check exists to prevent.
//
// The rules mirror agent-workflow's scripts/lib/host-billing.sh, which bridge
// cannot call because it must also run under PowerShell — the two have to be
// changed together.
func ReadHostBilling(path string) (HostBilling, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return HostBilling{}, nil
	}
	if err != nil {
		return HostBilling{}, fmt.Errorf("read host.conf: %w", err)
	}
	if !info.Mode().IsRegular() {
		return HostBilling{}, fmt.Errorf("%s: not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return HostBilling{}, fmt.Errorf("read host.conf: %w", err)
	}
	value, found := lastBillingValue(string(raw))
	if !found {
		return HostBilling{}, nil
	}
	switch value {
	case "team":
		return HostBilling{Label: LabelBillingTeam, Opposite: LabelBillingPersonal}, nil
	case "personal":
		return HostBilling{Label: LabelBillingPersonal, Opposite: LabelBillingTeam}, nil
	default:
		return HostBilling{}, fmt.Errorf("%s: billing must be team or personal, got %q", path, value)
	}
}

// lastBillingValue returns the value of the last `billing=` line, and whether
// the key was present at all — an empty value has to stay distinguishable from
// a missing key, because one is an error and the other is not.
func lastBillingValue(body string) (string, bool) {
	value, found := "", false
	for _, line := range strings.Split(body, "\n") {
		key, rest, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "billing" {
			continue
		}
		value, found = strings.TrimSpace(rest), true
	}
	return value, found
}

// ApplyBillingLabel puts the host's billing label on an issue and takes the
// opposite one off. GitHub has no combined call, so this is two requests;
// removing a label the issue does not carry already counts as success.
func ApplyBillingLabel(ctx context.Context, gh labelSwapper, owner, repo string, number int, b HostBilling) error {
	if b.Label == "" {
		return nil
	}
	if _, err := gh.AddLabels(ctx, owner, repo, number, []string{b.Label}); err != nil {
		return fmt.Errorf("add %s: %w", b.Label, err)
	}
	if err := gh.RemoveLabel(ctx, owner, repo, number, b.Opposite); err != nil {
		return fmt.Errorf("remove %s: %w", b.Opposite, err)
	}
	return nil
}
