package dispatchrun

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
)

func TestAgentYAMLAllowsWorkflowPush_Table(t *testing.T) {
	const (
		implement = "    uses: freaxnx01/agent-workflow/.github/workflows/agent-implement.yml@v2"
		legacy    = "    uses: freaxnx01/agent-workflow/.github/workflows/claude-implement.yml@v1"
		local     = "    uses: ./.github/workflows/agent-implement.yml"
		chain     = "    uses: freaxnx01/agent-workflow/.github/workflows/chain-dispatch.yml@v2"
		optIn     = "      app-token-workflows-write: true"
	)
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"implement job opts in", []string{"jobs:", "  claude:  # x", implement, "    with:", optIn, "  other:", chain}, true},
		{"legacy workflow name", []string{"jobs:", "  claude:", legacy, "    with:", optIn}, true},
		{"local workflow", []string{"jobs:", "  claude:", local, "    with:", optIn}, true},
		{"trailing comment", []string{"jobs:", "  claude:", implement, "    with:", optIn + " # ok"}, true},
		{"no implement job", []string{"jobs:", "  x:", "    with:", optIn}, true},
		{"another job opts in", []string{"jobs:", "  claude:", implement, "  other:", chain, "    with:", optIn}, false},
		{"false", []string{"jobs:", "  claude:", implement, "    with:", "      app-token-workflows-write: false"}, false},
		{"commented out", []string{"jobs:", "  claude:", implement, "    with:", "      # app-token-workflows-write: true"}, false},
		{"input missing", []string{"jobs:", "  claude:", implement}, false},
		{"outside jobs", []string{"env:", optIn, "jobs:", "  claude:", implement}, false},
		{"empty", nil, false},
	}
	for _, c := range cases {
		for _, eol := range []string{"\n", "\r\n"} {
			if got := agentYAMLAllowsWorkflowPush([]byte(strings.Join(c.lines, eol))); got != c.want {
				t.Errorf("%s (eol %q): got %v, want %v", c.name, eol, got, c.want)
			}
		}
	}
}

func TestResolveWorkflowPush_ReadsOnlyAffectedReposOnce(t *testing.T) {
	cand := func(repo string, number int, entry string) dispatch.Candidate {
		return dispatch.Candidate{Owner: "alice", Repo: repo, Issue: forge.Issue{Number: number,
			Body: "## Implementation Plan\n- Modify: `" + entry + "`"}}
	}
	const wf = ".github/workflows/a.yml"
	calls := map[string]int{}
	fetch := func(_ context.Context, owner, repo string) ([]byte, bool, error) {
		calls[owner+"/"+repo]++
		switch repo {
		case "open":
			return []byte("jobs:\n  a:\n    with:\n      app-token-workflows-write: true\n"), true, nil
		case "closed":
			return []byte("jobs:\n"), true, nil
		case "absent":
			return nil, false, nil
		}
		return nil, false, errors.New("boom")
	}

	got := ResolveWorkflowPush(context.Background(), []dispatch.Candidate{
		cand("clean", 1, "main.go"),
		cand("open", 2, wf), cand("open", 3, wf),
		cand("closed", 4, wf), cand("absent", 5, wf), cand("broken", 6, wf),
	}, fetch)

	want := dispatch.WorkflowPushState{
		"alice/open":   dispatch.WorkflowPushAllowed,
		"alice/closed": dispatch.WorkflowPushDenied,
		"alice/absent": dispatch.WorkflowPushDenied,
		"alice/broken": dispatch.WorkflowPushUnreadable,
	}
	if !maps.Equal(got, want) {
		t.Errorf("state = %v, want %v", got, want)
	}
	if want := map[string]int{"alice/open": 1, "alice/closed": 1, "alice/absent": 1, "alice/broken": 1}; !maps.Equal(calls, want) {
		t.Errorf("fetches = %v, want %v", calls, want)
	}
}
