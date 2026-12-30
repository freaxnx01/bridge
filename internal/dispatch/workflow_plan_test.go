package dispatch

import (
	"strings"
	"testing"
)

func TestPlanWritesWorkflows_Table(t *testing.T) {
	const wf = ".github/workflows/a.yml"
	const q = "`" + wf + "`"
	const fence = "```"
	plan := func(lines ...string) string {
		return "## Implementation Plan\n\n" + strings.Join(lines, "\n") + "\n"
	}
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"create line", plan("- Create: " + q), true},
		{"modify line with a range", plan("- Modify: `" + wf + ":10-30`"), true},
		{"bold delete line", plan("**Delete:** " + q), true},
		{"rename target", plan("- Rename: `x.yml` → " + q), true},
		{"unquoted path", plan("- Create: " + wf), true},
		{"write with commentary", plan("- Create: " + q + " — the lint job"), true},
		{"one-line Files entry", plan("**Files:** " + q + ", `x.go`"), true},
		{"bullet under Files", plan("**Files:**", "", "- "+q), true},
		{"unquoted bullet under Files", plan("**Files:**", "- "+wf), true},
		{"qualified label under Files", plan("**Files:**", "- Modify (docs only): "+q), true},
		{"nested under Create", plan("**Files:**", "- Create:", "  - "+q), true},
		{"after a closed fence", plan(fence, "x", fence, "- Create: "+q), true},
		{"after a nested shorter fence", plan("````", fence, fence, "````", "- Create: "+q), true},

		{"clean plan", plan("- Modify: `x.go`"), false},
		{"prose", plan("The goal mentions " + q + "."), false},
		{"commentary on another file", plan("- Modify: `x.md` — documents " + q), false},
		{"commentary on the Files line", plan("**Files:** `x.sh` — see " + q), false},
		{"test line", plan("- Test: " + q), false},
		{"none line", plan("**Files:** none (see " + q + ")"), false},
		{"read bullet", plan("**Files:**", "- Read: "+q), false},
		{"do-not bullet", plan("**Files:**", "- **Do not modify:** "+q), false},
		{"nested under Read", plan("**Files:**", "- Read:", "  - "+q), false},
		{"nested under Test", plan("**Files:**", "- Test:", "  - "+q), false},
		{"bullet after the block", plan("**Files:**", "- `x.sh`", "", "- "+q), false},
		{"checkbox ends the block", plan("**Files:**", "- [ ] "+q, "- "+q), false},
		{"inside a fence", plan(fence, "- Create: "+q, fence), false},

		{"empty body", "", false},
		{"no plan section", "- Create: " + q, false},
		{"above the plan", "- Create: " + q + "\n" + plan("- Modify: `x.go`"), false},
		{"after the Spec heading", plan("- Modify: `x.go`", "", "## Spec", "- Create: "+q), false},
		{"plan's own h2 keeps the section open", plan("## Global Constraints", "- Create: "+q), true},
		{"heading that only starts like Spec", plan("## Spec coverage", "- Create: "+q), true},
		{"h3 plan heading", "### Implementation Plan\n- Create: " + q, true},
		{"lower-case suffixed heading", "## implementation plan (revised)\n- Create: " + q, true},
		{"CRLF body after a fence", strings.ReplaceAll(plan(fence, "x", fence, "- Create: "+q), "\n", "\r\n"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := PlanWritesWorkflows(c.body); got != c.want {
				t.Errorf("PlanWritesWorkflows = %v, want %v\n%s", got, c.want, c.body)
			}
		})
	}
}
