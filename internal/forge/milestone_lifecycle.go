package forge

// MilestoneLifecycle is the state bridge reads out of a milestone's own forge
// signals, naming the gap no forge represents: every issue closed, but not yet
// verified by the operator.
type MilestoneLifecycle string

const (
	// MilestoneActive is an open milestone that still has work in it, or none yet.
	MilestoneActive MilestoneLifecycle = "active"
	// MilestoneAwaitingManualTest is an open milestone whose issues are all
	// closed: done by the agents, waiting for the operator's test.
	MilestoneAwaitingManualTest MilestoneLifecycle = "awaiting_manual_test"
	// MilestoneVerified is a closed milestone — the operator's sign-off.
	MilestoneVerified MilestoneLifecycle = "verified"
)

// Lifecycle derives the milestone's state from its forge signals alone: no
// I/O, no clock and nothing stored, so both transitions between Active and
// Awaiting follow from the next forge read.
//
// A closed milestone is Verified whatever its counts, because closing it in the
// forge is the operator's sign-off; bridge never closes it. An open milestone
// without any issue is Active rather than awaiting: it has nothing to test.
func (m Milestone) Lifecycle() MilestoneLifecycle {
	if m.State == "closed" {
		return MilestoneVerified
	}
	if m.OpenIssues > 0 {
		return MilestoneActive
	}
	if m.ClosedIssues > 0 {
		return MilestoneAwaitingManualTest
	}
	return MilestoneActive
}
