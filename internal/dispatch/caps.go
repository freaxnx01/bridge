package dispatch

import (
	"fmt"
	"time"
)

// Decision is one candidate's outcome, carrying the reason so --dry-run can
// explain every skip, and the ladder reading that put it where it is.
type Decision struct {
	Candidate Candidate
	Dispatch  bool
	Reason    string
	// Rank is where the candidate landed in the tick's order and which rung
	// decided it against the next one. Zero for a row the ladder never saw.
	Rank Rank
}

// Counts are the tick's pre-existing counts: how many agent PRs are already
// open per repo and in total, and how many dispatches this night has produced.
type Counts struct {
	OpenPRsByRepo     map[string]int
	GlobalOpen        int
	DispatchedTonight int
	// NightCapApplies arms the nightly ceiling. It bounds *unattended* spend,
	// so it belongs only to a window whose budget rung is off — during a rung
	// window the budget itself is the bound, and applying both would refuse
	// daytime work using the night's spent counter.
	NightCapApplies bool
	// DispatchedByLane is what each lane's current window occurrence has
	// already spent.
	DispatchedByLane map[string]int
}

// ApplyCaps walks an ordered candidate list and marks each one dispatch or
// skip, tightening bounds as it goes:
//
//	weekly      — the account's remaining weekly Claude allowance (every window)
//	budget      — the operator's remaining subscription headroom (daytime only)
//	lane        — a lane's own dispatch ceiling for its current window occurrence
//	nightly     — bounds unattended spend, which the WIP cap alone cannot
//	global      — the operator's review capacity
//	per-repo    — avoids conflicting concurrent PRs in one repo
//
// An autonomous lane's candidates are exempt from the nightly and global caps
// — nobody reviews their PRs, so those bounds do not apply — but still respect
// the lane's own ceiling and the per-repo limit. A dry-run lane advances only
// its own private counter and leaves every shared counter (per-repo, global,
// nightly, budget) exactly as it found it, so the observation week never
// throttles the lanes it is meant to observe.
//
// The weekly gate is checked first and the budget rung second, because they
// are the bounds protecting the human rather than the machine: once the
// allowance is spent, nothing else about the candidate matters. Weekly leads
// the two because hitting it costs days where the session window costs hours,
// and unlike the rung it binds every window, every lane and every retry.
func ApplyCaps(ordered []Candidate, cfg Config, counts Counts, budget BudgetState) []Decision {
	perRepo := make(map[string]int, len(counts.OpenPRsByRepo))
	for k, v := range counts.OpenPRsByRepo {
		perRepo[k] = v
	}
	byLane := make(map[string]int, len(counts.DispatchedByLane))
	for k, v := range counts.DispatchedByLane {
		byLane[k] = v
	}
	// dryRepo is a dry-run lane's hypothetical per-repo dispatches, kept apart
	// from perRepo so it bounds only its own lane's preview. Without it the
	// preview shows N candidates in one repo all dispatching, when the live
	// lane would stop at per_repo — overstating exactly what the observation
	// week exists to check.
	dryRepo := make(map[string]int)
	global := counts.GlobalOpen
	night := counts.DispatchedTonight
	spent := budget.UsedUSD

	out := make([]Decision, 0, len(ordered))
	for _, c := range ordered {
		lane := c.Lane
		limit := effectiveRepoLimit(cfg, lane, c.Repo)
		laneCap := lane.Limits.MaxDispatches
		// A dry-run lane measures itself against the real count plus its own
		// hypothetical one; a live lane never sees the hypotheticals.
		inFlight := perRepo[c.Repo]
		if lane.DryRun {
			inFlight += dryRepo[c.Repo]
		}
		switch {
		case budget.Weekly.Enabled && budget.Weekly.Unknown:
			out = append(out, Decision{Candidate: c, Reason: "weekly-unknown"})
		case budget.Weekly.Exhausted():
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("weekly-exhausted %.1f%%/%.1f%%",
				budget.Weekly.UsedPercent, budget.Weekly.Cap*100)})
		case budget.Enabled && budget.Unknown:
			out = append(out, Decision{Candidate: c, Reason: "budget-unknown"})
		case budget.Enabled && spent+budget.PerRunUSD > budget.LimitUSD:
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("budget-exhausted %.2f/%.2f USD", spent, budget.LimitUSD)})
		case laneCap > 0 && byLane[lane.Name] >= laneCap:
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("lane cap %d/%d (%s)", byLane[lane.Name], laneCap, lane.Name)})
		case counts.NightCapApplies && !lane.Autonomous && night >= cfg.Limits.MaxDispatchesPerNight:
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("night cap %d/%d", night, cfg.Limits.MaxDispatchesPerNight)})
		case !lane.Autonomous && global >= cfg.Limits.GlobalOpenPRs:
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("global cap %d/%d", global, cfg.Limits.GlobalOpenPRs)})
		case inFlight >= limit:
			out = append(out, Decision{Candidate: c, Reason: fmt.Sprintf("repo at WIP %d/%d", inFlight, limit)})
		default:
			// The lane counter and the per-repo count are private to one lane —
			// every repo resolves to exactly one lane — so a dry-run lane
			// advances both and hits both bounds, which is what makes its
			// preview match what the live lane would do. The genuinely shared
			// state (budget spend, the global count, the nightly counter) it
			// must leave exactly as it found it: it dispatches nothing, so it
			// costs nothing.
			byLane[lane.Name]++
			if lane.DryRun {
				dryRepo[c.Repo]++
			} else {
				perRepo[c.Repo]++
				spent += budget.PerRunUSD
				if !lane.Autonomous {
					global++
					night++
				}
			}
			out = append(out, Decision{Candidate: c, Dispatch: true})
		}
	}
	return out
}

// effectiveRepoLimit resolves the per-repo WIP limit: the lane's override for
// that repo, then the lane's per_repo, then the top-level config. A lane states
// only what it changes.
func effectiveRepoLimit(cfg Config, lane Lane, repo string) int {
	if n, ok := lane.Limits.Overrides[repo]; ok {
		return n
	}
	if lane.Limits.PerRepo > 0 {
		return lane.Limits.PerRepo
	}
	return cfg.LimitFor(repo)
}

// PartitionByWindow splits ordered candidates into those whose lane acts at
// now and skip decisions for the rest. It is separate from ApplyCaps so the
// cap walk keeps no clock: the schedule is read once, here.
func PartitionByWindow(ordered []Candidate, s Schedule, now time.Time) ([]Candidate, []Decision) {
	var act []Candidate
	var skipped []Decision
	for _, c := range ordered {
		if c.Lane.InWindow(s, now) {
			act = append(act, c)
			continue
		}
		skipped = append(skipped, Decision{Candidate: c, Reason: fmt.Sprintf("outside lane window (%s)", c.Lane.Name)})
	}
	return act, skipped
}
