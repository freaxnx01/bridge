package usage

import "testing"

func TestClassifier_Cwd_SourceProjectWorktree(t *testing.T) {
	c := Classifier{Home: "/home/u", AutopilotRoot: "/home/u/.cache/agent-workflow/autopilot"}
	cases := []struct {
		name, cwd, projectDir, source, project, worktree string
	}{
		{"plain repo", "/home/u/repos/gh/o/bridge", "-home-u-repos-gh-o-bridge", "interactive", "repos/gh/o/bridge", ""},
		{"project worktree", "/home/u/repos/gh/o/bridge/.worktrees/bc81867f", "x", "interactive", "repos/gh/o/bridge", "bc81867f"},
		{"claude agent worktree", "/home/u/repos/o/app/.claude/worktrees/agent-a1", "x", "interactive", "repos/o/app", "agent-a1"},
		{"autopilot trap: worktree named autopilot", "/home/u/repos/o/agent-workflow/.worktrees/autopilot", "x", "interactive", "repos/o/agent-workflow", "autopilot"},
		{"autopilot session", "/home/u/.cache/agent-workflow/autopilot/o__bridge/clone", "x", "autopilot", "autopilot/o__bridge", ""},
		{"autopilot root prefix but sibling dir", "/home/u/.cache/agent-workflow/autopilot-old/x", "x", "interactive", ".cache/agent-workflow/autopilot-old/x", ""},
		{"empty cwd, autopilot project dir", "", "-home-u--cache-agent-workflow-autopilot-o--bridge", "autopilot", "-home-u--cache-agent-workflow-autopilot-o--bridge", ""},
		{"empty cwd, other project dir", "", "-home-u-repos-x", "interactive", "-home-u-repos-x", ""},
		{"outside home", "/srv/work", "x", "interactive", "/srv/work", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := Entry{Cwd: tc.cwd, ProjectDir: tc.projectDir}
			if got := c.Source(e); got != tc.source {
				t.Errorf("Source = %q, want %q", got, tc.source)
			}
			if got := c.Project(e); got != tc.project {
				t.Errorf("Project = %q, want %q", got, tc.project)
			}
			if got := Worktree(tc.cwd); got != tc.worktree {
				t.Errorf("Worktree = %q, want %q", got, tc.worktree)
			}
		})
	}
}
