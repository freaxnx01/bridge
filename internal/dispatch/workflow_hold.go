package dispatch

const (
	// ReasonWorkflowPlan is the skip reason for a candidate whose plan writes a
	// file under .github/workflows/ in a repo that has not opted in.
	ReasonWorkflowPlan = "plan edits workflow files"
	// ReasonAgentYAMLUnreadable is the skip reason when the opt-in could not be
	// read, which holds the candidate for this tick only.
	ReasonAgentYAMLUnreadable = "agent.yml unreadable"
)

// WorkflowPush is what one repo's agent.yml says about the pipeline App token
// pushing files under .github/workflows/.
type WorkflowPush int

const (
	// WorkflowPushDenied is the zero value on purpose: a repo nobody read has
	// not opted in, and dispatching it would lose the run's work at the push.
	WorkflowPushDenied WorkflowPush = iota
	// WorkflowPushAllowed means agent.yml sets app-token-workflows-write: true
	// on the implement job.
	WorkflowPushAllowed
	// WorkflowPushUnreadable means the read failed, so the answer is unknown.
	WorkflowPushUnreadable
)

// WorkflowPushState maps RepoKey to that repo's reading. Measuring it costs a
// forge read, so the caller does it; a repo missing here counts as denied.
type WorkflowPushState map[string]WorkflowPush

// HoldWorkflowPlans splits candidates into those that may go on and skip
// decisions for the ones whose plan writes workflow files the pipeline cannot
// push. A repo that opted in is never held, whatever its plans say.
func HoldWorkflowPlans(cs []Candidate, push WorkflowPushState) ([]Candidate, []Decision) {
	var keep []Candidate
	var held []Decision
	for _, c := range cs {
		state := push[RepoKey(c.Owner, c.Repo)]
		if state == WorkflowPushAllowed || !PlanWritesWorkflows(c.Issue.Body) {
			keep = append(keep, c)
			continue
		}
		held = append(held, Decision{Candidate: c, Reason: holdReason(state)})
	}
	return keep, held
}

func holdReason(state WorkflowPush) string {
	if state == WorkflowPushUnreadable {
		return ReasonAgentYAMLUnreadable
	}
	return ReasonWorkflowPlan
}
